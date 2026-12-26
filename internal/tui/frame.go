package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/anbarsaleem/passerby/internal/core"
)

const (
	minWidth, minHeight = 80, 22 // A terminal of 80 by 24 loses a line or two to tmux.
	// maxName leaves no room for a name to pose as part of the interface.
	maxName      = 40
	maxErrorText = 400
	margin       = "  "
)

// Colours only repeat what the words say. These are the terminal's own.
var (
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
	good   = lipgloss.NewStyle().Foreground(lipgloss.Green)
	warned = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Yellow)
	bad    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Red)
	chosen = lipgloss.NewStyle().Bold(true).Reverse(true)
)

func (u *ui) tooSmall() bool { return u.width < minWidth || u.height < minHeight }

// View implements tea.Model.
func (u *ui) View() (view tea.View) {
	defer func() {
		if r := recover(); r != nil {
			if u.crash == nil {
				u.crash = crashError(r)
			}
			view = tea.NewView("passerby ran into a problem. Press Ctrl+C to quit.")
			view.AltScreen = true
		}
	}()
	view = tea.NewView(u.render())
	view.AltScreen = true
	view.WindowTitle = "passerby"
	return view
}

func (u *ui) render() string {
	switch {
	case u.width == 0 || u.height == 0:
		return ""
	case u.quitting:
		return u.frame("Stopping", u.stopping(), []hint{{"ctrl+c", "stop without waiting"}})
	case u.tooSmall():
		return clip(ansi.Wrap(u.smallText(), u.width, ""), u.width, u.height)
	}
	s := u.top()
	hints := s.keys()
	return u.frame(s.title(), s.view(u.width-2*len(margin), u.bodyHeight(hints)), hints)
}

func (u *ui) smallText() string {
	text := fmt.Sprintf("This window is too small: %d by %d. passerby needs %d by %d. ", u.width, u.height, minWidth, minHeight)
	if top, ok := u.top().(holder); ok && top.unseen() {
		quit := "or press Ctrl+C twice to quit without it. "
		if top.asked() {
			quit = "or press Ctrl+C AGAIN to quit without it. "
		}
		return "The new user is ready, but you have not copied its password. Make this window larger to see it, " + quit + text
	}
	return text + "Make it larger, or press Ctrl+C to quit."
}

// canAsk reports whether a question before quitting could be read.
func (u *ui) canAsk() bool {
	if u.width < 1 || u.height < 1 {
		return false
	}
	return !u.tooSmall() || strings.Count(ansi.Wrap(u.smallText(), u.width, ""), "\n") < u.height
}

func (u *ui) stopping() string {
	p := page{width: max(1, u.width-2*len(margin))}
	if t := u.jobs.running(); t != nil {
		t.viewStopping(&p)
	} else if u.jobs.signingIn() {
		p.text("Cancelling the sign-in and signing out again, so that nothing stays behind on the server.")
		p.gap()
		p.text("This takes a few seconds at most.")
	} else {
		p.text("Stopping...")
	}
	return p.String()
}

// bodyHeight is what the title, two lines and the keys leave over.
func (u *ui) bodyHeight(hints []hint) int {
	return max(1, u.height-5-len(u.footer(hints)))
}

func (u *ui) frame(title, body string, hints []hint) string {
	footer := u.footer(hints)
	height := u.bodyHeight(hints)
	rule := faint.Render(strings.Repeat("─", u.width))

	lines := []string{" " + bold.Render("passerby") + "  " + title, rule, ""}
	var content []string
	if body != "" {
		content = strings.Split(body, "\n")
	}
	for i := range height {
		line := ""
		if i < len(content) {
			line = margin + content[i]
		}
		lines = append(lines, line)
	}
	lines = append(append(lines, "", rule), footer...)
	return clip(strings.Join(lines, "\n"), u.width, u.height)
}

func (u *ui) footer(hints []hint) []string {
	var lines []string
	line, used := "", 0
	for _, h := range hints {
		width := ansi.StringWidth(h.key + " " + h.does)
		if used > 0 && used+3+width > u.width-2 {
			lines, line, used = append(lines, line), "", 0
		}
		if used > 0 {
			line, used = line+"   ", used+3
		}
		line, used = line+bold.Render(h.key)+" "+h.does, used+width
	}
	lines = append(lines, line)
	for i := range lines {
		lines[i] = " " + lines[i]
	}
	return lines
}

func clip(text string, width, height int) string {
	lines := strings.Split(text, "\n")
	lines = lines[:min(len(lines), height)]
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], width, "…")
	}
	return strings.Join(lines, "\n")
}

// page collects lines of text for a screen.
type page struct {
	width int
	lines []string
}

func (p *page) gap() { p.lines = append(p.lines, "") }

// line adds one line as it is.
func (p *page) line(text string) { p.lines = append(p.lines, text) }

// text adds a paragraph and wraps it.
func (p *page) text(text string) { p.styled(lipgloss.NewStyle(), text) }

func (p *page) styled(style lipgloss.Style, text string) {
	for line := range strings.SplitSeq(ansi.Wrap(text, p.width, ""), "\n") {
		p.lines = append(p.lines, style.Render(line))
	}
}

// item adds a paragraph with a hanging indent.
func (p *page) item(label, text string) {
	indent := strings.Repeat(" ", ansi.StringWidth(label)+1)
	for i, line := range strings.Split(ansi.Wrap(text, p.width-len(indent), ""), "\n") {
		if i == 0 {
			p.lines = append(p.lines, label+" "+line)
		} else {
			p.lines = append(p.lines, indent+line)
		}
	}
}

// problem adds an error, if there is one.
func (p *page) problem(text string) {
	if text != "" {
		p.styled(bad, "Problem: "+text)
		p.gap()
	}
}

func (p *page) String() string { return strings.Join(p.lines, "\n") }

// scroller shows part of a text that is too long for the screen.
type scroller struct{ offset int }

func (s *scroller) key(key string, page int) bool {
	switch key {
	case "up", "k":
		s.offset--
	case "down", "j":
		s.offset++
	case "pgup":
		s.offset -= page
	case "pgdown", "space":
		s.offset += page
	case "home":
		s.offset = 0
	case "end":
		s.offset = 1 << 20
	default:
		return false
	}
	return true
}

func (s *scroller) view(lines []string, height int) string {
	if len(lines) <= height {
		s.offset = 0
		return strings.Join(lines, "\n")
	}
	room := height - 2
	s.offset = max(0, min(s.offset, len(lines)-room))
	shown := append([]string{}, lines[s.offset:s.offset+room]...)
	where := fmt.Sprintf("Lines %d to %d of %d. ", s.offset+1, s.offset+room, len(lines))
	switch {
	case s.offset+room == len(lines):
		where += "This is the end."
	default:
		where += "Press the down arrow for more."
	}
	return strings.Join(append(shown, "", faint.Render(where)), "\n")
}

// pinned scrolls the first lines and always shows the last ones.
func (s *scroller) pinned(top, bottom []string, height int) string {
	return s.view(top, max(3, height-len(bottom))) + "\n" + strings.Join(bottom, "\n")
}

// cell cuts or pads text to exactly this many cells.
func cell(text string, width int) string {
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text)))
}

// showName makes a name from a server safe to show in a sentence.
func showName(name string) string {
	name = core.SanitizeTextLimit(name, maxName)
	if name == "" {
		return "(no name)"
	}
	return name
}

func localTime(clock core.Clock, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.In(clock.Now().Location()).Format("2006-01-02 15:04 MST (UTC-07:00)")
}
