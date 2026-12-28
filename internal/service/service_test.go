package service

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

func TestGuestIsRemovedRightAfterExpiry(t *testing.T) {
	e := newEnv(t)
	guest := e.guest("sam", 7*time.Second)
	cancel, wait := e.start()
	e.clock.WaitForTimers(t, 1)
	e.step(7*time.Second - 1)
	if !e.exists(guest) {
		t.Fatal("removed too early")
	}
	e.step(1)
	if e.exists(guest) {
		t.Error("not removed at the expiry")
	}
	cancel()
	if err := wait(); err != nil {
		t.Errorf("a clean stop returned %v", err)
	}
	contains(t, e.log.String(), "passerby started", "removed expired user", "passerby stopped")
	if err := CheckHealth(t.Context(), e.health); err == nil {
		t.Error("the health check still answers")
	}
}

func TestWaitsForAServerThatStartsLater(t *testing.T) {
	e := newEnv(t)
	guest := e.guest("sam", -time.Hour)
	e.door.SetTarget("")
	e.start()
	e.clock.WaitForTimers(t, 1)
	e.wantStatus(503)
	for i, pause := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		calls := e.door.Calls()
		e.step(pause*time.Second - 1)
		if e.door.Calls() != calls {
			t.Fatalf("pause %d was shorter than %ds", i, pause)
		}
		e.step(1)
		if e.door.Calls() == calls {
			t.Fatalf("pause %d was longer than %ds", i, pause)
		}
	}
	if n := strings.Count(e.log.String(), "level=ERROR"); n != 1 {
		t.Errorf("%d errors, want 1:\n%s", n, e.log)
	}
	e.door.SetTarget(e.fake.URL())
	e.step(time.Minute)
	if e.exists(guest) {
		t.Error("the guest was not removed once the server was up")
	}
	e.wantStatus(200)
}

func TestStopsWhileWaitingForTheServer(t *testing.T) {
	e := newEnv(t)
	e.door.SetTarget("")
	cancel, wait := e.start()
	e.clock.WaitForTimers(t, 1)
	cancel()
	if err := wait(); err != nil {
		t.Errorf("got %v", err)
	}
}

