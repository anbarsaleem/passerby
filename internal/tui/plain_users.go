package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

// connect makes a service that reports its progress, like the commands do.
func (p plain) connect(ctx context.Context, server string) (*app.Service, error) {
	conn, err := app.Connect(ctx, p.opts.Store, p.opts.Clock, server, p.opts.Version)
	if err != nil {
		return nil, err
	}
	service := app.New(conn, p.opts.Clock)
	service.OnProgress = func(text string) { _ = p.say("%s...", core.SanitizeTextLimit(text, maxResultText)) }
	return service, nil
}

// line asks for text. Typing b goes back.
func (p plain) line(ctx context.Context, label string) (string, error) {
	text, err := p.ask.Line(ctx, label)
	if err == nil && strings.EqualFold(text, "b") {
		return "", errBack
	}
	return text, err
}

// problem says why something failed. It returns an error only to stop: also
// after Ctrl+C, once everything has been said.
func (p plain) problem(ctx context.Context, err error, explain func(error) string) error {
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return err
	}
	if err := p.say("Problem: %s", explain(err)); err != nil {
		return err
	}
	return ctx.Err()
}

// errLibraries goes back to the question about libraries.
var errLibraries = errors.New("the libraries have changed")

// newUser asks for the same choices as the screens. Going back returns to the
// question before.
func (p plain) newUser(ctx context.Context, server string) error {
	c := newChoices()
	steps := []func(context.Context, string, *choices) error{p.askName, p.askTime, p.askEnding, p.askLibraries, p.askPermissions, p.review}
	if err := p.say("New temporary user. Nothing is created before you say yes at the end. Type b at any question to go back."); err != nil {
		return err
	}
	for at := 0; at < len(steps); {
		err := steps[at](ctx, server, &c)
		switch {
		case err == nil:
			at++
		case errors.Is(err, errLibraries):
			at = 3
		case errors.Is(err, errBack) && at > 0:
			at--
		default:
			return err
		}
	}
	return nil
}

func (p plain) askName(ctx context.Context, server string, c *choices) error {
	label := "Name of the guest: "
	if c.name != "" {
		label = "Name of the guest, or Enter for " + showName(c.name) + ": "
	}
	for {
		name, err := p.line(ctx, label)
		if err != nil {
			return err
		}
		if name == "" {
			name = c.name
		}
		if err = app.CheckName(name); err == nil {
			var service *app.Service
			if service, err = p.connect(ctx, server); err == nil {
				err = service.CheckNewName(ctx, name)
			}
		}
		if err == nil {
			c.name = name
			return nil
		}
		if err := p.problem(ctx, err, explain); err != nil {
			return err
		}
	}
}

// askLimit asks until the end is possible. current is zero for a new user.
func (p plain) askLimit(ctx context.Context, question, suffix string, current time.Time) (app.TimeLimit, time.Time, error) {
	choice := newTimeChoice(p.opts.Clock, suffix)
	for {
		at, err := p.choose(ctx, question, choice.menu.items)
		if err != nil {
			return app.TimeLimit{}, time.Time{}, err
		}
		choice.menu.at = at
		limit := choice.limit()
		if choice.typing() {
			text, err := p.line(ctx, customHelp+": ")
			if errors.Is(err, errBack) {
				continue
			}
			if err != nil {
				return app.TimeLimit{}, time.Time{}, err
			}
			limit = app.ParseLimit(text, p.opts.Clock.Now().Location())
		}
		end, err := limit.End(current, p.opts.Clock.Now())
		if err == nil {
			return limit, end, nil
		}
		if err := p.problem(ctx, err, explain); err != nil {
			return app.TimeLimit{}, time.Time{}, err
		}
	}
}

func (p plain) askTime(ctx context.Context, _ string, c *choices) error {
	limit, end, err := p.askLimit(ctx, "How long may "+showName(c.name)+" watch?", "", time.Time{})
	if err != nil {
		return err
	}
	c.limit = limit
	return p.say("Ends: %s.", endText(p.opts.Clock, end))
}

func (p plain) askEnding(ctx context.Context, _ string, c *choices) error {
	at, err := p.choose(ctx, "What should happen to the account when the time is over? Deleting is the usual choice.", endings)
	if err == nil {
		c.action = endingActions[at]
	}
	return err
}

