package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
)

// servers chooses between the saved servers.
type servers struct {
	u       *ui
	current string // Empty if none is open.
	list    []config.Server
	at      int
	problem string
	notice  string
	call    call
}

type defaultSaved struct{ err error }

func newServers(u *ui, current string) *servers {
	s := &servers{u: u, current: current, list: u.opts.Store.Servers()}
	for i, server := range s.list {
		if server.Name == current {
			s.at = i
		}
	}
	return s
}

func (s *servers) title() string  { return "Switch server" }
func (s *servers) start() tea.Cmd { return nil }
func (s *servers) close()         { s.call.stop() }

func (s *servers) update(msg tea.Msg) tea.Cmd {
	if value, ok := s.call.take(msg); ok {
		if saved, ok := value.(defaultSaved); ok && saved.err != nil {
			s.problem = explain(saved.err)
		}
		return nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	s.notice = ""
	switch key.String() {
	case "up", "k":
		s.at = max(0, s.at-1)
	case "down", "j":
		s.at = min(len(s.list)-1, s.at+1)
	case "enter":
		return s.u.reset(newUsers(s.u, s.list[s.at].Name))
	case "d":
		s.problem = ""
		store, name := s.u.opts.Store, s.list[s.at].Name
		return s.u.run(&s.call, func(context.Context) any { return defaultSaved{store.SetDefault(name)} })
	case "h":
		server := s.list[s.at]
		return s.u.push(newHealthAddress(s.u, server, func(text string) {
			s.list, s.notice, s.problem = s.u.opts.Store.Servers(), server.Name+": "+text, ""
		}))
	case "a":
		return s.u.push(newSetup(s.u))
	case "esc":
		return s.u.pop()
	case "q":
		return s.u.quit()
	}
	return nil
}

func (s *servers) keys() []hint {
	keys := []hint{{"up/down", "choose"}, {"enter", "open"}, {"d", "make it the default"}, {"h", "health address"}, {"a", "add server"}}
	if s.current != "" {
		keys = append(keys, hint{"esc", "go back"})
	}
	return append(keys, hint{"q", "quit"})
}

func (s *servers) view(width, height int) string {
	p := &page{width: width}
	if s.current == "" {
		p.text("No default server is set. Choose one to open.")
	} else {
		p.text("Choose the server to open. The default one opens when jellyttl starts.")
	}
	p.gap()
	p.problem(s.problem)
	standard, _ := s.u.opts.Store.Default()
	if s.notice != "" {
		p.styled(good, s.notice)
		p.gap()
	}
	const after = 4 // The position and the health address, in two lines at most.
	rows := max(1, height-len(p.lines)-after)
	from := max(0, min(s.at-rows+1, len(s.list)-rows))
	for i := from; i < min(len(s.list), from+rows); i++ {
		server := s.list[i]
		text := cell(server.Name, 24) + "  " + core.SanitizeTextLimit(server.URL, 200)
		if server.Name == standard.Name {
			text = cell(server.Name+" (default)", 24) + "  " + core.SanitizeTextLimit(server.URL, 200)
		}
		text = cell(text, p.width-4)
		if i == s.at {
			p.line(chosen.Render("> " + text))
		} else {
			p.line("  " + text)
		}
	}
	if len(s.list) > rows {
		p.line(faint.Render(fmt.Sprintf("  Server %d of %d", s.at+1, len(s.list))))
	}
	p.gap()
	health := core.SanitizeTextLimit(s.list[s.at].HealthURL, 100)
	if health == "" {
		health = "not set up, press h"
	}
	p.item("Background service:", health)
	return p.String()
}
