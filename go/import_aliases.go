package main

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	projectAliasCacheSize       = 8
	projectAliasRefreshInterval = time.Minute
)

type projectAliasSnapshot struct {
	aliases   map[string]string
	refreshAt time.Time
}

type projectAliasCache struct {
	mu        sync.Mutex
	snapshots *lruCache[projectAliasSnapshot]
	scanning  bool
	scan      func(context.Context, string) (map[string]string, error)
}

func newProjectAliasCache(scan func(context.Context, string) (map[string]string, error)) *projectAliasCache {
	return &projectAliasCache{
		snapshots: newLRUCache[projectAliasSnapshot](projectAliasCacheSize),
		scan:      scan,
	}
}

// lookup returns the current snapshot without waiting for a scan.
func (c *projectAliasCache) lookup(ctx context.Context, root, filename string) map[string]string {
	if !filepath.IsAbs(root) || !filepath.IsAbs(filename) {
		return nil
	}
	root = filepath.Clean(root)
	if root == filepath.Dir(root) {
		return nil
	}
	rel, err := filepath.Rel(root, filename)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot, ok := c.snapshots.get(root)
	if !c.scanning && (!ok || !time.Now().Before(snapshot.refreshAt)) && ctx.Err() == nil {
		c.scanning = true
		go c.refresh(ctx, root, snapshot.aliases)
	}
	return snapshot.aliases
}

func (c *projectAliasCache) refresh(ctx context.Context, root string, previous map[string]string) {
	aliases, err := c.scan(ctx, root)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("index: project import aliases for %q: %v", root, err)
		}
		aliases = previous
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapshots.put(root, projectAliasSnapshot{
		aliases:   aliases,
		refreshAt: time.Now().Add(projectAliasRefreshInterval),
	})
	c.scanning = false
}

func scanProjectAliases(ctx context.Context, root string) (map[string]string, error) {
	counts := make(map[string]map[string]int)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return fmt.Errorf("workspace root %q is not a directory", root)
		}
		if !entry.Type().IsRegular() || filepath.Ext(path) != ".go" {
			return nil
		}

		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly|parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		for _, spec := range file.Imports {
			if spec.Name == nil || spec.Name.Name == "_" || !token.IsIdentifier(spec.Name.Name) {
				continue
			}
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil || importPath == "" {
				continue
			}
			if counts[importPath] == nil {
				counts[importPath] = make(map[string]int)
			}
			counts[importPath][spec.Name.Name]++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	preferred := make(map[string]string, len(counts))
	for importPath, aliases := range counts {
		var best string
		var highest int
		for alias, count := range aliases {
			if count > highest || (count == highest && alias < best) {
				best, highest = alias, count
			}
		}
		preferred[importPath] = best
	}
	return preferred, nil
}
