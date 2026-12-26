package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
)

// details shows one user of the list below it, which keeps refreshing.
type details struct {
	u      *ui
	users  *users
	id     string
	name   string
	scroll scroller
	height int
	copied bool
}

func (s *details) title() string  { return "Details of " + showName(s.name) }
func (s *details) start() tea.Cmd { return nil }
func (s *details) close()         {}

func (s *details) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tickMsg:
		return s.users.update(msg)
	case tea.KeyPressMsg:
		s.copied = false
		key := msg.String()
		if s.scroll.key(key, max(1, s.height-3)) {
			return nil
		}
		switch key {
		case "esc", "enter":
			return s.u.pop()
		case "r":
			return s.users.refresh()
		case "c":
			s.copied = true
			return tea.SetClipboard(core.SanitizeText(s.id))
		case "u":
			if s.can(app.CheckUnlock) {
				return s.act(unlocking)
			}
		case "o":
			if s.can(app.CheckSignOut) {
				return s.act(signingOut)
			}
		case "q":
			return s.u.quit()
		}
	}
	return nil
}

func (s *details) can(check func(app.Guest) error) bool {
	g, ok := s.users.guest(s.id)
	return ok && check(g) == nil
}

// act opens a change instead of this screen, so that it ends at the list.
func (s *details) act(kind taskKind) tea.Cmd {
	g, _ := s.users.guest(s.id)
	return tea.Batch(s.u.pop(), s.users.open(newGuestAction(s.u, s.users.name, kind, g)))
}

func (s *details) keys() []hint {
	keys := []hint{{"esc", "back to the list"}, {"up/down", "scroll"}}
	if s.can(app.CheckUnlock) {
		keys = append(keys, hint{"u", "unlock"})
	}
	if s.can(app.CheckSignOut) {
		keys = append(keys, hint{"o", "sign out all devices"})
	}
	return append(keys, hint{"c", "copy the ID"}, hint{"r", "refresh"}, hint{"q", "quit"})
}

func (s *details) view(width, height int) string {
	s.height = height
	p := &page{width: width}
	if s.users.err != nil {
		p.styled(bad, "OUT OF DATE: the last refresh failed. "+wayForwardFromDetails(s.users.err))
		p.gap()
	}
	g, ok := s.users.guest(s.id)
	if !ok {
		p.text("This user is no longer in the list of temporary users. It was probably removed because its time ran out, or by an administrator.")
		p.gap()
		p.text("Press Esc to go back to the list.")
		return p.String()
	}
	if s.copied {
		p.styled(faint, "The ID was sent to your clipboard, if your terminal allows that.")
		p.gap()
	}
	if text := flagHelp(g); text != "" {
		p.styled(warned, "Note: "+text)
		p.gap()
	}
	guestLines(p, s.u.opts.Clock, g)
	return s.scroll.view(p.lines, height)
}

func wayForwardFromDetails(err error) string {
	if needsSignIn(err) {
		return "Press Esc, then l to sign in again."
	}
	return "Press r to try again now."
}

// guestLines describes a user completely.
func guestLines(p *page, clock core.Clock, g app.Guest) {
	line := func(label, value string) { p.item(cell(label, 38), core.SanitizeText(value)) }
	line("Name", g.Name)
	line("ID", g.ID)
	line("Status", statusText(g))
	line("Time left", timeLeft(clock, g))
	if g.Expires.IsZero() {
		line("Expires", "unknown")
	} else {
		line("Expires", localTime(clock, g.Expires))
		then := "the account is deleted"
		if g.OnExpiry == core.ActionDisable {
			then = "the account is disabled, not deleted"
		}
		line("When the time runs out", then)
	}
	line("Last activity", localTime(clock, g.LastActivity))

	p.gap()
	p.styled(bold, "Signed-in devices")
	if len(g.Sessions) == 0 {
		p.line("None right now")
	}
	sessionLines(p, g.Sessions)

	p.gap()
	p.styled(bold, "Permissions")
	for _, x := range g.Permissions {
		line(x.Label, x.Value)
	}
}
