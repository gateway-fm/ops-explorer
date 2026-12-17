// Package cache provides a TTL-bounded LRU with singleflight deduplication.
// Errors are not cached — failed fetches leave the slot empty so the next
// caller retries instead of seeing a stale "not found".
package cache

import (
	"context"
	"fmt"
	"time"

	lru "github.com/hashicorp/golang-lru/v2/expirable"
	"golang.org/x/sync/singleflight"
)

type TTLCache[V any] struct {
	lru *lru.LRU[string, V]
	sf  singleflight.Group
}

func New[V any](size int, ttl time.Duration) *TTLCache[V] {
	return &TTLCache[V]{
		lru: lru.NewLRU[string, V](size, nil, ttl),
	}
}

func (c *TTLCache[V]) Get(key string, fetch func() (V, error)) (V, error) {
	if v, ok := c.lru.Get(key); ok {
		return v, nil
	}
	v, err, _ := c.sf.Do(key, c.load(key, fetch))
	if err != nil {
		var zero V
		return zero, err
	}
	return v.(V), nil
}

// GetCtx is Get for a fetch shared by callers with different deadlines. Each
// caller waits for the value at most until its own ctx is done; the fetch
// itself keeps running and fills the cache for the callers that joined it and
// for the next one. fetch must therefore not use any one caller's context:
// give it a context of its own, detached and bounded.
func (c *TTLCache[V]) GetCtx(ctx context.Context, key string, fetch func() (V, error)) (V, error) {
	var zero V
	if v, ok := c.lru.Get(key); ok {
		return v, nil
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	// DoChan's channel is buffered: the fetch never blocks on a caller that
	// stopped waiting.
	ch := c.sf.DoChan(key, c.recovering(key, c.load(key, fetch)))
	select {
	case r := <-ch:
		if r.Err != nil {
			return zero, r.Err
		}
		return r.Val.(V), nil
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// load is the singleflight body: re-check the cache, fetch, and store a
// successful result.
func (c *TTLCache[V]) load(key string, fetch func() (V, error)) func() (any, error) {
	return func() (any, error) {
		if v, ok := c.lru.Get(key); ok {
			return v, nil
		}
		v, err := fetch()
		if err != nil {
			return v, err
		}
		c.lru.Add(key, v)
		return v, nil
	}
}

// recovering turns a panic in fn into an error. DoChan re-panics on a
// goroutine of its own, where no HTTP recoverer can catch it, so without this
// a panicking provider would stop the process instead of failing one request.
func (c *TTLCache[V]) recovering(key string, fn func() (any, error)) func() (any, error) {
	return func() (v any, err error) {
		defer func() {
			if r := recover(); r != nil {
				v, err = nil, fmt.Errorf("cache: fetch %q panicked: %v", key, r)
			}
		}()
		return fn()
	}
}

func (c *TTLCache[V]) Delete(key string) {
	c.lru.Remove(key)
}
