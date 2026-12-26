//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/anbarsaleem/passerby/internal/core"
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
	signedIn := 2
	if s.is1011() {
		signedIn = 1 // There a device counts only for the last user who signed in on it.
	} else {
		for _, device := range []string{"phone", "tablet"} {
			if status, _ := s.onDevice(t, device, g.Name, g.password); status != http.StatusForbidden {
				t.Errorf("a sign-in on the %s at the limit: status %d", device, status)
			}
		}
	}
	before := s.user(t, g.ID).Policy

	x.run("sign-out", g.Name).fails(t, "--yes")
	var out struct {
		User  guestInfo
		Ended []object `json:"ended_sessions"`
	}
	x.json(&out, "sign-out", g.Name, "--yes")
	if len(out.Ended) != signedIn || out.User.Disabled || !out.User.ExpiresAt.Equal(*g.ExpiresAt) {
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

// TestSignOutDuringSignIns: no token from before the guest was enabled again may
// work, also not one whose sign-in was under way when the guest was disabled.
func TestSignOutDuringSignIns(t *testing.T) {
	const clients, rounds = 4, 5
	s := Start(t)
	x := signedInTool(t, s)
	g := x.create("restless")
	s.editPolicy(t, g.ID, object{
		"MaxActiveSessions": 0,
		"AccessSchedules":   []any{object{"DayOfWeek": "Everyday", "StartHour": 0, "EndHour": 24}},
	})
	old, later := 0, 0
	for round := range rounds {
		// One client signs in again and again. What it got before it was last refused
		// is from before the guest was enabled, the rest is from after that.
		var before, after [clients][]core.Secret
		var ready, all sync.WaitGroup
		stop := make(chan struct{})
		for c := range clients {
			ready.Add(1)
			started := sync.OnceFunc(ready.Done)
			all.Go(func() {
				defer started()
				for i := 0; ; i++ {
					status, token := s.onDevice(t, fmt.Sprintf("device %d-%d-%d", round, c, i), g.Name, g.password)
					switch status {
					case http.StatusOK:
						after[c] = append(after[c], token)
					case http.StatusForbidden:
						before[c] = append(before[c], after[c]...)
						after[c] = nil
					default:
						t.Errorf("signing in: status %d", status)
					}
					started()
					select {
					case <-stop:
						return
					default:
					}
				}
			})
		}
		ready.Wait()
		x.run("sign-out", g.Name, "--yes").succeeds(t)
		close(stop)
		all.Wait()
		for c := range clients {
			if len(before[c]) == 0 {
				t.Errorf("round %d: client %d was never refused, so this tested nothing", round, c)
			}
			old, later = old+len(before[c]), later+len(after[c])
			for _, token := range before[c] {
				if s.alive(t, token) {
					t.Errorf("round %d: a token from before the end of the sign-out still works", round)
				}
			}
			for _, token := range after[c] {
				if !s.alive(t, token) {
					t.Errorf("round %d: a token from after the sign-out does not work", round)
				}
			}
		}
	}
	t.Logf("%d tokens from before, %d from after", old, later)
	var schedules []object
	if err := json.Unmarshal(s.user(t, g.ID).Policy["AccessSchedules"], &schedules); err != nil || len(schedules) != 1 ||
		schedules[0]["StartHour"] != 0.0 || schedules[0]["EndHour"] != 24.0 {
		t.Errorf("the allowed times are now %v, %v", schedules, err)
	}
}
