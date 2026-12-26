package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

type phase int

const (
	opening phase = iota // Reading the user, or saying why that failed.
	refused
	asking
	sure      // Extending only: the new end is earlier.
	rereading // Extending only: has the user changed since the question?
	working
	done
	failed
)

// guestAction changes or revokes the user it was opened for, whatever happens to
// the list meanwhile.
type guestAction struct {
	u      *ui
	server string
	kind   taskKind
	id     string
	name   string

	phase   phase
	guest   app.Guest
	time    timeChoice // For extending.
	problem string
	notice  string

	call      call
	task      *task
	cancelled bool
	gone      bool
	extended  app.Extended
	revoked   app.Revoked
	unlocked  app.Unlocked
	signedOut app.SignedOut
	scroll    scroller
	height    int
}

func newGuestAction(u *ui, server string, kind taskKind, g app.Guest) *guestAction {
	return &guestAction{u: u, server: server, kind: kind, id: g.ID, name: g.Name, time: newTimeChoice(u.opts.Clock, " more")}
}

func (s *guestAction) title() string {
	switch s.kind {
	case extending:
		return "Change the end for " + showName(s.name)
	case unlocking:
		return "Unlock " + showName(s.name)
	case signingOut:
		return "Sign out " + showName(s.name)
	}
	return "Revoke " + showName(s.name)
}

func (s *guestAction) start() tea.Cmd { return s.open() }
func (s *guestAction) close()         { s.call.stop() }

func (s *guestAction) open() tea.Cmd {
	s.phase, s.problem, s.gone, s.cancelled, s.scroll = opening, "", false, false, scroller{}
	id := s.id
	return s.u.ask(&s.call, s.server, func(ctx context.Context, service *app.Service) (any, error) {
		return service.Show(ctx, id)
	})
}

func (s *guestAction) update(msg tea.Msg) tea.Cmd {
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
	if s.phase == done || s.phase == failed {
		s.u.hear(s.task)
	}
	switch s.phase {
	case opening:
		switch {
		case key == "esc":
			return s.u.back("")
		case key == "enter" && !s.call.active() && !s.gone:
			return s.open()
		}
	case refused, done:
		if key == "enter" || key == "esc" {
			return s.u.back("")
		}
		s.scroll.key(key, max(1, s.height/2))
	case failed:
		switch {
		case key == "esc", key == "enter" && s.gone:
			return s.u.back("")
		case key == "enter":
			return s.open()
		}
		s.scroll.key(key, max(1, s.height/2))
	case asking:
		if key == "esc" {
			return s.u.back("")
		}
		if s.kind != extending {
			return s.answerYesNo(key)
		}
		if s.time.update(msg) {
			end, err := s.time.end(s.guest.Expires)
			if err != nil {
				return nil // The screen says why.
			}
			if end.Before(s.guest.Expires) {
				s.phase = sure
				return nil
			}
			return s.reread()
		}
		s.notice = ""
	case rereading:
		if key == "esc" {
			s.call.stop()
			s.phase = asking
		}
	case sure:
		switch key {
		case "y":
			return s.reread()
		case "n", "esc", "enter":
			s.phase = asking
		}
	case working:
		if key == "esc" && !s.cancelled {
			s.cancelled = true
			s.call.abort()
		}
	}
	return nil
}

func (s *guestAction) answerYesNo(key string) tea.Cmd {
	switch key {
	case "y":
		return s.change()
	case "n", "enter":
		return s.u.back("")
	case "r":
		return s.open()
	}
	s.scroll.key(key, max(1, s.height/2))
	return nil
}

// reread makes sure that the person has answered the question as it is now.
func (s *guestAction) reread() tea.Cmd {
	s.phase, s.notice = rereading, ""
	id := s.id
	return s.u.ask(&s.call, s.server, func(ctx context.Context, service *app.Service) (any, error) {
		return service.Show(ctx, id)
	})
}

const askedAgain = "This user was changed by someone else a moment ago. Nothing was saved. Please check the ends again."

// sameAnswer reports whether a new end means the same for the user as before.
func sameAnswer(limit app.TimeLimit, before, after app.Guest, now time.Time) bool {
	if activeAgain(before, !before.Expires.After(now)) != activeAgain(after, !after.Expires.After(now)) {
		return false
	}
	if before.Expires.Equal(after.Expires) {
		return true
	}
	end, err := limit.End(after.Expires, now)
	return err == nil && limit.TTL == "" && !end.Before(before.Expires) && !end.Before(after.Expires)
}

