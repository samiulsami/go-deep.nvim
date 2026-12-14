package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestScanProjectAliases(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"first.go":              "import a \"example.com/tie\"\nimport s \"strings\"",
		"nested/second_test.go": "import (\n z \"example.com/tie\"\n s \"strings\"\n raw `example.com/raw`\n)",
		"third.go":              "import other \"strings\"\nimport _ \"net/http\"\nimport . \"math\"\nimport \"fmt\"",
		"vendor/example/v.go":   "import excluded \"example.com/vendor\"",
		".git/hidden.go":        "import excluded \"example.com/hidden\"",
		"testdata/input.go":     "import excluded \"example.com/testdata\"",
		"_tmp/ignored.go":       "import excluded \"example.com/ignored\"",
		"notes.txt":             "import excluded \"example.com/text\"",
		"broken.go":             "import missing",
	}
	for name, imports := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package example\n"+imports+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := scanProjectAliases(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"strings": "s", "example.com/tie": "a", "example.com/raw": "raw"}
	if !maps.Equal(got, want) {
		t.Fatalf("scanProjectAliases = %v, want %v", got, want)
	}
}

func TestProjectAliasCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		first := filepath.Join(t.TempDir(), "first")
		second := filepath.Join(filepath.Dir(first), "first-other")
		firstFile := filepath.Join(first, "main.go")
		secondFile := filepath.Join(second, "main.go")

		type scanResult struct {
			aliases map[string]string
			err     error
		}
		started := make(chan string, 1)
		results := make(chan scanResult)
		cache := newProjectAliasCache(func(_ context.Context, root string) (map[string]string, error) {
			started <- root
			result := <-results
			return result.aliases, result.err
		})
		checkScan := func(wantRoot string) {
			t.Helper()
			synctest.Wait()
			select {
			case root := <-started:
				if root != wantRoot {
					t.Errorf("scan root = %q, want %q", root, wantRoot)
				}
			default:
				t.Fatalf("no scan started for %q", wantRoot)
			}
		}
		checkNoScan := func() {
			t.Helper()
			synctest.Wait()
			select {
			case root := <-started:
				t.Errorf("unexpected scan for %q", root)
				results <- scanResult{}
			default:
			}
		}

		if got := cache.lookup(ctx, first, secondFile); got != nil {
			t.Errorf("aliases for an out-of-workspace file = %v, want nil", got)
		}
		checkNoScan()

		if got := cache.lookup(ctx, first, firstFile); got != nil {
			t.Errorf("cold aliases = %v, want nil", got)
		}
		checkScan(first)
		if got := cache.lookup(ctx, second, secondFile); got != nil {
			t.Errorf("other workspace aliases = %v, want nil", got)
		}
		cache.lookup(ctx, first, firstFile)
		checkNoScan()
		results <- scanResult{aliases: map[string]string{"strings": "first"}}
		synctest.Wait()

		if got := cache.lookup(ctx, first, firstFile)["strings"]; got != "first" {
			t.Errorf("cached alias = %q, want first", got)
		}
		checkNoScan()

		cache.lookup(ctx, second, secondFile)
		checkScan(second)
		results <- scanResult{aliases: map[string]string{"strings": "second"}}
		synctest.Wait()
		if got := cache.lookup(ctx, second, secondFile)["strings"]; got != "second" {
			t.Errorf("other workspace alias = %q, want second", got)
		}
		checkNoScan()

		time.Sleep(projectAliasRefreshInterval)
		if got := cache.lookup(ctx, first, firstFile)["strings"]; got != "first" {
			t.Errorf("alias during refresh = %q, want first", got)
		}
		checkScan(first)
		results <- scanResult{err: errors.New("unavailable")}
		synctest.Wait()
		if got := cache.lookup(ctx, first, firstFile)["strings"]; got != "first" {
			t.Errorf("alias after failed refresh = %q, want first", got)
		}
		checkNoScan()

		time.Sleep(projectAliasRefreshInterval)
		cache.lookup(ctx, first, firstFile)
		checkScan(first)
		results <- scanResult{}
		synctest.Wait()
		if got := cache.lookup(ctx, first, firstFile); got != nil {
			t.Errorf("alias after empty refresh = %v, want nil", got)
		}
		checkNoScan()
	})
}
