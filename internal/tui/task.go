package tui

import (
	"context"
	"errors"
	"fmt"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
)

// maxResultText fits the longest user name, the ID and what to do.
const maxResultText = 1000

type taskKind int

const (
	creating taskKind = iota
	extending
	revoking
	unlocking
	signingOut
)

// task is a change to a user. If the interface ends before the person has seen
// the result, leftover tells it afterwards.
type task struct {
	kind  taskKind
	name  string
	clock core.Clock

	mu    sync.Mutex
	id    string
	said  string // The newest progress.
	ended bool
	heard bool
	note  string
	// lasting notes are repeated after the program, even if they were seen.
	lasting bool
}

func (t *task) tell(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.said = core.SanitizeTextLimit(text, maxResultText)
}

func (t *task) setID(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.id = id
}

func (t *task) progress() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.said
}

func (t *task) end(value any, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
	t.lasting = t.kind == creating && staysBehind(err)
	switch value := value.(type) {
	case app.Created:
		t.id = value.Guest.ID
		t.note = fmt.Sprintf("%s was created, but its password was not shown. Remove it with: passerby revoke %s", t.user(), t.id)
	case app.Extended:
		t.note = fmt.Sprintf("%s was changed before passerby stopped. It now expires %s", t.user(), localTime(t.clock, value.Guest.Expires))
	case app.Unlocked:
		t.note = fmt.Sprintf("%s was unlocked before passerby stopped", t.user())
	case app.SignedOut:
		t.note = fmt.Sprintf("%s was signed out on all devices before passerby stopped", t.user())
	case app.Revoked:
		t.note = fmt.Sprintf("%s was deleted before passerby stopped", t.user())
	}
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		t.note = "" // Nothing was changed, or it was undone.
	case staysBehind(err):
		t.note = core.SanitizeTextLimit(err.Error(), maxResultText)
	default:
		t.note = core.SanitizeTextLimit(t.user()+": "+err.Error(), maxResultText)
	}
}

// shown notes that the card with the password was on the screen.
func (t *task) shown() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.note = fmt.Sprintf("%s was created, but its password was not copied. If you do not have it, remove the user with: passerby revoke %s", t.user(), t.id)
}

// staysBehind is true if a new user exists, or may exist, that should not.
func staysBehind(err error) bool {
	_, leftover := errors.AsType[*app.LeftoverError](err)
	return leftover || isUnsure(err)
}

func isUnsure(err error) bool {
	_, ok := errors.AsType[*app.UnsureError](err)
	return ok
}

func (t *task) user() string {
	name := fmt.Sprintf("user %q", core.SanitizeText(t.name))
	if t.id != "" {
		name += " (ID " + core.SanitizeText(t.id) + ")"
	}
	return name
}

// leftover is what the person still has to know once the program has ended.
func (t *task) leftover() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.ended && (!t.heard || t.lasting):
		return t.note
	case t.ended:
		return ""
	case t.kind == creating && t.id != "":
		return t.user() + " was new and could not be removed again in time. It may be able to sign in: delete it in the Jellyfin dashboard"
	case t.kind == creating:
		return "it is not known whether " + t.user() + " was created: look for it in the Jellyfin dashboard and delete it if nobody else made it"
	case t.kind == signingOut:
		return "it is not known whether " + t.user() + " was signed out: open passerby again, unlock the user if it is disabled, and sign it out again"
	}
	return "it is not known whether " + t.user() + " was changed: open passerby again and look at the list"
}

func (t *task) viewStopping(p *page) {
	if t.kind == creating {
		p.text("Cancelling. If the new user is on the server already, it is removed again, so that nothing stays behind.")
	} else {
		p.text("Stopping. Waiting for the server, to know whether the user was changed.")
	}
	p.gap()
	t.viewProgress(p)
}

func (t *task) viewProgress(p *page) {
	if text := t.progress(); text != "" {
		p.text(text + "...")
	} else {
		p.text("Contacting the server...")
	}
}

// running returns a task that has not ended, or nil.
func (j *jobs) running() *task {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, t := range j.tasks {
		t.mu.Lock()
		ended := t.ended
		t.mu.Unlock()
		if !ended {
			return t
		}
	}
	return nil
}

func (j *jobs) add(t *task) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.tasks = append(j.tasks, t)
}

// hear notes that the person sees the result. Screens call it when the result
// comes, and again for a key, as the window may have been too small before.
func (u *ui) hear(t *task) {
	if t == nil || u.quitting || u.tooSmall() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.heard = true
}

// result is the answer to ask and change.
type result struct {
	value any // Nil if there is an error.
	err   error
}

// ask reads something from a saved server. Like the commands, it connects anew,
// so that the server's identity is checked and the settings are the newest.
func (u *ui) ask(c *call, server string, work func(context.Context, *app.Service) (any, error)) tea.Cmd {
	return u.run(c, func(ctx context.Context) any { return u.withService(ctx, server, nil, work) })
}

// change is ask for work that changes something on the server.
func (u *ui) change(c *call, server string, t *task, work func(context.Context, *app.Service) (any, error)) tea.Cmd {
	return u.run(c, func(ctx context.Context) any {
		u.jobs.add(t)
		r := u.withService(ctx, server, t, work)
		t.end(r.value, r.err)
		return r
	})
}

func (u *ui) withService(ctx context.Context, server string, t *task, work func(context.Context, *app.Service) (any, error)) result {
	conn, err := app.Connect(ctx, u.opts.Store, u.opts.Clock, server, u.opts.Version)
	if err != nil {
		return result{nil, err}
	}
	service := app.New(conn, u.opts.Clock)
	if t != nil {
		service.OnUser = t.setID
		service.OnProgress = func(text string) {
			t.tell(text)
			u.send(redrawMsg{})
		}
	}
	value, err := work(ctx, service)
	if err != nil {
		return result{nil, err}
	}
	return result{value, nil}
}
