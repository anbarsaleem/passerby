//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestSignOutAllDevices(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, other := x.create("traveller"), x.create("neighbour")

	// The other guest uses one of the same devices.
	_, sofa := s.onDevice(t, "shared sofa", g.Name, g.password)
	_, phone := s.onDevice(t, "phone", g.Name, g.password)
	_, neighbour := s.onDevice(t, "shared sofa", other.Name, other.password)
	if !s.alive(t, sofa) || !s.alive(t, phone) || !s.alive(t, neighbour) {
		t.Fatal("not everyone is signed in")
	}
	for _, device := range []string{"phone", "tablet"} {
		if status, _ := s.onDevice(t, device, g.Name, g.password); status != http.StatusForbidden {
			t.Errorf("a sign-in on the %s at the limit: status %d", device, status)
		}
	}
	before := s.user(t, g.ID).Policy

	x.run("sign-out", g.Name).fails(t, "--yes")
	var out struct {
		User  guestInfo
		Ended []object `json:"ended_sessions"`
	}
	x.json(&out, "sign-out", g.Name, "--yes")
	if len(out.Ended) != 2 || out.User.Disabled || !out.User.ExpiresAt.Equal(*g.ExpiresAt) {
		t.Errorf("sign-out = %+v", out)
	}
	for _, token := range []core.Secret{sofa, phone} {
		s.dead(t, token, "the token of a guest who was signed out")
	}
	if !s.alive(t, neighbour) || !s.alive(t, s.AdminToken) {
		t.Error("someone else was signed out")
	}
	for field, value := range before {
		if after := s.user(t, g.ID).Policy[field]; !sameJSON(t, value, after) {
			t.Errorf("%s changed from %s to %s", field, value, after)
		}
	}
	for _, device := range []string{"phone", "shared sofa"} {
		if status, token := s.onDevice(t, device, g.Name, g.password); status != http.StatusOK || !s.alive(t, token) {
			t.Errorf("signing in again on the %s: status %d", device, status)
		}
	}
	s.dead(t, sofa, "the old token after a new sign-in")

	// As if it had been killed halfway.
	s.editPolicy(t, g.ID, object{"IsDisabled": true})
	x.run("sign-out", g.Name, "--yes").fails(t, "unlock it first")
	if !s.loginCount(t, g.ID).disabled {
		t.Error("sign-out enabled a disabled guest")
	}
	x.run("unlock", g.Name, "--yes", "--by-hand").succeeds(t)
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusOK {
		t.Errorf("signing in after unlock: status %d", status)
	}
	x.run("sign-out", s.AdminName, "--yes").fails(t, "administrator")
}
