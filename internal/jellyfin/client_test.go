package jellyfin

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
)

const (
	testToken    = "tok+en/123"
	testPassword = "correct horse&battery"
	testUserID   = "0123456789abcdef0123456789abcdef"
	testPolicy   = `{"IsAdministrator":true,"IsDisabled":false,"Future":1.50}`
	testUser     = `{"Id":"` + testUserID + `","Name":"alex","HasPassword":true,
		"LastLoginDate":"2026-01-02T03:04:05.1234567Z","LastActivityDate":null,"Policy":` + testPolicy + `}`
	testSignIn = `{"User":` + testUser + `,"AccessToken":"new-token","ServerId":"srv"}`

	anonymousAuth = `MediaBrowser Client="passerby", Device="passerby", DeviceId="device+%22one%22", Version="1.0%2Btest"`
	tokenAuth     = anonymousAuth + `, Token="tok%2Ben%2F123"`
)

func options(base string) Options {
	return Options{
		BaseURL:    base,
		Credential: core.Credential{Kind: core.CredentialUserToken, Token: core.NewSecret(testToken)},
		DeviceID:   `device "one"`,
		Version:    "1.0+test",
	}
}

func newClient(t *testing.T, opts Options) *Client {
	t.Helper()
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.http.CloseIdleConnections)
	return c
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func answer(status int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func assertNoSecrets(t *testing.T, err error) {
	t.Helper()
	for _, secret := range []string{testToken, testPassword, "http://", "https://"} {
		for _, form := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
			if strings.Contains(err.Error(), form) {
				t.Errorf("error %q contains %q", err, form)
			}
		}
	}
}

// call is one client method and the request it should make.
type call struct {
	name, method, path, query, body string
	anonymous                       bool
	status                          int
	answer                          string
	run                             func(context.Context, *Client) (any, error)
	check                           func(*testing.T, any)
}

func none(err error) (any, error) { return nil, err }

