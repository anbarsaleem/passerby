package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
)

const (
	// raceWindow is how close to the old expiry the reaper may be at work.
	raceWindow = 30 * time.Second
	// raceDelay gives a reaper that read the old policy time to write it.
	raceDelay = 2 * time.Second
)

// Extended is the result of Extend.
type Extended struct {
	Guest    Guest
	Previous time.Time // The earlier expiry.
	// Enabled means the user had expired and can sign in again.
	Enabled bool
	// StillDisabled means the user was disabled before its time ran out, by an
	// admin or by wrong passwords (Guest.Locked), which was kept.
	StillDisabled bool
	Warnings      []string
}

// Extend changes when a user expires. A duration counts from the current expiry,
// or from now if that has passed. An end time may also be earlier than before.
func (s *Service) Extend(ctx context.Context, user string, limit TimeLimit) (Extended, error) {
	now := s.clock.Now()
	if _, err := limit.expiry(now, now); err != nil {
		return Extended{}, err
	}
	warnings, err := s.checkClock()
	if err != nil {
		return Extended{}, err
	}
	found, err := s.findManaged(ctx, user)
	if err != nil {
		return Extended{}, err
	}
	u, m, err := s.readManaged(ctx, found.ID)
	if errors.Is(err, core.ErrNotFound) {
		return Extended{}, fmt.Errorf("%s: %w", label(found), err)
	}
	if err != nil {
		return Extended{}, err
	}
	disabled, err := u.Policy.IsDisabled()
	if err != nil {
		return Extended{}, err
	}
	disabled = disabled || isClosed(u.Policy)
	now = s.clock.Now()
	result := Extended{Previous: m.Expires, Enabled: disabled && m.Expired(now), Warnings: warnings}
	result.StillDisabled = disabled && !result.Enabled
	if m.Expires, err = limit.expiry(m.Expires, now); err != nil {
		return Extended{}, err
	}
	next := u.Policy
	next.SetBool(core.FieldIsDisabled, result.StillDisabled)
	if result.Enabled {
		next.SetInt(core.FieldInvalidLoginAttemptCount, 0) // Else the next wrong password could lock the user.
		reopen(&next)
	}
	if err := marker.Set(&next, m); err != nil {
		return Extended{}, err
	}
	if err := s.client.SetPolicy(ctx, u.ID, next); err != nil {
		return Extended{}, unsure(u, err)
	}

	stored, err := s.checkExtended(ctx, u, m, result.StillDisabled)
	if err != nil {
		return Extended{}, err
	}
	// A reaper that read the user before our write may still overwrite it.
	if result.Previous.Sub(s.clock.Now()) <= raceWindow {
		s.progress("Making sure that the new time stays")
		if err := s.wait(ctx, raceDelay); err != nil {
			return Extended{}, unsure(u, err)
		}
		if stored, err = s.checkExtended(ctx, u, m, result.StillDisabled); err != nil {
			return Extended{}, err
		}
	}
	result.Guest = s.guest(stored, nil)
	return result, nil
}

func (s *Service) checkExtended(ctx context.Context, u core.User, want core.Marker, disabled bool) (core.User, error) {
	stored, err := s.client.GetUser(ctx, u.ID)
	if errors.Is(err, core.ErrNotFound) {
		return core.User{}, fmt.Errorf("%s was deleted at the same moment, probably because the time ran out: %w", label(u), err)
	}
	if err != nil {
		return core.User{}, unsure(u, err)
	}
	if err := checkMarker(stored, want); err != nil {
		// Not wrapped: ErrNotManaged would mean that nothing was changed.
		return core.User{}, fmt.Errorf("the new time for %s did not stick, try again: %s", label(u), err.Error())
	}
	if now, err := stored.Policy.IsDisabled(); err != nil || now != disabled {
		return core.User{}, fmt.Errorf("the new time for %s was set, but someone else changed whether the user is disabled: check it with \"show\"", label(u))
	}
	return stored, nil
}

// unsure hides a cancelled context on purpose: the user must see the message.
func unsure(u core.User, err error) error {
	return &UnsureError{
		Brief: fmt.Sprintf("it is not certain that %s was changed: %s", label(u), err.Error()),
		text:  fmt.Sprintf("it is not certain that %s was changed, check it with \"show\": %s", label(u), err.Error()),
	}
}
