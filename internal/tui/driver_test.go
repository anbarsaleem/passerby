package tui

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

var update = flag.Bool("update", false, "rewrite the saved screens in testdata")

var (
	zone  = time.FixedZone("CET", 3600)
	start = time.Date(2030, 1, 2, 15, 4, 5, 0, zone)
)

// driver runs the model without a terminal: it carries out the commands and
// feeds their messages back, as Bubble Tea would.
type driver struct {
	t     *testing.T
	u     *ui
	clock *fakeclock.Clock
	fake  *fakejellyfin.Server
	store *config.Store
	admin string
	dir   string // Of the settings.
	msgs  chan tea.Msg
	ended bool
	seen  strings.Builder // Every screen so far.

	mu     sync.Mutex
	copied string // What was sent to the clipboard last.
}

func newStore(t *testing.T, dir string) *config.Store {
	t.Helper()
	store, err := config.Open(func(name string) string {
		return map[string]string{"JELLYTTL_CONFIG_DIR": dir}[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// newDriver has no saved server. Call open to start.
func newDriver(t *testing.T) *driver {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "config")
	d := &driver{
		t: t, clock: fakeclock.New(start), fake: fakejellyfin.New(t), dir: dir, store: newStore(t, dir), msgs: make(chan tea.Msg, 100),
	}
	d.fake.SetClock(d.clock.Now)
	d.admin = d.fake.AddUser("alex", "correct horse", true)
	return d
}

// save signs in with an API key and saves the server.
func (d *driver) save(name string) {
	d.t.Helper()
	d.saveWith(app.NewServer{Name: name, URL: d.fake.URL()})
}

func (d *driver) saveWith(add app.NewServer) {
	d.t.Helper()
	flow, err := app.BeginAdd(d.t.Context(), app.SignInDeps{Store: d.store, Clock: d.clock, Version: "v1"}, add)
	if err != nil {
		d.t.Fatal(err)
	}
	if _, err := flow.UseAPIKey(d.t.Context(), d.fake.AddAPIKey()); err != nil {
		d.t.Fatal(err)
	}
}

func (d *driver) open(width, height int) {
	d.t.Helper()
	d.u = newUI(context.Background(), Options{Store: d.store, Clock: d.clock, Version: "v1"})
	d.u.send = func(msg tea.Msg) {
		select {
		case d.msgs <- msg:
		default: // Only for drawing again.
		}
	}
	d.t.Cleanup(func() {
		d.u.cancel()
		d.u.jobs.wait(core.RealClock{}, 10*time.Second) // Before the fake server closes.
	})
	d.exec(d.u.Init())
	d.send(tea.WindowSizeMsg{Width: width, Height: height})
}

func (d *driver) exec(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch msg := cmd().(type) {
		case nil:
		case tea.BatchMsg:
			for _, c := range msg {
				d.exec(c)
			}
		default:
			if fmt.Sprintf("%T", msg) == "tea.setClipboardMsg" {
				d.mu.Lock()
				d.copied = fmt.Sprint(msg)
				d.mu.Unlock()
			}
			d.msgs <- msg
		}
	}()
}

func (d *driver) send(msg tea.Msg) {
	if _, ok := msg.(tea.QuitMsg); ok {
		d.ended = true
		return
	}
	_, cmd := d.u.Update(msg)
	d.exec(cmd)
	d.seen.WriteString(d.screen())
}

func (d *driver) screen() string {
	lines := strings.Split(ansi.Strip(d.u.View().Content), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n") + "\n"
}

// flat is the screen as one line, so that wrapping does not matter.
func (d *driver) flat() string { return strings.Join(strings.Fields(d.screen()), " ") }

func (d *driver) until(what string, done func() bool) {
	d.t.Helper()
	limit := time.After(10 * time.Second)
	for !done() {
		select {
		case msg := <-d.msgs:
			d.send(msg)
		case <-time.After(5 * time.Millisecond): // It may depend on something else.
		case <-limit:
			d.t.Fatalf("waited too long for %s:\n%s", what, d.screen())
		}
	}
}

func (d *driver) see(text string) {
	d.t.Helper()
	d.until("the text "+text, func() bool { return strings.Contains(d.flat(), text) })
}

func (d *driver) seeNot(text string) {
	d.t.Helper()
	if strings.Contains(d.flat(), text) {
		d.t.Fatalf("the screen shows %q:\n%s", text, d.screen())
	}
}

func (d *driver) untilEnd() {
	d.t.Helper()
	d.until("the end", func() bool { return d.ended })
}

var special = map[string]tea.KeyPressMsg{
	"enter":     {Code: tea.KeyEnter},
	"esc":       {Code: tea.KeyEscape},
	"tab":       {Code: tea.KeyTab},
	"up":        {Code: tea.KeyUp},
	"down":      {Code: tea.KeyDown},
	"end":       {Code: tea.KeyEnd},
	"backspace": {Code: tea.KeyBackspace},
	"space":     {Code: tea.KeySpace, Text: " "},
	"left":      {Code: tea.KeyLeft},
	"right":     {Code: tea.KeyRight},
	"ctrl+c":    {Code: 'c', Mod: tea.ModCtrl},
}

func (d *driver) press(keys ...string) {
	d.t.Helper()
	for _, k := range keys {
		msg, ok := special[k]
		if !ok {
			r := []rune(k)
			if len(r) != 1 {
				d.t.Fatalf("unknown key %q", k)
			}
			msg = tea.KeyPressMsg{Code: r[0], Text: k}
		}
		d.send(msg)
	}
}

func (d *driver) write(text string) {
	for _, r := range text {
		d.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// pass moves the clock second by second and lets the interface tick.
func (d *driver) pass(span time.Duration) {
	d.t.Helper()
	for range int(span / time.Second) {
		timers := 1
		if s, ok := d.u.top().(*setup); ok && s.step == stepCode {
			timers = 2 // It asks for the approval too.
		}
		d.clock.WaitForTimers(d.t, timers)
		d.clock.Advance(time.Second)
		limit := time.After(10 * time.Second)
		for ticked := false; !ticked; {
			select {
			case msg := <-d.msgs:
				_, ticked = msg.(tickMsg)
				d.send(msg)
			case <-limit:
				d.t.Fatalf("waited too long for a tick:\n%s", d.screen())
			}
		}
	}
}

// golden compares the screen with a saved one.
func (d *driver) golden(name string) {
	d.t.Helper()
	d.tidy(name)
	golden(d.t, name, d.screen())
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".txt")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("%s changed. Run the tests with -update if that is right. Now:\n%s", name, got)
	}
}

// tidy checks that the screen fills the window exactly and hides nothing.
func (d *driver) tidy(name string) {
	d.t.Helper()
	lines := strings.Split(d.u.View().Content, "\n")
	if len(lines) != d.u.height {
		d.t.Errorf("%s: %d lines in a window of %d", name, len(lines), d.u.height)
	}
	for _, line := range lines {
		if w := ansi.StringWidth(line); w > d.u.width {
			d.t.Errorf("%s: a line is %d wide in a window of %d", name, w, d.u.width)
		}
	}
	if d.u.tooSmall() || d.u.quitting {
		return
	}
	s := d.u.top()
	width, height := d.u.width-2*len(margin), d.u.bodyHeight(s.keys())
	body := strings.Split(s.view(width, height), "\n")
	if len(body) > height {
		d.t.Errorf("%s at %dx%d: %d lines do not fit in %d", name, d.u.width, d.u.height, len(body), height)
	}
	for _, line := range body {
		if ansi.StringWidth(line) > width {
			d.t.Errorf("%s at %dx%d: this is cut off: %s", name, d.u.width, d.u.height, ansi.Strip(line))
		}
	}
}

// addGuest makes a user with a marker.
func (d *driver) addGuest(name string, left time.Duration, action core.ExpiryAction) string {
	d.t.Helper()
	id := d.fake.AddUser(name, "pw", false)
	d.fake.EditPolicy(id, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: start.Add(left), Action: action}); err != nil {
			d.t.Error(err)
		}
	})
	return id
}

// hold blocks the next such request until release is called, or the test ends:
// otherwise the fake server would wait for the handler for ever.
func (d *driver) hold(method, path string) (reached <-chan struct{}, release func()) {
	in, out := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(out) })
	d.t.Cleanup(release)
	d.fake.Before(method, path, func() {
		close(in)
		<-out
	})
	return in, release
}

func (d *driver) await(what string, reached <-chan struct{}) {
	d.t.Helper()
	d.until(what, func() bool {
		select {
		case <-reached:
			return true
		default:
			return false
		}
	})
}

func (d *driver) tokens() int { return len(d.fake.Sessions()) }
