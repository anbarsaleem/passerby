package guard

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	seenID, hiddenID = "11111111111111111111111111111111", "22222222222222222222222222222222"
	guestToken       = "0a0a"
	adminToken       = "0b0b"
	expiredToken     = "0c0c" // Of a guest whom nobody has removed.
)

// tinyServer answers checks for one guest and one admin, and notes media that
// Jellyfin would send although the guard did not allow it.
type tinyServer struct {
	base   string
	passed []*http.Request
}

func (s *tinyServer) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(status int, body any) (*http.Response, error) {
		data, err := json.Marshal(body)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(data)))}, err
	}
	if r.URL.Opaque != "" {
		s.passed = append(s.passed, r)
		return answer(200, nil)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Authorization"), `MediaBrowser Token="`), `"`)
	if token != guestToken && token != adminToken && token != expiredToken {
		return answer(401, nil)
	}
	path := strings.TrimPrefix(r.URL.Path, s.base)
	if path == "/Users/Me" {
		tags := []string{}
		if token == guestToken {
			tags = []string{"jellyttl.v1.exp=1900000000.act=delete.by="}
		}
		if token == expiredToken {
			tags = []string{"jellyttl.v1.exp=1767225600.act=delete.by="}
		}
		return answer(200, map[string]any{"Id": strings.Repeat("3", 32), "Policy": map[string]any{
			"IsAdministrator": token == adminToken, "BlockedTags": tags, "EnableLiveTvAccess": false,
		}})
	}
	id := strings.TrimPrefix(path, "/Items/")
	if id == seenID || id == hiddenID && token == adminToken {
		return answer(200, map[string]any{"Id": id, "Type": "Movie"})
	}
	return answer(404, nil)
}

// FuzzGuard checks the rule that matters: whatever the guard lets through is not
// media for Jellyfin, or the caller may see all of it.
func FuzzGuard(f *testing.F) {
	addresses := []string{
		"/Videos/" + seenID + "/stream", "/Videos/" + hiddenID + "/stream.mp4?static=true", "/audio/" + seenID + "/stream.mp3?mediaSourceId=" + hiddenID,
		"/Videos/" + seenID + "/" + hiddenID + "/Subtitles/1/Stream.vtt", "/Videos/" + seenID + "/" + seenID + "/Subtitles/1/0/Stream.srt?itemId=" + hiddenID,
		"/Videos/" + hiddenID + "/" + seenID + "/Attachments/1", "/LiveTv/LiveStreamFiles/x/stream.ts", "/LiveTv/LiveRecordings/x/stream",
		"/Videos/a/hls/b/c.ts", "/Audio/" + hiddenID + "/hls/b/stream.aac", "/web/%2e%2e/Videos/" + seenID + "/stream",
		"/%56ideos/%7B" + hiddenID + "%7D/stream", "//Videos/" + hiddenID + "/stream/", `/Videos\x/..//` + hiddenID + "/stream",
		"/Videos/" + seenID + "/stream?mediaSourceId%3D" + hiddenID, "/Videos/" + seenID + "/stream?params=;;" + hiddenID,
		"/Videos/" + seenID + "/stream?LIVESTREAMID=1", "/jellyfin/Videos/" + hiddenID + "/stream", "/Artists/a%2F..%2F..%2FVideos%2F" + hiddenID + "%2Fstream",
		"http://x/Videos/" + hiddenID + "/stream", "/Videos/" + seenID + "/master.m3u8?ApiKey=" + adminToken, "/Users/Me", "/System/Restart",
		"/Videos/" + seenID + "/stream?api_key=" + adminToken + "&mediaSourceId=" + hiddenID + "&MediaSourceId=" + seenID,
	}
	for _, address := range addresses {
		for _, method := range []string{"GET", "HEAD", "get", "POST", "OPTIONS"} {
			for who := range uint8(5) {
				f.Add(method, address, who, who%2 == 0)
			}
		}
	}
	f.Fuzz(func(t *testing.T, method, address string, who uint8, withBase bool) {
		s, base := &tinyServer{}, ""
		if withBase {
			s.base, base = "/jellyfin", "jellyfin"
			address = strings.Replace(address, "/", "/jellyfin/", 1)
		}
		// net/http refuses these before the guard sees them.
		if method == "" || strings.ContainsFunc(method+address, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return
		}
		g, err := New(Options{Server: "https://jellyfin.example.com" + s.base, Clock: core.RealClock{}, Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		g.proxy.Transport = s
		r := httptest.NewRequest("GET", "/", nil)
		r.Method, r.RequestURI = method, address
		token := []string{"", guestToken, adminToken, "ffff", expiredToken}[who%5]
		if token != "" {
			r.Header.Set("Authorization", `MediaBrowser Token="`+token+`"`)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if len(s.passed) == 0 {
			if w.Code < 400 {
				t.Errorf("refused with status %d", w.Code)
			}
			return
		}
		out := s.passed[0]
		if out.URL.RequestURI() != address || out.Method != method {
			t.Fatalf("%s %s was sent on as %s %s", method, address, out.Method, out.URL.RequestURI())
		}
		if token == "" { // Tokens in the query, as the guard's own rules find them.
			if q, ok := parameters(address[strings.IndexByte(address+"?", '?')%len(address)+1:]); ok {
				token, _ = findToken(http.Header{}, q)
			}
		}
		seen := map[string][]string{guestToken: {seenID}, adminToken: {seenID, hiddenID}}[token]
		for _, pattern := range [][]string{openContent, limitlessContent} {
			c := model(method, address, base, pattern)
			if c == nil {
				continue
			}
			if seen == nil || c.live && token != adminToken || slices.ContainsFunc(c.ids, func(id string) bool { return !slices.Contains(seen, id) }) {
				t.Errorf("%s %s with token %q reaches %+v", method, address, token, *c)
			}
		}
	})
}
