package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/reaper"
)

const (
	troubleDelay = 5 * time.Minute
	// noticePause is the shortest time between two reports of one problem, unless
	// the news that it was over came in between.
	noticePause = time.Hour
	// quietDelay is how long a problem must be gone before that is told. One that
	// came back within noticePause of such news must be gone for longPause, which
	// limits a flapping problem to three messages per hour.
	quietDelay    = 5 * time.Minute
	longPause     = time.Hour
	reminderPause = 24 * time.Hour
	// retryPause doubles with each failure, up to noticePause.
	retryPause    = time.Minute
	maxNamedUsers = 10
	maxMessage    = 1900 // Discord refuses more than 2000 characters.
)

// problem is one thing that can be wrong. Each has its own message limit.
type problem struct {
	delay time.Duration // How long it must last to be worth a message.
	over  string

	active bool
	since  time.Time
	ended  time.Time
	text   string
	key    string // Changes when there is something new to tell.

	told       bool // The last message said that it is wrong.
	toldKey    string
	toldAt     time.Time
	nextReport time.Time // No report before this.
	nextOver   time.Time // The same for the news that it is over.
	overAt     time.Time // When that news was last sent.
	flapping   bool      // It came back soon after that news.
	failures   int
	busy       bool // A message is on its way.
}

func (p *problem) set(active bool, text, key string, now time.Time) {
	if active && !p.active {
		p.since = now
	}
	if !active && p.active {
		p.ended = now
	}
	p.active = active
	if active {
		p.text, p.key = text, key
	}
}

// unknown is for a pass that could not tell. It does not count as time without
// the problem.
func (p *problem) unknown(now time.Time) {
	if !p.active {
		p.ended = now
	}
}

// message returns what to send now, or nothing.
func (p *problem) message(now time.Time) string {
	if p.busy {
		return ""
	}
	if !p.active {
		quiet := quietDelay
		if p.flapping {
			quiet = longPause
		}
		if !p.told || now.Sub(p.ended) < quiet || now.Before(p.nextOver) {
			return ""
		}
		return fmt.Sprintf("%s (since %s)", p.over, p.ended.UTC().Format("2006-01-02 15:04 UTC"))
	}
	if now.Before(p.nextReport) || now.Sub(p.since) < p.delay || p.told && p.toldKey == p.key && now.Sub(p.toldAt) < reminderPause {
		return ""
	}
	return p.text
}

// notices decides which messages to send. Sending happens in the background, so
// it never holds up a pass.
type notices struct {
	clock   core.Clock
	log     *slog.Logger
	ctx     context.Context
	stop    context.CancelFunc
	sending sync.WaitGroup

	mu        sync.Mutex
	webhook   *Webhook // Nil means no messages for now.
	pass      problem
	failed    problem
	malformed problem
	clocks    problem
	health    problem
}

func newNotices(clock core.Clock, log *slog.Logger) *notices {
	ctx, stop := context.WithCancel(context.Background())
	return &notices{
		clock: clock, log: log, ctx: ctx, stop: stop,
		pass:      problem{delay: troubleDelay, over: "Expired users are being removed again."},
		failed:    problem{over: "No expired user is left waiting for removal."},
		malformed: problem{over: "Every temporary user has a readable expiry again."},
		clocks:    problem{delay: troubleDelay, over: "The clocks of this machine and the server agree again."},
		health:    problem{delay: troubleDelay, over: "Health checks are answered again."},
	}
}

func (n *notices) close() {
	n.stop()
	n.sending.Wait()
}

func (n *notices) setWebhook(webhook *Webhook) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.webhook = webhook
}

func (n *notices) setHealth(failing bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.health.set(failing, "Health checks are not answered. Another program may be using the port and answering them. "+
		"Users are still being removed.", "health", n.clock.Now())
}

// update takes in how a pass went and sends what is due.
func (n *notices) update(res reaper.Result, err error, clock app.ClockCheck) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.clock.Now()
	if err != nil {
		n.pass.set(true, fmt.Sprintf("Expired users are not being removed and may still have access: %s",
			plain(err.Error(), maxErrorText)), kindOf(err), now)
		for _, p := range []*problem{&n.failed, &n.malformed, &n.clocks} {
			p.unknown(now)
		}
	} else { // Only a complete pass says anything about the users.
		n.pass.set(false, "", "", now)
		var failed []reaper.User
		for _, f := range res.Failed {
			failed = append(failed, f.User)
		}
		list, key := listUsers(failed)
		n.failed.set(len(failed) > 0, "Could not remove expired users, will keep trying: "+list, key, now)
		list, key = listUsers(res.Malformed)
		n.malformed.set(len(res.Malformed) > 0,
			"The expiry of these users cannot be read, so they are never removed. Look at them in the dashboard: "+list, key, now)
		kind := clockKind(clock)
		n.clocks.set(kind != "", "Users may be removed at the wrong time: "+clock.Warning(), kind, now)
	}
	if n.webhook == nil {
		return
	}
	webhook := n.webhook
	for _, p := range []*problem{&n.pass, &n.failed, &n.malformed, &n.clocks, &n.health} {
		if message := p.message(now); message != "" {
			p.busy = true
			active, key := p.active, p.key
			n.sending.Go(func() { n.send(webhook, p, message, active, key) })
		}
	}
}

func (n *notices) send(webhook *Webhook, p *problem, message string, active bool, key string) {
	err := webhook.send(n.ctx, core.SanitizeTextLimit("jellyttl: "+message, maxMessage))
	if n.ctx.Err() != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.clock.Now()
	p.busy = false
	next := &p.nextOver
	if active {
		next = &p.nextReport
	}
	if err == nil || errors.Is(err, errMaybePosted) {
		if active {
			soon := now.Sub(p.overAt) < noticePause
			p.flapping = soon || p.told && p.flapping
			p.nextReport = now.Add(noticePause)
		} else {
			p.overAt, p.nextReport = now, time.Time{}
		}
	}
	switch {
	case err == nil:
		p.told, p.failures = active, 0
		if active {
			p.toldKey, p.toldAt, p.nextOver = key, now, time.Time{}
		}
		return
	case errors.Is(err, errMaybePosted):
		// It counts as a message, but is sent again after the pause.
		p.told, p.toldKey = true, ""
		*next = now.Add(noticePause)
	default:
		*next = now.Add(min(retryPause<<min(p.failures, 10), noticePause))
		p.failures++
	}
	n.log.Warn("a notice could not be delivered to the webhook, will try again", "error", err.Error())
}

// listUsers names a few users with their IDs. The key stands for all of them.
func listUsers(users []reaper.User) (text, key string) {
	var named, ids []string
	for i, u := range users {
		if i < maxNamedUsers {
			named = append(named, fmt.Sprintf("%s (ID %s)", plain(u.Name, 64), plain(u.ID, 64)))
		}
		ids = append(ids, u.ID)
	}
	text = strings.Join(named, ", ")
	if more := len(users) - len(named); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	slices.Sort(ids)
	return text, strings.Join(ids, " ")
}
