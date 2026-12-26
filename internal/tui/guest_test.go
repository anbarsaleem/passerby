package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/jellyfin"
	"github.com/anbarsaleem/jellyttl/internal/marker"
)

func signIn(d *driver, name, password string) (core.SignIn, error) {
	client, err := jellyfin.New(jellyfin.Options{BaseURL: d.fake.URL(), DeviceID: "guest"})
	if err != nil {
		return core.SignIn{}, err
	}
	return client.SignInWithPassword(d.t.Context(), name, core.NewSecret(password))
}

func (d *driver) openGuest(left time.Duration) string {
	d.t.Helper()
	d.save("home")
	id := d.addGuest("sam", left, core.ActionDelete)
	d.open(80, 24)
	d.see("> sam")
	return id
}

func (d *driver) disable(id string) {
	d.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, true) })
}

func (d *driver) changes() int {
	n := 0
	for _, r := range d.fake.Requests() {
		if r.Method != "GET" {
			n++
		}
	}
	return n
}

func TestExtending(t *testing.T) {
	d := newDriver(t)
	id := d.openGuest(time.Hour)
	d.press("e")
	d.see("User: sam ID: " + id)
	d.see("Old end: 2030-01-02 16:04 CET (UTC+01:00), in 1h")
	d.see("New end: 2030-01-03 16:04 CET (UTC+01:00), in 1d 1h")
	d.press("down", "down", "down")
	d.write("100d")
	d.see("Not possible: The time is too long: the maximum is 90d.")
	d.press("enter")
	d.see("Not possible")
	for range 4 {
		d.send(special["backspace"])
	}
	d.write("2030-01-02 15:30")
	d.see("The new end is EARLIER than the old one.")
	d.press("enter")
	d.see("End the access earlier?")
	d.press("enter") // Means no.
	d.see("Another time")
	if d.changes() != 0 {
		t.Fatal("something was changed without a yes")
	}
	d.press("enter", "y")
	d.see("Done. The new end is saved.")
	d.see("Old end: 2030-01-02 16:04")
	d.see("New end: 2030-01-02 15:30")
	d.press("enter")
	d.see("sam 25m 55s active")
}

func TestExtendingADisabledUser(t *testing.T) {
	for name, c := range map[string]struct {
		left          time.Duration
		before, after string
		disabled      bool
	}{
		"time ran out": {-time.Hour, "it becomes active again and can sign in", "The user was disabled and is active again.", false},
		"by an admin":  {time.Hour, "It stays disabled, also with a new end.", "The user is still disabled", true},
	} {
		d := newDriver(t)
		id := d.openGuest(c.left)
		d.disable(id)
		d.press("e")
		d.see(c.before)
		d.press("enter")
		d.hurry("the end", func() bool { return strings.Contains(d.flat(), c.after) })
		u, _ := d.fake.User(id)
		if off, err := u.Policy.IsDisabled(); err != nil || off != c.disabled {
			t.Errorf("%s: disabled %v, %v", name, off, err)
		}
	}
}

// lock does what too many wrong passwords do.
func (d *driver) lock(id string) {
	d.fake.EditPolicy(id, func(p *core.Policy) {
		p.SetInt(core.FieldLoginAttemptsBeforeLockout, 10)
		p.SetInt(core.FieldInvalidLoginAttemptCount, 11)
		p.SetBool(core.FieldIsDisabled, true)
	})
}

func (d *driver) isDisabled(id string) bool {
	d.t.Helper()
	u, _ := d.fake.User(id)
	off, err := u.Policy.IsDisabled()
	if err != nil {
		d.t.Fatal(err)
	}
	return off
}

