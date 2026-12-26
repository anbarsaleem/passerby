//go:build integration

package integration

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// What the tests of this repository believe about Jellyfin. If one of these
// fails, internal/testutil/fakejellyfin has to change with it.

func TestSignInFacts(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("facts-password")
	u := s.newUser(t, "facts", password, false)

	_, first := s.onDevice(t, "sofa", u.Name, password)
	_, other := s.onDevice(t, "kitchen", u.Name, password)
	_, second := s.onDevice(t, "sofa", u.Name, password)
	if s.alive(t, first) || !s.alive(t, second) || !s.alive(t, other) {
		t.Error("a second sign-in on a device must end the first one there, and nothing else")
	}

	if status := s.tryPassword(t, u.Name, core.NewSecret("wrong")); status != http.StatusUnauthorized {
		t.Errorf("wrong password: status %d", status)
	}
	if status := s.tryPassword(t, "nobody at all", password); status != http.StatusUnauthorized {
		t.Errorf("no such user: status %d", status)
	}
	s.editPolicy(t, u.ID, object{"IsDisabled": true})
	s.dead(t, second, "a disabled user's token")
	for _, pw := range []core.Secret{password, core.NewSecret("wrong")} {
		if status := s.tryPassword(t, u.Name, pw); status != http.StatusForbidden {
			t.Errorf("sign-in of a disabled user: status %d", status)
		}
	}
	s.editPolicy(t, u.ID, object{"IsDisabled": false})
	s.dead(t, second, "the token of a user who is enabled again")

	oldScheme := http.StatusUnauthorized
	if s.is1011() {
		oldScheme = http.StatusOK
	}
	for name, tc := range map[string]struct {
		header string
		want   int
	}{
		"only a token":      {`MediaBrowser Token="TOKEN"`, 200},
		"no quotes":         {`MediaBrowser Token=TOKEN`, 200},
		"comma in a value":  {`MediaBrowser Device="a, b", Token="TOKEN"`, 200},
		"escaped quote":     {`MediaBrowser Device="a, \"b", Token="TOKEN"`, 401},
		"scheme in capital": {`MEDIABROWSER Token="TOKEN"`, 200},
		"other scheme":      {`Bearer TOKEN`, 401},
		"old scheme":        {`Emby Token="TOKEN"`, oldScheme},
		"key in lower case": {`MediaBrowser token="TOKEN"`, 401},
	} {
		header := strings.ReplaceAll(tc.header, "TOKEN", s.AdminToken.Reveal())
		if status, _ := s.withHeader(t, http.Header{"Authorization": {header}}, http.MethodGet, "/Users/Me", nil); status != tc.want {
			t.Errorf("%s: status %d, want %d", name, status, tc.want)
		}
	}
}

func TestQuickConnectFacts(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("facts-password")
	u := s.newUser(t, "quick", password, false)
	token := s.SignIn(t, u.Name, password)

	q := s.startQuickConnect(t)
	if status, _ := s.finishQuickConnect(t, q); status != http.StatusNotFound {
		t.Errorf("before the approval: status %d", status)
	}
	s.expect(t, token, http.MethodPost, "/QuickConnect/Authorize?code="+q.Code, nil, http.StatusOK)
	if n := len(s.sessions(t, u.ID)); n != 2 {
		t.Errorf("%d sessions, want 2: the approval already signs the new device in", n)
	}
	status, first := s.finishQuickConnect(t, q)
	if status != http.StatusOK || !s.alive(t, first) {
		t.Errorf("after the approval: status %d", status)
	}
	if status, again := s.finishQuickConnect(t, q); status != http.StatusOK || !again.Equal(first) {
		t.Errorf("a second exchange: status %d, want the same token", status)
	}
	s.expect(t, token, http.MethodDelete, "/Users/"+u.ID, nil, http.StatusForbidden)
	s.expect(t, s.AdminToken, http.MethodDelete, "/Users/"+u.ID, nil, http.StatusNoContent)
	if status, again := s.finishQuickConnect(t, q); status != http.StatusOK || !again.Equal(first) {
		t.Errorf("an exchange for a deleted user: status %d, want the same token", status)
	}
	s.dead(t, first, "a deleted user's token")
}

