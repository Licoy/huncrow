package shellenv

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Cache deduplicates concurrent login shell environment lookups and caches the
// first non-empty successful result for the lifetime of the Cache. Its methods
// are safe for concurrent use. A zero Cache is ready to use.
type Cache struct {
	mu      sync.Mutex
	ready   bool
	env     []string
	pending *cacheCall
	resolve func(context.Context, time.Duration) ([]string, error)
}

type cacheCall struct {
	done chan struct{}
	env  []string
	err  error
}

// Resolve returns an independent copy of the cached login shell environment,
// starting at most one background lookup when none has succeeded yet. Failed or
// empty results are not cached so later callers may retry. Each caller still
// observes its own ctx cancellation and timeout.
func (c *Cache) Resolve(ctx context.Context, timeout time.Duration) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.ready {
		env := slices.Clone(c.env)
		c.mu.Unlock()
		return env, nil
	}
	call := c.pending
	if call == nil {
		call = &cacheCall{done: make(chan struct{})}
		c.pending = call
		fn := c.resolve
		if fn == nil {
			fn = Resolve
		}
		go c.run(call, fn, timeout)
	}
	c.mu.Unlock()

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-call.done:
		if call.err != nil {
			return nil, call.err
		}
		return slices.Clone(call.env), nil
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	}
}

func (c *Cache) run(call *cacheCall, fn func(context.Context, time.Duration) ([]string, error), timeout time.Duration) {
	// Detach from individual waiters so one caller canceling does not abort
	// concurrent callers; the lookup remains bounded by timeout.
	env, err := fn(context.Background(), timeout)
	c.mu.Lock()
	if err == nil && len(env) > 0 {
		c.env = slices.Clone(env)
		c.ready = true
	}
	if c.pending == call {
		c.pending = nil
	}
	call.env = env
	call.err = err
	close(call.done)
	c.mu.Unlock()
}
