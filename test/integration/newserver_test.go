//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/cli"
	"github.com/anbarsaleem/passerby/internal/core"
)

// newURLVariable names a second new server, which nothing else may have set up.
const newURLVariable = "PASSERBY_TEST_NEW_URL"

// container runs passerby with nothing but environment variables and a folder.
type container struct {
	t   *testing.T
	env map[string]string
	log lockedBuffer
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (c *container) run(ctx context.Context, out io.Writer, args ...string) int {
	return cli.Run(ctx, args, &cli.Deps{
		In: strings.NewReader(""), Out: out, Err: &c.log, Clock: clock{}, Version: cli.VersionInfo{Version: "test"},
		Getenv: func(name string) string { return c.env[name] }, IsTerminal: func(any) bool { return false },
	})
}

// serve runs the service until stop is called.
func (c *container) serve() (stop func()) {
	c.t.Helper()
	ctx, cancel := context.WithCancel(c.t.Context())
	done := make(chan int, 1)
	go func() { done <- c.run(ctx, io.Discard, "serve") }()
	stop = sync.OnceFunc(func() {
		cancel()
		if code := <-done; code != cli.ExitOK {
			c.t.Errorf("serve ended with code %d:\n%s", code, c.log.String())
		}
	})
	c.t.Cleanup(stop)
	return stop
}

func (c *container) await(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("%s: not in time:\n%s", what, c.log.String())
		}
	}
}