func TestUnlocking(t *testing.T) {
	for name, c := range map[string]struct {
		disable          func(*driver, string)
		status, question string
	}{
		"locked":  {(*driver).lock, "locked", "too many wrong passwords locked this user"},
		"by hand": {(*driver).disable, "disabled", "This user was NOT locked by wrong passwords."},
	} {
		d := newDriver(t)
		id := d.openGuest(time.Hour)
		d.seeNot("unlock")
		d.press("u")
		d.see("> sam") // There is nothing to unlock.
		c.disable(d, id)
		d.press("r")
		d.see("sam 1h " + c.status)
		d.see("u unlock")
		d.press("u")
		d.see(c.question)
		d.press("enter") // Means no.
		d.see("> sam")
		if d.changes() != 0 {
			t.Fatalf("%s: something was changed without a yes", name)
		}
		d.see("u unlock")
		d.press("enter")
		d.see("Details of sam")
		d.press("u")
		d.see(c.question)
		d.press("y")
		d.see("Done. The guest can sign in again")
		if d.isDisabled(id) {
			t.Errorf("%s: still disabled", name)
		}
		if _, err := signIn(d, "sam", "pw"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		d.press("enter")
		d.see("sam 1h active")

		// The same with plain questions.
		c.disable(d, id)
		ask := &script{answers: []string{"u", "1", "no", "u", "1", "yes", "u", "1", "q"}}
		out := &output{}
		if err := RunPlain(t.Context(), Options{Store: d.store, Clock: d.clock, Out: out}, ask); err != nil || len(ask.answers) != 0 {
			t.Errorf("%v, %q", err, ask.answers)
		}
		text := strings.Join(strings.Fields(out.b.String()), " ")
		for _, want := range []string{"Status: " + c.status, c.question, "Nothing was changed.", "Done. The guest can sign in again", "is not locked. Nothing was changed."} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: missing %q in %s", name, want, text)
			}
		}
	}
}

func TestUnlockingAUserThatChangedMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*driver, string)
		want   string
	}{
		"now by hand": {func(d *driver, id string) {
			d.fake.EditPolicy(id, func(p *core.Policy) { p.SetInt(core.FieldInvalidLoginAttemptCount, 0) })
		}, "was not locked by wrong passwords"},
		"enabled": {func(d *driver, id string) {
			d.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, false) })
		}, "is not locked"},
		"time over": {func(d *driver, id string) {
			d.fake.EditPolicy(id, func(p *core.Policy) { _ = marker.Set(p, core.Marker{Expires: start, Action: core.ActionDelete}) })
		}, "is over"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDriver(t)
			id := d.openGuest(time.Hour)
			d.lock(id)
			d.press("r")
			d.see("u unlock")
			d.press("u")
			d.see("Unlock the user sam now?")
			c.change(d, id)
			d.press("y")
			d.see(c.want)
			d.see("Nothing was changed.")
			if d.changes() != 0 {
				t.Error("something was changed")
			}
			d.press("enter") // Look again: the screen refuses what does not fit.
			if name != "now by hand" {
				d.see("Nothing was changed.")
			} else {
				d.see("NOT locked")
			}
		})
	}
}

