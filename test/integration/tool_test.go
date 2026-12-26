//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/cli"
	"github.com/anbarsaleem/passerby/internal/core"
)

// tool runs the real command line with its own settings. What it does is checked
// with separate requests, never with passerby's own client.
type tool struct {
	t     *testing.T
	s     *Server
	wire  *wire
	dir   string
	clock clock
	// serverAhead is added to the time that the server reports.
	serverAhead time.Duration
}

// clock is ahead of the real time by a fixed amount. Its timers run fast.
type clock struct{ ahead time.Duration }

func (c clock) Now() time.Time { return time.Now().Add(c.ahead) }

func (c clock) NewTimer(d time.Duration) core.Timer { return core.RealClock{}.NewTimer(d / 20) }

type outcome struct {
	code     int
	out, err string
}

// newTool gives a tool that has no server yet.
func newTool(t *testing.T, s *Server) *tool {
	t.Helper()
	return &tool{t: t, s: s, wire: newWire(t, s), dir: filepath.Join(t.TempDir(), "config")}
}

// signedInTool gives a tool that uses a new API key.
func signedInTool(t *testing.T, s *Server) *tool {
	t.Helper()
	x := newTool(t, s)
	x.runWith(input{text: s.newAPIKey(t).Reveal()}, x.add("--api-key-file", "-")...).succeeds(t)
	return x
}

// add returns the arguments that add the test server.
func (x *tool) add(more ...string) []string {
	return append([]string{"server", "add", "home", "--url", x.wire.url, "--allow-http"}, more...)
}

// ahead returns the same tool at a later time. The server seems to be there too.
func (x *tool) ahead(d time.Duration) *tool {
	later := x.wrongClock(d)
	later.serverAhead += d
	return later
}

// wrongClock returns the same tool with a clock that differs from the server's.
func (x *tool) wrongClock(d time.Duration) *tool {
	wrong := *x
	wrong.clock.ahead += d
	return &wrong
}

type input struct {
	text     string
	terminal bool
	// seen is called with everything printed to standard error so far.
	seen func(string)
	// ctx is the test's own if it is nil.
	ctx context.Context
}

func (x *tool) run(args ...string) outcome {
	x.t.Helper()
	return x.runWith(input{}, args...)
}

func (x *tool) runWith(in input, args ...string) outcome {
	x.t.Helper()
	var out bytes.Buffer
	errs := &watched{seen: in.seen}
	x.wire.setAhead(x.serverAhead)
	if in.ctx == nil {
		in.ctx = x.t.Context()
	}
	code := cli.Run(in.ctx, args, &cli.Deps{
		In: strings.NewReader(in.text), Out: &out, Err: errs, Clock: x.clock,
		Version: cli.VersionInfo{Version: "test"},
		Getenv: func(name string) string {
			if name == "PASSERBY_CONFIG_DIR" {
				return x.dir
			}
			return ""
		},
		IsTerminal: func(any) bool { return in.terminal },
	})
	o := outcome{code, out.String(), errs.String()}
	for _, secret := range append(x.wire.issued(), x.s.AdminToken, x.s.AdminPassword) {
		if strings.Contains(o.out+o.err, secret.Reveal()) {
			x.t.Errorf("%s printed a credential", args[0])
		}
	}
	return o
}

// json runs a command with --json and decodes what it prints.
func (x *tool) json(out any, args ...string) {
	x.t.Helper()
	o := x.run(append(args, "--json")...).succeeds(x.t)
	if err := json.Unmarshal([]byte(o.out), out); err != nil {
		x.t.Fatalf("%v: %v in %q", args, err, o.out)
	}
}

func (o outcome) succeeds(t *testing.T) outcome {
	t.Helper()
	if o.code != cli.ExitOK {
		t.Fatalf("exit code %d: %s", o.code, o.err)
	}
	return o
}

func (o outcome) fails(t *testing.T, want string) {
	t.Helper()
	if o.code == cli.ExitOK || !strings.Contains(o.err, want) {
		t.Fatalf("exit code %d, want a failure with %q: %s%s", o.code, want, o.out, o.err)
	}
}

type watched struct {
	bytes.Buffer
	seen func(string)
}

func (w *watched) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if w.seen != nil {
		w.seen(w.String())
	}
	return n, err
}

