// Package service is the always-on part of passerby. It removes users as they
// expire, answers health checks and tells the admin when something is wrong.
package service

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/reaper"
)

const (
	defaultInterval = 15 * time.Second
	firstPause      = time.Second
	longestPause    = time.Minute
	maxErrorText    = 500
)

// Options configures Run.
type Options struct {
	Link    *app.Link
	Clock   core.Clock
	Log     *slog.Logger
	Version string
	// Interval is the longest wait between passes. Zero means 15 seconds.
	Interval time.Duration
	// LongestPause is the longest wait between attempts to reach the server at the
	// start. Zero means a minute.
	LongestPause time.Duration
	// Listen opens the port for health checks. Nil turns them off.
	Listen func(context.Context) (net.Listener, error)
	// OpenWebhook reads the webhook's address. Nil means no notices.
	OpenWebhook func() (*Webhook, error)
	// Guard serves the guard proxy until ctx ends. Nil means there is none. Unlike
	// the other parts, it ends Run when it fails, because traffic depends on it.
	Guard func(context.Context) error
	// Hint adds the solution to an error for the log, if there is one. It may be nil.
	Hint func(error) error
}

type service struct {
	Options
	health  *health
	notices *notices

	foundLogged  bool
	connected    bool
	trouble      string         // The kind of trouble that was logged last and is not over.
	clock        app.ClockCheck // Of the last check that went well.
	clockWarning string
}

// Run works until ctx ends, and then returns nil. It keeps trying whatever is wrong
// with the server, the credential or an extra part: if it ended, expired users would
// keep access. Only ErrBadWebhook at the start and a failure of the guard end it.
func Run(ctx context.Context, opts Options) error {
	if opts.Interval <= 0 {
		opts.Interval = defaultInterval
	}
	if opts.LongestPause <= 0 {
		opts.LongestPause = longestPause
	}
	s := &service{
		Options: opts,
		health:  &health{clock: opts.Clock, limit: 3 * opts.Interval, version: opts.Version, guard: opts.Guard != nil},
		notices: newNotices(opts.Clock, opts.Log),
	}
	defer s.notices.close()
	s.Log.Info("passerby started", "version", opts.Version)

	parts := []func(context.Context) error{s.reap}
	if opts.Guard != nil {
		parts = append(parts, opts.Guard)
	}
	if opts.OpenWebhook != nil {
		err := s.openWebhook()
		if errors.Is(err, ErrBadWebhook) {
			return err
		}
		if err != nil {
			parts = append(parts, func(ctx context.Context) error { return s.waitForWebhook(ctx, err) })
		}
	}
	if opts.Listen != nil {
		parts = append(parts, s.serveHealth)
	}
	err := runAll(ctx, parts)
	if err == nil {
		s.Log.Info("passerby stopped")
	}
	return err
}

// runAll runs the parts until ctx ends or one of them fails, and waits for all.
func runAll(ctx context.Context, parts []func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for _, part := range parts {
		wg.Go(func() {
			if err := part(ctx); err != nil {
				once.Do(func() { first = err })
				cancel()
			}
		})
	}
	wg.Wait()
	return first
}

func (s *service) reap(ctx context.Context) error {
	s.connect(ctx)
	return reaper.New(nil, s.Clock, reaper.Options{
		Interval: s.Interval,
		Log:      s.Log,
		Prepare:  s.prepare,
		After: func(res reaper.Result, err error) {
			if ctx.Err() == nil {
				s.after(res, err)
			}
		},
	}).Run(ctx)
}

// connect returns once the server can be used, or ctx ends.
func (s *service) connect(ctx context.Context) {
	for pause := firstPause; ; pause = min(2*pause, s.LongestPause) {
		_, err := s.check(ctx)
		if ctx.Err() != nil || err == nil || errors.Is(err, app.ErrClock) {
			return
		}
		s.logTrouble(err)
		s.after(reaper.Result{}, err)
		s.wait(ctx, pause)
	}
}

func (s *service) wait(ctx context.Context, d time.Duration) {
	timer := s.Clock.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C():
	}
}

// prepare is called ahead of each pass.
func (s *service) prepare(ctx context.Context) (reaper.Server, error) {
	server, err := s.check(ctx)
	if err != nil && ctx.Err() == nil {
		s.logTrouble(err)
	}
	return server, err
}

func (s *service) logTrouble(err error) {
	if kind := kindOf(err); kind != s.trouble {
		s.trouble = kind
		if s.Hint != nil {
			err = s.Hint(err)
		}
		s.Log.Error("cannot remove expired users, will keep trying", "error", errorText(err))
	}
}

func (s *service) check(ctx context.Context) (reaper.Server, error) {
	checked, err := s.Link.Check(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil || errors.Is(err, app.ErrClock) {
		s.logConnection(checked)
	}
	if err != nil {
		return nil, err
	}
	s.clock = checked.Clock
	s.logClock()
	if s.trouble != "" {
		s.trouble = ""
		s.Log.Info("the server can be used again")
	}
	return checked.Client, nil
}

func (s *service) logConnection(checked app.Checked) {
	if !s.connected {
		s.connected = true
		s.Log.Info("connected to the server")
	}
	if checked.FoundID != "" && !s.foundLogged {
		s.foundLogged = true
		s.Log.Warn("no server ID is configured: set PASSERBY_SERVER_ID to this one, so that no other server is trusted",
			"server_id", core.SanitizeText(checked.FoundID))
	}
}

func (s *service) logClock() {
	kind := clockKind(s.clock)
	if kind == s.clockWarning {
		return
	}
	s.clockWarning = kind
	if kind == "" {
		s.Log.Info("the clocks agree again")
	} else {
		s.Log.Warn(s.clock.Warning())
	}
}

// clockKind is empty if the clocks agree.
func clockKind(clock app.ClockCheck) string {
	switch {
	case !clock.Known:
		return "unknown"
	case clock.Warning() != "":
		return "off"
	}
	return ""
}

// after takes in how a pass went.
func (s *service) after(res reaper.Result, err error) {
	refused := func(err error) bool {
		return errors.Is(err, core.ErrUnauthorized) || errors.Is(err, core.ErrForbidden)
	}
	reload := refused(err)
	for _, f := range res.Failed {
		reload = reload || refused(f.Err)
	}
	if reload {
		s.Link.Reload()
	}
	// While someone who should be gone may still have access, all is not well.
	if err == nil && len(res.Failed) == 0 {
		s.health.succeeded()
	}
	s.notices.update(res, err, s.clock)
}

// kindOf groups errors, so that each kind is logged once and not on every pass.
func kindOf(err error) string {
	for _, kind := range []error{
		app.ErrClock, app.ErrWrongPassword, app.ErrSetupTaken, core.ErrServerMismatch, core.ErrUnauthorized, core.ErrNotAdmin,
		config.ErrNoCredential, core.ErrInsecureURL, core.ErrNotFound, core.ErrUnavailable,
	} {
		if errors.Is(err, kind) {
			return kind.Error()
		}
	}
	return "other"
}

func errorText(err error) string { return core.SanitizeTextLimit(err.Error(), maxErrorText) }
