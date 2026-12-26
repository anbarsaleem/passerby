//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/guard"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
)

// guarded is the real server seen through the guard.
type guarded struct {
	t     *testing.T
	s     *Server
	url   string
	clock *fakeclock.Clock // Only moves on when a test wants the guard to ask again.
}

func startGuard(t *testing.T, s *Server) *guarded {
	t.Helper()
	clock := fakeclock.New(time.Now())
	x := startGuardWith(t, s, clock)
	x.clock = clock
	return x
}

// startGuardWith takes the test for a proxy, so that it can name any client.
func startGuardWith(t *testing.T, s *Server, clock core.Clock) *guarded {
	t.Helper()
	x := &guarded{t: t, s: s}
	g, err := guard.New(guard.Options{
		Server: s.URL, Trusted: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, Clock: clock, Log: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(g)
	t.Cleanup(front.Close)
	x.url = front.URL
	return x
}

func (x *guarded) forget() { x.clock.Advance(time.Minute) }

func (x *guarded) send(method, path string, header http.Header) (int, []byte) {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), callLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, x.url+path, nil)
	if err != nil {
		x.t.Fatal(err)
	}
	if header != nil {
		req.Header = header
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		x.t.Fatal(err)
	}
	return resp.StatusCode, data
}

func (x *guarded) want(status int, method, path string, header http.Header) []byte {
	x.t.Helper()
	got, data := x.send(method, path, header)
	if got != status {
		where, _, _ := strings.Cut(path, "?")
		x.t.Errorf("%s %s: status %d, want %d", method, where, got, status)
	}
	return data
}

func tokenHeader(token core.Secret) http.Header {
	return http.Header{"Authorization": {`MediaBrowser Token="` + url.QueryEscape(token.Reveal()) + `"`}}
}

// addGuardUser makes a user who sees only the movies, and signs them in.
func (s *Server) addGuardUser(t *testing.T, name string, guest bool) (id string, token core.Secret) {
	t.Helper()
	password := core.NewSecret("guard-password")
	var user struct {
		ID     string `json:"Id"`
		Policy core.Policy
	}
	if status := s.Call(t, s.AdminToken, "POST", "/Users/New", map[string]string{"Name": name, "Password": password.Reveal()}, &user); status != 200 {
		t.Fatalf("creating a user: status %d", status)
	}
	t.Cleanup(func() { _, _, _ = s.do(context.Background(), s.AdminToken, "DELETE", "/Users/"+user.ID, nil) })
	user.Policy.SetBool(core.FieldEnableAllFolders, false)
	if err := user.Policy.SetList(core.FieldEnabledFolders, []string{s.Movies.ID}); err != nil {
		t.Fatal(err)
	}
	if guest {
		user.Policy.SetBool(core.FieldEnableContentDownloading, false)
		expiry := time.Now().Add(time.Hour).Truncate(time.Second)
		if err := marker.Set(&user.Policy, core.Marker{Expires: expiry, Action: core.ActionDelete}); err != nil {
			t.Fatal(err)
		}
	}
	if status := s.Call(t, s.AdminToken, "POST", "/Users/"+user.ID+"/Policy", user.Policy, nil); status != 204 {
		t.Fatalf("setting the policy: status %d", status)
	}
	return user.ID, s.SignIn(t, name, password)
}

func looksLikeMP4(data []byte) bool { return len(data) > 1000 && string(data[4:8]) == "ftyp" }

