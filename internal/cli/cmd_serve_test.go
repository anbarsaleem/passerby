package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
	"github.com/anbarsaleem/jellyttl/internal/testutil/frontdoor"
)

// serveEnv runs commands with nothing but environment variables, as in a container.
type serveEnv struct {
	t     *testing.T
	fake  *fakejellyfin.Server
	door  *frontdoor.Door
	clock core.Clock
	env   map[string]string
	key   core.Secret
}

func newServeEnv(t *testing.T, clock core.Clock) *serveEnv {
	t.Helper()
	e := &serveEnv{t: t, fake: fakejellyfin.New(t), clock: clock}
	e.door = frontdoor.New(t, clock, e.fake.URL())
	e.fake.AddUser("alex", "pw", true)
	e.key = e.fake.AddAPIKey()
	e.env = map[string]string{
		"HOME": t.TempDir(), envURL: e.door.URL(), envKeyFile: e.file("key", e.key.Reveal()), envServerID: e.fake.Info().ID,
	}
	return e
}

func (e *serveEnv) file(name, content string) string {
	e.t.Helper()
	path := filepath.Join(e.t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *serveEnv) run(ctx context.Context, args ...string) (int, string, string) {
	e.t.Helper()
	out, errOut := &syncBuffer{}, &syncBuffer{}
	code := Run(ctx, args, &Deps{
		In: strings.NewReader(""), Out: out, Err: errOut, Clock: e.clock, Version: VersionInfo{Version: "v1.2.3"},
		Getenv: func(name string) string { return e.env[name] }, IsTerminal: func(any) bool { return false },
	})
	if text := out.String() + errOut.String(); strings.Contains(text, e.key.Reveal()) || strings.Contains(text, "hunter2") {
		e.t.Errorf("a secret was printed: %s", text)
	}
	return code, out.String(), errOut.String()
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

func TestServeFromTheEnvironment(t *testing.T) {
	e := newServeEnv(t, core.RealClock{})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.env[envHealthListen] = listener.Addr().String()
	_ = listener.Close()
	e.env[envWebhookFile] = e.file("hook", "https://chat.example.com/hunter2")
	guest := addGuest(t, e.fake, "sam", time.Now().Add(time.Second).Truncate(time.Second), core.ActionDelete)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		code     int
		out, err string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errOut := e.run(ctx, "serve", "--log-format", "json")
		done <- result{code, out, errOut}
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := e.fake.User(guest); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the guest is still there")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		code, _, errOut := e.run(t.Context(), "healthcheck")
		if code == ExitOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not healthy: %s", errOut)
		}
	}
	cancel()
	r := <-done
	if r.code != ExitOK || r.out != "" {
		t.Errorf("code %d, out %q", r.code, r.out)
	}
	for line := range strings.Lines(r.err) {
		if !json.Valid([]byte(line)) {
			t.Errorf("not JSON: %s", line)
		}
	}
	if code, _, _ := e.run(t.Context(), "healthcheck"); code != ExitFailure {
		t.Errorf("health check without a service: code %d", code)
	}
}

func TestServeConfigurationErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*serveEnv)
		args   string
		code   int
		want   string
	}{
		"nothing":         {func(e *serveEnv) { e.env = map[string]string{"HOME": e.env["HOME"]} }, "", 1, "or set JELLYTTL_URL and JELLYTTL_API_KEY_FILE"},
		"no home":         {func(e *serveEnv) { e.env = nil }, "", 1, "or set JELLYTTL_URL and JELLYTTL_API_KEY_FILE"},
		"no key file":     {func(e *serveEnv) { delete(e.env, envKeyFile) }, "", 1, "set both"},
		"key in the open": {func(e *serveEnv) { e.env["JELLYTTL_API_KEY"] = "hunter2" }, "", 1, "not supported"},
		"bad address":     {func(e *serveEnv) { e.env[envURL] = "https://alex:hunter2@jellyfin.example.com" }, "", 1, envURL + ": the address must not contain"},
		"plain HTTP":      {func(e *serveEnv) { e.env[envURL] = "http://jellyfin:8096" }, "", 1, "set JELLYTTL_ALLOW_HTTP=true"},
		"bad switch":      {func(e *serveEnv) { e.env[envAllowHTTP] = "maybe" }, "", 1, "must be true or false"},
		"wrong server":    {func(e *serveEnv) { e.env[envServerID] = "other" }, "", 1, "check JELLYTTL_URL and JELLYTTL_SERVER_ID"},
		"wrong key":       {func(e *serveEnv) { e.env[envKeyFile] = e.file("key", "hunter2") }, "", 1, "put a valid API key in the file"},
		"bad webhook":     {func(e *serveEnv) { e.env[envWebhookFile] = e.file("hook", "http://203.0.113.5/hunter2") }, "", 1, "must use https://"},
		"no webhook file": {func(e *serveEnv) { e.env[envWebhookFile] = "/nonexistent/hunter2" }, "", 1, "webhook address file"},
		"log format":      {nil, "--log-format xml", 2, "must be text or json"},
		"health address":  {nil, "--health-listen 127.0.0.1:bad", 1, "cannot answer health checks"},
		"saved server":    {nil, "--server home", 1, "no saved server"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newServeEnv(t, core.RealClock{})
			if tc.change != nil {
				tc.change(e)
			}
			args := append([]string{"serve"}, strings.Fields(tc.args)...)
			if !strings.Contains(tc.args, "--health-listen") {
				args = append(args, "--health-listen", "off")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			code, _, errOut := e.run(ctx, args...)
			if code != tc.code || !strings.Contains(errOut, tc.want) {
				t.Errorf("code %d, err %q", code, errOut)
			}
		})
	}
}

func TestReapFromTheEnvironmentComparesTheClocks(t *testing.T) {
	e := newServeEnv(t, fakeclock.New(reapStart))
	delete(e.env, envServerID)
	guest := addGuest(t, e.fake, "sam", reapStart, core.ActionDelete)

	e.door.SetOffset(-5 * time.Minute)
	code, out, errOut := e.run(t.Context(), "reap")
	if code != ExitFailure || out != "" || !strings.Contains(errOut, "clock is 5m0s ahead of the server's") {
		t.Errorf("wrong clock: code %d, out %q, err %q", code, out, errOut)
	}
	if _, ok := e.fake.User(guest); !ok {
		t.Fatal("removed although the clock is wrong")
	}

	e.door.SetOffset(-time.Minute)
	code, out, errOut = e.run(t.Context(), "reap")
	if code != ExitOK || !strings.Contains(out, "removed sam") ||
		!strings.Contains(errOut, "clock is 1m0s ahead") || !strings.Contains(errOut, envServerID+"="+e.fake.Info().ID) {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
}
