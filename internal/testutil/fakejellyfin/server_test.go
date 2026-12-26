package fakejellyfin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const client = `MediaBrowser Client="test", Device="Sam%27s%20TV%2C+one", DeviceId="d1", Version="1"`

type fixture struct {
	*Server
	t          *testing.T
	admin, sam string // User ids.
	adminToken core.Secret
}

func setUp(t *testing.T) *fixture {
	f := &fixture{Server: New(t), t: t}
	f.admin = f.AddUser("alex", "admin-pw", true)
	f.sam = f.AddUser("sam", "sam-pw", false)
	f.adminToken = f.AddSession(f.admin, "admin").Token
	return f
}

type reply struct {
	status int
	body   []byte
}

func (r reply) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("%s: %v", r.body, err)
	}
}

func (f *fixture) try(header, method, path, body string) (reply, error) {
	req, err := http.NewRequestWithContext(f.t.Context(), method, f.URL()+path, strings.NewReader(body))
	if err != nil {
		return reply{}, err
	}
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, data}, err
}

// send makes a request with a token, which may be empty, and checks the status.
func (f *fixture) send(token core.Secret, method, path, body string, want int) reply {
	f.t.Helper()
	header := client
	if !token.IsEmpty() {
		header += `, Token="` + token.Reveal() + `"`
	}
	r, err := f.try(header, method, path, body)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	if r.status != want {
		f.t.Fatalf("%s %s: status %d, want %d", method, path, r.status, want)
	}
	return r
}

func (f *fixture) signIn(name, pw string, want int) core.Secret {
	f.t.Helper()
	r := f.send(core.Secret{}, "POST", "/Users/AuthenticateByName", fmt.Sprintf(`{"Username":%q,"Pw":%q}`, name, pw), want)
	var out struct{ AccessToken core.Secret }
	if want == http.StatusOK {
		r.decode(f.t, &out)
	}
	return out.AccessToken
}

func (f *fixture) policy(id string) core.Policy {
	f.t.Helper()
	var out struct{ Policy core.Policy }
	f.send(f.adminToken, "GET", "/Users/"+id, "", 200).decode(f.t, &out)
	return out.Policy
}

// change writes back the current policy with an edit.
func (f *fixture) change(id string, want int, edit func(*core.Policy)) {
	f.t.Helper()
	p := f.policy(id)
	edit(&p)
	data, err := p.JSON()
	if err != nil {
		f.t.Fatal(err)
	}
	f.send(f.adminToken, "POST", "/Users/"+id+"/Policy", string(data), want)
}

func disable(p *core.Policy) { p.SetBool(core.FieldIsDisabled, true) }

func TestAuthorizationHeader(t *testing.T) {
	f := setUp(t)
	token := f.adminToken.Reveal()
	encoded := fmt.Sprintf("%%%02x", token[0]) + token[1:]
	for header, want := range map[string]int{
		client + `, Token="` + token + `"`:                    200,
		`MediaBrowser Token="` + token + `"`:                  200,
		`MediaBrowser Token="` + encoded + `"`:                200,
		`MediaBrowser Device="a, b", Token="` + token + `"`:   200,
		`MediaBrowser Device="a, \"b", Token="` + token + `"`: 401,
		`mediabrowser Token="` + token + `"`:                  200,
		`MediaBrowser token="` + token + `"`:                  401,
		`Emby Token="` + token + `"`:                          401,
		`Bearer ` + token:                                     401,
		`MediaBrowser Token=` + token:                         200,
		`MediaBrowser Token="` + token:                        200,
		`MediaBrowser Token="` + token + ` "`:                 401,
		`MediaBrowser Token=""`:                               401,
		client:                                                401,
		"":                                                    401,
	} {
		r, err := f.try(header, "GET", "/Users/Me", "")
		if err != nil || r.status != want {
			t.Errorf("%s: %d, %v, want %d", strings.ReplaceAll(header, token, "TOKEN"), r.status, err, want)
		}
	}
	for query, want := range map[string]int{"ApiKey": 200, "api_key": 401} {
		if r, err := f.try("", "GET", "/Users/Me?"+query+"="+token, ""); err != nil || r.status != want {
			t.Errorf("%s: %d, %v", query, r.status, err)
		}
	}
}

