package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

// Guest is a user with a marker, damaged or not, or one whose policy cannot be
// read and so may have one. All text is untrusted, see core.SanitizeText.
type Guest struct {
	ID   string
	Name string
	// Expires, Left, OnExpiry and CreatedBy are zero if Damaged or
	// Unreadable is set.
	Expires   time.Time
	Left      time.Duration // Zero or less if the time has run out.
	OnExpiry  core.ExpiryAction
	CreatedBy string

	// Overdue means the time ran out and what should happen then has not.
	Overdue  bool
	Disabled bool
	// Locked means that wrong passwords disabled the user before its time ran out.
	// It can be wrong in rare cases, see lockedOut.
	Locked bool
	// Damaged means the marker cannot be trusted. Such a user is never removed or
	// changed by jellyttl, so an admin must look at it.
	Damaged bool
	// Unreadable means the same for a policy that cannot be read.
	Unreadable bool
	// Administrator means someone made the user an admin, with the same result.
	Administrator bool

	Permissions  []policy.Line
	LastActivity time.Time
	// Sessions are the devices signed in now, with what they are playing.
	Sessions []core.Session
}

func (s *Service) guest(u core.User, sessions []core.Session) Guest {
	g := Guest{ID: u.ID, Name: u.Name, LastActivity: u.LastActivity, Permissions: policy.Describe(u.Policy)}
	var adminErr, disabledErr error
	g.Administrator, adminErr = u.Policy.IsAdministrator()
	g.Disabled, disabledErr = u.Policy.IsDisabled()
	lookup, markerErr := marker.Lookup(u.Policy)
	g.Unreadable = adminErr != nil || disabledErr != nil || markerErr != nil
	if !g.Unreadable {
		m, err := lookup.Managed()
		g.Damaged = err != nil
		if err == nil {
			now := s.clock.Now()
			g.Expires, g.OnExpiry, g.CreatedBy = m.Expires, m.Action, m.CreatedBy
			g.Left = m.Expires.Sub(now)
			g.Overdue = m.Expired(now) && (m.Action != core.ActionDisable || !g.Disabled)
			if isClosed(u.Policy) {
				g.Disabled = true
				shown := u.Policy
				shown.SetBool(core.FieldIsDisabled, true)
				g.Permissions = policy.Describe(shown)
			}
			g.Locked = g.Disabled && !m.Expired(now) && lockedOut(u.Policy)
		}
	}
	g.Sessions = sessionsOf(sessions, u.ID)
	return g
}

func sessionsOf(sessions []core.Session, userID string) []core.Session {
	var mine []core.Session
	for _, x := range sessions {
		if x.UserID != "" && plainID(x.UserID) == plainID(userID) {
			mine = append(mine, x)
		}
	}
	return mine
}

// isGuest is also true if the marker is damaged or the policy cannot be read.
func isGuest(u core.User) bool {
	lookup, err := marker.Lookup(u.Policy)
	return err != nil || lookup.State != core.MarkerNone
}

// List returns every guest: first those without a known expiry, then by expiry.
func (s *Service) List(ctx context.Context) ([]Guest, error) {
	users, err := s.client.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	sessions, err := s.client.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	var guests []Guest
	for _, u := range users {
		if isGuest(u) {
			guests = append(guests, s.guest(u, sessions))
		}
	}
	slices.SortFunc(guests, func(a, b Guest) int {
		return cmp.Or(a.Expires.Compare(b.Expires), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return guests, nil
}

// Show returns one guest, found by ID or name.
func (s *Service) Show(ctx context.Context, user string) (Guest, error) {
	u, err := s.find(ctx, user)
	if err != nil {
		return Guest{}, err
	}
	if !isGuest(u) {
		return Guest{}, fmt.Errorf("%s: %w", label(u), core.ErrNotManaged)
	}
	sessions, err := s.client.ListSessions(ctx)
	if err != nil {
		return Guest{}, err
	}
	return s.guest(u, sessions), nil
}
