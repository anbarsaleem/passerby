package guard

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
	tvToken          = "0d0d" // Of a user who may watch live TV.
	grantAddress     = "203.0.113.7"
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
		return &http.Response{StatusCode: status, Request: r, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(data)))}, err
	}
	if r.URL.Opaque != "" {
		s.passed = append(s.passed, r)
		return answer(200, nil)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Authorization"), `MediaBrowser Token="`), `"`)
	if token != guestToken && token != adminToken && token != expiredToken && token != tvToken {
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
		return answer(200, map[string]any{"Id": strings.Repeat(token[1:2], 32), "Policy": map[string]any{
			"IsAdministrator": token == adminToken, "BlockedTags": tags, "EnableLiveTvAccess": token == tvToken,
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
	const part = conversion + "/" + conversion
	addresses = append(addresses, "/Videos/"+seenID+"/hls/"+part+"1.ts", "/Videos/"+seenID+"/hls/"+part+"1.ts?mediaSourceId="+hiddenID,
		"/Videos/"+seenID+"/hls/"+conversion+"/"+other+"1.ts", "/Videos/"+hiddenID+"/hls/"+part+"1.ts", "/LiveTv/LiveStreamFiles/file1/stream.ts",
		"/Videos/"+seenID+"/stream?liveStreamId=live1", "/Videos/"+seenID+"/stream?liveStreamId=live2", "/Videos/"+seenID+"/stream?ApiKey=ffff",
		"/Videos/"+seenID+"/stream?ApiKey=", "/Audio/"+seenID+"/hls/x/stream.mp3", "/Items/"+seenID+"/PlaybackInfo", "/LiveStreams/Open?itemId="+hiddenID)
	for _, session := range []string{"admins", "ADMINS", "hidden", "Hidden", "named", "NAMED", "x", "%20", "a&PlaySessionId=hidden", "%68idden"} {
		addresses = append(addresses, "/Videos/"+seenID+"/stream?playSessionId="+session, "/Videos/"+seenID+"/hls1/a/0.ts?PLAYSESSIONID="+session)
	}
	addresses = append(addresses, "/Videos/"+seenID+"/stream?params="+strings.Repeat(";", 20)+"hidden", "/Audio/"+seenID+"/stream.mp3?a=b&playSessionId=admins",
		"/Videos/"+seenID+"/hls/"+other+"/"+other+"1.ts", "/Audio/"+seenID+"/hls/"+other+"/stream.mp3")
	for _, address := range addresses {
		for _, method := range []string{"GET", "HEAD", "get", "POST", "OPTIONS"} {
			for who := range uint8(10) {
				f.Add(method, address, who, who%4 < 2)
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
		// Three grants that must not open more than what they name.
		g.trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")} // The peer that httptest makes up.
		named := names{live: []string{"live1"}, files: []string{"file1"}, playlists: []string{conversion}, sessions: []string{"named"}}
		for _, token := range []string{guestToken, expiredToken, tvToken} {
			g.grants.add(credential{token, netip.MustParseAddr(grantAddress)}, token, seenID, named)
			g.grants.add(credential{token, netip.MustParseAddr(grantAddress)}, token, hiddenID, named)
		}
		// The admin plays something hidden, in a session that Jellyfin has made up, in
		// one of their own choice, and in a live conversion.
		admin := strings.Repeat("b", 32)
		g.owners.own(sessionName("admins"), admin)
		g.owners.own(conversionName(other), admin)
		g.owners.start(sessionName("hidden"), admin, []string{hiddenID})
		r := httptest.NewRequest("GET", "/", nil)
		granted := who%10 < 5
		r.Header.Set("X-Forwarded-For", map[bool]string{true: grantAddress, false: "203.0.113.8"}[granted])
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
			if token == "" && granted && !c.admins && c.granted(method, address, base) {
				continue
			}
			if c.admins && token != adminToken {
				t.Errorf("%s %s with token %q reaches what the admin plays", method, address, token)
			}
			if seen == nil || c.live && token != adminToken || slices.ContainsFunc(c.ids, func(id string) bool { return !slices.Contains(seen, id) }) {
				t.Errorf("%s %s with token %q reaches %+v", method, address, token, *c)
			}
		}
	})
}

// granted repeats in a simple way what the grants in FuzzGuard may open. It wants
// the usual spelling: everything else has to be refused.
func (c *content) granted(method, uri, base string) bool {
	if method != "GET" && method != "HEAD" {
		return false
	}
	path, query, _ := strings.Cut(uri, "?")
	segments, _ := modelPath(path, base)
	values := modelQuery(query)
	if t := first(values["apikey"]) + first(values["api_key"]); t != "" {
		return false
	}
	if s := strings.Trim(first(values["playsessionid"]), " "); s != "" && !strings.EqualFold(s, "named") && !c.fixed() {
		return false
	}
	if live := first(values["livestreamid"]); live != "" && !strings.EqualFold(live, "live1") {
		return false
	}
	switch c.route {
	case "LiveTv/LiveStreamFiles/{live}/stream.*":
		return strings.EqualFold(segments[2], "file1")
	case "Videos/{any}/hls/*/*":
		file := strings.ToLower(segments[4])
		return modelID(segments[1]) == seenID && strings.EqualFold(segments[3], conversion) && strings.HasPrefix(file, conversion) && !strings.HasSuffix(file, ".m3u8")
	case "Audio/{any}/hls/*/stream.mp3", "Audio/{any}/hls/*/stream.aac", "LiveTv/LiveRecordings/{live}/stream":
		return false
	}
	return slices.Contains(openContent, c.route) && !slices.ContainsFunc(c.ids, func(id string) bool { return id != seenID })
}

// fixed is true where Jellyfin does not look for a running conversion.
func (c *content) fixed() bool {
	return strings.Contains(c.route, "Subtitles") || strings.Contains(c.route, "Attachments") || strings.Contains(c.route, "/hls/")
}
