package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

func openStore(t *testing.T) *config.Store {
	t.Helper()
	return openStoreIn(t, filepath.Join(t.TempDir(), "config"))
}

func openStoreIn(t *testing.T, dir string) *config.Store {
	t.Helper()
	store, err := config.Open(func(key string) string {
		if key == "JELLYTTL_CONFIG_DIR" {
			return dir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func save(t *testing.T, store *config.Store, name, url, serverID string, kind core.CredentialKind, token core.Secret) {
	t.Helper()
	server := config.Server{Name: name, URL: url, ServerID: serverID, AllowInsecure: true}
	if err := store.Save(server, core.Credential{Kind: kind, Token: token}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectReturnsAReadyClient(t *testing.T) {
	fake := fakejellyfin.New(t)
	admin := fake.AddUser("alex", "pw", true)
	store := openStore(t)
	save(t, store, "home", fake.URL(), fake.Info().ID, core.CredentialUserToken, fake.AddSession(admin, "cli").Token)
	save(t, store, "key", fake.URL(), fake.Info().ID, core.CredentialAPIKey, fake.AddAPIKey())

	for name, want := range map[string]struct {
		server   string
		identity core.Identity
	}{
		"":     {"home", core.Identity{UserID: admin, UserName: "alex"}},
		"home": {"home", core.Identity{UserID: admin, UserName: "alex"}},
		"key":  {"key", core.Identity{IsAPIKey: true}},
	} {
		conn, err := Connect(t.Context(), store, core.RealClock{}, name, "v1")
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if conn.Server.Name != want.server || conn.Identity != want.identity {
			t.Errorf("%q: got %+v, %+v", name, conn.Server, conn.Identity)
		}
		if _, err := conn.Client.ListUsers(t.Context()); err != nil {
			t.Errorf("%q: the client is not ready: %v", name, err)
		}
	}
}

func TestConnectNeverSendsTheTokenToAnotherServer(t *testing.T) {
	const token = "fake-token-hunter2"
	var mu sync.Mutex
	var seen []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.URL.Path)
		for name, values := range r.Header {
			if strings.Contains(strings.Join(values, " "), token) {
				t.Errorf("%s: the token was sent in %s", r.URL.Path, name)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"other","ServerName":"x","Version":"12.4.0","StartupWizardCompleted":true}`))
	}))
	defer other.Close()

	store := openStore(t)
	save(t, store, "home", other.URL, "expected", core.CredentialUserToken, core.NewSecret(token))
	conn, err := Connect(t.Context(), store, core.RealClock{}, "home", "v1")
	if !errors.Is(err, core.ErrServerMismatch) || conn.Client != nil {
		t.Errorf("got %v, %v", conn.Client, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "/System/Info/Public" {
		t.Errorf("requests: %q", seen)
	}
}

func TestConnectErrors(t *testing.T) {
	fake := fakejellyfin.New(t)
	fake.AddUser("alex", "pw", true)
	guest := fake.AddUser("sam", "pw", false)
	id := fake.Info().ID
	store := openStore(t)
	if _, err := Connect(t.Context(), store, core.RealClock{}, "", "v1"); !errors.Is(err, config.ErrNoDefault) {
		t.Errorf("no default: %v", err)
	}
	save(t, store, "guest", fake.URL(), id, core.CredentialUserToken, fake.AddSession(guest, "tv").Token)
	save(t, store, "revoked", fake.URL(), id, core.CredentialUserToken, core.NewSecret("gone"))
	save(t, store, "down", "http://127.0.0.1:1", id, core.CredentialUserToken, core.NewSecret("x"))

	for name, want := range map[string]error{
		"guest":   core.ErrNotAdmin,
		"revoked": core.ErrUnauthorized,
		"down":    core.ErrUnavailable,
		"nobody":  config.ErrUnknownServer,
	} {
		conn, err := Connect(t.Context(), store, core.RealClock{}, name, "v1")
		if !errors.Is(err, want) || conn.Client != nil {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
		if err != nil && !strings.Contains(err.Error(), name) {
			t.Errorf("%s: the error does not name the server: %v", name, err)
		}
	}
}

func TestConnectWithoutACredentialContactsNobody(t *testing.T) {
	fake := fakejellyfin.New(t)
	dir := filepath.Join(t.TempDir(), "config")
	store := openStoreIn(t, dir)
	save(t, store, "home", fake.URL(), fake.Info().ID, core.CredentialAPIKey, fake.AddAPIKey())
	if err := os.Remove(filepath.Join(dir, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Connect(t.Context(), store, core.RealClock{}, "home", "v1"); !errors.Is(err, config.ErrNoCredential) {
		t.Errorf("got %v", err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}