func TestGuardPlayback(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	_, guest := s.addGuardUser(t, "guarded guest", true)
	stream := "/Videos/" + s.Movie + "/stream.mp4?static=true"
	if status, data, err := s.do(t.Context(), core.Secret{}, "GET", stream, nil); err != nil || status != 200 || !looksLikeMP4(data) {
		t.Fatalf("Jellyfin itself: status %d, %v", status, err)
	}
	x.want(401, "GET", stream, nil)
	x.want(401, "HEAD", stream, nil)

	for name, token := range map[string]core.Secret{"admin": s.AdminToken, "guest": guest} {
		key := "&ApiKey=" + token.Reveal()
		full := x.want(200, "GET", stream+key, nil) // As the web client's player does.
		if !looksLikeMP4(full) {
			t.Errorf("%s: %d bytes that are no film", name, len(full))
		}
		x.want(200, "GET", stream+"&mediaSourceId="+s.Movie, tokenHeader(token))
		x.want(200, "GET", stream+"&api_key="+token.Reveal(), nil)

		// Seeking.
		h := tokenHeader(token)
		h.Set("Range", "bytes=1000-1999")
		if part := x.want(206, "GET", stream, h); !bytes.Equal(part, full[1000:2000]) {
			t.Errorf("%s: the part is not from the film", name)
		}

		query := "?mediaSourceId=" + s.Movie + "&deviceId=guard-" + name + "&playSessionId=guard-" + name +
			"&videoCodec=h264&audioCodec=aac&segmentContainer=ts&videoBitrate=300000&maxWidth=160&segmentLength=3" + key
		master := "/Videos/" + s.Movie + "/master.m3u8" + query
		x.want(401, "GET", strings.TrimSuffix(master, key), nil)
		playlist := x.want(200, "GET", master, nil)
		main := x.follow(master, playlist)
		if len(main) == 0 {
			t.Fatalf("%s: no playlist in %q", name, playlist)
		}
		segments := x.follow(main[0], x.want(200, "GET", main[0], nil))
		if len(segments) < 2 {
			t.Fatalf("%s: %d segments", name, len(segments))
		}
		for _, segment := range []string{segments[len(segments)-1], segments[0]} { // Seeking to the end and back.
			if data := x.want(200, "GET", segment, nil); len(data) < 188 || data[0] != 0x47 {
				t.Errorf("%s: %d bytes that are no segment", name, len(data))
			}
			x.want(401, "GET", strings.ReplaceAll(segment, "ApiKey="+token.Reveal(), ""), nil)
		}
	}
}

// follow returns the addresses in a playlist, which are relative to its own.
func (x *guarded) follow(address string, playlist []byte) (out []string) {
	base, err := url.Parse(address)
	if err != nil {
		x.t.Fatal(err)
	}
	for line := range strings.Lines(string(playlist)) {
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		ref, err := base.Parse(line)
		if err != nil {
			x.t.Fatal(err)
		}
		out = append(out, ref.RequestURI())
	}
	return out
}

func TestGuardLimits(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	id, guest := s.addGuardUser(t, "guarded limits", true)
	_, other := s.addGuardUser(t, "guarded other", false)
	h := tokenHeader(guest)
	film, hidden := "/Videos/"+s.Movie, "/Videos/"+s.Episode

	for _, path := range []string{
		hidden + "/stream?static=true", hidden + "/master.m3u8?mediaSourceId=" + s.Episode, "/Audio/" + s.Episode + "/stream.mp3",
		film + "/stream?static=true&mediaSourceId=" + s.Episode, film + "/" + s.Episode + "/Subtitles/0/Stream.vtt",
		"/Items/" + s.Movie + "/File", "/Items/" + s.Movie + "/Download", "/Users", "/System/Configuration", "/System/Configuration/network",
	} {
		x.want(403, "GET", path, h)
	}
	x.want(403, "POST", "/Library/Media/Updated", h)
	x.want(200, "GET", hidden+"/stream?static=true", tokenHeader(s.AdminToken))
	x.want(200, "GET", "/Items/"+s.Movie+"/File", tokenHeader(other))
	for _, path := range []string{"/Users/Me", "/Users/" + id, "/System/Configuration/encoding", "/Items/" + s.Movie, "/UserViews", "/System/Info"} {
		x.want(200, "GET", path, h)
	}
	x.want(401, "POST", "/System/Restart", nil)
	x.want(403, "POST", "/System/Restart", h)
	x.want(403, "POST", "/System/Shutdown", tokenHeader(other))

	// This is how a browser asks before it plays from another site.
	preflight := http.Header{"Origin": {"https://app.example.com"}, "Access-Control-Request-Method": {"GET"}}
	if data := x.want(204, "OPTIONS", film+"/stream", preflight); len(data) != 0 {
		t.Errorf("OPTIONS sent %d bytes", len(data))
	}
	if data := x.want(405, "OPTIONS", film+"/stream", nil); looksLikeMP4(data) {
		t.Error("OPTIONS sent the film")
	}
}

func TestGuardAfterExpiry(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	id, guest := s.addGuardUser(t, "guarded leaver", true)
	stream := "/Videos/" + s.Movie + "/stream?static=true&ApiKey=" + guest.Reveal()
	x.want(200, "GET", stream, nil)
	if status := s.Call(t, s.AdminToken, "DELETE", "/Users/"+id, nil, nil); status != 204 {
		t.Fatalf("removing the guest: status %d", status)
	}
	x.forget()
	x.want(401, "GET", stream, nil)

	// The guard keeps to the time by itself, too.
	_, guest = s.addGuardUser(t, "guarded overdue", true)
	stream = "/Videos/" + s.Movie + "/stream?static=true&ApiKey=" + guest.Reveal()
	x.want(200, "GET", stream, nil)
	x.clock.Advance(time.Hour)
	x.want(401, "GET", stream, nil)
	x.want(401, "GET", "/LiveTv/Channels", tokenHeader(guest))
	if status := s.Call(t, guest, "GET", "/Users/Me", nil, nil); status != 200 {
		t.Errorf("Jellyfin itself: status %d", status)
	}
}

