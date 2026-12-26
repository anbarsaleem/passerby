//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestGuestCanWatch(t *testing.T) {
	s := Start(t)
	g, token := signedInTool(t, s).signedInGuest("watcher")

	if names := s.itemNames(t, token, "/UserViews"); !slices.Contains(names, "Movies") || !slices.Contains(names, "Shows") {
		t.Errorf("libraries = %q", names)
	}
	if names := s.itemNames(t, token, "/Items?recursive=true&includeItemTypes=Movie,Episode"); len(names) != 2 {
		t.Errorf("items = %q", names)
	}
	s.expect(t, token, http.MethodGet, "/Items/"+s.Movie, nil, http.StatusOK)
	if status, image := s.fetch(t, token, "/Items/"+s.Movie+"/Images/Primary"); status != http.StatusOK || !bytes.HasPrefix(image, []byte("\xff\xd8")) {
		t.Errorf("image: status %d, %d bytes", status, len(image))
	}
	if status, file := s.fetch(t, token, "/Videos/"+s.Movie+"/stream?static=true"); status != http.StatusOK || !isMP4(file) {
		t.Errorf("direct play: status %d, %d bytes", status, len(file))
	}
	for _, own := range []string{"/UserFavoriteItems/", "/UserPlayedItems/"} {
		s.expect(t, token, http.MethodPost, own+s.Movie, nil, http.StatusOK)
	}
	stream := s.openHLS(t, token, g.ID)
	for i, segment := range stream.segments {
		if status, data := s.anonymous(t, http.MethodGet, segment); status != http.StatusOK || !isTransportStream(data) {
			t.Errorf("segment %d: status %d, %d bytes", i, status, len(data))
		}
	}
	s.expect(t, token, http.MethodPost, "/Sessions/Playing", stream.play, http.StatusNoContent)
	s.expect(t, token, http.MethodPost, "/Sessions/Playing/Stopped", stream.play, http.StatusNoContent)
}

func (s *Server) itemNames(t *testing.T, token core.Secret, path string) []string {
	t.Helper()
	var list struct{ Items []struct{ Name string } }
	if status := s.Call(t, token, http.MethodGet, path, nil, &list); status != http.StatusOK {
		t.Errorf("GET %s: status %d", path, status)
	}
	names := []string{}
	for _, i := range list.Items {
		names = append(names, i.Name)
	}
	return names
}

