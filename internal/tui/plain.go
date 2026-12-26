package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

// plainWidth keeps lines short. A screen reader does not care, a magnifier does.
const plainWidth = 78

// ErrNoMoreInput is what a Prompter returns when the input has ended.
var ErrNoMoreInput = errors.New("the input has ended")

// Prompter asks questions in a terminal, one line at a time.
type Prompter interface {
	Line(ctx context.Context, label string) (string, error)
	// Fresh is Line without what was typed before the question, if possible.
	Fresh(ctx context.Context, label string) (string, error)
	// Secret does not show what is typed.
	Secret(ctx context.Context, label string) (core.Secret, error)
}

// errBack means the person chose to go back.
var errBack = errors.New("went back")

// plain is the interface for screen readers. It only ever adds lines, and says
// everything in words.
type plain struct {
	opts Options
	ask  Prompter
}

// RunPlain shows the interface as questions and answers until the person quits
// or ctx ends.
func RunPlain(ctx context.Context, opts Options, ask Prompter) error {
	p := plain{opts, ask}
	err := p.run(ctx)
	if errors.Is(err, ErrNoMoreInput) || errors.Is(err, errBack) {
		return nil
	}
	return err
}

func (p plain) run(ctx context.Context) error {
	name := p.opts.Server
	if name == "" {
		if server, err := p.opts.Store.Default(); err == nil {
			name = server.Name
		}
	}
	var err error
	for {
		switch {
		case name != "":
			name, err = p.users(ctx, name)
		case len(p.opts.Store.Servers()) > 0:
			name, err = p.chooseServer(ctx)
		default:
			name, err = p.addServer(ctx)
		}
		if err != nil {
			return err
		}
	}
}

func (p plain) say(format string, args ...any) error {
	return p.page(func(out *page) { out.text(fmt.Sprintf(format, args...)) })
}

func (p plain) page(fill func(*page)) error {
	out := &page{width: plainWidth}
	fill(out)
	for i := range out.lines { // The styles are for the other interface.
		out.lines[i] = strings.TrimRight(ansi.Strip(out.lines[i]), " ")
	}
	_, err := fmt.Fprintln(p.opts.Out, out.String())
	return err
}

