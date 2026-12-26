package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/policy"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

func (e *env) sessionsOf(id string) int { return len(sessionsOf(e.fake.Sessions(), id)) }

func TestSignOut(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	other := e.addGuest(t, "kim", time.Hour)
	e.fake.EditPolicy(id, func(p *core.Policy) { p.SetInt(core.FieldMaxActiveSessions, 2) })
	e.fake.AddSession(other, "tablet")
	for _, device := range []string{"phone", "tv"} {
		if _, err := e.signIn(t, device, "pw"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.signIn(t, "phone", "pw"); err == nil {
		t.Fatal("the limit of devices does not hold")
	}
	before := e.user(t, id)
	r, err := e.SignOut(t.Context(), "SAM")
	if err != nil || len(r.Sessions) != 2 || r.Guest.Disabled || !r.Guest.Expires.Equal(start.Add(time.Hour)) {
		t.Fatalf("got %+v, %v", r, err)
	}
	if e.sessionsOf(id) != 0 || e.sessionsOf(other) != 1 {
		t.Errorf("%d and %d sessions are left", e.sessionsOf(id), e.sessionsOf(other))
	}
	if !samePolicy(before, e.user(t, id)) {
		t.Error("another setting was changed")
	}
	if _, err := e.signIn(t, "phone", "pw"); err != nil {
		t.Error(err)
	}
}

// beforeWrite runs f before the nth change of a policy from now on.
func (e *env) beforeWrite(n int, f func()) {
	if n > 1 {
		next := f
		f = func() { e.beforeWrite(n-1, next) }
	}
	e.fake.Before("POST", "/Users/*/Policy", f)
}

// TestSignOutRevokesLateSignIns: the server revokes the tokens before it stores
// "disabled", so a sign-in that is under way can get one that survives.
func TestSignOutRevokesLateSignIns(t *testing.T) {
	const schedule = `[{"DayOfWeek":"Monday","StartHour":8,"EndHour":17.5}]`
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.EditPolicy(id, func(p *core.Policy) { p.SetRaw(schedulesField, []byte(schedule)) })
	before := e.user(t, id)
	e.beforeWrite(2, func() {
		e.fake.AddSession(id, "phone")
		e.beforeWrite(1, func() { // Enabled for a moment, and still nobody gets in.
			if u := e.user(t, id); !isClosed(u.Policy) {
				t.Error("the guest could sign in between the two steps")
			}
		})
	})
	if _, err := e.SignOut(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if e.sessionsOf(id) != 0 || !samePolicy(before, e.user(t, id)) {
		t.Errorf("%d sessions are left, or the policy was changed", e.sessionsOf(id))
	}
}

// TestKilledWhileClosed: a guest without any allowed time is treated as disabled.
func TestKilledWhileClosed(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	before := e.user(t, id)
	closed := func(p *core.Policy) { p.SetRaw(schedulesField, closedSchedule) }
	e.fake.EditPolicy(id, closed)
	g, err := e.Show(t.Context(), id)
	if err != nil || !g.Disabled || !slices.Contains(g.Permissions, policy.Line{Label: "Account disabled", Value: "yes"}) {
		t.Errorf("shown as %+v, %v", g, err)
	}
	if _, err := e.SignOut(t.Context(), id); err == nil || !strings.Contains(err.Error(), "unlock it first") {
		t.Errorf("sign-out: %v", err)
	}
	if r, err := e.Unlock(t.Context(), id, true); err != nil || r.Guest.Disabled || !samePolicy(before, e.user(t, id)) {
		t.Errorf("unlock: %+v, %v", r, err)
	}

	e.fake.EditPolicy(id, closed)
	if r, err := e.Extend(t.Context(), id, ttlOf("1h")); err != nil || !r.StillDisabled || !r.Guest.Disabled {
		t.Errorf("extend: %+v, %v", r, err)
	}
	e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start.Add(-time.Hour)) })
	if r, err := e.Extend(t.Context(), id, ttlOf("1h")); err != nil || !r.Enabled || r.Guest.Disabled {
		t.Errorf("extend after the end: %+v, %v", r, err)
	}
}

func TestSignOutRefuses(t *testing.T) {
	disabled := setBool(core.FieldIsDisabled, true)
	for name, c := range map[string]struct {
		left time.Duration
		edit func(*core.Policy)
	}{
		"disabled by hand": {time.Hour, disabled},
		"locked": {time.Hour, func(p *core.Policy) {
			disabled(p)
			p.SetInt(core.FieldLoginAttemptsBeforeLockout, 10)
			p.SetInt(core.FieldInvalidLoginAttemptCount, 11)
		}},
		"time over":        {-time.Second, nil},
		"over in a moment": {20 * time.Second, nil},
	} {
		for _, late := range []bool{false, true} { // Late: only the last look before the change shows it.
			e := newEnv(t)
			id := e.addGuest(t, "sam", time.Hour)
			change := func() {
				e.fake.EditPolicy(id, func(p *core.Policy) {
					mark(p, start.Add(c.left))
					if c.edit != nil {
						c.edit(p)
					}
				})
			}
			if late {
				e.fake.Before("GET", "/Users/"+id, change)
			} else {
				change()
			}
			before := e.writes()
			_, err := e.SignOut(t.Context(), id)
			if _, ok := errors.AsType[RefusedError](err); !ok || e.writes() != before {
				t.Errorf("%s, late %v: %v", name, late, err)
			}
		}
	}
}

