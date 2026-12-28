//go:build integration

package integration

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
	"github.com/anbarsaleem/passerby/internal/marker"
	"github.com/anbarsaleem/passerby/internal/reaper"
)

const home, elsewhere = "203.0.113.7", "203.0.113.8"

// client is the header of a request from an address. The token may be empty.
func client(address string, token core.Secret) http.Header {
	h := http.Header{}
	if !token.IsEmpty() {
		h = tokenHeader(token)
	}
	h.Set("X-Forwarded-For", address)
	return h
}

var nobody core.Secret

func TestGuardGrants(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	_, guest := s.addGuardUser(t, "guarded player", true)
	film := "/Videos/" + s.Movie
	stream := film + "/stream.mp4?static=true&mediaSourceId=" + s.Movie
	x.want(401, "GET", stream, client(home, nobody))
	x.want(200, "POST", "/Items/"+s.Movie+"/PlaybackInfo", client(home, guest))
	if data := x.want(200, "GET", stream, client(home, nobody)); !looksLikeMP4(data) {
		t.Errorf("%d bytes that are no film", len(data))
	}
	h := client(home, nobody)
	h.Set("Range", "bytes=1000-1999")
	x.want(206, "GET", stream, h)
	for _, path := range []string{stream, film + "/" + s.Movie + "/Attachments/0"} {
		x.want(401, "GET", path, client(elsewhere, nobody))
	}
	x.want(401, "GET", "/Videos/"+s.Episode+"/stream?static=true", client(home, nobody))
	x.want(401, "GET", "/Items/"+s.Movie+"/File", client(home, nobody))
	x.want(401, "GET", stream+"&ApiKey=0123", client(home, nobody))

	// Jellyfin itself wants a token for its usual HLS, so there is nothing to open.
	query := "?mediaSourceId=" + s.Movie + "&deviceId=grants&playSessionId=grants" + "&videoCodec=h264&audioCodec=aac&videoBitrate=300000&maxWidth=160&segmentLength=3"
	if status, _, err := s.do(t.Context(), core.Secret{}, "GET", film+"/master.m3u8"+query, nil); err != nil || status != 401 {
		t.Errorf("Jellyfin itself: status %d, %v", status, err)
	}
	x.want(401, "GET", film+"/master.m3u8"+query, client(home, nobody))

	// The playlists for live TV work with films, too, and name parts without a token.
	for _, container := range []string{"ts", "mp4"} {
		live := film + "/live.m3u8" + query + "&segmentContainer=" + container + "&container=" + container
		parts := x.follow(live, x.want(200, "GET", live, client(home, guest)))
		if len(parts) == 0 || strings.Contains(parts[0], "?") {
			t.Fatalf("%s: parts %q", container, parts)
		}
		if data := x.want(200, "GET", parts[0], client(home, nobody)); len(data) < 188 {
			t.Errorf("%s: %d bytes that are no part", container, len(data))
		}
		x.want(401, "GET", parts[0], client(elsewhere, nobody))
		x.want(401, "GET", strings.Replace(parts[0], s.Movie, s.Episode, 1), client(home, nobody))
	}

	if status := s.Call(t, guest, "POST", "/Sessions/Logout", nil, nil); status != 204 {
		t.Fatalf("signing out: status %d", status)
	}
	x.forget()
	x.want(401, "GET", stream, client(home, nobody))
}

//go:embed testdata/font.mkv
var withFont []byte

// mediaFolder is where the test can change the server's films.
func (s *Server) mediaFolder(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(s.media, "movies")); err != nil {
		t.Skip("the server's media folder is not here")
	}
	return filepath.Join(s.media, "movies")
}

