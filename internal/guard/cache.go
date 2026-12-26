package guard

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	approvalAge = 5 * time.Second
	refusalAge  = 2 * time.Second // Never more than approvalAge.
	cacheSize   = 4096
)

type cacheKey [sha256.Size]byte

func keyOf(parts ...string) cacheKey { return sha256.Sum256([]byte(strings.Join(parts, "\x00"))) }

// answer is what a cache can hold.
type answer interface{ approved() bool }

// cache remembers answers for a few seconds and asks once for callers that want
// the same at the same time. Failures are not remembered.
type cache[V answer] struct {
	clock core.Clock
	limit *limiter
	mu    sync.Mutex
	known map[cacheKey]*entry[V]
}

type entry[V answer] struct {
	done    chan struct{} // Closed when the rest is set.
	value   V
	err     error
	expires time.Time
}

func newCache[V answer](clock core.Clock, limit *limiter) *cache[V] {
	return &cache[V]{clock: clock, limit: limit, known: make(map[cacheKey]*entry[V])}
}

// get calls ask in the background, because others may wait for the answer when
// this caller has gone. ask must limit its own time. It fails with errBusy if too
// many questions are open, and must not call get itself.
func (c *cache[V]) get(ctx context.Context, key cacheKey, from netip.Addr, ask func(context.Context) (V, error)) (V, error) {
	c.mu.Lock()
	e := c.known[key]
	if e == nil || e.finished() && !c.clock.Now().Before(e.expires) {
		release, ok := c.limit.take(from)
		if !ok {
			c.mu.Unlock()
			var none V
			return none, errBusy
		}
		e = &entry[V]{done: make(chan struct{})}
		c.makeRoom()
		c.known[key] = e
		asked := c.clock.Now() // Whatever happens after this may be missing from the answer.
		go func() {
			value, err := ask(context.WithoutCancel(ctx))
			release()
			c.mu.Lock()
			defer c.mu.Unlock()
			e.value, e.err, e.expires = value, err, asked.Add(refusalAge)
			if err == nil && value.approved() {
				e.expires = asked.Add(approvalAge)
			}
			if err != nil && c.known[key] == e {
				delete(c.known, key)
			}
			close(e.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.value, e.err
	case <-ctx.Done():
		var none V
		return none, ctx.Err()
	}
}

func (e *entry[V]) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// makeRoom removes the expired entries, or any one if there are none.
func (c *cache[V]) makeRoom() {
	if len(c.known) < cacheSize {
		return
	}
	now := c.clock.Now()
	for key, e := range c.known {
		if e.finished() && !now.Before(e.expires) {
			delete(c.known, key)
		}
	}
	for key := range c.known {
		if len(c.known) < cacheSize {
			return
		}
		delete(c.known, key)
	}
}
