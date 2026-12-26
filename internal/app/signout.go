package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// SignOutNeedsPassword is what someone has to know before SignOut.
const SignOutNeedsPassword = "The guest needs the password to sign in again, and jellyttl cannot show it any more."

// SignedOut is the result of SignOut.
type SignedOut struct {
	Guest Guest
	// Sessions are the devices that were signed in.
	Sessions []core.Session
}

// CheckSignOut says why SignOut would refuse a guest.
func CheckSignOut(g Guest) error {
	err := checkState(g)
	if _, ended := errors.AsType[RefusedError](err); ended {
		return RefusedError{text: "the time of " + label(core.User{ID: g.ID, Name: g.Name}) + " is over, or ends in a moment: revoke it instead, which deletes the account"}
	}
	if err != nil {
		return err
	}
	if g.Disabled { // Enabling is a decision of its own, see Unlock.
		return RefusedError{text: label(core.User{ID: g.ID, Name: g.Name}) + " is disabled, so none of its devices has access: unlock it first"}
	}
	return nil
}

// lateSignIns is how long a sign-in that passed Jellyfin's check before the user
// was disabled may take to store its token. The slow password check comes first.
const lateSignIns = time.Second

// maxRounds ends it if a server accepts requests and ignores them. Five are normal.
const maxRounds = 8

const schedulesField = "AccessSchedules"

// closedSchedule allows no time at all, so nobody can sign in with it.
var closedSchedule = json.RawMessage(`[{"DayOfWeek":"Everyday","StartHour":24,"EndHour":0}]`)

// isClosed recognises a user that SignOut left enabled but without access, because
// it was stopped between two of its steps.
func isClosed(p core.Policy) bool {
	var list []struct {
		DayOfWeek          string
		StartHour, EndHour float64
	}
	raw, _ := p.Raw(schedulesField)
	return json.Unmarshal(raw, &list) == nil && len(list) == 1 &&
		list[0].DayOfWeek == "Everyday" && list[0].StartHour == 24 && list[0].EndHour == 0
}

// reopen removes the closed schedule, whatever was there before it.
func reopen(p *core.Policy) {
	if isClosed(*p) {
		p.SetRaw(schedulesField, json.RawMessage("[]"))
	}
}

// SignOut ends all sign-ins of a guest and keeps everything else. The server
// revokes the tokens of exactly this user when the user goes from enabled to
// disabled, so SignOut does that and enables the user again. If it is stopped in
// between, the user has no access and Unlock finishes the job.
func (s *Service) SignOut(ctx context.Context, user string) (SignedOut, error) {
	found, err := s.findManaged(ctx, user)
	if err != nil {
		return SignedOut{}, err
	}
	sessions, err := s.client.ListSessions(ctx)
	if err != nil {
		return SignedOut{}, err
	}
	u, _, err := s.readManaged(ctx, found.ID)
	if errors.Is(err, core.ErrNotFound) {
		return SignedOut{}, fmt.Errorf("%s: %w", label(found), err)
	}
	if err != nil {
		return SignedOut{}, err
	}
	if err := CheckSignOut(s.guest(u, nil)); err != nil {
		return SignedOut{}, err
	}
	schedules, ok := u.Policy.Raw(schedulesField)
	if !ok {
		return SignedOut{}, fmt.Errorf("%s: %w: %s is missing", label(u), core.ErrPolicyField, schedulesField)
	}
	s.progress(fmt.Sprintf("Signing out all devices of %s. If this is killed now, the user has no access until you unlock it", label(u)))
	if err := ctx.Err(); err != nil {
		return SignedOut{}, err
	}
	// From here on Ctrl+C does not stop it: that would leave the user disabled.
	ctx = context.WithoutCancel(ctx)
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, true)
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return SignedOut{}, halfSignedOut(u, "it is not certain that the devices of %s were signed out, and the user may be disabled now", err)
	}
	r := signOutRun{s: s, u: u, schedules: schedules}
	err = s.persist(ctx, r.finish)
	switch {
	case r.stopped != nil:
		return SignedOut{}, r.stopped
	case err != nil:
		return SignedOut{}, halfSignedOut(u, "signing out the devices of %s was not finished, and the user probably has no access now", err)
	}
	return SignedOut{Guest: r.guest, Sessions: sessionsOf(sessions, u.ID)}, nil
}