func (s *guestAction) change() tea.Cmd {
	s.phase, s.problem, s.cancelled, s.scroll = working, "", false, scroller{}
	id, limit, kind, byHand := s.id, s.time.limit(), s.kind, !s.guest.Locked
	s.task = &task{kind: kind, name: s.name, id: id, clock: s.u.opts.Clock}
	return s.u.change(&s.call, s.server, s.task, func(ctx context.Context, service *app.Service) (any, error) {
		switch kind {
		case extending:
			return service.Extend(ctx, id, limit)
		case unlocking:
			return service.Unlock(ctx, id, byHand)
		case signingOut:
			return service.SignOut(ctx, id)
		}
		return service.Revoke(ctx, id)
	})
}

func (s *guestAction) answered(r result) tea.Cmd {
	s.gone = errors.Is(r.err, app.ErrNoUser)
	if s.phase == opening || s.phase == rereading {
		again := s.phase == rereading
		s.phase = opening
		switch g, ok := r.value.(app.Guest); {
		case r.err != nil && errors.Is(r.err, core.ErrNotManaged):
			s.phase, s.problem = refused, explainChange(r.err)
		case r.err != nil:
			s.problem = explainChange(r.err)
		case ok && (g.Administrator || g.Damaged || g.Unreadable):
			s.phase, s.problem = refused, sentence(flagHelp(g))+" Nothing was changed."
		case ok && s.check(g) != nil:
			s.phase, s.problem = refused, explainChange(s.check(g))
		case ok:
			before := s.guest
			s.phase, s.guest, s.name = asking, g, g.Name
			if again && sameAnswer(s.time.limit(), before, g, s.u.opts.Clock.Now()) {
				return s.change()
			}
			if again {
				s.notice = askedAgain
			}
		}
		return nil
	}
	s.u.hear(s.task)
	_, mistake := errors.AsType[app.InputError](r.err)
	switch {
	case r.err == nil:
		s.phase = done
		s.extended, _ = r.value.(app.Extended)
		s.revoked, _ = r.value.(app.Revoked)
		s.unlocked, _ = r.value.(app.Unlocked)
		s.signedOut, _ = r.value.(app.SignedOut)
	case mistake: // Such as an end that has passed by now.
		s.phase = asking
	default:
		s.phase, s.problem = failed, explainChange(r.err)
	}
	return nil
}

// check says why the change does not fit the user as it is now.
func (s *guestAction) check(g app.Guest) error {
	switch s.kind {
	case unlocking:
		return app.CheckUnlock(g)
	case signingOut:
		return app.CheckSignOut(g)
	}
	return nil
}

// explainChange is explain for a request that would change a user. It only says
// that nothing was changed if that is certain.
func explainChange(err error) string {
	const nothing = " Nothing was changed."
	_, refused := errors.AsType[app.RefusedError](err)
	switch {
	case refused:
		return sentence(core.SanitizeTextLimit(err.Error(), maxResultText)) + nothing
	case isUnsure(err):
		return explain(err)
	case errors.Is(err, app.ErrNoUser):
		return "This user does not exist any more. Someone deleted it, or its time ran out." + nothing
	case errors.Is(err, core.ErrNotManaged):
		return "jellyttl may not change this account: " + core.SanitizeTextLimit(err.Error(), maxResultText) + "." + nothing
	case errors.Is(err, context.Canceled):
		return "Cancelled in time." + nothing
	case errors.Is(err, core.ErrUnavailable), errors.Is(err, core.ErrUnauthorized), errors.Is(err, core.ErrNotAdmin):
		return explain(err) + nothing // Package app reports later failures in its own words.
	}
	return sentence(core.SanitizeTextLimit(err.Error(), maxResultText))
}

func (s *guestAction) keys() []hint {
	stop, list := hint{"ctrl+c", "quit"}, hint{"esc", "back to the list"}
	switch s.phase {
	case opening:
		if !s.call.active() && !s.gone {
			return []hint{{"enter", "try again"}, list, stop}
		}
	case refused, done:
		return []hint{{"enter", "back to the list"}, stop}
	case failed:
		if !s.gone {
			return []hint{{"enter", "look at the user again"}, list, stop}
		}
	case asking:
		switch s.kind {
		case unlocking:
			return []hint{{"y", "yes, unlock the user"}, {"enter", "no, change nothing"}, {"r", "refresh"}, {"up/down", "scroll"}, stop}
		case signingOut:
			return []hint{{"y", "yes, sign out all"}, {"enter", "no, change nothing"}, {"r", "refresh"}, {"up/down", "scroll"}, stop}
		case revoking:
			return []hint{{"y", "yes, delete the user"}, {"enter", "no, keep the user"}, {"r", "refresh"}, {"up/down", "scroll"}, stop}
		}
		return []hint{{"up/down", "choose"}, {"enter", "save the new end"}, list, stop}
	case sure:
		return []hint{{"y", "yes, end it earlier"}, {"n", "no"}, stop}
	case rereading:
		return []hint{{"esc", "cancel"}, stop}
	case working:
		if s.cancelled {
			return []hint{stop}
		}
		return []hint{{"esc", "cancel"}, stop}
	}
	return []hint{list, stop}
}

