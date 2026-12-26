package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
)

func TestExtend(t *testing.T) {
	disabled := setBool(core.FieldIsDisabled, true)
	for name, c := range map[string]struct {
		left                   time.Duration // Before.
		edit                   func(*core.Policy)
		limit                  TimeLimit
		want                   time.Duration // From now, zero if refused.
		enabled, stillDisabled bool
	}{
		"adds to the expiry":      {left: 5 * time.Hour, limit: ttlOf("2h"), want: 7 * time.Hour},
		"adds to now if expired":  {left: -5 * time.Hour, limit: ttlOf("2h"), want: 2 * time.Hour},
		"until may shorten":       {left: 5 * time.Hour, limit: TimeLimit{Until: "2030-01-01 13:00"}, want: time.Hour},
		"maximum counts from now": {left: 89 * 24 * time.Hour, limit: ttlOf("2d")},
		"up to the maximum":       {left: 89 * 24 * time.Hour, limit: ttlOf("1d"), want: 90 * 24 * time.Hour},
		"higher maximum":          {left: 89 * 24 * time.Hour, limit: TimeLimit{TTL: "2d", Maximum: "100d"}, want: 91 * 24 * time.Hour},
		"expired and disabled":    {left: -time.Hour, edit: disabled, limit: ttlOf("1h"), want: time.Hour, enabled: true},
		"disabled by an admin":    {left: time.Hour, edit: disabled, limit: ttlOf("1h"), want: 2 * time.Hour, stillDisabled: true},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", c.left)
		e.fake.EditPolicy(id, func(p *core.Policy) {
			p.SetInt(core.FieldRemoteClientBitrateLimit, 1234)
			if c.edit != nil {
				c.edit(p)
			}
		})
		before := e.user(t, id)
		got, err := e.Extend(t.Context(), "sam", c.limit)
		u := e.user(t, id)
		if c.want == 0 {
			if _, ok := errors.AsType[InputError](err); !ok || !samePolicy(before, u) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		m, err := managed(u)
		if err != nil || !m.Expires.Equal(start.Add(c.want)) || !got.Guest.Expires.Equal(m.Expires) || !got.Previous.Equal(start.Add(c.left)) {
			t.Errorf("%s: marker %+v, result %+v, %v", name, m, got, err)
		}
		if off, _ := u.Policy.IsDisabled(); off != c.stillDisabled || got.StillDisabled != c.stillDisabled || got.Enabled != c.enabled {
			t.Errorf("%s: disabled %v, result %+v", name, off, got)
		}
		if n, _ := u.Policy.Int(core.FieldRemoteClientBitrateLimit); n != 1234 {
			t.Errorf("%s: another setting was lost", name)
		}
	}
}

func samePolicy(a, b core.User) bool {
	x, _ := a.Policy.JSON()
	y, _ := b.Policy.JSON()
	return string(x) == string(y)
}

func TestExtendRacingTheReaper(t *testing.T) {
	for name, c := range map[string]struct {
		left time.Duration
		race func(e *env, id string)
		fail bool
	}{
		"nothing happens":    {left: 30 * time.Second},
		"disable, near":      {left: 30 * time.Second, race: overwrite, fail: true},
		"disable, past":      {left: -time.Hour, race: overwrite, fail: true},
		"delete":             {left: time.Second, race: func(e *env, id string) { e.fake.RemoveUser(id) }, fail: true},
		"only disabled flag": {left: 0, race: func(e *env, id string) { e.fake.EditPolicy(id, setBool(core.FieldIsDisabled, true)) }, fail: true},
	} {
		e := newEnv(t)
		e.Service = New(e.conn, e.clock) // The clock stands still, so Extend waits.
		id := e.addGuest(t, "sam", c.left)
		done := make(chan error, 1)
		go func() { _, err := e.Extend(t.Context(), id, ttlOf("1h")); done <- err }()
		e.clock.WaitForTimers(t, 1)
		if c.race != nil {
			c.race(e, id)
		}
		e.clock.Advance(raceDelay)
		if err := <-done; (err != nil) != c.fail {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Far from the expiry there is no reason to wait.
	e := newEnv(t)
	e.Service = New(e.conn, e.clock)
	id := e.addGuest(t, "sam", time.Minute)
	if _, err := e.Extend(t.Context(), id, ttlOf("1h")); err != nil {
		t.Error(err)
	}
}

// overwrite is a reaper that writes what it read before the extension.
func overwrite(e *env, id string) {
	e.fake.EditPolicy(id, func(p *core.Policy) {
		mark(p, start)
		p.SetBool(core.FieldIsDisabled, true)
	})
}

func TestExtendReadsBack(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.Before("POST", "/Users/*/Policy", func() {
		e.fake.Before("GET", "/Users/*", func() { e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start) }) })
	})
	if _, err := e.Extend(t.Context(), id, ttlOf("1h")); err == nil || !strings.Contains(err.Error(), "did not stick") {
		t.Errorf("got %v", err)
	}
}

