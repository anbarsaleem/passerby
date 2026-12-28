package cli

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/freeport"
)

// newSetupServeEnv has a new server and no API key, as with a first "docker compose up".
func newSetupServeEnv(t *testing.T) *serveEnv {
	t.Helper()
	e := newServeEnv(t, core.RealClock{})
	e.fake.RevokeAPIKeys()
	e.fake.RemoveUser(e.admin)
	e.fake.ReopenWizard()
	e.env = map[string]string{
		"HOME": e.env["HOME"], "PASSERBY_CONFIG_DIR": filepath.Join(t.TempDir(), "config"),
		envURL: e.door.URL(), envSetupPassword: e.file("password", "hunter2"),
	}
	return e
}

func TestServeSetsUpANewServer(t *testing.T) {
	e := newSetupServeEnv(t)
	if code, _, errOut := e.run(t.Context(), "reap"); code != ExitFailure || !strings.Contains(errOut, `"passerby serve" does that`) {
		t.Errorf("reap before the setup: code %d, err %q", code, errOut)
	}
	if e.fake.Info().StartupWizardCompleted {
		t.Fatal("reap finished the wizard")
	}

	address := freeport.Address(t)
	log := e.serveUntil("connected to the server", "--health-listen", address)
	for _, want := range []string{"setup wizard is finished", "administrator=admin", "made an API key and saved it", "server_id=" + e.fake.Info().ID} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "no server ID is configured") || strings.Contains(log, "win over the saved servers") {
		t.Errorf("a needless warning:\n%s", log)
	}

	// The commands need nothing else, and know where the service is.
	code, out, errOut := e.run(t.Context(), "server", "list", "--json")
	if code != ExitOK || !strings.Contains(out, `"http://`+address+`/healthz"`) {
		t.Errorf("server list: code %d, %s%s", code, out, errOut)
	}
	code, out, errOut = e.run(t.Context(), "create", "sam", "--ttl", "1h", "--skip-health-check")
	if code != ExitOK || !strings.Contains(out, "sam") {
		t.Errorf("create: code %d, %s%s", code, out, errOut)
	}
	if code, out, errOut := e.run(t.Context(), "reap"); code != ExitOK || !strings.Contains(out, "next expiry") {
		t.Errorf("reap: code %d, %s%s", code, out, errOut)
	}

	e.env[envServerID] = "another"
	if code, _, errOut := e.run(t.Context(), "reap"); code != ExitFailure || !strings.Contains(errOut, envServerID) {
		t.Errorf("reap with another server ID: code %d, err %q", code, errOut)
	}
	delete(e.env, envServerID)

	if log := e.serveUntil("connected to the server"); strings.Contains(log, "made an API key") {
		t.Errorf("a second key:\n%s", log)
	}
}

func TestServeSaysHowToSolveASetup(t *testing.T) {
	e := newSetupServeEnv(t)
	e.fake.AddUser("casey", "theirs", true)
	e.serveUntil("someone else has begun to set up this server")

	info := e.fake.Info()
	info.StartupWizardCompleted = true
	e.fake.SetInfo(info)
	log := e.serveUntil("user name or password is wrong")
	if !strings.Contains(log, "it is not tried again") || !strings.Contains(log, envSetupPassword) {
		t.Errorf("log: %s", log)
	}
	e.env[envSetupUser], e.env[envSetupPassword] = "casey", e.file("password", "theirs")
	e.serveUntil("connected to the server")
	e.fake.RevokeAPIKeys()
	e.serveUntil(`passerby server remove jellyfin`)
	e.env[envSetupPassword] = "/nonexistent/hunter2" // Not needed any more.
	e.serveUntil(`passerby server remove jellyfin`)
}

func TestServeSetupErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*serveEnv)
		want   string
	}{
		"no password": {func(e *serveEnv) { delete(e.env, envSetupPassword); e.env[envSetupUser] = "alex" }, "set both"},
		"no address":  {func(e *serveEnv) { delete(e.env, envURL) }, "set both"},
		"in the open": {func(e *serveEnv) { e.env["PASSERBY_SETUP_PASSWORD"] = "hunter2" }, "others can see it there"},
		"only that": {func(e *serveEnv) {
			e.env = map[string]string{"HOME": e.env["HOME"], "PASSERBY_SETUP_PASSWORD": "hunter2"}
		}, "others can see it there"},
		"a key too":       {func(e *serveEnv) { e.env[envKeyFile] = e.file("key", "hunter2") }, "contradict each other"},
		"plain HTTP":      {func(e *serveEnv) { e.env[envURL] = "http://jellyfin:8096" }, "set PASSERBY_ALLOW_HTTP=true"},
		"public HTTP":     {func(e *serveEnv) { e.env[envURL], e.env[envAllowHTTP] = "http://203.0.113.5", "true" }, "only possible on a private network"},
		"bad switch":      {func(e *serveEnv) { e.env[envAllowHTTP] = "maybe" }, "must be true or false"},
		"bad name":        {func(e *serveEnv) { e.env[envSetupUser] = "no/slash" }, "the administrator's name"},
		"settings folder": {func(e *serveEnv) { e.env["PASSERBY_CONFIG_DIR"] = "relative" }, "must be an absolute path"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSetupServeEnv(t)
			tc.change(e)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			code, _, errOut := e.run(ctx, "serve", "--health-listen", "off")
			if code != ExitFailure || !strings.Contains(errOut, tc.want) {
				t.Errorf("code %d, err %q", code, errOut)
			}
			if n := len(e.fake.Requests()); n != 0 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

// Whoever reaches an unfinished wizard can make themselves the administrator.
func TestTheGuardStaysClosedUntilTheSetupIsDone(t *testing.T) {
	e := newSetupServeEnv(t)
	good := e.env[envSetupPassword]
	e.env[envSetupPassword] += "-missing"
	address := freeport.Address(t)
	e.env[envGuardListen] = address
	answers := func() bool {
		resp, err := http.Get("http://" + address + "/System/Info/Public")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), e.fake.Info().ID) // And not something else at this port.
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan int, 1)
	go func() {
		code, _, _ := e.run(ctx, "serve", "--health-listen", "off")
		done <- code
	}()
	for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if answers() {
			t.Fatal("the guard lets people reach the open wizard")
		}
	}
	if err := os.Rename(good, e.env[envSetupPassword]); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !answers(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the guard never opens")
		}
	}
	if !e.fake.Info().StartupWizardCompleted {
		t.Error("the guard is open and the wizard is not finished")
	}
	cancel()
	if code := <-done; code != ExitOK {
		t.Errorf("code %d", code)
	}
}

func TestServeStopsWhileTheGuardWaits(t *testing.T) {
	e := newSetupServeEnv(t)
	e.env[envSetupPassword] += "-missing"
	e.env[envGuardListen] = freeport.Address(t)
	e.serveUntil("the guard opens once") // Checks the exit code.
}
