package guard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
)

const (
	home, elsewhere = "203.0.113.7", "203.0.113.8"
	conversion      = "abababababababababababababababab"
	other           = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	liveSource      = "efefefefefefefefefefefefefefefef"
)

// newGrantEnv has a proxy in front, and a server that names versions and live
// streams. Everything else is answered with "media".
func newGrantEnv(t testing.TB, mode Grants) *env {
	t.Helper()
	e := newEnv(t, options{trusted: "127.0.0.1", grants: mode})
	e.answer(e.titles, nil)
	return e
}

func (e *env) titles(w http.ResponseWriter, r *http.Request) {
	live := map[string]any{
		"Id": liveSource, "LiveStreamId": "Prefix_" + liveSource, "Path": "https://jellyfin.example.com/base/LiveTv/LiveStreamFiles/File1/stream.ts",
		"TranscodingUrl": "/videos/" + e.channel + "/live.m3u8?x=1",
	}
	path := strings.ToLower(r.URL.Path)
	switch {
	case r.Header.Get("Accept-Encoding") != "" && r.Header.Get("Authorization") != "" && (strings.HasSuffix(path, "playbackinfo") || strings.HasSuffix(path, "live.m3u8")):
		w.WriteHeader(500)
	case strings.HasSuffix(path, e.film+"/playbackinfo"):
		_ = json.NewEncoder(w).Encode(map[string]any{"PlaySessionId": "s1", "MediaSources": []any{
			map[string]any{"Id": e.film}, map[string]any{"Id": e.version()},
			map[string]any{"Id": "", "Path": "http://x/LiveTv/LiveStreamFiles/file2/stream.ts"}, // Not opened by Jellyfin.
		}})
	case strings.HasSuffix(path, e.channel+"/playbackinfo"):
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaSources": []any{map[string]any{"Id": liveSource}}})
	case strings.HasSuffix(path, "/playbackinfo"):
		w.WriteHeader(404)
	case path == "/livestreams/open":
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaSource": live})
	case strings.HasSuffix(path, "live.m3u8"):
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:3,\nhls/"+conversion+"/"+conversion+"0.ts\r\n#EXTINF:3,\nhls/"+conversion+"/"+conversion+"1.ts\n")
	default:
		_, _ = io.WriteString(w, "media")
	}
}

// version is an item that Jellyfin names as another version of the film.
func (e *env) version() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.film2
}

func at(address string, token core.Secret) http.Header {
	h := bearer(token)
	h.Set("X-Forwarded-For", address)
	return h
}

func (e *env) wantAt(status int, address, method, path string, token core.Secret) {
	e.t.Helper()
	if got, body := e.send(method, path, at(address, token), ""); got != status {
		e.t.Errorf("%s: %s %s: status %d, want %d: %s", address, method, path, got, status, body)
	}
}

func (e *env) play(address string, token core.Secret) {
	e.t.Helper()
	e.wantAt(200, address, "POST", "/Items/"+e.film+"/PlaybackInfo", token)
}

var nobody core.Secret

