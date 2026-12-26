package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestCheckNewName(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser("Kim", "pw", false)
	if err := e.CheckNewName(t.Context(), "sam"); err != nil {
		t.Error(err)
	}
	if err := e.CheckNewName(t.Context(), "kim"); err == nil || !strings.Contains(err.Error(), "taken by user \"Kim\"") {
		t.Errorf("taken: %v", err)
	}
	if _, ok := errors.AsType[InputError](e.CheckNewName(t.Context(), "a/b")); !ok {
		t.Error("a bad name is not an input error")
	}
}

func TestAnIDNeverMatchesAName(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.RemoveUser(id)
	other := e.addGuest(t, id, time.Hour)
	if _, err := e.Revoke(t.Context(), id); !errors.Is(err, ErrNoUser) || !errors.Is(err, core.ErrNotFound) {
		t.Errorf("revoke: %v", err)
	}
	if _, err := e.Extend(t.Context(), id, ttlOf("1h")); !errors.Is(err, ErrNoUser) {
		t.Errorf("extend: %v", err)
	}
	if m, err := managed(e.user(t, other)); err != nil || !m.Expires.Equal(start.Add(time.Hour)) {
		t.Errorf("the other user was changed: %+v, %v", m, err)
	}
	// A proxy's 404 does not prove that a user is gone.
	e.fake.Fail("GET", "/Users", http.StatusNotFound)
	if _, err := e.Show(t.Context(), other); err == nil || errors.Is(err, ErrNoUser) {
		t.Errorf("404: %v", err)
	}
}

func TestParseLimit(t *testing.T) {
	zone := time.FixedZone("", 3600)
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, zone)
	for text, want := range map[string]time.Time{
		"1d12h": now.Add(36 * time.Hour), "2030-01-03": time.Date(2030, 1, 3, 23, 59, 59, 0, zone),
		"2030-01-03 18:00": time.Date(2030, 1, 3, 18, 0, 0, 0, zone), "2030-01-03T18:00:00Z": time.Date(2030, 1, 3, 18, 0, 0, 0, time.UTC),
		"": {}, "soon": {}, "18:00": {},
	} {
		got, err := ParseLimit(text, zone).End(time.Time{}, now)
		if (err != nil) != want.IsZero() || !got.Equal(want) {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
}

func TestSetHealthURL(t *testing.T) {
	store, err := config.Open(func(string) string { return filepath.Join(t.TempDir(), "config") })
	if err != nil {
		t.Fatal(err)
	}
	key := core.Credential{Kind: core.CredentialAPIKey, Token: core.NewSecret("x")}
	if err := store.Save(config.Server{Name: "home", URL: "https://jellyfin.example.com", ServerID: "1"}, key); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ server, address, saved string }{
		{"home", "http://127.0.0.1:8098/healthz/", "http://127.0.0.1:8098/healthz"}, {"home", "nonsense", ""}, {"nobody", "", ""}, {"home", "", ""},
	} {
		err := SetHealthURL(store, c.server, c.address)
		if wrong := c.address == "nonsense" || c.server == "nobody"; wrong != (err != nil) {
			t.Errorf("%+v: %v", c, err)
		} else if server, _ := store.Server("home"); !wrong && server.HealthURL != c.saved {
			t.Errorf("%+v: saved %q", c, server.HealthURL)
		}
	}
}

func TestCheckHealthURL(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer s.Close()
	if err := CheckHealthURL(t.Context(), s.URL+"/healthz"); err != nil {
		t.Error(err)
	}
	if _, ok := errors.AsType[HealthError](CheckHealthURL(t.Context(), s.URL)); !ok {
		t.Error("503 is not a health error")
	}
	if _, ok := errors.AsType[InputError](CheckHealthURL(t.Context(), "127.0.0.1:1")); !ok {
		t.Error("no scheme is not an input error")
	}
}

func TestNamesThatLookLikeIDs(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{strings.Repeat("0a", 16), strings.Repeat("0A", 16), "00000000-0000-0000-0000-00000000000a"} {
		if err := CheckName(name); err == nil || !strings.Contains(err.Error(), "look like a user ID") {
			t.Errorf("%q: %v", name, err)
		}
		if _, err := e.Show(t.Context(), name); !errors.Is(err, ErrNoUser) || !strings.Contains(err.Error(), "taken as an ID, never as a name") {
			t.Errorf("%q: %v", name, err)
		}
	}
	if err := CheckName(strings.Repeat("0a", 15)); err != nil {
		t.Error(err)
	}
}

func TestLocalAddress(t *testing.T) {
	for address, want := range map[string]bool{
		"http://127.0.0.1:8096": true, "http://[::1]:8096": true, "http://10.1.2.3": true, "http://[fd00::1]": true, "http://100.64.0.1": true,
		"http://169.254.1.1": true, "http://[::ffff:10.0.0.1]": true, "http://localhost:8096": true, "https://media/jellyfin": true,
		"https://Jellyfin.LOCAL.:8096": true, "https://jellyfin.lan": true,
		"http://media.home": true, "http://media.localdomain": true, "http://media.fritz.box": true, "https://media.tail0000.ts.net": true,
		"https://jellyfin.example.com": false, "https://203.0.113.5": false, "https://[2001:db8::1]:8920": false, "https://local.example.com": false, "https://home.example.com": false,
	} {
		if got := LocalAddress(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
