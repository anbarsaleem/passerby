// Package integration tests against a real, throwaway Jellyfin.
//
// The tests need the build tag "integration" and the address of a new server in
// JELLYTTL_TEST_URL. The harness itself has no tag, so that it is always checked.
package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	urlVariable   = "JELLYTTL_TEST_URL"
	mediaVariable = "JELLYTTL_TEST_MEDIA"
	defaultMedia  = "/media"
	setUpLimit    = 4 * time.Minute
	callLimit     = 30 * time.Second
	maxAnswer     = 8 << 20
	scanAgain     = 20 // Polls.
)

// Server is a real Jellyfin that the harness set up.
type Server struct {
	URL           string
	ID            string
	Version       string
	AdminName     string
	AdminPassword core.Secret
	AdminToken    core.Secret
	// Each library holds one item.
	Movies, Shows  core.Library
	Movie, Episode string // Item ids.

	http  *http.Client
	media string
	poll  time.Duration
}

var shared struct {
	once   sync.Once
	server *Server
	err    error
}

// Start sets up the server on the first call and returns the same one after
// that. It skips the test if there is no address.
func Start(t testing.TB) *Server {
	t.Helper()
	address := os.Getenv(urlVariable)
	if address == "" {
		t.Skip(urlVariable + " is not set")
	}
	shared.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), setUpLimit)
		defer cancel()
		shared.server, shared.err = setUp(ctx, address, os.Getenv(mediaVariable), time.Second)
	})
	if shared.err != nil {
		t.Fatalf("cannot set up the test server: %v", shared.err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("this failed with Jellyfin %s", shared.server.Version)
		}
	})
	return shared.server
}

// is1011 is true for Jellyfin 10.11, where a few answers differ from 12.4.
func (s *Server) is1011() bool { return strings.HasPrefix(s.Version, "10.11.") }

// Call sends in as JSON, unless it is nil, and returns the status. A successful
// answer is decoded into out, unless that is nil. The token may be empty.
func (s *Server) Call(t testing.TB, token core.Secret, method, path string, in, out any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callLimit)
	defer cancel()
	status, body, err := s.do(ctx, token, method, path, in)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil && status/100 == 2 {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return status
}

// SignIn returns a new token for a user.
func (s *Server) SignIn(t testing.TB, name string, password core.Secret) core.Secret {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callLimit)
	defer cancel()
	token, err := s.signIn(ctx, name, password)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// loopbackURL refuses every address that could be someone's real server.
func loopbackURL(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil {
		return "", errors.New("the address is not a URL")
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1" // Do not trust the resolver.
	}
	ip := net.ParseIP(host)
	switch {
	case u.Scheme != "http":
		return "", errors.New("the address must start with http://")
	case ip == nil || !ip.IsLoopback():
		return "", errors.New("refusing a server that is not on a loopback address")
	case u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "":
		return "", errors.New("the address must be only a host and a port")
	}
	base := "http://" + ip.String()
	if ip.To4() == nil {
		base = "http://[" + ip.String() + "]"
	}
	if u.Port() != "" {
		base += ":" + u.Port()
	}
	return base, nil
}