func TestDate(t *testing.T) {
	for nanoseconds, want := range map[int]string{
		0: "2030-01-02T15:04:05.0000000Z", 120_000_000: "2030-01-02T15:04:05.12Z", 123_456_789: "2030-01-02T15:04:05.1234567Z",
	} {
		if got := date(time.Date(2030, 1, 2, 15, 4, 5, nanoseconds, time.UTC)); got != want {
			t.Errorf("%d: %s", nanoseconds, got)
		}
	}
}

func TestPasswordSignIn(t *testing.T) {
	f := setUp(t)
	f.signIn("sam", "wrong", 401)
	f.signIn("nobody", "", 401)
	first := f.signIn("SAM", "sam-pw", 200)

	i := slices.IndexFunc(f.Sessions(), func(x core.Session) bool { return x.UserID == f.sam })
	if i < 0 || f.Sessions()[i].DeviceName != "Sam's TV, one" {
		t.Errorf("the device name was not decoded: %+v", f.Sessions())
	}

	second := f.signIn("sam", "sam-pw", 200) // The same device.
	f.send(first, "GET", "/Users/Me", "", 401)
	f.send(second, "POST", "/Sessions/Logout", "", 204)
	f.send(second, "GET", "/Users/Me", "", 401)

	r, err := f.try(`MediaBrowser Client="test"`, "POST", "/Users/AuthenticateByName", `{"Username":"sam","Pw":"sam-pw"}`)
	if err != nil || r.status != 400 {
		t.Errorf("without device details: %d, %v", r.status, err)
	}
}

func TestQuickConnect(t *testing.T) {
	f := setUp(t)
	none := core.Secret{}
	if r := f.send(none, "GET", "/QuickConnect/Enabled", "", 200); string(r.body) != "true" {
		t.Errorf("Enabled = %s", r.body)
	}
	var q struct {
		Secret, Code  string
		Authenticated bool
	}
	f.send(none, "POST", "/QuickConnect/Initiate", "", 200).decode(t, &q)
	exchange := `{"Secret":"` + q.Secret + `"}`
	f.send(none, "POST", "/Users/AuthenticateWithQuickConnect", exchange, 404)
	if q.Authenticated {
		t.Error("approved too early")
	}
	f.ApproveQuickConnect(q.Code, f.sam)
	if len(f.Sessions()) != 2 {
		t.Error("the approval did not sign the device in")
	}
	f.send(none, "GET", "/QuickConnect/Connect?secret="+q.Secret, "", 200).decode(t, &q)
	if !q.Authenticated {
		t.Error("not approved")
	}
	var in struct {
		AccessToken core.Secret
		User        struct{ ID string }
	}
	f.send(none, "POST", "/Users/AuthenticateWithQuickConnect", exchange, 200).decode(t, &in)
	if in.User.ID != f.sam {
		t.Errorf("signed in as %q", in.User.ID)
	}
	f.send(in.AccessToken, "GET", "/Users/Me", "", 200)
	first := in.AccessToken
	f.change(f.sam, 204, disable)
	f.send(none, "POST", "/Users/AuthenticateWithQuickConnect", exchange, 200).decode(t, &in)
	if !in.AccessToken.Equal(first) {
		t.Error("a second exchange gave another token")
	}
	f.send(first, "GET", "/Users/Me", "", 401)

	f.send(none, "POST", "/QuickConnect/Initiate", "", 200).decode(t, &q)
	f.ExpireQuickConnect()
	f.send(none, "GET", "/QuickConnect/Connect?secret="+q.Secret, "", 404)
	f.SetQuickConnect(false)
	f.send(none, "POST", "/QuickConnect/Initiate", "", 401)
}