func calls(t *testing.T) []call {
	policy, err := core.ParsePolicy([]byte(testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	password := core.NewSecret(testPassword)
	checkUser := func(t *testing.T, v any) {
		u, ok := v.(core.User)
		want := time.Date(2026, 1, 2, 3, 4, 5, 123456700, time.UTC)
		if !ok || u.ID != testUserID || u.Name != "alex" || !u.HasPassword || !u.LastLogin.Equal(want) || !u.LastActivity.IsZero() {
			t.Errorf("unexpected user %+v", v)
		}
		if got, err := u.Policy.JSON(); err != nil || !strings.Contains(string(got), `"Future":1.50`) {
			t.Errorf("policy = %s, %v", got, err)
		}
	}
	checkSignIn := func(t *testing.T, v any) {
		s, ok := v.(core.SignIn)
		if !ok || s.Token.Reveal() != "new-token" || s.ServerID != "srv" {
			t.Errorf("unexpected sign-in %+v", v)
		}
		checkUser(t, s.User)
	}
	isTrue := func(t *testing.T, v any) {
		if v != true {
			t.Errorf("got %v, want true", v)
		}
	}
	return []call{
		{
			name: "ServerInfo", method: "GET", path: "/System/Info/Public", anonymous: true, status: 200,
			answer: `{"Id":"srv","ServerName":"Home","Version":"12.4.0","StartupWizardCompleted":true}`,
			run:    func(ctx context.Context, c *Client) (any, error) { return c.ServerInfo(ctx) },
			check: func(t *testing.T, v any) {
				info, _ := v.(core.ServerInfo)
				if since := time.Since(info.Date); since < 0 || since > time.Minute {
					t.Errorf("the date is %v", info.Date)
				}
				info.Date = time.Time{}
				if info != (core.ServerInfo{ID: "srv", Name: "Home", Version: "12.4.0", StartupWizardCompleted: true}) {
					t.Errorf("got %+v", v)
				}
			},
		},
		{
			name: "SignInWithPassword", method: "POST", path: "/Users/AuthenticateByName", anonymous: true, status: 200,
			body: `{"Username":"alex","Pw":"correct horse\u0026battery"}`, answer: testSignIn, check: checkSignIn,
			run: func(ctx context.Context, c *Client) (any, error) { return c.SignInWithPassword(ctx, "alex", password) },
		},
		{
			name: "SignInWithQuickConnect", method: "POST", path: "/Users/AuthenticateWithQuickConnect", anonymous: true,
			status: 200, body: `{"Secret":"correct horse\u0026battery"}`, answer: testSignIn, check: checkSignIn,
			run: func(ctx context.Context, c *Client) (any, error) { return c.SignInWithQuickConnect(ctx, password) },
		},
		{
			name: "QuickConnectEnabled", method: "GET", path: "/QuickConnect/Enabled", anonymous: true, status: 200,
			answer: `true`, check: isTrue,
			run: func(ctx context.Context, c *Client) (any, error) { return c.QuickConnectEnabled(ctx) },
		},
		{
			name: "InitiateQuickConnect", method: "POST", path: "/QuickConnect/Initiate", anonymous: true, status: 200,
			answer: `{"Code":"123456","Secret":"abc"}`,
			run:    func(ctx context.Context, c *Client) (any, error) { return c.InitiateQuickConnect(ctx) },
			check: func(t *testing.T, v any) {
				if q, ok := v.(core.QuickConnect); !ok || q.Code != "123456" || q.Secret.Reveal() != "abc" {
					t.Errorf("got %+v", v)
				}
			},
		},
		{
			name: "QuickConnectApproved", method: "GET", path: "/QuickConnect/Connect", anonymous: true, status: 200,
			query: "secret=correct+horse%26battery", answer: `{"Authenticated":true}`, check: isTrue,
			run: func(ctx context.Context, c *Client) (any, error) { return c.QuickConnectApproved(ctx, password) },
		},
		{
			name: "MakeFirstUser", method: "GET", path: "/Startup/User", anonymous: true, status: 200, answer: `{"Name":"root"}`,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.MakeFirstUser(ctx)) },
		},
		{
			name: "NameFirstUser", method: "POST", path: "/Startup/User", anonymous: true, status: 204,
			body: `{"Name":"alex","Password":"correct horse\u0026battery"}`,
			run:  func(ctx context.Context, c *Client) (any, error) { return none(c.NameFirstUser(ctx, "alex", password)) },
		},
		{
			name: "FinishWizard", method: "POST", path: "/Startup/Complete", status: 204,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.FinishWizard(ctx)) },
		},
		{
			name: "ListAPIKeys", method: "GET", path: "/Auth/Keys", status: 200,
			answer: `{"Items":[{"AppName":"Sync","AccessToken":"k1"},{"AppName":"passerby","AccessToken":"k2"}]}`,
			run:    func(ctx context.Context, c *Client) (any, error) { return c.ListAPIKeys(ctx) },
			check: func(t *testing.T, v any) {
				if k, ok := v.([]APIKey); !ok || len(k) != 2 || k[0].App != "Sync" || k[1].App != "passerby" || k[1].Key.Reveal() != "k2" {
					t.Errorf("got %+v", v)
				}
			},
		},
		{
			name: "CreateAPIKey", method: "POST", path: "/Auth/Keys", query: "app=passerby", status: 204,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.CreateAPIKey(ctx, "passerby")) },
		},
		{
			name: "DeleteAPIKey", method: "DELETE", path: "/Auth/Keys/0123abcd", status: 204,
			run: func(ctx context.Context, c *Client) (any, error) {
				return none(c.DeleteAPIKey(ctx, core.NewSecret("0123abcd")))
			},
		},
		{
			name: "Logout", method: "POST", path: "/Sessions/Logout", status: 204,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.Logout(ctx)) },
		},
		{
			name: "ListUsers", method: "GET", path: "/Users", status: 200, answer: "[" + testUser + "]",
			run: func(ctx context.Context, c *Client) (any, error) { return c.ListUsers(ctx) },
			check: func(t *testing.T, v any) {
				users, ok := v.([]core.User)
				if !ok || len(users) != 1 {
					t.Fatalf("got %+v", v)
				}
				checkUser(t, users[0])
			},
		},
		{
			name: "GetUser", method: "GET", path: "/Users/" + testUserID, status: 200, answer: testUser, check: checkUser,
			run: func(ctx context.Context, c *Client) (any, error) { return c.GetUser(ctx, testUserID) },
		},
		{
			name: "CreateUser", method: "POST", path: "/Users/New", status: 200, answer: testUser, check: checkUser,
			body: `{"Name":"alex","Password":"correct horse\u0026battery"}`,
			run:  func(ctx context.Context, c *Client) (any, error) { return c.CreateUser(ctx, "alex", password) },
		},
		{
			name: "SetPolicy", method: "POST", path: "/Users/" + testUserID + "/Policy", status: 204,
			body: `{"Future":1.50,"IsAdministrator":true,"IsDisabled":false}`,
			run:  func(ctx context.Context, c *Client) (any, error) { return none(c.SetPolicy(ctx, testUserID, policy)) },
		},
		{
			name: "DeleteUser", method: "DELETE", path: "/Users/" + testUserID, status: 204,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.DeleteUser(ctx, testUserID)) },
		},
		{
			name: "ListSessions", method: "GET", path: "/Sessions", status: 200,
			answer: `[{"Id":"s1","UserId":"` + testUserID + `","UserName":"alex","DeviceId":"d","DeviceName":"TV",
				"Client":"Web","RemoteEndPoint":"192.0.2.7","LastActivityDate":"2026-01-02T03:04:05.0000000Z",
				"NowPlayingItem":{"Id":"i1","Name":"Film"}},
				{"Id":"s2","UserId":"00000000000000000000000000000000"}]`,
			run: func(ctx context.Context, c *Client) (any, error) { return c.ListSessions(ctx) },
			check: func(t *testing.T, v any) {
				s, ok := v.([]core.Session)
				if !ok || len(s) != 2 {
					t.Fatalf("got %+v", v)
				}
				if s[0].ID != "s1" || s[0].UserID != testUserID || s[0].UserName != "alex" || s[0].DeviceID != "d" ||
					s[0].DeviceName != "TV" || s[0].Client != "Web" || s[0].RemoteAddr != "192.0.2.7" ||
					s[0].LastActivity.IsZero() || s[0].NowPlaying == nil || *s[0].NowPlaying != (core.NowPlaying{ItemID: "i1", Name: "Film"}) {
					t.Errorf("got %+v", s[0])
				}
				if s[1].UserID != "" || s[1].NowPlaying != nil {
					t.Errorf("got %+v", s[1])
				}
			},
		},
		{
			name: "SendMessage", method: "POST", path: "/Sessions/s1/Message", status: 204,
			body: `{"Header":"Hi","Text":"Bye","TimeoutMs":5000}`,
			run: func(ctx context.Context, c *Client) (any, error) {
				return none(c.SendMessage(ctx, "s1", core.Message{Header: "Hi", Text: "Bye", Timeout: 5 * time.Second}))
			},
		},
		{
			name: "StopPlayback", method: "POST", path: "/Sessions/s1/Playing/Stop", status: 204,
			run: func(ctx context.Context, c *Client) (any, error) { return none(c.StopPlayback(ctx, "s1")) },
		},
		{
			name: "StopEncoding", method: "DELETE", path: "/Videos/ActiveEncodings", status: 204,
			query: "deviceId=a%26b%2F&playSessionId=p1",
			run:   func(ctx context.Context, c *Client) (any, error) { return none(c.StopEncoding(ctx, "a&b/", "p1")) },
		},
		{
			name: "ListLibraries", method: "GET", path: "/Library/MediaFolders", status: 200,
			answer: `{"Items":[{"Id":"l1","Name":"Films","CollectionType":"movies"},{"Id":"l2","Name":"Mixed"}]}`,
			run:    func(ctx context.Context, c *Client) (any, error) { return c.ListLibraries(ctx) },
			check: func(t *testing.T, v any) {
				l, ok := v.([]core.Library)
				if !ok || len(l) != 2 || l[0] != (core.Library{ID: "l1", Name: "Films", CollectionType: "movies"}) || l[1].ID != "l2" {
					t.Errorf("got %+v", v)
				}
			},
		},
	}
}