func (p plain) askLibraries(ctx context.Context, server string, c *choices) error {
	for {
		at, err := p.choose(ctx, "Which libraries may "+showName(c.name)+" see?", scopes)
		if err != nil {
			return err
		}
		if c.some = at == 1; !c.some {
			return nil
		}
		if err := p.pickLibraries(ctx, server, c); !errors.Is(err, errBack) {
			return err
		}
	}
}

func (p plain) pickLibraries(ctx context.Context, server string, c *choices) error {
	service, err := p.connect(ctx, server)
	if err == nil {
		c.libraries, err = service.Libraries(ctx)
	}
	if err != nil {
		if err := p.problem(ctx, err, explain); err != nil {
			return err
		}
		return errBack
	}
	if len(c.libraries) == 0 {
		if err := p.say("This server has no libraries yet."); err != nil {
			return err
		}
		return errBack
	}
	if err := p.page(func(out *page) {
		for i, l := range c.libraries {
			out.item(strconv.Itoa(i+1)+".", libraryLabel(c.libraries, l))
		}
	}); err != nil {
		return err
	}
	for {
		text, err := p.line(ctx, "Type the numbers of the libraries the guest may see, such as 1 3 4: ")
		if err != nil {
			return err
		}
		ticked, ok := make(map[string]bool), true
		for _, word := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' }) {
			n, err := strconv.Atoi(word)
			if err != nil || n < 1 || n > len(c.libraries) {
				ok = false
				break
			}
			ticked[c.libraries[n-1].ID] = true
		}
		if ok && len(ticked) > 0 {
			c.ticked = ticked
			return nil
		}
		if err := p.say("Type at least one number from 1 to %d, or b to go back.", len(c.libraries)); err != nil {
			return err
		}
	}
}

func (p plain) askPermissions(ctx context.Context, _ string, c *choices) error {
	for {
		options := []string{"Continue with these permissions"}
		for i, permission := range policy.Permissions() {
			short, help, more := describeSwitch(permission)
			state := "OFF"
			if c.on[i] {
				state = "ON"
			}
			text := short + ": " + state + ". " + help
			if more {
				text += " This gives more than watching."
			}
			options = append(options, text)
		}
		options = append(options, fmt.Sprintf("Devices that can be signed in at once: %d", c.devices))
		at, err := p.choose(ctx, "What may "+showName(c.name)+" do? The usual choice for a guest is already set. Choose a permission to switch it.", options)
		switch {
		case err != nil:
			return err
		case at == 0:
			return nil
		case at <= len(c.on):
			c.on[at-1] = !c.on[at-1]
			continue
		}
		text, err := p.line(ctx, fmt.Sprintf("How many devices, from 1 to %d? ", policy.MaxSessionsLimit))
		if err != nil && !errors.Is(err, errBack) {
			return err
		}
		if n, numErr := strconv.Atoi(text); err == nil && numErr == nil && n >= 1 && n <= policy.MaxSessionsLimit {
			c.devices = n
		} else if err := p.say("The number was not changed."); err != nil {
			return err
		}
	}
}

// review shows everything, asks and creates the user.
func (p plain) review(ctx context.Context, server string, c *choices) error {
	req, err := c.request()
	if err != nil {
		return errBack
	}
	for {
		var planned checked
		service, err := p.connect(ctx, server)
		if err == nil {
			var value any
			value, err = dryRun(ctx, service, *c, req)
			planned, _ = value.(checked)
		}
		if err != nil {
			if err := p.problem(ctx, err, explain); err != nil {
				return err
			}
			if _, changed := errors.AsType[*librariesChanged](err); changed {
				return errLibraries
			}
			return errBack
		}
		if c.some {
			c.use(planned.libraries)
		}
		if err := p.page(func(out *page) {
			out.text("Please check. Nothing has been created yet.")
			if c.some {
				out.text("The libraries that the guest can see:")
				c.allLibraries(out) // Before the rest, which must not scroll away.
			}
			reviewLines(out, p.opts.Clock, c, planned)
			cannotLines(out, planned)
			for _, warning := range planned.Warnings {
				out.text("Warning: " + warning + ".")
			}
			if planned.unhealthy != "" {
				out.text("Problem: " + planned.unhealthy)
			}
		}); err != nil {
			return err
		}
		question := "Create this user?"
		if planned.unhealthy != "" {
			at, err := p.choose(ctx, "The guest may keep access after the time is over. What do you want to do?",
				[]string{"Check the background service again", "Go on anyway"})
			if err != nil {
				return err
			}
			if at == 0 {
				continue
			}
			question = "Create the user although it may not be removed in time?"
		}
		ok, err := p.yes(ctx, question)
		if err != nil {
			return err
		}
		if !ok {
			if err := p.say("No user was created."); err != nil {
				return err
			}
			return errBack
		}
		req.SkipHealthCheck = planned.unhealthy != ""
		created, err := service.Create(ctx, req)
		if err != nil {
			if err := p.problem(ctx, err, explain); err != nil {
				return err
			}
			if staysBehind(err) {
				return nil // Trying again would only find the name taken.
			}
			return errBack
		}
		return p.card(created)
	}
}

