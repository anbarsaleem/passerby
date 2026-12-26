package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

const hostile = "a\x1b[2Jb\u009b31mc\u202ed\ne"

// usersEnv is a saved server and the streams of one command.
type usersEnv struct {
	fake *fakejellyfin.Server
	deps Deps
	out  bytes.Buffer
	err  bytes.Buffer
	tty  bool
}

func newUsersEnv(t *testing.T) *usersEnv {
	t.Helper()
	e := &usersEnv{fake: fakejellyfin.New(t)}
	dir := filepath.Join(t.TempDir(), "config")
	getenv := func(key string) string {
		if key == "JELLYTTL_CONFIG_DIR" {
			return dir
		}
		return ""
	}
	store, err := config.Open(getenv)
	if err != nil {
		t.Fatal(err)
	}
	admin := e.fake.AddUser("alex", "pw", true)
	err = store.Save(config.Server{Name: "home", URL: e.fake.URL(), ServerID: e.fake.Info().ID},
		core.Credential{Kind: core.CredentialUserToken, Token: e.fake.AddSession(admin, "cli").Token})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDefault("home"); err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("CET", 3600)
	e.deps = Deps{
		Out: &e.out, Err: &e.err, Getenv: getenv, Clock: fakeclock.New(time.Date(2030, 1, 1, 12, 0, 0, 0, zone)),
		IsTerminal: func(any) bool { return e.tty },
	}
	e.fake.SetClock(e.deps.Clock.Now)
	return e
}

func (e *usersEnv) run(ctx context.Context, input string, args ...string) int {
	e.out.Reset()
	e.err.Reset()
	e.deps.In = strings.NewReader(input)
	return Run(ctx, args, &e.deps)
}

func (e *usersEnv) guest(t *testing.T, name string) string {
	t.Helper()
	id := e.fake.AddUser(name, "pw", false)
	e.fake.EditPolicy(id, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: e.deps.Clock.Now().Add(time.Hour), Action: core.ActionDelete}); err != nil {
			panic(err)
		}
	})
	return id
}

func TestCreateCard(t *testing.T) {
	e := newUsersEnv(t)
	if code := e.run(t.Context(), "", "create", "sam", "--until", "2030-01-04 18:00", "--max-sessions", "1"); code != ExitOK {
		t.Fatalf("code %d: %s", code, e.err.String())
	}
	lines := strings.Split(e.out.String(), "\n")
	if len(lines) != 5 || lines[0] != "Address:   "+e.fake.URL() || lines[1] != "User name: sam" ||
		!strings.HasPrefix(lines[2], "Password:  ") || lines[3] != "Expires:   2030-01-04 18:00 CET (UTC+01:00)" {
		t.Fatalf("card: %q", lines)
	}
	password := strings.TrimPrefix(lines[2], "Password:  ")
	if strings.Contains(e.err.String(), password) || !strings.Contains(e.err.String(), "Warning: no health") ||
		!strings.Contains(e.err.String(), "Warning: guests outside this network probably cannot use this address") {
		t.Errorf("messages: %q", e.err.String())
	}
	if code := e.run(t.Context(), "", "create", "SAM", "--ttl", "3d"); code != ExitFailure || e.out.Len() != 0 {
		t.Errorf("taken name: code %d, %q", code, e.out.String())
	}
}

func TestUserCommandsPrintCleanJSON(t *testing.T) {
	e := newUsersEnv(t)
	e.fake.AddLibrary(hostile, "movies")
	for _, tc := range []struct{ args, want string }{
		{"create sam --ttl 1h --dry-run --json", `"dry_run": true`},
		{"create sam --ttl 1h --json", `"expires_at": "2030-01-01T12:00:00Z"`},
		{"list --json", `"seconds_left": 3600`},
		{"show sam --json", `"on_expiry": "delete"`},
		{"extend sam --ttl 1h --json", `"previous_expires_at": "2030-01-01T12:00:00Z"`},
		{"revoke sam --yes --json", `"deleted": true`},
		{"list --json", `[]`},
		{"libraries --json", `\u001b[2Jb\u009b31mc\u202ed\n`},
		{"presets --json", `"name": "downloads"`},
	} {
		if code := e.run(t.Context(), "", strings.Fields(tc.args)...); code != ExitOK {
			t.Fatalf("%s: code %d, %s", tc.args, code, e.err.String())
		}
		if !json.Valid(e.out.Bytes()) || !strings.Contains(e.out.String(), tc.want) {
			t.Errorf("%s: %s", tc.args, e.out.String())
		}
	}
}

