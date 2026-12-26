//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Requests that do not go through jellyttl's client.

type object = map[string]any

// expect sends a request and compares the status.
// is1011 is true for Jellyfin 10.11, where a few answers differ from 12.4.
func (s *Server) is1011() bool { return strings.HasPrefix(s.Version, "10.11.") }

func (s *Server) expect(t *testing.T, token core.Secret, method, path string, in any, want ...int) {
	t.Helper()
	if got := s.Call(t, token, method, path, in, nil); !slices.Contains(want, got) {
		t.Errorf("%s %s: status %d, want %d", method, path, got, want)
	}
}

func (s *Server) fetch(t *testing.T, token core.Secret, path string) (int, []byte) {
	t.Helper()
	return s.raw(t, token, http.MethodGet, path, nil)
}

func (s *Server) raw(t *testing.T, token core.Secret, method, path string, in any) (int, []byte) {
	t.Helper()
	status, body, err := s.do(t.Context(), token, method, path, in)
	if err != nil {
		t.Fatal(err)
	}
	return status, body
}

// anonymous sends no Authorization header at all.
func (s *Server) anonymous(t *testing.T, method, path string) (int, []byte) {
	t.Helper()
	return s.withHeader(t, http.Header{}, method, path, nil)
}

func (s *Server) withHeader(t *testing.T, header http.Header, method, path string, in any) (int, []byte) {
	t.Helper()
	status, body, err := s.send(t.Context(), header, method, path, in)
	if err != nil {
		t.Fatal(err)
	}
	return status, body
}

// get reads a JSON answer as the admin.
func (s *Server) get(t *testing.T, path string, out any) {
	t.Helper()
	if status := s.Call(t, s.AdminToken, http.MethodGet, path, nil, out); status != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, status)
	}
}

// tryPassword returns the status of a sign-in on a new device.
func (s *Server) tryPassword(t *testing.T, name string, password core.Secret) int {
	t.Helper()
	return s.Call(t, core.Secret{}, http.MethodPost, "/Users/AuthenticateByName", credentials(name, password), nil)
}

func credentials(name string, password core.Secret) object {
	return object{"Username": name, "Pw": password.Reveal()}
}

// onDevice signs in on a named device. The token is empty if that fails.
func (s *Server) onDevice(t *testing.T, device, name string, password core.Secret) (int, core.Secret) {
	t.Helper()
	status, body := s.withHeader(t, http.Header{"Authorization": {deviceHeader(device)}},
		http.MethodPost, "/Users/AuthenticateByName", credentials(name, password))
	var in struct{ AccessToken core.Secret }
	_ = json.Unmarshal(body, &in)
	return status, in.AccessToken
}

func (s *Server) alive(t *testing.T, token core.Secret) bool {
	t.Helper()
	status, _ := s.fetch(t, token, "/Users/Me")
	return status == http.StatusOK
}

func (s *Server) dead(t *testing.T, token core.Secret, what string) {
	t.Helper()
	for _, path := range []string{"/Users/Me", "/Items/" + s.Movie, "/Sessions"} {
		if status, _ := s.fetch(t, token, path); status != http.StatusUnauthorized {
			t.Errorf("%s still works: GET %s answered %d", what, path, status)
		}
	}
}

func (s *Server) newAPIKey(t *testing.T) core.Secret {
	t.Helper()
	app := strings.ReplaceAll(t.Name(), "/", "-")
	s.expect(t, s.AdminToken, http.MethodPost, "/Auth/Keys?app="+app, nil, http.StatusNoContent)
	var keys struct {
		Items []struct {
			AppName     string
			AccessToken core.Secret
		}
	}
	s.get(t, "/Auth/Keys", &keys)
	for _, k := range slices.Backward(keys.Items) {
		if k.AppName == app {
			return k.AccessToken
		}
	}
	t.Fatal("the new API key is not in the list")
	return core.Secret{}
}

type account struct {
	ID, Name string
	Policy   fields
}

// newUser makes an ordinary user, without jellyttl.
func (s *Server) newUser(t *testing.T, name string, password core.Secret, admin bool) account {
	t.Helper()
	var u account
	if status := s.Call(t, s.AdminToken, http.MethodPost, "/Users/New", object{"Name": name, "Password": password.Reveal()}, &u); status != http.StatusOK {
		t.Fatalf("cannot make a user: status %d", status)
	}
	s.deleteLater(t, u.ID)
	if admin {
		s.editPolicy(t, u.ID, object{"IsAdministrator": true})
	}
	return u
}

func (s *Server) deleteLater(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(func() {
		// The test's own context has ended.
		status, _, err := s.do(context.WithoutCancel(t.Context()), s.AdminToken, http.MethodDelete, "/Users/"+id, nil)
		if err != nil || status != http.StatusNoContent && status != http.StatusNotFound {
			t.Errorf("cleaning up a user: status %d, %v", status, err)
		}
	})
}