func (p plain) card(created app.Created) error {
	err := p.page(func(out *page) {
		out.text("Done. The password is shown only now. Copy these lines and send them to your guest:")
		out.gap()
		for _, line := range cardLines(p.opts.Clock, created) {
			out.line(line[0] + " " + line[1]) // Not wrapped, for copying.
		}
		out.gap()
		if app.LocalAddress(created.Address) {
			out.text(localAddress + " type a in the menu.")
		}
		for _, warning := range created.Warnings {
			out.text("Warning: " + warning + ".")
		}
		out.text("User ID, only for you: " + core.SanitizeText(created.Guest.ID))
		out.text("The password stays visible in this window until you clear or close it.")
	})
	if err != nil {
		return fmt.Errorf("user %s (ID %s) was created, but its password could not be shown: revoke it and create it again: %w",
			core.SanitizeText(created.Guest.Name), created.Guest.ID, err)
	}
	return nil
}

// chooseGuest reads the chosen user again and refuses one that jellyttl may not
// change. The ID it returns is what everything after it uses.
func (p plain) chooseGuest(ctx context.Context, server string, guests []app.Guest) (*app.Service, app.Guest, error) {
	i, err := p.whichGuest(ctx, guests)
	if err != nil {
		return nil, app.Guest{}, err
	}
	service, err := p.connect(ctx, server)
	var g app.Guest
	if err == nil {
		g, err = service.Show(ctx, guests[i].ID)
	}
	if err == nil && !g.Administrator && !g.Damaged && !g.Unreadable {
		return service, g, nil
	}
	if err != nil {
		err = p.problem(ctx, err, explainChange)
	} else {
		err = p.say("%s Nothing was changed.", sentence(flagHelp(g)))
	}
	if err != nil {
		return nil, app.Guest{}, err
	}
	return nil, app.Guest{}, errBack
}

func (p plain) extend(ctx context.Context, server string, guests []app.Guest) error {
	service, g, err := p.chooseGuest(ctx, server, guests)
	if err != nil {
		return err
	}
	if err := p.page(func(out *page) {
		out.item("User:", core.SanitizeText(g.Name))
		out.item("ID:", core.SanitizeText(g.ID))
		out.item("Old end:", endText(p.opts.Clock, g.Expires))
		if text := activeAgain(g, !g.Expires.After(p.opts.Clock.Now())); text != "" {
			out.text(text)
		}
	}); err != nil {
		return err
	}
	for {
		limit, end, err := p.askLimit(ctx, "When should the access end?", " more", g.Expires)
		if err != nil {
			return err
		}
		question := "New end: " + endText(p.opts.Clock, end) + ". Save it?"
		if end.Before(g.Expires) {
			question = "New end: " + endText(p.opts.Clock, end) + ". This is EARLIER than the old end. Save it?"
		}
		ok, err := p.yes(ctx, question)
		if err != nil {
			return err
		}
		if !ok {
			return p.say("Nothing was changed.")
		}
		now, err := service.Show(ctx, g.ID)
		if err == nil && !sameAnswer(limit, g, now, p.opts.Clock.Now()) {
			if g = now; g.Expires.IsZero() {
				return p.say("%s Nothing was changed.", sentence(flagHelp(g)))
			}
			if err := p.say("%s Old end now: %s. %s", askedAgain, endText(p.opts.Clock, g.Expires),
				activeAgain(g, !g.Expires.After(p.opts.Clock.Now()))); err != nil {
				return err
			}
			continue
		}
		var extended app.Extended
		if err == nil {
			extended, err = service.Extend(ctx, g.ID, limit)
		}
		if err != nil {
			return p.problem(ctx, err, explainChange)
		}
		return p.page(func(out *page) { extendedLines(out, p.opts.Clock, extended) })
	}
}