func TestRequests(t *testing.T) {
	for _, prefix := range []string{"", "/media/jelly%20fin"} {
		for _, tc := range calls(t) {
			t.Run(tc.name+prefix, func(t *testing.T) {
				requests := 0
				s := serve(t, func(w http.ResponseWriter, r *http.Request) {
					requests++
					body, _ := io.ReadAll(r.Body)
					if r.Method != tc.method || r.URL.EscapedPath() != prefix+tc.path || r.URL.RawQuery != tc.query {
						t.Errorf("got %s %s", r.Method, r.URL)
					}
					if string(body) != tc.body {
						t.Errorf("body = %s, want %s", body, tc.body)
					}
					if tc.body != "" && r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
					}
					want := tokenAuth
					if tc.anonymous {
						want = anonymousAuth
					}
					if got := r.Header.Get("Authorization"); got != want {
						t.Errorf("Authorization = %s, want %s", got, want)
					}
					for name := range r.Header {
						if strings.HasPrefix(name, "X-") {
							t.Errorf("unexpected header %s", name)
						}
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.answer)
				})
				got, err := tc.run(t.Context(), newClient(t, options(s.URL+prefix+"/")))
				if err != nil {
					t.Fatal(err)
				}
				if requests != 1 {
					t.Errorf("made %d requests", requests)
				}
				if tc.check != nil {
					tc.check(t, got)
				}
			})
		}
	}
}