// signOutRun is what SignOut does after it has disabled the user for the first
// time. It leaves the user as it is if anything else has happened to it.
type signOutRun struct {
	s         *Service
	u         core.User
	schedules json.RawMessage // To put back.

	seen     bool // The server has shown the user disabled.
	closing  bool // It may be enabled, but closed.
	purged   bool // Late sign-ins are revoked too.
	enabling bool // The last request was sent.
	enabled  bool // The server has confirmed it.

	guest   Guest
	stopped error
}

// stop ends it for good: trying again would not help.
func (r *signOutRun) stop(format string, args ...any) error {
	r.stopped = fmt.Errorf("signing out the devices of %s was stopped: "+format, append([]any{label(r.u)}, args...)...)
	return nil
}

// finish can be called again after an error. Each round looks at the user first.
func (r *signOutRun) finish(ctx context.Context) error {
	for range maxRounds {
		now, _, err := r.s.readManaged(ctx, r.u.ID)
		switch {
		case errors.Is(err, core.ErrNotFound):
			return r.stop("the user was deleted at the same moment")
		case errors.Is(err, core.ErrNotManaged): // Not wrapped: that would mean that nothing was changed.
			return r.stop("someone else changed the user at the same moment, so it was left as it is: %s", err.Error())
		case err != nil:
			return err
		}
		disabled, err := now.Policy.IsDisabled()
		if err != nil {
			return err
		}
		closed := isClosed(now.Policy)
		r.guest = r.s.guest(now, nil)
		r.seen = r.seen || disabled
		switch {
		case !disabled && closed && r.closing: // Disabling it again revokes late sign-ins.
			if err := r.set(ctx, now, true, r.schedules); err != nil {
				return err
			}
			r.purged = true
		case !disabled && r.enabling && !closed:
			return nil
		case !disabled && !r.seen:
			return r.stop("the server does not show the user as disabled, so devices may still be signed in. Sign the user out again")
		case !disabled:
			return r.stop("someone else enabled the user at the same moment, so devices may still be signed in. Sign the user out again")
		case r.enabled:
			return r.stop("the user was disabled again at the same moment, by someone else or by wrong passwords")
		case r.guest.Left <= 0:
			return r.stop("its time ran out meanwhile, so the user stays disabled")
		case !r.purged:
			// A sign-in that was under way may get its token after the server has
			// revoked the others. Only going from enabled to disabled revokes, so do
			// that once more, with a schedule that keeps everyone out meanwhile.
			if err := r.s.wait(ctx, lateSignIns); err != nil {
				return err
			}
			r.closing = true
			if err := r.set(ctx, now, false, closedSchedule); err != nil {
				return err
			}
		default:
			r.enabling = true
			if err := r.set(ctx, now, false, r.schedules); err != nil {
				return err
			}
			r.enabled = true
		}
	}
	return errors.New("the server does not keep the changes")
}

func (r *signOutRun) set(ctx context.Context, now core.User, disabled bool, schedules json.RawMessage) error {
	next := now.Policy
	next.SetBool(core.FieldIsDisabled, disabled)
	next.SetRaw(schedulesField, schedules)
	return r.s.client.SetPolicy(ctx, r.u.ID, next)
}

// halfSignedOut says how to go on. what has a place for the user.
func halfSignedOut(u core.User, what string, cause error) error {
	what = fmt.Sprintf(what, label(u)) + ": " + cause.Error()
	return &UnsureError{
		Brief: what + ". Look at the user again. Unlock it if it is disabled, then sign it out again, because devices may still be signed in",
		text: what + fmt.Sprintf(". Check it with \"show\". If it is disabled, run \"jellyttl unlock %s\". "+
			"Then run \"jellyttl sign-out %[1]s\" again, because devices may still be signed in", core.SanitizeText(u.ID)),
	}
}
