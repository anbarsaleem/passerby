package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
)

func TestLoopbackURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:8096":  "http://127.0.0.1:8096",
		"http://127.0.0.1:8096/": "http://127.0.0.1:8096",
		"http://localhost:8096":  "http://127.0.0.1:8096",
		"http://[::1]:8096":      "http://[::1]:8096",
	} {
		if got, err := loopbackURL(in); err != nil || got != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"", "127.0.0.1:8096", "https://127.0.0.1", "http://jellyfin.example.com", "http://192.0.2.1:8096",
		"http://0.0.0.0:8096", "http://[2001:db8::1]", "http://localhost.example.com", "http://127.0.0.1.example.com",
		"http://127.0.0.1@jellyfin.example.com", "http://alex@127.0.0.1", "http://127.0.0.1/jellyfin", "http://2130706433",
	} {
		if got, err := loopbackURL(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
}

func TestRefusesServerInUse(t *testing.T) {
	fake := fakejellyfin.New(t)
	_, err := setUp(t.Context(), fake.URL(), "", time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "already set up") {
		t.Errorf("err = %v", err)
	}
	if n := len(fake.Requests()); n != 1 {
		t.Errorf("%d requests were sent, want only the check", n)
	}
}

func TestDoesNotFollowRedirects(t *testing.T) {
	var reached atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached.Store(true)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := setUp(ctx, redirect.URL, "", 10*time.Millisecond); err == nil {
		t.Error("set up a server that only redirects")
	}
	if reached.Load() {
		t.Error("followed a redirect")
	}
}

// newServer is a stand-in for a Jellyfin that has just been installed.
type newServer struct {
	mu        sync.Mutex
	starting  int // How many more requests get "not ready".
	scanning  int
	steps     []string
	name, pw  string
	completed bool
	libraries []core.Library
	paths     []string
	scans     int
}

func (n *newServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.starting > 0 {
		n.starting--
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	in := make(map[string]any)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) > 0 && json.Unmarshal(body, &in) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	step := r.Method + " " + r.URL.Path
	admin := strings.Contains(r.Header.Get("Authorization"), `Token="tok"`)
	isPublic := step == "GET /System/Info/Public" || step == "POST /Users/AuthenticateByName"
	if !isPublic && !admin && (n.completed || !strings.Contains(step, " /Startup/")) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if strings.Contains(step, " /Startup/") {
		n.steps = append(n.steps, step)
	}
	var out any
	switch step {
	case "GET /System/Info/Public":
		out = map[string]any{"Id": "abc", "Version": "12.4.0", "StartupWizardCompleted": n.completed}
	case "POST /Startup/Configuration", "POST /Startup/RemoteAccess":
	case "GET /Startup/User":
		n.name = "root"
		out = map[string]any{"Name": n.name}
	case "POST /Startup/User":
		if n.name == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		n.name, _ = in["Name"].(string)
		n.pw, _ = in["Password"].(string)
	case "POST /Startup/Complete":
		n.completed = true
	case "POST /Users/AuthenticateByName":
		if in["Username"] != n.name || in["Pw"] != n.pw || n.pw == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		out = map[string]any{"AccessToken": "tok"}
	case "POST /Library/VirtualFolders":
		q := r.URL.Query()
		var options struct {
			LibraryOptions struct{ PathInfos []struct{ Path string } }
		}
		if json.Unmarshal(body, &options) == nil && len(options.LibraryOptions.PathInfos) == 1 {
			n.paths = append(n.paths, options.LibraryOptions.PathInfos[0].Path)
		}
		n.libraries = append(n.libraries, core.Library{ID: "id-" + q.Get("name"), Name: q.Get("name"), CollectionType: q.Get("collectionType")})
	case "POST /Library/Refresh":
		n.scans++
	case "GET /Library/MediaFolders":
		out = map[string]any{"Items": n.libraries}
	case "GET /Items":
		ticks := 0
		if n.scans == 0 {
			n.scanning = 1
		}
		if n.scanning--; n.scanning < 0 {
			ticks = 1
		}
		out = map[string]any{"Items": []map[string]any{
			{"Id": "m", "Type": "Movie", "RunTimeTicks": 1}, {"Id": "e", "Type": "Episode", "RunTimeTicks": ticks},
		}}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if out == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func TestSetUp(t *testing.T) {
	n := &newServer{starting: 2, scanning: 2}
	web := httptest.NewServer(n)
	defer web.Close()
	s, err := setUp(t.Context(), web.URL, "", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	want := "POST /Startup/Configuration, GET /Startup/User, POST /Startup/User, POST /Startup/RemoteAccess, POST /Startup/Complete"
	if got := strings.Join(n.steps, ", "); got != want {
		t.Errorf("steps = %s", got)
	}
	if got := strings.Join(n.paths, ", "); got != "/media/movies, /media/shows" || n.scans != 1 {
		t.Errorf("paths = %s, %d scans", got, n.scans)
	}
	if s.ID != "abc" || s.Movies.ID != "id-Movies" || s.Shows.CollectionType != "tvshows" || s.Movie != "m" || s.Episode != "e" {
		t.Errorf("server = %+v", s)
	}
	if token := s.SignIn(t, s.AdminName, s.AdminPassword); token.Reveal() != "tok" {
		t.Error("cannot sign in as the admin")
	}
	if status := s.Call(t, core.Secret{}, http.MethodGet, "/Items", nil, nil); status != http.StatusUnauthorized {
		t.Errorf("without a token: status %d", status)
	}

	// A second run must not touch the same server.
	if _, err := setUp(t.Context(), web.URL, "", time.Millisecond); err == nil {
		t.Error("the server was set up twice")
	}
}

func TestMediaFolder(t *testing.T) {
	n := &newServer{}
	web := httptest.NewServer(n)
	defer web.Close()
	if _, err := setUp(t.Context(), web.URL, "/srv/films/", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(n.paths) != 2 || n.paths[0] != "/srv/films/movies" {
		t.Errorf("paths = %v", n.paths)
	}
}

func TestSetUpGivesUp(t *testing.T) {
	web := httptest.NewServer(&newServer{starting: 1 << 30})
	defer web.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := setUp(ctx, web.URL, "", time.Millisecond); err == nil {
		t.Error("expected an error")
	}
}