func TestErrorMapping(t *testing.T) {
	echo := "no " + testToken + " " + url.QueryEscape(testToken) + "\x1b[31m\n"
	// The worst a server can do is to send back the secrets it was given.
	echoAll := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := echo
		if strings.Contains(string(body)+r.URL.Query().Get("secret"), "correct horse") {
			text += testPassword + " " + url.QueryEscape(testPassword)
		}
		answer(400, "text/plain", text)(w, r)
	}
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{"401", answer(401, "text/plain", echo), core.ErrUnauthorized},
		{"403", answer(403, "text/plain", echo), core.ErrForbidden},
		{"429", answer(429, "text/plain", echo), core.ErrUnavailable},
		{"500", answer(500, "text/plain", echo), core.ErrUnavailable},
		{"503", answer(503, "text/html", echo), core.ErrUnavailable},
		{"304", answer(304, "text/plain", ""), core.ErrUnavailable},
		{"HTML login page", answer(200, "text/html", "<html>"+echo), core.ErrUnavailable},
		{"null", answer(200, "application/json", "null"), core.ErrUnavailable},
		{"oversize", answer(200, "application/json", `"`+strings.Repeat("a", maxResponseSize)+`"`), core.ErrUnavailable},
		{"400", echoAll, nil},
		{"broken connection", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, core.ErrUnavailable},
		{"cut body", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "{")
		}, core.ErrUnavailable},
	}
	for _, tt := range tests {
		s := serve(t, tt.handler)
		c := newClient(t, options(s.URL))
		for _, tc := range calls(t) {
			t.Run(tt.name+"/"+tc.name, func(t *testing.T) {
				_, err := tc.run(t.Context(), c)
				if err == nil {
					t.Fatal("no error")
				}
				if tt.want != nil && !errors.Is(err, tt.want) {
					t.Errorf("got %v, want %v", err, tt.want)
				}
				assertNoSecrets(t, err)
				if strings.ContainsAny(err.Error(), "\x1b\n") {
					t.Errorf("unprintable text in %q", err)
				}
			})
		}
	}
}

func TestOversizeAnswer(t *testing.T) {
	s := serve(t, answer(200, "application/json", "[]"+strings.Repeat(" ", maxResponseSize)))
	_, err := newClient(t, options(s.URL)).ListUsers(t.Context())
	if !errors.Is(err, core.ErrUnavailable) || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
}

func TestBadRequestText(t *testing.T) {
	tests := []struct{ contentType, body, want string }{
		{"text/plain; charset=utf-8", "The name is taken.", ": The name is taken."},
		{"application/json", `"Name taken"`, ": Name taken"},
		{"application/problem+json", `{"title":"Invalid name"}`, ": Invalid name"},
		{"text/html", "<p>page</p>", "(HTTP status 400)"},
		{"text/plain", "bad to\u200bk+en/123 value", "(HTTP status 400)"},
		{"text/plain", "bad TOK+EN/123 value", "(HTTP status 400)"},
		{"text/plain", "bad tok%2ben%2f123 value", "(HTTP status 400)"},
		{"text/plain", strings.Repeat("x", maxErrorBody+1), "(HTTP status 400)"},
	}
	for _, tt := range tests {
		s := serve(t, answer(400, tt.contentType, tt.body))
		_, err := newClient(t, options(s.URL)).ListUsers(t.Context())
		if err == nil || !strings.HasSuffix(err.Error(), tt.want) {
			t.Errorf("got %v, want suffix %q", err, tt.want)
		}
	}
	s := serve(t, answer(400, "text/plain", strings.Repeat("x", maxErrorBody)))
	if _, err := newClient(t, options(s.URL)).ListUsers(t.Context()); err == nil || len(err.Error()) > 300 {
		t.Errorf("long text gave %v", err)
	}
}

