package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/policy"
)

var port = regexp.MustCompile(`127\.0\.0\.1:\d+`)

func hidePort(screen string) string { return port.ReplaceAllString(screen, "127.0.0.1:PORT") }

// exampleGuests has one user of each kind.
func exampleGuests() []app.Guest {
	permissions := policy.Describe(core.Policy{})
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	phone := core.Session{DeviceName: "Pixel", Client: "Jellyfin Android"}
	tv := core.Session{DeviceName: "Living room", Client: "Jellyfin Web", NowPlaying: &core.NowPlaying{Name: "The Long Documentary About Rivers"}}
	in := func(d time.Duration) time.Time { return start.Add(d) }
	return []app.Guest{
		{ID: id(1), Name: "old-note", Damaged: true, Permissions: permissions},
		{ID: id(2), Name: "pat", Expires: in(-10 * time.Minute), OnExpiry: core.ActionDelete, Overdue: true, Permissions: permissions},
		{ID: id(3), Name: "sam", Expires: in(3*time.Hour + 20*time.Minute), Left: 200 * time.Minute, OnExpiry: core.ActionDelete,
			LastActivity: in(-time.Minute), Sessions: []core.Session{tv, phone}, Permissions: permissions},
		{ID: id(4), Name: "世界からのお客様と長い名前", Expires: in(50 * time.Hour), OnExpiry: core.ActionDisable, Permissions: permissions},
		{ID: id(5), Name: "weekend.guest", Expires: in(9 * 24 * time.Hour), OnExpiry: core.ActionDisable, Disabled: true, Permissions: permissions},
	}
}

type savedScreen struct {
	name string
	make func(*driver) screen
}