func TestWhoMayDoWhat(t *testing.T) {
	f := setUp(t)
	key, sam := f.AddAPIKey(), f.AddSession(f.sam, "tv").Token
	for _, tc := range []struct {
		method, path          string
		none, sam, admin, key int
	}{
		{"GET", "/System/Info/Public", 200, 200, 200, 200},
		{"GET", "/Users/Me", 401, 200, 200, 400},
		{"GET", "/Auth/Providers", 401, 403, 200, 200},
		{"GET", "/Library/MediaFolders", 401, 403, 200, 200},
		{"GET", "/Users", 401, 200, 200, 200},
		{"GET", "/Users/" + f.sam, 401, 200, 200, 200},
		{"GET", "/Users/" + newID(), 401, 404, 404, 404},
		{"GET", "/Users/" + strings.Repeat("0", 32), 401, 400, 400, 400},
		{"HEAD", "/Users", 405, 405, 405, 405},
		{"DELETE", "/Users/" + newID(), 401, 403, 404, 404},
		{"POST", "/Users/New", 401, 403, 415, 415},
		{"POST", "/Users/" + f.sam + "/Policy", 401, 403, 415, 415},
	} {
		f.send(core.Secret{}, tc.method, tc.path, "", tc.none)
		f.send(sam, tc.method, tc.path, "", tc.sam)
		f.send(f.adminToken, tc.method, tc.path, "", tc.admin)
		f.send(key, tc.method, tc.path, "", tc.key)
	}
}

func TestCreateUser(t *testing.T) {
	f := setUp(t)
	for _, name := range []string{"", " a", "a ", "a/b", "a,b", "a\tb", "SAM"} {
		f.send(f.adminToken, "POST", "/Users/New", fmt.Sprintf(`{"Name":%q,"Password":"x"}`, name), 400)
	}
	f.send(f.adminToken, "POST", "/Users/New", `{"Name":"Zoë-1 'a._@+","Password":"x"}`, 200)

	var u struct {
		ID          string
		HasPassword bool
	}
	f.send(f.adminToken, "POST", "/Users/New", `{"Name":"guest"}`, 200).decode(t, &u)
	if u.HasPassword {
		t.Error("an account made without a password must not have one")
	}
	f.signIn("guest", "", 200)

	p := f.policy(u.ID)
	for field, want := range map[core.BoolField]bool{
		core.FieldEnableAllFolders: true, core.FieldEnableContentDownloading: true, core.FieldIsAdministrator: false,
	} {
		if v, err := p.Bool(field); err != nil || v != want {
			t.Errorf("%s = %v, %v", field, v, err)
		}
	}
}

func TestPolicyIsReplaced(t *testing.T) {
	f := setUp(t)
	folder := newID()
	f.change(f.sam, 204, func(p *core.Policy) {
		p.SetBool(core.FieldEnableAllFolders, false)
		p.SetBool(core.FieldEnableContentDownloading, false)
		p.SetInt(core.FieldLoginAttemptsBeforeLockout, 0)
		p.SetInt("MaxParentalRating", 7)
		p.SetText("NoSuchField", "x")
		if err := p.SetList("BlockedMediaFolders", []string{folder}); err != nil {
			t.Error(err)
		}
		if err := p.SetList(core.FieldEnabledFolders, []string{strings.ToUpper(folder)}); err != nil {
			t.Error(err)
		}
	})
	p := f.policy(f.sam)
	if v, err := p.Int(core.FieldLoginAttemptsBeforeLockout); err != nil || v != 3 {
		t.Errorf("LoginAttemptsBeforeLockout = %v, %v", v, err)
	}
	if v, err := p.List(core.FieldEnabledFolders); err != nil || !slices.Equal(v, []string{folder}) {
		t.Errorf("EnabledFolders = %v, %v", v, err)
	}
	if !p.Has("MaxParentalRating") || p.Has("NoSuchField") {
		t.Error("the wrong fields were kept")
	}
	if v, err := p.List("BlockedMediaFolders"); err != nil || len(v) != 0 {
		t.Errorf("BlockedMediaFolders = %v, %v", v, err)
	}
	if v, err := p.Bool(core.FieldEnableLiveTvManagement); err != nil || v {
		t.Errorf("a new user's EnableLiveTvManagement = %v, %v", v, err)
	}

	// Fields that are left out go back to their open defaults.
	provider, err := p.Text(core.FieldAuthenticationProviderID)
	if err != nil {
		t.Fatal(err)
	}
	both := `{"AuthenticationProviderId":"` + provider + `","PasswordResetProviderId":"x"`
	f.send(f.adminToken, "POST", "/Users/"+f.sam+"/Policy", both+`,"BlockedTags":["a,b","c"]}`, 204)
	p = f.policy(f.sam)
	if v, err := p.Bool(core.FieldEnableAllFolders); err != nil || !v {
		t.Errorf("EnableAllFolders = %v, %v", v, err)
	}
	if v, err := p.Bool(core.FieldEnableLiveTvManagement); err != nil || !v {
		t.Errorf("EnableLiveTvManagement = %v, %v", v, err)
	}
	if v, err := p.BlockedTags(); err != nil || !slices.Equal(v, []string{"a", "b", "c"}) {
		t.Errorf("BlockedTags = %q, %v", v, err)
	}

	for _, bad := range []string{
		`{}`, `[]`, `{`,
		`{"AuthenticationProviderId":"x"}`,
		both + `,"IsDisabled":"yes"}`,
		both + `,"IsDisabled":null}`,
		both + `,"MaxActiveSessions":1.5}`,
		both + `,"BlockedTags":"a"}`,
		both + `,"BlockedTags":null}`,
		both + `,"SyncPlayAccess":"Some"}`,
		both + `,"EnabledFolders":["films"]}`,
	} {
		f.send(f.adminToken, "POST", "/Users/"+f.sam+"/Policy", bad, 400)
	}
}