func TestGuestIsRefused(t *testing.T) {
	s := Start(t)
	g, token := signedInTool(t, s).signedInGuest("curious")
	var me, admin, movie object
	s.get(t, "/Users/"+g.ID, &me)
	s.get(t, "/Users/Me", &admin)
	s.get(t, "/Items/"+s.Movie, &movie)
	adminID := fmt.Sprint(admin["Id"])
	s.SignIn(t, s.AdminName, s.AdminPassword) // A restart forgets the earlier sessions.
	adminSession := s.oneSession(t, adminID).ID
	own := s.oneSession(t, g.ID).ID
	code := s.startQuickConnect(t).Code
	renamed := func(u object) object {
		u = cloneObject(u)
		u["Name"] = "renamed"
		return u
	}

	for _, r := range []struct {
		method, path string
		in           any
	}{
		// Media.
		{"GET", "/Items/" + s.Movie + "/Download", nil},
		{"DELETE", "/Items/" + s.Movie, nil},
		{"DELETE", "/Items?ids=" + s.Movie, nil},
		{"POST", "/Items/" + s.Movie, renamed(movie)},
		{"POST", "/Items/" + s.Movie + "/Refresh", nil},
		{"POST", "/Items/" + s.Movie + "/RemoteImages/Download?type=Primary&imageUrl=http://192.0.2.1/x.jpg", nil},
		{"POST", "/Items/RemoteSearch/Apply/" + s.Movie, object{}},
		{"POST", "/Videos/" + s.Movie + "/Subtitles", object{"Language": "en", "Format": "srt", "IsForced": false, "IsHearingImpaired": false, "Data": "MQ=="}},
		{"POST", "/Videos/MergeVersions?ids=" + s.Movie + "," + s.Episode, nil},
		{"POST", "/Collections?name=mine&ids=" + s.Movie, nil},
		{"POST", "/Library/Refresh", nil},
		{"GET", "/Library/MediaFolders", nil},
		{"GET", "/Library/VirtualFolders", nil},
		// Their own account.
		{"POST", "/Users?userId=" + g.ID, renamed(me)},
		{"POST", "/Users/Configuration?userId=" + g.ID, me["Configuration"]},
		{"POST", "/Users/Password?userId=" + g.ID, object{"CurrentPw": g.password.Reveal(), "NewPw": "changed"}},
		{"POST", "/Users/" + g.ID + "/Policy", admin["Policy"]},
		{"DELETE", "/Users/" + g.ID, nil},
		// Other accounts.
		{"POST", "/Users/New", object{"Name": "friend", "Password": "x"}},
		{"POST", "/Users?userId=" + adminID, renamed(admin)},
		{"POST", "/Users/Password?userId=" + adminID, object{"NewPw": "changed"}},
		{"DELETE", "/Users/" + adminID, nil},
		{"GET", "/Items?recursive=true&userId=" + adminID, nil},
		{"POST", "/UserPlayedItems/" + s.Movie + "?userId=" + adminID, nil},
		{"POST", "/QuickConnect/Authorize?code=" + code + "&userId=" + adminID, nil},
		// SyncPlay.
		{"GET", "/SyncPlay/List", nil},
		{"POST", "/SyncPlay/New", object{"GroupName": "x"}},
		// The server.
		{"GET", "/Auth/Keys", nil},
		{"POST", "/Auth/Keys?app=mine", nil},
		{"GET", "/Auth/Providers", nil},
		{"GET", "/ScheduledTasks", nil},
		{"GET", "/Devices", nil},
		{"GET", "/System/Logs", nil},
		{"GET", "/System/ActivityLog/Entries", nil},
		{"GET", "/Plugins", nil},
		{"GET", "/Environment/Drives", nil},
		{"POST", "/System/Configuration", object{}},
		{"POST", "/System/Shutdown", nil},
		{"GET", "/LiveTv/Info", nil},
	} {
		s.expect(t, token, r.method, r.path, r.in, http.StatusUnauthorized, http.StatusForbidden)
	}

	// Other people's sessions. Jellyfin 10.11 lets every user control them.
	refused := http.StatusForbidden
	if s.is1011() {
		refused = http.StatusNoContent
	}
	s.expect(t, token, "POST", "/Sessions/"+adminSession+"/Message", object{"Header": "x", "Text": "x"}, refused)
	s.expect(t, token, "POST", "/Sessions/"+adminSession+"/Playing/Stop", nil, refused)
	s.expect(t, token, "POST", "/Sessions/"+adminSession+"/System/GoHome", nil, refused)
	s.expect(t, token, "POST", "/Sessions/"+own+"/User/"+adminID, nil, refused)

	// Whatever the answers were, nothing may have changed.
	var after object
	s.get(t, "/Items/"+s.Movie, &after)
	if after["Name"] != movie["Name"] {
		t.Errorf("the movie is now called %v", after["Name"])
	}
	now := s.user(t, g.ID)
	if now.Name != g.Name || !sameJSON(t, now.Policy, me["Policy"]) || !s.alive(t, token) {
		t.Error("the guest changed their account")
	}
	var users []account
	s.get(t, "/Users", &users)
	if slices.ContainsFunc(users, func(u account) bool { return u.Name == "friend" || u.Name == "renamed" }) {
		t.Error("the guest made or renamed a user")
	}
	if status := s.tryPassword(t, g.Name, g.password); status != http.StatusOK {
		t.Errorf("the guest's password changed: status %d", status)
	}
	var list []session
	if status := s.Call(t, token, http.MethodGet, "/Sessions", nil, &list); status != http.StatusOK {
		t.Errorf("own sessions: status %d", status)
	}
	if len(list) == 0 || slices.ContainsFunc(list, func(x session) bool { return x.UserID != g.ID && x.UserID != noUser }) {
		t.Errorf("the guest sees the sessions of other users: %+v", list)
	}
}

