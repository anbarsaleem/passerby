package app

import (
	"context"
	"errors"
	"fmt"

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
	if err := checkState(g); err != nil {
		return err
	}
	if g.Disabled { // Enabling is a decision of its own, see Unlock.
		return RefusedError{text: label(core.User{ID: g.ID, Name: g.Name}) + " is disabled, so none of its devices has access: unlock it first"}
	}
	return nil
}

// SignOut ends all sign-ins of a guest and keeps everything else. The server
// revokes the tokens of exactly this user when the user is disabled, so SignOut
// does that and enables the user again. If it is stopped in between, the user
// stays disabled and Unlock finishes the job.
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
	s.progress(fmt.Sprintf("Signing out all devices of %s. If this is killed now, the user stays disabled until you unlock it", label(u)))
	if err := ctx.Err(); err != nil {
		return SignedOut{}, err
	}
	// From here on Ctrl+C does not stop it: that would leave the user disabled.
	ctx = context.WithoutCancel(ctx)
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, true)
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return SignedOut{}, halfSignedOut(u, "it is not certain that all devices of %s were signed out, and the user may be disabled now", err)
	}
	guest, err := s.enableAgain(ctx, u)
	if err != nil {
		return SignedOut{}, err
	}
	return SignedOut{Guest: guest, Sessions: sessionsOf(sessions, u.ID)}, nil
}

// enableAgain finishes SignOut. It leaves the user as it is if anything else has
// happened to it meanwhile.
func (s *Service) enableAgain(ctx context.Context, u core.User) (Guest, error) {
	var (
		guest   Guest
		stopped error
		enabled bool // The server has confirmed it, so if the user is disabled now, someone else did that.
	)
	stop := func(format string, args ...any) error {
		stopped = fmt.Errorf("all devices of %s were signed out, but "+format, append([]any{label(u)}, args...)...)
		return nil // Trying again would not help.
	}
	err := s.persist(ctx, func(ctx context.Context) error {
		for {
			now, _, err := s.readManaged(ctx, u.ID)
			switch {
			case errors.Is(err, core.ErrNotFound):
				return stop("the user was deleted at the same moment")
			case errors.Is(err, core.ErrNotManaged): // Not wrapped: that would mean that nothing was changed.
				return stop("someone else changed the user at the same moment, so it was left as it is: %s", err.Error())
			case err != nil:
				return err
			}
			guest = s.guest(now, nil)
			switch {
			case !guest.Disabled:
				return nil
			case enabled:
				return stop("the user was disabled again at the same moment, by someone else or by wrong passwords")
			case guest.Left <= 0:
				return stop("its time ran out meanwhile, so the user stays disabled")
			}
			next := now.Policy
			next.SetBool(core.FieldIsDisabled, false)
			if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
				return err
			}
			enabled = true
		}
	})
	if stopped != nil {
		return Guest{}, stopped
	}
	if err != nil {
		return Guest{}, halfSignedOut(u, "all devices of %s were signed out, but the user is probably still disabled and cannot sign in", err)
	}
	return guest, nil
}

// halfSignedOut says how to go on. what has a place for the user.
func halfSignedOut(u core.User, what string, cause error) error {
	what = fmt.Sprintf(what, label(u)) + ": " + cause.Error()
	return &UnsureError{
		Brief: what + ". Look at the user again, and unlock it if it is disabled",
		text:  what + fmt.Sprintf(". Check it with \"show\", and if it is disabled, run \"jellyttl unlock %s\"", core.SanitizeText(u.ID)),
	}
}
