package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

const refreshEvery = 15 * time.Second

type serviceState int

const (
	serviceUnknown serviceState = iota
	serviceHealthy
	serviceDown
	serviceNotSetUp
)

// users is the main screen: the temporary users of one server.
type users struct {
	u    *ui
	name string

	service *app.Service // Nil until connected, and again after a failure.
	guests  []app.Guest
	loaded  time.Time // When guests was read. Zero if never.
	asked   time.Time
	err     error // Why the last refresh failed.

	state    serviceState
	selected string // User ID.
	offset   int    // First row shown.
	notice   string // Until the next key.

	list, health call
}

type (
	listReady struct {
		service *app.Service
		guests  []app.Guest
		err     error
	}
	healthReady struct{ err error }
)

func newUsers(u *ui, name string) *users { return &users{u: u, name: name} }

func (s *users) title() string { return "Temporary users on " + s.name }

func (s *users) start() tea.Cmd { return s.refresh() }

func (s *users) close() {
	s.list.stop()
	s.health.stop()
	s.asked = time.Time{} // Ask again when this screen comes back.
}

// refresh reads the list again. The server's identity is checked when connecting
// only, so a failure means connecting anew.
func (s *users) refresh() tea.Cmd {
	s.asked = s.u.opts.Clock.Now()
	service, name, opts := s.service, s.name, s.u.opts
	return s.u.run(&s.list, func(ctx context.Context) any {
		if service == nil {
			conn, err := app.Connect(ctx, opts.Store, name, opts.Version)
			if err != nil {
				return listReady{err: err}
			}
			service = app.New(conn, opts.Clock)
		}
		guests, err := service.List(ctx)
		return listReady{service, guests, err}
	})
}

func (s *users) checkHealth(service *app.Service) tea.Cmd {
	return s.u.run(&s.health, func(ctx context.Context) any { return healthReady{service.Health(ctx)} })
}

func (s *users) update(msg tea.Msg) tea.Cmd {
	if value, ok := s.list.take(msg); ok {
		ready, _ := value.(listReady)
		return s.listed(ready)
	}
	if value, ok := s.health.take(msg); ok {
		ready, _ := value.(healthReady)
		s.state = stateOf(ready.err)
		return nil
	}
	switch msg := msg.(type) {
	case tickMsg:
		// Also after the clock was set back.
		if age := s.u.opts.Clock.Now().Sub(s.asked); !s.list.active() && (age >= refreshEvery || age < 0) {
			return s.refresh()
		}
	case tea.KeyPressMsg:
		return s.key(msg.String())
	}
	return nil
}

func stateOf(err error) serviceState {
	switch {
	case err == nil:
		return serviceHealthy
	case errors.Is(err, app.ErrNoHealthURL):
		return serviceNotSetUp
	}
	return serviceDown
}

func (s *users) listed(ready listReady) tea.Cmd {
	s.err = ready.err
	if ready.err != nil {
		s.service = nil
		return nil
	}
	at := s.index()
	s.service, s.guests, s.loaded = ready.service, ready.guests, s.u.opts.Clock.Now()
	if s.index() < 0 { // The selected user is gone: take the one in its place.
		s.selected = ""
		if len(s.guests) > 0 {
			s.selected = s.guests[max(0, min(at, len(s.guests)-1))].ID
		}
	}
	return s.checkHealth(ready.service)
}

func (s *users) index() int {
	for i, g := range s.guests {
		if g.ID == s.selected {
			return i
		}
	}
	return -1
}

// guest returns a user from the newest list.
func (s *users) guest(id string) (app.Guest, bool) {
	for _, g := range s.guests {
		if g.ID == id {
			return g, true
		}
	}
	return app.Guest{}, false
}

func (s *users) move(by int) {
	if len(s.guests) > 0 {
		s.selected = s.guests[max(0, min(s.index()+by, len(s.guests)-1))].ID
	}
}

// open shows another screen on top. Its requests must not compete with these.
func (s *users) open(other screen) tea.Cmd {
	s.close()
	return s.u.push(other)
}

