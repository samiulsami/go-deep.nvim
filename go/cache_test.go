package main

import (
	"strings"
	"testing"

	"github.com/samiulsami/go-deep.nvim/go/symbol"
)

func TestSymCacheLookupFallback(t *testing.T) {
	c := newSymCache(10)
	cwd := "/proj"

	c.Put("New", cwd, []*symbol.Symbol{{Name: "NewChaCha8"}})
	c.Put("NewC", cwd, []*symbol.Symbol{{Name: "NewChaCha8"}, {Name: "NewClient"}})

	syms, ok := c.Lookup("NewCh", cwd)
	if !ok {
		t.Fatal("Lookup should fall back to 'NewC' for 'NewCh'")
	}
	if len(syms) != 2 {
		t.Fatalf("expected 2 syms from 'NewC' fallback, got %d", len(syms))
	}

	_, ok = c.Lookup("NewClientX", cwd)
	if !ok {
		t.Fatal("Lookup should fall back to 'NewC' for 'NewClientX'")
	}

	syms, ok = c.Lookup("xyz", cwd)
	if ok {
		t.Fatal("Lookup should not find 'xyz'; below fallback threshold")
	}
	_ = syms
}

func TestSymCacheEviction(t *testing.T) {
	c := newSymCache(2)
	cwd := "/proj"

	c.Put("abc", cwd, []*symbol.Symbol{{Name: "A"}})
	c.Put("bcd", cwd, []*symbol.Symbol{{Name: "B"}})
	c.Put("cde", cwd, []*symbol.Symbol{{Name: "C"}})

	if _, ok := c.Lookup("abc", cwd); ok {
		t.Fatal("'abc' should have been evicted on capacity overrun")
	}
	if _, ok := c.Lookup("bcd", cwd); !ok {
		t.Fatal("'bcd' should still be present")
	}
}

func TestSymCacheUpdateMovesToFront(t *testing.T) {
	c := newSymCache(2)
	cwd := "/proj"

	c.Put("abc", cwd, []*symbol.Symbol{{Name: "A"}})
	c.Put("bcd", cwd, []*symbol.Symbol{{Name: "B"}})
	c.Put("abc", cwd, []*symbol.Symbol{{Name: "A2"}})
	c.Put("cde", cwd, []*symbol.Symbol{{Name: "C"}})

	syms, ok := c.Lookup("abc", cwd)
	if !ok || len(syms) != 1 || syms[0].Name != "A2" {
		t.Fatal("Put on existing key should update value and move to front")
	}
	if _, ok := c.Lookup("bcd", cwd); ok {
		t.Fatal("'bcd' should have been evicted")
	}
}

func TestSymCacheLookupFallbackMaxTrim(t *testing.T) {
	c := newSymCache(10)
	cwd := "/proj"

	// Put cache entry at len 3 (minFallbackPrefixLen).
	c.Put("abc", cwd, []*symbol.Symbol{{Name: "X"}})

	// 13 chars -> 3 chars = 10 trims, should find.
	syms, ok := c.Lookup("abcdefghijklm", cwd)
	if !ok {
		t.Fatal("expected to find 'abc' with exactly maxFallbackTrim=10 trims")
	}
	if len(syms) != 1 || syms[0].Name != "X" {
		t.Fatal("wrong symbols returned from fallback")
	}

	// 14 chars -> 3 chars = 11 trims, should NOT find.
	_, ok = c.Lookup("abcdefghijklmn", cwd)
	if ok {
		t.Fatal("should not find 'abc' when fallback requires > maxFallbackTrim trims")
	}
}

func TestSymCacheLookupLRUOnFallback(t *testing.T) {
	c := newSymCache(3)
	cwd := "/proj"

	c.Put("abc", cwd, []*symbol.Symbol{{Name: "A"}})
	c.Put("bcd", cwd, []*symbol.Symbol{{Name: "B"}})
	c.Put("cde", cwd, []*symbol.Symbol{{Name: "C"}})

	// Lookup "abcd" falls back to "abc", moving "abc" to front.
	if _, ok := c.Lookup("abcd", cwd); !ok {
		t.Fatal("expected fallback to 'abc'")
	}

	// Insert "def"; "bcd" should be evicted (oldest), not "abc".
	c.Put("def", cwd, []*symbol.Symbol{{Name: "D"}})
	if _, ok := c.Lookup("abc", cwd); !ok {
		t.Fatal("'abc' should survive; it was moved to front by Lookup fallback")
	}
	if _, ok := c.Lookup("bcd", cwd); ok {
		t.Fatal("'bcd' should have been evicted")
	}
}

func TestNormalizePrefix(t *testing.T) {
	if got := normalizePrefix("abc"); got != "abc" {
		t.Fatalf("short prefix changed: got %q", got)
	}
	exact := strings.Repeat("a", maxPrefixLen)
	if got := normalizePrefix(exact); got != exact {
		t.Fatal("exact-length prefix should be unchanged")
	}
	long := strings.Repeat("a", maxPrefixLen+50)
	if got := normalizePrefix(long); len(got) != maxPrefixLen {
		t.Fatalf("expected length %d, got %d", maxPrefixLen, len(got))
	}
	if got := normalizePrefix(long); got != exact {
		t.Fatal("trimmed prefix should equal first maxPrefixLen bytes")
	}
}