func TestGuardAttachments(t *testing.T) {
	s := Start(t)
	folder := filepath.Join(s.mediaFolder(t), "With Font (2021)")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Skipf("the server's media folder cannot be changed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(folder, "With Font (2021).mkv"), withFont, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(folder)
		_, _, _ = s.do(context.Background(), s.AdminToken, "POST", "/Library/Refresh", nil)
	})
	id, polls := "", 0
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	err := s.until(ctx, "the new film", func() (bool, error) {
		if polls%scanAgain == 0 {
			_ = s.must(ctx, "POST", "/Library/Refresh", nil, nil)
		}
		polls++
		var found struct {
			Items []struct {
				ID, Name     string
				RunTimeTicks int64
			}
		}
		err := s.must(ctx, "GET", "/Items?recursive=true&includeItemTypes=Movie", nil, &found)
		for _, i := range found.Items {
			if strings.HasPrefix(i.Name, "With Font") && i.RunTimeTicks > 0 {
				id = i.ID
			}
		}
		return id != "", err
	})
	if err != nil {
		t.Fatal(err)
	}
	x := startGuard(t, s)
	_, guest := s.addGuardUser(t, "guarded reader", true)
	var info struct {
		MediaSources []struct {
			MediaAttachments []struct{ DeliveryURL string }
		}
	}
	body, _ := json.Marshal(map[string]any{"DeviceProfile": map[string]any{}})
	req, _ := http.NewRequest("POST", x.url+"/Items/"+id+"/PlaybackInfo", bytes.NewReader(body))
	req.Header = client(home, guest)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || len(info.MediaSources) != 1 || len(info.MediaSources[0].MediaAttachments) != 1 {
		t.Fatalf("status %d, %+v, %v", resp.StatusCode, info, err)
	}
	address := info.MediaSources[0].MediaAttachments[0].DeliveryURL
	if font := x.want(200, "GET", address, client(home, nobody)); string(font) != "This stands for a font.\n" {
		t.Errorf("got %q from %q", font, address)
	}
	x.want(401, "GET", address, client(elsewhere, nobody))
}

func TestGuardDownloads(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	id, guest := s.addGuardUser(t, "guarded loader", true)
	set := func(on bool) {
		t.Helper()
		var user struct{ Policy core.Policy }
		s.Call(t, s.AdminToken, "GET", "/Users/"+id, nil, &user)
		user.Policy.SetBool(core.FieldEnableContentDownloading, on)
		if status := s.Call(t, s.AdminToken, "POST", "/Users/"+id+"/Policy", user.Policy, nil); status != 204 {
			t.Fatalf("setting the policy: status %d", status)
		}
		x.forget()
	}
	for _, route := range []string{"/File", "/Download"} {
		film, hidden := "/Items/"+s.Movie+route, "/Items/"+s.Episode+route
		set(true)
		if data := x.want(200, "GET", film, client(home, guest)); !looksLikeMP4(data) {
			t.Errorf("%s: %d bytes that are no film", route, len(data))
		}
		x.want(403, "GET", hidden, client(home, guest))
		x.want(200, "GET", "/Items/"+s.Movie+"/PlaybackInfo", client(home, guest))
		x.want(401, "GET", film, client(home, nobody))
		set(false)
		x.want(403, "GET", film, client(home, guest))
	}
	// Why the guard looks at the permission itself.
	if status, _, err := s.do(t.Context(), guest, "GET", "/Items/"+s.Movie+"/File", nil); err != nil || status != 200 {
		t.Errorf("Jellyfin itself sends the file with status %d, %v", status, err)
	}
}

// longFilm makes the film's file so long that sending it does not end.
func (s *Server) longFilm(t *testing.T) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(s.mediaFolder(t), "*", "*.mp4"))
	if len(files) != 1 {
		t.Fatalf("films: %q", files)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(files[0], 1<<30); err != nil {
		t.Skipf("the film cannot be changed: %v", err)
	}
	t.Cleanup(func() { _ = os.Truncate(files[0], info.Size()) })
}