func (s *guestAction) view(width, height int) string {
	s.height = height
	p := &page{width: width}
	switch s.phase {
	case opening:
		if s.call.active() {
			p.text("Reading what the server knows about this user...")
		} else {
			p.problem(s.problem)
			p.item("ID:", core.SanitizeText(s.id))
		}
	case rereading:
		p.text("Checking that nobody has changed this user meanwhile...")
	case refused, failed:
		p.styled(bad, s.problem)
		p.gap()
		p.item("ID:", core.SanitizeText(s.id))
		return s.scroll.view(p.lines, height)
	case working:
		switch {
		case s.cancelled && s.kind == signingOut:
			p.text("Stopping halfway would leave the user without access, so jellyttl finishes it if it has begun.")
		case s.cancelled:
			p.text("Cancelling. Waiting for the server, to know whether the user was changed.")
		case s.kind == extending:
			p.text("Saving the new end...")
		case s.kind == unlocking:
			p.text("Unlocking the user...")
		case s.kind == signingOut:
			p.text("Signing out all devices of the user...")
		default:
			p.text("Signing the user out and deleting the account...")
		}
		p.gap()
		s.task.viewProgress(p)
	case done:
		switch s.kind {
		case extending:
			extendedLines(p, s.u.opts.Clock, s.extended)
		case unlocking:
			unlockedLines(p, s.u.opts.Clock, s.unlocked)
		case signingOut:
			signedOutLines(p, s.u.opts.Clock, s.signedOut)
		default:
			revokedLines(p, s.revoked)
		}
		return s.scroll.view(p.lines, height)
	default:
		switch s.kind {
		case unlocking:
			return s.viewUnlock(width, height)
		case signingOut:
			return s.viewSignOut(width, height)
		case revoking:
			return s.viewRevoke(width, height)
		}
		return s.viewExtend(width, height)
	}
	return p.String()
}

func (s *guestAction) viewExtend(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	clock, now := s.u.opts.Clock, s.u.opts.Clock.Now()
	expired := !s.guest.Expires.After(now)
	if s.notice != "" {
		bottom.styled(warned, s.notice)
	}
	if s.phase == asking {
		s.time.view(bottom)
	}
	bottom.item("Old end:", endText(clock, s.guest.Expires))
	s.time.viewEnd(bottom, "New end:", s.guest.Expires)
	end, err := s.time.end(s.guest.Expires)
	switch {
	case err != nil:
	case s.phase == sure:
		bottom.gap()
		bottom.styled(warned, "The new end is EARLIER than the old one.")
		bottom.styled(bold, "End the access earlier?")
	case end.Before(s.guest.Expires):
		bottom.styled(warned, "The new end is EARLIER than the old one.")
	}
	if text := activeAgain(s.guest, expired); text != "" {
		bottom.styled(warned, text)
	}
	who := &page{width: width}
	who.item("User:", core.SanitizeText(s.guest.Name))
	room := max(1, height-len(bottom.lines)-2)
	if len(who.lines) > room {
		who.lines = append(who.lines[:room-1], "      …")
	}
	top.lines = append(top.lines, who.lines...)
	top.item("ID:  ", core.SanitizeText(s.id))
	top.gap()
	return strings.Join(append(top.lines, bottom.lines...), "\n")
}

// activeAgain says what a new end does to a disabled user.
func activeAgain(g app.Guest, expired bool) string {
	switch {
	case g.Disabled && expired:
		return "This user is disabled because the time ran out. With a new end it becomes active again and can sign in."
	case g.Locked:
		return "Too many wrong passwords locked this user. It stays locked, also with a new end, until you unlock it."
	case g.Disabled:
		return "Someone disabled this user before its time was over. It stays disabled, also with a new end."
	}
	return ""
}

func (s *guestAction) viewUnlock(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	top.item("User:", core.SanitizeText(s.guest.Name))
	top.item("Ends:", endText(s.u.opts.Clock, s.guest.Expires))
	bottom.gap()
	bottom.styled(warned, app.WhyDisabled(s.guest))
	bottom.gap()
	bottom.item("ID:", core.SanitizeText(s.guest.ID))
	bottom.styled(bold, unlockQuestion(s.guest))
	return s.scroll.pinned(top.lines, bottom.lines, height)
}

func unlockQuestion(g app.Guest) string {
	if g.Locked {
		return "Unlock the user " + showName(g.Name) + " now?"
	}
	return "Let the user " + showName(g.Name) + " sign in again anyway?"
}

func unlockedLines(p *page, clock core.Clock, r app.Unlocked) {
	p.styled(good.Bold(true), "Done. The guest can sign in again, with the same password as before.")
	p.gap()
	p.item("User:", core.SanitizeText(r.Guest.Name))
	p.item("ID:  ", core.SanitizeText(r.Guest.ID))
	p.item("Ends:", endText(clock, r.Guest.Expires))
	if r.WasLocked {
		p.gap()
		p.text("Devices that were signed in before the lockout work again too.")
	}
}