func (s *users) key(key string) tea.Cmd {
	s.notice = ""
	guest, some := s.guest(s.selected)
	who := "USER"
	if some {
		who = core.SanitizeText(guest.ID)
	}
	switch key {
	case "up", "k":
		s.move(-1)
	case "down", "j":
		s.move(1)
	case "pgup":
		s.move(-10)
	case "pgdown":
		s.move(10)
	case "home":
		s.move(-len(s.guests))
	case "end":
		s.move(len(s.guests))
	case "r":
		return s.refresh()
	case "enter":
		if some {
			return s.u.push(&details{u: s.u, users: s, id: guest.ID, name: guest.Name})
		}
	case "l":
		if s.err != nil && needsSignIn(s.err) {
			return s.open(newLogin(s.u, s.name))
		}
	case "s":
		return s.open(newServers(s.u, s.name))
	case "a":
		return s.open(newSetup(s.u))
	case "?":
		return s.open(&help{u: s.u})
	case "q":
		return s.u.quit()
	// The screens for these are still to be made.
	case "n":
		s.notice = "Creating a user here is coming soon. Until then, quit and run: jellyttl create NAME --ttl 3d"
	case "e":
		s.notice = "Extending a user here is coming soon. Until then, quit and run: jellyttl extend " + who + " --ttl 1d"
	case "x":
		s.notice = "Revoking a user here is coming soon. Until then, quit and run: jellyttl revoke " + who
	}
	return nil
}

func (s *users) keys() []hint {
	var keys []hint
	if !s.loaded.IsZero() {
		keys = append(keys, hint{"n", "new user"})
		if len(s.guests) > 0 {
			keys = append(keys, hint{"e", "extend"}, hint{"x", "revoke"}, hint{"enter", "details"})
		}
	}
	keys = append(keys, hint{"r", "refresh"})
	if s.err != nil && needsSignIn(s.err) {
		keys = append(keys, hint{"l", "sign in again"})
	}
	return append(keys, hint{"s", "switch server"}, hint{"a", "add server"}, hint{"?", "help"}, hint{"q", "quit"})
}

func (s *users) view(width, height int) string {
	top := &page{width: width}
	if s.loaded.IsZero() {
		if s.err == nil {
			top.text("Connecting to " + s.name + "...")
			return top.String()
		}
		top.problem(explain(s.err))
		if s.list.active() {
			top.text("Trying again...")
		} else {
			top.text(wayForward(s.err) + ". jellyttl also tries again by itself every 15 seconds.")
		}
		return top.String()
	}

	s.viewService(top)
	if s.err != nil {
		top.styled(bad, "OUT OF DATE: this list is from "+s.loaded.In(s.u.opts.Clock.Now().Location()).Format("15:04:05")+". "+explain(s.err))
		top.styled(bad, wayForward(s.err)+".")
	}
	top.gap()

	if len(s.guests) == 0 {
		top.styled(bold, "There are no temporary users yet.")
		top.gap()
		top.text("Press n to create one. You choose how long it lasts, and it can watch but not change anything.")
		top.gap()
		top.text("Other Jellyfin accounts are never shown here, and jellyttl never changes them.")
		s.viewNotice(top)
		return top.String()
	}

	bottom := &page{width: width}
	if g, ok := s.guest(s.selected); ok {
		if text := flagHelp(g); text != "" {
			bottom.gap()
			bottom.styled(warned, showName(g.Name)+": "+text)
		}
	}
	s.viewNotice(bottom)
	s.viewTable(top, max(1, height-len(top.lines)-len(bottom.lines)-2))
	return strings.Join(append(top.lines, bottom.lines...), "\n")
}

func (s *users) viewNotice(p *page) {
	if s.notice != "" {
		p.gap()
		p.text(s.notice)
	}
}

func wayForward(err error) string {
	switch {
	case needsSignIn(err):
		return "Press l to sign in again"
	case errors.Is(err, core.ErrServerMismatch):
		return "Press s to use another server"
	}
	return "Press r to try again now"
}