func setUp(ctx context.Context, address, media string, poll time.Duration) (*Server, error) {
	base, err := loopbackURL(address)
	if err != nil {
		return nil, err
	}
	s := &Server{
		URL:           base,
		AdminName:     "admin",
		AdminPassword: core.NewSecret(rand.Text()),
		http: &http.Client{
			Transport: &http.Transport{Proxy: nil}, // A proxy could lead elsewhere, and so could a redirect.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		media: strings.TrimRight(media, "/"),
		poll:  poll,
	}
	if s.media == "" {
		s.media = defaultMedia
	}
	if err := s.waitUntilNew(ctx); err != nil {
		return nil, err
	}
	if err := s.completeWizard(ctx); err != nil {
		return nil, err
	}
	if s.AdminToken, err = s.signIn(ctx, s.AdminName, s.AdminPassword); err != nil {
		return nil, err
	}
	return s, s.addMedia(ctx)
}

// waitUntilNew waits for the server to start and refuses one that is in use.
func (s *Server) waitUntilNew(ctx context.Context) error {
	return s.until(ctx, "the server to start", func() (bool, error) {
		status, body, err := s.do(ctx, core.Secret{}, http.MethodGet, "/System/Info/Public", nil)
		if err != nil || status != http.StatusOK {
			return false, nil // Still starting.
		}
		var info struct {
			ID, Version            string
			StartupWizardCompleted *bool
		}
		if err := json.Unmarshal(body, &info); err != nil || info.ID == "" {
			return false, nil
		}
		if info.StartupWizardCompleted == nil || *info.StartupWizardCompleted {
			return false, errors.New("refusing a server that was already set up: start a new one")
		}
		s.ID, s.Version = info.ID, info.Version
		return true, nil
	})
}

func (s *Server) completeWizard(ctx context.Context) error {
	type object map[string]any
	for _, step := range []struct {
		method, path string
		in           any
	}{
		{http.MethodPost, "/Startup/Configuration", object{"UICulture": "en-US", "MetadataCountryCode": "US", "PreferredMetadataLanguage": "en"}},
		{http.MethodGet, "/Startup/User", nil}, // This makes the first user, which the next step changes.
		{http.MethodPost, "/Startup/User", object{"Name": s.AdminName, "Password": s.AdminPassword.Reveal()}},
		{http.MethodPost, "/Startup/RemoteAccess", object{"EnableRemoteAccess": true, "EnableAutomaticPortMapping": false}},
		{http.MethodPost, "/Startup/Complete", nil},
	} {
		if err := s.must(ctx, step.method, step.path, step.in, nil); err != nil {
			return err
		}
	}
	return nil
}

// addMedia adds the libraries from the server's media folder and waits until it
// has scanned them.
func (s *Server) addMedia(ctx context.Context) error {
	for _, l := range []struct{ name, kind, path string }{
		{"Movies", "movies", s.media + "/movies"},
		{"Shows", "tvshows", s.media + "/shows"},
	} {
		query := url.Values{"name": {l.name}, "collectionType": {l.kind}, "refreshLibrary": {"false"}}
		options := map[string]any{"LibraryOptions": map[string]any{
			"Enabled": true, "EnableRealtimeMonitor": false, "EnableInternetProviders": false,
			"PathInfos": []any{map[string]string{"Path": l.path}},
		}}
		if err := s.must(ctx, http.MethodPost, "/Library/VirtualFolders?"+query.Encode(), options, nil); err != nil {
			return err
		}
	}

	var folders struct{ Items []core.Library }
	if err := s.must(ctx, http.MethodGet, "/Library/MediaFolders", nil, &folders); err != nil {
		return err
	}
	for _, l := range folders.Items {
		switch l.Name {
		case "Movies":
			s.Movies = l
		case "Shows":
			s.Shows = l
		}
	}
	if s.Movies.ID == "" || s.Shows.ID == "" {
		return errors.New("the new libraries are not in the list")
	}

	polls := 0
	return s.until(ctx, "the library scan", func() (bool, error) {
		// One scan for both libraries: the server may drop a request that comes in
		// while it scans.
		if polls%scanAgain == 0 {
			if err := s.must(ctx, http.MethodPost, "/Library/Refresh", nil, nil); err != nil {
				return false, err
			}
		}
		polls++
		var found struct {
			Items []struct {
				ID, Type     string
				RunTimeTicks int64
			}
		}
		if err := s.must(ctx, http.MethodGet, "/Items?recursive=true&includeItemTypes=Movie,Episode", nil, &found); err != nil {
			return false, err
		}
		for _, i := range found.Items {
			switch {
			case i.RunTimeTicks == 0: // Found, but not read yet.
			case i.Type == "Movie":
				s.Movie = i.ID
			case i.Type == "Episode":
				s.Episode = i.ID
			}
		}
		return s.Movie != "" && s.Episode != "", nil
	})
}

func (s *Server) signIn(ctx context.Context, name string, password core.Secret) (core.Secret, error) {
	status, body, err := s.do(ctx, core.Secret{}, http.MethodPost, "/Users/AuthenticateByName",
		map[string]string{"Username": name, "Pw": password.Reveal()})
	if err != nil {
		return core.Secret{}, err
	}
	var out struct{ AccessToken core.Secret }
	if status != http.StatusOK || json.Unmarshal(body, &out) != nil || out.AccessToken.IsEmpty() {
		return core.Secret{}, fmt.Errorf("signing in failed with status %d", status)
	}
	return out.AccessToken, nil
}

// must is do as the admin, once there is one, for calls that have to succeed.
func (s *Server) must(ctx context.Context, method, path string, in, out any) error {
	status, body, err := s.do(ctx, s.AdminToken, method, path, in)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return fmt.Errorf("%s %s: status %d", method, path, status)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

func (s *Server) do(ctx context.Context, token core.Secret, method, path string, in any) (int, []byte, error) {
	// A token brings its own device. Naming another one would add a session.
	auth := `MediaBrowser Token="` + url.QueryEscape(token.Reveal()) + `"`
	if token.IsEmpty() {
		auth = deviceHeader(rand.Text())
	}
	return s.send(ctx, http.Header{"Authorization": {auth}}, method, path, in)
}

// deviceHeader is for a sign-in, which ends an earlier one on the same device.
func deviceHeader(id string) string {
	return `MediaBrowser Client="jellyttl-tests", Device="tests", DeviceId="` + id + `", Version="1"`
}

// send adds nothing to the header but the content type.
func (s *Server) send(ctx context.Context, header http.Header, method, path string, in any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header = header.Clone()
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	return resp.StatusCode, data, err
}

func (s *Server) until(ctx context.Context, what string, done func() (bool, error)) error {
	for {
		if ok, err := done(); ok || err != nil {
			return err
		}
		select {
		case <-time.After(s.poll):
		case <-ctx.Done():
			return fmt.Errorf("gave up waiting for %s: %w", what, ctx.Err())
		}
	}
}