func TestUserCommandUsage(t *testing.T) {
	e := newUsersEnv(t)
	e.guest(t, "kim")
	for _, args := range []string{
		"create", "create sam", "create sam --ttl 1h --until 2030-02-01", "create sam --ttl 1x", "create sam --ttl 100d",
		"create sam --ttl 1h --max-sessions 0", "create sam --ttl 1h --allow admin", "create sam --ttl 1h --on-expiry x",
		"extend kim", "extend kim --ttl 100d", "revoke kim", "unlock kim", "sign-out kim", "show", "list x", "presets x",
	} {
		if code := e.run(t.Context(), "", strings.Fields(args)...); code != ExitUsage || e.out.Len() != 0 {
			t.Errorf("%s: code %d, out %q, err %q", args, code, e.out.String(), e.err.String())
		}
	}
	for _, r := range e.fake.Requests() {
		if r.Method != "GET" {
			t.Errorf("sent %s %s", r.Method, r.Path)
		}
	}
	if code := e.run(t.Context(), "", "list", "--server", "nobody"); code != ExitFailure {
		t.Errorf("unknown server: code %d", code)
	}
}

func TestRevokeAsksFirst(t *testing.T) {
	e := newUsersEnv(t)
	e.tty = true
	id := e.guest(t, "sam")
	e.fake.AddSession(id, hostile)
	for _, answer := range []string{"", "\n", "no\n", "yesterday\n"} {
		if code := e.run(t.Context(), answer, "revoke", "sam"); code != ExitFailure {
			t.Errorf("%q: code %d", answer, code)
		}
		if _, ok := e.fake.User(id); !ok {
			t.Fatalf("%q deleted the user", answer)
		}
	}
	prompt := e.err.String()
	if !strings.Contains(prompt, "sam (ID "+id+")") || !strings.Contains(prompt, "  abcd e, Fake Client") || strings.ContainsAny(prompt, "\x1b\u009b\u202e") {
		t.Errorf("prompt: %q", prompt)
	}

	// Ctrl+C ends the wait for an answer.
	ctx, cancel := context.WithCancel(t.Context())
	in, w := io.Pipe()
	defer func() { _ = w.Close() }()
	e.err.Reset()
	e.deps.In = in
	time.AfterFunc(50*time.Millisecond, cancel)
	if code := Run(ctx, []string{"revoke", "sam"}, &e.deps); code != ExitInterrupted {
		t.Errorf("interrupted: code %d", code)
	}

	if code := e.run(t.Context(), "yes\n", "revoke", "sam"); code != ExitOK {
		t.Errorf("code %d: %s", code, e.err.String())
	}
	if _, ok := e.fake.User(id); ok {
		t.Error("the user is still there")
	}
}

func TestCreateAndExtendCompareTheClocks(t *testing.T) {
	for ahead, want := range map[time.Duration]struct {
		code int
		say  string
	}{
		10 * time.Minute: {ExitFailure, "this machine's clock is 10m0s behind the server's. To go on, set the wrong one right"},
		-2 * time.Minute: {ExitOK, "Warning: this machine's clock is 2m0s ahead of the server's"},
	} {
		e := newUsersEnv(t)
		e.guest(t, "sam")
		e.fake.SetClock(func() time.Time { return e.deps.Clock.Now().Add(ahead) })
		for _, args := range []string{"create kim --ttl 1h --dry-run", "create kim --ttl 1h", "extend sam --ttl 1h", "extend sam --ttl 1h --json"} {
			if code := e.run(t.Context(), "", strings.Fields(args)...); code != want.code || !strings.Contains(e.err.String(), want.say) {
				t.Errorf("%v, %s: code %d, %s", ahead, args, code, e.err.String())
			}
		}
		if want.code == ExitOK && !strings.Contains(e.out.String(), "2m0s ahead of the server") {
			t.Errorf("the JSON has no warning: %s", e.out.String())
		}
	}
}

