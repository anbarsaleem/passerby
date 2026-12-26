package ttl

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"1m": time.Minute, "90m": 90 * time.Minute, "12h": 12 * time.Hour, "3d": 3 * day, "2w": 14 * day,
		"1d12h": 36 * time.Hour, "1w2d3h4m": 9*day + 3*time.Hour + 4*time.Minute, "90d": 90 * day, "0h5m": 5 * time.Minute,
	} {
		if got, err := Parse(s, 0); err != nil || got != want {
			t.Errorf("%q = %v, %v", s, got, err)
		}
	}
	for s, message := range map[string]string{
		"": "empty", "0m": "too short", "0d0h": "too short", "-1h": "such as", "+1h": "such as", " 1h": "such as",
		"1h ": "such as", "1h 5m": "such as", "1 h": "units are", "5": "needs a unit", "1d12": "needs a unit",
		"h": "such as", "30s": "units are", "3D": "units are", "1y": "units are", "1.5h": "units are", "1é": "units are",
		"1h1d": "largest first", "1h1h": "largest first", "٣d": "such as",
		"91d": "maximum is 90d", "90d1m": "maximum is 90d", "99999999999999999999w": "maximum", "9223372036854775807m": "maximum",
	} {
		if got, err := Parse(s, 0); err == nil || got != 0 || !strings.Contains(err.Error(), message) {
			t.Errorf("%q = %v, %v; want %q", s, got, err, message)
		}
	}
}

func TestMaximum(t *testing.T) {
	tests := []struct {
		s       string
		maximum time.Duration
		ok      bool
	}{
		{"2h", time.Hour, false}, {"1h", time.Hour, true}, {"365d", 365 * day, true},
		{"1825d", math.MaxInt64, true}, {"1825d1m", math.MaxInt64, false}, {"91d", -1, false},
	}
	for _, tc := range tests {
		if _, err := Parse(tc.s, tc.maximum); (err == nil) != tc.ok {
			t.Errorf("Parse(%q, %v): %v", tc.s, tc.maximum, err)
		}
	}
}

func TestParseUntil(t *testing.T) {
	zone := time.FixedZone("test", 2*3600)
	now := time.Date(2030, 1, 10, 12, 0, 0, 500, zone)
	for s, want := range map[string]time.Time{
		"2030-01-10":                time.Date(2030, 1, 10, 23, 59, 59, 0, zone),
		"2030-01-10 12:02":          time.Date(2030, 1, 10, 12, 2, 0, 0, zone),
		"2030-01-11T00:00:00Z":      time.Date(2030, 1, 11, 2, 0, 0, 0, zone),
		"2030-01-11T00:00:00.9Z":    time.Date(2030, 1, 11, 2, 0, 0, 0, zone),
		"2030-01-11T00:00:00-05:00": time.Date(2030, 1, 11, 7, 0, 0, 0, zone),
	} {
		if got, err := ParseUntil(s, now, zone, 0); err != nil || !got.Equal(want) {
			t.Errorf("%q = %v, %v", s, got, err)
		}
	}
	for s, message := range map[string]string{
		"": "use a date", "tomorrow": "use a date", "2030-02-30": "use a date", "2030-01-11 5:00": "use a date",
		" 2030-01-11": "use a date", "2030-01-11 25:00": "use a date", "2030-01-11T10:00": "use a date",
		"2030-01-09": "not in the future", "2030-01-10 12:00": "not in the future",
		"2030-01-10 12:01": "too short", "2031-01-01": "too long", "9999-12-31T00:00:00Z": "too long",
	} {
		if got, err := ParseUntil(s, now, zone, 0); err == nil || !got.IsZero() || !strings.Contains(err.Error(), message) {
			t.Errorf("%q = %v, %v; want %q", s, got, err, message)
		}
	}
	if _, err := ParseUntil("2031-01-01", now, zone, 365*day); err != nil {
		t.Errorf("raised maximum: %v", err)
	}
}

func TestParseUntilClockChange(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no time zone data")
	}
	now := time.Date(2030, 3, 30, 12, 0, 0, 0, loc)
	if _, err := ParseUntil("2030-03-31 02:30", now, loc, 0); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("err = %v", err)
	}
	got, err := ParseUntil("2030-03-31", now, loc, 0)
	if err != nil || got.Format(time.RFC3339) != "2030-03-31T23:59:59+02:00" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestExpiresAt(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 999, time.UTC)
	if got := ExpiresAt(now, time.Hour); got != time.Date(2030, 1, 1, 1, 0, 0, 0, time.UTC) {
		t.Errorf("got %v", got)
	}
}

func TestFormat(t *testing.T) {
	for d, want := range map[time.Duration]string{
		52 * time.Hour: "2d 4h", 185 * time.Minute: "3h 5m", 45 * time.Second: "45s", 0: "expired", -time.Hour: "expired",
		time.Nanosecond: "1s", time.Minute: "1m", 330 * time.Second: "5m 30s", day + 5*time.Minute: "1d", 90 * day: "90d",
		59*time.Second + 1: "1m", math.MinInt64: "expired", math.MaxInt64: "106751d 23h",
	} {
		if got := Format(d); got != want {
			t.Errorf("Format(%d) = %q, want %q", d, got, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"90m", "1d12h", "0m", "-1h", "99999999999999999999w", "1h1d", "é"} {
		f.Add(s, int64(0))
	}
	f.Add("1825d", int64(math.MaxInt64))
	f.Fuzz(func(t *testing.T, s string, maximum int64) {
		d, err := Parse(s, time.Duration(maximum))
		if err != nil {
			if d != 0 {
				t.Errorf("%v with an error", d)
			}
			return
		}
		if d < Minimum || d > Ceiling || d > effective(time.Duration(maximum)) || strings.Trim(s, "0123456789wdhm") != "" {
			t.Errorf("%q gave %v", s, d)
		}
	})
}

func FuzzParseUntil(f *testing.F) {
	for _, s := range []string{"2030-01-11", "2030-01-11 10:00", "2030-01-11T10:00:00Z", "9999-99-99", "0000-01-01"} {
		f.Add(s)
	}
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, s string) {
		got, err := ParseUntil(s, now, time.UTC, 0)
		if err != nil {
			return
		}
		if d := got.Sub(now); d < Minimum || d > DefaultMaximum || got.Nanosecond() != 0 {
			t.Errorf("%q gave %v", s, got)
		}
	})
}
