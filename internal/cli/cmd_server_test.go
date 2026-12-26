package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

const testPassword = "hunter2-fake"

// serverEnv runs commands against a fake server and checks everything they print
// for secrets.
type serverEnv struct {
	t       *testing.T
	fake    *fakejellyfin.Server
	admin   string
	dir     string
	clock   *fakeclock.Clock
	secrets []core.Secret
}

func newServerEnv(t *testing.T) *serverEnv {
	t.Helper()
	fake := fakejellyfin.New(t)
	e := &serverEnv{
		t: t, fake: fake, admin: fake.AddUser("alex", testPassword, true),
		dir: filepath.Join(t.TempDir(), "config"), clock: fakeclock.New(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)),
		secrets: []core.Secret{core.NewSecret(testPassword)},
	}
	fake.AddUser("sam", testPassword, false)
	return e
}

func (e *serverEnv) getenv(key string) string {
	if key == "PASSERBY_CONFIG_DIR" {
		return e.dir
	}
	return ""
}

func (e *serverEnv) store() *config.Store {
	e.t.Helper()
	store, err := config.Open(e.getenv)
	if err != nil {
		e.t.Fatal(err)
	}
	return store
}

// watcher calls seen with everything written so far.
type watcher struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	seen func(string)
}

func (w *watcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if w.seen != nil {
		w.seen(w.buf.String())
	}
	return n, err
}

func (w *watcher) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type result struct {
	code     int
	out, err string
}

func (e *serverEnv) start(ctx context.Context, in io.Reader, terminal bool, seen func(string), args ...string) func() result {
	out, errOut := &watcher{}, &watcher{seen: seen}
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, args, &Deps{
			In: in, Out: out, Err: errOut, Clock: e.clock, Version: VersionInfo{Version: "v1"}, Getenv: e.getenv,
			IsTerminal: func(any) bool { return terminal },
		})
	}()
	return func() result {
		e.t.Helper()
		var r result
		select {
		case r.code = <-done:
		case <-time.After(10 * time.Second):
			e.t.Fatalf("%q hangs, err %q", args, errOut.String())
		}
		r.out, r.err = out.String(), errOut.String()
		for _, server := range e.store().Servers() {
			if _, credential, err := e.store().Load(server.Name); err == nil {
				e.secrets = append(e.secrets, credential.Token)
			}
		}
		for _, secret := range e.secrets {
			if strings.Contains(r.out+r.err, secret.Reveal()) {
				e.t.Errorf("%q printed a secret", args)
			}
		}
		return r
	}
}

// run answers prompts with the given input. No input means no terminal.
func (e *serverEnv) run(input string, args ...string) result {
	e.t.Helper()
	return e.start(e.t.Context(), strings.NewReader(input), input != "", nil, args...)()
}

func (e *serverEnv) want(r result, code int, out, err string) {
	e.t.Helper()
	if r.code != code || !strings.Contains(r.out, out) || !strings.Contains(r.err, err) {
		e.t.Errorf("got code %d, out %q, err %q; want %d, %q, %q", r.code, r.out, r.err, code, out, err)
	}
	if code != ExitOK && r.out != "" {
		e.t.Errorf("a failure wrote to standard output: %q", r.out)
	}
}

