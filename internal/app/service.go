package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
)

// Service manages the temporary users of one server.
type Service struct {
	client core.Jellyfin
	server config.Server
	clock  core.Clock
	clocks ClockCheck
	// OnProgress, if set, is told what is happening during slow steps.
	OnProgress func(string)
	// OnUser, if set, is told the ID of a new user as soon as it is known.
	OnUser func(id string)
}

// New makes a Service.
func New(conn Connection, clock core.Clock) *Service {
	return &Service{client: conn.Client, server: conn.Server, clock: clock, clocks: conn.Clock}
}

// InputError is a mistake in what the caller asked for, found without the server.
type InputError struct{ err error }

func (e InputError) Error() string { return e.err.Error() }
func (e InputError) Unwrap() error { return e.err }

// checkClock is for changes that set an end time: the clock here decides which,
// but usually another one decides when it has come.
func (s *Service) checkClock() (warnings []string, err error) {
	const advice = "set the wrong one right, for example by turning on automatic time"
	if err := s.clocks.err(); err != nil {
		return nil, fmt.Errorf("%w. To go on, %s, and try again", err, advice)
	}
	warning := s.clocks.Warning()
	switch {
	case warning == "":
		return nil, nil
	case s.clocks.Known:
		warning += ", so the access may end earlier or later than you expect: " + advice
	}
	return []string{warning}, nil
}

func (s *Service) progress(text string) {
	if s.OnProgress != nil {
		s.OnProgress(text)
	}
}

func (s *Service) wait(ctx context.Context, d time.Duration) error {
	timer := s.clock.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ErrNoUser means that the server's user list does not have the user. Unlike
// core.ErrNotFound alone, it cannot come from a proxy that answers 404.
var ErrNoUser = fmt.Errorf("%w", core.ErrNotFound)

// UnsureError means that nobody knows whether a change was made completely. It does not
// unwrap to its cause, so that a cancelled context cannot hide it.
type UnsureError struct {
	// Brief leaves out the advice to use a command.
	Brief string
	text  string
}

func (e *UnsureError) Error() string { return e.text }

// findUser looks for text as an ID, then as a name. Text that is written like an
// ID never matches a name, because a guest may have renamed themselves to that.
func findUser(users []core.User, text string) (core.User, error) {
	var found []core.User
	for _, u := range users {
		if plainID(u.ID) == plainID(text) {
			return u, nil
		}
		if !userID.MatchString(plainID(text)) && strings.EqualFold(u.Name, text) {
			found = append(found, u)
		}
	}
	switch len(found) {
	case 0:
		if userID.MatchString(plainID(text)) {
			return core.User{}, fmt.Errorf("user %q: %w (text like this is taken as an ID, never as a name)", core.SanitizeText(text), ErrNoUser)
		}
		return core.User{}, fmt.Errorf("user %q: %w", core.SanitizeText(text), ErrNoUser)
	case 1:
		return found[0], nil
	}
	var labels []string
	for _, u := range found {
		labels = append(labels, label(u))
	}
	return core.User{}, fmt.Errorf("%q matches more than one user, name one by its ID: %s",
		core.SanitizeText(text), strings.Join(labels, ", "))
}

func (s *Service) find(ctx context.Context, text string) (core.User, error) {
	users, err := s.client.ListUsers(ctx)
	if err != nil {
		return core.User{}, err
	}
	return findUser(users, text)
}

// findManaged finds a user that jellyttl may change, for an admin.
func (s *Service) findManaged(ctx context.Context, text string) (core.User, error) {
	if _, err := s.client.VerifyAdmin(ctx); err != nil {
		return core.User{}, err
	}
	u, err := s.find(ctx, text)
	if err != nil {
		return core.User{}, err
	}
	_, err = managed(u)
	return u, err
}

// managed returns the marker of a user that jellyttl may change.
func managed(u core.User) (core.Marker, error) {
	isAdmin, err := u.Policy.IsAdministrator()
	if err != nil {
		return core.Marker{}, fmt.Errorf("%s: %w: %w", label(u), core.ErrNotManaged, err)
	}
	if isAdmin {
		return core.Marker{}, fmt.Errorf("%s is an administrator: %w", label(u), core.ErrNotManaged)
	}
	lookup, err := marker.Lookup(u.Policy)
	if err != nil {
		return core.Marker{}, fmt.Errorf("%s: %w: %w", label(u), core.ErrNotManaged, err)
	}
	m, err := lookup.Managed()
	if err != nil {
		return core.Marker{}, fmt.Errorf("%s: %w", label(u), err)
	}
	return m, nil
}

// readManaged reads the user again. Call it right before every change.
func (s *Service) readManaged(ctx context.Context, id string) (core.User, core.Marker, error) {
	u, err := s.client.GetUser(ctx, id)
	if err != nil {
		return core.User{}, core.Marker{}, err
	}
	m, err := managed(u)
	return u, m, err
}

// checkMarker requires that u is managed and has exactly the marker want.
func checkMarker(u core.User, want core.Marker) error {
	got, err := managed(u)
	if err != nil {
		return err
	}
	if !got.Expires.Equal(want.Expires) || got.Action != want.Action || got.CreatedBy != want.CreatedBy {
		return errors.New("the server has another expiry than the one that was set")
	}
	return nil
}

// label names a user in a message.
func label(u core.User) string {
	return fmt.Sprintf("%q (ID %s)", core.SanitizeText(u.Name), core.SanitizeText(u.ID))
}

var userID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// plainID removes the differences between the ways to write one ID.
func plainID(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }
