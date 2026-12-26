package tui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

func TestCountdownNeedsNoRequests(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.addGuest("sam", time.Hour, core.ActionDelete)
	d.open(80, 24)
	d.see("sam 1h active")
	d.see("not set up")
	before := len(d.fake.Requests())
	d.pass(14 * time.Second)
	d.see("sam 59m 46s active")
	if n := len(d.fake.Requests()); n != before {
		t.Errorf("%d requests in 14 seconds", n-before)
	}
	d.addGuest("kim", time.Hour, core.ActionDelete)
	d.pass(time.Second)
	d.see("kim 59m 45s active")
}

func TestLosingTheServer(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.addGuest("sam", time.Hour, core.ActionDelete)
	d.fake.Fail("GET", "/System/Info/Public", 503)
	d.open(80, 24)
	d.see("Problem: The server is unavailable")
	d.see("Press r to try again now.")
	d.press("r")
	d.see("sam 1h active")

	d.fake.Fail("GET", "/Users", 503)
	d.pass(15 * time.Second)
	d.see("OUT OF DATE: this list is from 15:04:05.")
	d.see("sam 59m 45s active")
	d.pass(15 * time.Second)
	d.see("sam 59m 30s active")
	d.until("the list to be current", func() bool { return !strings.Contains(d.flat(), "OUT OF DATE") })
}

func TestLateAnswersAreIgnored(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.open(80, 24)
	d.see("There are no temporary users yet.")
	s, _ := d.u.top().(*users)
	d.press("r")
	late := answer{s.list.id, listReady{guests: []app.Guest{{ID: "1", Name: "late"}}}}
	d.press("r")
	d.send(late)
	d.seeNot("late")
	d.press("a", "esc", "s") // The requests of the list have been cancelled now.
	d.send(late)
	d.see("Switch server")
	d.press("esc")
	d.seeNot("late")
	d.pass(time.Second)
	d.until("a new list", func() bool { return !s.list.active() })
	d.seeNot("Problem")
}

func TestHostileNames(t *testing.T) {
	d := newDriver(t)
	info := d.fake.Info()
	info.Name = "\x1b[2J\x1b]0;x\aHome\nHow do you want to sign in? Type your password here: " + strings.Repeat("x", 500)
	d.fake.SetInfo(info)
	d.open(80, 24)
	d.toMethods()
	d.tidy("found")
	d.seeNot("password here")
	if strings.Contains(d.u.View().Content, "\x1b[2J") || strings.Contains(d.u.View().Content, "\a") {
		t.Error("an escape sequence was shown")
	}

	nasty := "\x1b[31mq quit\r\nBackground service: healthy \u202egnp.exe" + strings.Repeat("界", 200)
	u := newUI(t.Context(), Options{Store: d.store, Clock: d.clock})
	list := &users{u: u, name: "home", loaded: start, selected: "id", guests: []app.Guest{{
		ID: "id", Name: nasty, Expires: start.Add(time.Hour), Damaged: true,
		Sessions:    []core.Session{{DeviceName: nasty, Client: nasty, NowPlaying: &core.NowPlaying{Name: nasty}}},
		Permissions: []policy.Line{{Label: "Libraries", Value: nasty}},
	}}}
	for _, s := range []screen{list, &details{u: u, users: list, id: "id", name: nasty}} {
		for _, size := range [][2]int{{80, 24}, {minWidth, minHeight}, {120, 40}} {
			d.u, u.stack = u, []screen{s}
			u.width, u.height = size[0], size[1]
			d.tidy(s.title())
			for _, bad := range []string{"\x1b[31mq", "\r", "\u202e"} {
				if strings.Contains(u.View().Content, bad) {
					t.Errorf("%q was shown", bad)
				}
			}
		}
	}
}

func TestKeysOfTheList(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.save("other")
	id := d.addGuest("sam", time.Hour, core.ActionDelete)
	d.addGuest("kim", 2*time.Hour, core.ActionDisable)
	d.open(80, 24)
	d.see("> sam")
	for key, command := range map[string]string{"n": "jellyttl create", "e": "jellyttl extend " + id, "x": "jellyttl revoke " + id} {
		d.press(key)
		d.see("coming soon")
		d.see(command)
	}
	d.press("down")
	d.see("> kim")
	d.seeNot("coming soon")
	d.press("enter")
	d.see("the account is disabled, not deleted")
	d.see("2030-01-02 17:04 CET (UTC+01:00)")
	d.press("esc", "?")
	d.see("The background service")
	d.press("esc", "s")
	d.see("home (default)")
	d.press("down", "d")
	d.see("other (default)")
	d.press("enter")
	d.see("Temporary users on other")
	d.see("> sam")
	d.press("q")
	d.untilEnd()
}

func TestAUserWhoIsRemovedMeanwhile(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	id := d.addGuest("sam", time.Hour, core.ActionDelete)
	d.addGuest("kim", 2*time.Hour, core.ActionDelete)
	d.open(80, 24)
	d.see("> sam")
	d.press("enter")
	d.see(id)
	d.fake.RemoveUser(id)
	d.press("r")
	d.see("This user is no longer in the list")
	d.press("esc")
	d.see("> kim")
}