func TestRedirects(t *testing.T) {
	var mu sync.Mutex
	reached := 0
	other := serve(t, func(http.ResponseWriter, *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		reached++
	})
	targets := map[string]string{
		"other port":   other.URL + "/secret-path",
		"other host":   strings.Replace(other.URL, "127.0.0.1", "localhost", 1),
		"other scheme": "https://127.0.0.1/",
		"echo":         "http://" + url.PathEscape(testPassword) + ".example.com/",
	}
	for name, target := range targets {
		for _, status := range []int{301, 302, 307, 308} {
			s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", target)
				w.WriteHeader(status)
			})
			c := newClient(t, options(s.URL))
			for _, tc := range calls(t) {
				_, err := tc.run(t.Context(), c)
				if !errors.Is(err, core.ErrUnavailable) {
					t.Fatalf("%s %d %s: got %v", name, status, tc.name, err)
				}
				assertNoSecrets(t, err)
				if strings.Contains(err.Error(), "secret-path") {
					t.Errorf("error shows the path: %v", err)
				}
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if reached != 0 {
		t.Errorf("the other server got %d requests", reached)
	}
}

func TestRedirectSameOrigin(t *testing.T) {
	methods := map[string]int{}
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		methods[r.Method]++
		if r.URL.Path == "/moved" {
			_, _ = io.WriteString(w, "[]")
			return
		}
		http.Redirect(w, r, "/moved", http.StatusFound)
	})
	c := newClient(t, options(s.URL))
	if _, err := c.ListUsers(t.Context()); err != nil {
		t.Errorf("read: %v", err)
	}
	if err := c.DeleteUser(t.Context(), testUserID); !errors.Is(err, core.ErrUnavailable) {
		t.Errorf("write: %v", err)
	}
	if methods["GET"] != 2 || methods["DELETE"] != 1 {
		t.Errorf("requests = %v", methods)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	s := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // Lets the server notice the client leaving.
		<-r.Context().Done()
	})
	opts := options(s.URL)
	opts.Timeout = 30 * time.Millisecond
	c := newClient(t, opts)
	for _, tc := range calls(t) {
		_, err := tc.run(t.Context(), c)
		if !errors.Is(err, core.ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: got %v", tc.name, err)
		}
		assertNoSecrets(t, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.ListUsers(ctx); !errors.Is(err, context.Canceled) || !errors.Is(err, core.ErrUnavailable) {
		t.Errorf("cancel: got %v", err)
	}
}

func TestConnectionFailures(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	untrusted := httptest.NewUnstartedServer(answer(200, "application/json", "[]"))
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0) // It reports the refused handshake.
	untrusted.StartTLS()
	defer untrusted.Close()
	for _, base := range []string{closed.URL, untrusted.URL} {
		_, err := newClient(t, options(base)).ListUsers(t.Context())
		if !errors.Is(err, core.ErrUnavailable) {
			t.Fatalf("got %v", err)
		}
		assertNoSecrets(t, err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(untrusted.Certificate())
	c := newClient(t, options(untrusted.URL))
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatal("unexpected transport")
	}
	transport.TLSClientConfig.RootCAs = pool
	if _, err := c.ListUsers(t.Context()); err != nil {
		t.Errorf("trusted certificate: %v", err)
	}
}

func TestIDsAreChecked(t *testing.T) {
	s := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("request to %s", r.URL) })
	c := newClient(t, options(s.URL))
	policy, err := core.ParsePolicy([]byte(testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, id := range []string{"", "-", ".", "..", "Me", "a/b", "a?b", "a%2fb", "a b", "a\n", strings.Repeat("a", 200)} {
		_, getErr := c.GetUser(ctx, id)
		if getErr == nil || c.DeleteUser(ctx, id) == nil || c.SetPolicy(ctx, id, policy) == nil {
			t.Errorf("user ID %q was accepted", id)
		}
	}
	for _, id := range []string{"", ".", "..", "a/b", "a?b", "a%2fb", "a b", "é", strings.Repeat("a", 200)} {
		if c.StopPlayback(ctx, id) == nil || c.SendMessage(ctx, id, core.Message{}) == nil {
			t.Errorf("session ID %q was accepted", id)
		}
		if err := c.DeleteAPIKey(ctx, core.NewSecret(id)); err == nil {
			t.Errorf("API key %q was accepted", id)
		}
	}
	if c.StopEncoding(ctx, "", "") == nil {
		t.Error("an empty device ID was accepted")
	}
	if c.SetPolicy(ctx, testUserID, core.Policy{}) == nil {
		t.Error("an empty policy was accepted")
	}
	if _, err := c.CreateUser(ctx, "alex", core.Secret{}); !errors.Is(err, core.ErrEmptyPassword) {
		t.Errorf("empty password: %v", err)
	}
	if _, err := c.CreateUser(ctx, "", core.NewSecret("x")); err == nil {
		t.Error("an empty name was accepted")
	}
	if _, err := c.QuickConnectApproved(ctx, core.Secret{}); err == nil {
		t.Error("an empty Quick Connect secret was accepted")
	}

	opts := options(s.URL)
	opts.Credential = core.Credential{}
	if _, err := newClient(t, opts).ListUsers(ctx); !errors.Is(err, core.ErrUnauthorized) {
		t.Errorf("no credential: %v", err)
	}
	opts.Credential = core.Credential{Kind: core.CredentialAPIKey, Token: core.NewSecret(testToken)}
	if newClient(t, opts).Logout(ctx) == nil {
		t.Error("an API key could log out")
	}
}

func TestUnusablePolicy(t *testing.T) {
	for _, policy := range []string{`null`, `[]`, `{"IsAdministrator":false,"isadministrator":true}`} {
		s := serve(t, answer(200, "application/json", `{"Id":"`+testUserID+`","Policy":`+policy+`}`))
		c := newClient(t, options(s.URL))
		if _, err := c.GetUser(t.Context(), testUserID); !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("%s: GetUser gave %v", policy, err)
		}
		user, err := c.CreateUser(t.Context(), "alex", core.NewSecret("x"))
		if !errors.Is(err, core.ErrPolicyField) || user.ID != testUserID {
			t.Errorf("%s: CreateUser gave %q, %v", policy, user.ID, err)
		}
	}
}

