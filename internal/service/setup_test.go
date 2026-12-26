package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
	"github.com/anbarsaleem/jellyttl/internal/testutil/frontdoor"
)

var start = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

// env is a service that works on a fake server through a door.
type env struct {
	t       *testing.T
	fake    *fakejellyfin.Server
	door    *frontdoor.Door
	clock   *fakeclock.Clock
	keyPath string
	log     *buffer
	health  string // Address of the health check, once started.
	webhook *Webhook
	// Replacements for the usual ones.
	listen      func(context.Context) (net.Listener, error)
	openWebhook func() (*Webhook, error)
	id          string // Expected server ID.
	guard       func(context.Context) error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, fake: fakejellyfin.New(t), clock: fakeclock.New(start), log: &buffer{}}
	e.door = frontdoor.New(t, e.clock, e.fake.URL())
	e.fake.AddUser("alex", "pw", true)
	e.keyPath = filepath.Join(t.TempDir(), "key")
	e.id = e.fake.Info().ID
	e.setKey(e.fake.AddAPIKey())
	return e
}

func (e *env) setKey(key core.Secret) {
	e.t.Helper()
	if err := os.WriteFile(e.keyPath, []byte(key.Reveal()), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) rename(from, to string) {
	e.t.Helper()
	if err := os.Rename(from, to); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) guest(name string, in time.Duration) string {
	id := e.fake.AddUser(name, "pw", false)
	e.fake.EditPolicy(id, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: start.Add(in), Action: core.ActionDelete}); err != nil {
			e.t.Error(err)
		}
	})
	return id
}

func (e *env) exists(id string) bool {
	_, ok := e.fake.User(id)
	return ok
}

func (e *env) link() *app.Link {
	e.t.Helper()
	source, err := app.DirectServer(e.door.URL(), e.keyPath, e.id, true)
	if err != nil {
		e.t.Fatal(err)
	}
	return app.NewLink(source, e.clock, "v1.2.3")
}

// start runs the service. wait returns what Run returned.
func (e *env) start() (cancel func(), wait func() error) {
	e.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	e.health = listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	opts := Options{
		Link: e.link(), Clock: e.clock, Log: slog.New(slog.NewTextHandler(e.log, nil)), Version: "v1.2.3",
		Listen: func(context.Context) (net.Listener, error) { return listener, nil }, OpenWebhook: e.openWebhook,
		Guard: e.guard,
	}
	if e.listen != nil {
		_ = listener.Close()
		opts.Listen = e.listen
	}
	if e.webhook != nil {
		opts.OpenWebhook = func() (*Webhook, error) { return e.webhook, nil }
	}
	go func() { done <- Run(ctx, opts) }()
	wait = sync.OnceValue(func() error {
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			return errors.New("Run did not return")
		}
	})
	e.t.Cleanup(func() {
		cancel()
		_ = wait()
	})
	return cancel, wait
}

// step moves the clock and returns when the service waits again.
func (e *env) step(d time.Duration) {
	e.t.Helper()
	e.clock.Advance(d)
	e.clock.WaitForTimers(e.t, 1)
}

func (e *env) status() (int, map[string]any) {
	e.t.Helper()
	resp, err := http.Get("http://" + e.health + "/healthz")
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, body
}

func (e *env) wantStatus(want int) {
	e.t.Helper()
	if code, body := e.status(); code != want {
		e.t.Errorf("at %v: health %d %v, want %d\n%s", e.clock.Now().Sub(start), code, body, want, e.log)
	}
}

// changes returns the paths of all requests that change something.
func changes(fake *fakejellyfin.Server) (paths []string) {
	for _, r := range fake.Requests() {
		if r.Method != http.MethodGet {
			paths = append(paths, r.Method+" "+r.Path)
		}
	}
	return paths
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

const hookSecret = "hook-secret-hunter2"

// chat is a chat service that records messages.
type chat struct {
	http   *httptest.Server
	mu     sync.Mutex
	texts  []string
	calls  int
	answer func(w http.ResponseWriter, r *http.Request) // Nil accepts.
}

func newChat(t *testing.T) (*chat, *Webhook) {
	t.Helper()
	c := &chat{}
	c.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]string
		if err := json.Unmarshal(data, &body); err != nil || body["content"] != body["text"] || r.Method != http.MethodPost {
			t.Errorf("%s with bad body %q", r.Method, data)
		}
		c.mu.Lock()
		c.calls++
		answer := c.answer
		if answer == nil {
			c.texts = append(c.texts, body["text"])
		}
		c.mu.Unlock()
		if answer != nil {
			answer(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(c.http.Close)
	hook, err := NewWebhook(core.NewSecret(c.http.URL + "/" + hookSecret))
	if err != nil {
		t.Fatal(err)
	}
	return c, hook
}

func (c *chat) setAnswer(f func(http.ResponseWriter, *http.Request)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = f
}

// take returns the messages since the last call.
func (c *chat) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	texts := c.texts
	c.texts = nil
	return texts
}

func (c *chat) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

func contains(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
}