// TestGuestCanStill records what Jellyfin leaves open to every user, whatever the
// policy says. A failure here is good news: move the line to TestGuestIsRefused.
// Restarting the server belongs here too, see TestRestartAndRemoteAccess.
func TestGuestCanStill(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, token := x.signedInGuest("explorer")

	for _, r := range []struct {
		what, method, path string
		in                 any
		want               int
	}{
		{"fetch the original file without the download permission", "GET", "/Items/" + s.Movie + "/File", nil, 200},
		{"read the server's settings", "GET", "/System/Configuration", nil, 200},
		{"report changed files, which starts a scan", "POST", "/Library/Media/Updated", object{"Updates": []any{}}, 204},
		{"store display settings", "POST", "/DisplayPreferences/usersettings?client=x", object{"CustomPrefs": object{}}, 204},
	} {
		if status := s.Call(t, token, r.method, r.path, r.in, nil); status != r.want {
			t.Errorf("no longer possible: %s: status %d, was %d", r.what, status, r.want)
		}
	}

	t.Run("read folder names of the server", func(t *testing.T) {
		if _, info := s.fetch(t, token, "/System/Info"); !strings.Contains(string(info), `"LogPath":"/`) {
			t.Error("no longer possible")
		}
		if _, item := s.fetch(t, token, "/Items/"+s.Movie+"/PlaybackInfo?userId="+g.ID); !strings.Contains(string(item), s.media+"/movies/") {
			t.Error("the path of a file is no longer shown")
		}
	})
	t.Run("read every user's permissions", func(t *testing.T) {
		var users []account
		s.Call(t, token, http.MethodGet, "/Users", nil, &users)
		if !slices.ContainsFunc(users, func(u account) bool { return u.Name == s.AdminName && len(u.Policy) > 0 }) {
			t.Error("no longer possible")
		}
	})
	t.Run("see the sessions of API keys, with their address", func(t *testing.T) {
		// A key gets a session once it controls another one, as the reaper does.
		message := object{"Header": "x", "Text": "x"}
		s.expect(t, s.newAPIKey(t), http.MethodPost, "/Sessions/"+s.oneSession(t, g.ID).ID+"/Message", message, http.StatusNoContent)
		var list []session
		s.Call(t, token, http.MethodGet, "/Sessions", nil, &list)
		i := slices.IndexFunc(list, func(x session) bool { return x.UserID == noUser && x.RemoteEndPoint != "" })
		if i < 0 {
			t.Fatal("no longer possible")
		}
		s.expect(t, token, http.MethodPost, "/Sessions/"+list[i].ID+"/Message", message, http.StatusNoContent)
	})
	t.Run("leave a public playlist behind", func(t *testing.T) {
		var list struct{ ID string }
		in := object{"Name": "left behind", "Ids": []string{s.Movie}, "MediaType": "Video", "UserId": g.ID, "IsPublic": true}
		if status := s.Call(t, token, http.MethodPost, "/Playlists", in, &list); status != http.StatusOK {
			t.Fatalf("no longer possible: status %d", status)
		}
		x.run("revoke", g.ID, "--yes").succeeds(t)
		if status, _ := s.fetch(t, s.AdminToken, "/Items/"+list.ID); status != http.StatusOK {
			t.Errorf("the playlist went away with its owner: status %d", status)
		}
		s.expect(t, s.AdminToken, http.MethodDelete, "/Items/"+list.ID, nil, http.StatusNoContent)
	})
}