func TestGetUserRejectsAnotherUser(t *testing.T) {
	s := serve(t, answer(200, "application/json", testUser))
	c := newClient(t, options(s.URL))
	if _, err := c.GetUser(t.Context(), strings.Repeat("a", 32)); !errors.Is(err, core.ErrUnavailable) {
		t.Errorf("got %v", err)
	}
	if _, err := c.GetUser(t.Context(), "01234567-89AB-cdef-0123-456789abcdef"); err != nil {
		t.Errorf("same ID with dashes: %v", err)
	}
}

func TestVerifyAdmin(t *testing.T) {
	tests := []struct {
		name      string
		apiKey    bool
		meStatus  int
		policy    string
		providers int
		list      string // Of providers, if not a normal one.
		want      error
	}{
		{name: "admin", meStatus: 200, policy: testPolicy, providers: 200},
		{name: "API key", apiKey: true, providers: 200},
		{name: "API key, empty list", apiKey: true, providers: 200, list: `[]`, want: core.ErrUnavailable},
		{name: "API key, null list", apiKey: true, providers: 200, list: `null`, want: core.ErrUnavailable},
		{name: "API key, foreign list", apiKey: true, providers: 200, list: `[{"a":1},{"Id":""}]`, want: core.ErrUnavailable},
		{name: "invalid API key", apiKey: true, providers: 401, want: core.ErrUnauthorized},
		{name: "not admin", meStatus: 200, policy: `{"IsAdministrator":false,"IsDisabled":false}`, providers: 200, want: core.ErrNotAdmin},
		{name: "disabled", meStatus: 200, policy: `{"IsAdministrator":true,"IsDisabled":true}`, providers: 200, want: core.ErrNotAdmin},
		{name: "no admin field", meStatus: 200, policy: `{"IsDisabled":false}`, providers: 200, want: core.ErrPolicyField},
		{name: "no disabled field", meStatus: 200, policy: `{"IsAdministrator":true}`, providers: 200, want: core.ErrPolicyField},
		{name: "null admin field", meStatus: 200, policy: `{"IsAdministrator":null,"IsDisabled":false}`, providers: 200, want: core.ErrPolicyField},
		{name: "expired token", meStatus: 401, policy: testPolicy, providers: 200, want: core.ErrUnauthorized},
		{name: "refused by providers", meStatus: 200, policy: testPolicy, providers: 403, want: core.ErrNotAdmin},
		{name: "server error", meStatus: 200, policy: testPolicy, providers: 500, want: core.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/Users/Me":
					if tt.apiKey {
						t.Error("asked for the user of an API key")
					}
					w.WriteHeader(tt.meStatus)
					_, _ = io.WriteString(w, `{"Id":"`+testUserID+`","Name":"alex","Policy":`+tt.policy+`}`)
				case "/Auth/Providers":
					w.WriteHeader(tt.providers)
					_, _ = io.WriteString(w, cmp.Or(tt.list, `[{"Name":"Default","Id":"p1"}]`))
				default:
					t.Errorf("request to %s", r.URL.Path)
				}
			})
			opts := options(s.URL)
			want := core.Identity{UserID: testUserID, UserName: "alex"}
			if tt.apiKey {
				opts.Credential.Kind = core.CredentialAPIKey
				want = core.Identity{IsAPIKey: true}
			}
			got, err := newClient(t, opts).VerifyAdmin(t.Context())
			if tt.want != nil {
				if !errors.Is(err, tt.want) || got != (core.Identity{}) {
					t.Errorf("got %+v, %v, want %v", got, err, tt.want)
				}
				return
			}
			if err != nil || got != want {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

func TestWireTime(t *testing.T) {
	want := time.Date(2026, 1, 2, 3, 4, 5, 123456700, time.UTC)
	tests := map[string]time.Time{
		`{}`:                                   {},
		`{"T":null}`:                           {},
		`{"T":""}`:                             {},
		`{"T":"soon"}`:                         {},
		`{"T":5}`:                              {},
		`{"T":"0001-01-01T00:00:00.0000000Z"}`: {},
		`{"T":"2026-01-02T03:04:05.1234567Z"}`: want,
		`{"T":"2026-01-02T03:04:05.1234567"}`:  want,
		`{"T":"2026-01-02T05:04:05.1234567+02:00"}`: want,
	}
	for in, want := range tests {
		var out struct{ T wireTime }
		if err := json.Unmarshal([]byte(in), &out); err != nil || !out.T.Equal(want) {
			t.Errorf("%s: got %v, %v", in, out.T, err)
		}
	}
}

func TestConcurrentUse(t *testing.T) {
	s := serve(t, answer(200, "application/json", "["+testUser+"]"))
	c := newClient(t, options(s.URL))
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := c.ListUsers(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestNotFound(t *testing.T) {
	c := newClient(t, options(serve(t, http.NotFound).URL))
	for _, tc := range calls(t) {
		want := core.ErrNotFound
		if tc.name == "DeleteUser" {
			want = core.ErrUnavailable // The list that should confirm it is missing too.
		}
		if _, err := tc.run(t.Context(), c); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, want)
		}
	}
}

func TestDeleteUserConfirmsNotFound(t *testing.T) {
	other := strings.ReplaceAll(testUser, testUserID, strings.Repeat("a", 32))
	tests := []struct {
		name, list string
		status     int
		want, not  error
	}{
		{"gone", "[" + other + "]", 200, core.ErrNotFound, core.ErrUnavailable},
		{"still there", "[" + other + "," + testUser + "]", 200, core.ErrUnavailable, core.ErrNotFound},
		{"gone, another is unreadable", `[{"Id":"` + strings.Repeat("b", 32) + `","Policy":null}]`, 200, core.ErrNotFound, core.ErrUnavailable},
		{"still there, unreadable", `[{"Id":"` + testUserID + `","Policy":null}]`, 200, core.ErrUnavailable, core.ErrNotFound},
		{"list missing", "", 404, core.ErrUnavailable, core.ErrNotFound},
		{"list refused", "", 401, core.ErrUnavailable, core.ErrNotFound},
		{"list is a page", "<html>", 200, core.ErrUnavailable, core.ErrNotFound},
	}
	for _, tt := range tests {
		s := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.list)
		})
		err := newClient(t, options(s.URL)).DeleteUser(t.Context(), "01234567-89AB-CDEF-0123-456789abcdef")
		if !errors.Is(err, tt.want) || errors.Is(err, tt.not) {
			t.Errorf("%s: got %v", tt.name, err)
		}
	}
}