func (e *serverEnv) keyFile() (string, core.Secret) {
	e.t.Helper()
	key := e.fake.AddAPIKey()
	e.secrets = append(e.secrets, key)
	path := filepath.Join(e.t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(key.Reveal()+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path, key
}

func (e *serverEnv) addWithPassword(name string) {
	e.t.Helper()
	e.want(e.run("alex\n"+testPassword+"\n", "server", "add", name, "--url", e.fake.URL(), "--password"),
		ExitOK, `Added server "`+name+`"`, "Password (not shown): ")
}

var shownCode = regexp.MustCompile(`code: (\d{6})\n`)

func TestServerAddWithQuickConnect(t *testing.T) {
	e := newServerEnv(t)
	approved := false
	wait := e.start(t.Context(), strings.NewReader(""), false, func(text string) {
		if m := shownCode.FindStringSubmatch(text); m != nil && !approved {
			approved = true
			e.fake.ApproveQuickConnect(m[1], e.admin)
		}
	}, "server", "add", "home", "--url", e.fake.URL())
	e.clock.WaitForTimers(t, 1)
	e.clock.Advance(2 * time.Second)
	e.want(wait(), ExitOK, "Added server \"home\", signed in with the account \"alex\" (user ID "+e.admin+")", `Found "Fake", Jellyfin 12.4.0`)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wait = e.start(ctx, strings.NewReader(""), false, nil, "server", "login", "home")
	e.clock.WaitForTimers(t, 1)
	cancel()
	r := wait()
	e.want(r, ExitInterrupted, "", "interrupted")
	e.want(r, ExitInterrupted, "", "do not approve the Quick Connect code any more")
	if strings.Contains(r.err, "sign-out") {
		t.Errorf("there was nothing to sign out: %q", r.err)
	}
	e.want(e.run("", "whoami"), ExitOK, "user token", "")

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	wait = e.start(ctx, strings.NewReader(""), false, nil, "server", "login", "home")
	e.clock.WaitForTimers(t, 1)
	e.fake.Fail("GET", "/QuickConnect/Connect", http.StatusServiceUnavailable)
	cancel()
	e.want(wait(), ExitInterrupted, "", "may still be signed in")
}

func TestServerAddWhenQuickConnectIsOff(t *testing.T) {
	e := newServerEnv(t)
	e.fake.SetQuickConnect(false)
	e.want(e.run("", "server", "add", "home", "--url", e.fake.URL()), ExitFailure, "", "turned off on this server: use --password in a terminal, or --api-key-file")
	e.want(e.run("alex\n"+testPassword+"\n", "server", "add", "home", "--url", e.fake.URL()), ExitOK, "Added", "Sign in with a password instead")
}

func TestServerAddWithPassword(t *testing.T) {
	e := newServerEnv(t)
	add := []string{"server", "add", "home", "--password", "--url", e.fake.URL()}
	e.want(e.run("", add...), ExitFailure, "", "--password needs a terminal")
	if len(e.fake.Requests()) != 0 {
		t.Error("the server was contacted")
	}
	e.want(e.run("sam\n"+testPassword+"\n", add...), ExitFailure, "", "not a Jellyfin administrator")
	e.want(e.run("alex\nwrong\n", add...), ExitFailure, "", "user name or password is wrong")
	if len(e.fake.Sessions()) != 0 || len(e.store().Servers()) != 0 {
		t.Error("a refused sign-in left something behind")
	}
	e.addWithPassword("home")
	e.want(e.run("", add[0], add[1], add[2], "--url", e.fake.URL()), ExitFailure, "", `use "passerby server login home"`)
}

func TestServerAddWithAnAPIKey(t *testing.T) {
	e := newServerEnv(t)
	path, key := e.keyFile()
	add := func(name, from string) []string {
		return []string{"server", "add", name, "--url", e.fake.URL(), "--api-key-file", from}
	}
	e.want(e.run("", add("file", path)...), ExitOK, "signed in with an API key", "")
	e.want(e.run(key.Reveal()+"\n", add("prompt", "-")...), ExitOK, "Added", "API key: ")
	wait := e.start(t.Context(), strings.NewReader(key.Reveal()+"\r\n"), false, nil, add("piped", "-")...)
	e.want(wait(), ExitOK, "Added", "")
	wait = e.start(t.Context(), strings.NewReader(strings.Repeat("x", 1<<20)), false, nil, add("long", "-")...)
	e.want(wait(), ExitFailure, "", "too long")
	e.want(e.run("", add("empty", "-")...), ExitFailure, "", "the API key is empty")
	e.want(e.run("", add("mistake", key.Reveal())...), ExitFailure, "", "cannot read the credential file")
	e.want(e.run("", "whoami", "--server", "file"), ExitOK, "Credential: API key", "")
}

func TestSecretsOnTheCommandLineAreNotEchoed(t *testing.T) {
	e := newServerEnv(t)
	for _, extra := range [][]string{
		{"--password=" + testPassword}, {"--password", testPassword}, {"-p" + testPassword}, {"--api-key=" + testPassword},
		{testPassword}, {"--password", "--api-key-file", testPassword}, {"--api-key-file", ""}, {"--=" + testPassword},
	} {
		for _, command := range [][]string{{"server", "add", "home", "--url", e.fake.URL()}, {"server", "login", "home"}} {
			e.want(e.run("", append(command, extra...)...), ExitUsage, "", "help")
		}
	}
	e.want(e.run("", "server", "add", "home", "--url", "https://alex:"+testPassword+"@jellyfin.example.com"), ExitFailure, "", "must not contain")
	e.want(e.run("", "server", "add", "home"), ExitUsage, "", "--url is required")
	if len(e.fake.Requests()) != 0 {
		t.Error("the server was contacted")
	}
}

func TestServerAddAddresses(t *testing.T) {
	e := newServerEnv(t)
	path, _ := e.keyFile()
	e.want(e.run("", "server", "add", "home", "--url", "http://jellyfin.lan"), ExitFailure, "", "--allow-http")
	e.want(e.run("", "server", "add", "home", "--url", "http://192.0.2.1", "--allow-http"), ExitFailure, "", "only possible on a private network")
	add := []string{"server", "add", "home", "--url", e.fake.URL(), "--api-key-file", path, "--allow-http", "--health-url"}
	e.want(e.run("", append(add, "nonsense")...), ExitFailure, "", "health address")

	info := e.fake.Info()
	info.Version, info.Name = "10.11.5", "Evil\x1b[31m"+strings.Repeat("x", 100)
	e.fake.SetInfo(info)
	r := e.run("", append(add, "http://127.0.0.1:1/health/")...)
	e.want(r, ExitOK, "Added", "tested with Jellyfin 12.4, not with 10.11.5")
	e.want(r, ExitOK, "Added", "Warning: this address uses plain HTTP")
	if strings.Contains(r.err, "\x1b") || !strings.Contains(r.err, `"Evil`+strings.Repeat("x", 55)+`…"`) {
		t.Errorf("the server's name was not cleaned: %q", r.err)
	}
	if server, _ := e.store().Server("home"); server.HealthURL != "http://127.0.0.1:1/health" || !server.AllowInsecure {
		t.Errorf("saved %+v", server)
	}
}

func TestCtrlCAtAPrompt(t *testing.T) {
	e := newServerEnv(t)
	e.addWithPassword("home")
	for prompt, args := range map[string][]string{
		"User name: ": {"server", "add", "new", "--url", e.fake.URL(), "--password"},
		"Password":    {"server", "login", "home", "--password"},
		"API key: ":   {"server", "login", "home", "--api-key-file", "-"},
		"[y/N] ":      {"server", "remove", "home"},
	} {
		in, typed := io.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		asked := false
		wait := e.start(ctx, in, true, func(text string) {
			if strings.Contains(text, "User name: ") && !asked && prompt == "Password" {
				asked = true
				go func() { _, _ = typed.Write([]byte("alex\n")) }()
			}
			if strings.Contains(text, prompt) {
				cancel()
			}
		}, args...)
		e.want(wait(), ExitInterrupted, "", "interrupted")
		cancel()
		_ = typed.Close()
	}
	if n := len(e.fake.Sessions()); n != 1 {
		t.Errorf("%d sessions", n)
	}
	e.want(e.run("", "whoami"), ExitOK, "alex", "")
}

func TestATokenLeftBehindIsReportedAfterCtrlC(t *testing.T) {
	e := newServerEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.fake.Before("GET", "/Auth/Providers", cancel)
	e.fake.Fail("POST", "/Sessions/Logout", http.StatusInternalServerError)
	wait := e.start(ctx, strings.NewReader("alex\n"+testPassword+"\n"), true, nil,
		"server", "add", "home", "--url", e.fake.URL(), "--password")
	r := wait()
	e.want(r, ExitInterrupted, "", "it stays valid until you remove the device")
	if strings.Count(r.err, "Cancelling, waiting for the sign-out to finish...\n") != 1 {
		t.Errorf("got %q", r.err)
	}
}

func TestServerLogin(t *testing.T) {
	e := newServerEnv(t)
	e.addWithPassword("home")
	login := []string{"server", "login", "home", "--password"}
	answers := "alex\n" + testPassword + "\n"
	r := e.run(answers, login...)
	e.want(r, ExitOK, `Signed in to server "home"`, "")
	if n := len(e.fake.Sessions()); n != 1 || strings.Contains(r.err, "Warning") {
		t.Errorf("%d sessions, err %q", n, r.err)
	}
	e.fake.Fail("POST", "/Sessions/Logout", http.StatusInternalServerError)
	e.want(e.run(answers, login...), ExitOK, "Signed in", "stays valid until you revoke it")

	path, _ := e.keyFile()
	e.want(e.run("", "server", "login", "home", "--api-key-file", path), ExitOK, "an API key", "")
	e.want(e.run(answers, login...), ExitOK, "alex", "the API key used before still works")

	info := e.fake.Info()
	info.ID = "other"
	e.fake.SetInfo(info)
	e.want(e.run(answers, login...), ExitFailure, "", "remove it here and add it again")
	e.want(e.run("", "server", "login", "nobody"), ExitFailure, "", "no saved server has this name")
}

func TestServerListUseAndWhoami(t *testing.T) {
	e := newServerEnv(t)
	e.want(e.run("", "server", "list"), ExitOK, "No servers yet", "")
	e.want(e.run("", "server", "list", "--json"), ExitOK, `"servers": []`, "")
	e.want(e.run("", "whoami"), ExitFailure, "", "server add")
	e.addWithPassword("home")
	path, _ := e.keyFile()
	e.want(e.run("", "server", "add", "other", "--url", e.fake.URL(), "--api-key-file", path), ExitOK, "Added", "")
	e.want(e.run("", "server", "use", "nobody"), ExitFailure, "", "no saved server has this name")
	e.want(e.run("", "server", "use", "other"), ExitOK, `now "other"`, "")

	r := e.run("", "server", "list")
	e.want(r, ExitOK, "NAME", "")
	if lines := strings.Split(r.out, "\n"); len(lines) != 4 || !strings.Contains(lines[1], "alex") || !strings.Contains(lines[2], "yes") {
		t.Errorf("got %q", r.out)
	}
	var list struct{ Servers []serverJSON }
	r = e.run("", "server", "list", "--json")
	if err := json.Unmarshal([]byte(r.out), &list); err != nil || len(list.Servers) != 2 ||
		list.Servers[0].Default || !list.Servers[1].Default || list.Servers[0].UserName != "alex" {
		t.Errorf("got %q, %v", r.out, err)
	}

	id := e.fake.Info().ID
	for name, want := range map[string]whoamiJSON{
		"":     {Server: "other", Credential: core.CredentialAPIKey},
		"home": {Server: "home", Credential: core.CredentialUserToken, UserID: e.admin, UserName: "alex"},
	} {
		want.URL, want.ServerID, want.ServerName, want.Version = e.fake.URL(), id, "Fake", "12.4.0"
		var got whoamiJSON
		r := e.run("", "whoami", "--json", "--server", name)
		if err := json.Unmarshal([]byte(r.out), &got); err != nil || got != want {
			t.Errorf("%q: got %q, %v", name, r.out, err)
		}
	}
}

func TestWhoamiLeadsToLogin(t *testing.T) {
	e := newServerEnv(t)
	e.addWithPassword("home")
	const hint = `run "passerby server login home"`
	_, credential, err := e.store().Load("home")
	if err != nil {
		t.Fatal(err)
	}
	e.secrets = append(e.secrets, credential.Token)
	e.fake.RemoveUser(e.admin)
	e.want(e.run("", "whoami"), ExitFailure, "", hint)
	if err := os.Remove(filepath.Join(e.dir, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	e.want(e.run("", "whoami", "--server", "home"), ExitFailure, "", hint)
}

func TestServerRemove(t *testing.T) {
	e := newServerEnv(t)
	e.addWithPassword("home")
	e.want(e.run("", "server", "remove", "home"), ExitUsage, "", "--yes")
	e.want(e.run("n\n", "server", "remove", "home"), ExitFailure, "", "nothing was removed")
	e.want(e.run("\n", "server", "remove", "home"), ExitFailure, "", "nothing was removed")
	if len(e.fake.Sessions()) != 1 {
		t.Error("signed out without a yes")
	}
	r := e.run("y\n", "server", "remove", "home")
	e.want(r, ExitOK, `Removed server "home"`, "no default server now")
	if len(e.fake.Sessions()) != 0 || strings.Contains(r.err, "Warning") {
		t.Errorf("sessions %d, err %q", len(e.fake.Sessions()), r.err)
	}
	e.want(e.run("", "server", "remove", "home", "--yes"), ExitFailure, "", "no saved server has this name")

	path, _ := e.keyFile()
	e.want(e.run("", "server", "add", "key", "--url", e.fake.URL(), "--api-key-file", path), ExitOK, "Added", "")
	e.want(e.run("", "server", "remove", "key", "--yes"), ExitOK, "Removed", "the API key itself still works")

	e.addWithPassword("home")
	info := e.fake.Info()
	info.ID = "other"
	e.fake.SetInfo(info)
	e.want(e.run("", "server", "remove", "home", "--yes"), ExitOK, "Removed", "stays valid until you revoke it")
	if len(e.fake.Sessions()) != 1 {
		t.Error("the token was sent to another server")
	}

	down := config.Server{Name: "down", URL: "http://127.0.0.1:1", ServerID: "id"}
	if err := e.store().Save(down, core.Credential{Kind: core.CredentialUserToken, Token: core.NewSecret("token")}); err != nil {
		t.Fatal(err)
	}
	e.want(e.run("", "server", "remove", "down", "--yes"), ExitOK, "Removed", "stays valid until you revoke it")
	if len(e.store().Servers()) != 0 {
		t.Error("a server was kept")
	}
}

func TestNoCommandEchoesAFlagValue(t *testing.T) {
	e := newServerEnv(t)
	for want, args := range map[string][]string{
		"--json takes no value":  {"whoami", "--json=" + testPassword},
		"--server needs a value": {"whoami", "--server"},
		"unknown short flag":     {"version", "-x" + testPassword},
		"a flag is malformed":    {"--=" + testPassword},
	} {
		e.want(e.run("", args...), ExitUsage, "", want)
	}
}

func TestAStrangeVersionIsNotShown(t *testing.T) {
	e := newServerEnv(t)
	path, _ := e.keyFile()
	info := e.fake.Info()
	info.Version = "1. Password:"
	e.fake.SetInfo(info)
	for _, r := range []result{
		e.run("", "server", "add", "home", "--url", e.fake.URL(), "--api-key-file", path),
		e.run("", "whoami"), e.run("", "whoami", "--json"),
	} {
		if r.code != ExitOK || strings.Contains(r.out+r.err, "Password") || !strings.Contains(r.out+r.err, "unknown version") {
			t.Errorf("got %+v", r)
		}
	}
}