// choose returns the number of the chosen option, starting at 0.
func (p plain) choose(ctx context.Context, question string, options []string) (int, error) {
	if err := p.page(func(out *page) {
		out.text(question)
		for i, option := range options {
			out.item(strconv.Itoa(i+1)+".", option)
		}
	}); err != nil {
		return 0, err
	}
	for {
		answer, err := p.ask.Line(ctx, fmt.Sprintf("Type a number from 1 to %d, or b to go back: ", len(options)))
		if err != nil {
			return 0, err
		}
		if strings.EqualFold(answer, "b") {
			return 0, errBack
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
	}
}

func (p plain) yes(ctx context.Context, question string) (bool, error) {
	answer, err := p.ask.Fresh(ctx, question+" Type yes or no: ")
	answer = strings.ToLower(answer)
	return answer == "y" || answer == "yes", err
}

func (p plain) chooseServer(ctx context.Context) (string, error) {
	list := p.opts.Store.Servers()
	var options []string
	for _, server := range list {
		options = append(options, server.Name+", "+core.SanitizeTextLimit(server.URL, 200))
	}
	i, err := p.choose(ctx, "Which server do you want to open?", options)
	if err != nil {
		return "", err
	}
	return list[i].Name, nil
}

const plainMenu = "What next? Type r to refresh, d for details of a user, n for a new user, e to extend, u to unlock, o to sign out all devices of a user, x to revoke, " +
	"s to switch server, c for the health address of the background service, a to add a server, l to sign in again, h for help, or q to quit."

// users shows one server until the person picks another, whose name it returns.
func (p plain) users(ctx context.Context, name string) (string, error) {
	var service *app.Service
	var guests []app.Guest
	refresh := true
	for {
		if refresh {
			var err error
			if service, guests, err = p.list(ctx, service, name); err != nil {
				return "", err
			}
			refresh = false
		}
		answer, err := p.ask.Line(ctx, "\n"+plainMenu+"\nYour choice: ")
		if err != nil {
			return "", err
		}
		next := name
		switch strings.ToLower(answer) {
		case "r", "":
			refresh = true
		case "d":
			err = p.details(ctx, guests)
		case "s":
			next, err = p.chooseServer(ctx)
		case "a":
			next, err = p.addServer(ctx)
		case "l":
			next, err = p.login(ctx, name)
			service, refresh = nil, err == nil
		case "h", "?":
			err = p.page(helpText)
		case "q":
			return "", ErrNoMoreInput
		case "n":
			err = p.newUser(ctx, name)
			refresh = true
		case "e":
			err = p.extend(ctx, name, guests)
			refresh = true
		case "u":
			err = p.unlock(ctx, name, guests)
			refresh = true
		case "o":
			err = p.signOut(ctx, name, guests)
			refresh = true
		case "x":
			err = p.revoke(ctx, name, guests)
			refresh = true
		case "c":
			err = p.health(ctx, name)
			service, refresh = nil, true
		default:
			err = p.say("That is not one of the choices.")
		}
		switch {
		case errors.Is(err, errBack):
		case err != nil:
			return "", err
		case next != name:
			return next, nil
		}
	}
}

// list prints the users. A failure to reach the server is printed too, and the
// service is nil then.
func (p plain) list(ctx context.Context, service *app.Service, name string) (*app.Service, []app.Guest, error) {
	if err := p.say("Asking the server %s for its temporary users...", name); err != nil {
		return nil, nil, err
	}
	var err error
	if service == nil {
		var conn app.Connection
		if conn, err = app.Connect(ctx, p.opts.Store, p.opts.Clock, name, p.opts.Version); err == nil {
			service = app.New(conn, p.opts.Clock)
		}
	}
	var guests []app.Guest
	if err == nil {
		guests, err = service.List(ctx)
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, p.say("Problem: %s %s", explain(err), map[bool]string{
			true: "Type l to sign in again.", false: "Type r to try again.",
		}[needsSignIn(err)])
	}
	state := stateOf(service.Health(ctx))
	return service, guests, p.page(func(out *page) {
		(&users{u: &ui{opts: p.opts}, state: state, checked: p.opts.Clock.Now()}).viewService(out, "Type h for help.", "Type c to set it up.")
		if len(guests) == 0 {
			out.text("There are no temporary users yet.")
			return
		}
		out.text(fmt.Sprintf("Temporary users: %d", len(guests)))
		for i, g := range guests {
			text := fmt.Sprintf("%s. Status: %s. Time left: %s.", showName(g.Name), statusText(g), timeLeft(p.opts.Clock, g))
			if watching := watchingNow(g); watching != "-" {
				text += " Watching " + watching + "."
			}
			if help := flagHelp(g); help != "" {
				text += " Note: " + help
			}
			out.item(strconv.Itoa(i+1)+".", text)
		}
	})
}

func (p plain) details(ctx context.Context, guests []app.Guest) error {
	i, err := p.whichGuest(ctx, guests)
	if err != nil {
		return err
	}
	return p.page(func(out *page) { guestLines(out, p.opts.Clock, guests[i]) })
}

func (p plain) whichGuest(ctx context.Context, guests []app.Guest) (int, error) {
	if len(guests) == 0 {
		if err := p.say("There are no users to choose from."); err != nil {
			return 0, err
		}
		return 0, errBack
	}
	var names []string
	for _, g := range guests {
		names = append(names, showName(g.Name)+", ID "+core.SanitizeText(g.ID))
	}
	return p.choose(ctx, "Which user?", names)
}

func (p plain) deps() app.SignInDeps {
	return app.SignInDeps{
		Store: p.opts.Store, Clock: p.opts.Clock, Version: p.opts.Version,
		OnCancel: func() { _ = p.say("Cancelling, waiting for the sign-out to finish...") },
	}
}

// addServer returns the name of the new server.
func (p plain) addServer(ctx context.Context) (string, error) {
	if len(p.opts.Store.Servers()) == 0 {
		if err := p.say("Welcome! jellyttl creates Jellyfin users that are for watching, not for managing the server, and removes them when their time runs out. " +
			"First, tell it where your Jellyfin server is."); err != nil {
			return "", err
		}
	}
	for {
		var add app.NewServer
		var err error
		if add.URL, err = p.ask.Line(ctx, "Address of the server, such as https://jellyfin.example.com, or b to go back: "); err != nil {
			return "", err
		}
		if strings.EqualFold(add.URL, "b") {
			return "", errBack
		}
		suggested := freeName(p.opts.Store)
		if add.Name, err = p.ask.Line(ctx, "A short name for it, or Enter for "+suggested+": "); err != nil {
			return "", err
		}
		if add.Name == "" {
			add.Name = suggested
		}
		if add.HealthURL, err = p.ask.Line(ctx, "Health address of jellyttl's background service, or Enter if you do not know it: "); err != nil {
			return "", err
		}
		flow, err := app.BeginAdd(ctx, p.deps(), add)
		if errors.Is(err, core.ErrInsecureURL) {
			ok, askErr := p.yes(ctx, "Warning: this address uses plain HTTP, without encryption. Anyone on the network between here and "+
				"the server could read your sign-in. Only say yes on your own network. Use it anyway?")
			if askErr != nil {
				return "", askErr
			}
			if !ok {
				continue
			}
			add.AllowInsecure = true
			flow, err = app.BeginAdd(ctx, p.deps(), add)
		}
		if err == nil {
			err = p.signIn(ctx, flow)
			if err == nil {
				return add.Name, nil
			}
			if errors.Is(err, errBack) {
				continue
			}
			return "", err
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err := p.say("Problem: %s", explain(err)); err != nil {
			return "", err
		}
	}
}

func (p plain) login(ctx context.Context, name string) (string, error) {
	flow, err := app.BeginLogin(ctx, p.deps(), name)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if err := p.say("Problem: %s", explain(err)); err != nil {
			return "", err
		}
		return "", errBack
	}
	return name, p.signIn(ctx, flow)
}

// signIn asks for a way to sign in until one works.
func (p plain) signIn(ctx context.Context, flow *app.SignInFlow) error {
	if err := p.page(func(out *page) {
		out.text(foundText(flow))
		for _, warning := range foundWarnings(flow) {
			out.text("Warning: " + warning)
		}
	}); err != nil {
		return err
	}
	for {
		var options []string
		for _, m := range methods {
			options = append(options, m.name+". "+m.help)
		}
		method, err := p.choose(ctx, "How do you want to sign in? You need an administrator of this server.", options)
		if err != nil {
			return err
		}
		var result app.SignedIn
		switch method {
		case methodQuickConnect:
			result, err = p.quickConnect(ctx, flow)
		case methodPassword:
			result, err = p.password(ctx, flow)
		case methodKey:
			var key core.Secret
			if key, err = p.ask.Secret(ctx, "API key, not shown while you type: "); err == nil {
				result, err = flow.UseAPIKey(ctx, key)
			}
		}
		switch {
		case err == nil:
			return p.page(func(out *page) {
				out.text("Done. " + signedInText(result))
				for _, warning := range signedInWarnings(result) {
					out.text("Warning: " + warning)
				}
				out.gap()
				out.text("One more step: the background service.")
				serviceHelp(out)
			})
		case errors.Is(err, ErrNoMoreInput):
			return err
		case ctx.Err() != nil && leavesCode(err):
			if err := p.say("%s", explain(err)); err != nil {
				return err
			}
			return ctx.Err()
		case ctx.Err() != nil && !leavesToken(err):
			return ctx.Err()
		}
		if sayErr := p.say("Problem: %s", explain(err)); sayErr != nil {
			return sayErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (p plain) password(ctx context.Context, flow *app.SignInFlow) (app.SignedIn, error) {
	name, err := p.ask.Line(ctx, "User name: ")
	if err != nil {
		return app.SignedIn{}, err
	}
	password, err := p.ask.Secret(ctx, "Password, not shown while you type: ")
	if err != nil {
		return app.SignedIn{}, err
	}
	return flow.SignInWithPassword(ctx, name, password)
}

func (p plain) quickConnect(ctx context.Context, flow *app.SignInFlow) (app.SignedIn, error) {
	pending, err := flow.StartQuickConnect(ctx)
	if err != nil {
		return app.SignedIn{}, err
	}
	if err := p.page(func(out *page) {
		out.text("Your Quick Connect code is " + pending.Code + ". One character at a time: " + spaced(pending.Code))
		out.item("1.", approveOpen)
		out.item("2.", approveMenu)
		out.item("3.", "Type the code there and confirm.")
		out.text("Waiting for you to approve it. The code works for " + ttl.Format(pending.Expires.Sub(p.opts.Clock.Now())) +
			". Press Ctrl+C to stop.")
	}); err != nil {
		return app.SignedIn{}, err
	}
	return flow.FinishQuickConnect(ctx, pending)
}