func (s *Server) user(t *testing.T, id string) account {
	t.Helper()
	var u account
	s.get(t, "/Users/"+id, &u)
	return u
}

func (s *Server) exists(t *testing.T, id string) bool {
	t.Helper()
	var users []account
	s.get(t, "/Users", &users)
	return slices.ContainsFunc(users, func(u account) bool { return u.ID == id })
}

// editPolicy writes a policy back with some fields changed.
func (s *Server) editPolicy(t *testing.T, id string, change object) {
	t.Helper()
	policy := s.user(t, id).Policy
	for name, value := range change {
		policy[name] = toJSON(t, value)
	}
	s.expect(t, s.AdminToken, http.MethodPost, "/Users/"+id+"/Policy", policy, http.StatusNoContent)
}

func toJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type session struct {
	ID, UserID, DeviceID string
	RemoteEndPoint       string
	NowPlayingItem       *struct{ ID, Name string }
}

// noUser is the user ID of an API key's session.
const noUser = "00000000000000000000000000000000"

// sessions lists a user's sessions, as the admin sees them.
func (s *Server) sessions(t *testing.T, userID string) []session {
	t.Helper()
	var all []session
	s.get(t, "/Sessions", &all)
	return slices.DeleteFunc(all, func(x session) bool { return x.UserID != userID })
}

// oneSession returns any of the user's sessions.
func (s *Server) oneSession(t *testing.T, userID string) session {
	t.Helper()
	list := s.sessions(t, userID)
	if len(list) == 0 {
		t.Fatal("the user has no session")
	}
	return list[0]
}

type quickConnect struct {
	Secret, Code  string
	Authenticated bool
}

func (s *Server) startQuickConnect(t *testing.T) quickConnect {
	t.Helper()
	var q quickConnect
	if status := s.Call(t, core.Secret{}, http.MethodPost, "/QuickConnect/Initiate", nil, &q); status != http.StatusOK {
		t.Fatalf("Quick Connect: status %d", status)
	}
	return q
}

func (s *Server) finishQuickConnect(t *testing.T, q quickConnect) (int, core.Secret) {
	t.Helper()
	var in struct{ AccessToken core.Secret }
	status := s.Call(t, core.Secret{}, http.MethodPost, "/Users/AuthenticateWithQuickConnect", object{"Secret": q.Secret}, &in)
	return status, in.AccessToken
}

// hls is a transcoded stream. Its addresses carry the token, as in a real player.
type hls struct {
	master   string
	segments []string
	play     object // For telling the server what is playing.
}

// openHLS asks for a stream of the movie the way a player does that cannot play
// the file directly.
func (s *Server) openHLS(t *testing.T, token core.Secret, userID string) hls {
	t.Helper()
	profile := object{"DeviceProfile": object{
		"MaxStreamingBitrate": 1_000_000, "DirectPlayProfiles": []any{},
		"TranscodingProfiles": []any{object{
			"Container": "ts", "Type": "Video", "VideoCodec": "h264", "AudioCodec": "aac", "Protocol": "hls", "Context": "Streaming",
		}},
	}}
	var info struct {
		PlaySessionID string
		MediaSources  []struct{ ID, TranscodingURL string }
	}
	status := s.Call(t, token, http.MethodPost, "/Items/"+s.Movie+"/PlaybackInfo?userId="+userID, profile, &info)
	if status != http.StatusOK || len(info.MediaSources) != 1 || info.MediaSources[0].TranscodingURL == "" {
		t.Fatalf("no transcoded stream is offered: status %d", status)
	}
	source := info.MediaSources[0]
	h := hls{
		master: source.TranscodingURL,
		play: object{
			"ItemId": s.Movie, "MediaSourceId": source.ID, "PlaySessionId": info.PlaySessionID, "PlayMethod": "Transcode", "CanSeek": true,
		},
	}
	base, _, _ := strings.Cut(h.master, "/master.m3u8")
	lists := s.playlist(t, h.master)
	for _, segment := range s.playlist(t, base+"/"+lists[0]) {
		h.segments = append(h.segments, base+"/"+segment)
	}
	return h
}

// playlist returns the addresses in an m3u8 file.
func (s *Server) playlist(t *testing.T, path string) []string {
	t.Helper()
	status, body := s.anonymous(t, http.MethodGet, path)
	if status != http.StatusOK || !strings.HasPrefix(string(body), "#EXTM3U") {
		t.Fatalf("playlist: status %d", status)
	}
	var list []string
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			list = append(list, line)
		}
	}
	if len(list) == 0 {
		t.Fatal("the playlist is empty")
	}
	return list
}

func isTransportStream(data []byte) bool {
	return len(data) > 1000 && data[0] == 'G' && data[188] == 'G'
}

// isMP4 looks at the type in bytes 4 to 8.
func isMP4(data []byte) bool { return len(data) > 1000 && string(data[4:8]) == "ftyp" }
