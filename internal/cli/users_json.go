package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/policy"
)

type guestJSON struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	ExpiresAt     *time.Time        `json:"expires_at"` // Null if damaged or unreadable.
	SecondsLeft   *int64            `json:"seconds_left"`
	OnExpiry      core.ExpiryAction `json:"on_expiry"`
	CreatedBy     string            `json:"created_by"`
	Overdue       bool              `json:"overdue"`
	Disabled      bool              `json:"disabled"`
	Locked        bool              `json:"locked"` // By wrong passwords. Disabled is true too.
	Damaged       bool              `json:"damaged"`
	Unreadable    bool              `json:"unreadable"`
	Administrator bool              `json:"administrator"`
	Permissions   []lineJSON        `json:"permissions"`
	LastActivity  *time.Time        `json:"last_activity"`
	Sessions      []sessionJSON     `json:"sessions"`
}

type lineJSON struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type sessionJSON struct {
	ID           string     `json:"id"`
	Device       string     `json:"device"`
	Client       string     `json:"client"`
	LastActivity *time.Time `json:"last_activity"`
	NowPlaying   *string    `json:"now_playing"`
}

type createdJSON struct {
	DryRun   bool      `json:"dry_run"`
	Address  string    `json:"address"`
	Password string    `json:"password,omitempty"`
	User     guestJSON `json:"user"`
	Warnings []string  `json:"warnings"`
}

type extendedJSON struct {
	User          guestJSON  `json:"user"`
	Previous      *time.Time `json:"previous_expires_at"`
	Enabled       bool       `json:"enabled_again"`
	StillDisabled bool       `json:"still_disabled"`
	Warnings      []string   `json:"warnings"`
}

type unlockedJSON struct {
	User      guestJSON `json:"user"`
	WasLocked bool      `json:"was_locked"`
}

type signedOutJSON struct {
	User     guestJSON     `json:"user"`
	Sessions []sessionJSON `json:"ended_sessions"`
}

type revokedJSON struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Deleted  bool          `json:"deleted"`
	Sessions []sessionJSON `json:"ended_sessions"` // Null if unknown.
	Warnings []string      `json:"warnings"`
}

type libraryJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type presetJSON struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	MaxSessions int      `json:"max_sessions"`
}

type permissionJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type presetsJSON struct {
	Presets     []presetJSON     `json:"presets"`
	Permissions []permissionJSON `json:"permissions"`
}

func guestToJSON(g app.Guest) guestJSON {
	out := guestJSON{
		ID: g.ID, Name: g.Name, ExpiresAt: jsonTime(g.Expires), OnExpiry: g.OnExpiry, CreatedBy: g.CreatedBy,
		Overdue: g.Overdue, Disabled: g.Disabled, Locked: g.Locked, Damaged: g.Damaged, Unreadable: g.Unreadable, Administrator: g.Administrator,
		Permissions: []lineJSON{}, LastActivity: jsonTime(g.LastActivity), Sessions: sessionsToJSON(g.Sessions),
	}
	if !g.Expires.IsZero() {
		left := max(0, int64(g.Left/time.Second))
		out.SecondsLeft = &left
	}
	for _, p := range g.Permissions {
		out.Permissions = append(out.Permissions, lineJSON(p))
	}
	return out
}

func sessionsToJSON(sessions []core.Session) []sessionJSON {
	out := make([]sessionJSON, 0, len(sessions))
	for _, x := range sessions {
		s := sessionJSON{ID: x.ID, Device: x.DeviceName, Client: x.Client, LastActivity: jsonTime(x.LastActivity)}
		if x.NowPlaying != nil {
			s.NowPlaying = &x.NowPlaying.Name
		}
		out = append(out, s)
	}
	return out
}

func createdToJSON(c app.Created) createdJSON {
	return createdJSON{
		DryRun: c.DryRun, Address: c.Address, Password: c.Password.Reveal(),
		User: guestToJSON(c.Guest), Warnings: nonNil(c.Warnings),
	}
}

func presetsToJSON() presetsJSON {
	var out presetsJSON
	for _, p := range policy.Presets() {
		out.Presets = append(out.Presets, presetJSON(p))
	}
	for _, p := range policy.Permissions() {
		out.Permissions = append(out.Permissions, permissionJSON(p))
	}
	return out
}

// jsonTime returns nil, which prints as null, for the zero time.
func jsonTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// printJSON escapes everything that could act on a terminal. The values stay
// exact, unlike with SanitizeText.
func (u userCLI) printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, r := range string(data) {
		switch {
		case r == '\n' || unicode.IsPrint(r):
			b.WriteRune(r)
		case r > 0xffff:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, high, low)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return u.print(b.String() + "\n")
}
