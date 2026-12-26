//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// streamsNeedSignIn is false because Jellyfin sends /Videos/{id}/stream to anyone
// who knows the ID of the item. The guard is meant to close this gap: run these
// tests through it, and set this to true.
const streamsNeedSignIn = false

func (s *Server) checkOpenStream(t *testing.T) {
	t.Helper()
	for _, path := range []string{"/stream?static=true", "/stream.mp4?static=true"} {
		status, data := s.anonymous(t, http.MethodGet, "/Videos/"+s.Movie+path)
		if open := status == http.StatusOK && isMP4(data); open == streamsNeedSignIn {
			t.Errorf("GET /Videos/{id}%s without a sign-in: status %d, %d bytes", path, status, len(data))
		}
	}
}

func TestStreamsWithoutSignIn(t *testing.T) { Start(t).checkOpenStream(t) }

// hasNoAccess tries every way back in.
func (s *Server) hasNoAccess(t *testing.T, g guest, token core.Secret, stream hls) {
	t.Helper()
	s.dead(t, token, "the guest's token")
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Errorf("signing in again: status %d", status)
	}
	// The first segments were sent before, the last one was not.
	for _, path := range append([]string{stream.master}, stream.segments...) {
		if status, _ := s.anonymous(t, http.MethodGet, path); status != http.StatusUnauthorized {
			t.Errorf("the stream goes on: status %d", status)
		}
	}
	if left := s.sessions(t, g.ID); len(left) != 0 {
		t.Errorf("sessions left: %+v", left)
	}
}

func TestExpiry(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	for _, action := range []string{"delete", "disable"} {
		t.Run(action, func(t *testing.T) {
			x := *x
			x.t = t
			g, token := x.signedInGuest("until "+action, "--on-expiry", action)
			stream := s.openHLS(t, token, g.ID)
			if status, _ := s.anonymous(t, http.MethodGet, stream.segments[0]); status != http.StatusOK {
				t.Fatalf("segment: status %d", status)
			}
			s.expect(t, token, http.MethodPost, "/Sessions/Playing", stream.play, http.StatusNoContent)
			approved, unfinished := s.startQuickConnect(t), s.startQuickConnect(t)
			s.expect(t, token, http.MethodPost, "/QuickConnect/Authorize?code="+approved.Code, nil, http.StatusOK)

			x.run("reap").succeeds(t)
			x.ahead(2*time.Hour).run("reap", "--dry-run").succeeds(t)
			x.wrongClock(2*time.Hour).run("reap").fails(t, "clocks")
			if !s.alive(t, token) {
				t.Fatal("the guest lost access too early")
			}
			later := x.ahead(2 * time.Hour)
			later.run("reap").succeeds(t)

			s.hasNoAccess(t, g, token, stream)
			s.quickConnectIsUseless(t, approved)
			s.expect(t, token, http.MethodPost, "/QuickConnect/Authorize?code="+unfinished.Code, nil, http.StatusUnauthorized)
			s.checkOpenStream(t)
			if s.exists(t, g.ID) != (action == "disable") {
				t.Fatal("the account was not dealt with as asked")
			}
			if action == "delete" {
				return
			}

			later.run("reap").succeeds(t) // Again, with nothing to do.
			var extended struct {
				Enabled bool `json:"enabled_again"`
			}
			later.json(&extended, "extend", g.ID, "--ttl", "1h")
			later.run("reap").succeeds(t)
			if !extended.Enabled || !s.alive(t, s.SignIn(t, g.Name, g.password)) {
				t.Error("the guest cannot sign in after an extension")
			}
			s.dead(t, token, "the token from before the expiry")
			s.quickConnectIsUseless(t, approved)
		})
	}
}

// quickConnectIsUseless: the server makes the token when the request is approved
// and keeps handing out that same one, even if it has been revoked.
func (s *Server) quickConnectIsUseless(t *testing.T, q quickConnect) {
	t.Helper()
	if status, token := s.finishQuickConnect(t, q); status == http.StatusOK {
		s.dead(t, token, "the token from Quick Connect")
	}
}

func TestReapLeavesOthersAlone(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	password := core.NewSecret("robin-password")
	robin := s.newUser(t, "robin", password, true)
	casey := s.newUser(t, "casey", password, false)
	marked := s.newUser(t, "marked admin", password, true)
	s.editPolicy(t, marked.ID, object{"BlockedTags": []string{"passerby.v1.exp=1700000000.act=delete.by="}})
	s.editPolicy(t, casey.ID, object{"BlockedTags": []string{"horror"}, "MaxParentalRating": 12, "EnableContentDownloading": false})

	var admin account
	s.get(t, "/Users/Me", &admin)
	before := map[string]account{}
	for _, id := range []string{admin.ID, robin.ID, casey.ID, marked.ID} {
		before[id] = s.user(t, id)
	}
	token := s.SignIn(t, casey.Name, password)
	for i := range 10 {
		g := x.create("short stay")
		x.ahead(time.Duration(i+2) * time.Hour).run("reap").succeeds(t)
		if s.exists(t, g.ID) {
			t.Fatal("the guest was not removed")
		}
	}
	for id, was := range before {
		if now := s.user(t, id); !sameJSON(t, was.Policy, now.Policy) || now.Name != was.Name {
			t.Errorf("%s changed from %s to %s", was.Name, toJSON(t, was.Policy), toJSON(t, now.Policy))
		}
	}
	if !s.alive(t, token) || !s.alive(t, s.AdminToken) {
		t.Error("someone else was signed out")
	}
}

// TestRealTime waits for a real expiry. The shortest limit is a minute, so the
// guest is made by a tool whose clock is behind.
func TestRealTime(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, token := x.ahead(-56*time.Second).signedInGuest("in a hurry", "--ttl", "1m")
	x.run("reap").succeeds(t)
	if !s.alive(t, token) {
		t.Fatal("removed too early")
	}
	for s.exists(t, g.ID) {
		if time.Since(*g.ExpiresAt) > 5*time.Second {
			t.Fatal("not removed in time")
		}
		time.Sleep(250 * time.Millisecond)
		x.run("reap").succeeds(t)
	}
	if early := time.Until(*g.ExpiresAt); early > 0 {
		t.Errorf("removed %s early", early)
	}
	s.dead(t, token, "the guest's token")
}
