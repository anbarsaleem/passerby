package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

const setupPassword = "correct horse"

// setupEnv is a Setup for a new fake server.
type setupEnv struct {
	*Setup
	t    *testing.T
	fake *fakejellyfin.Server
	dir  string
	log  *bytes.Buffer
}

func newSetupEnv(t *testing.T) *setupEnv {
	t.Helper()
	e := &setupEnv{t: t, fake: fakejellyfin.New(t), dir: filepath.Join(t.TempDir(), "config"), log: &bytes.Buffer{}}
	e.fake.ReopenWizard()
	e.Setup = &Setup{
		Clock: core.RealClock{}, Log: slog.New(slog.NewTextHandler(e.log, nil)), Version: "v1",
		URL: e.fake.URL(), HealthURL: "http://127.0.0.1:8098/healthz", Admin: "admin",
		PasswordFile: filepath.Join(t.TempDir(), "password"),
	}
	e.setPassword(setupPassword)
	e.restart()
	return e
}

func (e *setupEnv) setPassword(password string) {
	e.t.Helper()
	if err := os.WriteFile(e.PasswordFile, []byte(password+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// restart forgets everything that is not in a file.
func (e *setupEnv) restart() {
	e.t.Helper()
	store, err := config.Open(func(name string) string {
		if name == "PASSERBY_CONFIG_DIR" {
			return e.dir
		}
		return ""
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.Store, e.refused = store, refusal{}
}

func (e *setupEnv) link() *Link {
	e.t.Helper()
	source, err := e.Source()
	if err != nil {
		e.t.Fatal(err)
	}
	return NewLink(source, core.RealClock{}, "v1")
}

func (e *setupEnv) works() Checked {
	e.t.Helper()
	checked, err := e.link().Check(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return checked
}

func (e *setupEnv) fails(want error) {
	e.t.Helper()
	_, err := e.link().Check(e.t.Context())
	if !errors.Is(err, want) {
		e.t.Fatalf("got %v, want %v", err, want)
	}
	if strings.Contains(err.Error()+e.log.String(), setupPassword) {
		e.t.Errorf("the password was shown: %v\n%s", err, e.log)
	}
}

// asked counts the requests to a path.
func (e *setupEnv) asked(method, path string) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func (e *setupEnv) keys(want ...string) {
	e.t.Helper()
	if got := e.fake.APIKeys(); !slices.Equal(got, want) {
		e.t.Errorf("API keys %q, want %q", got, want)
	}
}

func TestSetupOfANewServer(t *testing.T) {
	e := newSetupEnv(t)
	checked := e.works()
	if !checked.Identity.IsAPIKey || checked.FoundID != "" {
		t.Errorf("identity %+v, found %q", checked.Identity, checked.FoundID)
	}
	if !e.fake.Info().StartupWizardCompleted {
		t.Error("the wizard is still open")
	}
	if n := len(e.fake.Sessions()); n != 0 {
		t.Errorf("%d sign-ins are left", n)
	}
	e.keys("passerby")

	saved, credential, err := e.Store.Load(SetupServer)
	if err != nil || credential.Kind != core.CredentialAPIKey || saved.ServerID != e.fake.Info().ID || saved.HealthURL != e.HealthURL {
		t.Errorf("saved %+v, kind %q, %v", saved, credential.Kind, err)
	}
	if standard, err := e.Store.Default(); err != nil || standard.Name != SetupServer {
		t.Errorf("default %+v, %v", standard, err)
	}
	if strings.Contains(e.log.String(), setupPassword) || strings.Contains(e.log.String(), credential.Token.Reveal()) {
		t.Errorf("a secret was logged: %s", e.log)
	}
	users, err := checked.Client.ListUsers(t.Context())
	if err != nil || len(users) != 1 || users[0].Name != "admin" {
		t.Errorf("users %+v, %v", users, err)
	}

	// From now on only the key counts.
	if err := os.Remove(e.PasswordFile); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.works()
	e.keys("passerby")
	if n := e.asked("POST", "/Users/AuthenticateByName"); n != 1 {
		t.Errorf("signed in %d times", n)
	}
}

func TestSetupGoesOnAfterAnInterruption(t *testing.T) {
	for _, step := range []struct{ method, path string }{
		{"GET", "/Startup/User"},
		{"POST", "/Startup/User"},
		{"POST", "/Users/AuthenticateByName"},
		{"GET", "/Users/Me"},
		{"POST", "/Startup/Complete"},
		{"GET", "/Auth/Keys"},
		{"POST", "/Auth/Keys"},
	} {
		for _, lost := range []bool{true, false} {
			e := newSetupEnv(t)
			if lost && step.method == "POST" {
				e.fake.DropAnswer(step.method, step.path)
			} else {
				e.fake.Fail(step.method, step.path, 503)
			}
			link := e.link()
			_, _ = link.Check(t.Context()) // It may recover by itself.
			if _, err := link.Check(t.Context()); err != nil {
				t.Errorf("%s %s, lost %v: %v", step.method, step.path, lost, err)
			}
			e.keys("passerby")
			if !e.fake.Info().StartupWizardCompleted {
				t.Errorf("%s %s: the wizard is still open", step.method, step.path)
			}
		}
	}
}

func TestSetupLeavesSomeoneElsesServerAlone(t *testing.T) {
	e := newSetupEnv(t)
	id := e.fake.AddUser("casey", "theirs", true)
	e.fails(ErrSetupTaken)
	if e.fake.Info().StartupWizardCompleted {
		t.Error("the wizard was finished for them")
	}
	if u, _ := e.fake.User(id); u.Name != "casey" {
		t.Errorf("the user is called %q now", u.Name)
	}
	e.keys()
}

// A new server starts with nothing refused, even while passerby goes on.
func TestSetupOfAReplacedServer(t *testing.T) {
	e := newSetupEnv(t)
	e.fake.AddUser("casey", "theirs", true)
	link := e.link()
	for range 2 {
		if _, err := link.Check(t.Context()); !errors.Is(err, ErrSetupTaken) {
			t.Fatal(err)
		}
	}
	if n := e.asked("POST", "/Users/AuthenticateByName"); n != 1 {
		t.Errorf("the password was sent %d times", n)
	}
	e.fake.StartOver()
	if _, err := link.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.keys("passerby")
}

// The same for a server that passerby has worked with for a while.
func TestSetupOfAReplacedServerWhileConnected(t *testing.T) {
	e := newSetupEnv(t)
	link := e.link()
	if _, err := link.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.fake.StartOver()
	before := len(e.fake.Requests())
	for range 2 {
		if _, err := link.Check(t.Context()); !errors.Is(err, core.ErrServerMismatch) {
			t.Fatal(err)
		}
	}
	if n := len(e.fake.Requests()) - before; n != 2 { // Only for the ID.
		t.Errorf("%d requests to the unknown server", n)
	}

	// As "passerby server remove jellyfin" does.
	if err := e.Store.Remove(SetupServer); err != nil {
		t.Fatal(err)
	}
	if _, err := link.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.keys("passerby")
	if !e.fake.Info().StartupWizardCompleted {
		t.Error("the wizard is still open")
	}
}

func TestSetupSavedOnly(t *testing.T) {
	e := newSetupEnv(t)
	e.SavedOnly = true
	e.fails(ErrNotSetUp)
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("%d requests", n)
	}
	e.SavedOnly = false
	e.works()
	first, _, err := e.Store.Load(SetupServer)
	if err != nil {
		t.Fatal(err)
	}

	// It works at a new address, but leaves the settings alone.
	e.SavedOnly, e.HealthURL = true, ""
	e.URL = strings.Replace(e.fake.URL(), "127.0.0.1", "localhost", 1)
	if checked := e.works(); checked.Server.URL != e.URL || checked.Server.HealthURL != first.HealthURL {
		t.Errorf("used %+v", checked.Server)
	}
	if now, _, err := e.Store.Load(SetupServer); err != nil || now != first {
		t.Errorf("saved %+v, %v", now, err)
	}

	// The key goes to no other server.
	e.ServerID = "another"
	e.fails(core.ErrServerMismatch)
	e.ServerID = ""
	other := fakejellyfin.New(t)
	e.URL = other.URL()
	e.fails(core.ErrServerMismatch)
	if n := len(other.Requests()); n != 1 {
		t.Errorf("%d requests to the wrong server", n)
	}
}

func TestSetupOfAServerThatIsSetUp(t *testing.T) {
	e := newSetupEnv(t)
	e.fake.AddUser("admin", setupPassword, true)
	e.fake.AddAPIKey()
	info := e.fake.Info()
	info.StartupWizardCompleted = true
	e.fake.SetInfo(info)
	e.works()
	e.keys("test", "passerby")
	if n := e.asked("GET", "/Startup/User") + e.asked("POST", "/Startup/User") + e.asked("POST", "/Startup/Complete"); n != 0 {
		t.Errorf("the wizard was called %d times", n)
	}
}

func TestSetupDoesNotRepeatARefusedPassword(t *testing.T) {
	for name, tc := range map[string]struct {
		password string
		admin    bool
		want     error
	}{
		"wrong password": {"another", true, ErrWrongPassword},
		"not an admin":   {setupPassword, false, core.ErrNotAdmin},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSetupEnv(t)
			id := e.fake.AddUser("admin", tc.password, tc.admin)
			info := e.fake.Info()
			info.StartupWizardCompleted = true
			e.fake.SetInfo(info)

			link := e.link()
			for range 3 {
				if _, err := link.Check(t.Context()); !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			}
			if n := e.asked("POST", "/Users/AuthenticateByName"); n != 1 {
				t.Errorf("the password was sent %d times", n)
			}
			if n := len(e.fake.Sessions()); n != 0 {
				t.Errorf("%d sign-ins are left", n)
			}
			e.keys()

			// A corrected file is tried without a restart.
			e.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsAdministrator, true) })
			e.setPassword(tc.password)
			if tc.password == setupPassword {
				e.restart()
				link = e.link()
			}
			if _, err := link.Check(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestSetupChecksTheServerFirst(t *testing.T) {
	e := newSetupEnv(t)
	e.ServerID = "another"
	e.fails(core.ErrServerMismatch)
	if n := len(e.fake.Requests()); n != 1 {
		t.Errorf("%d requests to the wrong server", n)
	}

	// The ID that was saved counts too, also when only the key is missing.
	e.ServerID = ""
	e.works()
	if err := os.Remove(filepath.Join(e.dir, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	info := e.fake.Info()
	good := info.ID
	info.ID, info.StartupWizardCompleted = "0123456789abcdef0123456789abcdef", false
	e.fake.SetInfo(info)
	before := len(e.fake.Requests())
	e.fails(core.ErrServerMismatch)
	if n := len(e.fake.Requests()) - before; n != 1 {
		t.Errorf("%d requests to the wrong server", n)
	}
	info.ID, info.StartupWizardCompleted = good, true
	e.fake.SetInfo(info)
	e.works()
	e.ServerID = "another"
	e.fails(core.ErrServerMismatch)
}

func TestSetupNeedsAPlaceForTheKeyFirst(t *testing.T) {
	e := newSetupEnv(t)
	if err := os.WriteFile(e.dir, nil, 0o600); err != nil { // Not a folder.
		t.Fatal(err)
	}
	if _, err := e.link().Check(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("%d requests although no key can be saved", n)
	}
}

func TestSetupDeletesAKeyThatItCannotSave(t *testing.T) {
	e := newSetupEnv(t)
	// The folder goes bad after the check at the start.
	e.fake.Before("POST", "/Auth/Keys", func() {
		if err := os.Mkdir(filepath.Join(e.dir, "credentials.json"), 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := e.link().Check(t.Context()); err == nil {
		t.Fatal("no error")
	}
	e.keys()
	if n := len(e.fake.Sessions()); n != 0 {
		t.Errorf("%d sign-ins are left", n)
	}
}

func TestSetupTakesNoOtherKey(t *testing.T) {
	e := newSetupEnv(t)
	e.fake.Before("POST", "/Auth/Keys", func() { e.fake.AddAPIKey() }) // Another program, just now.
	e.works()
	_, first, err := e.Store.Load(SetupServer)
	if name := e.fake.APIKeyName(first.Token); err != nil || name != "passerby" {
		t.Errorf("took the key of %q, %v", name, err)
	}

	// With the settings lost, the old key may belong to another passerby by now.
	if err := e.Store.Remove(SetupServer); err != nil {
		t.Fatal(err)
	}
	e.works()
	_, second, err := e.Store.Load(SetupServer)
	if err != nil || second.Token.Equal(first.Token) {
		t.Errorf("took an old key, %v", err)
	}
	e.keys("test", "passerby", "passerby")
}

func TestSetupSaysThatAKeyMayBeLeft(t *testing.T) {
	e := newSetupEnv(t)
	e.fake.Before("POST", "/Auth/Keys", func() { e.fake.Fail("GET", "/Auth/Keys", 503) })
	e.fails(errKeyLeft)
	if n := len(e.fake.Sessions()); n != 0 {
		t.Errorf("%d sign-ins are left", n)
	}
	e.works()
}

func TestSetupDoesNotReplaceARevokedKey(t *testing.T) {
	e := newSetupEnv(t)
	e.works()
	e.fake.RevokeAPIKeys()
	e.fails(core.ErrUnauthorized)
	e.fails(core.ErrUnauthorized)
	e.keys()

	// Forgetting the server is how someone asks for a new one.
	if err := e.Store.Remove(SetupServer); err != nil {
		t.Fatal(err)
	}
	e.works()
	e.keys("passerby")
}

func TestSetupFollowsANewAddress(t *testing.T) {
	e := newSetupEnv(t)
	e.works()
	first, key, err := e.Store.Load(SetupServer)
	if err != nil {
		t.Fatal(err)
	}

	other := fakejellyfin.New(t)
	e.URL = other.URL()
	e.fails(core.ErrServerMismatch)
	if now, _, err := e.Store.Load(SetupServer); err != nil || now != first {
		t.Errorf("saved %+v, %v", now, err)
	}

	e.URL, e.HealthURL = strings.Replace(e.fake.URL(), "127.0.0.1", "localhost", 1), ""
	e.works()
	now, nowKey, err := e.Store.Load(SetupServer)
	if err != nil || now.URL != e.URL || now.HealthURL != "" || now.DeviceID != first.DeviceID || !nowKey.Token.Equal(key.Token) {
		t.Errorf("saved %+v, %v", now, err)
	}
	e.keys("passerby")
}

func TestSetupInput(t *testing.T) {
	for name, change := range map[string]func(*Setup){
		"name":       func(s *Setup) { s.Admin = "no/slash" },
		"no name":    func(s *Setup) { s.Admin = "" },
		"address":    func(s *Setup) { s.URL = "jellyfin" },
		"plain HTTP": func(s *Setup) { s.URL = "http://jellyfin:8096" },
	} {
		e := newSetupEnv(t)
		change(e.Setup)
		if _, err := e.Source(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for name, password := range map[string]string{"empty": "", "two lines": "a\nb"} {
		e := newSetupEnv(t)
		e.setPassword(password)
		e.fails(config.ErrInvalidToken)
		if n := len(e.fake.Requests()); n != 0 {
			t.Errorf("%s: %d requests", name, n)
		}
	}
}

func TestAwaitWizard(t *testing.T) {
	e := newSetupEnv(t)
	clock := fakeclock.New(time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC))
	e.Clock = clock
	done := make(chan error, 1)
	go func() { done <- e.AwaitWizard(t.Context()) }()
	for range 3 {
		clock.WaitForTimers(t, 1)
		select {
		case err := <-done:
			t.Fatalf("returned with the wizard open: %v", err)
		default:
		}
		clock.Advance(wizardPoll)
	}
	clock.WaitForTimers(t, 1)
	info := e.fake.Info()
	info.StartupWizardCompleted = true
	e.fake.SetInfo(info)
	clock.Advance(wizardPoll)
	if err := <-done; err != nil {
		t.Error(err)
	}

	e.fake.ReopenWizard()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.AwaitWizard(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