// TestSignOutInterruptedAnywhere: the guest is either signed out and enabled, or
// the error says that they may be disabled and Unlock finishes the job.
func TestSignOutInterruptedAnywhere(t *testing.T) {
	setup := func(t *testing.T) (*env, *front, string, string) {
		fake := fakejellyfin.New(t)
		f := newFront(t, fake)
		e := newEnvAt(t, fake, f.URL)
		id, other := e.addGuest(t, "sam", time.Hour), e.addGuest(t, "kim", time.Hour)
		fake.AddSession(id, "phone")
		fake.AddSession(id, "tv")
		fake.AddSession(other, "tablet")
		return e, f, id, other
	}
	e, f, id, _ := setup(t)
	f.arm(-1, "", nil)
	if _, err := e.SignOut(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	steps, _ := f.state()
	for at := range steps {
		for _, mode := range []string{"refused", "broken", "lost", "garbage", "swallowed", "swallows all", "ctrl-c before", "ctrl-c after"} {
			e, f, id, other := setup(t)
			before, otherBefore := e.user(t, id), e.user(t, other)
			ctx, cancel := context.WithCancel(t.Context())
			f.arm(at, mode, cancel)
			_, err := e.SignOut(ctx, id)
			cancel()
			f.arm(-1, "", nil)

			after := e.user(t, id)
			off, _ := after.Policy.IsDisabled()
			off = off || isClosed(after.Policy)
			told := strings.HasPrefix(mode, "swallow") || err != nil && strings.Contains(err.Error(), "jellyttl unlock "+id)
			switch {
			case off && (err == nil || !told || errors.Is(err, context.Canceled)):
				t.Errorf("step %d, %s: the guest is disabled, and the error is %v", at, mode, err)
			case off:
				if _, err := e.Unlock(t.Context(), id, true); err != nil {
					t.Errorf("step %d, %s: cannot finish: %v", at, mode, err)
				}
				if e.sessionsOf(id) != 0 {
					t.Errorf("step %d, %s: disabled with sessions", at, mode)
				}
			case err != nil && e.sessionsOf(id) == 0 && !strings.Contains(err.Error(), "sign"):
				t.Errorf("step %d, %s: %v", at, mode, err)
			case err == nil && e.sessionsOf(id) != 0:
				t.Errorf("step %d, %s: success, but the guest is signed in", at, mode)
			}
			after = e.user(t, id)
			after.Policy.SetInt(core.FieldInvalidLoginAttemptCount, 0)
			if !samePolicy(before, after) || !samePolicy(otherBefore, e.user(t, other)) || e.sessionsOf(other) != 1 {
				t.Errorf("step %d, %s: something else was changed", at, mode)
			}
		}
	}
}

// TestSignOutWhenOthersInterfere: after disabling, only an unchanged guest is
// enabled again.
func TestSignOutWhenOthersInterfere(t *testing.T) {
	for name, c := range map[string]struct {
		change   func(e *env, id string)
		disabled bool
		want     string
	}{
		"time over": {func(e *env, id string) { e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start) }) }, true, "its time ran out"},
		"no marker": {func(e *env, id string) { e.fake.EditPolicy(id, func(p *core.Policy) { _ = marker.Remove(p) }) }, true, "left as it is"},
		"enabled":   {func(e *env, id string) { e.fake.EditPolicy(id, setBool(core.FieldIsDisabled, false)) }, false, "may still be signed in"},
		"extended": {func(e *env, id string) {
			e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start.Add(2*time.Hour)) })
		},
			false, ""},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		e.fake.AddSession(id, "phone")
		e.fake.Before("POST", "/Users/*/Policy", func() {
			e.fake.Before("GET", "/Users/"+id, func() { c.change(e, id) })
		})
		_, err := e.SignOut(t.Context(), id)
		if off, _ := e.user(t, id).Policy.IsDisabled(); off != c.disabled || (err != nil) != (c.want != "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: disabled %v, %v", name, off, err)
		}
		if errors.Is(err, core.ErrNotManaged) {
			t.Errorf("%s: the error means that nothing was changed", name)
		}
	}

	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.Before("POST", "/Users/*/Policy", func() {
		e.fake.Before("GET", "/Users/"+id, func() { e.fake.RemoveUser(id) })
	})
	if _, err := e.SignOut(t.Context(), id); err == nil || !strings.Contains(err.Error(), "deleted at the same moment") {
		t.Errorf("deleted: %v", err)
	}

	// Disabled by someone else right after it was enabled: that must stay.
	e = newEnv(t)
	id = e.addGuest(t, "sam", time.Hour)
	e.beforeWrite(4, func() {
		e.fake.Before("GET", "/Users/"+id, func() { e.fake.EditPolicy(id, setBool(core.FieldIsDisabled, true)) })
	})
	_, err := e.SignOut(t.Context(), id)
	if off, _ := e.user(t, id).Policy.IsDisabled(); !off || err == nil || !strings.Contains(err.Error(), "disabled again") {
		t.Errorf("disabled again: %v, %v", off, err)
	}
}
