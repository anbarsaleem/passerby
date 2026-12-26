//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/anbarsaleem/passerby/internal/core"
)

type loginCount struct {
	disabled bool
	count    string
}

func (s *Server) loginCount(t *testing.T, id string) loginCount {
	t.Helper()
	p := s.user(t, id).Policy
	return loginCount{string(p["IsDisabled"]) == "true", string(p["InvalidLoginAttemptCount"])}
}

func TestUnlockAfterWrongPasswords(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, token := x.signedInGuest("forgetful")
	wrong := core.NewSecret("wrong")
	before := s.user(t, g.ID).Policy

	if s.is1011() { // It counts, but never locks.
		for i := range 12 {
			if status := s.tryPassword(t, g.Name, wrong); status != http.StatusUnauthorized {
				t.Fatalf("wrong password %d: status %d", i+1, status)
			}
		}
		if got := s.loginCount(t, g.ID); got != (loginCount{false, "12"}) || !s.alive(t, token) {
			t.Errorf("after 12 wrong passwords: %+v", got)
		}
		return
	}
	for i := 1; !s.loginCount(t, g.ID).disabled; i++ {
		if status := s.tryPassword(t, g.Name, wrong); status != http.StatusUnauthorized || i > 10 {
			t.Fatalf("wrong password %d: status %d", i, status)
		}
	}
	s.dead(t, token, "a locked guest's token")
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusForbidden {
		t.Errorf("the right password of a locked guest: status %d", status)
	}
	var shown struct{ Locked, Disabled bool }
	if x.json(&shown, "show", g.ID); !shown.Locked || !shown.Disabled {
		t.Errorf("show = %+v", shown)
	}
	x.run("extend", g.ID, "--ttl", "1h").succeeds(t)
	if !s.loginCount(t, g.ID).disabled {
		t.Error("extending unlocked the guest")
	}

	x.run("unlock", g.Name).fails(t, "--yes")
	x.run("unlock", g.Name, "--yes").succeeds(t)
	if got := s.loginCount(t, g.ID); got != (loginCount{false, "0"}) {
		t.Errorf("after unlock: %+v", got)
	}
	if !s.alive(t, token) {
		t.Error("a lockout ended the guest's sign-in for good")
	}
	if status := s.tryPassword(t, g.Name, wrong); status != http.StatusUnauthorized {
		t.Errorf("one more wrong password: status %d", status)
	}
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusOK {
		t.Errorf("signing in after unlock and one more wrong password: status %d", status)
	}
	after := s.user(t, g.ID).Policy
	for field, value := range before {
		if field != "BlockedTags" && !sameJSON(t, value, after[field]) { // Extended above.
			t.Errorf("%s changed from %s to %s", field, value, after[field])
		}
	}
	x.run("unlock", g.Name, "--yes").fails(t, "not locked")
	x.run("unlock", s.AdminName, "--yes", "--by-hand").fails(t, "administrator")
}

// TestDisabledByHandIsNoLockout: the server must not count wrong passwords while
// a user is disabled, or anyone could make it look like a lockout.
func TestDisabledByHandIsNoLockout(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g := x.create("suspended")
	s.editPolicy(t, g.ID, object{"IsDisabled": true})
	for range 12 {
		s.tryPassword(t, g.Name, core.NewSecret("wrong"))
	}
	if got := s.loginCount(t, g.ID); got != (loginCount{true, "0"}) {
		t.Errorf("after wrong passwords: %+v", got)
	}
	x.run("unlock", g.Name, "--yes").fails(t, "--by-hand")
	if !s.loginCount(t, g.ID).disabled {
		t.Error("the guest was enabled")
	}
	x.run("unlock", g.Name, "--yes", "--by-hand").succeeds(t)
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusOK {
		t.Errorf("signing in: status %d", status)
	}
}
