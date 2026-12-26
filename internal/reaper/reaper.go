package reaper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
)

const (
	defaultInterval = 15 * time.Second
	// stopGrace is how long a change in flight may still take after ctx ends.
	stopGrace = 5 * time.Second
	// removeLimit bounds all deletions of a pass together, so that a hanging one
	// does not hold up the next pass.
	removeLimit = 10 * time.Second
	// workers lets others go ahead when the server is slow to answer for one user.
	workers = 4
)

// Server is what the reaper needs from Jellyfin.
type Server interface {
	core.UserAPI
	core.SessionAPI
}

// Options configures a Reaper. The zero value is ready for use.
type Options struct {
	// Interval is the longest wait between passes. Zero means 15 seconds.
	Interval time.Duration
	// DryRun only reports what a pass would do.
	DryRun bool
	// Log may be nil.
	Log *slog.Logger
	// Prepare, if set, runs ahead of each pass and returns the server to use. An
	// error cancels the pass, and Prepare reports it itself.
	Prepare func(context.Context) (Server, error)
	// After, if set, gets what each pass of Run returned.
	After func(Result, error)
}

// Reaper ends the access of expired users on one server.
type Reaper struct {
	server Server
	clock  core.Clock
	opts   Options
	log    *slog.Logger

	removeLimit time.Duration // Shorter in tests.

	mu   sync.Mutex
	open map[string]problem // Already logged and not over yet.
}

// New makes a Reaper. The server may be nil if there is a Prepare function.
func New(server Server, clock core.Clock, opts Options) *Reaper {
	if opts.Interval <= 0 {
		opts.Interval = defaultInterval
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &Reaper{
		server: server, clock: clock, opts: opts, log: opts.Log,
		removeLimit: removeLimit, open: map[string]problem{},
	}
}

// User names an account in a Result. Both fields are safe to print.
type User struct{ ID, Name string }

// Failure is a user whose access could not be ended completely.
type Failure struct {
	User
	Err error
}

// Skip is a user with an expired marker who was left alone on purpose.
type Skip struct {
	User
	Reason string
}

// Result is what one pass did, or would do in a dry run.
type Result struct {
	Removed []User
	// Disabled holds users this pass disabled and did not remove, and disabled
	// users whose removal ran out of time. If the removal failed or ran out of
	// time, they are in Failed too.
	Disabled []User
	Failed   []Failure
	Skipped  []Skip
	// Malformed holds users whose marker cannot be trusted, or whose policy cannot
	// be read. They are left alone.
	Malformed []User
	// NextExpiry is zero if no user is waiting to expire.
	NextExpiry time.Time
}

// Run makes a pass now and then at least once per interval. It keeps going when
// passes fail, and returns nil once ctx ends.
func (r *Reaper) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		res, err := r.RunOnce(ctx) // Already logged.
		if r.opts.After != nil {
			r.opts.After(res, err)
		}
		// Timers can stand still while the machine sleeps, so never wait long.
		wait := r.opts.Interval
		if !res.NextExpiry.IsZero() {
			wait = min(wait, res.NextExpiry.Sub(r.clock.Now()))
		}
		timer := r.clock.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-timer.C():
		}
		timer.Stop()
	}
	return nil
}

// RunOnce makes one pass. The error says that the pass could not start or was
// interrupted. Trouble with single users is only in Result.Failed, so check both.
func (r *Reaper) RunOnce(ctx context.Context) (Result, error) {
	if r.opts.Prepare != nil {
		server, err := r.opts.Prepare(ctx)
		if err != nil {
			return Result{}, err
		}
		r.server = server
	}
	users, err := r.server.ListUsers(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.report(map[string]problem{"server": {text: "cannot read the user list, will keep trying", err: err}}, false)
		}
		return Result{}, err
	}
	var res Result
	due := r.findDue(users, &res)

	if r.opts.DryRun {
		for _, t := range due {
			t.removed = t.marker.Action == core.ActionDelete
			t.disabled = !t.removed
		}
	} else if len(due) > 0 {
		r.notify(ctx, due)
		// Nobody keeps access while someone else's slow deletion runs.
		each(ctx, due, r.disable)
		r.removeAll(ctx, slices.DeleteFunc(slices.Clone(due), func(t *task) bool { return !t.deletable }))
		r.settleMissing(ctx, due)
	}
	for _, t := range due {
		t.addTo(&res)
	}
	r.reportResult(res, ctx.Err() == nil)
	if err := ctx.Err(); err != nil {
		return res, fmt.Errorf("the pass was interrupted: %w", err)
	}
	return res, nil
}