func TestGrantCoversOneTitle(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	third := e.fake.AddItem(e.films, "Film 3") // The guest may see it, but has not started it.
	film, version := "/Videos/"+e.film, e.version()
	e.wantAt(401, home, "GET", film+"/stream", nobody)
	e.play(home, e.guest)
	for _, path := range []string{
		film + "/stream", film + "/stream.mp4?static=true&mediaSourceId=" + version, "/Audio/" + e.film + "/stream.mp3", film + "/stream?itemId=" + e.film,
		film + "/" + e.film + "/Subtitles/1/Stream.vtt", film + "/" + version + "/Subtitles/1/0/Stream.vtt", film + "/" + e.film + "/Attachments/3",
		"/videos/" + version + "/stream", film + "/stream?ApiKey=",
	} {
		e.wantAt(200, home, "GET", path, nobody)
		e.wantAt(200, home, "HEAD", path, nobody)
		e.wantAt(401, elsewhere, "GET", path, nobody)
		e.wantAt(401, home, "GET", path, core.NewSecret("0123"))     // Made up,
		e.wantAt(401, home, "GET", path, core.NewSecret("no token")) // and not even that.
		e.wantAt(401, home, "POST", path, nobody)
	}
	for _, path := range []string{
		"/Videos/" + third + "/stream", "/Videos/" + e.hidden + "/stream", film + "/stream?mediaSourceId=" + third, film + "/stream?itemId=" + third,
		film + "/" + third + "/Attachments/1", film + "/" + e.hidden + "/Subtitles/1/Stream.vtt", film + "/stream?liveStreamId=x", film + "/stream?params=;;" + third,
		film + "/stream?itemId=" + e.film + "&itemId=" + third, film + "/stream?mediaSourceId=" + e.film + "&MediaSourceId=" + third,
		film + "/stream?mediaSourceId=x", "/Videos/x/stream",
		// No permission of Jellyfin's own checks, and no other place.
		film + "/master.m3u8", film + "/main.m3u8", film + "/live.m3u8", film + "/hls1/a/0.ts", film + "/Trickplay/320/0.jpg", "/Audio/" + e.film + "/universal",
		"/Audio/" + e.film + "/hls/a/stream.mp3", film + "/hls/" + conversion + "/" + conversion + "0.ts", film + "/new", "/Items/" + e.film + "/File",
		"/Items/" + e.film + "/Download", "/Users", "/Users/" + e.guestID, "/LiveTv/Channels", "/LiveTv/LiveStreamFiles/file2/stream.ts", "/LiveTv/LiveRecordings/a/stream",
	} {
		e.wantAt(401, home, "GET", path, nobody)
	}
	for _, header := range []http.Header{
		{"Authorization": {"Bearer x"}}, {"Authorization": {`MediaBrowser token="x"`}}, {"X-Emby-Authorization": {"Basic eA=="}}, {"X-Emby-Token": {"%"}},
	} {
		header.Set("X-Forwarded-For", home)
		if status, _ := e.send("GET", film+"/stream", header, ""); status != 401 {
			t.Errorf("%v: status %d", header, status)
		}
	}
	noToken := http.Header{"X-Forwarded-For": {home}, "Authorization": {`MediaBrowser Client="x", Device="y"`}}
	if status, _ := e.send("GET", film+"/stream", noToken, ""); status != 200 {
		t.Errorf("a client that only names itself: status %d", status)
	}
}

func TestWhatMakesAGrant(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	stream := "/Videos/" + e.film + "/stream"
	e.wantAt(200, home, "POST", "/Items/"+e.film+"/PlaybackInfo", nobody) // This Jellyfin accepts everything.
	e.play(home, core.NewSecret("0123"))
	e.play(home, e.key)
	e.wantAt(404, home, "GET", "/Items/"+e.hidden+"/PlaybackInfo", e.guest)
	e.wantAt(401, home, "GET", stream, core.NewSecret("0123"))
	e.wantAt(200, home, "GET", stream, e.key)
	if e.guard.grants.total != 0 {
		t.Errorf("%d grants", e.guard.grants.total)
	}
	for _, path := range []string{stream, "/Videos/" + e.film + "/master.m3u8"} {
		e.wantAt(401, home, "GET", stream, nobody)
		e.wantAt(200, home, "GET", path, e.guest)
		e.wantAt(200, home, "GET", stream, nobody)
		e.wantAt(401, home, "GET", stream+"?mediaSourceId="+e.film2, nobody) // Jellyfin has not named it.
		e.guard.grants = newGrants(e.clock)
	}
	// A grant from a user who may not see the item is worth nothing.
	e.wantAt(403, home, "GET", "/Videos/"+e.hidden+"/stream", e.guest)
	e.guard.grants.add(credential{e.guest.Reveal(), netip.MustParseAddr(home)}, e.guestID, e.hidden, names{})
	e.wantAt(401, home, "GET", "/Videos/"+e.hidden+"/stream", nobody)
}