func TestTroubleAtTheStartIsToldAndRetried(t *testing.T) {
	for name, tc := range map[string]struct {
		change, repair func(*env)
		want           string
	}{
		"server ID": {
			func(e *env) { e.door.SetTarget(fakejellyfin.New(e.t).URL()) },
			func(e *env) { e.door.SetTarget(e.fake.URL()) }, core.ErrServerMismatch.Error(),
		},
		"key": {
			func(e *env) { e.setKey(core.NewSecret("wrong")) },
			func(e *env) { e.setKey(e.fake.AddAPIKey()) }, core.ErrUnauthorized.Error(),
		},
		"not admin": {
			func(e *env) { e.setKey(e.fake.AddSession(e.fake.AddUser("kim", "pw", false), "tv").Token) },
			func(e *env) { e.setKey(e.fake.AddAPIKey()) }, core.ErrNotAdmin.Error(),
		},
		"no key file": {
			func(e *env) { e.rename(e.keyPath, e.keyPath+".away") },
			func(e *env) { e.rename(e.keyPath+".away", e.keyPath) }, "cannot read the credential file",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c, hook := newChat(t)
			e.webhook = hook
			guest := e.guest("sam", -time.Hour)
			tc.change(e)
			cancel, wait := e.start()
			e.clock.WaitForTimers(t, 1)
			e.wantStatus(503)
			contains(t, e.log.String(), "level=ERROR", "will keep trying", tc.want)
			for _, pause := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60} { // 243 seconds.
				calls := e.door.Calls()
				e.step(pause * time.Second)
				if e.door.Calls() == calls && name != "no key file" { // Without a key nobody is asked.
					t.Errorf("no new try after %d seconds", pause)
				}
			}
			if c.count() != 0 {
				t.Error("told before 5 minutes were over")
			}
			e.step(time.Minute)
			eventually(t, "a notice", func() bool { return c.count() == 1 })
			contains(t, strings.Join(c.take(), ""), "not being removed", tc.want)
			if n := strings.Count(e.log.String(), "level=ERROR"); n != 1 {
				t.Errorf("%d errors logged:\n%s", n, e.log)
			}
			if !e.exists(guest) {
				t.Fatal("removed without permission")
			}

			tc.repair(e)
			e.step(time.Minute)
			if e.exists(guest) {
				t.Error("not removed after the repair")
			}
			e.wantStatus(200)
			cancel()
			if err := wait(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOutageInTheMiddleAndHealth(t *testing.T) {
	e := newEnv(t)
	guest := e.guest("sam", 20*time.Second)
	e.start()
	e.clock.WaitForTimers(t, 1)
	e.wantStatus(200)

	e.door.SetTarget("")
	for range 3 {
		e.step(15 * time.Second)
	}
	e.wantStatus(200) // Exactly three intervals.
	e.step(15 * time.Second)
	e.wantStatus(503)
	if !e.exists(guest) {
		t.Fatal("removed through a closed door")
	}

	e.door.SetTarget(e.fake.URL())
	e.step(15 * time.Second)
	e.wantStatus(200)
	if e.exists(guest) {
		t.Error("not removed after the outage")
	}
	contains(t, e.log.String(), "will keep trying", "can be used again")
}

func TestAnotherServerBetweenPassesIsLeftAlone(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.clock.WaitForTimers(t, 1)

	other := fakejellyfin.New(t)
	e.door.SetTarget(other.URL())
	for range 4 {
		e.step(15 * time.Second)
	}
	e.wantStatus(503)
	if len(other.Requests()) == 0 {
		t.Fatal("the other server was never asked")
	}
	for _, r := range other.Requests() {
		if r.Path != "/System/Info/Public" {
			t.Errorf("sent %s %s to the other server", r.Method, r.Path)
		}
	}
	e.door.SetTarget(e.fake.URL())
	e.step(15 * time.Second)
	e.wantStatus(200)
}

func TestReplacedKeyIsPickedUp(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.clock.WaitForTimers(t, 1)
	guest := e.guest("sam", 0)

	e.fake.Fail("GET", "/Users", 401) // The key stops working in the middle of a pass.
	e.setKey(core.NewSecret("not-valid-yet"))
	for range 5 {
		e.step(15 * time.Second)
	}
	e.wantStatus(503)
	if !e.exists(guest) {
		t.Fatal("removed without a valid key")
	}
	e.setKey(e.fake.AddAPIKey())
	e.step(15 * time.Second)
	e.wantStatus(200)
	if e.exists(guest) {
		t.Error("the new key was not used")
	}
}

func TestLostAdminRightsAreNoticed(t *testing.T) {
	e := newEnv(t)
	guest := e.guest("sam", -time.Hour)
	e.fake.Fail("POST", "/Users/*/Policy", 403)
	e.start()
	e.clock.WaitForTimers(t, 1)
	e.wantStatus(503) // The user list was readable, but the guest still has access.
	e.fake.Fail("GET", "/Auth/Providers", 403)
	e.step(15 * time.Second)
	contains(t, e.log.String(), core.ErrNotAdmin.Error())
	e.step(15 * time.Second)
	if e.exists(guest) {
		t.Error("not removed once the rights were back")
	}
}

func TestWrongClockChangesNothing(t *testing.T) {
	for _, offset := range []time.Duration{-5 * time.Minute, 5 * time.Minute} {
		e := newEnv(t)
		guest := e.guest("sam", -time.Hour)
		e.door.SetOffset(offset)
		e.start()
		e.clock.WaitForTimers(t, 1)
		for range 4 {
			e.step(15 * time.Second)
		}
		if got := changes(e.fake); !e.exists(guest) || len(got) != 0 {
			t.Errorf("%v: changes %q", offset, got)
		}
		e.wantStatus(503)
		contains(t, e.log.String(), "clock is 5m0s", app.ErrClock.Error())

		e.door.SetOffset(offset - offset/300) // One second closer.
		e.step(15 * time.Second)
		if e.exists(guest) {
			t.Errorf("%v: not removed when the clocks were close enough", offset)
		}
		e.wantStatus(200)
		contains(t, e.log.String(), "clock is 4m59s")
	}
}

func TestClockWarningsAreLoggedOnce(t *testing.T) {
	e := newEnv(t)
	e.door.SetDate("")
	e.start()
	e.clock.WaitForTimers(t, 1)
	e.step(15 * time.Second)
	e.wantStatus(200)
	if n := strings.Count(e.log.String(), "does not report its time"); n != 1 {
		t.Errorf("%d warnings:\n%s", n, e.log)
	}
	e.door.SetOffset(0)
	e.step(15 * time.Second)
	contains(t, e.log.String(), "the clocks agree again")
}

func TestFoundServerIDIsSuggested(t *testing.T) {
	e := newEnv(t)
	id := e.id
	e.id = ""
	e.start()
	e.clock.WaitForTimers(t, 1)
	e.step(15 * time.Second)
	contains(t, e.log.String(), "PASSERBY_SERVER_ID", id)
	if n := strings.Count(e.log.String(), id); n != 1 {
		t.Errorf("logged %d times", n)
	}
}

func TestHealthTellsLittle(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser("kim", "pw", false)
	e.start()
	e.clock.WaitForTimers(t, 1)
	_, body := e.status()
	want := map[string]any{"status": "ok", "version": "v1.2.3", "last_success": "2030-01-02T03:00:00Z", "guard": false}
	if len(body) != len(want) {
		t.Errorf("got %v", body)
	}
	for key, value := range want {
		if body[key] != value {
			t.Errorf("%s: got %v, want %v", key, body[key], value)
		}
	}
	resp, err := http.Post("http://"+e.health+"/healthz", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", resp.StatusCode)
	}
	if err := CheckHealth(t.Context(), e.health); err != nil {
		t.Errorf("health check command: %v", err)
	}
}

// The app asks for the health before it creates a user.
func TestHealthFitsTheApp(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.clock.WaitForTimers(t, 1)
	checked, err := e.link().Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conn := checked.Connection
	conn.Server.HealthURL = "http://" + e.health + "/healthz"
	limit := app.TimeLimit{TTL: "1h"}
	create := func() ([]string, error) {
		created, err := app.New(conn, e.clock).Create(t.Context(), app.CreateRequest{Name: "sam", Limit: limit, DryRun: true})
		return created.Warnings, err
	}
	if warnings, err := create(); err != nil || slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "health") }) {
		t.Errorf("healthy: %q, %v", warnings, err)
	}
	e.door.SetDate("Wed, 02 Jan 2030 04:00:00 GMT")
	for range 4 {
		e.step(15 * time.Second)
	}
	if _, err := create(); err == nil || !strings.Contains(err.Error(), "not healthy") {
		t.Errorf("unhealthy: %v", err)
	}
	if err := CheckHealth(t.Context(), e.health); err == nil {
		t.Error("the health check command said all is well")
	}
}

func TestHealthURL(t *testing.T) {
	for listen, want := range map[string]string{
		"127.0.0.1:8098": "http://127.0.0.1:8098/healthz",
		"0.0.0.0:8098":   "http://127.0.0.1:8098/healthz",
		":8098":          "http://127.0.0.1:8098/healthz",
		"[::]:8098":      "http://[::1]:8098/healthz",
		"8098":           "",
	} {
		if got, err := HealthURL(listen); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q, %v", listen, got, err)
		}
	}
}
