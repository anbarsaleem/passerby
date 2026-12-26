package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

type step int

const (
	stepAddress step = iota
	stepPlainHTTP
	stepLook // Contacting the server, or saying why that failed.
	stepMethod
	stepCode
	stepPassword
	stepKey
	stepBusy
	stepDone
)

const (
	methodQuickConnect = iota
	methodPassword
	methodKey
)

var methods = []struct{ name, help string }{
	{"Quick Connect", "You get a code and approve it in Jellyfin. No password needed here."},
	{"User name and password", "The password is used once and not saved."},
	{"API key", "A key you made in Jellyfin's dashboard. It does not expire."},
}

// setup adds a server, or signs in to a saved one again if login is its name.
type setup struct {
	u     *ui
	login string
	step  step

	form    form // Of the current step.
	address form // Kept, so that going back loses nothing.
	add     app.NewServer
	flow    *app.SignInFlow
	method  int
	pending app.PendingQuickConnect
	expired bool
	copied  bool
	// openUntil is when the last code that was left without an approval expires.
	// Until then it still works and must not be approved.
	openUntil time.Time
	result    app.SignedIn
	problem   string

	call call
	// next is what to do once a cancelled request has really ended. A sign-in may
	// still have to sign out, or have just succeeded.
	next func() tea.Cmd
}

type (
	flowReady struct {
		flow *app.SignInFlow
		err  error
	}
	codeReady struct {
		pending app.PendingQuickConnect
		err     error
	}
	signInEnded struct {
		result app.SignedIn
		err    error
	}
)

func newSetup(u *ui) *setup {
	return &setup{u: u, step: stepAddress, address: newForm(
		newField("Address of your Jellyfin server", "The one you open in a browser, such as https://jellyfin.example.com", "", false),
		newField("Name", "Any short name, to tell your servers apart. You can keep this one.", freeName(u.opts.Store), false),
		newField("Health address of jellyttl's background service (optional)",
			"Leave this empty if you do not know what it is.", "", false),
	)}
}

func newLogin(u *ui, name string) *setup { return &setup{u: u, login: name, step: stepLook} }

// freeName suggests a name that no saved server has.
func freeName(store *config.Store) string {
	taken := make(map[string]bool)
	for _, server := range store.Servers() {
		taken[server.Name] = true
	}
	name := "home"
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("home-%d", i)
	}
	return name
}

func (s *setup) title() string {
	switch {
	case s.login != "":
		return "Sign in again to " + s.login
	case len(s.u.opts.Store.Servers()) == 0 || s.step == stepDone && len(s.u.stack) == 1:
		return "First-time setup"
	}
	return "Add a server"
}

func (s *setup) start() tea.Cmd {
	if s.login != "" {
		return s.look()
	}
	return nil
}

func (s *setup) close() {
	s.call.stop()
	s.form = form{}
}

func (s *setup) deps() app.SignInDeps {
	return app.SignInDeps{Store: s.u.opts.Store, Clock: s.u.opts.Clock, Version: s.u.opts.Version}
}

// look contacts the server without signing in.
func (s *setup) look() tea.Cmd {
	s.step, s.problem = stepLook, ""
	add, login, deps, begin := s.add, s.login, s.deps(), s.u.beginAdd
	return s.u.run(&s.call, func(ctx context.Context) any {
		if login != "" {
			flow, err := app.BeginLogin(ctx, deps, login)
			return flowReady{flow, err}
		}
		flow, err := begin(ctx, deps, add)
		return flowReady{flow, err}
	})
}

func (s *setup) getCode() tea.Cmd {
	s.step, s.problem, s.pending, s.expired, s.copied = stepCode, "", app.PendingQuickConnect{}, false, false
	flow := s.flow
	return s.u.run(&s.call, func(ctx context.Context) any {
		pending, err := flow.StartQuickConnect(ctx)
		return codeReady{pending, err}
	})
}