// open starts an answer that nobody reads, like a paused player.
func (x *guarded) open(path string, header http.Header) io.ReadCloser {
	x.t.Helper()
	req, err := http.NewRequestWithContext(x.t.Context(), "GET", x.url+path, nil)
	if err != nil {
		x.t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != 200 && resp.StatusCode != 101 {
		x.t.Fatalf("status %d", resp.StatusCode)
	}
	return resp.Body
}

func goesOn(t *testing.T, name string, body io.Reader) {
	t.Helper()
	if n, err := io.CopyN(io.Discard, body, 32<<20); err != nil {
		t.Errorf("%s: ended after %d bytes: %v", name, n, err)
	}
}

func isCut(t *testing.T, name string, body io.Reader) {
	t.Helper()
	if n, err := io.Copy(io.Discard, body); err == nil || n > 64<<20 {
		t.Errorf("%s: %d bytes arrived, %v", name, n, err)
	}
}

func socket(address string, token core.Secret) http.Header {
	h := client(address, token)
	h.Set("Connection", "Upgrade")
	h.Set("Upgrade", "websocket")
	h.Set("Sec-WebSocket-Version", "13")
	h.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(make([]byte, 16)))
	return h
}

// TestGuardForeignSessions has an admin convert an episode that the guest may not
// see. For its play session, Jellyfin sends the episode whatever is asked for.
func TestGuardForeignSessions(t *testing.T) {
	s := Start(t)
	s.longFilm(t) // To tell the film from the episode.
	x := startGuard(t, s)
	_, guest := s.addGuardUser(t, "guarded thief", true)
	size := func(base, path string, header http.Header) (int, int64) {
		t.Helper()
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header = header
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.ContentLength
	}
	session := func(id string, token core.Secret, address string) string {
		t.Helper()
		var info struct{ PlaySessionID string }
		if err := json.Unmarshal(x.want(200, "GET", "/Items/"+id+"/PlaybackInfo", client(address, token)), &info); err != nil || info.PlaySessionID == "" {
			t.Fatalf("no play session: %v", err)
		}
		return info.PlaySessionID
	}
	convert := func(id, session string, token core.Secret, address string) {
		t.Helper()
		path := "/Videos/" + id + "/master.m3u8?mediaSourceId=" + id + "&deviceId=" + session + "&playSessionId=" + session +
			"&videoCodec=h264&audioCodec=aac&videoBitrate=300000&maxWidth=160&segmentLength=3"
		for range 2 {
			path = x.follow(path, x.want(200, "GET", path, client(address, token)))[0]
		}
		x.want(200, "GET", path, client(address, token))
	}
	film := "/Videos/" + s.Movie + "/stream?static=true&playSessionId="
	own := session(s.Movie, guest, home)
	for name, id := range map[string]string{"chosen by the player": "victim123", "made by Jellyfin": session(s.Episode, s.AdminToken, elsewhere)} {
		convert(s.Episode, id, s.AdminToken, elsewhere)
		for _, id := range []string{id, strings.ToUpper(id)} {
			if status, n := size(s.URL, film+id, http.Header{}); status != 200 || n <= 0 || n >= 1<<30 {
				t.Errorf("%s: Jellyfin itself sends %d bytes with status %d, not the episode", name, n, status)
			}
			x.want(401, "GET", film+id, client(home, nobody))
			x.want(403, "GET", film+id, client(home, guest))
			x.want(401, "GET", film+id, client(home, nobody)) // Trying has not helped.
		}
	}
	for _, header := range []http.Header{client(home, nobody), client(home, guest)} {
		if status, n := size(x.url, film+own, header); status != 200 || n != 1<<30 {
			t.Errorf("the guest's own session: status %d, %d bytes", status, n)
		}
	}
}

func TestGuardUpgrades(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	_, guest := s.addGuardUser(t, "guarded upgrader", true)
	info := "/Items/" + s.Movie + "/PlaybackInfo"
	// Without a token, the guard leaves these to Jellyfin.
	for _, path := range []string{info, "/LiveStreams/Open", "/socket"} {
		if status, _ := x.send("GET", path, socket(home, nobody)); status != 401 && status != 403 && status != 405 {
			t.Errorf("%s without a token: status %d", path, status)
		}
	}
	_ = x.open(info, socket(home, guest)).Close()
	x.clock.Advance(2 * time.Hour)
	for _, path := range []string{info, "/LiveStreams/Open", "/socket", "/System/Info/Public"} {
		x.want(401, "GET", path, socket(home, guest))
	}
	if status := s.Call(t, guest, "GET", "/Users/Me", nil, nil); status != 200 {
		t.Errorf("Jellyfin still knows the guest: status %d", status)
	}
}

