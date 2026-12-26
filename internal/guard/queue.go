package guard

import (
	"slices"
	"sync"
	"time"
)

// queue gives out places to users who wait for them. A free place goes to the one
// who has the fewest, so that nobody can keep the others waiting.
type queue struct {
	all, each int
	mu        sync.Mutex
	total     int
	running   map[string]int
	waiting   []*waiter // In the order they came.
}

type waiter struct {
	user  string
	ready chan struct{} // Closed when the place is given.
}

func newQueue(all, each int) *queue {
	return &queue{all: all, each: each, running: make(map[string]int)}
}

// wait returns false if there is no place in time. Otherwise release must be
// called once.
func (q *queue) wait(user string, limit time.Duration) (release func(), ok bool) {
	w := &waiter{user, make(chan struct{})}
	q.mu.Lock()
	q.waiting = append(q.waiting, w)
	q.next()
	q.mu.Unlock()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-w.ready:
	case <-timer.C:
		q.mu.Lock()
		defer q.mu.Unlock()
		if i := slices.Index(q.waiting, w); i >= 0 {
			q.waiting = slices.Delete(q.waiting, i, i+1)
			return nil, false
		}
	}
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.total--
		if q.running[user]--; q.running[user] == 0 {
			delete(q.running, user)
		}
		q.next()
	}, true
}

// next needs the lock.
func (q *queue) next() {
	for q.total < q.all {
		best := -1
		for i, w := range q.waiting {
			if n := q.running[w.user]; n < q.each && (best < 0 || n < q.running[q.waiting[best].user]) {
				best = i
			}
		}
		if best < 0 {
			return
		}
		w := q.waiting[best]
		q.waiting = slices.Delete(q.waiting, best, best+1)
		q.total++
		q.running[w.user]++
		close(w.ready)
	}
}