func (s *setup) signIn(codeUntil time.Time, work func(context.Context) (app.SignedIn, error)) tea.Cmd {
	return s.u.run(&s.call, func(ctx context.Context) any {
		result, err := s.u.jobs.signIn(codeUntil, func() (app.SignedIn, error) { return work(ctx) })
		return signInEnded{result, err}
	})
}

// leave cancels the running request, waits for it to end and goes on with next.
func (s *setup) leave(next func() tea.Cmd) tea.Cmd {
	if !s.call.active() {
		return next()
	}
	s.next = next
	s.call.abort()
	return nil
}

func (s *setup) toAddress() tea.Cmd {
	if s.login != "" {
		return s.u.pop()
	}
	s.step, s.problem, s.flow = stepAddress, "", nil
	s.address.move(-s.address.focus)
	s.add.AllowInsecure = false
	return nil
}

func (s *setup) toMethod() tea.Cmd {
	s.form = form{}
	s.step, s.problem = stepMethod, ""
	return nil
}

func (s *setup) update(msg tea.Msg) tea.Cmd {
	if value, ok := s.call.take(msg); ok {
		return s.answered(value)
	}
	if s.next != nil {
		return nil
	}
	key := ""
	if press, ok := msg.(tea.KeyPressMsg); ok {
		key = press.String()
	} else if _, ok := msg.(tea.PasteMsg); !ok {
		return nil
	}
	switch s.step {
	case stepAddress:
		if key == "esc" {
			return s.u.pop()
		}
		if s.address.update(msg) {
			return s.submitAddress()
		}
	case stepPlainHTTP:
		switch key {
		case "y":
			s.add.AllowInsecure = true
			return s.look()
		case "n", "esc":
			return s.toAddress()
		}
	case stepLook:
		switch {
		case key == "esc":
			return s.leave(s.toAddress)
		case key == "enter" && !s.call.active():
			return s.look()
		}
	case stepMethod:
		return s.chooseMethod(key)
	case stepCode:
		switch key {
		case "esc":
			return s.leave(s.toMethod)
		case "n":
			return s.leave(s.getCode)
		case "c":
			if s.pending.Code != "" && !s.expired {
				s.copied = true
				return tea.SetClipboard(s.pending.Code)
			}
		}
	case stepPassword, stepKey:
		if key == "esc" {
			return s.toMethod()
		}
		if s.form.update(msg) {
			return s.submitForm()
		}
	case stepBusy:
		if key == "esc" {
			return s.leave(s.toMethod)
		}
	case stepDone:
		if key == "enter" {
			return s.u.reset(newUsers(s.u, s.result.Server.Name))
		}
	}
	return nil
}

func (s *setup) submitAddress() tea.Cmd {
	s.problem = ""
	s.add = app.NewServer{
		URL:       strings.TrimSpace(s.address.value(0)),
		Name:      strings.TrimSpace(s.address.value(1)),
		HealthURL: strings.TrimSpace(s.address.value(2)),
	}
	if !strings.Contains(s.add.URL, "://") {
		s.problem = "The address must start with https:// or, on your own network, with http://. For example: https://jellyfin.example.com"
		s.address.move(-s.address.focus)
		return nil
	}
	return s.look()
}

func (s *setup) chooseMethod(key string) tea.Cmd {
	switch key {
	case "esc":
		return s.toAddress()
	case "up", "k":
		s.method = (s.method + len(methods) - 1) % len(methods)
	case "down", "j", "tab":
		s.method = (s.method + 1) % len(methods)
	case "enter":
		return s.startMethod()
	}
	return nil
}

func (s *setup) startMethod() tea.Cmd {
	s.problem = ""
	switch s.method {
	case methodQuickConnect:
		return s.getCode()
	case methodPassword:
		s.step, s.form = stepPassword, newForm(
			newField("User name", "An administrator of this Jellyfin server", "", false),
			newField("Password", "Shown as stars", "", true))
	case methodKey:
		s.step, s.form = stepKey, newForm(newField("API key", "Shown as stars", "", true))
	}
	return nil
}

