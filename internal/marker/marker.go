package marker

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const prefix = "passerby"

var (
	pattern = regexp.MustCompile(`^passerby\.v1\.exp=([1-9][0-9]*)\.act=(delete|disable)\.by=([A-Za-z0-9-]{0,64})$`)
	creator = regexp.MustCompile(`^[A-Za-z0-9-]{0,64}$`)

	earliest = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	tooLate  = time.Date(2201, 1, 1, 0, 0, 0, 0, time.UTC)
)

// Lookup looks for a marker. An error means the policy could not be read.
func Lookup(p core.Policy) (core.MarkerLookup, error) {
	tags, err := p.BlockedTags()
	if err != nil {
		return core.MarkerLookup{}, err
	}
	var found []string
	for _, tag := range tags {
		if resembles(tag) {
			found = append(found, tag)
		}
	}
	if len(found) == 0 {
		return core.MarkerLookup{State: core.MarkerNone}, nil
	}
	if len(found) == 1 {
		if m, ok := decode(found[0]); ok {
			return core.MarkerLookup{State: core.MarkerValid, Marker: m}, nil
		}
	}
	return core.MarkerLookup{State: core.MarkerMalformed}, nil
}

// Set stores m in place of any earlier marker, damaged ones included. The expiry
// must be in whole seconds, so that what is read back equals what was stored.
func Set(p *core.Policy, m core.Marker) error {
	tag, err := encode(m)
	if err != nil {
		return err
	}
	tags, err := otherTags(*p)
	if err != nil {
		return err
	}
	return p.SetList(core.FieldBlockedTags, append(tags, tag))
}

// Remove takes out every marker, damaged ones included.
func Remove(p *core.Policy) error {
	tags, err := otherTags(*p)
	if err != nil {
		return err
	}
	return p.SetList(core.FieldBlockedTags, tags)
}

func otherTags(p core.Policy) ([]string, error) {
	tags, err := p.BlockedTags()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(tags, resembles), nil
}

// resembles is deliberately broad: a near miss must count as a damaged marker.
// The word alone does not, because it can be an ordinary tag of a film.
func resembles(tag string) bool {
	tag = strings.ToLower(tag)
	return strings.Contains(tag, prefix+".") || strings.Contains(tag, prefix) && strings.Contains(tag, "=") ||
		strings.Contains(tag, "v1.exp=") // What is left if someone types a comma, which splits the entry.
}

func encode(m core.Marker) (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	if m.Expires.Nanosecond() != 0 {
		return "", errors.New("marker expiry must be in whole seconds")
	}
	if !inRange(m.Expires) {
		return "", errors.New("marker expiry must be between the years 2020 and 2200")
	}
	if !creator.MatchString(m.CreatedBy) {
		return "", errors.New("marker creator must be at most 64 letters, digits and dashes")
	}
	return fmt.Sprintf("passerby.v1.exp=%d.act=%s.by=%s", m.Expires.Unix(), m.Action, m.CreatedBy), nil
}

func decode(tag string) (core.Marker, bool) {
	parts := pattern.FindStringSubmatch(tag)
	if parts == nil {
		return core.Marker{}, false
	}
	seconds, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return core.Marker{}, false
	}
	m := core.Marker{
		Expires:   time.Unix(seconds, 0).UTC(),
		Action:    core.ExpiryAction(parts[2]),
		CreatedBy: parts[3],
	}
	return m, inRange(m.Expires)
}

func inRange(t time.Time) bool { return !t.Before(earliest) && t.Before(tooLate) }
