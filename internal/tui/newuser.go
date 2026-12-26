package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

type newStep int

const (
	newName newStep = iota
	newTime
	newEnding
	newScope
	newPick
	newPermissions
	newReview
	newBusy
	newCard
	newFailed
)

// choices is what a new user will be like. Both interfaces use it.
type choices struct {
	name   string
	limit  app.TimeLimit
	action core.ExpiryAction
	// some means only the ticked libraries, by ID.
	some      bool
	libraries []core.Library
	ticked    map[string]bool
	on        []bool // One for each of policy.Permissions.
	devices   int
}

var (
	endings = []string{
		"Delete the account. Nothing of it is left on the server.",
		"Disable the account. It stays, but nobody can sign in with it.",
	}
	endingActions = []core.ExpiryAction{core.ActionDelete, core.ActionDisable}
	scopes        = []string{
		"All libraries, also ones that are added later",
		"Only some libraries, which you pick next",
	}
)

func newChoices() choices {
	c := choices{action: core.ActionDelete, ticked: make(map[string]bool), devices: preset().MaxSessions}
	for _, p := range policy.Permissions() {
		c.on = append(c.on, slices.Contains(preset().Permissions, p.Name))
	}
	return c
}

func preset() policy.Preset { return policy.Presets()[0] }

func (c *choices) picked() []core.Library {
	var list []core.Library
	for _, l := range c.libraries {
		if c.some && c.ticked[l.ID] {
			list = append(list, l)
		}
	}
	return list
}

var errNoLibrary = errors.New("no library is chosen")

// request fails rather than turn "none" into an empty list, which means all.
func (c *choices) request() (app.CreateRequest, error) {
	req := app.CreateRequest{Name: c.name, Limit: c.limit, Preset: preset().Name, OnExpiry: c.action}
	for _, l := range c.picked() {
		req.Libraries = append(req.Libraries, l.ID)
	}
	if c.some && len(req.Libraries) == 0 {
		return app.CreateRequest{}, errNoLibrary
	}
	for i, p := range policy.Permissions() {
		usual := slices.Contains(preset().Permissions, p.Name)
		switch {
		case c.on[i] && !usual:
			req.Allow = append(req.Allow, p.Name)
		case !c.on[i] && usual:
			req.Deny = append(req.Deny, p.Name)
		}
	}
	if c.devices != preset().MaxSessions {
		req.MaxSessions = c.devices
	}
	return req, nil
}

// checked is what a dry run found out.
type checked struct {
	app.Created
	unhealthy string // Why the health check would refuse the user.
}

// dryRun does every check. If only the health check refuses, it does the others too.
func dryRun(ctx context.Context, service *app.Service, req app.CreateRequest) (any, error) {
	req.DryRun = true
	created, err := service.Create(ctx, req)
	health, refused := errors.AsType[app.HealthError](err)
	if !refused {
		return checked{Created: created}, err
	}
	req.SkipHealthCheck = true
	created, err = service.Create(ctx, req)
	return checked{created, sentence(core.SanitizeTextLimit(health.Error(), maxErrorText))}, err
}

// newUser creates a temporary user, step by step.
type newUser struct {
	u      *ui
	server string
	step   newStep
	choices

	nameForm form
	time     timeChoice
	ending   menu
	scope    menu
	atLib    int
	atSwitch int

	req     app.CreateRequest // What was checked, and what will be created.
	checked *checked
	anyway  bool // Asking whether to create it without a healthy service.
	problem string
	notice  string

	call      call
	task      *task
	cancelled bool

	created app.Created // Holds the password, until the card is left.
	copied  string
	leaving bool
	scroll  scroller
	height  int
}

func newNewUser(u *ui, server string) *newUser {
	return &newUser{
		u: u, server: server, choices: newChoices(),
		nameForm: newForm(newField("Name of the guest", "The guest types this name to sign in to Jellyfin.", "", false)),
		time:     newTimeChoice(u.opts.Clock, ""),
		ending:   menu{items: endings}, scope: menu{items: scopes},
	}
}

func (s *newUser) title() string {
	number := map[newStep]string{
		newName: "step 1 of 6, name", newTime: "step 2 of 6, time", newEnding: "step 3 of 6, what happens at the end",
		newScope: "step 4 of 6, libraries", newPick: "step 4 of 6, libraries", newPermissions: "step 5 of 6, permissions",
		newReview: "step 6 of 6, review",
	}[s.step]
	if number == "" {
		return "New user on " + s.server
	}
	return "New user on " + s.server + ": " + number
}

func (s *newUser) start() tea.Cmd { return nil }

func (s *newUser) close() {
	s.call.stop()
	s.created = app.Created{}
}

// hold keeps Ctrl+C from throwing away a password that nobody has.
func (s *newUser) hold() bool {
	if s.step != newCard || s.copied != "" || s.leaving {
		return false
	}
	s.leaving = true
	return true
}

