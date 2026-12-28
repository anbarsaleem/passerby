package guard

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const (
	watchPause = 5 * time.Second
	// watchLead is how long before the end of a guest's time the guard asks once
	// more, because the time may have been extended.
	watchLead = 2 * time.Second
	// watchPatience is for a Jellyfin that is too busy to answer. When it restarts,
	// its answers end by themselves.
	watchPatience = time.Minute
	// farewell is how long a WebSocket outlives the user's time, because the message
	// and the stop command of the reaper take that way to the player.
	farewell         = 5 * time.Second
	maxWatchedAtOnce = 16
	maxWatchedEach   = 4 // For one user.
)

// watcher knows the running answers of every sign-in and ends them when the
// sign-in does. It checks each sign-in once, however many answers it has.
type watcher struct {
	g       *Guard
	places  *queue // Limits the questions at the same time. They wait.
	mu      sync.Mutex
	signIns map[credential]*signIn
}

type signIn struct {
	who     credential
	last    caller // The newest answer.
	running map[*running]struct{}
	news    chan struct{} // last has changed.
	done    chan struct{} // Nothing runs any more.
	ended   bool          // done is closed.
}

// running is one answer or WebSocket.
type running struct {
	control *http.ResponseController
	cancel  context.CancelFunc
	socket  atomic.Bool // Jellyfin has agreed to a WebSocket.
}

// cut also ends an answer that stands still because the client does not read.
func (r *running) cut() {
	r.cancel()
	past := time.Unix(1, 0)
	_ = r.control.SetWriteDeadline(past)
	_ = r.control.SetReadDeadline(past)
}

func newWatcher(g *Guard) *watcher {
	return &watcher{g: g, places: newQueue(maxWatchedAtOnce, maxWatchedEach), signIns: make(map[credential]*signIn)}
}

// add returns a function that must be called before the handler returns: after
// that, the connection may belong to another request.
func (w *watcher) add(who credential, c caller, r *running) (end func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.signIns[who]
	if s == nil {
		s = &signIn{who: who, last: c, running: make(map[*running]struct{}), news: make(chan struct{}, 1), done: make(chan struct{})}
		w.signIns[who] = s
		go w.watch(s)
	}
	s.running[r] = struct{}{}
	s.learn(c)
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(s.running, r)
		if len(s.running) > 0 || s.ended {
			return
		}
		if w.signIns[who] == s {
			delete(w.signIns, who)
		}
		s.ended = true
		close(s.done)
	}
}

// learn needs the lock.
func (s *signIn) learn(c caller) {
	if !c.asked.After(s.last.asked) {
		return
	}
	s.last = c
	select {
	case s.news <- struct{}{}:
	default:
	}
}

func (w *watcher) newest(s *signIn) caller {
	w.mu.Lock()
	defer w.mu.Unlock()
	return s.last
}

func (w *watcher) watch(s *signIn) {
	type reply struct {
		c   caller
		err error
	}
	replies := make(chan reply, 1)
	var asked, failing time.Time
	asking := false
	timer := w.g.clock.NewTimer(time.Hour) // The loop sets it.
	defer timer.Stop()
	for {
		select {
		case <-s.news: // Also the watcher's own, which it is about to read.
		default:
		}
		now, last := w.g.clock.Now(), w.newest(s)
		if last.expired(now) {
			w.timeIsOver(s, timer)
			return
		}
		wait := time.Hour
		if !last.expires.IsZero() {
			wait = min(wait, last.expires.Sub(now))
		}
		if !asking {
			due := nextQuestion(last, asked)
			if !now.Before(due) {
				asking, asked = true, now
				go func() {
					c, err := w.ask(s.who, last.user(s.who.token), now)
					replies <- reply{c, err}
				}()
			} else {
				wait = min(wait, due.Sub(now))
			}
		}
		timer.Reset(wait)
		select {
		case <-s.done:
			return
		case <-s.news:
		case <-timer.C():
		case r := <-replies:
			asking = false
			switch {
			case r.err != nil && failing.IsZero():
				failing = asked
			case r.err != nil && w.g.clock.Now().Sub(failing) >= watchPatience:
				w.cut(s, "the server did not confirm the sign-in for too long", false)
				return
			case r.err != nil:
			case !r.c.valid:
				w.cut(s, "the sign-in is not valid any more", false)
				return
			default:
				failing = time.Time{}
				w.mu.Lock()
				s.learn(r.c)
				w.mu.Unlock()
			}
		}
	}
}

// nextQuestion is a pause after the last one, or shortly before the end.
func nextQuestion(last caller, asked time.Time) time.Time {
	if last.asked.After(asked) {
		asked = last.asked
	}
	due := asked.Add(watchPause)
	if lead := last.expires.Add(-watchLead); !last.expires.IsZero() && asked.Before(lead) && lead.Before(due) {
		return lead
	}
	return due
}

func (w *watcher) ask(who credential, user string, now time.Time) (caller, error) {
	ctx := context.Background()
	e, err := w.g.callers.begin(ctx, callerKey(who), now, func() (func(), bool) { return func() {}, true }, func(ctx context.Context) (caller, error) {
		release, ok := w.places.wait(user, askTimeout)
		if !ok {
			return caller{}, errBusy
		}
		defer release()
		return w.g.askCaller(ctx, who)
	})
	if err != nil {
		return caller{}, err
	}
	return e.wait(ctx)
}

func (w *watcher) timeIsOver(s *signIn, timer core.Timer) {
	const reason = "the time of the user is over"
	if w.cut(s, reason, true) == 0 {
		return
	}
	timer.Reset(farewell)
	select {
	case <-s.done:
	case <-timer.C():
		w.cut(s, reason, false)
	}
}

// cut returns how many WebSockets it has spared. New requests of the sign-in get
// a watcher of their own.
func (w *watcher) cut(s *signIn, reason string, spareSockets bool) (spared int) {
	w.mu.Lock()
	n := 0
	if w.signIns[s.who] == s {
		delete(w.signIns, s.who)
	}
	for r := range s.running {
		if spareSockets && r.socket.Load() {
			spared++
			continue
		}
		r.cut()
		delete(s.running, r)
		n++
	}
	w.mu.Unlock()
	if n > 0 {
		w.g.log.log.Info("the guard ended running requests", "reason", reason, "requests", n)
	}
	return spared
}
