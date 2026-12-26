package guard

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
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
	mu    sync.Mutex
	known map[cacheKey]*entry[V]
}

type entry[V answer] struct {
	done    chan struct{} // Closed when the rest is set.
	value   V
	err     error
	asked   time.Time // Set from the start.
	expires time.Time
}

func newCache[V answer](clock core.Clock) *cache[V] {
	return &cache[V]{clock: clock, known: make(map[cacheKey]*entry[V])}
}

// begin calls ask in the background, unless the answer is known or on its way and
// no older than since. Others may wait for the answer when this caller has gone,
// so ask must limit its own time. It must not call begin itself. If take gives no
// place, begin fails with errBusy.
func (c *cache[V]) begin(
	ctx context.Context, key cacheKey, since time.Time, take func() (func(), bool), ask func(context.Context) (V, error),
) (*entry[V], error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.known[key]
	if e != nil && !e.asked.Before(since) && (!e.finished() || c.clock.Now().Before(e.expires)) {
		return e, nil
	}
	release, ok := take()
	if !ok {
		return nil, errBusy
	}
	asked := c.clock.Now() // Whatever happens after this may be missing from the answer.
	e = &entry[V]{done: make(chan struct{}), asked: asked}
	c.makeRoom()
	c.known[key] = e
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
	return e, nil
}

func (e *entry[V]) wait(ctx context.Context) (V, error) {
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
