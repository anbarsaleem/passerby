package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

// TimeLimit says when a user expires. Exactly one of TTL and Until must be set.
type TimeLimit struct {
	// TTL is a duration as ttl.Parse reads it.
	TTL string
	// Until is a time as ttl.ParseUntil reads it.
	Until string
	// Maximum is the longest time from now that is allowed, written like TTL.
	// Empty means ttl.DefaultMaximum.
	Maximum string
	// Location is the zone Until is in. Nil means UTC.
	Location *time.Location
}

// ParseLimit reads text that is either a duration or an end time in loc.
func ParseLimit(text string, loc *time.Location) TimeLimit {
	if strings.ContainsAny(text, "-:") {
		return TimeLimit{Until: text, Location: loc}
	}
	return TimeLimit{TTL: text, Location: loc}
}

// End is when a user would expire. current is the present end, or zero for a new
// user.
func (l TimeLimit) End(current, now time.Time) (time.Time, error) { return l.expiry(current, now) }

// expiry adds TTL to base, or to now if base has passed.
func (l TimeLimit) expiry(base, now time.Time) (time.Time, error) {
	at, err := l.parse(base, now)
	if err != nil {
		return time.Time{}, InputError{err}
	}
	return at.UTC(), nil
}

func (l TimeLimit) parse(base, now time.Time) (time.Time, error) {
	if (l.TTL == "") == (l.Until == "") {
		return time.Time{}, errors.New("give a time limit: either a duration or an end time")
	}
	var maximum time.Duration
	if l.Maximum != "" {
		var err error
		if maximum, err = ttl.Parse(l.Maximum, ttl.Ceiling); err != nil {
			return time.Time{}, fmt.Errorf("maximum: %w", err)
		}
	}
	loc := l.Location
	if loc == nil {
		loc = time.UTC
	}
	if l.Until != "" {
		return ttl.ParseUntil(l.Until, now, loc, maximum)
	}
	d, err := ttl.Parse(l.TTL, maximum)
	if err != nil {
		return time.Time{}, err
	}
	if !base.After(now) {
		return ttl.ExpiresAt(now, d), nil
	}
	// The maximum counts from now, not from the current expiry.
	return ttl.ParseUntil(ttl.ExpiresAt(base, d).UTC().Format(time.RFC3339), now, loc, maximum)
}
