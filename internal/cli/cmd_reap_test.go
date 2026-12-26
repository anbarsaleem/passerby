package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
	"github.com/anbarsaleem/jellyttl/internal/testutil/frontdoor"
)

var reapStart = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

// reapSetup saves a server as "home" and returns a function that runs a command.
func reapSetup(t *testing.T) (*fakejellyfin.Server, func(args ...string) (int, string, string)) {
	t.Helper()
	fake := fakejellyfin.New(t)
	fake.AddUser("alex", "pw", true)
	clock := fakeclock.New(reapStart)
	door := frontdoor.New(t, clock, fake.URL())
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
	err = store.Save(config.Server{Name: "home", URL: door.URL(), ServerID: fake.Info().ID, AllowInsecure: true},
		core.Credential{Kind: core.CredentialAPIKey, Token: fake.AddAPIKey()})
	if err != nil {
		t.Fatal(err)
	}
	return fake, func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := Run(t.Context(), args, &Deps{
			In: strings.NewReader(""), Out: &out, Err: &errOut, Clock: clock,
			Getenv: getenv, IsTerminal: func(any) bool { return false },
		})
		return code, out.String(), errOut.String()
	}
}

func addGuest(t *testing.T, fake *fakejellyfin.Server, name string, expires time.Time, action core.ExpiryAction) string {
	t.Helper()
	id := fake.AddUser(name, "pw", false)
	fake.EditPolicy(id, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: expires, Action: action}); err != nil {
			t.Error(err)
		}
	})
	return id
}

func TestReapRemovesDisablesAndSummarizes(t *testing.T) {
	fake, run := reapSetup(t)
	gone := addGuest(t, fake, "sam", reapStart, core.ActionDelete)
	kept := addGuest(t, fake, "kim", reapStart, core.ActionDisable)
	addGuest(t, fake, "later", reapStart.Add(time.Hour), core.ActionDelete)

	code, out, errOut := run("reap", "--dry-run")
	want := "would remove sam (" + gone + ")\nwould disable kim (" + kept + ")\n" +
		"1 would remove, 1 would disable, 0 failed, 0 skipped, 0 malformed\nnext expiry: 2030-01-02T04:00:00Z\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("dry run: code %d, out %q, err %q", code, out, errOut)
	}
	if _, ok := fake.User(gone); !ok {
		t.Fatal("the dry run removed a user")
	}

	code, out, errOut = run("reap", "--server", "home")
	want = "removed sam (" + gone + ")\ndisabled kim (" + kept + ")\n" +
		"1 removed, 1 disabled, 0 failed, 0 skipped, 0 malformed\nnext expiry: 2030-01-02T04:00:00Z\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
	if _, ok := fake.User(gone); ok {
		t.Error("the user still exists")
	}
}

func TestReapFailsIfAUserCouldNotBeDealtWith(t *testing.T) {
	fake, run := reapSetup(t)
	id := addGuest(t, fake, "sam", reapStart, core.ActionDelete)
	fake.Fail("DELETE", "/Users/*", 500)
	code, out, errOut := run("reap")
	if code != ExitFailure || !strings.Contains(out, "failed sam ("+id+"): ") || !strings.Contains(errOut, "1 expired user") {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestReapFailsIfAnExpiryCannotBeRead(t *testing.T) {
	fake, run := reapSetup(t)
	id := fake.AddUser("sam", "pw", false)
	fake.EditPolicy(id, func(p *core.Policy) {
		if err := p.SetList(core.FieldBlockedTags, []string{"jellyttl.v1.damaged"}); err != nil {
			t.Error(err)
		}
	})
	code, out, errOut := run("reap")
	if code != ExitFailure || !strings.Contains(out, "left alone sam ("+id+")") || !strings.Contains(errOut, "1 user(s) need a look") {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestReapErrors(t *testing.T) {
	fake, run := reapSetup(t)
	if code, _, errOut := run("reap", "--server", "other"); code != ExitFailure || !strings.Contains(errOut, "other") {
		t.Errorf("unknown server: code %d, err %q", code, errOut)
	}
	if code, _, _ := run("reap", "extra"); code != ExitUsage {
		t.Errorf("extra argument: code %d", code)
	}
	fake.Fail("GET", "/Auth/Providers", 401)
	if code, _, errOut := run("reap"); code != ExitFailure || !strings.Contains(errOut, `run "jellyttl server login home"`) {
		t.Errorf("rejected credential: code %d, err %q", code, errOut)
	}
	fake.Fail("GET", "/Users", 503)
	if code, out, errOut := run("reap"); code != ExitFailure || out != "" || errOut == "" {
		t.Errorf("no user list: code %d, out %q, err %q", code, out, errOut)
	}
}
