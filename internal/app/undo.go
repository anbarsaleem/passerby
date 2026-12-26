package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	undoTries = 3
	undoPause = time.Second
	// undoTime limits each part of undoing, in real time.
	undoTime = 40 * time.Second
)

// LeftoverError means that a new user could not be deleted again. It does not
// unwrap to its cause: a caller that treats a cancelled context as a plain
// interruption would hide it.
type LeftoverError struct {
	Name, UserID string
	// Disabled reports whether the user was at least locked out.
	Disabled bool
	cause    string
}

func (e *LeftoverError) Error() string {
	state := "it may be able to sign in"
	if e.Disabled {
		state = "it is disabled"
	}
	return fmt.Sprintf("user %q (ID %s) could not be deleted again and %s: delete it in the Jellyfin dashboard. The first problem was: %s",
		e.Name, e.UserID, state, e.cause)
}

// undo deletes a user that Create just made, or else disables it. It runs even
// if ctx is cancelled. Only call it with an ID that Create is known to own.
func (s *Service) undo(ctx context.Context, name, id string, cause error) error {
	s.progress(fmt.Sprintf("Something went wrong, removing the new user %q (ID %s). Stopping now would leave it behind", name, id))
	if s.persist(ctx, func(ctx context.Context) error { return s.deleteForSure(ctx, id) }) == nil {
		return fmt.Errorf("the new user %q was deleted again: %w", name, cause)
	}
	err := s.persist(ctx, func(ctx context.Context) error { return s.disableForSure(ctx, id) })
	return &LeftoverError{Name: name, UserID: id, Disabled: err == nil, cause: cause.Error()}
}

// undoUnknown handles a request to create a user whose answer was lost. Another
// admin may have taken the name meanwhile, so only an account that is new and
// accepts our random password is deleted.
func (s *Service) undoUnknown(ctx context.Context, p plan, password core.Secret, cause error) error {
	name := p.req.Name
	s.progress(fmt.Sprintf("No answer, looking for the new user %q to remove it. Stopping now could leave it behind", name))
	var id, state string
	err := s.persist(ctx, func(ctx context.Context) error {
		state = "The user list could not be read"
		users, err := s.client.ListUsers(ctx)
		if err != nil {
			return err
		}
		state = "No such user was there a moment later"
		for _, u := range users {
			if !strings.EqualFold(u.Name, name) {
				continue
			}
			state = fmt.Sprintf("There is a user with this name and ID %s, but it could not be shown to be the new one, so it was left alone", u.ID)
			if p.existing[plainID(u.ID)] {
				continue
			}
			signIn, err := s.client.SignInWithPassword(ctx, name, password)
			if errors.Is(err, core.ErrUnauthorized) {
				return nil // Trying again could lock someone else's account.
			}
			if err != nil {
				return err
			}
			if plainID(signIn.User.ID) == plainID(u.ID) {
				id = u.ID
				return nil
			}
		}
		return core.ErrNotFound
	})
	if err == nil && id != "" {
		return s.undo(ctx, name, id, cause)
	}
	// Not wrapped, for the same reason as in LeftoverError.
	return fmt.Errorf("it is not known whether user %q was created: %s. %s. "+
		"Look for it in the Jellyfin dashboard and delete it if nobody else made it", name, cause.Error(), state)
}

// persist tries f a few times with a context that outlives ctx.
func (s *Service) persist(ctx context.Context, f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTime)
	defer cancel()
	var err error
	for i := range undoTries {
		if i > 0 {
			if waitErr := s.wait(ctx, undoPause); waitErr != nil {
				return err
			}
		}
		if err = f(ctx); err == nil {
			return nil
		}
	}
	return err
}

func (s *Service) deleteForSure(ctx context.Context, id string) error {
	err := s.client.DeleteUser(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return nil // The client has checked this against the user list.
	}
	if err != nil {
		return err
	}
	gone, err := s.gone(ctx, id)
	if err == nil && !gone {
		err = errors.New("the user is still there")
	}
	return err
}

func (s *Service) disableForSure(ctx context.Context, id string) error {
	u, err := s.client.GetUser(ctx, id)
	if err != nil {
		return err
	}
	u.Policy.SetBool(core.FieldIsDisabled, true)
	if err := s.client.SetPolicy(ctx, id, u.Policy); err != nil {
		return err
	}
	if u, err = s.client.GetUser(ctx, id); err != nil {
		return err
	}
	disabled, err := u.Policy.IsDisabled()
	if err == nil && !disabled {
		err = errors.New("the user is still enabled")
	}
	return err
}

func (s *Service) gone(ctx context.Context, id string) (bool, error) {
	users, err := s.client.ListUsers(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range users {
		if plainID(u.ID) == plainID(id) {
			return false, nil
		}
	}
	return true, nil
}