func TestPolicyFacts(t *testing.T) {
	s := Start(t)
	u := s.newUser(t, "policy", core.NewSecret("x"), false)
	path := "/Users/" + u.ID + "/Policy"
	required := func(more object) object {
		in := object{
			"AuthenticationProviderId": u.Policy["AuthenticationProviderId"], "PasswordResetProviderId": u.Policy["PasswordResetProviderId"],
		}
		for name, value := range more {
			in[name] = value
		}
		return in
	}

	s.editPolicy(t, u.ID, object{
		"EnableAllFolders": false, "EnableContentDownloading": false, "LoginAttemptsBeforeLockout": 0,
		"BlockedTags": []string{"a,b", "c"}, "BlockedMediaFolders": []string{s.Shows.ID}, "NoSuchField": 1,
	})
	now := s.user(t, u.ID).Policy
	for field, want := range map[string]string{
		"LoginAttemptsBeforeLockout": "3", "BlockedTags": `["a","b","c"]`, "BlockedMediaFolders": "[]", "BlockedChannels": "[]", "NoSuchField": "",
	} {
		if got := string(now[field]); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}

	// Fields that are left out go back to open values, one of them wider than a
	// new user has.
	s.expect(t, s.AdminToken, http.MethodPost, path, required(nil), http.StatusNoContent)
	now = s.user(t, u.ID).Policy
	for field, value := range u.Policy {
		want := string(value)
		if field == "EnableLiveTvManagement" {
			want = "true"
		}
		if string(now[field]) != want {
			t.Errorf("without %s: %s, want %s", field, now[field], want)
		}
	}

	for name, bad := range map[string]object{
		"empty": {}, "null": required(object{"IsDisabled": nil}), "text for a boolean": required(object{"IsDisabled": "yes"}),
		"fraction": required(object{"MaxActiveSessions": 1.5}), "null list": required(object{"BlockedTags": nil}),
		"no list": required(object{"BlockedTags": "a"}), "not an ID": required(object{"EnabledFolders": []string{"films"}}),
		"unknown access": required(object{"SyncPlayAccess": "Some"}),
	} {
		if status := s.Call(t, s.AdminToken, http.MethodPost, path, bad, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, status)
		}
	}
}

func TestLastAdminFacts(t *testing.T) {
	s := Start(t)
	token := s.SignIn(t, s.AdminName, s.AdminPassword)
	var admin account
	s.get(t, "/Users/Me", &admin)
	path := "/Users/" + admin.ID
	for _, field := range []string{"IsDisabled", "IsAdministrator"} {
		policy := s.user(t, admin.ID).Policy
		policy[field] = toJSON(t, field == "IsDisabled")
		s.expect(t, s.AdminToken, http.MethodPost, path+"/Policy", policy, http.StatusForbidden)
	}
	if !s.alive(t, token) {
		t.Error("a refused policy signed the admin out")
	}

	// The server refuses to delete the last admin, but signs them out first. The
	// other tests need a new token then. Without another user the status is 500.
	other := s.newUser(t, "bystander", core.NewSecret("x"), false)
	s.expect(t, s.AdminToken, http.MethodDelete, path, nil, http.StatusBadRequest)
	if s.alive(t, token) {
		t.Error("the refused deletion no longer signs the admin out")
	}
	s.AdminToken = s.SignIn(t, s.AdminName, s.AdminPassword)
	if !s.exists(t, admin.ID) || !s.exists(t, other.ID) {
		t.Error("a user is gone")
	}
}

func TestAPIKeyFacts(t *testing.T) {
	s := Start(t)
	key := s.newAPIKey(t)
	for path, want := range map[string]int{
		"/Users/Me": 400, "/Auth/Providers": 200, "/Users": 200, "/Library/MediaFolders": 200, "/Items/" + s.Movie + "/Download": 200,
		"/Items/" + s.Movie: 400, // It has to name a user.
	} {
		s.expect(t, key, http.MethodGet, path, nil, want)
	}
	s.expect(t, key, http.MethodPost, "/Sessions/Logout", nil, http.StatusNoContent)
	s.expect(t, key, http.MethodGet, "/Auth/Providers", nil, http.StatusOK) // The logout did nothing.
}

func TestSessionFacts(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("facts-password")
	u := s.newUser(t, "player", password, false)
	token := s.SignIn(t, u.Name, password)
	s.expect(t, token, http.MethodPost, "/Sessions/Playing", s.openHLS(t, token, u.ID).play, http.StatusNoContent)

	find := func() session {
		t.Helper()
		list := s.sessions(t, u.ID)
		if len(list) != 1 {
			t.Fatalf("%d sessions", len(list))
		}
		return list[0]
	}
	x := find()
	if x.NowPlayingItem == nil || x.NowPlayingItem.ID != s.Movie || x.NowPlayingItem.Name == "" || x.DeviceID == "" {
		t.Fatalf("session = %+v", x)
	}
	path := "/Sessions/" + x.ID
	s.expect(t, s.AdminToken, http.MethodPost, path+"/Message", object{"Header": "Hi", "Text": "Bye", "TimeoutMs": 5000}, http.StatusNoContent)
	s.expect(t, s.AdminToken, http.MethodPost, path+"/Message", object{"Header": "Hi"}, http.StatusBadRequest)
	s.expect(t, s.AdminToken, http.MethodPost, "/Sessions/nope/Playing/Stop", nil, http.StatusNotFound)
	// This only asks the player to stop.
	s.expect(t, s.AdminToken, http.MethodPost, path+"/Playing/Stop", nil, http.StatusNoContent)
	if find().NowPlayingItem == nil {
		t.Error("the server itself now stops the playback")
	}
	s.expect(t, token, http.MethodPost, "/Sessions/Playing/Stopped", object{"ItemId": s.Movie}, http.StatusNoContent)
	if find().NowPlayingItem != nil {
		t.Error("still playing after the player stopped")
	}
}