func TestUnlockAsksFirst(t *testing.T) {
	e := newUsersEnv(t)
	id := e.guest(t, "sam")
	disabled := func() bool {
		u, _ := e.fake.User(id)
		off, err := u.Policy.IsDisabled()
		return off || err != nil
	}
	disable := func(count int) {
		e.fake.EditPolicy(id, func(p *core.Policy) {
			p.SetInt(core.FieldLoginAttemptsBeforeLockout, 10)
			p.SetInt(core.FieldInvalidLoginAttemptCount, count)
			p.SetBool(core.FieldIsDisabled, true)
		})
	}
	const byLockout, byHand = 11, 0
	for name, c := range map[string]struct {
		count       int
		args, input string
		tty, ok     bool
		say         string
	}{
		"locked, no":        {byLockout, "", "no\n", true, false, "too many wrong passwords locked this user"},
		"locked, yes":       {byLockout, "", "yes\n", true, true, "Unlock user sam (ID " + id + ")?"},
		"locked, --yes":     {byLockout, "--yes", "", false, true, ""},
		"by hand, no":       {byHand, "", "\n", true, false, "NOT locked by wrong passwords"},
		"by hand, yes":      {byHand, "", "yes\n", true, true, "NOT locked by wrong passwords"},
		"by hand, --yes":    {byHand, "--yes", "", false, false, "use --by-hand"},
		"by hand, by flags": {byHand, "--yes --by-hand", "", false, true, ""},
		"only --by-hand":    {byHand, "--by-hand", "", false, false, "use --yes"},
	} {
		disable(c.count)
		e.tty = c.tty
		code := e.run(t.Context(), c.input, append([]string{"unlock", "sam"}, strings.Fields(c.args)...)...)
		if (code == ExitOK) != c.ok || disabled() == c.ok || !strings.Contains(e.err.String(), c.say) {
			t.Errorf("%s: code %d, disabled %v, %s", name, code, disabled(), e.err.String())
		}
	}

	disable(byLockout)
	for _, tc := range []struct{ args, want string }{
		{"list", " locked "}, {"show sam", "locked"}, {"list --json", `"locked": true`}, {"unlock sam --yes --json", `"was_locked": true`},
	} {
		if code := e.run(t.Context(), "", strings.Fields(tc.args)...); code != ExitOK || !strings.Contains(e.out.String(), tc.want) {
			t.Errorf("%s: code %d, %s", tc.args, code, e.out.String())
		}
	}
	disable(byLockout)
	if code := e.run(t.Context(), "", "extend", "sam", "--ttl", "1h"); code != ExitOK || !strings.Contains(e.err.String(), "still locked") {
		t.Errorf("extend: code %d, %s", code, e.err.String())
	}
}

func TestSignOutAsksFirst(t *testing.T) {
	e := newUsersEnv(t)
	id := e.guest(t, "sam")
	signedIn := func() int {
		n := 0
		for _, x := range e.fake.Sessions() {
			if x.UserID == id {
				n++
			}
		}
		return n
	}
	e.fake.AddSession(id, hostile)
	e.tty = true
	if code := e.run(t.Context(), "no\n", "sign-out", "sam"); code != ExitFailure || signedIn() != 1 {
		t.Errorf("no: code %d, %d sessions", code, signedIn())
	}
	if said := e.err.String(); !strings.Contains(said, "Sign user sam (ID "+id+") out on all devices?") ||
		!strings.Contains(said, "needs the password") || strings.Contains(said, "\x1b") {
		t.Errorf("prompt: %q", said)
	}
	clock, _ := e.deps.Clock.(*fakeclock.Clock)
	go func() { // Two sign-outs that work, and one that tries three times.
		for range 4 {
			clock.WaitForTimers(t, 1)
			clock.Advance(time.Second)
		}
	}()
	if code := e.run(t.Context(), "yes\n", "sign-out", "sam"); code != ExitOK || signedIn() != 0 || !strings.Contains(e.out.String(), "The password still works.") {
		t.Errorf("yes: code %d, %d sessions, %s", code, signedIn(), e.out.String())
	}
	e.tty = false
	e.fake.AddSession(id, "tv")
	if code := e.run(t.Context(), "", "sign-out", "sam", "--yes", "--json"); code != ExitOK || signedIn() != 0 ||
		!json.Valid(e.out.Bytes()) || !strings.Contains(e.out.String(), `"device": "tv"`) {
		t.Errorf("--yes: code %d, %s", code, e.out.String())
	}

	e.fake.Before("POST", "/Users/*/Policy", func() {
		for range 3 {
			e.fake.Fail("GET", "/Users/*", 502)
		}
	})
	if code := e.run(t.Context(), "", "sign-out", "sam", "--yes"); code != ExitFailure || !strings.Contains(e.err.String(), "jellyttl unlock "+id) {
		t.Errorf("interrupted: code %d, %s", code, e.err.String())
	}
	if code := e.run(t.Context(), "", "sign-out", "sam", "--yes"); code != ExitFailure || !strings.Contains(e.err.String(), "unlock it first") {
		t.Errorf("a disabled user: code %d, %s", code, e.err.String())
	}
	if code := e.run(t.Context(), "", "unlock", "sam", "--yes", "--by-hand"); code != ExitOK {
		t.Errorf("finishing: code %d, %s", code, e.err.String())
	}
}