func TestDisable(t *testing.T) {
	f := setUp(t)
	token := f.AddSession(f.sam, "tv").Token
	f.change(f.sam, 204, disable)
	f.send(token, "GET", "/Users/Me", "", 401)
	f.signIn("sam", "sam-pw", 403)
	f.change(f.sam, 204, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, false) })
	f.send(token, "GET", "/Users/Me", "", 401) // The old token stays revoked.
	token = f.signIn("sam", "sam-pw", 200)

	// Even a token that survived is refused.
	f.EditPolicy(f.sam, disable)
	f.send(token, "GET", "/Users/Me", "", 401)
}

func TestLockout(t *testing.T) {
	f := setUp(t)
	token := f.AddSession(f.sam, "tv").Token
	state := func(count int, disabled bool) {
		t.Helper()
		u, _ := f.User(f.sam)
		n, _ := u.Policy.Int(core.FieldInvalidLoginAttemptCount)
		if off, _ := u.Policy.IsDisabled(); n != count || off != disabled {
			t.Errorf("count %d, disabled %v; want %d, %v", n, off, count, disabled)
		}
	}
	f.EditPolicy(f.sam, func(p *core.Policy) { p.SetInt(core.FieldLoginAttemptsBeforeLockout, 3) })
	f.signIn("sam", "wrong", 401)
	f.signIn("sam", "wrong", 401)
	state(2, false)
	f.signIn("sam", "sam-pw", 200)
	state(0, false)
	for range 3 {
		f.signIn("sam", "wrong", 401)
	}
	state(4, true)
	f.send(token, "GET", "/Users/Me", "", 401)
	f.signIn("sam", "wrong", 403)
	state(4, true)
	f.change(f.sam, 204, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, false) })
	f.send(token, "GET", "/Users/Me", "", 200) // A lockout does not revoke tokens.
	f.signIn("sam", "wrong", 401)
	state(6, true)
}

func TestAdminsAreProtected(t *testing.T) {
	f := setUp(t)
	demote := func(p *core.Policy) { p.SetBool(core.FieldIsAdministrator, false) }
	f.change(f.admin, 403, disable)
	f.change(f.admin, 403, demote)
	f.send(f.adminToken, "DELETE", "/Users/"+f.admin, "", 400)
	f.send(f.adminToken, "GET", "/Users/Me", "", 401) // Refused, but signed out.
	f.adminToken = f.AddSession(f.admin, "admin").Token

	second := f.AddUser("robin", "pw", true)
	f.change(second, 403, disable)
	f.change(second, 204, demote)
	f.send(f.adminToken, "DELETE", "/Users/"+second, "", 204)

	f.RemoveUser(f.admin)
	f.send(f.AddAPIKey(), "DELETE", "/Users/"+f.sam, "", 500) // The last user.
}

