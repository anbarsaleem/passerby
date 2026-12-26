package ttl

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const day = 24 * time.Hour

// Limits on how long a user may live.
const (
	Minimum = time.Minute
	// DefaultMaximum applies unless the caller passes another maximum.
	DefaultMaximum = 90 * day
	// Ceiling applies whatever maximum the caller passes.
	Ceiling = 5 * 365 * day
)

const (
	durationHelp = `use a duration such as 90m, 12h, 3d, 2w or 1d12h`
	untilHelp    = `use a date such as "2030-01-31", "2030-01-31 18:00" or "2030-01-31T18:00:00Z"`
)

var units = []struct {
	letter byte
	size   time.Duration
}{{'w', 7 * day}, {'d', day}, {'h', time.Hour}, {'m', time.Minute}}

// Parse reads a duration such as "1d12h". A day is always 24 hours. A maximum of
// zero or less means DefaultMaximum.
func Parse(s string, maximum time.Duration) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("the duration is empty: " + durationHelp)
	}
	var total time.Duration
	next := 0 // The largest unit that may still appear.
	for rest := s; rest != ""; {
		digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
		if digits == 0 {
			return 0, fmt.Errorf("invalid duration %q: %s", s, durationHelp)
		}
		if digits == len(rest) {
			return 0, fmt.Errorf("invalid duration %q: %s needs a unit: w, d, h or m", s, rest)
		}
		unit := -1
		for i, u := range units {
			if u.letter == rest[digits] {
				unit = i
			}
		}
		if unit < 0 {
			return 0, fmt.Errorf("invalid duration %q: the units are w, d, h and m, in whole numbers", s)
		}
		if unit < next {
			return 0, fmt.Errorf("invalid duration %q: use each unit once, largest first, as in 1w2d3h4m", s)
		}
		// Checking each part against the ceiling also keeps the sum from overflowing.
		n, err := strconv.ParseInt(rest[:digits], 10, 64)
		if err != nil || n > int64(Ceiling/units[unit].size) {
			return 0, tooLong(maximum)
		}
		total += time.Duration(n) * units[unit].size
		next = unit + 1
		rest = rest[digits+1:]
	}
	if err := check(total, maximum); err != nil {
		return 0, err
	}
	return total, nil
}

// ParseUntil reads a date and time in loc, a date, which means the end of that
// day in loc, or an RFC 3339 time. The result is in whole seconds, and as far
// from now as Parse would allow.
func ParseUntil(s string, now time.Time, loc *time.Location, maximum time.Duration) (time.Time, error) {
	t, err := parseTime(s, loc)
	if err != nil {
		return time.Time{}, err
	}
	if !t.After(now) {
		return time.Time{}, fmt.Errorf("%s is not in the future", t.Format("2006-01-02 15:04:05 -07:00"))
	}
	if err := check(t.Sub(now), maximum); err != nil {
		return time.Time{}, err
	}
	return t, nil
}

// ExpiresAt returns the time d from now in whole seconds, as a marker needs it.
func ExpiresAt(now time.Time, d time.Duration) time.Time {
	return now.Add(d).Truncate(time.Second)
}

func parseTime(s string, loc *time.Location) (time.Time, error) {
	const date, minute = "2006-01-02", "2006-01-02 15:04"
	switch len(s) {
	case len(date):
		if t, err := time.ParseInLocation(date, s, time.UTC); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, loc), nil
		}
	case len(minute):
		if t, err := time.ParseInLocation(minute, s, loc); err == nil {
			if t.Format(minute) != s {
				return time.Time{}, fmt.Errorf("%s does not exist in %s because the clocks change", s, loc)
			}
			return t, nil
		}
	default:
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Truncate(time.Second).In(loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q: %s", s, untilHelp)
}

func check(d, maximum time.Duration) error {
	if d < Minimum {
		return fmt.Errorf("the time is too short: the minimum is %s", Format(Minimum))
	}
	if d > effective(maximum) {
		return tooLong(maximum)
	}
	return nil
}

func effective(maximum time.Duration) time.Duration {
	if maximum <= 0 {
		return DefaultMaximum
	}
	return min(maximum, Ceiling)
}

func tooLong(maximum time.Duration) error {
	return fmt.Errorf("the time is too long: the maximum is %s", Format(effective(maximum)))
}

// Format shows a countdown in its two largest units, such as "2d 4h". Part of a
// second counts as a whole one, so only a time that has run out is "expired".
func Format(d time.Duration) string {
	if d <= 0 {
		return "expired"
	}
	seconds := int64(d / time.Second)
	if d%time.Second != 0 {
		seconds++
	}
	parts := []struct {
		n    int64
		unit string
	}{{seconds / 86400, "d"}, {seconds / 3600 % 24, "h"}, {seconds / 60 % 60, "m"}, {seconds % 60, "s"}}
	for i, p := range parts {
		if p.n == 0 {
			continue
		}
		out := fmt.Sprintf("%d%s", p.n, p.unit)
		if i+1 < len(parts) && parts[i+1].n > 0 {
			out += fmt.Sprintf(" %d%s", parts[i+1].n, parts[i+1].unit)
		}
		return out
	}
	return "expired"
}