// task is one expired user on the way through a pass.
type task struct {
	user   core.User
	marker core.Marker

	deletable bool // Disabled for certain, and the marker says delete.
	disabled  bool // By this pass.
	removed   bool
	err       error
	skip      string
	extended  time.Time // The new expiry, if it moved during the pass.
}

func (t *task) addTo(res *Result) {
	u := printable(t.user)
	switch {
	case t.removed:
		res.Removed = append(res.Removed, u)
	case t.disabled:
		res.Disabled = append(res.Disabled, u)
	}
	if t.err != nil {
		res.Failed = append(res.Failed, Failure{u, t.err})
	}
	if t.skip != "" {
		res.Skipped = append(res.Skipped, Skip{u, t.skip})
	}
	res.expect(t.extended)
}

func (res *Result) expect(expiry time.Time) {
	if !expiry.IsZero() && (res.NextExpiry.IsZero() || expiry.Before(res.NextExpiry)) {
		res.NextExpiry = expiry
	}
}

var (
	errAdmin      = errors.New("is an administrator")
	errNotExpired = errors.New("has time left")
)

// check returns nil only if the user may be disabled or deleted now. The marker
// is also set on errors, if it is valid.
func (r *Reaper) check(u core.User) (core.Marker, error) {
	found, err := marker.Lookup(u.Policy)
	if err != nil {
		return core.Marker{}, err
	}
	m, err := found.Managed()
	if err != nil {
		return core.Marker{}, err
	}
	admin, err := u.Policy.IsAdministrator()
	if err != nil {
		return m, err
	}
	if admin {
		return m, errAdmin
	}
	if !m.Expired(r.clock.Now()) {
		return m, errNotExpired
	}
	return m, nil
}

// findDue returns the users to act on, earliest expiry first, and notes the
// others in res.
func (r *Reaper) findDue(users []core.User, res *Result) []*task {
	var due []*task
	for _, u := range users {
		m, err := r.check(u)
		switch {
		case err == nil:
			disabled, err := u.Policy.IsDisabled()
			if err == nil && disabled && m.Action == core.ActionDisable {
				continue // Finished in an earlier pass.
			}
			due = append(due, &task{user: u, marker: m})
		case errors.Is(err, errNotExpired):
			res.expect(m.Expires)
		case errors.Is(err, core.ErrMalformedMarker), errors.Is(err, core.ErrPolicyField) && m.Expires.IsZero():
			res.Malformed = append(res.Malformed, printable(u))
		case errors.Is(err, core.ErrNotManaged), !m.Expired(r.clock.Now()):
		case errors.Is(err, errAdmin):
			res.Skipped = append(res.Skipped, Skip{printable(u), errAdmin.Error()})
		default:
			res.Failed = append(res.Failed, Failure{printable(u), err})
		}
	}
	slices.SortStableFunc(due, func(a, b *task) int { return a.marker.Expires.Compare(b.marker.Expires) })
	return due
}

// each runs f for every task, a few at a time, and starts no more once ctx ends.
func each(ctx context.Context, tasks []*task, f func(context.Context, *task)) {
	var wg sync.WaitGroup
	free := make(chan struct{}, workers)
	for _, t := range tasks {
		free <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-free }()
			f(ctx, t)
		})
	}
	wg.Wait()
}

// again reads the user once more and repeats every check. If it returns false,
// the user must be left alone and the task says why.
func (r *Reaper) again(ctx context.Context, t *task) (core.User, core.Marker, bool) {
	u, err := r.server.GetUser(ctx, t.user.ID)
	if ctx.Err() != nil {
		return core.User{}, core.Marker{}, false
	}
	if err == nil && plainID(u.ID) != plainID(t.user.ID) {
		err = fmt.Errorf("%w: it answered with another user", core.ErrUnavailable)
	}
	if err != nil {
		t.err = err
		return core.User{}, core.Marker{}, false
	}
	m, err := r.check(u)
	switch {
	case err == nil:
		return u, m, true
	case errors.Is(err, errNotExpired):
		t.extended = m.Expires
		t.skip = "was given more time"
	case errors.Is(err, errAdmin):
		t.skip = "has become an administrator"
	case errors.Is(err, core.ErrNotManaged):
		t.skip = "no longer has a valid marker"
	default:
		t.err = err
	}
	if t.skip != "" {
		r.log.Info("expired user left alone", append(attrs(t.user), "reason", t.skip)...)
	}
	return core.User{}, core.Marker{}, false
}

