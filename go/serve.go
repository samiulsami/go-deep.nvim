package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/neovim/go-client/msgpack/rpc"
	"github.com/samiulsami/go-deep.nvim/go/complete"
	"github.com/samiulsami/go-deep.nvim/go/gopls"
	"github.com/samiulsami/go-deep.nvim/go/index"
	"github.com/samiulsami/go-deep.nvim/go/symbol"
)

type serveConfig struct {
	Index              bool
	IndexFilePath      string
	MaxItems           int
	MaxFromSamePackage int
	WorkspaceTimeout   int
	WorkspaceSymbols   bool
	ExcludeImported    bool
	ExcludeVendored    bool
	ExcludeInternal    bool
	ExcludeTestFiles   bool
	CompletionCache    bool
}

type replyPayload struct {
	RequestID uint64                    `msgpack:"request_id"`
	Items     []complete.CompletionItem `msgpack:"items"`
	Final     bool                      `msgpack:"final"`
}

type serveHandler struct {
	ctx            context.Context
	cfg            serveConfig
	goplsManager   *gopls.Manager
	options        complete.ProcessOptions
	reqID          atomic.Uint64
	cache          *symCache
	projectAliases *projectAliasCache
	fetchPool      *fetchPool
	stdlibIndex    *index.Index
}

type stdioCloser struct {
	stdin  io.Closer
	stdout io.Closer
}

func (c stdioCloser) Close() error {
	err := c.stdin.Close()
	if closeErr := c.stdout.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	return err
}

type fetchPool struct {
	ctx  context.Context
	jobs chan func()
}

func newFetchPool(ctx context.Context, workers int) *fetchPool {
	if workers < 1 {
		workers = 1
	}
	p := &fetchPool{ctx: ctx, jobs: make(chan func(), min(50, workers*2))}
	for range workers {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case fn := <-p.jobs:
					fn()
				}
			}
		}()
	}
	return p
}

func (p *fetchPool) Submit(fn func()) {
	select {
	case <-p.ctx.Done():
		return
	case p.jobs <- fn:
		return
	}
}

func defaultServeConfig() serveConfig {
	return serveConfig{
		Index:              true,
		MaxItems:           30,
		MaxFromSamePackage: 4,
		WorkspaceTimeout:   15,
		WorkspaceSymbols:   true,
		ExcludeImported:    true,
		ExcludeVendored:    false,
		ExcludeInternal:    true,
		ExcludeTestFiles:   true,
		CompletionCache:    true,
	}
}

func runServe(ctx context.Context, stdout io.WriteCloser, args []string) error {
	cfg := defaultServeConfig()
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.BoolVar(&cfg.Index, "index", cfg.Index, "crawl and persist default symbols into database")
	fs.StringVar(&cfg.IndexFilePath, "index-file-path", cfg.IndexFilePath, "path to persistent stdlib symbol index file")
	fs.IntVar(&cfg.MaxItems, "max-items", cfg.MaxItems, "maximum completion items returned")
	fs.IntVar(&cfg.MaxFromSamePackage, "max-from-same-package", cfg.MaxFromSamePackage, "maximum completion items from the same package per query (0 = unlimited)")
	fs.IntVar(&cfg.WorkspaceTimeout, "workspace-timeout", cfg.WorkspaceTimeout, "workspace query timeout in seconds")
	fs.BoolVar(&cfg.WorkspaceSymbols, "workspace-symbols", cfg.WorkspaceSymbols, "include workspace symbols from gopls")
	fs.BoolVar(&cfg.ExcludeImported, "exclude-imported", cfg.ExcludeImported, "exclude imported packages")
	fs.BoolVar(&cfg.ExcludeVendored, "exclude-vendored", cfg.ExcludeVendored, "exclude vendored packages")
	fs.BoolVar(&cfg.ExcludeInternal, "exclude-internal", cfg.ExcludeInternal, "exclude internal packages per Go's rules")
	fs.BoolVar(&cfg.ExcludeTestFiles, "exclude-test-files", cfg.ExcludeTestFiles, "exclude symbols from *_test.go files")
	fs.BoolVar(&cfg.CompletionCache, "completion-cache", cfg.CompletionCache, "cache workspace/symbol results in-memory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("serve: unexpected args: %v", fs.Args())
	}

	setupSessionLog()

	workers := runtime.GOMAXPROCS(0)
	fetchPool := newFetchPool(ctx, workers)

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getcwd: %w", err)
	}
	if cfg.Index && cfg.IndexFilePath == "" {
		cfg.IndexFilePath, err = index.DefaultCachePath()
		if err != nil {
			return err
		}
	}

	endpoint, err := rpc.NewEndpoint(os.Stdin, stdout, stdioCloser{stdin: os.Stdin, stdout: stdout}, rpc.WithLogf(log.Printf))
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		err := endpoint.Close()
		if err != nil {
			log.Printf("error closing endpoint: %v", err)
		}
	}()

	var cache *symCache
	if cfg.CompletionCache && cfg.WorkspaceSymbols {
		cache = newSymCache(defaultCacheSize)
	}

	var goplsManager *gopls.Manager
	if cfg.WorkspaceSymbols {
		mgr, err := gopls.NewManager(ctx, cwd)
		if err != nil {
			return fmt.Errorf("workspace client: %w", err)
		}
		goplsManager = mgr
		defer goplsManager.Close()
	}

	var stdlibIndex *index.Index
	if cfg.Index {
		idx, err := index.New(ctx, index.IndexConfig{Enabled: true, Path: cfg.IndexFilePath})
		if err != nil {
			return fmt.Errorf("index: %w", err)
		}
		stdlibIndex = idx
	}

	opts := complete.ProcessOptions{
		MaxItems:           cfg.MaxItems,
		MaxFromSamePackage: cfg.MaxFromSamePackage,
		WorkspaceSymbols:   cfg.WorkspaceSymbols,
		ExcludeImported:    cfg.ExcludeImported,
		ExcludeVendored:    cfg.ExcludeVendored,
		ExcludeInternal:    cfg.ExcludeInternal,
		ExcludeTestFiles:   cfg.ExcludeTestFiles,
	}

	h := &serveHandler{
		ctx:            ctx,
		cfg:            cfg,
		goplsManager:   goplsManager,
		options:        opts,
		fetchPool:      fetchPool,
		cache:          cache,
		projectAliases: newProjectAliasCache(scanProjectAliases),
		stdlibIndex:    stdlibIndex,
	}

	return h.serve(endpoint)
}