func TestGoldenScreens(t *testing.T) {
	admin := core.Identity{UserID: "1", UserName: "alex"}
	empty := func(u *ui) *users {
		return &users{u: u, name: "home", loaded: start, asked: start, checked: start, state: serviceNotSetUp}
	}
	full := func(u *ui) *users {
		s := empty(u)
		s.guests, s.state, s.selected = exampleGuests(), serviceHealthy, exampleGuests()[2].ID
		return s
	}
	flow := func(d *driver, version string) *app.SignInFlow {
		info := core.ServerInfo{ID: "f00", Name: "Living Room", Version: version, StartupWizardCompleted: true}
		d.fake.SetInfo(info)
		f, err := app.BeginAdd(t.Context(), app.SignInDeps{Store: d.store, Clock: d.clock}, app.NewServer{Name: "x", URL: d.fake.URL()})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	at := func(s *setup, step step, change func()) *setup {
		s.step = step
		if change != nil {
			change()
		}
		return s
	}
	screens := []savedScreen{
		{"setup-address", func(d *driver) screen { return newSetup(d.u) }},
		{"setup-address-problem", func(d *driver) screen {
			s := newSetup(d.u)
			s.problem = explain(fmt.Errorf("%w: connection failed: connection refused", core.ErrUnavailable))
			return s
		}},
		{"setup-plain-http", func(d *driver) screen {
			s := newSetup(d.u)
			s.add.URL = "http://jellyfin.lan:8096"
			return at(s, stepPlainHTTP, nil)
		}},
		{"setup-method", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepMethod, func() { s.flow = flow(d, "12.4.0") })
		}},
		{"setup-method-warning", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepMethod, func() { s.flow = flow(d, "11.0.1"); s.problem = explain(core.ErrNotAdmin) })
		}},
		{"setup-code", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepCode, func() {
				s.pending = app.PendingQuickConnect{Code: "482913", Expires: start.Add(4*time.Minute + 32*time.Second)}
			})
		}},
		{"setup-code-replaced", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepCode, func() {
				s.openUntil = start.Add(time.Minute)
				s.pending = app.PendingQuickConnect{Code: "482913", Expires: start.Add(4*time.Minute + 32*time.Second)}
			})
		}},
		{"setup-code-replaced-copied", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepCode, func() {
				s.openUntil, s.copied = start.Add(time.Minute), true
				s.pending = app.PendingQuickConnect{Code: "482913", Expires: start.Add(4*time.Minute + 32*time.Second)}
			})
		}},
		{"setup-method-open-code", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepMethod, func() {
				s.flow, s.openUntil, s.problem = flow(d, "11.0.1"), start.Add(time.Minute), explain(core.ErrUnavailable)
			})
		}},
		{"setup-code-expired", func(d *driver) screen {
			s := newSetup(d.u)
			return at(s, stepCode, func() { s.pending.Code, s.expired = "482913", true })
		}},
		{"setup-password", func(d *driver) screen {
			s := newSetup(d.u)
			s.flow, s.method = flow(d, "12.4.0"), methodPassword
			_ = s.startMethod()
			s.problem = explain(app.ErrWrongPassword)
			return s
		}},
		{"setup-key", func(d *driver) screen {
			s := newSetup(d.u)
			s.method = methodKey
			_ = s.startMethod()
			return s
		}},
		{"setup-done", func(d *driver) screen {
			s := newSetup(d.u)
			s.result = app.SignedIn{Server: config.Server{Name: "home"}, Identity: admin}
			return at(s, stepDone, nil)
		}},
		{"login-problem", func(d *driver) screen {
			s := newLogin(d.u, "home")
			s.problem = explain(core.ErrServerMismatch)
			return s
		}},
		{"users-empty", func(d *driver) screen { return empty(d.u) }},
		{"users", func(d *driver) screen { return full(d.u) }},
		{"users-out-of-date", func(d *driver) screen {
			s := full(d.u)
			s.state, s.err, s.selected = serviceDown, core.ErrUnauthorized, s.guests[1].ID
			return s
		}},
		{"users-crowded", func(d *driver) screen { // Everything that takes room, at once.
			s := full(d.u)
			s.state, s.err = serviceDown, fmt.Errorf("%w: %s", core.ErrUnavailable, strings.Repeat("long ", 60))
			s.guests[1].Name = strings.Repeat("Pat of the long name ", 20)
			s.selected = s.guests[1].ID
			return s
		}},
		{"users-long-name", func(d *driver) screen {
			s := full(d.u)
			s.state, s.err = serviceDown, core.ErrServerMismatch
			s.guests[1].Name = strings.Repeat("Pat of the long name ", 20)
			s.selected = s.guests[1].ID
			return s
		}},
		{"users-error", func(d *driver) screen {
			return &users{u: d.u, name: "home", err: core.ErrUnavailable}
		}},
		{"details", func(d *driver) screen {
			s := full(d.u)
			return &details{u: d.u, users: s, id: s.selected, name: "sam"}
		}},
		{"users-locked", func(d *driver) screen {
			s := full(d.u)
			s.guests[2].Disabled, s.guests[2].Locked, s.guests[2].Sessions = true, true, nil
			return s
		}},
		{"details-locked", func(d *driver) screen {
			s := full(d.u)
			s.guests[2].Disabled, s.guests[2].Locked, s.guests[2].Sessions = true, true, nil
			return &details{u: d.u, users: s, id: s.selected, name: "sam"}
		}},
		{"help", func(d *driver) screen { return &help{u: d.u} }},
	}
	screens = append(screens, userScreens()...)
	for _, size := range [][2]int{{80, 24}, {120, 40}, {minWidth, minHeight}} {
		for _, x := range screens {
			d := newDriver(t)
			d.u = newUI(t.Context(), Options{Store: d.store, Clock: d.clock})
			d.u.width, d.u.height = size[0], size[1]
			d.u.stack = []screen{x.make(d)}
			// The port of the fake server changes.
			if s, ok := d.u.top().(*setup); ok && s.step == stepMethod {
				d.tidy(x.name)
				if size[1] != minHeight {
					golden(t, fmt.Sprintf("%s-%dx%d", x.name, size[0], size[1]), hidePort(d.screen()))
				}
				continue
			}
			if size[1] == minHeight {
				d.tidy(x.name)
				continue
			}
			d.golden(fmt.Sprintf("%s-%dx%d", x.name, size[0], size[1]))
		}
	}
}

func TestGoldenServers(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}} {
		d := newDriver(t)
		for _, name := range []string{"home", "cabin"} {
			credential := core.Credential{Kind: core.CredentialAPIKey, Token: core.NewSecret("x")}
			if err := d.store.Save(config.Server{Name: name, URL: "https://" + name + ".example.com", ServerID: "1"}, credential); err != nil {
				t.Fatal(err)
			}
		}
		d.u = newUI(t.Context(), Options{Store: d.store, Clock: d.clock})
		d.u.width, d.u.height = size[0], size[1]
		d.u.stack = []screen{newServers(d.u, "home")}
		d.golden(fmt.Sprintf("servers-%dx%d", size[0], size[1]))
	}
}