func TestLibraryLimit(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	for how, library := range map[string]string{"by name": "movies", "by ID": s.Movies.ID} {
		t.Run(how, func(t *testing.T) {
			x := *x
			x.t = t
			g, token := x.signedInGuest("limited", "--library", library)
			names := s.itemNames(t, token, "/UserViews")
			// Not a library: everyone sees it while there is a public playlist, and a
			// deleted one, such as that of another test, can come back with a scan.
			names = slices.DeleteFunc(names, func(name string) bool { return name == "Playlists" })
			if !slices.Equal(names, []string{"Movies"}) {
				t.Errorf("libraries = %q", names)
			}
			if names := s.itemNames(t, token, "/Items?recursive=true&includeItemTypes=Movie,Series,Season,Episode"); len(names) != 1 {
				t.Errorf("items = %q", names)
			}
			if names := s.itemNames(t, token, "/Shows/NextUp"); len(names) != 0 {
				t.Errorf("next up = %q", names)
			}
			s.expect(t, token, http.MethodGet, "/Items/"+s.Movie, nil, http.StatusOK)
			item := "/Items/" + s.Episode
			for _, path := range []string{
				item, item + "/File", item + "/Download", item + "/PlaybackInfo?userId=" + g.ID, item + "/Images", item + "/Similar",
				"/Items?recursive=true&parentId=" + s.Shows.ID,
			} {
				s.expect(t, token, http.MethodGet, path, nil, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
			}
			// A gap: asking for an ID in the list gives its details, but not the file.
			if names := s.itemNames(t, token, "/Items?ids="+s.Episode); len(names) != 1 {
				t.Error("good news: a hidden item can no longer be read through the list")
			}
		})
	}
	x.run("create", "nobody", "--ttl", "1h", "--library", "Music").fails(t, "unknown library")
}

// rights are what --allow and --deny switch, with the fields that may differ. The
// remote permission is in TestRestartAndRemoteAccess.
var rights = map[string]struct {
	standard bool
	fields   []string
	works    func(*testing.T, *Server, core.Secret, guest) bool
}{
	"downloads": {false, []string{"EnableContentDownloading"}, func(t *testing.T, s *Server, token core.Secret, _ guest) bool {
		status, _ := s.fetch(t, token, "/Items/"+s.Movie+"/Download")
		return status == http.StatusOK
	}},
	"livetv": {false, []string{"EnableLiveTvAccess"}, func(t *testing.T, s *Server, token core.Secret, _ guest) bool {
		status, _ := s.fetch(t, token, "/LiveTv/Info")
		return status == http.StatusOK
	}},
	"syncplay": {false, []string{"SyncPlayAccess"}, func(t *testing.T, s *Server, token core.Secret, _ guest) bool {
		return s.Call(t, token, http.MethodPost, "/SyncPlay/New", object{"GroupName": "x"}, nil)/100 == 2
	}},
	"preferences": {false, []string{"EnableUserPreferenceAccess"}, func(t *testing.T, s *Server, token core.Secret, g guest) bool {
		var me object
		s.get(t, "/Users/"+g.ID, &me)
		return s.Call(t, token, http.MethodPost, "/Users/Configuration?userId="+g.ID, me["Configuration"], nil) == http.StatusNoContent
	}},
	"transcoding": {true, []string{"EnableAudioPlaybackTranscoding", "EnableVideoPlaybackTranscoding"}, canConvert},
	"remote":      {true, []string{"EnableRemoteAccess"}, nil},
}

// canConvert asks for a much smaller picture. The server never refuses, but sends
// the original picture to a user without the permission.
func canConvert(t *testing.T, s *Server, token core.Secret, g guest) bool {
	t.Helper()
	size := func(codec string) int {
		q := "?segmentContainer=ts&segmentLength=6&minSegments=1&audioCodec=copy&mediaSourceId=" + s.Movie +
			"&deviceId=" + g.ID + "&playSessionId=" + g.ID + codec + "&videoCodec=" + codec
		if codec != "copy" {
			q += "&videoBitrate=50000&width=160&height=90"
		}
		base := "/Videos/" + s.Movie + "/"
		_, list := s.fetch(t, token, base+"main.m3u8"+q)
		for line := range strings.Lines(string(list)) {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				status, data := s.fetch(t, token, base+line)
				if status != http.StatusOK || !isTransportStream(data) {
					t.Errorf("segment with codec %s: status %d", codec, status)
				}
				return len(data)
			}
		}
		t.Errorf("no segments with codec %s", codec)
		return 0
	}
	return size("h264") < size("copy")*3/4
}

