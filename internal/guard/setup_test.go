package guard

import (
	"bufio"
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

var start = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

// env is a guard before a fake server. What the model takes for media is answered
// by the test, as the fake knows few of these routes; the fake answers the rest.
type env struct {
	t      testing.TB
	fake   *fakejellyfin.Server
	front  *httptest.Server // The fake server with media.
	toFake http.Handler
	guard  *Guard
	url    string
	clock  *fakeclock.Clock
	timers *timers
	log    *syncBuffer

	films, film, film2, hidden, channel string
	admin, sam, guest                   core.Secret
	guestID, samID, adminID             string
	key                                 core.Secret

	handling atomic.Int32 // Requests that the guard still works on.

	mu       sync.Mutex
	arrived  []*http.Request // Only what the guard passed on, not its checks.
	checks   []*http.Request
	handle   http.HandlerFunc // Replaces the answer if set.
	onChecks http.HandlerFunc // Also for checks.
}

type options struct {
	base    string // Such as /jellyfin.
	trusted string
	grants  Grants
}

func newEnv(t testing.TB, o options) *env {
	t.Helper()
	e := &env{t: t, fake: fakejellyfin.New(t), clock: fakeclock.New(start), log: &syncBuffer{}}
	e.timers = &timers{Clock: e.clock, due: make(map[*noted]time.Time)}
	e.films = e.fake.AddLibrary("Films", "movies")
	e.film, e.film2 = e.fake.AddItem(e.films, "Film"), e.fake.AddItem(e.films, "Film 2")
	e.hidden = e.fake.AddItem(e.fake.AddLibrary("Private", "movies"), "Secret film")
	e.channel = e.fake.AddChannel("News")
	e.adminID, e.samID = e.fake.AddUser("alex", "pw", true), e.fake.AddUser("sam", "pw", false)
	e.guestID = e.fake.AddUser("kim", "pw", false)
	e.fake.EditPolicy(e.guestID, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: start.Add(time.Hour), Action: core.ActionDelete}); err != nil {
			t.Error(err)
		}
		p.SetBool(core.FieldEnableAllFolders, false)
		p.SetBool(core.FieldEnableLiveTvAccess, false)
		p.SetBool(core.FieldEnableContentDownloading, false)
		if err := p.SetList(core.FieldEnabledFolders, []string{e.films}); err != nil {
			t.Error(err)
		}
	})
	e.admin, e.sam = e.fake.AddSession(e.adminID, "pc").Token, e.fake.AddSession(e.samID, "phone").Token
	e.guest, e.key = e.fake.AddSession(e.guestID, "tv").Token, e.fake.AddAPIKey()

	target, err := url.Parse(e.fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	toFake := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		p.Out.URL.Path = strings.TrimPrefix(p.In.URL.Path, o.base)
		p.Out.URL.RawPath = ""
	}, ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) }}
	e.toFake = toFake
	e.front = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check := r.Header.Get("User-Agent") == "jellyttl"
		e.mu.Lock()
		seen := r.Clone(t.Context())
		handle := e.handle
		if check {
			e.checks = append(e.checks, seen)
			handle = e.onChecks
		} else {
			e.arrived = append(e.arrived, seen)
		}
		e.mu.Unlock()
		if handle != nil {
			handle(w, r)
			return
		}
		if c := model(r.Method, r.RequestURI, strings.Trim(o.base, "/"), append(openContent, limitlessContent...)); c != nil && !check {
			_, _ = io.WriteString(w, "media")
			return
		}
		toFake.ServeHTTP(w, r)
	}))
	t.Cleanup(e.front.Close)

	trusted, err := ParseTrusted(o.trusted)
	if err != nil {
		t.Fatal(err)
	}
	e.guard, err = New(Options{
		Server: e.front.URL + o.base, Trusted: trusted, Grants: o.grants, Clock: e.timers, Log: slog.New(slog.NewTextHandler(e.log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(e.guard)
	server.Config = e.guard.newServer(t.Context())
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handling.Add(1)
		defer e.handling.Add(-1)
		e.guard.ServeHTTP(w, r)
	})
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections) // Close would wait for running answers.
	t.Cleanup(e.guard.transport.CloseIdleConnections)
	e.url = server.URL
	t.Cleanup(func() {
		for _, s := range []core.Secret{e.admin, e.sam, e.guest, e.key} {
			if strings.Contains(e.log.String(), s.Reveal()) {
				t.Error("a token was logged")
			}
		}
		if strings.Contains(e.log.String(), e.film) || strings.Contains(e.log.String(), "?") {
			t.Errorf("an address was logged: %s", e.log)
		}
	})
	return e
}

func bearer(token core.Secret) http.Header {
	if token.IsEmpty() {
		return http.Header{}
	}
	return http.Header{"Authorization": {`MediaBrowser Client="x", Device="a, b", Token="` + token.Reveal() + `"`}}
}

// send returns the status and the start of the body.
func (e *env) send(method, path string, header http.Header, body string) (int, string) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.url+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header = header.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	if body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, string(data)
}

func (e *env) want(status int, method, path string, token core.Secret) {
	e.t.Helper()
	if got, body := e.send(method, path, bearer(token), ""); got != status {
		e.t.Errorf("%s %s: status %d, want %d: %s", method, path, got, status, body)
	}
}

// raw sends bytes as they are and returns the statuses of all answers. The
// last request should ask to close the connection.
func (e *env) raw(request string) []int {
	e.t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(conn, request)
	var out []int
	for r := bufio.NewReader(conn); ; {
		resp, err := http.ReadResponse(r, nil) //nolint:bodyclose // The connection is closed.
		if err != nil {
			return out
		}
		out = append(out, resp.StatusCode)
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			return out
		}
	}
}

func (e *env) requests() (arrived, checks []*http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*http.Request(nil), e.arrived...), append([]*http.Request(nil), e.checks...)
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("this does not happen: %s", what)
		}
	}
}

func (e *env) forget() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.arrived, e.checks = nil, nil
}

func (e *env) answer(h, checks http.HandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handle, e.onChecks = h, checks
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// timers notes when the guard's timers are due.
type timers struct {
	*fakeclock.Clock
	mu  sync.Mutex
	due map[*noted]time.Time
}

type noted struct {
	core.Timer
	all *timers
}

func (c *timers) NewTimer(d time.Duration) core.Timer {
	t := &noted{c.Clock.NewTimer(d), c}
	t.note(d)
	return t
}

func (t *noted) Reset(d time.Duration) bool {
	active := t.Timer.Reset(d)
	t.note(d)
	return active
}

func (t *noted) note(d time.Duration) {
	t.all.mu.Lock()
	defer t.all.mu.Unlock()
	t.all.due[t] = t.all.Now().Add(d)
}

// within counts the timers that go off in the next time d.
func (c *timers) within(d time.Duration) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, due := range c.due {
		if now := c.Now(); due.After(now) && !due.After(now.Add(d)) {
			n++
		}
	}
	return n
}
