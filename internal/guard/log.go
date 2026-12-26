package guard

import (
	"log/slog"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const logPause = time.Minute

// limitedLog writes each kind of refusal once a minute. The kinds are few,
// because both the reason and the route come from this package.
type limitedLog struct {
	log   *slog.Logger
	clock core.Clock
	mu    sync.Mutex
	kinds map[[2]string]*logged
}

type logged struct {
	at     time.Time
	missed int
}

func newLimitedLog(log *slog.Logger, clock core.Clock) *limitedLog {
	return &limitedLog{log: log, clock: clock, kinds: make(map[[2]string]*logged)}
}

func (l *limitedLog) refused(no *refusal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kind := [2]string{no.reason, no.route}
	now := l.clock.Now()
	last := l.kinds[kind]
	if last != nil && now.Sub(last.at) < logPause {
		last.missed++
		return
	}
	args := []any{"reason", no.reason, "status", no.status}
	if no.route != "" {
		args = append(args, "route", no.route)
	}
	if last != nil && last.missed > 0 {
		args = append(args, "not_logged_before", last.missed)
	}
	l.kinds[kind] = &logged{at: now}
	l.log.Warn("the guard refused a request", args...)
}