func (r *Reaper) disable(ctx context.Context, t *task) {
	u, m, ok := r.again(ctx, t)
	if !ok {
		return
	}
	disabled, err := u.Policy.IsDisabled()
	if err != nil {
		t.err = err
		return
	}
	if !disabled {
		policy := u.Policy
		policy.SetBool(core.FieldIsDisabled, true)
		ctx, cancel := finishing(ctx)
		defer cancel()
		if t.err = r.server.SetPolicy(ctx, u.ID, policy); t.err != nil {
			return
		}
		t.disabled = true
		r.log.Info("disabled expired user", attrs(u)...)
	}
	t.deletable = m.Action == core.ActionDelete
}

var errOutOfTime = errors.New("the user is disabled, but the removal ran out of time and is left for the next pass")

func (r *Reaper) removeAll(ctx context.Context, tasks []*task) {
	// In a fixed order, a few that always hang could keep the rest from their turn.
	rand.Shuffle(len(tasks), func(i, j int) { tasks[i], tasks[j] = tasks[j], tasks[i] }) //nolint:gosec // G404: not a secret.
	deadline := time.Now().Add(r.removeLimit)
	phase, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	each(phase, tasks, func(phase context.Context, t *task) { r.remove(ctx, phase, deadline, t) })
	if phase.Err() == nil || ctx.Err() != nil {
		return
	}
	for _, t := range tasks {
		if !t.removed && t.err == nil && t.skip == "" {
			t.disabled, t.err = true, errOutOfTime
		}
	}
}

// remove starts nothing once phase ends. A deletion in flight may outlive ctx,
// but not the deadline.
func (r *Reaper) remove(ctx, phase context.Context, deadline time.Time, t *task) {
	u, m, ok := r.again(phase, t)
	if !ok {
		return
	}
	if m.Action != core.ActionDelete {
		t.skip = "is now to be kept, disabled"
		return
	}
	disabled, err := u.Policy.IsDisabled()
	if err == nil && !disabled {
		err = errors.New("the user is enabled again, although their time is up")
	}
	if err != nil {
		t.err = err
		return
	}
	ctx, cancel := finishing(ctx)
	defer cancel()
	ctx, cancelDelete := context.WithDeadline(ctx, deadline)
	defer cancelDelete()
	// ErrNotFound is reliable here, unlike from GetUser.
	if err := r.server.DeleteUser(ctx, u.ID); err != nil && !errors.Is(err, core.ErrNotFound) {
		t.err = err
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.disabled, t.err = true, errOutOfTime
		}
		return
	}
	t.removed = true
	r.log.Info("removed expired user", attrs(u)...)
}

// settleMissing looks in the user list to tell users who are gone from a 404 that
// came from a proxy, which stays a failure.
func (r *Reaper) settleMissing(ctx context.Context, tasks []*task) {
	missing := func(t *task) bool { return errors.Is(t.err, core.ErrNotFound) }
	if !slices.ContainsFunc(tasks, missing) {
		return
	}
	users, err := r.server.ListUsers(ctx)
	if err != nil {
		return
	}
	for _, t := range tasks {
		listed := slices.ContainsFunc(users, func(u core.User) bool { return plainID(u.ID) == plainID(t.user.ID) })
		if missing(t) && !listed {
			t.err, t.disabled, t.skip = nil, false, "was already gone"
		}
	}
}

// finishing returns a context that outlives ctx by stopGrace, so that stopping
// does not cut off a change halfway.
func finishing(ctx context.Context) (context.Context, context.CancelFunc) {
	longer, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(stopGrace, cancel) })
	return longer, func() {
		stop()
		cancel()
	}
}

func printable(u core.User) User {
	return User{ID: core.SanitizeText(u.ID), Name: core.SanitizeText(u.Name)}
}

// plainID removes the differences between the ways to write one ID.
func plainID(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }
