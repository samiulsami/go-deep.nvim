package gopls

import (
	"context"
	"fmt"
	"io"
	"log"
	"os/exec"
	"sync"
	"time"

	"go.lsp.dev/jsonrpc2"

	"github.com/samiulsami/go-deep.nvim/go/symbol"
)

const (
	clientInitTimeout = 30 * time.Second
)

type FileLocation struct {
	URI   string       `json:"uri"`
	Range symbol.Range `json:"range"`
}

type LspSymbol struct {
	Name          string       `json:"name"`
	ContainerName string       `json:"containerName"`
	Kind          symbol.Kind  `json:"kind"`
	Location      FileLocation `json:"location"`
}

type Client struct {
	cmd        *exec.Cmd
	conn       jsonrpc2.Conn
	connCtx    context.Context
	connCancel context.CancelFunc
}

func NewClient(ctx context.Context, cwd string) (*Client, error) {
	connCtx, connCancel := context.WithCancel(ctx)

	cmd := exec.Command("gopls", "-remote=auto")
	cmd.Dir = cwd

	stdin, err := cmd.StdinPipe()
	if err != nil {
		connCancel()
		return nil, fmt.Errorf("gopls stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		connCancel()
		return nil, fmt.Errorf("gopls stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		connCancel()
		return nil, fmt.Errorf("start gopls: %w", err)
	}

	stream := jsonrpc2.NewStream(&stdioRWC{stdin: stdin, stdout: stdout})
	conn := jsonrpc2.NewConn(stream)
	conn.Go(connCtx, jsonrpc2.MethodNotFoundHandler)

	initCtx, initCancel := context.WithTimeout(ctx, clientInitTimeout)
	defer initCancel()

	var initResult any
	if _, err := conn.Call(initCtx, "initialize", map[string]any{
		"processId": nil,
		"rootUri":   "file://" + cwd,
		"capabilities": map[string]any{
			"workspace": map[string]any{"symbol": map[string]any{}},
		},
		"workspaceFolders": []map[string]any{
			{"uri": "file://" + cwd, "name": "workspace"},
		},
	}, &initResult); err != nil {
		cleanupFailedClient(conn, cmd, connCancel, "init failure")
		return nil, fmt.Errorf("gopls initialize: %w", err)
	}
	if err := conn.Notify(initCtx, "initialized", map[string]any{}); err != nil {
		cleanupFailedClient(conn, cmd, connCancel, "initialized failure")
		return nil, fmt.Errorf("gopls initialized: %w", err)
	}

	return &Client{cmd: cmd, conn: conn, connCtx: connCtx, connCancel: connCancel}, nil
}

func cleanupFailedClient(conn jsonrpc2.Conn, cmd *exec.Cmd, connCancel context.CancelFunc, context string) {
	connCancel()
	if err := conn.Close(); err != nil {
		log.Printf("gopls close after %s: %v", context, err)
	}
	if err := cmd.Wait(); err != nil {
		log.Printf("gopls wait after %s: %v", context, err)
	}
}

func (c *Client) WorkspaceSymbol(ctx context.Context, query string) ([]*LspSymbol, error) {
	var rawSymbols []*LspSymbol
	if _, err := c.conn.Call(ctx, "workspace/symbol", map[string]any{"query": query}, &rawSymbols); err != nil {
		return nil, fmt.Errorf("workspace/symbol: %w", err)
	}
	return rawSymbols, nil
}

func (c *Client) kill() {
	c.connCancel()
	if err := c.conn.Close(); err != nil {
		log.Printf("failed to close gopls connection: %v", err)
	}
	select {
	case <-c.conn.Done():
	case <-time.After(2 * time.Second):
		log.Printf("gopls connection did not close within timeout")
	}
	if err := c.cmd.Process.Kill(); err != nil {
		log.Printf("failed to kill gopls process: %v", err)
	}
	if err := c.cmd.Wait(); err != nil {
		log.Printf("failed to wait for gopls process: %v", err)
	}
}

type stdioRWC struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func (s *stdioRWC) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *stdioRWC) Write(p []byte) (int, error) { return s.stdin.Write(p) }
func (s *stdioRWC) Close() error {
	err := s.stdin.Close()
	if closeErr := s.stdout.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	return err
}

type Manager struct {
	ctx    context.Context
	mu     sync.RWMutex
	cwd    string
	client *Client
}

func NewManager(ctx context.Context, cwd string) (*Manager, error) {
	client, err := NewClient(ctx, cwd)
	if err != nil {
		return nil, err
	}
	return &Manager{ctx: ctx, cwd: cwd, client: client}, nil
}

// Close kills the current gopls client if any. Safe to call more than once.
func (m *Manager) Close() {
	m.mu.Lock()
	client := m.client
	m.client = nil
	m.mu.Unlock()

	if client != nil {
		client.kill()
	}
}

func (m *Manager) WorkspaceSymbol(ctx context.Context, cwd string, query string) ([]*LspSymbol, error) {
	client, err := m.clientForWorkspace(cwd)
	if err != nil {
		return nil, err
	}
	return client.WorkspaceSymbol(ctx, query)
}

func (m *Manager) clientForWorkspace(cwd string) (*Client, error) {
	m.mu.RLock()
	if m.client != nil && m.cwd == cwd {
		client := m.client
		m.mu.RUnlock()
		return client, nil
	}
	m.mu.RUnlock()

	m.mu.Lock()
	if m.client != nil && m.cwd == cwd {
		client := m.client
		m.mu.Unlock()
		return client, nil
	}

	client, err := NewClient(m.ctx, cwd)
	if err != nil {
		m.mu.Unlock()
		log.Printf("failed to create gopls client for %s: %v", cwd, err)
		return nil, err
	}
	old := m.client
	oldCWD := m.cwd
	m.client = client
	m.cwd = cwd
	m.mu.Unlock()

	if old != nil {
		old.kill()
		log.Printf("closed old gopls client for %s", oldCWD)
	}
	return client, nil
}