// guestInfo is a user as the tool prints it.
type guestInfo struct {
	ID          string
	Name        string
	ExpiresAt   *time.Time `json:"expires_at"`
	OnExpiry    string     `json:"on_expiry"`
	CreatedBy   string     `json:"created_by"`
	Overdue     bool
	Disabled    bool
	Permissions []struct{ Label, Value string }
	Sessions    []struct {
		Device     string
		NowPlaying *string `json:"now_playing"`
	}
}

type guest struct {
	guestInfo
	password core.Secret
}

// create makes a guest who lasts an hour unless the arguments say otherwise, and
// who is gone after the test.
func (x *tool) create(name string, args ...string) guest {
	x.t.Helper()
	if !slices.Contains(args, "--ttl") {
		args = append(args, "--ttl", "1h")
	}
	var made struct {
		User     guestInfo
		Password core.Secret
	}
	x.json(&made, append([]string{"create", name}, args...)...)
	x.s.deleteLater(x.t, made.User.ID)
	return guest{made.User, made.Password}
}

// signedInGuest is create followed by a sign-in.
func (x *tool) signedInGuest(name string, args ...string) (guest, core.Secret) {
	x.t.Helper()
	g := x.create(name, args...)
	return g, x.s.SignIn(x.t, g.Name, g.password)
}

// wire sits between the tool and the server and notes what passes.
type wire struct {
	url string

	mu       sync.Mutex
	tokens   []core.Secret
	policies []fields
	// future is added to every policy the tool reads, like a field of a newer server.
	future json.RawMessage
	ahead  time.Duration
}

type fields = map[string]json.RawMessage

const futureField = "FieldOfTheFuture"

func newWire(t *testing.T, s *Server) *wire {
	t.Helper()
	target, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{}
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{Proxy: nil, DisableCompression: true},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Del("Accept-Encoding") // To read the answers.
		},
		ModifyResponse: w.answer,
	}
	web := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/Policy") {
			body, err := io.ReadAll(r.Body)
			var sent fields
			if err != nil || json.Unmarshal(body, &sent) != nil {
				t.Error("the tool sent a policy that is not JSON")
			}
			w.mu.Lock()
			w.policies = append(w.policies, sent)
			w.mu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		proxy.ServeHTTP(rw, r)
	}))
	t.Cleanup(web.Close)
	w.url = web.URL
	return w
}

func (w *wire) setAhead(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ahead = d
}

func (w *wire) shiftDate(header http.Header) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if date, err := http.ParseTime(header.Get("Date")); err == nil && w.ahead != 0 {
		header.Set("Date", date.Add(w.ahead).UTC().Format(http.TimeFormat))
	}
}

func (w *wire) answer(resp *http.Response) error {
	w.shiftDate(resp.Header)
	path := resp.Request.URL.Path
	signIn := strings.HasPrefix(path, "/Users/AuthenticateBy") || strings.HasPrefix(path, "/Users/AuthenticateWith")
	if resp.StatusCode != http.StatusOK || !signIn && !strings.HasPrefix(path, "/Users/") {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	if signIn {
		var in struct{ AccessToken core.Secret }
		if err := json.Unmarshal(body, &in); err != nil {
			return err
		}
		w.tokens = append(w.tokens, in.AccessToken)
	} else if w.future != nil {
		var user, policy fields
		if json.Unmarshal(body, &user) == nil && json.Unmarshal(user["Policy"], &policy) == nil {
			policy[futureField] = w.future
			if user["Policy"], err = json.Marshal(policy); err != nil {
				return err
			}
			if body, err = json.Marshal(user); err != nil {
				return err
			}
			resp.Header.Del("Content-Length")
			resp.ContentLength = int64(len(body))
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// issued returns the tokens the tool got by signing in.
func (w *wire) issued() []core.Secret {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.tokens)
}

func (w *wire) lastToken(t *testing.T) core.Secret {
	t.Helper()
	tokens := w.issued()
	if len(tokens) == 0 {
		t.Fatal("the tool did not sign in")
	}
	return tokens[len(tokens)-1]
}

func (w *wire) lastPolicy(t *testing.T) fields {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.policies) == 0 {
		t.Fatal("the tool sent no policy")
	}
	return w.policies[len(w.policies)-1]
}