func (s *Server) setEnd(t *testing.T, id string, expiry time.Time) {
	t.Helper()
	var user struct{ Policy core.Policy }
	s.Call(t, s.AdminToken, "GET", "/Users/"+id, nil, &user)
	if err := marker.Set(&user.Policy, core.Marker{Expires: expiry, Action: core.ActionDelete}); err != nil {
		t.Fatal(err)
	}
	if status := s.Call(t, s.AdminToken, "POST", "/Users/"+id+"/Policy", user.Policy, nil); status != 204 {
		t.Fatalf("setting the end: status %d", status)
	}
}

func TestGuardCutsRunningFilms(t *testing.T) {
	s := Start(t)
	s.longFilm(t)
	x := startGuardWith(t, s, core.RealClock{})
	id, guest := s.addGuardUser(t, "guarded late", true)
	_, removed := s.addGuardUser(t, "guarded removed", false)
	expiry := time.Now().Add(9 * time.Second).Truncate(time.Second)
	s.setEnd(t, id, expiry)
	film := "/Videos/" + s.Movie + "/stream?static=true"
	x.want(200, "GET", "/Items/"+s.Movie+"/PlaybackInfo", client(home, guest))
	late := map[string]io.Reader{
		"with a token": x.open(film, client(home, guest)), "through the grant": x.open(film, client(home, nobody)),
	}
	lateSocket, outSocket := x.open("/socket?deviceId=a", socket(home, guest)), x.open("/socket?deviceId=b", socket(elsewhere, removed))
	admin, signedOut := x.open(film, client(elsewhere, s.AdminToken)), x.open(film, client(elsewhere, removed))

	if status := s.Call(t, removed, "POST", "/Sessions/Logout", nil, nil); status != 204 {
		t.Fatalf("signing out: status %d", status)
	}
	began := time.Now()
	_, _ = io.Copy(io.Discard, outSocket)
	if d := time.Since(began); d > 6*time.Second {
		t.Errorf("a WebSocket ended %v after signing out", d)
	} else {
		t.Logf("a WebSocket ended %v after signing out", d)
	}
	isCut(t, "signed out", signedOut)
	time.Sleep(time.Until(expiry)) // The films stand still, or they would be over by now.
	for name, body := range late {
		isCut(t, name, body)
	}
	if d := time.Since(expiry); d > time.Second {
		t.Errorf("the guest's films ended %v after the time", d)
	}
	_, _ = io.Copy(io.Discard, lateSocket)
	if d := time.Since(expiry); d < 4*time.Second || d > 6*time.Second {
		t.Errorf("the guest's WebSocket ended %v after the time", d)
	} else {
		t.Logf("the guest's WebSocket ended %v after the time", d)
	}
	goesOn(t, "the admin", admin)
	x.want(401, "GET", film, client(home, nobody))
	if status := s.Call(t, guest, "GET", "/Users/Me", nil, nil); status != 200 {
		t.Errorf("Jellyfin still knows the guest: status %d", status)
	}
}

