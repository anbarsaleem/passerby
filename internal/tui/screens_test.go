package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/policy"
)

// examplePassword is made up.
const examplePassword = "abcdefghjknprstuwxyzab"

const exampleWarning = "no health address is saved for this server, so passerby cannot tell whether expired users are removed: " +
	"nobody is removed unless \"passerby serve\" or \"passerby reap\" runs"

// watchLines is what policy.Describe says about an ordinary guest.
func watchLines() []policy.Line {
	yes := map[string]string{
		"Play media": "yes", "Transcoding": "yes", "Connect from outside the local network": "yes", "Sessions at once": "2", "Libraries": "2 selected",
	}
	lines := policy.Describe(core.Policy{})
	for i := range lines {
		lines[i].Value = "no"
		if value, ok := yes[lines[i].Label]; ok {
			lines[i].Value = value
		}
	}
	return lines
}

func exampleLibraries(n int) []core.Library {
	list := []core.Library{{ID: "1", Name: "Movies", CollectionType: "movies"}, {ID: "2", Name: "Shows", CollectionType: "tvshows"}}
	for i := len(list); i < n; i++ {
		list = append(list, core.Library{ID: fmt.Sprint(i + 1), Name: fmt.Sprintf("Library number %d", i+1)})
	}
	return list
}