func (s *guestAction) viewSignOut(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	top.item("User:", core.SanitizeText(s.guest.Name))
	top.item("Ends:", endText(s.u.opts.Clock, s.guest.Expires))
	top.gap()
	signOutDevices(top, s.guest)
	bottom.gap()
	bottom.styled(warned, app.SignOutNeedsPassword)
	bottom.gap()
	bottom.item("ID:", core.SanitizeText(s.guest.ID))
	bottom.styled(bold, signOutQuestion(s.guest))
	return s.scroll.pinned(top.lines, bottom.lines, height)
}

func signOutDevices(p *page, g app.Guest) {
	if len(g.Sessions) == 0 {
		p.text("No device is connected right now, but older sign-ins may still work. They end too.")
		return
	}
	p.text("Signed-in devices, which are signed out:")
	sessionLines(p, g.Sessions)
}

func signOutQuestion(g app.Guest) string {
	return "Sign out all devices of " + showName(g.Name) + " now?"
}

func signedOutLines(p *page, clock core.Clock, r app.SignedOut) {
	p.styled(good.Bold(true), "Done. All devices are signed out.")
	p.gap()
	p.item("User:", core.SanitizeText(r.Guest.Name))
	p.item("ID:  ", core.SanitizeText(r.Guest.ID))
	p.item("Ends:", endText(clock, r.Guest.Expires))
	p.gap()
	p.text("The guest can sign in again, with the same password as before.")
	if len(r.Sessions) > 0 {
		p.gap()
		p.text("These devices were signed out:")
		sessionLines(p, r.Sessions)
	}
}

func (s *guestAction) viewRevoke(width, height int) string {
	top, bottom := &page{width: width}, &page{width: width}
	top.item("User:", core.SanitizeText(s.guest.Name))
	top.item("Ends:", endText(s.u.opts.Clock, s.guest.Expires))
	top.gap()
	if len(s.guest.Sessions) == 0 {
		top.text("No device is signed in right now.")
	} else {
		top.text("Signed-in devices, which lose access at once:")
		sessionLines(top, s.guest.Sessions)
	}
	bottom.gap()
	bottom.item("ID:", core.SanitizeText(s.guest.ID))
	bottom.styled(bold, "Delete the user "+showName(s.guest.Name)+" now? This cannot be undone.")
	return s.scroll.pinned(top.lines, bottom.lines, height)
}

func sessionLines(p *page, sessions []core.Session) {
	for _, x := range sessions {
		text := showName(x.DeviceName) + ", " + showName(x.Client)
		if x.NowPlaying != nil {
			text += ", watching " + showItem(x.NowPlaying.Name)
		}
		p.item("-", text)
	}
}

func extendedLines(p *page, clock core.Clock, e app.Extended) {
	p.styled(good.Bold(true), "Done. The new end is saved.")
	p.gap()
	p.item("User:   ", core.SanitizeText(e.Guest.Name))
	p.item("ID:     ", core.SanitizeText(e.Guest.ID))
	p.item("Old end:", localTime(clock, e.Previous))
	p.item("New end:", localTime(clock, e.Guest.Expires)+", in "+ttl.Format(e.Guest.Expires.Sub(clock.Now())))
	switch {
	case e.Enabled:
		p.gap()
		p.text("The user was disabled and is active again. The guest can sign in with the same password as before.")
	case e.Guest.Locked:
		p.gap()
		p.styled(warned, "The user is still locked, because of too many wrong passwords. You can unlock it in the list.")
	case e.StillDisabled:
		p.gap()
		p.styled(warned, "The user is still disabled. An administrator probably did that before its time ran out, or signing out its devices was interrupted. You can unlock it in the list.")
	}
	for _, warning := range e.Warnings {
		p.gap()
		p.styled(warned, "Warning: "+core.SanitizeTextLimit(warning, maxErrorText)+".")
	}
}

func revokedLines(p *page, r app.Revoked) {
	p.styled(good.Bold(true), "Done. The user was deleted and cannot sign in any more.")
	p.gap()
	p.item("User:", core.SanitizeText(r.Name))
	p.item("ID:  ", core.SanitizeText(r.ID))
	p.gap()
	switch {
	case r.SessionsUnknown:
		p.text("It is not known which devices were signed in. They have lost access too.")
	case len(r.Sessions) == 0:
		p.text("No device was signed in.")
	default:
		p.text("These devices were signed out:")
		sessionLines(p, r.Sessions)
	}
	for _, warning := range r.Warnings {
		p.styled(warned, "Warning: "+core.SanitizeTextLimit(warning, maxErrorText))
	}
}