// TestGuardLetsTheStopCommandThrough: without it, a player goes on with what it has
// already loaded.
func TestGuardLetsTheStopCommandThrough(t *testing.T) {
	s := Start(t)
	x := startGuardWith(t, s, core.RealClock{})
	id, guest := s.addGuardUser(t, "guarded told", true)
	expiry := time.Now().Add(4 * time.Second).Truncate(time.Second)
	s.setEnd(t, id, expiry)
	told := x.open("/socket?deviceId=told", socket(home, guest))

	server, err := jellyfin.New(jellyfin.Options{BaseURL: s.URL, DeviceID: "reaper", AllowInsecure: true, Credential: core.Credential{Kind: core.CredentialUserToken, Token: s.AdminToken}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- reaper.New(server, core.RealClock{}, reaper.Options{}).Run(ctx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	text, _ := io.ReadAll(told)
	if d := time.Since(expiry); d < 0 || d > 6*time.Second {
		t.Errorf("the WebSocket ended %v after the time", d)
	}
	for _, want := range []string{"Your temporary access to this server has ended.", `"Command":"Stop"`} {
		if !bytes.Contains(text, []byte(want)) {
			t.Errorf("%s did not arrive in %q", want, text)
		}
	}
}

// tuner serves one channel from memory, as fast as it is watched.
func (s *Server) tuner(t *testing.T, x *guarded) (channel string) {
	t.Helper()
	live := "/Videos/" + s.Movie + "/master.m3u8?mediaSourceId=" + s.Movie + "&deviceId=tuner&playSessionId=tuner&videoCodec=h264&audioCodec=aac" +
		"&segmentContainer=ts&videoBitrate=300000&maxWidth=160&segmentLength=3&ApiKey=" + s.AdminToken.Reveal()
	main := x.follow(live, x.want(200, "GET", live, nil))
	var film []byte
	for _, part := range x.follow(main[0], x.want(200, "GET", main[0], nil)) {
		film = append(film, x.want(200, "GET", part, nil)...)
	}
	mux := http.NewServeMux()
	server := httptest.NewServer(mux) // On loopback.
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)
	var asked atomic.Bool
	mux.HandleFunc("/list.m3u", func(w http.ResponseWriter, _ *http.Request) {
		asked.Store(true)
		_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 tvg-id=\"news\" tvg-chno=\"1\",Test News\n%s/news.ts\n", server.URL)
	})
	mux.HandleFunc("/news.ts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		for r.Context().Err() == nil {
			for part := film; len(part) > 0 && r.Context().Err() == nil; part = part[min(len(part), 188*50):] {
				_, _ = w.Write(part[:min(len(part), 188*50)])
				_ = http.NewResponseController(w).Flush()
				time.Sleep(20 * time.Millisecond)
			}
		}
	})
	var host struct{ ID string }
	if status := s.Call(t, s.AdminToken, "POST", "/LiveTv/TunerHosts", map[string]any{"Type": "m3u", "Url": server.URL + "/list.m3u"}, &host); status != 200 {
		if !asked.Load() {
			t.Skip("the server cannot reach this test, probably because it runs in a container with its own network")
		}
		t.Fatalf("adding a tuner: status %d", status)
	}
	t.Cleanup(func() {
		_, _, _ = s.do(context.Background(), s.AdminToken, "DELETE", "/LiveTv/TunerHosts?id="+host.ID, nil)
	})
	var tasks []struct{ ID, Key string }
	s.Call(t, s.AdminToken, "GET", "/ScheduledTasks", nil, &tasks)
	for _, task := range tasks {
		if task.Key == "RefreshGuide" {
			s.Call(t, s.AdminToken, "POST", "/ScheduledTasks/Running/"+task.ID, nil, nil)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	err := s.until(ctx, "the channel", func() (bool, error) {
		var found struct{ Items []struct{ ID string } }
		err := s.must(ctx, "GET", "/LiveTv/Channels", nil, &found)
		if len(found.Items) > 0 {
			channel = found.Items[0].ID
		}
		return channel != "", err
	})
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func TestGuardLiveTV(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	channel := s.tuner(t, x)
	id, guest := s.addGuardUser(t, "guarded viewer", true)

	type source struct{ ID, LiveStreamID, Path, OpenToken, TranscodingURL string }
	post := func(path string, in any, out any) {
		t.Helper()
		body, _ := json.Marshal(in)
		req, _ := http.NewRequest("POST", x.url+path, bytes.NewReader(body))
		req.Header = client(home, guest)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: status %d, %v", path, resp.StatusCode, err)
		}
	}
	profile := map[string]any{"MaxStreamingBitrate": 400000, "TranscodingProfiles": []any{map[string]any{
		"Container": "ts", "Type": "Video", "VideoCodec": "h264", "AudioCodec": "aac", "Protocol": "hls", "Context": "Streaming", "MinSegments": 1,
	}}}
	var info struct {
		MediaSources  []source
		PlaySessionID string
	}
	post("/Items/"+channel+"/PlaybackInfo", map[string]any{"DeviceProfile": profile}, &info)
	if len(info.MediaSources) != 1 || info.MediaSources[0].OpenToken == "" {
		t.Fatalf("no source to open: %+v", info)
	}
	var opened struct{ MediaSource source }
	post("/LiveStreams/Open", map[string]any{
		"OpenToken": info.MediaSources[0].OpenToken, "PlaySessionId": info.PlaySessionID, "ItemId": channel, "DeviceProfile": profile,
	}, &opened)
	live := opened.MediaSource
	t.Logf("source %s, opened as %s, live stream %s, path %s", info.MediaSources[0].ID, live.ID, live.LiveStreamID, live.Path)

	// Direct play, by the two addresses that players use.
	starts := func(path string) {
		t.Helper()
		body := x.open(path, client(home, nobody))
		if n, err := io.CopyN(io.Discard, body, 100<<10); err != nil {
			t.Errorf("%s ended after %d bytes: %v", path, n, err)
		}
		_ = body.Close()
		x.want(401, "GET", path, client(elsewhere, nobody))
	}
	file, err := url.Parse(live.Path)
	if err != nil || !strings.HasPrefix(file.Path, "/LiveTv/LiveStreamFiles/") {
		t.Fatalf("path %q", live.Path)
	}
	starts(file.Path)
	starts("/Videos/" + channel + "/stream?static=true&mediaSourceId=" + live.ID + "&liveStreamId=" + live.LiveStreamID)

	// Live HLS, as a browser plays it.
	master := live.TranscodingURL
	if master == "" {
		t.Fatal("no address for HLS")
	}
	playlists := x.follow(master, x.want(200, "GET", master, client(home, nobody)))
	if len(playlists) == 0 || !strings.Contains(playlists[0], "live.m3u8") {
		t.Fatalf("playlists: %q", playlists)
	}
	parts := x.follow(playlists[0], x.want(200, "GET", playlists[0], client(home, nobody)))
	if len(parts) == 0 {
		t.Fatal("no parts")
	}
	if data := x.want(200, "GET", parts[0], client(home, nobody)); len(data) < 188 || data[0] != 0x47 {
		t.Errorf("%d bytes that are no part", len(data))
	}
	x.want(401, "GET", parts[0], client(elsewhere, nobody))

	if status := s.Call(t, s.AdminToken, "DELETE", "/Users/"+id, nil, nil); status != 204 {
		t.Fatalf("removing the guest: status %d", status)
	}
	x.forget()
	for _, path := range []string{file.Path, parts[0]} {
		x.want(401, "GET", path, client(home, nobody))
	}
}

// TestGuardFirstCheck reports how long the first request for a title takes.
func TestGuardFirstCheck(t *testing.T) {
	s := Start(t)
	x := startGuard(t, s)
	h := client(home, s.AdminToken)
	h.Set("Range", "bytes=0-99")
	film := "/Videos/" + s.Movie + "/stream?static=true"
	timed := func(what string, before func()) {
		x.want(206, "GET", film, h.Clone())
		var all []time.Duration
		for range 60 {
			x.clock.Advance(time.Minute)
			before()
			began := time.Now()
			x.want(206, "GET", film, h.Clone())
			all = append(all, time.Since(began))
		}
		slices.Sort(all)
		t.Logf("%s: median %v", what, all[len(all)/2])
	}
	timed("the sign-in is known", func() {})
	timed("after a long time", func() { x.clock.Advance(time.Hour) })
	timed("after PlaybackInfo", func() { x.want(200, "GET", "/Items/"+s.Movie+"/PlaybackInfo", client(home, s.AdminToken)) })
}