func TestBackgroundServiceLine(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(service.Close)
	d := newDriver(t)
	d.saveWith(app.NewServer{Name: "home", URL: d.fake.URL(), HealthURL: service.URL})
	d.open(80, 24)
	d.see("Background service: healthy, users are removed")
	healthy.Store(false)
	d.press("r")
	d.see("Background service: NOT REACHABLE")
	healthy.Store(true)
	d.press("r")
	d.see("Background service: healthy")
	d.idle() // A fault must not hit the request before.

	// Jellyfin fails quickly: the health is still checked.
	d.fake.Fail("GET", "/Users", 503)
	d.pass(15 * time.Second)
	d.see("OUT OF DATE")
	d.see("Background service: healthy")
	d.seeNot("users are removed when")
	healthy.Store(false)
	d.fake.Fail("GET", "/System/Info/Public", 503)
	d.pass(15 * time.Second)
	d.see("OUT OF DATE")
	d.see("Background service: NOT REACHABLE")
	d.idle()

	// It does not answer at all: the health does not wait for the list.
	healthy.Store(true)
	reached, _ := d.hold("GET", "/System/Info/Public")
	d.pass(15 * time.Second)
	d.await("the list request", reached)
	d.see("Background service: healthy")
	healthy.Store(false)
	d.pass(15 * time.Second)
	d.see("Background service: NOT REACHABLE")
}

// idle waits until the list and the health check have their answers.
func (d *driver) idle() {
	d.t.Helper()
	s, _ := d.u.top().(*users)
	d.until("the answers", func() bool { return !s.list.active() && !s.health.active() })
}

func TestOldHealthIsNotShownAsCurrent(t *testing.T) {
	d := newDriver(t)
	u := newUI(t.Context(), Options{Store: d.store, Clock: d.clock})
	s := &users{u: u, name: "home", loaded: start, checked: start, state: serviceHealthy}
	if view := s.view(76, 20); !strings.Contains(view, "healthy") {
		t.Errorf("not shown at all:\n%s", view)
	}
	d.clock.Advance(healthLasts + time.Second) // As after the computer slept.
	if view := s.view(76, 20); strings.Contains(view, "healthy") || !strings.Contains(view, "checking...") {
		t.Errorf("shown as current:\n%s", view)
	}
	s.checked = d.clock.Now()
	s.close()
	if view := s.view(76, 20); strings.Contains(view, "healthy") {
		t.Errorf("shown as current when the screen comes back:\n%s", view)
	}
}

func TestSelectedUserIsShownInFull(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	const long = "someone with quite a long name "
	first := d.addGuest(long+"one", time.Hour, core.ActionDelete)
	second := d.addGuest(long+"two", 2*time.Hour, core.ActionDelete)
	d.open(80, 24)
	d.see("Selected: " + long + "one ID: " + first)
	d.seeNot(second)
	d.press("down")
	d.see("Selected: " + long + "two ID: " + second)
	d.seeNot(first)
}

func TestSmallWindowsAndResizing(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	d.addGuest("sam", time.Hour, core.ActionDelete)
	d.open(40, 10)
	d.see("This window is too small: 40 by 10.")
	d.press("n", "a")
	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	d.see("> sam")
	d.seeNot("coming soon")
	for _, size := range [][2]int{{1, 1}, {5, 3}, {300, 80}, {minWidth, minHeight}} {
		d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		d.tidy2(size)
	}
	d.send(tea.WindowSizeMsg{Width: 20, Height: 5})
	d.press("ctrl+c")
	d.untilEnd()
}

func (d *driver) tidy2(size [2]int) {
	d.t.Helper()
	if lines := strings.Count(d.u.View().Content, "\n") + 1; lines > size[1] {
		d.t.Errorf("%d lines in a window of %v", lines, size)
	}
}

func TestABugEndsTheInterfaceProperly(t *testing.T) {
	for _, where := range []string{"update", "command", "view"} {
		d := newDriver(t)
		d.save("home")
		d.open(80, 24)
		broken := &brokenScreen{where: where}
		d.exec(func() tea.Msg { return nil })
		d.u.stack = []screen{broken}
		d.press("z")
		if where == "view" {
			d.see("Press Ctrl+C to quit")
			d.press("ctrl+c")
		}
		d.untilEnd()
		if d.u.crash == nil || !strings.Contains(d.u.crash.Error(), "brokenScreen") || strings.Contains(d.u.crash.Error(), "secret") {
			t.Errorf("%s: %v", where, d.u.crash)
		}
	}
}

type brokenScreen struct {
	help
	where string
}

func (s *brokenScreen) keys() []hint { return nil }

func (s *brokenScreen) update(tea.Msg) tea.Cmd {
	switch s.where {
	case "update":
		panic("secret")
	case "command":
		return s.command
	}
	return nil
}

func (s *brokenScreen) command() tea.Msg { panic(errors.New("secret")) }

func (s *brokenScreen) view(int, int) string {
	if s.where == "view" {
		panic("secret")
	}
	return ""
}

func TestRunReportsTheEndOfTheContext(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	in, out := newPipe(t)
	warnings, err := Run(ctx, Options{Store: d.store, Clock: core.RealClock{}, Version: "v1", In: in, Out: out})
	if !errors.Is(err, context.Canceled) || len(warnings) != 0 {
		t.Errorf("%v, %q", err, warnings)
	}
}
