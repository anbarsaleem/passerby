package reaper

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
)

// startRun runs r until the test ends or stop is called. stop returns Run's error.
func startRun(t *testing.T, r *Reaper) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	t.Cleanup(cancel)
	return func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			return errors.New("Run did not stop")
		}
	}
}

func (e *env) passes() int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == "GET" && r.Path == "/Users" {
			n++
		}
	}
	return n
}

func TestRunWakesAtTheIntervalAndAtTheNextExpiry(t *testing.T) {
	e := newEnv(t)
	overdue := e.guest("overdue", -365*24*time.Hour, core.ActionDelete)
	soon := e.guest("soon", 20*time.Second, core.ActionDelete)
	stop := startRun(t, e.reaper())
	step := func(d time.Duration, passes int) {
		t.Helper()
		e.clock.Advance(d)
		e.clock.WaitForTimers(t, 1)
		if n := e.passes(); n != passes {
			t.Fatalf("%d passes at %v, want %d", n, e.clock.Now().Sub(start), passes)
		}
	}
	step(0, 1)
	if e.exists(overdue) {
		t.Error("a user who expired while the reaper was off is still there")
	}
	step(15*time.Second-1, 1)
	step(1, 2) // The interval.
	step(5*time.Second-1, 2)
	if !e.exists(soon) {
		t.Fatal("removed too early")
	}
	step(1, 3) // The expiry.
	if e.exists(soon) {
		t.Error("not removed at the expiry")
	}
	step(15*time.Second-1, 3)
	step(1, 4)
	if err := stop(); err != nil {
		t.Error(err)
	}
}

// jumpingClock can move the time without moving its timers, as sleep does.
type jumpingClock struct {
	*fakeclock.Clock
	jump atomic.Int64
}

func (c *jumpingClock) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.jump.Load())) }

func TestRunNoticesAClockThatJumpsForward(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 8*time.Hour, core.ActionDelete)
	clock := &jumpingClock{Clock: e.clock}
	startRun(t, New(e.client, clock, Options{}))
	e.clock.WaitForTimers(t, 1)
	clock.jump.Store(int64(9 * time.Hour))
	e.clock.Advance(defaultInterval)
	e.clock.WaitForTimers(t, 1)
	if e.exists(id) {
		t.Error("the user is still there one interval after the jump")
	}
}

func TestRunSurvivesAnOutageAndLogsItOnce(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 10*time.Second, core.ActionDelete)
	e.setTags(e.fake.AddUser("odd", "pw", false), "jellyttl.broken")
	var logged bytes.Buffer // Only read while Run waits or has stopped.
	stop := startRun(t, New(e.client, e.clock, Options{Log: slog.New(slog.NewTextHandler(&logged, nil))}))
	e.clock.WaitForTimers(t, 1)
	for range 3 {
		e.fake.Fail("GET", "/Users", 503)
	}
	for i := range 6 {
		e.clock.Advance(defaultInterval)
		e.clock.WaitForTimers(t, 1)
		if gone := !e.exists(id); gone != (i >= 3) {
			t.Fatalf("pass %d: gone is %v", i, gone)
		}
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
	text := logged.String()
	for want, n := range map[string]int{
		`level=WARN msg="cannot read the user list`:       1,
		`level=INFO msg="over: cannot read the user list`: 1,
		`malformed marker`: 1,
		`msg="disabled expired user" user=sam id=` + id: 1,
		`msg="removed expired user" user=sam id=` + id:  1,
	} {
		if got := strings.Count(text, want); got != n {
			t.Errorf("%q was logged %d times, want %d:\n%s", want, got, n, text)
		}
	}
	if strings.Contains(text, e.key.Reveal()) {
		t.Error("the credential was logged")
	}
}

func TestLogTextIsSanitized(t *testing.T) {
	e := newEnv(t)
	e.guest("sam", 0, core.ActionDelete)
	server := &hooked{Jellyfin: e.client}
	rename := func(u core.User) core.User { u.Name = "\x1b[31msam\nlevel=ERROR"; return u }
	server.listUsers = func(ctx context.Context) ([]core.User, error) {
		users, err := e.client.ListUsers(ctx)
		for i := range users {
			users[i] = rename(users[i])
		}
		return users, err
	}
	server.getUser = func(ctx context.Context, id string) (core.User, error) {
		u, err := e.client.GetUser(ctx, id)
		return rename(u), err
	}
	e.fake.Fail("DELETE", "/Users/*", 500)
	var names []string
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == "user" {
				names = append(names, a.Value.String())
			}
			return a
		},
	}))
	e.pass(New(server, e.clock, Options{Log: log}))
	if len(names) != 2 { // Disabled, then the failure.
		t.Errorf("%d names were logged", len(names))
	}
	for _, name := range names {
		if name != "sam level=ERROR" {
			t.Errorf("logged %q", name)
		}
	}
}

func TestStoppingLetsAChangeInFlightFinish(t *testing.T) {
	for _, during := range []string{"disable", "delete"} {
		e := newEnv(t)
		id := e.guest("sam", 0, core.ActionDelete)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		method, path := "POST", "/Users/*/Policy"
		if during == "delete" {
			method, path = "DELETE", "/Users/*"
		}
		e.fake.Before(method, path, func() { cancel(); time.Sleep(50 * time.Millisecond) })
		res, err := e.reaper().RunOnce(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v", during, err)
		}
		if during == "disable" {
			e.want(res, "", "sam", "", "")
			if !e.disabled(id) || e.count("DELETE", "/") != 0 {
				t.Error("disable: a new change was started after the stop")
			}
		} else {
			e.want(res, "sam", "", "", "")
		}
	}
}

func TestStoppingIsBoundedWhenTheServerHangs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.guest("sam", 0, core.ActionDelete)
	writing := make(chan struct{})
	server := &hooked{Jellyfin: e.client}
	server.setPolicy = func(ctx context.Context, _ string, _ core.Policy) error {
		close(writing)
		<-ctx.Done()
		return ctx.Err()
	}
	stop := startRun(t, New(server, e.clock, Options{}))
	<-writing
	began := time.Now()
	if err := stop(); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took < stopGrace-time.Second || took > stopGrace+3*time.Second {
		t.Errorf("stopping took %v", took)
	}
}

func TestHangingDeletionDoesNotKeepOthersFromBeingDisabled(t *testing.T) {
	e := newEnv(t)
	sam := e.guest("sam", 0, core.ActionDelete)
	kim := e.guest("kim", 5*time.Second, core.ActionDisable)
	var once sync.Once
	server := &hooked{Jellyfin: e.client}
	server.deleteUser = func(ctx context.Context, _ string) error {
		once.Do(func() { e.clock.Advance(10 * time.Second) }) // Kim expires meanwhile.
		<-ctx.Done()
		return ctx.Err()
	}
	r := New(server, e.clock, Options{})
	r.removeLimit = 100 * time.Millisecond
	stop := startRun(t, r)
	for limit := time.Now().Add(5 * time.Second); !e.disabled(kim); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the user who expired during the deletion still has access")
		}
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
	if !e.disabled(sam) {
		t.Error("the user whose deletion hangs has access")
	}
}