// TestGuardReadsLikeJellyfin compares what both make of the same request.
func TestGuardReadsLikeJellyfin(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	token := s.AdminToken.Reveal()
	var key struct {
		Items []struct{ AccessToken string }
	}
	if status := s.Call(t, s.AdminToken, "POST", "/Auth/Keys?app=guard", nil, nil); status != 204 {
		t.Fatalf("making a key: status %d", status)
	}
	if status := s.Call(t, s.AdminToken, "GET", "/Auth/Keys", nil, &key); status != 200 || len(key.Items) == 0 {
		t.Fatalf("reading the keys: status %d", status)
	}
	x.want(200, "GET", "/Videos/"+s.Episode+"/stream?static=true&ApiKey="+key.Items[0].AccessToken, nil)

	for _, header := range []string{
		`MediaBrowser Token="T"`, `mediabrowser Token=T`, `MediaBrowser Device="a, Token=b", Token="T"`, `MediaBrowser Client=Token="T"`,
		`MediaBrowser Token=,T`, `MediaBrowser Token = "T"`, `MediaBrowser Token="T" `, `MediaBrowser token="T"`, `Bearer T`, `MediaBrowser  Token="T"`,
		`MediaBrowser Token="x", Token="T"`, `MediaBrowser Token="T",`, `MediaBrowser Device="a\"b", Token="T"`, fmt.Sprintf(`MediaBrowser Token="%%%02x%s"`, token[0], token[1:]),
	} {
		h := http.Header{"Authorization": {strings.ReplaceAll(header, "T\"", token+"\"")}}
		if strings.HasSuffix(header, "T") {
			h = http.Header{"Authorization": {strings.TrimSuffix(header, "T") + token}}
		}
		jellyfin, _ := x.send("GET", "/Users/Me", h)
		if status, _ := x.send("GET", "/Videos/"+s.Movie+"/stream?static=true", h); (status == 200) != (jellyfin == 200) && status != 400 {
			t.Errorf("%s: the guard says %d, Jellyfin %d", header, status, jellyfin)
		}
	}
	// Other ways to write an address: whatever Jellyfin plays, the guard stops.
	id := s.Movie
	for _, path := range []string{
		"/Videos/{id}/stream/", "/VIDEOS/{id}/STREAM", "/%56ideos/{id}/s%74ream", "//Videos/{id}/stream", "/Videos//{id}/stream", "/web/../Videos/{id}/stream",
		"/web/%2e%2e/Videos/{id}/stream", "/Videos%2F{id}/stream", "/Videos/%7B{id}%7D/stream", "/Videos/{id}/stream;x", "/%2556ideos/{id}/stream", "/Videos%5C{id}/stream",
		"/Vide%C5%BFos/{id}/stream", "/Videos/{id}/%C5%BFtream", "/Videos/({id})/stream", "/emby/Videos/{id}/stream", "/Videos/{id}/stream%20", "/Videos/{id}/stream%00",
	} {
		path = strings.ReplaceAll(path, "{id}", id) + "?static=true"
		open := "refused"
		if status, data, err := s.do(t.Context(), core.Secret{}, "GET", path, nil); err == nil && status == 200 && looksLikeMP4(data) {
			open = "played"
		}
		status, _ := x.send("GET", path, nil)
		t.Logf("%s: Jellyfin %s, guard %d", path, open, status)
		if status != 400 && status != 401 {
			t.Errorf("%s: the guard says %d", path, status)
		}
	}
}

// TestGuardSpeed reports what the guard adds. It only fails if something hangs.
func TestGuardSpeed(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	h := tokenHeader(s.AdminToken)
	h.Set("Range", "bytes=0-99")
	path := "/Videos/" + s.Movie + "/stream?static=true"
	const rounds = 200
	measure := func(base string, before func()) time.Duration {
		y := *x
		y.url = base
		var took []time.Duration
		for range rounds {
			before()
			began := time.Now()
			y.want(206, "GET", path, h.Clone())
			took = append(took, time.Since(began))
		}
		slices.Sort(took)
		return took[rounds/2]
	}
	direct := measure(s.URL, func() {})
	cached := measure(x.url, func() {})
	checked := measure(x.url, x.forget)
	t.Logf("median of %d: direct %v, through the guard %v from the cache and %v with a check", rounds, direct, cached, checked)
}