func (c *container) awaitLog(want string) {
	c.t.Helper()
	c.await(want, func() bool { return strings.Contains(c.log.String(), want) })
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestANewServerIsSetUp(t *testing.T) {
	address := os.Getenv(newURLVariable)
	if address == "" {
		t.Skip(newURLVariable + " is not set")
	}
	base, err := loopbackURL(address)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		URL: base, AdminName: "head usher", AdminPassword: core.NewSecret("correct horse, größer & 100%"),
		http: &http.Client{Transport: &http.Transport{Proxy: nil}}, poll: time.Second,
	}
	if err := s.waitUntilNew(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.guardClosesTheWizard(t)
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte(s.AdminPassword.Reveal()+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	guard := freePort(t)
	c := &container{t: t, env: map[string]string{
		"PASSERBY_CONFIG_DIR": filepath.Join(t.TempDir(), "config"), "PASSERBY_HEALTH_LISTEN": freePort(t),
		"PASSERBY_URL": base, "PASSERBY_SETUP_USER": s.AdminName, "PASSERBY_SETUP_PASSWORD_FILE": password,
		"PASSERBY_GUARD_LISTEN": guard,
	}}
	stop := c.serve()
	c.await("the health check", func() bool { return c.run(t.Context(), io.Discard, "healthcheck") == cli.ExitOK })

	// The server is closed, and the administrator is the one in the settings.
	if status, _ := s.anonymous(t, http.MethodGet, "/Startup/User"); status != http.StatusUnauthorized {
		t.Errorf("the setup wizard is still open: status %d", status)
	}
	s.AdminToken = s.SignIn(t, s.AdminName, s.AdminPassword)
	var users []account
	s.get(t, "/Users", &users)
	if len(users) != 1 || users[0].Name != s.AdminName {
		t.Errorf("users: %+v", users)
	}
	s.hasPasserbyKeys(t, 1)
	var devices struct{ Items []struct{ AppName string } }
	s.get(t, "/Devices", &devices)
	for _, d := range devices.Items {
		if d.AppName == "passerby" {
			t.Error("the sign-in for the setup is left")
		}
	}
	c.await("the guard", func() bool {
		conn, err := net.Dial("tcp", guard)
		if err != nil {
			return false
		}
		return conn.Close() == nil
	})

	// Guests can be made without any further step, and the service removes them.
	var out bytes.Buffer
	if code := c.run(t.Context(), &out, "create", "sam", "--ttl", "1h", "--json"); code != cli.ExitOK {
		t.Fatalf("create: code %d:\n%s", code, c.log.String())
	}
	var made struct {
		User     guestInfo
		Password core.Secret
	}
	if err := json.Unmarshal(out.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	token := s.SignIn(t, made.User.Name, made.Password)
	s.editPolicy(t, made.User.ID, object{"BlockedTags": []string{fmt.Sprintf("passerby.v1.exp=%d.act=delete.by=", time.Now().Unix())}})
	c.await("the end of the guest", func() bool { return !s.alive(t, token) })
	stop()

	// Only the key is used from now on, and nobody gets a second one unasked.
	if err := os.Remove(password); err != nil {
		t.Fatal(err)
	}
	c.log = lockedBuffer{}
	stop = c.serve()
	c.awaitLog("connected to the server")
	stop()
	s.hasPasserbyKeys(t, 1)
	s.revokePasserbyKeys(t)
	c.log = lockedBuffer{}
	stop = c.serve()
	c.awaitLog("passerby server remove jellyfin")
	s.hasPasserbyKeys(t, 0)

	// Unless someone asks for it, while the service runs.
	if err := os.WriteFile(password, []byte("wrong"), 0o400); err != nil {
		t.Fatal(err)
	}
	if code := c.run(t.Context(), io.Discard, "server", "remove", "jellyfin", "--yes"); code != cli.ExitOK {
		t.Fatalf("server remove: code %d:\n%s", code, c.log.String())
	}
	c.awaitLog("it is not tried again")
	s.hasPasserbyKeys(t, 0)
	if err := os.Remove(password); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(password, []byte(s.AdminPassword.Reveal()), 0o400); err != nil {
		t.Fatal(err)
	}
	c.awaitLog("connected to the server")
	stop()
	s.hasPasserbyKeys(t, 1)

	if strings.Contains(c.log.String(), s.AdminPassword.Reveal()) {
		t.Error("the password was logged")
	}
}

// guardClosesTheWizard tries everything that Jellyfin says is open to everyone
// before its setup is finished, and is for administrators after that.
func (s *Server) guardClosesTheWizard(t *testing.T) {
	t.Helper()
	const probe = "/Startup/Configuration" // Reading it changes nothing.
	if status, _ := s.anonymous(t, http.MethodGet, probe); status != http.StatusOK {
		t.Fatalf("%s on a new server: status %d", probe, status)
	}
	var doc struct {
		Paths map[string]map[string]struct{ Security []map[string][]string }
	}
	if _, body := s.anonymous(t, http.MethodGet, "/api-docs/openapi.json"); json.Unmarshal(body, &doc) != nil {
		t.Fatal("no description of the API")
	}
	x, tried := startGuard(t, s), 0
	for path, methods := range doc.Paths {
		for method, call := range methods {
			for _, scheme := range call.Security {
				for _, scopes := range scheme {
					if slices.Contains(scopes, "FirstTimeSetupOrElevated") {
						x.want(http.StatusUnauthorized, strings.ToUpper(method), path, nil)
						tried++
					}
				}
			}
		}
	}
	if tried < 15 {
		t.Errorf("only %d addresses were found", tried)
	}
}

type listedKey struct {
	AppName     string
	AccessToken core.Secret
}

func (s *Server) passerbyKeys(t *testing.T) []listedKey {
	t.Helper()
	var keys struct{ Items []listedKey }
	s.get(t, "/Auth/Keys", &keys)
	var ours []listedKey
	for _, k := range keys.Items {
		if k.AppName == "passerby" {
			ours = append(ours, k)
		}
	}
	return ours
}

func (s *Server) hasPasserbyKeys(t *testing.T, want int) {
	t.Helper()
	if n := len(s.passerbyKeys(t)); n != want {
		t.Errorf("%d API keys for passerby, want %d", n, want)
	}
}

func (s *Server) revokePasserbyKeys(t *testing.T) {
	t.Helper()
	for _, k := range s.passerbyKeys(t) {
		s.expect(t, s.AdminToken, http.MethodDelete, "/Auth/Keys/"+k.AccessToken.Reveal(), nil, http.StatusNoContent)
	}
}