func (handler *serveHandler) serve(endpoint *rpc.Endpoint) error {
	if err := endpoint.Register("symbols", func(e *rpc.Endpoint, req complete.Request) {
		handler.handleSymbols(e, req)
	}, endpoint); err != nil {
		return err
	}
	log.Printf("serve: ready")
	err := endpoint.Serve()
	if err != nil && handler.ctx.Err() != nil {
		return nil
	}
	return err
}

func normalizePrefix(prefix string) string {
	if len(prefix) > maxPrefixLen {
		return prefix[:maxPrefixLen]
	}
	return prefix
}

func (handler *serveHandler) handleSymbols(endpoint *rpc.Endpoint, req complete.Request) {
	id := handler.reqID.Add(1)
	req.Prefix = normalizePrefix(req.Prefix)

	effectiveOpts := handler.options
	if req.Options != nil {
		effectiveOpts = *req.Options
	}

	buildReq := req
	buildReq.Options = &effectiveOpts
	buildReq.ProjectAliases = handler.projectAliases.lookup(handler.ctx, req.WorkspaceRoot, req.Filepath)

	workspaceSymbolsEnabled := effectiveOpts.WorkspaceSymbols && handler.goplsManager != nil

	var seenHashes map[string]struct{}
	if workspaceSymbolsEnabled {
		seenHashes = make(map[string]struct{})
	}
	sentFinal := false
	if handler.stdlibIndex != nil {
		if stdlibSymbols := handler.stdlibIndex.Symbols(); len(stdlibSymbols) > 0 {
			items := complete.Build(buildReq, seenHashes, stdlibSymbols)
			final := !workspaceSymbolsEnabled
			handler.sendSymbols(id, endpoint, req.RequestID, items, final)
			sentFinal = final
		}
	}

	if !workspaceSymbolsEnabled {
		if !sentFinal {
			handler.sendSymbols(id, endpoint, req.RequestID, nil, true)
		}
		return
	}

	if handler.cache != nil {
		if wsSymbols, ok := handler.cache.Lookup(req.Prefix, req.CWD); ok {
			items := complete.Build(buildReq, seenHashes, wsSymbols)
			handler.sendSymbols(id, endpoint, req.RequestID, items, false)
		}
	}

	handler.fetchPool.Submit(func() {
		fetchCtx, cancel := context.WithTimeout(handler.ctx, time.Duration(handler.cfg.WorkspaceTimeout)*time.Second)
		defer cancel()

		rawWs, err := handler.goplsManager.WorkspaceSymbol(fetchCtx, req.CWD, req.Prefix)
		if err != nil {
			log.Printf("[%d] workspace symbols: %v", id, err)
			handler.sendSymbols(id, endpoint, req.RequestID, nil, true)
			return
		}
		if len(rawWs) > 100 {
			log.Printf("[%d] gopls returned %d workspace symbols for %q", id, len(rawWs), req.Prefix)
		}
		wsSymbols := make([]*symbol.Symbol, 0, len(rawWs))
		for _, raw := range rawWs {
			if sym, ok := gopls.ConvertLSPSymbolToSymbol(raw, req.CWD); ok {
				wsSymbols = append(wsSymbols, sym)
			}
		}
		if handler.cache != nil {
			handler.cache.Put(req.Prefix, req.CWD, wsSymbols)
		}
		items := complete.Build(buildReq, seenHashes, wsSymbols)
		handler.sendSymbols(id, endpoint, req.RequestID, items, true)
	})
}

func (handler *serveHandler) sendSymbols(id uint64, e *rpc.Endpoint, requestID uint64, items []complete.CompletionItem, final bool) {
	reply := replyPayload{RequestID: requestID, Items: items, Final: final}
	if err := e.Call("nvim_call_function", nil, "luaeval", []any{"require('go_deep.client')._dispatch(_A[1])", []any{reply}}); err != nil {
		log.Printf("[%d] dispatch call failed: %v", id, err)
	}
}
