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
	Warnings []string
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
		result.Warnings = append(result.Warnings, "the sessions that ended are not known: "+err.Error())
	} else {
		result.Sessions = sessionsOf(sessions, found.ID)
	}

	u, _, err := s.readManaged(ctx, found.ID)
	if err != nil {
		return Revoked{}, err
	}
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, true)
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return Revoked{}, unsure(u, err)
	}
	if err := s.deleteManaged(ctx, u.ID); err != nil {
		// The text only: a cancelled context must not hide this.
		return Revoked{}, fmt.Errorf("%s was disabled a moment ago but not deleted, check it and try again: %s", label(u), err.Error())
	}
	return result, nil
}

// deleteManaged checks the user again and deletes it. The reaper may be faster.
func (s *Service) deleteManaged(ctx context.Context, id string) error {
	_, _, err := s.readManaged(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		gone, listErr := s.gone(ctx, id)
		if gone {
			return nil
		}
		return errors.Join(err, listErr)
	}
	if err != nil {
		return err
	}
	if err := s.client.DeleteUser(ctx, id); err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	return nil
}
