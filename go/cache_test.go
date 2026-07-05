package main

import (
	"strings"
	"testing"

	"github.com/samiulsami/go-deep.nvim/go/symbol"
)

func TestSymCache(t *testing.T) {
	c := newSymCache(2)
	cwd := "/proj"

	if _, ok := c.Get(cacheKey("a", cwd)); ok {
		t.Fatal("empty cache should not return 'a'")
	}

	c.Put("a", cwd, []*symbol.Symbol{{Name: "A"}})
	syms, ok := c.Get(cacheKey("a", cwd))
	if !ok || syms[0].Name != "A" {
		t.Fatal("should find 'a' with sym A")
	}

	c.Put("b", cwd, []*symbol.Symbol{{Name: "B"}})
	c.Put("c", cwd, []*symbol.Symbol{{Name: "C"}})

	if _, ok := c.Get(cacheKey("a", cwd)); ok {
		t.Fatal("'a' should have been evicted on capacity overrun")
	}
	if _, ok := c.Get(cacheKey("b", cwd)); !ok {
		t.Fatal("'b' should still be present")
	}

	c.Get(cacheKey("b", cwd))
	c.Put("d", cwd, []*symbol.Symbol{{Name: "D"}})

	if _, ok := c.Get(cacheKey("c", cwd)); ok {
		t.Fatal("'c' should have been evicted; 'b' was moved to front by Get")
	}
}

func TestSymCacheUpdate(t *testing.T) {
	c := newSymCache(3)
	cwd := "/proj"

	c.Put("x", cwd, []*symbol.Symbol{{Name: "X"}})
	c.Put("x", cwd, []*symbol.Symbol{{Name: "X2"}})

	syms, ok := c.Get(cacheKey("x", cwd))
	if !ok || syms[0].Name != "X2" {
		t.Fatal("Put on existing key should update value and move to front")
	}

	if c.ll.Len() != 1 {
		t.Fatal("updating same key should not grow the list")
	}
}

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
	if _, ok := c.Get(cacheKey("abc", cwd)); !ok {
		t.Fatal("'abc' should survive; it was moved to front by Lookup fallback")
	}
	if _, ok := c.Get(cacheKey("bcd", cwd)); ok {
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