func TestRevoke(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	other := e.addGuest(t, "kim", time.Hour)
	tv := e.fake.AddSession(id, "TV")
	e.fake.AddSession(other, "Phone")
	r, err := e.Revoke(t.Context(), "SAM")
	if err != nil || r.ID != id || r.Name != "sam" || len(r.Sessions) != 1 || r.Sessions[0].ID != tv.ID {
		t.Errorf("got %+v, %v", r, err)
	}
	if _, ok := e.fake.User(id); ok {
		t.Error("the user is still there")
	}
	e.user(t, other)
}

func TestRevokeDisablesFirst(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.AddSession(id, "TV")
	e.fake.Fail("GET", "/Sessions", http.StatusInternalServerError)
	e.fake.Fail("DELETE", "/Users/*", http.StatusInternalServerError)
	_, err := e.Revoke(t.Context(), id)
	if err == nil || !strings.Contains(err.Error(), "not deleted") {
		t.Errorf("got %v", err)
	}
	if off, _ := e.user(t, id).Policy.IsDisabled(); !off {
		t.Error("the user can still sign in")
	}
	// Trying again finishes the job, and the lost list of sessions is only a warning.
	e.fake.Fail("GET", "/Sessions", http.StatusInternalServerError)
	if r, err := e.Revoke(t.Context(), id); err != nil || len(r.Warnings) != 1 || !r.SessionsUnknown {
		t.Errorf("got %+v, %v", r, err)
	}
}

func TestRevokeChecksAgainBeforeDeleting(t *testing.T) {
	for name, edit := range map[string]func(*core.Policy){
		"promoted":  setBool(core.FieldIsAdministrator, true),
		"no marker": func(p *core.Policy) { _ = marker.Remove(p) },
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		e.fake.Before("POST", "/Users/*/Policy", func() {
			e.fake.Before("GET", "/Users/*", func() { e.fake.EditPolicy(id, edit) })
		})
		if _, err := e.Revoke(t.Context(), id); err == nil {
			t.Errorf("%s: no error", name)
		}
		e.user(t, id)
	}
}

func TestRevokeWhenTheReaperIsFaster(t *testing.T) {
	for _, path := range []string{"GET", "DELETE"} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		e.fake.Before("POST", "/Users/*/Policy", func() {
			e.fake.Before(path, "/Users/*", func() { e.fake.RemoveUser(id) })
		})
		if _, err := e.Revoke(t.Context(), id); err != nil {
			t.Errorf("before %s: %v", path, err)
		}
	}
}

func TestInterruptedRevokeSaysWhatHappened(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	e.fake.Before("DELETE", "/Users/*", cancel)
	e.fake.Delay("DELETE", "/Users/*", time.Second)
	_, err := e.Revoke(ctx, id)
	// The command line shows only "interrupted" for a cancelled context.
	if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), id) {
		t.Errorf("got %v", err)
	}
}

func TestRevokeWithALostAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(*env)
		want    string
	}{
		"deleted":     {func(e *env) { e.fake.DropAnswer("DELETE", "/Users/*") }, ""},
		"still there": {func(e *env) { e.fake.Fail("DELETE", "/Users/*", http.StatusBadGateway) }, "was not deleted"},
		"cannot check": {func(e *env) {
			e.fake.DropAnswer("DELETE", "/Users/*")
			e.fake.Before("DELETE", "/Users/*", func() { e.fake.Fail("GET", "/Users", http.StatusBadGateway) })
		}, "may not have been deleted"},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		c.prepare(e)
		r, err := e.Revoke(t.Context(), id)
		if c.want == "" {
			if err != nil || r.ID != id {
				t.Errorf("%s: %+v, %v", name, r, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