func TestSigningOut(t *testing.T) {
	d := newDriver(t)
	id := d.openGuest(time.Hour)
	other := d.addGuest("kim", 2*time.Hour, core.ActionDelete)
	d.fake.AddSession(other, "Tablet")
	d.fake.AddSession(id, "Living room")
	sessions := func() (sam, all int) {
		for _, x := range d.fake.Sessions() {
			if x.UserID == id {
				sam++
			}
			all++
		}
		return sam, all
	}
	open := func() {
		t.Helper()
		d.press("enter")
		d.see("o sign out all devices")
		d.press("o")
		d.see("Sign out all devices of sam now?")
	}
	open()
	d.see("Living room, Fake Client")
	d.see("The guest needs the password to sign in again")
	d.press("enter") // Means no.
	d.see("> sam")
	if d.changes() != 0 {
		t.Fatal("something was changed without a yes")
	}
	open()
	d.press("y")
	d.hurry("the end", func() bool { return strings.Contains(d.flat(), "Done. All devices are signed out.") })
	d.see("These devices were signed out: - Living room")
	if sam, all := sessions(); sam != 0 || all != 1 || d.isDisabled(id) {
		t.Errorf("%d of %d sessions, disabled %v", sam, all, d.isDisabled(id))
	}
	if _, err := signIn(d, "sam", "pw"); err != nil {
		t.Error(err)
	}
	d.press("enter")
	d.see("> sam 59m")

	// It fails halfway.
	open()
	d.fake.Before("POST", "/Users/*/Policy", func() {
		for range 3 {
			d.fake.Fail("GET", "/Users/*", 502)
		}
	})
	d.press("y")
	d.hurry("the end", func() bool { return strings.Contains(d.flat(), "Unlock it if it is disabled, then sign it out again") })
	d.seeNot("Nothing was changed")
	d.seeNot("jellyttl unlock")
	d.press("enter")
	d.see("is disabled, so none of its devices has access: unlock it first. Nothing was changed.")
	d.press("enter")
	d.see("disabled -")
	d.press("enter")
	d.see("Details of sam")
	d.seeNot("sign out all devices")
	d.press("esc", "u")
	d.see("or signing out its devices was interrupted")
	d.press("y")
	d.see("Done. The guest can sign in again")

	// The same with plain questions.
	d.fake.AddSession(id, "Kitchen")
	ended := make(chan struct{})
	go func() {
		for {
			select {
			case <-ended:
				return
			case <-time.After(10 * time.Millisecond):
				d.clock.Advance(100 * time.Millisecond)
			}
		}
	}()
	text, err := d.plain(t.Context(), "o", "1", "no", "o", "1", "yes", "q")
	close(ended)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "Kitchen, Fake Client", "Nothing was changed.", "Done. All devices are signed out.")
	if sam, _ := sessions(); sam != 0 || d.isDisabled(id) {
		t.Errorf("%d sessions, disabled %v", sam, d.isDisabled(id))
	}
}

func TestCancellingASignOutFinishesIt(t *testing.T) {
	d := newDriver(t)
	id := d.openGuest(time.Hour)
	d.fake.AddSession(id, "Living room")
	d.press("enter")
	d.see("o sign out all devices")
	d.press("o")
	d.see("Sign out all devices of sam now?")
	reached, release := d.hold("POST", "/Users/*/Policy")
	d.press("y")
	d.await("the request", reached)
	d.press("esc")
	d.see("so jellyttl finishes it")
	release()
	d.hurry("the end", func() bool { return strings.Contains(d.flat(), "Done. All devices are signed out.") })
	if d.isDisabled(id) {
		t.Error("the guest was left disabled")
	}
}

func TestRevoking(t *testing.T) {
	d := newDriver(t)
	library := d.fake.AddLibrary("Movies", "movies")
	id := d.openGuest(time.Hour)
	d.fake.Play(d.fake.AddSession(id, "Living room").ID, d.fake.AddItem(library, "Rivers"))
	d.press("x")
	d.see("Living room, Fake Client, watching Rivers")
	d.see("ID: " + id)
	d.see("Delete the user sam now?")
	d.press("enter") // Means no.
	d.see("> sam")
	if d.changes() != 0 {
		t.Fatal("something was changed without a yes")
	}
	d.press("x")
	d.see("Delete the user sam now?")
	d.press("y")
	d.see("Done. The user was deleted")
	d.see("These devices were signed out: - Living room")
	if _, ok := d.fake.User(id); ok {
		t.Error("the user is still there")
	}
	d.press("enter")
	d.see("There are no temporary users yet.")
}

// TestTheUserChangesMeanwhile: the screen was opened for one ID, and what happens
// to that user decides, not the list.
func TestTheUserChangesMeanwhile(t *testing.T) {
	for _, key := range []string{"e", "x"} {
		for name, c := range map[string]struct {
			change func(d *driver, id string)
			want   string
		}{
			"gone": {func(d *driver, id string) { d.fake.RemoveUser(id) }, "This user does not exist any more."},
			"gone, and another has its ID as name": {func(d *driver, id string) {
				d.fake.RemoveUser(id)
				d.addGuest(id, time.Hour, core.ActionDelete)
			}, "This user does not exist any more."},
			"promoted": {func(d *driver, id string) {
				d.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsAdministrator, true) })
			}, "administrator"},
		} {
			for _, when := range []string{"before the screen", "before the yes"} {
				t.Run(key+" "+name+" "+when, func(t *testing.T) {
					d := newDriver(t)
					id := d.openGuest(time.Hour)
					other := d.addGuest("kim", 2*time.Hour, core.ActionDelete)
					if when == "before the screen" {
						c.change(d, id)
						d.press(key)
					} else {
						d.press(key)
						d.see("ID: " + id)
						d.until("the question", func() bool { s, _ := d.u.top().(*guestAction); return s.phase == asking })
						c.change(d, id)
						d.press(map[string]string{"e": "enter", "x": "y"}[key])
					}
					d.see(c.want)
					d.see("Nothing was changed.")
					if d.changes() != 0 {
						t.Error("something was changed")
					}
					if _, ok := d.fake.User(other); !ok {
						t.Error("another user was deleted")
					}
				})
			}
		}
	}
}

