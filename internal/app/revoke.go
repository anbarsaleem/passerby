package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Revoked is the result of Revoke.
type Revoked struct {
	ID   string
	Name string
	// Sessions are the sign-ins that ended.
	Sessions []core.Session
	// SessionsUnknown means the sessions could not be listed.
	SessionsUnknown bool
	Warnings        []string
}

// Revoke ends a user's access now and deletes the user. Disabling first ends
// the access even if the deletion then fails.
func (s *Service) Revoke(ctx context.Context, user string) (Revoked, error) {
	if _, err := s.client.VerifyAdmin(ctx); err != nil {
		return Revoked{}, err
	}
	found, err := s.find(ctx, user)
	if err != nil {
		return Revoked{}, err
	}
	if _, err := managed(found); err != nil {
		return Revoked{}, err
	}
	result := Revoked{ID: found.ID, Name: found.Name}
	if sessions, err := s.client.ListSessions(ctx); err != nil {
		result.SessionsUnknown = true
		result.Warnings = append(result.Warnings, "the sessions that ended are not known: "+err.Error())
	} else {
		result.Sessions = sessionsOf(sessions, found.ID)
	}

	u, _, err := s.readManaged(ctx, found.ID)
	if errors.Is(err, core.ErrNotFound) {
		return Revoked{}, fmt.Errorf("%s: %w", label(found), err)
	}
	if err != nil {
		return Revoked{}, err
	}
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, true)
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return Revoked{}, unsure(u, err)
	}
	if err := s.deleteManaged(ctx, u.ID); err != nil {
		// The answer may be lost, or the reaper was faster: see what is true.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTime)
		defer cancel()
		gone, listErr := s.gone(ctx, u.ID)
		if gone {
			return result, nil
		}
		state := "was not deleted"
		if listErr != nil {
			state = "may not have been deleted"
		}
		// The text only: a cancelled context must not hide this.
		return Revoked{}, fmt.Errorf("%s was disabled a moment ago but %s, check it and try again: %s", label(u), state, err.Error())
	}
	return result, nil
}

// deleteManaged checks the user again and deletes it.
func (s *Service) deleteManaged(ctx context.Context, id string) error {
	if _, _, err := s.readManaged(ctx, id); err != nil {
		return err
	}
	if err := s.client.DeleteUser(ctx, id); err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	return nil
}