// userScreens are the steps of creating, extending and revoking.
func userScreens() []savedScreen {
	const id = "00000000000000000000000000000003"
	long := strings.Repeat("Pat of the long name ", 12)
	create := func(name string, step newStep, change func(*newUser)) savedScreen {
		return savedScreen{"new-" + name, func(d *driver) screen {
			s := newNewUser(d.u, "home")
			s.step, s.name, s.libraries = step, "sam", exampleLibraries(4)
			s.limit = app.TimeLimit{TTL: "3d", Location: zone}
			if change != nil {
				change(s)
			}
			return s
		}}
	}
	planned := func(s *newUser) {
		s.some, s.ticked = true, map[string]bool{"1": true, "2": true}
		s.checked = &checked{Created: app.Created{
			Warnings: []string{exampleWarning},
			Guest:    app.Guest{Name: "sam", OnExpiry: core.ActionDelete, Permissions: watchLines()},
		}}
	}
	card := func(s *newUser) {
		s.created = app.Created{
			Address: "https://jellyfin.example.com", Password: core.NewSecret(examplePassword), Warnings: []string{exampleWarning},
			Guest: app.Guest{ID: id, Name: "sam", Expires: start.Add(72 * time.Hour)},
		}
	}
	const unhealthy = "The background service that removes expired users is not healthy: Get \"http://127.0.0.1:8098/healthz\": dial tcp 127.0.0.1:8098: connect: connection refused."
	guest := func(name string, kind taskKind, phase phase, change func(*guestAction)) savedScreen {
		return savedScreen{name, func(d *driver) screen {
			s := newGuestAction(d.u, "home", kind, exampleGuests()[2])
			s.guest, s.phase = exampleGuests()[2], phase
			if change != nil {
				change(s)
			}
			return s
		}}
	}
	return []savedScreen{
		create("name", newName, nil),
		create("name-refused", newName, func(s *newUser) { s.nameForm.fields[0].input.SetValue("sam/kim") }),
		create("time", newTime, nil),
		create("time-custom", newTime, func(s *newUser) {
			s.time.menu.at = len(spans)
			s.time.custom.fields[0].input.SetValue("2030-01-05")
		}),
		create("time-custom-refused", newTime, func(s *newUser) {
			s.time.menu.at = len(spans)
			s.time.custom.fields[0].input.SetValue("3 days")
		}),
		create("ending", newEnding, nil),
		create("scope", newScope, func(s *newUser) { s.scope.at = 1 }),
		create("pick", newPick, func(s *newUser) { s.some, s.ticked["1"] = true, true }),
		create("pick-200", newPick, func(s *newUser) {
			s.some, s.libraries, s.atLib, s.problem = true, exampleLibraries(200), 120, noneChosen
		}),
		create("permissions", newPermissions, nil),
		create("permissions-more", newPermissions, func(s *newUser) { s.on[0] = true }),
		create("permissions-devices", newPermissions, func(s *newUser) { s.atSwitch = len(s.on) }),
		create("review", newReview, planned),
		create("review-unhealthy", newReview, func(s *newUser) { planned(s); s.checked.unhealthy = unhealthy }),
		create("review-anyway", newReview, func(s *newUser) { planned(s); s.checked.unhealthy, s.anyway = unhealthy, true }),
		create("review-crowded", newReview, func(s *newUser) {
			planned(s)
			s.checked.Guest.Name, s.checked.unhealthy = long, unhealthy
			s.libraries, s.problem, s.notice = exampleLibraries(200), "Something else.", "Cancelled. No user was created."
			for _, l := range s.libraries {
				s.ticked[l.ID] = true
			}
		}),
		create("review-full", newReview, func(s *newUser) { planned(s); s.full = true }),
		create("review-40", newReview, func(s *newUser) {
			planned(s)
			s.libraries = exampleLibraries(40)
			for _, l := range s.libraries {
				s.ticked[l.ID] = true
			}
		}),
		create("review-39-of-40", newReview, func(s *newUser) {
			planned(s)
			s.libraries = exampleLibraries(40)
			for _, l := range s.libraries[:39] {
				s.ticked[l.ID] = true
			}
		}),
		create("review-more", newReview, func(s *newUser) {
			planned(s)
			for i, line := range s.checked.Guest.Permissions {
				if switchedOn := phrases[line.Label]; switchedOn.more && line.Label != "Administrator" || line.Label == "Live TV" {
					s.checked.Guest.Permissions[i].Value = "yes"
				}
			}
		}),
		create("review-refused", newReview, func(s *newUser) { s.problem = "The name is taken by user \"sam\" (ID " + id + ")." }),
		create("card", newCard, card),
		create("card-local", newCard, func(s *newUser) { card(s); s.created.Address = "http://jellyfin.local:8096" }),
		create("card-copied", newCard, func(s *newUser) { card(s); s.copied = "The whole card" }),
		create("card-leaving", newCard, func(s *newUser) { card(s); s.leaving = true }),
		create("card-long", newCard, func(s *newUser) { card(s); s.created.Guest.Name = long }),
		create("failed", newFailed, func(s *newUser) {
			s.problem = explain(&app.LeftoverError{Name: long, UserID: id})
		}),
		guest("extend", extending, asking, nil),
		guest("extend-earlier", extending, sure, func(s *guestAction) {
			s.time.menu.at = len(spans)
			s.time.custom.fields[0].input.SetValue("2030-01-02 16:00")
		}),
		guest("extend-disabled", extending, asking, func(s *guestAction) {
			s.guest.Disabled, s.guest.Expires, s.guest.Name = true, start.Add(-time.Hour), long
			s.time.menu.at = len(spans)
			s.time.custom.fields[0].input.SetValue("2031-01-02 16:00")
		}),
		guest("extend-again", extending, asking, func(s *guestAction) { s.notice = askedAgain }),
		guest("extend-done", extending, done, func(s *guestAction) {
			g := s.guest
			g.Expires = start.Add(27 * time.Hour)
			s.extended = app.Extended{Guest: g, Previous: s.guest.Expires, Enabled: true}
		}),
		guest("extend-locked", extending, asking, func(s *guestAction) { s.guest.Disabled, s.guest.Locked = true, true }),
		guest("unlock", unlocking, asking, func(s *guestAction) { s.guest.Disabled, s.guest.Locked = true, true }),
		guest("unlock-by-hand", unlocking, asking, func(s *guestAction) { s.guest.Disabled, s.guest.Name = true, long }),
		guest("unlock-refused", unlocking, refused, func(s *guestAction) { s.problem = explainChange(app.CheckUnlock(s.guest)) }),
		guest("unlock-done", unlocking, done, func(s *guestAction) { s.unlocked = app.Unlocked{Guest: s.guest, WasLocked: true} }),
		guest("sign-out", signingOut, asking, nil),
		guest("sign-out-idle", signingOut, asking, func(s *guestAction) { s.guest.Sessions, s.guest.Name = nil, long }),
		guest("sign-out-done", signingOut, done, func(s *guestAction) {
			s.signedOut = app.SignedOut{Guest: s.guest, Sessions: s.guest.Sessions}
		}),
		guest("revoke", revoking, asking, nil),
		guest("revoke-long", revoking, asking, func(s *guestAction) {
			s.guest.Name = long
			for range 30 {
				s.guest.Sessions = append(s.guest.Sessions, core.Session{DeviceName: long, Client: long})
			}
		}),
		guest("revoke-done", revoking, done, func(s *guestAction) {
			s.revoked = app.Revoked{ID: id, Name: "sam", Sessions: s.guest.Sessions}
		}),
		guest("revoke-failed", revoking, failed, func(s *guestAction) {
			s.problem = explainChange(fmt.Errorf("%q (ID %s) is an administrator: %w", "sam", id, core.ErrNotManaged))
		}),
		{"health", func(d *driver) screen { return newHealthAddress(d.u, config.Server{Name: "home"}, nil) }},
		{"health-silent", func(d *driver) screen {
			s := newHealthAddress(d.u, config.Server{Name: "home"}, nil)
			s.form.fields[0].input.SetValue(usualHealth)
			s.silent, s.problem = usualHealth, "The background service that removes expired users is not healthy: HTTP status 503."
			return s
		}},
	}
}