func TestStatusFacts(t *testing.T) {
	s := Start(t)
	u := s.newUser(t, "status", core.NewSecret("x"), false)
	const missing = "0123456789abcdef0123456789abcdef"
	zeros := strings.Repeat("0", 32)
	for _, r := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/Users/" + missing, 404}, {"DELETE", "/Users/" + missing, 404}, {"GET", "/Items/" + missing, 404},
		{"GET", "/Users/" + zeros, 400}, {"DELETE", "/Users/" + zeros, 400}, {"GET", "/Users/nope", 400},
		// The API has no HEAD. Streams do.
		{"HEAD", "/Users", 405}, {"HEAD", "/Users/Me", 405}, {"HEAD", "/Users/" + u.ID, 405}, {"HEAD", "/Sessions", 405},
		{"HEAD", "/System/Info/Public", 405}, {"HEAD", "/Auth/Providers", 405}, {"HEAD", "/Library/MediaFolders", 405},
		{"HEAD", "/QuickConnect/Enabled", 405}, {"HEAD", "/Items/" + s.Movie, 405}, {"HEAD", "/Items/" + s.Movie + "/File", 405},
		{"HEAD", "/Videos/" + s.Movie + "/stream?static=true", 200}, {"HEAD", "/health", 200},
	} {
		s.expect(t, s.AdminToken, r.method, r.path, nil, r.want)
	}
	for _, path := range []string{"/Users", "/Users/Me", "/Sessions", "/Auth/Providers", "/Items/" + s.Movie} {
		if status, _ := s.anonymous(t, http.MethodGet, path); status != http.StatusUnauthorized {
			t.Errorf("GET %s without a sign-in: status %d", path, status)
		}
	}
}

func TestDateFacts(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("facts-password")
	u := s.newUser(t, "dates", password, false)
	seen := func() (string, bool) {
		t.Helper()
		var user object
		s.get(t, "/Users/"+u.ID, &user)
		text, ok := user["LastLoginDate"].(string)
		return text, ok
	}
	if text, ok := seen(); ok {
		t.Errorf("before the first sign-in: %q, want no date", text)
	}
	token := s.SignIn(t, u.Name, password)
	pattern := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{1,7}Z$`)
	if text, _ := seen(); !pattern.MatchString(text) && !s.is1011() { // It has no date there.
		t.Errorf("LastLoginDate = %q", text)
	}
	// An hour after noon and a round second, whenever the test runs.
	var data struct{ LastPlayedDate string }
	s.Call(t, token, http.MethodPost, "/UserPlayedItems/"+s.Movie+"?datePlayed=2026-03-04T23:05:06Z", nil, &data)
	if data.LastPlayedDate != "2026-03-04T23:05:06.0000000Z" {
		t.Errorf("LastPlayedDate = %q", data.LastPlayedDate)
	}
}

// TestNewUserFacts: this is why create sets the policy right away.
func TestNewUserFacts(t *testing.T) {
	s := Start(t)
	policy := s.newUser(t, "open", core.NewSecret("x"), false).Policy
	for field, want := range map[string]string{
		"EnableAllFolders": "true", "EnableContentDownloading": "true", "EnableLiveTvAccess": "true", "EnableLiveTvManagement": "false",
		"IsAdministrator": "false", "IsHidden": "true", "MaxActiveSessions": "0", "LoginAttemptsBeforeLockout": "-1",
		"SyncPlayAccess": `"CreateAndJoinGroups"`, "MaxParentalRating": "",
	} {
		if got := string(policy[field]); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
	var made account
	if s.Call(t, s.AdminToken, http.MethodPost, "/Users/New", object{"Name": "no password"}, &made) == http.StatusOK {
		s.deleteLater(t, made.ID)
		if status := s.tryPassword(t, made.Name, core.Secret{}); status != http.StatusOK {
			t.Errorf("a user without a password: status %d", status)
		}
	}
	for _, name := range []string{"", " a", "a ", "a/b", "a,b", "OPEN"} {
		s.expect(t, s.AdminToken, http.MethodPost, "/Users/New", object{"Name": name, "Password": "x"}, http.StatusBadRequest)
	}
	var libraries struct{ Items []core.Library }
	s.get(t, "/Library/MediaFolders", &libraries)
	if !slices.ContainsFunc(libraries.Items, func(l core.Library) bool { return l.ID == s.Movies.ID && l.CollectionType == "movies" }) {
		t.Errorf("libraries = %+v", libraries.Items)
	}
}