func (s *setup) submitForm() tea.Cmd {
	flow, method := s.flow, s.step
	if method == stepKey {
		key := s.form.takeSecret(0)
		if key.IsEmpty() {
			s.problem = "Type or paste the API key first."
			return nil
		}
		s.step, s.problem = stepBusy, ""
		return s.signIn(time.Time{}, func(ctx context.Context) (app.SignedIn, error) { return flow.UseAPIKey(ctx, key) })
	}
	name := strings.TrimSpace(s.form.value(0))
	if name == "" {
		s.problem = "Type the user name first."
		s.form.move(-s.form.focus)
		return nil
	}
	password := s.form.takeSecret(1)
	s.step, s.problem = stepBusy, ""
	return s.signIn(time.Time{}, func(ctx context.Context) (app.SignedIn, error) { return flow.SignInWithPassword(ctx, name, password) })
}

// answered handles the end of a request, also of a cancelled one.
func (s *setup) answered(value any) tea.Cmd {
	next := s.next
	s.next = nil
	if ended, ok := value.(signInEnded); ok {
		switch {
		case ended.err == nil: // Even if it was cancelled: the server is saved now.
			s.form = form{}
			s.step, s.problem, s.result = stepDone, "", ended.result
			return nil
		case leavesToken(ended.err):
			s.toMethod()
			s.problem = explain(ended.err)
			return nil
		case leavesCode(ended.err):
			s.openUntil = s.pending.Expires
		}
	}
	if next != nil {
		return next()
	}
	switch value := value.(type) {
	case flowReady:
		return s.found(value)
	case codeReady:
		if value.err != nil {
			s.toMethod()
			s.problem = explain(value.err)
			return nil
		}
		s.pending = value.pending
		s.u.jobs.codeShown(value.pending.Expires)
		flow, pending := s.flow, value.pending
		return s.signIn(pending.Expires, func(ctx context.Context) (app.SignedIn, error) { return flow.FinishQuickConnect(ctx, pending) })
	case signInEnded:
		s.signInFailed(value.err)
	}
	return nil
}

func (s *setup) found(ready flowReady) tea.Cmd {
	switch {
	case ready.err == nil:
		s.flow = ready.flow
		s.toMethod()
	case s.login != "":
		s.problem = explain(ready.err)
	case errors.Is(ready.err, core.ErrInsecureURL) && !s.add.AllowInsecure:
		s.step = stepPlainHTTP
	default:
		s.toAddress()
		s.problem = explain(ready.err)
		if errors.Is(ready.err, app.ErrServerExists) {
			s.address.move(1)
		}
	}
	return nil
}

func (s *setup) signInFailed(err error) {
	switch {
	case errors.Is(err, app.ErrQuickConnectExpired):
		s.expired, s.openUntil = true, time.Time{} // The earlier one was older.
		return
	case errors.Is(err, app.ErrWrongPassword):
		s.step = stepPassword
		s.form.move(-s.form.focus)
	case errors.Is(err, core.ErrUnauthorized) && s.method == methodKey:
		s.step = stepKey
		s.problem = "The server does not accept this API key. Check that you copied all of it."
		return
	default:
		s.toMethod()
	}
	s.problem = explain(err)
}

func (s *setup) openCode() bool { return s.u.opts.Clock.Now().Before(s.openUntil) }