func TestTextOutputIsSanitized(t *testing.T) {
	e := newUsersEnv(t)
	u := userCLI{&e.deps}
	g := app.Guest{ID: "1", Name: hostile, Damaged: true, Unreadable: true, Sessions: []core.Session{
		{DeviceName: hostile, Client: hostile, NowPlaying: &core.NowPlaying{Name: hostile}},
	}}
	var b strings.Builder
	u.writeGuest(&b, g)
	if err := u.printTable([][]string{{g.Name, playing(g), guestStatus(g)}}); err != nil {
		t.Fatal(err)
	}
	text := b.String() + e.out.String()
	if strings.ContainsAny(text, "\x1b\u009b\u202e") || strings.Count(text, "abcd e") != 6 ||
		!strings.Contains(text, "DAMAGED") || !strings.Contains(text, "UNREADABLE") || strings.Contains(text, "Expires") {
		t.Errorf("%q", text)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestCreateSaysWhenThePasswordWasNotShown(t *testing.T) {
	for _, extra := range []string{"", " --json"} {
		e := newUsersEnv(t)
		e.deps.Out = brokenWriter{}
		code := e.run(t.Context(), "", strings.Fields("create sam --ttl 1h"+extra)...)
		if code != ExitFailure || !strings.Contains(e.err.String(), "password could not be shown: run \"jellyttl revoke ") ||
			!strings.Contains(e.err.String(), "create it again") {
			t.Errorf("%q: code %d: %s", extra, code, e.err.String())
		}
	}
}

func TestBrokenProgressStopsNothing(t *testing.T) {
	e := newUsersEnv(t)
	e.deps.Err = brokenWriter{}
	if code := e.run(t.Context(), "", "create", "sam", "--ttl", "1h", "--json"); code != ExitOK {
		t.Fatalf("code %d", code)
	}
	var created createdJSON
	if err := json.Unmarshal(e.out.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	u, _ := e.fake.User(created.User.ID)
	if on, err := u.Policy.Bool(core.FieldEnableContentDownloading); err != nil || on {
		t.Errorf("the policy was not set: %v, %v", on, err)
	}

	e.fake.Fail("POST", "/Users/*/Policy", 502)
	if code := e.run(t.Context(), "", "create", "kim", "--ttl", "1h"); code != ExitFailure {
		t.Errorf("code %d", code)
	}
	e.fake.AddUser("kim", "pw", false) // Fails the test if the name is still taken.
}

func TestRevokeWithUnknownSessions(t *testing.T) {
	for flag, want := range map[string]string{"--yes": "Sessions that ended: unknown", "--json": `"ended_sessions": null`} {
		e := newUsersEnv(t)
		e.guest(t, "sam")
		e.fake.Fail("GET", "/Sessions", 502)
		if code := e.run(t.Context(), "", "revoke", "sam", "--yes", flag); code != ExitOK || !strings.Contains(e.out.String(), want) {
			t.Errorf("%s: code %d, %s", flag, code, e.out.String())
		}
	}
}