func (p plain) unlock(ctx context.Context, server string, guests []app.Guest) error {
	service, g, err := p.chooseGuest(ctx, server, guests)
	if err != nil {
		return err
	}
	if err := app.CheckUnlock(g); err != nil {
		return p.problem(ctx, err, explainChange)
	}
	if err := p.page(func(out *page) {
		out.item("User:", core.SanitizeText(g.Name))
		out.item("Ends:", endText(p.opts.Clock, g.Expires))
		out.text(app.WhyDisabled(g))
		out.item("ID:", core.SanitizeText(g.ID))
	}); err != nil {
		return err
	}
	ok, err := p.yes(ctx, unlockQuestion(g))
	if err != nil {
		return err
	}
	if !ok {
		return p.say("Nothing was changed.")
	}
	unlocked, err := service.Unlock(ctx, g.ID, !g.Locked)
	if err != nil {
		return p.problem(ctx, err, explainChange)
	}
	return p.page(func(out *page) { unlockedLines(out, p.opts.Clock, unlocked) })
}

func (p plain) signOut(ctx context.Context, server string, guests []app.Guest) error {
	service, g, err := p.chooseGuest(ctx, server, guests)
	if err != nil {
		return err
	}
	if err := app.CheckSignOut(g); err != nil {
		return p.problem(ctx, err, explainChange)
	}
	if err := p.page(func(out *page) {
		out.item("User:", core.SanitizeText(g.Name))
		signOutDevices(out, g)
		out.text(app.SignOutNeedsPassword)
		out.item("ID:", core.SanitizeText(g.ID))
	}); err != nil {
		return err
	}
	ok, err := p.yes(ctx, signOutQuestion(g))
	if err != nil {
		return err
	}
	if !ok {
		return p.say("Nothing was changed.")
	}
	signedOut, err := service.SignOut(ctx, g.ID)
	if err != nil {
		return p.problem(ctx, err, explainChange)
	}
	return p.page(func(out *page) { signedOutLines(out, p.opts.Clock, signedOut) })
}

func (p plain) revoke(ctx context.Context, server string, guests []app.Guest) error {
	service, g, err := p.chooseGuest(ctx, server, guests)
	if err != nil {
		return err
	}
	if err := p.page(func(out *page) {
		out.item("User:", core.SanitizeText(g.Name))
		out.item("Ends:", endText(p.opts.Clock, g.Expires))
		if len(g.Sessions) == 0 {
			out.text("No device is signed in right now.")
		} else {
			out.text("Signed-in devices, which lose access at once:")
			sessionLines(out, g.Sessions)
		}
		out.item("ID:", core.SanitizeText(g.ID))
	}); err != nil {
		return err
	}
	ok, err := p.yes(ctx, "Delete the user "+showName(g.Name)+" now? This cannot be undone.")
	if err != nil {
		return err
	}
	if !ok {
		return p.say("Nothing was changed.")
	}
	revoked, err := service.Revoke(ctx, g.ID)
	if err != nil {
		return p.problem(ctx, err, explainChange)
	}
	return p.page(func(out *page) { revokedLines(out, revoked) })
}

func (p plain) health(ctx context.Context, name string) error {
	server, err := p.opts.Store.Server(name)
	if err != nil {
		return err
	}
	now := core.SanitizeTextLimit(server.HealthURL, 200)
	if now == "" {
		now = "none"
	}
	if err := p.page(func(out *page) {
		out.text(healthIntro)
		out.line(usualHealth)
		out.text("Saved now: " + now)
	}); err != nil {
		return err
	}
	address, err := p.line(ctx, "Health address, or \"usual\" for the one above, \"none\" to remove it, b to go back: ")
	if err != nil {
		return err
	}
	switch strings.ToLower(address) {
	case "":
		return p.say("Nothing was changed.")
	case "none":
		address = ""
	case "usual":
		address = usualHealth
	}
	if address != "" {
		if err := app.CheckHealthURL(ctx, address); err != nil {
			if err := p.problem(ctx, err, explain); err != nil {
				return err
			}
			if _, mistake := errors.AsType[app.InputError](err); mistake {
				return nil
			}
			ok, err := p.yes(ctx, "Save this address anyway?")
			if err != nil {
				return err
			}
			if !ok {
				return p.say("Nothing was changed.")
			}
		}
	}
	if err := app.SetHealthURL(p.opts.Store, name, address); err != nil {
		return p.problem(ctx, err, explain)
	}
	if address == "" {
		return p.say("The health address was removed.")
	}
	return p.say("The health address is saved.")
}
