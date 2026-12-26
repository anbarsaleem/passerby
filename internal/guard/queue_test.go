package guard

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestQueue(t *testing.T) {
	q := newQueue(4, 2)
	type got struct {
		user    string
		release func()
	}
	places := make(chan got, 100)
	come := func(user string) {
		q.mu.Lock()
		before := len(q.waiting) + q.total
		q.mu.Unlock()
		go func() {
			if release, ok := q.wait(user, time.Minute); ok {
				places <- got{user, release}
			}
		}()
		for { // Until it stands in the queue.
			q.mu.Lock()
			n := len(q.waiting) + q.total
			q.mu.Unlock()
			if n > before {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	for range 10 {
		come("greedy")
	}
	first, second := <-places, <-places
	if len(places) != 0 || q.total != 2 {
		t.Fatalf("one user has %d places", q.total)
	}
	come("a")
	come("b")
	a, b := <-places, <-places
	if a.user == "greedy" || b.user == "greedy" {
		t.Error("the greedy user got the places of others")
	}
	// All are taken. The next one goes to a new user, who came last.
	come("c")
	if _, ok := q.wait("d", 10*time.Millisecond); ok || len(q.waiting) != 9 {
		t.Errorf("there was a place too many, or %d wait", len(q.waiting))
	}
	first.release()
	if c := <-places; c.user != "c" {
		t.Errorf("%s was next", c.user)
	} else {
		c.release()
	}
	for _, p := range []got{second, a, b} {
		p.release()
	}
	for range 8 {
		(<-places).release()
	}
	if q.total != 0 || len(q.running) != 0 || len(q.waiting) != 0 {
		t.Errorf("%d places are still taken", q.total)
	}
}

// TestWatcherIsFair has one user with streams from many addresses, whose checks
// Jellyfin does not answer.
func TestWatcherIsFair(t *testing.T) {
	e := newWatchEnv(t)
	stream := "/Videos/" + e.film + "/stream"
	for i := range 3 * maxWatchedAtOnce {
		e.start(stream, at(fmt.Sprint("203.0.113.", i), e.sam))
	}
	p := e.start(stream, at(elsewhere, e.admin))
	e.wantRunning(3*maxWatchedAtOnce + 1)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	e.answer(endless, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), e.sam.Reveal()) {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
			return
		}
		e.toFake.ServeHTTP(w, r)
	})
	e.forget()
	e.fake.RemoveUser(e.adminID)
	e.clock.Advance(watchPause)
	p.isCut()
	if n := e.callerChecks(); n > maxWatchedEach+1 {
		t.Errorf("%d questions at the same time", n)
	}
}
