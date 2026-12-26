package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/ttl"
)

// menu is a list to choose one item from.
type menu struct {
	items []string
	at    int
}

func (m *menu) key(key string) {
	switch key {
	case "up", "shift+tab":
		m.at = (m.at + len(m.items) - 1) % len(m.items)
	case "down", "tab":
		m.at = (m.at + 1) % len(m.items)
	}
}

func (m *menu) view(p *page) {
	for i, item := range m.items {
		choiceLine(p, item, i == m.at)
	}
}

func choiceLine(p *page, text string, at bool) {
	if at {
		p.line(chosen.Render("> " + text + " "))
	} else {
		p.line("  " + text)
	}
}

var spans = []struct{ name, ttl string }{{"1 hour", "1h"}, {"1 day", "1d"}, {"3 days", "3d"}, {"1 week", "1w"}}

const customHelp = `Type a duration, such as 12h, 3d or 1w2d, or an end, such as 2030-01-31 or 2030-01-31 18:00`

// timeChoice asks for a time limit: one of spans, or anything the commands take.
type timeChoice struct {
	clock  core.Clock
	menu   menu
	custom form
}

func newTimeChoice(clock core.Clock, suffix string) timeChoice {
	t := timeChoice{clock: clock, menu: menu{at: 1}, custom: newForm(newField("", "", "", false))}
	for _, span := range spans {
		t.menu.items = append(t.menu.items, span.name+suffix)
	}
	t.menu.items = append(t.menu.items, "Another time, which you type")
	return t
}

func (t *timeChoice) typing() bool { return t.menu.at == len(spans) }

// update reports whether Enter was pressed on something that is not empty.
func (t *timeChoice) update(msg tea.Msg) bool {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "up", "down", "tab", "shift+tab":
			t.menu.key(key.String())
			return false
		case "enter":
			return !t.typing() || t.text() != ""
		}
	}
	if t.typing() {
		t.custom.update(msg)
	}
	return false
}

func (t *timeChoice) text() string { return strings.TrimSpace(t.custom.value(0)) }

func (t *timeChoice) limit() app.TimeLimit {
	zone := t.clock.Now().Location()
	if t.typing() {
		return app.ParseLimit(t.text(), zone)
	}
	return app.TimeLimit{TTL: spans[t.menu.at].ttl, Location: zone}
}

// end is the end that follows from the choice. current is zero for a new user.
func (t *timeChoice) end(current time.Time) (time.Time, error) {
	return t.limit().End(current, t.clock.Now())
}

func (t *timeChoice) view(p *page) {
	t.menu.view(p)
	if t.typing() {
		field := &t.custom.fields[0]
		field.input.SetWidth(p.width - 8)
		p.line("    " + field.input.View())
		p.item("   ", customHelp)
	}
	p.gap()
}

// viewEnd shows the resulting end, or why there is none.
func (t *timeChoice) viewEnd(p *page, label string, current time.Time) {
	if t.typing() && t.text() == "" {
		p.item(label, "nothing typed yet")
		return
	}
	end, err := t.end(current)
	if err != nil {
		p.styled(bad, "Not possible: "+sentence(core.SanitizeTextLimit(err.Error(), maxErrorText)))
		return
	}
	p.item(label, endText(t.clock, end))
}

func endText(clock core.Clock, end time.Time) string {
	left := end.Sub(clock.Now())
	if left <= 0 {
		return localTime(clock, end) + ", which has passed"
	}
	return localTime(clock, end) + ", in " + ttl.Format(left)
}