func TestDelete(t *testing.T) {
	f := setUp(t)
	token := f.AddSession(f.sam, "tv").Token
	dashed := f.sam[:8] + "-" + f.sam[8:12] + "-" + f.sam[12:16] + "-" + f.sam[16:20] + "-" + f.sam[20:]
	f.send(f.adminToken, "DELETE", "/Users/"+dashed, "", 204)
	f.send(f.adminToken, "DELETE", "/Users/"+f.sam, "", 404)
	f.send(token, "GET", "/Users/Me", "", 401)
	if _, ok := f.User(f.sam); ok || len(f.Sessions()) != 1 {
		t.Errorf("something of the user is left: %+v", f.Sessions())
	}
}

func TestSessions(t *testing.T) {
	f := setUp(t)
	tv := f.AddSession(f.sam, "tv")
	f.AddSession("", "script")
	f.Play(tv.ID, f.AddItem(f.AddLibrary("Films", "movies"), "Film"))

	type sessionJSON struct {
		ID             string
		NowPlayingItem *struct{ Name string }
	}
	list := func(token core.Secret) (out []sessionJSON) {
		f.send(token, "GET", "/Sessions", "", 200).decode(t, &out)
		return out
	}
	if n := len(list(f.adminToken)); n != 3 {
		t.Errorf("the admin sees %d sessions", n)
	}
	own := list(tv.Token)
	if len(own) != 2 || own[0].NowPlayingItem == nil || own[0].NowPlayingItem.Name != "Film" {
		t.Errorf("sam sees %+v", own)
	}

	f.send(f.adminToken, "POST", "/Sessions/"+tv.ID+"/Message", `{"Header":"Hi","Text":"Bye","TimeoutMs":5000}`, 204)
	f.send(f.adminToken, "POST", "/Sessions/"+tv.ID+"/Message", `{"Header":"Hi"}`, 400)
	f.send(f.adminToken, "POST", "/Sessions/"+tv.ID+"/Playing/Stop", "", 204)
	f.send(f.adminToken, "POST", "/Sessions/nope/Playing/Stop", "", 404)
	if own = list(tv.Token); own[0].NowPlayingItem == nil {
		t.Error("only the player can stop")
	}
	f.send(tv.Token, "POST", "/Sessions/"+own[1].ID+"/Playing/Stop", "", 204) // An API key's.
	f.send(tv.Token, "POST", "/Sessions/"+f.Sessions()[0].ID+"/Playing/Stop", "", 403)
	f.send(f.adminToken, "DELETE", "/Videos/ActiveEncodings?deviceId="+tv.DeviceID+"&playSessionId=p", "", 204)
	f.send(f.adminToken, "DELETE", "/Videos/ActiveEncodings?deviceId="+tv.DeviceID, "", 400)
}

func TestMedia(t *testing.T) {
	f := setUp(t)
	films, shows := f.AddLibrary("Films", "movies"), f.AddLibrary("Shows", "")
	film, show := f.AddItem(films, "Film"), f.AddItem(shows, "Show")
	token := f.AddSession(f.sam, "tv").Token

	var folders struct{ Items []map[string]any }
	f.send(f.adminToken, "GET", "/Library/MediaFolders", "", 200).decode(t, &folders)
	if len(folders.Items) != 2 || folders.Items[0]["Id"] != films || folders.Items[0]["CollectionType"] != "movies" {
		t.Errorf("folders = %v", folders.Items)
	}

	f.send(token, "GET", "/Items/"+show+"/Download", "", 200)
	f.change(f.sam, 204, func(p *core.Policy) {
		p.SetBool(core.FieldEnableAllFolders, false)
		p.SetBool(core.FieldEnableContentDownloading, false)
		if err := p.SetList(core.FieldEnabledFolders, []string{films}); err != nil {
			t.Error(err)
		}
	})
	for path, want := range map[string]int{
		"/Items/" + film:               200,
		"/Items/" + film + "/File":     200, // Needs no download permission.
		"/Items/" + film + "/Download": 403,
		"/Items/" + show:               404,
		"/Items/" + show + "/File":     404,
	} {
		f.send(token, "GET", path, "", want)
		f.send(core.Secret{}, "GET", path, "", 401)
		byKey := 200
		if strings.Count(path, "/") == 2 {
			byKey = 400
		}
		f.send(f.AddAPIKey(), "GET", path, "", byKey)
	}
	// No sign-in and no library check at all.
	for _, file := range []string{"stream", "stream.mp4"} {
		if r, err := f.try("", "GET", "/Videos/"+show+"/"+file, ""); err != nil || r.status != 200 || len(r.body) == 0 {
			t.Errorf("%s: %d, %v", file, r.status, err)
		}
	}
	if r, err := f.try("", "GET", "/Videos/"+newID()+"/stream", ""); err != nil || r.status != 404 {
		t.Errorf("unknown item: %d, %v", r.status, err)
	}
}