func TestTheScreenKeepsItsUser(t *testing.T) {
	d := newDriver(t)
	id := d.openGuest(2 * time.Hour)
	d.press("x")
	d.see("Delete the user sam now?")
	kim := d.addGuest("kim", time.Hour, core.ActionDelete) // Now the first in the list.
	d.pass(20 * time.Second)
	d.press("y")
	d.see("Done. The user was deleted")
	if _, ok := d.fake.User(id); ok {
		t.Error("sam is still there")
	}
	if _, ok := d.fake.User(kim); !ok {
		t.Error("kim was deleted")
	}
}

func TestLostConnectionsClaimNothing(t *testing.T) {
	for _, key := range []string{"e", "x"} {
		d := newDriver(t)
		id := d.openGuest(time.Hour)
		d.press(key)
		d.see("ID: " + id)
		d.until("the question", func() bool { s, _ := d.u.top().(*guestAction); return s.phase == asking })
		d.fake.DropAnswer("POST", "/Users/*/Policy")
		d.press(map[string]string{"e": "enter", "x": "y"}[key])
		d.see(`It is not certain that "sam" (ID ` + id + ") was changed")
		d.seeNot("Nothing was changed")
		d.seeNot("Done.")
		d.seeNot("jellyttl show")
		d.press("enter") // The newest state, before anything is tried again.
		if key == "e" {
			d.see("Old end: 2030-01-03 16:04")
		} else {
			d.see("Delete the user sam now?")
		}
		d.fake.Fail("GET", "/System/Info/Public", 503)
		d.press(map[string]string{"e": "enter", "x": "y"}[key])
		d.see("The server is unavailable")
		d.see("Nothing was changed.")
	}
}

func TestCancellingAChange(t *testing.T) {
	for _, key := range []string{"esc", "ctrl+c"} {
		for name, c := range map[string]struct{ method, path, note string }{
			"in time":  {"GET", "/Users/*", ""},
			"too late": {"POST", "/Users/*/Policy", "it is not certain that"},
		} {
			d := newDriver(t)
			d.openGuest(time.Hour)
			d.press("x")
			d.see("Delete the user sam now?")
			reached, release := d.hold(c.method, c.path)
			d.press("y")
			d.await("the request", reached)
			d.press(key)
			if key == "esc" {
				if c.note == "" {
					d.see("Cancelled in time. Nothing was changed.")
				} else {
					d.see("It is not certain that")
				}
				release()
				continue
			}
			d.untilEnd()
			release()
			notes := strings.Join(d.u.jobs.leftovers(), " ")
			if (c.note == "") != (notes == "") || !strings.Contains(notes, c.note) {
				t.Errorf("%s: notes: %q", name, notes)
			}
		}
	}
}

