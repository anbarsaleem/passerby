//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// ownFields are the only policy fields that create may change.
var ownFields = []string{
	"IsAdministrator", "IsHidden", "IsDisabled", "BlockedTags", "EnableAllFolders", "EnabledFolders", "EnableAllChannels", "EnabledChannels",
	"EnableMediaPlayback", "EnableAudioPlaybackTranscoding", "EnableVideoPlaybackTranscoding", "EnablePlaybackRemuxing",
	"EnableContentDownloading", "EnableContentDeletion", "EnableContentDeletionFromFolders", "EnableSyncTranscoding",
	"EnableMediaConversion", "EnableLiveTvAccess", "EnableLiveTvManagement", "EnableRemoteAccess", "EnableRemoteControlOfOtherUsers",
	"EnableSharedDeviceControl", "EnablePublicSharing", "EnableCollectionManagement", "EnableSubtitleManagement",
	"EnableLyricManagement", "EnableUserPreferenceAccess", "LoginAttemptsBeforeLockout", "MaxActiveSessions",
	"RemoteClientBitrateLimit", "SyncPlayAccess",
}

func TestPolicySurvivesARoundTrip(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	x.wire.future = []byte(`{"Level":3,"Names":["a, b"]}`)
	fresh := s.newUser(t, "fresh", core.NewSecret("x"), false).Policy

	g := x.create("round trip")
	sent, stored := x.wire.lastPolicy(t), s.user(t, g.ID).Policy
	if !sameJSON(t, sent[futureField], x.wire.future) {
		t.Errorf("an unknown field was sent back as %s", sent[futureField])
	}
	delete(sent, futureField) // This server drops it.
	if !sameJSON(t, sent, stored) {
		t.Errorf("sent   %s\nstored %s", toJSON(t, sent), toJSON(t, stored))
	}
	for field, value := range fresh {
		if !slices.Contains(ownFields, field) && !sameJSON(t, value, stored[field]) {
			t.Errorf("create changed %s to %s", field, stored[field])
		}
	}

	// What an admin sets in the dashboard has to survive too.
	s.editPolicy(t, g.ID, object{
		"MaxParentalRating": 17, "BlockUnratedItems": []string{"Book"}, "RemoteClientBitrateLimit": 4_000_000,
		"AccessSchedules": []any{object{"DayOfWeek": "Everyday", "StartHour": 0, "EndHour": 24}},
	})
	before := s.user(t, g.ID).Policy
	x.run("extend", g.ID, "--ttl", "1h").succeeds(t)
	after := s.user(t, g.ID).Policy
	for field, value := range before {
		switch field {
		case "BlockedTags":
		case "AccessSchedules": // The server numbers them anew on every write.
			if a := string(after[field]); !strings.Contains(a, `"StartHour":0,"EndHour":24`) || strings.Count(a, "StartHour") != 1 {
				t.Errorf("schedules = %s", a)
			}
		default:
			if !sameJSON(t, value, after[field]) {
				t.Errorf("extend changed %s from %s to %s", field, value, after[field])
			}
		}
	}
}

func TestExtendListShowRevoke(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, token := x.signedInGuest("managed")
	idle := x.create("idle")
	stream := s.openHLS(t, token, g.ID)
	s.expect(t, token, http.MethodPost, "/Sessions/Playing", stream.play, http.StatusNoContent)

	var movie struct{ Name string }
	s.get(t, "/Items/"+s.Movie, &movie)
	var list []guestInfo
	x.json(&list, "list")
	for _, want := range []struct {
		id      string
		playing string
	}{{g.ID, movie.Name}, {idle.ID, ""}} {
		i := slices.IndexFunc(list, func(l guestInfo) bool { return l.ID == want.id })
		if i < 0 {
			t.Fatalf("%s is not in the list", want.id)
		}
		if got := playing(list[i]); got != want.playing {
			t.Errorf("%s plays %q, want %q", list[i].Name, got, want.playing)
		}
	}
	if slices.ContainsFunc(list, func(l guestInfo) bool { return l.Name == s.AdminName }) {
		t.Error("the list has an ordinary user")
	}
	if out := x.run("list").succeeds(t).out; !strings.Contains(out, movie.Name) || !strings.Contains(out, idle.ID) {
		t.Errorf("list = %s", out)
	}

	var shown guestInfo
	x.json(&shown, "show", "MANAGED")
	if shown.ID != g.ID || playing(shown) != movie.Name || !shown.ExpiresAt.Equal(*g.ExpiresAt) {
		t.Errorf("show = %+v", shown)
	}
	if out := x.run("show", g.ID).succeeds(t).out; !strings.Contains(out, "playing "+movie.Name) {
		t.Errorf("show = %s", out)
	}

	var extended struct{ User guestInfo }
	x.json(&extended, "extend", g.Name, "--ttl", "2h")
	if !extended.User.ExpiresAt.Equal(g.ExpiresAt.Add(2 * time.Hour)) {
		t.Errorf("extended from %s to %s", g.ExpiresAt, extended.User.ExpiresAt)
	}
	if status, _ := s.anonymous(t, http.MethodGet, stream.segments[0]); status != http.StatusOK || !s.alive(t, token) {
		t.Errorf("extending disturbed the guest: segment status %d", status)
	}
	x.wrongClock(10*time.Minute).run("extend", g.ID, "--ttl", "1h").fails(t, "clocks")
	x.wrongClock(-10*time.Minute).run("create", "wrong clock", "--ttl", "1h").fails(t, "clocks")
	x.run("revoke", s.AdminName, "--yes").fails(t, "administrator")
	x.run("extend", s.AdminName, "--ttl", "1h").fails(t, "administrator")

	var revoked struct {
		Deleted bool
		Ended   []object `json:"ended_sessions"`
	}
	x.json(&revoked, "revoke", g.Name, "--yes")
	if !revoked.Deleted || len(revoked.Ended) != 1 || revoked.Ended[0]["now_playing"] != movie.Name {
		t.Errorf("revoke = %+v", revoked)
	}
	s.hasNoAccess(t, g, token, stream)
	if s.exists(t, g.ID) || !s.exists(t, idle.ID) {
		t.Error("revoke deleted the wrong user, or none")
	}
	x.run("show", g.ID).fails(t, "not found")
}

func playing(g guestInfo) string {
	for _, x := range g.Sessions {
		if x.NowPlaying != nil {
			return *x.NowPlaying
		}
	}
	return ""
}

func TestCreateLeavesNothingBehind(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	x.create("taken")
	count := func() int {
		var users []account
		s.get(t, "/Users", &users)
		return len(users)
	}
	before := count()
	x.run("create", "TAKEN", "--ttl", "1h").fails(t, "taken")
	x.run("create", "dry", "--ttl", "1h", "--dry-run").succeeds(t)
	x.run("create", "a/b", "--ttl", "1h").fails(t, "")
	if after := count(); after != before {
		t.Errorf("%d users became %d", before, after)
	}
}
