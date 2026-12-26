package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// RefusedError means that a change does not fit the state of the user, so nothing
// was changed.
type RefusedError struct {
	text string
	// ByHand means that Unlock would do it with byHand.
	ByHand bool
}

func (e RefusedError) Error() string { return e.text }

// Unlocked is the result of Unlock.
type Unlocked struct {
	Guest Guest
	// WasLocked is false if the user was disabled for another reason.
	WasLocked bool
}

// lockedOut reports whether wrong passwords disabled a user who is disabled. The
// server does not count them while a user is disabled, so the count stays low if
// an admin did it. The exception: an admin enables a locked user in the
// dashboard, which keeps the count, and later disables it again.
func lockedOut(p core.Policy) bool {
	count, countErr := p.Int(core.FieldInvalidLoginAttemptCount)
	limit, limitErr := p.Int(core.FieldLoginAttemptsBeforeLockout)
	return countErr == nil && limitErr == nil && limit > 0 && count >= limit
}

// checkState refuses a guest that jellyttl must not enable: one that it may not
// change, or whose time is over or so close to it that the reaper may be at work.
func checkState(g Guest) error {
	who := label(core.User{ID: g.ID, Name: g.Name})
	switch {
	case g.Administrator || g.Damaged || g.Unreadable:
		return fmt.Errorf("%s: %w", who, core.ErrNotManaged)
	case g.Left <= raceWindow:
		return RefusedError{text: "the time of " + who + " is over, or ends in a moment. " +
			"Extending a user whose time is over lets them in again, also if an administrator had disabled them"}
	}
	return nil
}

// CheckUnlock says why Unlock would refuse a guest.
func CheckUnlock(g Guest) error {
	if err := checkState(g); err != nil {
		return err
	}
	if !g.Disabled {
		return RefusedError{text: label(core.User{ID: g.ID, Name: g.Name}) + " is not locked"}
	}
	return nil
}

// WhyDisabled tells someone who is about to unlock a guest what is known.
func WhyDisabled(g Guest) string {
	if g.Locked {
		return "It looks like too many wrong passwords locked this user. jellyttl cannot rule out that an administrator disabled it, so ask if you are not sure."
	}
	return "This user was NOT locked by wrong passwords. An administrator probably disabled it on purpose, or signing out its devices was interrupted."
}

// Unlock enables a guest whom wrong passwords locked, and forgets those. Without
// byHand it refuses a guest who was disabled for another reason.
func (s *Service) Unlock(ctx context.Context, user string, byHand bool) (Unlocked, error) {
	found, err := s.findManaged(ctx, user)
	if err != nil {
		return Unlocked{}, err
	}
	u, m, err := s.readManaged(ctx, found.ID)
	if errors.Is(err, core.ErrNotFound) {
		return Unlocked{}, fmt.Errorf("%s: %w", label(found), err)
	}
	if err != nil {
		return Unlocked{}, err
	}
	before := s.guest(u, nil)
	if err := CheckUnlock(before); err != nil {
		return Unlocked{}, err
	}
	if !before.Locked && !byHand {
		return Unlocked{}, RefusedError{label(u) + " was not locked by wrong passwords, an administrator probably disabled it, or signing out its devices was interrupted", true}
	}
	s.progress("Unlocking the user")
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, false)
	next.SetInt(core.FieldInvalidLoginAttemptCount, 0) // Else the next wrong password locks it again.
	reopen(&next)
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return Unlocked{}, unsure(u, err)
	}
	stored, err := s.client.GetUser(ctx, u.ID)
	if err != nil {
		return Unlocked{}, unsure(u, err)
	}
	after := s.guest(stored, nil)
	// Not wrapped: ErrNotManaged would mean that nothing was changed.
	if err := checkMarker(stored, m); err != nil {
		return Unlocked{}, fmt.Errorf("%s was changed by someone else at the same moment, look at it again: %s", label(u), err.Error())
	}
	if after.Disabled {
		return Unlocked{}, fmt.Errorf("%s is disabled again, by someone else or by more wrong passwords: look at it again", label(u))
	}
	return Unlocked{Guest: after, WasLocked: before.Locked}, nil
}
