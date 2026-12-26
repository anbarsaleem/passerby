package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/jellyfin"
)

type stop int

const (
	stopBefore stop = iota // The request never arrives.
	stopAfter              // It is carried out, but the answer is lost.
)

// gate stands in front of the fake server and stops one request, by number.
type gate struct {
	*httptest.Server
	mu       sync.Mutex
	log      []string
	at       int
	how      stop
	reached  chan struct{}
	release  chan struct{}
	password string // Of the newest user.
}

func newGate(t *testing.T, target string) *gate {
	t.Helper()
	to, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	g := &gate{at: -1}
	proxy := httputil.NewSingleHostReverseProxy(to)
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		if r.URL.Path == "/Users/New" {
			var in struct{ Password string }
			_ = json.Unmarshal(body, &in)
			g.password = in.Password
		}
		stopped, how, reached, release := len(g.log) == g.at, g.how, g.reached, g.release
		g.log = append(g.log, r.Method+" "+r.URL.Path)
		g.mu.Unlock()
		if !stopped {
			proxy.ServeHTTP(w, r)
			return
		}
		if how == stopAfter {
			proxy.ServeHTTP(httptest.NewRecorder(), r.WithContext(context.WithoutCancel(r.Context())))
		}
		close(reached)
		<-release
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(g.Close)
	return g
}

// arm stops the request with this number, counted from now.
func (g *gate) arm(t *testing.T, at int, how stop) (reached <-chan struct{}, release func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.log, g.at, g.how = nil, at, how
	in, out := make(chan struct{}), make(chan struct{})
	g.reached, g.release = in, out
	release = sync.OnceFunc(func() { close(out) })
	t.Cleanup(release)
	return in, release
}

func (g *gate) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.log...)
}

func (g *gate) secret() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.password
}

// user asks the fake server directly.
func (d *driver) user(name string) (core.User, bool) {
	d.t.Helper()
	client, err := jellyfin.New(jellyfin.Options{
		BaseURL: d.fake.URL(), DeviceID: "check", Credential: core.Credential{Kind: core.CredentialAPIKey, Token: d.fake.AddAPIKey()},
	})
	if err != nil {
		d.t.Fatal(err)
	}
	users, err := client.ListUsers(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	for _, u := range users {
		if u.Name == name {
			return u, true
		}
	}
	return core.User{}, false
}

// hurry is until with a clock that runs, for pauses between tries. Set u.limit
// before if the interface is quitting.
func (d *driver) hurry(what string, done func() bool) {
	d.t.Helper()
	d.until(what, func() bool {
		if done() {
			return true
		}
		if d.u.jobs.running() != nil {
			d.clock.Advance(500 * time.Millisecond)
		}
		return false
	})
}