func TestAllowAndDeny(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	var presets struct{ Permissions []struct{ Name string } }
	x.json(&presets, "presets")
	if len(presets.Permissions) != len(rights) {
		t.Errorf("there are %d permissions and tests for %d", len(presets.Permissions), len(rights))
	}
	standard := s.user(t, x.create("standard").ID).Policy

	check := func(t *testing.T, flag, name string) {
		x := *x
		x.t = t
		g, token := x.signedInGuest("with "+name, flag, name)
		for other, r := range rights {
			want := r.standard
			if other == name {
				want = flag == "--allow"
			}
			if r.works != nil && r.works(t, s, token, g) != want {
				t.Errorf("%s: want %v", other, want)
			}
		}
		for field, value := range s.user(t, g.ID).Policy {
			switch {
			case field == "BlockedTags": // Has the expiry.
			case slices.Contains(rights[name].fields, field):
				if same := sameJSON(t, value, standard[field]); same != (rights[name].standard == (flag == "--allow")) {
					t.Errorf("%s = %s", field, value)
				}
			case !sameJSON(t, value, standard[field]):
				t.Errorf("%s changed too: %s", field, value)
			}
		}
		if name == "livetv" {
			s.expect(t, token, http.MethodPost, "/LiveTv/Timers", object{}, http.StatusForbidden)
		}
		if name == "preferences" && flag == "--allow" {
			s.checkPreferences(t, g, token)
		}
	}
	for name, r := range rights {
		t.Run("allow "+name, func(t *testing.T) { check(t, "--allow", name) })
		if r.standard {
			t.Run("deny "+name, func(t *testing.T) { check(t, "--deny", name) })
		}
	}
}

// checkPreferences renames the guest, changes the password and tries for more.
func (s *Server) checkPreferences(t *testing.T, g guest, token core.Secret) {
	t.Helper()
	var me object
	s.get(t, "/Users/"+g.ID, &me)
	greedy, ok := me["Policy"].(object)
	if !ok {
		t.Fatal("no policy")
	}
	before := toJSON(t, greedy)
	greedy["IsAdministrator"], greedy["BlockedTags"], me["Name"] = true, []string{}, "New Name"
	s.expect(t, token, http.MethodPost, "/Users?userId="+g.ID, me, http.StatusNoContent)
	s.expect(t, token, http.MethodPost, "/Users/Password?userId="+g.ID,
		object{"CurrentPw": g.password.Reveal(), "NewPw": "changed"}, http.StatusNoContent)
	now := s.user(t, g.ID)
	if now.Name != "New Name" || !sameJSON(t, now.Policy, before) {
		t.Errorf("name %q, policy %s", now.Name, toJSON(t, now.Policy))
	}
	if status := s.tryPassword(t, "New Name", core.NewSecret("changed")); status != http.StatusOK {
		t.Errorf("the new password: status %d", status)
	}
}

func TestMaxSessions(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	for name, tc := range map[string]struct {
		args []string
		max  int
	}{"standard": {nil, 2}, "one": {[]string{"--max-sessions", "1"}, 1}} {
		t.Run(name, func(t *testing.T) {
			x := *x
			x.t = t
			g := x.create("many devices", tc.args...)
			var tokens []core.Secret
			for i := range tc.max {
				status, token := s.onDevice(t, fmt.Sprint(name, i), g.Name, g.password)
				if status != http.StatusOK {
					t.Fatalf("device %d: status %d", i+1, status)
				}
				tokens = append(tokens, token)
			}
			if status, _ := s.onDevice(t, "one more", g.Name, g.password); status != http.StatusForbidden {
				t.Errorf("one device too many: status %d", status)
			}
			// The server refuses this before it ends the earlier sign-in.
			if status, _ := s.onDevice(t, name+"0", g.Name, g.password); status != http.StatusForbidden {
				t.Errorf("the same device again: status %d", status)
			}
			s.expect(t, tokens[0], http.MethodPost, "/Sessions/Logout", nil, http.StatusNoContent)
			if status, _ := s.onDevice(t, "one more", g.Name, g.password); status != http.StatusOK {
				t.Errorf("after signing out elsewhere: status %d", status)
			}
		})
	}
}

func cloneObject(o object) object {
	out := make(object, len(o))
	for k, v := range o {
		out[k] = v
	}
	return out
}

// sameJSON ignores the order of keys and spaces.
func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(toJSON(t, a), &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(toJSON(t, b), &y); err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(toJSON(t, x), toJSON(t, y))
}