func TestGrantEndsWithTheSignIn(t *testing.T) {
	for name, end := range map[string]func(e *env){
		"signed out": func(e *env) {
			if status, _ := e.send("POST", "/Sessions/Logout", at(home, e.guest), ""); status != 204 {
				t.Errorf("signing out: status %d", status)
			}
		},
		"removed": func(e *env) { e.fake.RemoveUser(e.guestID) },
		"disabled": func(e *env) {
			e.fake.EditPolicy(e.guestID, func(p *core.Policy) { p.SetBool(core.FieldIsDisabled, true) })
		},
		"library taken away": func(e *env) {
			e.fake.EditPolicy(e.guestID, func(p *core.Policy) { _ = p.SetList(core.FieldEnabledFolders, nil) })
		},
	} {
		e := newGrantEnv(t, PublicGrants)
		stream := "/Videos/" + e.film + "/stream"
		e.play(home, e.guest)
		e.wantAt(200, home, "GET", stream, nobody)
		e.answer(nil, nil)
		end(e)
		e.answer(e.titles, nil)
		e.clock.Advance(approvalAge)
		if status, _ := e.send("GET", stream, at(home, nobody), ""); status != 401 {
			t.Errorf("%s: status %d", name, status)
		}
	}
	e := newGrantEnv(t, PublicGrants)
	stream := "/Videos/" + e.film + "/stream"
	e.clock.Advance(time.Hour - 3*time.Second)
	e.play(home, e.guest)
	e.clock.Advance(3*time.Second - 1)
	e.wantAt(200, home, "GET", stream, nobody)
	e.clock.Advance(1) // The time is over, although the last check is only seconds old.
	e.wantAt(401, home, "GET", stream, nobody)

	e = newGrantEnv(t, PublicGrants)
	e.play(home, e.sam)
	e.answer(e.titles, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	e.clock.Advance(approvalAge)
	e.wantAt(502, home, "GET", stream[:8]+e.film+"/stream", nobody)
}

func TestGrantAges(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	unused := func() {
		t.Helper()
		e.eventually("the grant is not in use", func() bool {
			e.guard.grants.mu.Lock()
			defer e.guard.grants.mu.Unlock()
			for _, g := range e.guard.grants.byAddr[netip.MustParseAddr(home)] {
				if g.running > 0 {
					return false
				}
			}
			return true
		})
	}
	stream := "/Videos/" + e.film + "/stream"
	e.play(home, e.sam)
	e.clock.Advance(grantIdle - 1)
	e.wantAt(200, home, "GET", stream, nobody)
	unused()
	e.clock.Advance(grantIdle)
	e.wantAt(401, home, "GET", stream, nobody)

	e.play(home, e.sam)
	for range int(grantAge/time.Hour) - 1 {
		e.clock.Advance(time.Hour)
		e.wantAt(200, home, "GET", stream, nobody)
		unused()
	}
	e.clock.Advance(time.Hour) // Use without a token does not renew it for ever.
	e.wantAt(401, home, "GET", stream, nobody)
	if e.guard.grants.total != 0 || len(e.guard.grants.byAddr) != 0 || len(e.guard.grants.byUser) != 0 {
		t.Error("an old grant is kept")
	}

	// A long answer counts as use until it ends.
	s := newGrants(e.clock)
	who := credential{"t", netip.MustParseAddr(home)}
	s.add(who, "u", e.film, names{})
	find := func() []*grant { return s.find(who.from, wish{items: []string{e.film}}) }
	end := s.use(find()[0])
	e.clock.Advance(grantIdle + time.Hour)
	if len(find()) != 1 {
		t.Error("the grant ended during use")
	}
	end()
	e.clock.Advance(grantIdle - 1)
	if len(find()) != 1 {
		t.Error("the pause does not start at the end of use")
	}
}

func TestGrantForLiveTV(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	channel := "/Videos/" + e.channel
	part, foreign := channel+"/hls/"+conversion+"/"+conversion+"1.ts", channel+"/hls/"+conversion+"/"+other+"1.ts"
	file, stream := "/LiveTv/LiveStreamFiles/file1/stream.ts", channel+"/stream?static=true&mediaSourceId="+liveSource
	direct := stream + "&liveStreamId=prefix_" + liveSource
	e.play(home, e.sam)
	e.wantAt(401, home, "GET", "/LiveTv/LiveStreamFiles/file2/stream.ts", nobody) // Named, but not opened by Jellyfin.
	e.wantAt(200, home, "POST", "/Items/"+e.channel+"/PlaybackInfo", e.sam)
	e.wantAt(200, home, "GET", stream, nobody)
	for _, path := range []string{direct, file, part} {
		e.wantAt(401, home, "GET", path, nobody) // Not opened yet.
	}
	e.wantAt(200, home, "POST", "/LiveStreams/Open", e.sam)
	e.wantAt(200, home, "GET", direct, nobody)
	e.wantAt(200, home, "GET", file, nobody)
	e.wantAt(401, elsewhere, "GET", file, nobody)
	e.wantAt(401, home, "GET", "/LiveTv/LiveStreamFiles/file3/stream.ts", nobody)
	e.wantAt(401, home, "GET", part, nobody)
	if _, body := e.send("GET", channel+"/live.m3u8", at(home, e.sam), ""); strings.Count(body, "hls/") != 2 {
		t.Errorf("the playlist has changed: %q", body)
	}
	e.wantAt(200, home, "GET", part, nobody)
	for _, path := range []string{
		foreign, strings.ReplaceAll(foreign, conversion, other), strings.Replace(part, e.channel, e.film, 1), strings.Replace(part, "1.ts", ".m3u8", 1),
		strings.Replace(part, "1.ts", "1x.ts", 1), strings.Replace(part, "1.ts", "1.key", 1),
	} {
		e.wantAt(401, home, "GET", path, nobody)
	}
	e.wantAt(401, elsewhere, "GET", part, nobody)
	e.fake.EditPolicy(e.samID, func(p *core.Policy) { p.SetBool(core.FieldEnableLiveTvAccess, false) })
	e.clock.Advance(approvalAge)
	for _, path := range []string{file, part, direct} {
		e.wantAt(401, home, "GET", path, nobody)
	}

	e = newGrantEnv(t, PublicGrants) // A client may skip the first step, or say the item in its question.
	for _, query := range []string{"", "?itemId=" + e.channel} {
		e.wantAt(200, home, "POST", "/LiveStreams/Open"+query, e.sam)
		e.wantAt(200, home, "GET", "/Videos/"+e.channel+"/stream?liveStreamId=prefix_"+liveSource, nobody)
		e.guard.grants = newGrants(e.clock)
	}
}

func TestGrantNeedsACertainAddress(t *testing.T) {
	own := ""
	for _, a := range ownAddrs() {
		if a.IsGlobalUnicast() {
			own = a.String()
		}
	}
	type try struct {
		mode    Grants
		trusted string
		header  http.Header
		want    bool
	}
	xff := func(values ...string) http.Header { return http.Header{"X-Forwarded-For": values} }
	and := func(name, value string) http.Header {
		h := xff("203.0.113.7")
		h.Set(name, value)
		return h
	}
	tries := []try{
		{PublicGrants, "127.0.0.1", xff("203.0.113.7"), true},
		{PublicGrants, "127.0.0.1", xff("2001:db8::7"), true},
		{PublicGrants, "127.0.0.1,198.51.100.1", xff("203.0.113.7, 198.51.100.1"), true},
		{NoGrants, "127.0.0.1", xff("203.0.113.7"), false},
		{PublicGrants, "", xff("203.0.113.7"), false}, // Anyone could say that.
		{AllGrants, "", xff("203.0.113.7"), false},
		{PublicGrants, "", nil, false},
		{AllGrants, "", nil, false}, // Something on the same machine, probably a proxy.
		{PublicGrants, "127.0.0.1", nil, false},
		{AllGrants, "127.0.0.1", nil, false},
		{AllGrants, "127.0.0.1", xff("unknown"), false},
		{AllGrants, "127.0.0.1,198.51.100.0/24", xff("198.51.100.1"), false},
		{AllGrants, "127.0.0.1", xff("203.0.113.7, 198.51.100.1"), false}, // The last one looks like a proxy.
		{AllGrants, "127.0.0.1", xff("203.0.113.7", "198.51.100.1"), false},
		{AllGrants, "127.0.0.1", and("Cf-Connecting-Ip", "203.0.113.9"), false},
		{AllGrants, "127.0.0.1", and("X-Real-Ip", "203.0.113.9"), false},
		{AllGrants, "127.0.0.1", and("Forwarded", "for=203.0.113.7"), false},
		{PublicGrants, "127.0.0.1", and("X-Real-Ip", "203.0.113.7"), true},
		{PublicGrants, "127.0.0.1,198.51.100.1", and("X-Real-Ip", "198.51.100.1"), true},
		{PublicGrants, "127.0.0.1", xff("192.168.0.7"), false}, // It could be a container network.
		{AllGrants, "127.0.0.1", xff("192.168.0.7"), true},
		{PublicGrants, "127.0.0.1", xff("100.64.0.7"), false},
		{PublicGrants, "127.0.0.1", xff("fd00::7"), false},
		{AllGrants, "127.0.0.1", xff("127.0.0.2"), false},
		{AllGrants, "127.0.0.1", xff("::ffff:127.0.0.2"), false},
		{AllGrants, "127.0.0.1", xff("0.0.0.0"), false},
	}
	if own != "" {
		tries = append(tries, try{AllGrants, "127.0.0.1", xff(own), false})
	}
	for _, x := range tries {
		e := newEnv(t, options{trusted: x.trusted, grants: x.mode})
		e.answer(e.titles, nil)
		h := bearer(e.sam)
		for name, values := range x.header {
			h[name] = values
		}
		e.send("POST", "/Items/"+e.film+"/PlaybackInfo", h, "")
		e.send("GET", "/Videos/"+e.film+"/stream", h, "")
		status, _ := e.send("GET", "/Videos/"+e.film+"/stream", x.header, "")
		if (status == 200) != x.want || status != 200 && status != 401 {
			t.Errorf("%+v: status %d", x, status)
		}
		lines := strings.Count(e.log.String(), "must send their token")
		if want := !x.want && x.mode != NoGrants; (lines == 1) != want || lines > 1 {
			t.Errorf("%+v: %d lines in the log", x, lines)
		}
	}
}

// TestDirectClients: the test server only sees loopback, so this asks the rule.
func TestDirectClients(t *testing.T) {
	for _, x := range []struct {
		mode       Grants
		peer, says string
		ok         bool
	}{
		{PublicGrants, "203.0.113.7:1", "", false}, {AllGrants, "203.0.113.7:1", "", true}, {AllGrants, "192.168.0.7:1", "", true},
		{AllGrants, "192.168.0.7:1", "203.0.113.7", false}, {AllGrants, "[2001:db8::7]:1", "", true}, {AllGrants, "", "", false},
	} {
		e := newEnv(t, options{grants: x.mode})
		r := &http.Request{RemoteAddr: x.peer, Header: http.Header{}}
		if x.says != "" {
			r.Header.Set("X-Forwarded-For", x.says)
		}
		if why := e.guard.uncertain(r); (why == "") != x.ok {
			t.Errorf("%+v: %q", x, why)
		}
	}

	e := newGrantEnv(t, PublicGrants) // An address can become doubtful after the grant.
	e.play(home, e.sam)
	h := at(home, nobody)
	h.Set("X-Real-Ip", elsewhere)
	if status, _ := e.send("GET", "/Videos/"+e.film+"/stream", h, ""); status != 401 {
		t.Errorf("status %d", status)
	}
}

// TestGrantsOfTwo: people behind one address who watch the same film.
func TestGrantsOfTwo(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	stream := "/Videos/" + e.film + "/stream"
	e.play(home, e.guest)
	e.clock.Advance(time.Second)
	e.play(home, e.sam)
	e.fake.RemoveUser(e.samID)
	e.clock.Advance(approvalAge)
	e.wantAt(200, home, "GET", stream, nobody)
	if e.guard.grants.total != 1 {
		t.Error("the grant of a removed user is kept")
	}
	s := newGrants(e.clock)
	from := netip.MustParseAddr(home)
	s.add(credential{"a", from}, "a", e.film, names{sessions: []string{"s-a"}})
	e.clock.Advance(time.Second)
	s.add(credential{"b", from}, "b", e.film, names{sessions: []string{"s-b"}})
	for session, want := range map[string]string{"s-a": "a", "s-b": "b", "": "ba", "s-c": ""} {
		got := ""
		for _, g := range s.find(from, wish{items: []string{e.film}, session: session}) {
			got += g.who.token
		}
		if got != want {
			t.Errorf("session %q: grants of %q, want %q", session, got, want)
		}
	}
}

func TestGrantLimits(t *testing.T) {
	clock := fakeclock.New(start)
	s := newGrants(clock)
	from := netip.MustParseAddr(home)
	has := func(token, item string) bool {
		for _, g := range s.find(from, wish{items: []string{item}}) {
			if g.who.token == token {
				return true
			}
		}
		return false
	}
	s.add(credential{"victim", from}, "victim", "film", names{})
	for i := range 10 * maxGrantsEach {
		clock.Advance(time.Millisecond)
		s.add(credential{fmt.Sprint("t", i%7), from}, "greedy", fmt.Sprint(i), names{})
	}
	last := 10*maxGrantsEach - 1
	if len(s.byUser["greedy"]) != maxGrantsEach || !has("victim", "film") || !has(fmt.Sprint("t", last%7), fmt.Sprint(last)) {
		t.Errorf("%d grants for one user", len(s.byUser["greedy"]))
	}
	for u := range 2 * maxGrants / maxGrantsEach {
		for i := range maxGrantsEach {
			s.add(credential{"t", from}, fmt.Sprint("user", u), fmt.Sprint(u, "-", i), names{})
		}
	}
	if s.total != maxGrants || !has("victim", "film") {
		t.Errorf("%d grants", s.total)
	}
	clock.Advance(grantIdle)
	s.add(credential{"t", from}, "late", "film", names{})
	if s.total != 1 || len(s.byAddr[from]) != 1 || len(s.byUser) != 1 {
		t.Errorf("%d grants after a pause", s.total)
	}
	var many []string
	for i := range 3 * maxNames {
		many = append(many, fmt.Sprint(i))
	}
	s.add(credential{"t", from}, "late", "film", names{sessions: []string{strings.Repeat("s", 300)}, sources: append(many, strings.Repeat("x", 300))})
	g := s.byAddr[from][0]
	if n := len(g.names.sources); n != maxNames || g.names.sources[n-1] != many[len(many)-1] || len(g.names.sessions) != 0 {
		t.Errorf("%d names", n)
	}
}

func TestLearnPassesAnswersOn(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	path := "/Items/" + e.film + "/PlaybackInfo"
	for _, size := range []int{0, 10, maxLearn - 1, maxLearn, maxLearn + 1, 3 * maxLearn} {
		body := strings.Repeat("a", size)
		e.answer(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }, nil)
		req, _ := http.NewRequest("GET", e.url+path, nil)
		req.Header = at(home, e.sam)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || string(got) != body {
			t.Errorf("size %d: %d bytes arrived, %v", size, len(got), err)
		}
	}
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "{")
	}, nil)
	req, _ := http.NewRequest("GET", e.url+path, nil)
	req.Header = at(home, e.sam)
	if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
		if _, err := io.ReadAll(resp.Body); err == nil {
			t.Error("a broken answer looks complete")
		}
		_ = resp.Body.Close()
	}
	held := func() int {
		e.guard.learning.mu.Lock()
		defer e.guard.learning.mu.Unlock()
		return e.guard.learning.total
	}
	e.eventually("the answers are released", func() bool { return held() == 0 })
	if e.guard.grants.total != 0 {
		t.Errorf("%d grants", e.guard.grants.total)
	}
}

func TestLogHidesAddresses(t *testing.T) {
	for address, want := range map[string]string{"192.168.44.55": "192.168.44.0/24", "fd00:1:2:3:4:5:6:7": "fd00:1:2::/48"} {
		e := newGrantEnv(t, PublicGrants)
		e.play(address, e.guest)
		if log := e.log.String(); strings.Contains(log, address) || !strings.Contains(log, "network="+want) {
			t.Errorf("logged %s", log)
		}
	}
}
