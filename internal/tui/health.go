package tui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/service"
)

// usualHealth is where the service answers if it runs on this computer.
const usualHealth = "http://" + service.DefaultHealthListen + "/healthz"

const healthIntro = "The background service removes users when their time runs out. " +
	"With its health address, passerby can tell whether it is running. If it runs on this computer with its usual settings, the address is:"

// healthAddress sets or clears where the background service of a server answers.
type healthAddress struct {
	u       *ui
	server  config.Server
	form    form
	problem string
	silent  string // The address that did not answer, while asking what to do.
	call    call
	saved   func(string) // Told what happened.
}

func newHealthAddress(u *ui, server config.Server, saved func(string)) *healthAddress {
	return &healthAddress{u: u, server: server, saved: saved, form: newForm(newField(
		"Health address for "+server.Name, "Leave it empty to remove the address.", server.HealthURL, false))}
}

func (s *healthAddress) title() string  { return "Background service for " + s.server.Name }
func (s *healthAddress) start() tea.Cmd { return nil }
func (s *healthAddress) close()         { s.call.stop() }

func (s *healthAddress) address() string { return strings.TrimSpace(s.form.value(0)) }

func (s *healthAddress) update(msg tea.Msg) tea.Cmd {
	if value, ok := s.call.take(msg); ok {
		err, _ := value.(error)
		_, mistake := errors.AsType[app.InputError](err)
		switch {
		case err == nil:
			return s.save("The background service answers. The health address is saved.")
		case mistake:
			s.problem = explain(err)
		default:
			s.problem, s.silent = explain(err), s.address()
		}
		return nil
	}
	key := ""
	if press, ok := msg.(tea.KeyPressMsg); ok {
		key = press.String()
	} else if _, ok := msg.(tea.PasteMsg); !ok {
		return nil
	}
	switch {
	case s.call.active():
		if key == "esc" {
			s.call.stop()
		}
	case s.silent != "":
		switch key {
		case "y":
			return s.save("The health address is saved, but the background service did not answer there yet.")
		case "n", "esc", "enter":
			s.silent, s.problem = "", ""
		}
	case key == "esc":
		return s.u.pop()
	case key == "tab":
		s.form.fields[0].input.SetValue(usualHealth)
		s.form.fields[0].input.CursorEnd()
	case s.form.update(msg):
		return s.submit()
	default:
		s.problem = ""
	}
	return nil
}

func (s *healthAddress) submit() tea.Cmd {
	address := s.address()
	if address == "" {
		if s.server.HealthURL == "" {
			s.problem = "Type the address first. Tab fills in the usual one."
			return nil
		}
		return s.save("The health address was removed.")
	}
	s.problem = ""
	return s.u.run(&s.call, func(ctx context.Context) any { return app.CheckHealthURL(ctx, address) })
}

func (s *healthAddress) save(text string) tea.Cmd {
	s.silent = ""
	if err := app.SetHealthURL(s.u.opts.Store, s.server.Name, s.address()); err != nil {
		s.problem = explain(err)
		return nil
	}
	s.u.reconnect(s.server.Name)
	s.saved(text)
	return s.u.pop()
}

// reconnect makes the list of this server use the newest settings.
func (u *ui) reconnect(server string) {
	for _, s := range u.stack {
		if list, ok := s.(*users); ok && list.name == server {
			list.service, list.watched = nil, nil
		}
	}
}

func (s *healthAddress) keys() []hint {
	stop := hint{"ctrl+c", "quit"}
	switch {
	case s.call.active():
		return []hint{{"esc", "cancel"}, stop}
	case s.silent != "":
		return []hint{{"y", "yes, save it anyway"}, {"n", "no, change it"}, stop}
	}
	return []hint{{"enter", "check and save"}, {"tab", "fill in the usual address"}, {"esc", "go back"}, stop}
}

func (s *healthAddress) view(width, _ int) string {
	p := &page{width: width}
	p.text(healthIntro)
	p.line("  " + usualHealth)
	p.gap()
	s.form.view(p)
	switch {
	case s.call.active():
		p.text("Asking the background service...")
	case s.silent != "":
		p.styled(bad, "Problem: "+s.problem)
		p.styled(bold, "Save this address anyway?")
	case s.problem != "":
		p.styled(bad, "Problem: "+s.problem)
	case core.SanitizeText(s.server.HealthURL) == "":
		p.styled(faint, "No address is saved now.")
	}
	return p.String()
}