func (s *newUser) busy() bool { return s.call.active() }

// goTo opens a step and drops a request that belonged to the one before.
func (s *newUser) goTo(step newStep) tea.Cmd {
	s.call.stop()
	s.step, s.problem, s.notice, s.anyway, s.scroll = step, "", "", false, scroller{}
	return nil
}

func (s *newUser) update(msg tea.Msg) tea.Cmd {
	if value, ok := s.call.take(msg); ok {
		if r, ok := value.(result); ok {
			return s.answered(r)
		}
		return nil
	}
	key := ""
	if press, ok := msg.(tea.KeyPressMsg); ok {
		key = press.String()
	} else if _, ok := msg.(tea.PasteMsg); !ok {
		return nil
	}
	switch s.step {
	case newName:
		return s.updateName(msg, key)
	case newTime:
		if key == "esc" {
			return s.goTo(newName)
		}
		if s.time.update(msg) {
			if _, err := s.time.end(time.Time{}); err == nil {
				s.limit = s.time.limit()
				return s.goTo(newEnding)
			}
		}
	case newEnding:
		switch key {
		case "esc":
			return s.goTo(newTime)
		case "enter":
			s.action = endingActions[s.ending.at]
			return s.goTo(newScope)
		}
		s.ending.key(key)
	case newScope:
		switch key {
		case "esc":
			return s.goTo(newEnding)
		case "enter":
			if s.some = s.scope.at == 1; !s.some {
				return s.goTo(newPermissions)
			}
			_ = s.goTo(newPick)
			if s.libraries == nil {
				return s.load()
			}
			return nil
		}
		s.scope.key(key)
	case newPick:
		return s.updatePick(key)
	case newPermissions:
		return s.updatePermissions(key)
	case newReview:
		return s.updateReview(key)
	case newBusy:
		if key == "esc" && !s.cancelled {
			s.cancelled = true
			s.call.abort() // The answer comes once everything is undone.
		}
	case newCard:
		return s.updateCard(key)
	case newFailed:
		if key == "enter" || key == "esc" {
			return s.u.back("")
		}
		s.scroll.key(key, max(1, s.height-3))
	}
	return nil
}

func (s *newUser) updateName(msg tea.Msg, key string) tea.Cmd {
	if s.busy() {
		if key == "esc" {
			s.call.stop()
		}
		return nil
	}
	if key == "esc" {
		return s.u.back("")
	}
	if !s.nameForm.update(msg) {
		s.problem = ""
		return nil
	}
	s.name = s.typedName()
	if app.CheckName(s.name) != nil {
		return nil // The screen says why.
	}
	s.problem = ""
	name := s.name
	return s.u.ask(&s.call, s.server, func(ctx context.Context, service *app.Service) (any, error) {
		return nil, service.CheckNewName(ctx, name)
	})
}

func (s *newUser) typedName() string { return strings.TrimSpace(s.nameForm.value(0)) }

func (s *newUser) load() tea.Cmd {
	s.problem = ""
	return s.u.ask(&s.call, s.server, func(ctx context.Context, service *app.Service) (any, error) {
		return service.Libraries(ctx)
	})
}

func (s *newUser) updatePick(key string) tea.Cmd {
	if key == "esc" {
		return s.goTo(newScope)
	}
	if s.busy() {
		return nil
	}
	last := len(s.libraries) - 1
	switch key {
	case "r":
		return s.load()
	case "enter":
		switch {
		case s.libraries == nil:
			return s.load()
		case len(s.picked()) == 0:
			s.problem = noneChosen
			return nil
		}
		return s.goTo(newPermissions)
	case "space":
		if last >= 0 {
			id := s.libraries[s.atLib].ID
			s.ticked[id] = !s.ticked[id]
			s.problem = ""
		}
	case "up", "k":
		s.atLib--
	case "down", "j":
		s.atLib++
	case "pgup":
		s.atLib -= 10
	case "pgdown":
		s.atLib += 10
	case "home":
		s.atLib = 0
	case "end":
		s.atLib = last
	}
	s.atLib = max(0, min(s.atLib, last))
	return nil
}

func (s *newUser) updatePermissions(key string) tea.Cmd {
	switch key {
	case "esc":
		if s.some {
			return s.goTo(newPick)
		}
		return s.goTo(newScope)
	case "enter":
		_ = s.goTo(newReview)
		return s.check()
	case "up", "k", "shift+tab":
		s.atSwitch = max(0, s.atSwitch-1)
	case "down", "j", "tab":
		s.atSwitch = min(len(s.on), s.atSwitch+1)
	case "space":
		if s.atSwitch < len(s.on) {
			s.on[s.atSwitch] = !s.on[s.atSwitch]
		}
	case "left", "-":
		if s.atSwitch == len(s.on) {
			s.devices = max(1, s.devices-1)
		}
	case "right", "+":
		if s.atSwitch == len(s.on) {
			s.devices = min(policy.MaxSessionsLimit, s.devices+1)
		}
	}
	return nil
}

