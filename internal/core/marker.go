package core

import (
	"errors"
	"fmt"
	"time"
)

// ExpiryAction is what happens to a user when their time runs out.
type ExpiryAction string

// The possible actions. The values are stable and may be stored.
const (
	ActionDelete  ExpiryAction = "delete"
	ActionDisable ExpiryAction = "disable"
)

// ParseExpiryAction accepts exactly the values above.
func ParseExpiryAction(s string) (ExpiryAction, error) {
	switch a := ExpiryAction(s); a {
	case ActionDelete, ActionDisable:
		return a, nil
	}
	return "", fmt.Errorf("unknown action %q: use %q or %q", s, ActionDelete, ActionDisable)
}

// Marker is the note passerby leaves in a user's policy. It is the only thing
// that makes a user passerby's to disable or delete.
type Marker struct {
	Expires time.Time
	Action  ExpiryAction
	// CreatedBy says which admin made the user. It is information, not proof,
	// and is untrusted when read back.
	CreatedBy string
}

// Validate checks that the marker has an expiry time and a known action.
func (m Marker) Validate() error {
	if m.Expires.IsZero() {
		return errors.New("marker has no expiry time")
	}
	_, err := ParseExpiryAction(string(m.Action))
	return err
}

// Expired reports whether the time has come. The expiry instant itself counts.
// An invalid marker never expires, so a bug cannot turn into a deletion.
func (m Marker) Expired(now time.Time) bool {
	return m.Validate() == nil && !now.Before(m.Expires)
}

// MarkerState is the outcome of looking for a marker.
type MarkerState int

// The possible outcomes. The zero value is the one that permits nothing.
const (
	// MarkerNone means there is no marker: an ordinary user.
	MarkerNone MarkerState = iota
	// MarkerValid means there is exactly one marker and it can be trusted.
	MarkerValid
	// MarkerMalformed means there is something like a marker, but it is damaged,
	// duplicated or from an unknown version.
	MarkerMalformed
)

// String implements fmt.Stringer.
func (s MarkerState) String() string {
	switch s {
	case MarkerNone:
		return "none"
	case MarkerValid:
		return "valid"
	case MarkerMalformed:
		return "malformed"
	}
	return fmt.Sprintf("MarkerState(%d)", int(s))
}

// MarkerLookup is the result of looking for a marker on a user.
type MarkerLookup struct {
	State MarkerState
	// Marker is only meaningful when State is MarkerValid.
	Marker Marker
}

// Managed returns the marker if passerby may act on the user. Otherwise it
// returns ErrNotManaged, or ErrMalformedMarker, which also matches ErrNotManaged.
func (l MarkerLookup) Managed() (Marker, error) {
	switch l.State {
	case MarkerValid:
		if err := l.Marker.Validate(); err != nil {
			return Marker{}, fmt.Errorf("%w: %w", ErrMalformedMarker, err)
		}
		return l.Marker, nil
	case MarkerMalformed:
		return Marker{}, ErrMalformedMarker
	default:
		return Marker{}, ErrNotManaged
	}
}