func TestFail(t *testing.T) {
	f := setUp(t)
	f.Fail("DELETE", "/Users/*", 500)
	f.Fail("DELETE", "/Users/*", 503)
	f.send(f.adminToken, "GET", "/Users/"+f.sam, "", 200) // Another method.
	f.send(f.adminToken, "DELETE", "/Users/"+f.sam, "", 500)
	f.send(f.adminToken, "DELETE", "/Users/"+f.sam, "", 503)
	if _, ok := f.User(f.sam); !ok {
		t.Error("a failed request took effect")
	}
	f.send(f.adminToken, "DELETE", "/Users/"+f.sam, "", 204)
}

func TestDropAnswer(t *testing.T) {
	f := setUp(t)
	f.DropAnswer("DELETE", "/Users/*")
	header := `MediaBrowser Token="` + f.adminToken.Reveal() + `"`
	if r, err := f.try(header, "DELETE", "/Users/"+f.sam, ""); err == nil {
		t.Errorf("got an answer: %d", r.status)
	}
	if _, ok := f.User(f.sam); ok {
		t.Error("the request had no effect")
	}
}

func TestDelay(t *testing.T) {
	f := setUp(t)
	f.Delay("DELETE", "/Users/*", time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "DELETE", f.URL()+"/Users/"+f.sam, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", `MediaBrowser Token="`+f.adminToken.Reveal()+`"`)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Error("the request was not held back")
	}
	if _, ok := f.User(f.sam); !ok {
		t.Error("an abandoned request took effect")
	}

	f.Delay("GET", "/Users/*", time.Millisecond)
	f.send(f.adminToken, "GET", "/Users/"+f.sam, "", 200)
}

func TestBefore(t *testing.T) {
	f := setUp(t)
	f.Before("DELETE", "/Users/*", func() { f.RemoveUser(f.sam) })
	f.send(f.adminToken, "DELETE", "/Users/"+f.sam, "", 404)
}

func TestRequestLogHasNoSecrets(t *testing.T) {
	f := setUp(t)
	token := f.signIn("sam", "sam-pw", 200)
	f.send(core.Secret{}, "GET", "/Users/Me?x=1&ApiKey="+token.Reveal(), "", 200)
	f.send(core.Secret{}, "GET", "/QuickConnect/Connect?secret=quick-secret", "", 404)
	f.send(core.Secret{}, "POST", "/Users/AuthenticateWithQuickConnect", `{"secret":"quick-secret"}`, 404)
	f.send(f.adminToken, "POST", "/Users/New", `{"Name":"guest","Password":"guest-pw"}`, 200)
	f.send(f.adminToken, "POST", "/Users/New", `"guest-pw"`, 400)

	log := f.Requests()
	text := fmt.Sprintf("%+v", log)
	for _, secret := range []string{"sam-pw", "guest-pw", "quick-secret", token.Reveal(), f.adminToken.Reveal()} {
		if strings.Contains(text, secret) {
			t.Errorf("the log holds a secret: %s", text)
		}
	}
	if len(log) != 6 || log[0].Path != "/Users/AuthenticateByName" || !strings.Contains(log[0].Body, `"Username":"sam"`) ||
		log[1].Query.Get("x") != "1" || log[4].Method != "POST" {
		t.Errorf("log = %s", text)
	}
}

// recordingTB notes failures instead of failing.
type recordingTB struct {
	testing.TB
	failures int
	cleanup  func()
}

func (r *recordingTB) Errorf(string, ...any) { r.failures++ }
func (r *recordingTB) Cleanup(f func())      { r.cleanup = f }

func TestUnusedFaultFailsTheTest(t *testing.T) {
	tb := &recordingTB{TB: t}
	s := New(tb)
	s.Fail("GET", "/Usres", 500)
	tb.cleanup()
	if tb.failures != 1 {
		t.Errorf("%d failures, want 1", tb.failures)
	}
}