// check asks package app what it would do, without changing anything.
func (s *newUser) check() tea.Cmd {
	s.problem, s.notice, s.anyway, s.checked = "", "", false, nil
	req, err := s.request()
	if err != nil {
		_ = s.goTo(newPick)
		s.problem = noneChosen
		return nil
	}
	s.req = req
	return s.u.ask(&s.call, s.server, func(ctx context.Context, service *app.Service) (any, error) {
		return dryRun(ctx, service, req)
	})
}

func (s *newUser) updateReview(key string) tea.Cmd {
	if s.anyway {
		switch key {
		case "y":
			return s.create(true)
		case "n", "esc", "enter":
			s.anyway = false
		}
		return nil
	}
	switch {
	case key == "esc":
		return s.goTo(newPermissions)
	case s.busy():
	case key == "r":
		return s.check()
	case s.checked == nil:
	case key == "y" && s.checked.unhealthy == "":
		return s.create(false)
	case key == "a" && s.checked.unhealthy != "":
		s.anyway = true
	default:
		s.scroll.key(key, max(1, s.height/2))
	}
	return nil
}

func (s *newUser) create(anyway bool) tea.Cmd {
	_ = s.goTo(newBusy)
	req := s.req
	req.SkipHealthCheck = anyway
	s.cancelled = false
	s.task = &task{kind: creating, name: req.Name, clock: s.u.opts.Clock}
	return s.u.change(&s.call, s.server, s.task, func(ctx context.Context, service *app.Service) (any, error) {
		return service.Create(ctx, req)
	})
}

func (s *newUser) answered(r result) tea.Cmd {
	switch s.step {
	case newName:
		if r.err != nil {
			s.problem = explain(r.err)
			return nil
		}
		return s.goTo(newTime)
	case newPick:
		if r.err != nil {
			s.problem = explain(r.err)
			return nil
		}
		libraries, _ := r.value.([]core.Library)
		s.libraries = append([]core.Library{}, libraries...) // Not nil: they are loaded.
		s.atLib = 0
	case newReview:
		if r.err != nil {
			s.problem = explain(r.err)
			return nil
		}
		if value, ok := r.value.(checked); ok {
			s.checked = &value
		}
	case newBusy:
		s.finished(r)
	}
	return nil
}

func (s *newUser) finished(r result) {
	s.u.hear(s.task)
	if r.err == nil {
		_ = s.goTo(newCard)
		s.created, _ = r.value.(app.Created)
		s.copied, s.leaving = "", false
		return
	}
	if staysBehind(r.err) {
		_ = s.goTo(newFailed)
		s.problem = explain(r.err)
		return
	}
	_ = s.goTo(newReview)
	switch health, unhealthy := errors.AsType[app.HealthError](r.err); {
	case errors.Is(r.err, context.Canceled) && s.task.id != "":
		s.notice = "Cancelled. The new user was already on the server and has been deleted again."
	case errors.Is(r.err, context.Canceled):
		s.notice = "Cancelled. No user was created."
	case unhealthy && s.checked != nil:
		s.checked.unhealthy = sentence(core.SanitizeTextLimit(health.Error(), maxErrorText))
	default:
		s.problem = explain(r.err)
	}
}

func (s *newUser) updateCard(key string) tea.Cmd {
	if s.leaving {
		switch key {
		case "y":
			id := s.created.Guest.ID
			s.created = app.Created{}
			return s.u.back(id)
		case "n", "esc", "enter":
			s.leaving = false
		}
		return nil
	}
	switch key {
	case "c":
		s.copied = "The whole card"
		return tea.SetClipboard(cardText(s.u.opts.Clock, s.created))
	case "p":
		s.copied = "The password"
		return tea.SetClipboard(s.created.Password.Reveal())
	case "enter", "esc":
		s.leaving = true
		if s.copied != "" {
			return s.updateCard("y")
		}
	default:
		s.scroll.key(key, max(1, s.height/2))
	}
	return nil
}

// cardLines are what the guest needs.
func cardLines(clock core.Clock, c app.Created) [][2]string {
	return [][2]string{
		{"Address:  ", core.SanitizeText(c.Address)},
		{"User name:", core.SanitizeText(c.Guest.Name)},
		{"Password: ", c.Password.Reveal()},
		{"Expires:  ", localTime(clock, c.Guest.Expires)},
	}
}

func cardText(clock core.Clock, c app.Created) string {
	var b strings.Builder
	for _, line := range cardLines(clock, c) {
		fmt.Fprintf(&b, "%s %s\n", line[0], line[1])
	}
	return b.String()
}