func TestSensitiveRequestsShowNoServerText(t *testing.T) {
	secret := core.NewSecret(`pa&ss"w<rd`)
	run := map[string]func(*Client) error{
		"password sign-in": func(c *Client) error { _, err := c.SignInWithPassword(t.Context(), "alex", secret); return err },
		"quick sign-in":    func(c *Client) error { _, err := c.SignInWithQuickConnect(t.Context(), secret); return err },
		"approval":         func(c *Client) error { _, err := c.QuickConnectApproved(t.Context(), secret); return err },
		"create":           func(c *Client) error { _, err := c.CreateUser(t.Context(), "alex", secret); return err },
	}
	servers := map[string]*httptest.Server{
		"echo": serve(t, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			answer(400, "text/plain", "server text "+string(body)+r.URL.RawQuery)(w, r)
		}),
		"redirect": serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://servertext.example.com/")
			w.WriteHeader(302)
		}),
		"policy key": serve(t, answer(200, "application/json", `{"AccessToken":"a","ServerId":"b",
			"Id":"`+testUserID+`","Policy":{"server text":1,"server text":2},
			"User":{"Id":"`+testUserID+`","Policy":{"server text":1,"server text":2}}}`)),
	}
	for server, s := range servers {
		c := newClient(t, options(s.URL))
		for name, call := range run {
			err := call(c)
			if err == nil {
				t.Errorf("%s, %s: no error", server, name)
				continue
			}
			for _, bad := range []string{"server text", "servertext", `ss"w`, "u0026", "%26"} {
				if strings.Contains(err.Error(), bad) {
					t.Errorf("%s, %s: error %q contains server text", server, name, err)
				}
			}
			if server == "echo" && !strings.Contains(err.Error(), "HTTP status 400") {
				t.Errorf("%s: no status in %q", name, err)
			}
		}
	}
}

func TestCreateUserKeepsID(t *testing.T) {
	for _, body := range []string{
		`{"Id":"` + testUserID + `","Name":5,"Policy":` + testPolicy + `}`,
		`{"HasPassword":"yes","Policy":[],"Id":"` + testUserID + `"}`,
		`{"Id":"` + testUserID + `"}`,
	} {
		c := newClient(t, options(serve(t, answer(200, "application/json", body)).URL))
		user, err := c.CreateUser(t.Context(), "alex", core.NewSecret("x"))
		if err == nil || user.ID != testUserID || errors.Is(err, core.ErrOutcomeUnknown) {
			t.Errorf("%s: got %q, %v", body, user.ID, err)
		}
	}
}