func (s *setup) keys() []hint {
	stop := hint{"ctrl+c", "quit"}
	if s.next != nil {
		return []hint{stop}
	}
	switch s.step {
	case stepAddress:
		keys := s.address.keys()
		if len(s.u.stack) > 1 {
			keys = append(keys, hint{"esc", "go back"})
		}
		return append(keys, stop)
	case stepPlainHTTP:
		return []hint{{"y", "yes, use plain HTTP"}, {"n", "no, change the address"}, stop}
	case stepLook:
		if !s.call.active() {
			return []hint{{"enter", "try again"}, {"esc", "go back"}, stop}
		}
	case stepMethod:
		return []hint{{"up/down", "choose"}, {"enter", "continue"}, {"esc", "go back"}, stop}
	case stepCode:
		keys := []hint{{"n", "new code"}}
		if s.pending.Code != "" && !s.expired {
			keys = append(keys, hint{"c", "copy the code"})
		}
		return append(keys, hint{"esc", "sign in another way"}, stop)
	case stepPassword, stepKey:
		return append(s.form.keys(), hint{"esc", "go back"}, stop)
	case stepDone:
		return []hint{{"enter", "go to your temporary users"}, stop}
	}
	return []hint{{"esc", "cancel"}, stop}
}

func (s *setup) view(width, _ int) string {
	p := &page{width: width}
	if s.next != nil {
		p.text("Cancelling. If you were being signed in, jellyttl signs out again first...")
		return p.String()
	}
	switch s.step {
	case stepAddress:
		if s.problem != "" {
			p.problem(s.problem) // Instead of the introduction, for room.
			s.address.view(p)
			break
		}
		if len(s.u.opts.Store.Servers()) == 0 {
			p.text("Welcome! jellyttl creates Jellyfin users that are for watching, not for managing the server, and removes them when their time runs out. " +
				"First, tell it where your Jellyfin server is.")
		} else {
			p.text("Tell jellyttl where the Jellyfin server is.")
		}
		p.gap()
		s.address.view(p)
	case stepPlainHTTP:
		p.styled(warned, "Warning: this address uses plain HTTP, without encryption")
		p.gap()
		p.text(core.SanitizeTextLimit(s.add.URL, 200))
		p.gap()
		p.text("Anyone on the network between here and the server could read your sign-in and take over the server. " +
			"Only say yes if both are on your own network. If the server has an https:// address, use that instead.")
		p.gap()
		p.styled(bold, "Use plain HTTP anyway?")
	case stepLook:
		if s.call.active() {
			p.text("Contacting the server...")
		} else {
			p.problem(s.problem)
			p.text("Press Enter to try again.")
		}
	case stepMethod:
		s.viewMethod(p)
	case stepCode:
		s.viewCode(p)
	case stepPassword:
		p.text(fmt.Sprintf("Sign in to %q with an administrator account.", showName(s.flow.Found().Info.Name)))
		p.gap()
		p.problem(s.problem)
		s.form.view(p)
	case stepKey:
		p.text("In Jellyfin, open the Dashboard, then API Keys, make a new key and paste it here. " +
			"A key can do everything an administrator can, so keep it to yourself.")
		p.gap()
		p.problem(s.problem)
		s.form.view(p)
	case stepBusy:
		p.text("Signing in...")
	case stepDone:
		s.viewDone(p)
	}
	return p.String()
}

func (s *setup) viewMethod(p *page) {
	p.text(foundText(s.flow))
	for _, warning := range foundWarnings(s.flow) {
		p.styled(warned, "Warning: "+warning)
	}
	p.gap()
	p.problem(s.problem)
	if s.openCode() {
		p.styled(warned, sentence(app.ErrCodeStillOpen.Error()))
		if s.problem == "" { // There may be little room left.
			p.gap()
		}
	}
	p.text("How do you want to sign in? You need an administrator of this server.")
	p.gap()
	for i, m := range methods {
		if i == s.method {
			p.line(chosen.Render("> " + m.name + " "))
		} else {
			p.line("  " + m.name)
		}
		if i == s.method || s.problem == "" && !s.openCode() { // There may be little room left.
			p.item("   ", m.help)
		}
	}
}

func foundText(flow *app.SignInFlow) string {
	found := flow.Found()
	return fmt.Sprintf("Found the Jellyfin server %q, version %s, at %s", showName(found.Info.Name),
		app.DisplayVersion(found.Info.Version), core.SanitizeTextLimit(found.URL, 200))
}