func (s *users) viewService(p *page) {
	const label = "Background service: "
	switch s.state {
	case serviceUnknown:
		p.text(label + "checking...")
	case serviceHealthy:
		p.line(label + good.Render("healthy") + ", users are removed when their time runs out")
	case serviceDown:
		p.styled(bad, label+"NOT REACHABLE. Users may not be removed when their time runs out. Press ? for help.")
	case serviceNotSetUp:
		p.styled(warned, label+"not set up here, so jellyttl cannot tell whether users are removed in time. Press ? for help.")
	}
}

const (
	nameWidth   = 20
	leftWidth   = 9
	statusWidth = 17
)

// viewTable shows at most rows users, always including the selected one.
func (s *users) viewTable(p *page, rows int) {
	at := max(0, s.index())
	s.offset = max(0, min(s.offset, at, len(s.guests)-rows))
	s.offset = max(s.offset, at-rows+1)
	end := min(len(s.guests), s.offset+rows)

	extra := max(0, p.width-76) / 3
	name, status := nameWidth+extra, statusWidth
	watching := p.width - 2 - name - leftWidth - status - 6
	row := func(mark, a, b, c, d string) string {
		return mark + " " + cell(a, name) + "  " + cell(b, leftWidth) + "  " + cell(c, status) + "  " + cell(d, watching)
	}
	p.line(faint.Render(row(" ", "NAME", "TIME LEFT", "STATUS", "WATCHING NOW")))
	for _, g := range s.guests[s.offset:end] {
		text := []string{core.SanitizeText(g.Name), s.left(g), statusText(g), watchingNow(g)}
		if g.ID == s.selected {
			p.line(chosen.Render(row(">", text[0], text[1], text[2], text[3])))
			continue
		}
		line := row(" ", text[0], text[1], text[2], text[3])
		if g.Overdue || g.Damaged || g.Unreadable || g.Administrator {
			line = bad.Render(line)
		}
		p.line(line)
	}
	if hidden := len(s.guests) - (end - s.offset); hidden > 0 {
		p.line(faint.Render(fmt.Sprintf("  Users %d to %d of %d. Use the arrow keys to see the others.", s.offset+1, end, len(s.guests))))
	}
}

// left moves on between refreshes.
func (s *users) left(g app.Guest) string { return timeLeft(s.u.opts.Clock, g) }

func timeLeft(clock core.Clock, g app.Guest) string {
	if g.Expires.IsZero() {
		return "unknown"
	}
	return ttl.Format(g.Expires.Sub(clock.Now()))
}

func statusText(g app.Guest) string {
	var flags []string
	for _, f := range []struct {
		on   bool
		text string
	}{
		{g.Damaged, "DAMAGED"}, {g.Unreadable, "UNREADABLE"}, {g.Administrator, "ADMIN"}, {g.Overdue, "OVERDUE"}, {g.Disabled, "disabled"},
	} {
		if f.on {
			flags = append(flags, f.text)
		}
	}
	if len(flags) == 0 {
		return "active"
	}
	return strings.Join(flags, ", ")
}

// flagHelp explains the most important flag, or returns "".
func flagHelp(g app.Guest) string {
	switch {
	case g.Unreadable:
		return "jellyttl cannot read this account's settings, so it will never remove it. Check the account in Jellyfin's dashboard."
	case g.Damaged:
		return "the note that says when this account ends is damaged, so jellyttl will never remove it. Check the account in Jellyfin's dashboard."
	case g.Administrator:
		return "someone made this account an administrator, so jellyttl will never remove it. Check the account in Jellyfin's dashboard."
	case g.Overdue:
		return "the time is over, but the account has not been removed yet. Check that the background service is running."
	case g.Disabled:
		return "this account is disabled and cannot sign in."
	}
	return ""
}

func watchingNow(g app.Guest) string {
	var names []string
	for _, x := range g.Sessions {
		if x.NowPlaying != nil {
			names = append(names, showItem(x.NowPlaying.Name))
		}
	}
	if len(names) == 0 {
		return "-"
	}
	return strings.Join(names, ", ")
}

func showItem(name string) string { return ansi.Truncate(core.SanitizeText(name), 80, "…") }
