// Package fakeclock is a core.Clock that only moves when a test tells it to.
package fakeclock

import (
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// waitLimit is real time. It only matters when a test is about to fail.
const waitLimit = 10 * time.Second

// Clock implements core.Clock. It is safe for concurrent use.
type Clock struct {
	mu      sync.Mutex
	now     time.Time
	pending []*timer      // In the order they were started.
	changed chan struct{} // Closed and replaced when pending changes.
}

// New returns a clock that stands still at start.
func New(start time.Time) *Clock {
	return &Clock{now: start, changed: make(chan struct{})}
}

// Now implements core.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer implements core.Clock. A timer of zero or less fires at once.
func (c *Clock) NewTimer(d time.Duration) core.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{clock: c, c: make(chan time.Time, 1)}
	c.start(t, d)
	return t
}

// Advance moves the time forward and fires the timers that fall due, earliest
// first. To step a loop that starts a new timer each round, call WaitForTimers
// before every Advance.
func (c *Clock) Advance(d time.Duration) {
	if d < 0 {
		panic("fakeclock: time cannot go back")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	end := c.now.Add(d)
	for {
		var next *timer
		for _, t := range c.pending {
			if !t.due.After(end) && (next == nil || t.due.Before(next.due)) {
				next = t
			}
		}
		if next == nil {
			break
		}
		c.now = next.due
		c.remove(next)
		next.c <- c.now
	}
	c.now = end
}

// WaitForTimers returns once at least n timers are running, which means that the
// goroutines that made them are waiting or about to. Call it from the test's own
// goroutine: it fails the test if that takes too long.
func (c *Clock) WaitForTimers(t testing.TB, n int) {
	t.Helper()
	limit := time.NewTimer(waitLimit)
	defer limit.Stop()
	for {
		c.mu.Lock()
		running, changed := len(c.pending), c.changed
		c.mu.Unlock()
		if running >= n {
			return
		}
		select {
		case <-changed:
		case <-limit.C:
			t.Fatalf("fakeclock: %d timers are running, want %d", running, n)
		}
	}
}

// start and remove need the lock.
func (c *Clock) start(t *timer, d time.Duration) {
	t.due = c.now.Add(d)
	if d <= 0 {
		t.c <- c.now
		return
	}
	c.pending = append(c.pending, t)
	c.notify()
}

func (c *Clock) remove(t *timer) bool {
	for i, p := range c.pending {
		if p == t {
			c.pending = append(c.pending[:i], c.pending[i+1:]...)
			c.notify()
			return true
		}
	}
	return false
}

func (c *Clock) notify() {
	close(c.changed)
	c.changed = make(chan struct{})
}

type timer struct {
	clock *Clock
	c     chan time.Time
	due   time.Time
}

func (t *timer) C() <-chan time.Time { return t.c }

func (t *timer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	return t.stop()
}

func (t *timer) Reset(d time.Duration) bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := t.stop()
	t.clock.start(t, d)
	return active
}

// stop also drops a tick nobody received, as time.Timer does since Go 1.23.
func (t *timer) stop() bool {
	active := t.clock.remove(t)
	select {
	case <-t.c:
		active = true
	default:
	}
	return active
}
