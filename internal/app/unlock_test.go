package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/jellyfin"
	"github.com/anbarsaleem/jellyttl/internal/marker"
)

func (e *env) signIn(t *testing.T, device, password string) (core.Secret, error) {
	t.Helper()
	client, err := jellyfin.New(jellyfin.Options{BaseURL: e.fake.URL(), DeviceID: device})
	if err != nil {
		t.Fatal(err)
	}
	in, err := client.SignInWithPassword(t.Context(), "sam", core.NewSecret(password))
	return in.Token, err
}

// lockSam adds a guest and types wrong passwords until the server locks them.
func (e *env) lockSam(t *testing.T, left time.Duration) string {
	t.Helper()
	id := e.addGuest(t, "sam", left)
	e.fake.EditPolicy(id, func(p *core.Policy) { p.SetInt(core.FieldLoginAttemptsBeforeLockout, 3) })
	for range 3 {
		if _, err := e.signIn(t, "phone", "wrong"); !errors.Is(err, core.ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	return id
}

func TestUnlock(t *testing.T) {
	e := newEnv(t)
	id := e.lockSam(t, time.Hour)
	if g, err := e.Show(t.Context(), id); err != nil || !g.Locked || !g.Disabled {
		t.Fatalf("got %+v, %v", g, err)
	}
	before := e.user(t, id)
	r, err := e.Unlock(t.Context(), "SAM", false)
	if err != nil || !r.WasLocked || r.Guest.Locked || r.Guest.Disabled || !r.Guest.Expires.Equal(start.Add(time.Hour)) {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := e.signIn(t, "phone", "wrong"); !errors.Is(err, core.ErrUnauthorized) {
		t.Error(err)
	}
	if _, err := e.signIn(t, "phone", "pw"); err != nil {
		t.Errorf("one more wrong password locked the guest again: %v", err)
	}
	// Nothing else has changed.
	before.Policy.SetBool(core.FieldIsDisabled, false)
	before.Policy.SetInt(core.FieldInvalidLoginAttemptCount, 0)
	if !samePolicy(before, e.user(t, id)) {
		t.Error("unlock changed another setting")
	}
}

func TestUnlockRefuses(t *testing.T) {
	disabled := setBool(core.FieldIsDisabled, true)
	for name, c := range map[string]struct {
		left   time.Duration
		edit   func(*core.Policy)
		byHand bool
		want   string
	}{
		"by hand":             {time.Hour, disabled, false, "not locked by wrong passwords"},
		"no lockout set":      {time.Hour, func(p *core.Policy) { disabled(p); p.SetInt(core.FieldInvalidLoginAttemptCount, 9) }, false, "not locked by wrong passwords"},
		"not disabled":        {time.Hour, nil, true, "is not locked"},
		"time over":           {-time.Second, disabled, true, "time"},
		"time over in moment": {20 * time.Second, disabled, true, "time"},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", c.left)
		if c.edit != nil {
			e.fake.EditPolicy(id, c.edit)
		}
		before := e.writes()
		_, err := e.Unlock(t.Context(), id, c.byHand)
		if _, ok := errors.AsType[RefusedError](err); !ok || !strings.Contains(err.Error(), c.want) || e.writes() != before {
			t.Errorf("%s: %v", name, err)
		}
	}

	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.EditPolicy(id, disabled)
	if r, err := e.Unlock(t.Context(), id, true); err != nil || r.WasLocked || r.Guest.Disabled {
		t.Errorf("by hand, confirmed: %+v, %v", r, err)
	}
}

// TestUnlockReadsAgain: only what the server says right before the change counts.
func TestUnlockReadsAgain(t *testing.T) {
	for name, edit := range map[string]func(*core.Policy){
		"promoted":  setBool(core.FieldIsAdministrator, true),
		"no marker": func(p *core.Policy) { _ = marker.Remove(p) },
		"time over": func(p *core.Policy) { mark(p, start) },
	} {
		e := newEnv(t)
		id := e.lockSam(t, time.Hour)
		e.fake.Before("GET", "/Users/"+id, func() { e.fake.EditPolicy(id, edit) })
		before := e.writes()
		if _, err := e.Unlock(t.Context(), id, true); err == nil || e.writes() != before {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnlockThatFails(t *testing.T) {
	unsure := func(err error) bool { _, ok := errors.AsType[*UnsureError](err); return ok }
	for name, c := range map[string]struct {
		prepare func(e *env, id string, cancel context.CancelFunc)
		ok      func(error) bool
	}{
		"lost answer": {func(e *env, _ string, _ context.CancelFunc) { e.fake.DropAnswer("POST", "/Users/*/Policy") }, unsure},
		"refused": {func(e *env, _ string, _ context.CancelFunc) {
			e.fake.Fail("POST", "/Users/*/Policy", http.StatusBadGateway)
		}, unsure},
		"disabled again": {func(e *env, id string, _ context.CancelFunc) {
			e.fake.Before("POST", "/Users/*/Policy", func() {
				e.fake.Before("GET", "/Users/*", func() { e.fake.EditPolicy(id, setBool(core.FieldIsDisabled, true)) })
			})
		}, func(err error) bool { return strings.Contains(err.Error(), "disabled again") }},
		"another end": {func(e *env, id string, _ context.CancelFunc) {
			e.fake.Before("POST", "/Users/*/Policy", func() {
				e.fake.Before("GET", "/Users/*", func() { e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start) }) })
			})
		}, func(err error) bool { return strings.Contains(err.Error(), "changed by someone else") }},
		"cancelled": {func(e *env, _ string, cancel context.CancelFunc) {
			e.fake.Before("POST", "/Users/*/Policy", cancel)
			e.fake.Delay("POST", "/Users/*/Policy", time.Second)
		}, unsure},
	} {
		e := newEnv(t)
		id := e.lockSam(t, time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		c.prepare(e, id, cancel)
		if _, err := e.Unlock(ctx, id, false); err == nil || !c.ok(err) || errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", name, err)
		}
		cancel()
	}
}

func TestLockedIsOnlyForLockouts(t *testing.T) {
	for name, c := range map[string]struct {
		count, limit int
		left         time.Duration
		disabled     bool
		want         bool
	}{
		"lockout":                {11, 10, time.Hour, true, true},
		"at the limit":           {10, 10, time.Hour, true, true},
		"by hand":                {9, 10, time.Hour, true, false},
		"lockout is off":         {11, -1, time.Hour, true, false},
		"not disabled":           {11, 10, time.Hour, false, false},
		"disabled as time's out": {11, 10, -time.Hour, true, false},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", c.left)
		e.fake.EditPolicy(id, func(p *core.Policy) {
			p.SetInt(core.FieldInvalidLoginAttemptCount, c.count)
			p.SetInt(core.FieldLoginAttemptsBeforeLockout, c.limit)
			p.SetBool(core.FieldIsDisabled, c.disabled)
		})
		if g, err := e.Show(t.Context(), id); err != nil || g.Locked != c.want {
			t.Errorf("%s: locked %v, %v", name, g.Locked, err)
		}
	}
}

func TestExtendAndLockouts(t *testing.T) {
	e := newEnv(t)
	id := e.lockSam(t, time.Hour)
	if r, err := e.Extend(t.Context(), id, ttlOf("1h")); err != nil || !r.StillDisabled || !r.Guest.Locked {
		t.Errorf("got %+v, %v", r, err)
	}
	// Extending enables an expired user, and must not leave them one step from a lockout.
	e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start.Add(-time.Hour)) })
	if r, err := e.Extend(t.Context(), id, ttlOf("1h")); err != nil || !r.Enabled {
		t.Errorf("got %+v, %v", r, err)
	}
	if n, err := e.user(t, id).Policy.Int(core.FieldInvalidLoginAttemptCount); err != nil || n != 0 {
		t.Errorf("count %d, %v", n, err)
	}
}