func TestCreateUserOutcome(t *testing.T) {
	create := func(ctx context.Context, base string) error {
		opts := options(base)
		opts.Timeout = 200 * time.Millisecond
		_, err := newClient(t, opts).CreateUser(ctx, "alex", core.NewSecret("x"))
		return err
	}
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	unknown := map[string]http.HandlerFunc{
		"timeout":     hang,
		"dropped":     func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"500":         answer(500, "text/plain", ""),
		"502":         answer(502, "text/html", ""),
		"408":         answer(408, "text/plain", ""),
		"204":         answer(204, "", ""),
		"page":        answer(200, "text/html", "<html>"),
		"null":        answer(200, "application/json", "null"),
		"no ID":       answer(200, "application/json", `{"Name":"alex"}`),
		"unusable ID": answer(200, "application/json", `{"Id":"../x"}`),
		"cut off":     answer(200, "application/json", `{"Id":"`+testUserID+`",`),
		"oversize":    answer(200, "application/json", strings.Repeat(" ", maxResponseSize+1)),
		"redirect":    func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/x", http.StatusFound) },
	}
	for name, h := range unknown {
		err := create(t.Context(), serve(t, h).URL)
		if !errors.Is(err, core.ErrOutcomeUnknown) || !errors.Is(err, core.ErrUnavailable) {
			t.Errorf("%s: got %v", name, err)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		hang(w, r)
	})
	if err := create(ctx, s.URL); !errors.Is(err, core.ErrOutcomeUnknown) || !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: got %v", err)
	}

	for status, want := range map[int]error{
		400: errRefused, 401: core.ErrUnauthorized, 403: core.ErrForbidden, 404: core.ErrNotFound, 429: core.ErrUnavailable,
	} {
		err := create(t.Context(), serve(t, answer(status, "text/plain", "")).URL)
		if !errors.Is(err, want) || errors.Is(err, core.ErrOutcomeUnknown) {
			t.Errorf("%d: got %v", status, err)
		}
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if err := create(t.Context(), closed.URL); !errors.Is(err, core.ErrUnavailable) || errors.Is(err, core.ErrOutcomeUnknown) {
		t.Errorf("connection refused: got %v", err)
	}
	if err := create(ctx, s.URL); !errors.Is(err, context.Canceled) || errors.Is(err, core.ErrOutcomeUnknown) {
		t.Errorf("cancelled before sending: got %v", err)
	}
}

func TestCreateUserOutcomeHTTP2(t *testing.T) {
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("used %s", r.Proto)
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "[]")
			return
		}
		<-r.Context().Done()
	}))
	s.EnableHTTP2 = true
	s.StartTLS()
	defer s.Close()
	opts := options(s.URL)
	opts.Timeout = 500 * time.Millisecond
	c := newClient(t, opts)
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatal("unexpected transport")
	}
	transport.TLSClientConfig.RootCAs = pool
	if _, err := c.ListUsers(t.Context()); err != nil { // Fills the connection pool.
		t.Fatal(err)
	}
	if _, err := c.CreateUser(t.Context(), "alex", core.NewSecret("x")); !errors.Is(err, core.ErrOutcomeUnknown) {
		t.Errorf("got %v", err)
	}
}

func TestListUsersKeepsAUserWithAnUnreadablePolicy(t *testing.T) {
	broken := strings.Repeat("b", 32)
	for _, policy := range []string{
		`null`, `[]`, `"text"`, `{}`, `{"IsAdministrator":false,"isadministrator":true,"IsDisabled":false,"BlockedTags":[]}`,
	} {
		list := `[{"Id":"` + broken + `","Name":"sam","Policy":` + policy + `},` + testUser + `]`
		s := serve(t, answer(200, "application/json", list))
		users, err := newClient(t, options(s.URL)).ListUsers(t.Context())
		if err != nil || len(users) != 2 || users[0].ID != broken || users[0].Name != "sam" || users[1].ID != testUserID {
			t.Errorf("%s: got %+v, %v", policy, users, err)
			continue
		}
		p := users[0].Policy
		if _, err := p.IsAdministrator(); !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("%s: IsAdministrator gave %v", policy, err)
		}
		if _, err := p.IsDisabled(); !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("%s: IsDisabled gave %v", policy, err)
		}
		if _, err := marker.Lookup(p); !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("%s: the marker lookup gave %v", policy, err)
		}
	}
}

func TestListUsersFailsOnAnInvalidID(t *testing.T) {
	for _, entry := range []string{`null`, `{"Policy":{}}`, `{"Id":"../` + testToken + `","Policy":null}`} {
		s := serve(t, answer(200, "application/json", `[`+testUser+`,`+entry+`]`))
		users, err := newClient(t, options(s.URL)).ListUsers(t.Context())
		if !errors.Is(err, core.ErrUnavailable) || users != nil || strings.Contains(err.Error(), testToken) {
			t.Errorf("%s: got %+v, %v", entry, users, err)
		}
	}
}