func TestHealthAddress(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(service.Close)
	d := newDriver(t)
	d.save("home")
	d.save("other")
	d.open(80, 24)
	d.see("Press s, then h to set it up.")
	d.press("s", "h")
	d.see("Health address for home")
	d.press("tab")
	d.see("> " + usualHealth)
	d.newHealth().form.fields[0].input.SetValue("nonsense")
	d.press("enter")
	d.see("The address must start with http")
	d.newHealth().form.fields[0].input.SetValue(service.URL)
	d.press("enter")
	d.see("HTTP status 404")
	d.press("n", "end")
	d.write("/healthz")
	d.press("enter")
	d.see("home: The background service answers. The health address is saved.")
	d.press("esc")
	d.pass(time.Second)
	d.see("Background service: healthy")
	if s, _ := d.store.Server("other"); s.HealthURL != "" {
		t.Error("another server was changed")
	}
	if _, _, err := d.store.Load("home"); err != nil {
		t.Error("the sign-in was lost")
	}

	d.press("s", "h")
	d.newHealth().form.fields[0].input.SetValue(service.URL + "/x")
	d.press("enter")
	d.see("Save this address anyway?")
	d.press("y")
	d.see("did not answer there yet")
	d.press("h")
	d.newHealth().form.fields[0].input.SetValue("")
	d.press("enter")
	d.see("The health address was removed.")
	if s, _ := d.store.Server("home"); s.HealthURL != "" {
		t.Error("the address is still saved")
	}
}

func (d *driver) newHealth() *healthAddress {
	d.t.Helper()
	s, ok := d.u.top().(*healthAddress)
	if !ok {
		d.t.Fatalf("not the health screen:\n%s", d.screen())
	}
	return s
}

func TestExtendingAUserThatChangedMeanwhile(t *testing.T) {
	expires := func(left time.Duration) func(*core.Policy) {
		return func(p *core.Policy) {
			_ = marker.Set(p, core.Marker{Expires: start.Add(left), Action: core.ActionDelete})
		}
	}
	for name, c := range map[string]struct {
		typed string
		edit  func(*core.Policy)
		again bool
	}{
		"now shorter":  {"2030-01-02 18:00", expires(100 * time.Hour), true},
		"still longer": {"2030-01-05 18:00", expires(2 * time.Hour), false},
		"added time":   {"1d", expires(2 * time.Hour), true},
		"disabled":     {"2030-01-05 18:00", func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, true) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDriver(t)
			id := d.openGuest(time.Hour)
			d.press("e")
			d.see("New end:")
			d.press("down", "down", "down")
			d.write(c.typed)
			d.fake.EditPolicy(id, c.edit)
			d.press("enter")
			if c.again {
				d.see("This user was changed by someone else a moment ago. Nothing was saved.")
				if d.changes() != 0 {
					t.Fatal("it was saved")
				}
				d.press("enter")
				if name == "now shorter" {
					d.see("End the access earlier?")
					d.press("y")
				}
			}
			d.see("Done. The new end is saved.")

			// The same with plain questions.
			d.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, false); expires(time.Hour)(p) })
			ask := &script{answers: []string{"e", "1", "5", c.typed, "yes", "5", c.typed, "yes", "q"}}
			if !c.again {
				ask.answers = []string{"e", "1", "5", c.typed, "yes", "q"}
			}
			once := false
			ask.before = func(label string) {
				if !once && strings.Contains(label, "Save it?") {
					once = true
					d.fake.EditPolicy(id, c.edit)
				}
			}
			out := &output{}
			if err := RunPlain(t.Context(), Options{Store: d.store, Clock: d.clock, Out: out}, ask); err != nil || len(ask.answers) != 0 {
				t.Errorf("%v, %q", err, ask.answers)
			}
			if got := strings.Contains(out.b.String(), "Nothing was saved"); got != c.again || !strings.Contains(out.b.String(), "Done.") {
				t.Errorf("asked again: %v\n%s", got, out.b.String())
			}
		})
	}
}

func TestAResultBehindASmallWindow(t *testing.T) {
	d := newDriver(t)
	id := d.openGuest(time.Hour)
	d.press("x")
	d.see("Delete the user sam now?")
	d.press("y")
	d.send(tea.WindowSizeMsg{Width: 70, Height: 20})
	s, _ := d.u.top().(*guestAction)
	d.until("the end", func() bool { return s.phase == done })
	d.press("ctrl+c")
	d.untilEnd()
	if notes := d.u.jobs.leftovers(); len(notes) != 1 || !strings.Contains(notes[0], id) {
		t.Errorf("notes: %q", notes)
	}
}