func foundWarnings(flow *app.SignInFlow) []string {
	var warnings []string
	if found := flow.Found(); !found.Tested {
		warnings = append(warnings, fmt.Sprintf("jellyttl is tested with Jellyfin %s, not with this version (%s). It may not work correctly.",
			app.TestedVersion, app.DisplayVersion(found.Info.Version)))
	}
	if flow.Server().AllowInsecure {
		warnings = append(warnings, "this connection is not encrypted (plain HTTP).")
	}
	return warnings
}

const (
	approveOpen = "Open Jellyfin in a browser or an app where you are signed in as an administrator."
	approveMenu = "Click your user picture at the top right, then Quick Connect."
	approveType = "Type the code there and confirm. This screen then continues by itself."
)

func (s *setup) viewCode(p *page) {
	const old = "Do not approve the old code any more."
	if s.pending.Code == "" {
		p.text("Asking the server for a code...")
		if s.openCode() {
			p.styled(warned, old)
		}
		return
	}
	left := s.pending.Expires.Sub(s.u.opts.Clock.Now())
	if s.expired || left <= 0 {
		p.styled(warned, "This code has expired before it was approved.")
		p.gap()
		p.text("Press n to get a new one.")
		return
	}
	switch { // In one line each: there is no room for more.
	case s.openCode() && s.copied:
		p.styled(warned, old+" The new one, copied if possible, is:")
	case s.openCode():
		p.styled(warned, old+" The new one is:")
	case s.copied:
		p.text("Your code, sent to your clipboard too if your terminal allows that:")
	default:
		p.text("Your Quick Connect code is:")
	}
	p.gap()
	if rows := largeCode(s.pending.Code, p.width-3); rows != nil {
		for _, row := range rows {
			p.line("   " + bold.Render(row))
		}
		p.gap()
	}
	p.line("   In plain text: " + bold.Render(s.pending.Code))
	p.gap()
	p.item("1.", approveOpen)
	p.item("2.", approveMenu)
	p.item("3.", approveType)
	p.gap()
	p.text("Waiting for you to approve it. The code works for another " + ttl.Format(left) + ".")
}

func (s *setup) viewDone(p *page) {
	p.styled(good.Bold(true), "Done. "+signedInText(s.result))
	for _, warning := range signedInWarnings(s.result) {
		p.styled(warned, "Warning: "+warning)
	}
	p.gap()
	p.styled(bold, "One more step: the background service")
	serviceHelp(p)
}

func signedInText(result app.SignedIn) string {
	who := "an API key"
	if !result.Identity.IsAPIKey {
		who = fmt.Sprintf("the account %q", showName(result.Identity.UserName))
	}
	return fmt.Sprintf("You are signed in with %s. The server is saved as %q.", who, result.Server.Name)
}

func signedInWarnings(result app.SignedIn) []string {
	var warnings []string
	if result.OldAPIKey {
		warnings = append(warnings, "the API key used before still works. Delete it in Jellyfin's dashboard if you no longer need it.")
	}
	if result.OldTokenErr != nil {
		warnings = append(warnings, "the earlier sign-in could not be ended. Remove the older device \"jellyttl\" in Jellyfin's dashboard.")
	}
	return warnings
}

// serviceHelp says how to run the background service.
func serviceHelp(p *page) {
	p.text("Users are only removed while jellyttl's background service runs. Without it, nobody is removed, even when their time is over.")
	p.gap()
	p.item("1.", "Choose a computer that is always on, such as the one Jellyfin runs on. "+
		"If that is not this one, install jellyttl there and add the server there too.")
	p.item("2.", "Run this command there and keep it running:")
	p.line("       " + bold.Render("jellyttl serve"))
	p.gap()
	p.text("Or let that computer's scheduler run \"jellyttl reap\" every few minutes.")
}
