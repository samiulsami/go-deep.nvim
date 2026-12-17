package main

import (
	"container/list"
	"sync"

	"github.com/samiulsami/go-deep.nvim/go/symbol"
)

type lruEntry[T any] struct {
	key   string
	value T
}

// lruCache is used under the caller's lock.
type lruCache[T any] struct {
	max   int
	items map[string]*list.Element
	ll    *list.List
}

func newLRUCache[T any](max int) *lruCache[T] {
	return &lruCache[T]{
		max:   max,
		items: make(map[string]*list.Element),
		ll:    list.New(),
	}
}

func (c *lruCache[T]) get(key string) (T, bool) {
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*lruEntry[T]).value, true
	}
	var zero T
	return zero, false
}

func (c *lruCache[T]) put(key string, value T) {
	if elem, ok := c.items[key]; ok {
		elem.Value.(*lruEntry[T]).value = value
		c.ll.MoveToFront(elem)
		return
	}
	c.items[key] = c.ll.PushFront(&lruEntry[T]{key: key, value: value})
	if c.ll.Len() > c.max {
		elem := c.ll.Back()
		delete(c.items, elem.Value.(*lruEntry[T]).key)
		c.ll.Remove(elem)
	}
}

type symCache struct {
	mu    sync.Mutex
	cache *lruCache[[]*symbol.Symbol]
}

func newSymCache(max int) *symCache {
	return &symCache{cache: newLRUCache[[]*symbol.Symbol](max)}
}

const (
	minFallbackPrefixLen = 3
	maxFallbackTrim      = 10
	maxPrefixLen         = 100
	defaultCacheSize     = 100
)

func (c *symCache) Lookup(prefix, cwd string) ([]*symbol.Symbol, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for trims := 0; trims <= maxFallbackTrim; trims++ {
		if len(prefix) < minFallbackPrefixLen {
			return nil, false
		}
		if syms, ok := c.cache.get(cacheKey(prefix, cwd)); ok {
			return syms, true
		}
		if trims < maxFallbackTrim {
			prefix = prefix[:len(prefix)-1]
		}
	}
	return nil, false
}

func (c *symCache) Put(prefix, cwd string, syms []*symbol.Symbol) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache.put(cacheKey(prefix, cwd), syms)
}

func cacheKey(prefix, cwd string) string {
	return prefix + "\x00" + cwd
}
