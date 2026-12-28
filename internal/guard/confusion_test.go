package guard

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/anbarsaleem/passerby/internal/core"
)

func TestAmbiguousAddresses(t *testing.T) {
	e := newEnv(t, options{})
	id := e.film
	host := "Host: x\r\nConnection: close\r\n"
	for _, line := range []string{
		"GET //Videos/" + id + "/stream", "GET /Videos//" + id + "/stream", "GET /Videos/" + id + "/stream//",
		"GET /./Videos/" + id + "/stream", "GET /web/../Videos/" + id + "/stream", "GET /web/%2e%2e/Videos/" + id + "/stream",
		"GET /web/%2E./Videos/" + id + "/stream", "GET /web/..%2fVideos/" + id + "/stream", "GET /web%2f..%2fVideos/" + id + "/stream",
		"GET /Videos%2F" + id + "/stream", "GET /Videos%5C" + id + "/stream", `GET /Videos\` + id + "/stream", `GET \Videos/` + id + "/stream",
		"GET /%2556ideos/" + id + "/stream", "GET /Videos/" + id + "/%2573tream", "GET /Videos;x/" + id + "/stream", "GET /Videos/" + id + "/stream;x=1",
		"GET /Videos/" + id + "/stream%00", "GET /Videos/" + id + "/stream%0a", "GET /Videos/" + id + "/stream%3F", "GET /Videos/" + id + "/stream%23",
		"GET /Videos/" + id + "/stream#x", "GET /Vide%C5%BFos/" + id + "/stream", "GET /Videos/" + id + "/%C5%BFtream", "GET /Videos/" + id + "/%zz",
		"GET /Artists/%2e%2e/Videos/" + id + "/stream", "GET /Artists/..%2f..%2fVideos%2f" + id + "%2fstream",
		"GET /Artists/%252e%252e%252fVideos/" + id + "/stream", `GET /Artists/x%5C..%5CVideos/` + id + "/stream", "GET /Artists/%2525252525252e",
		"GET /jellyfin/Videos/" + id + "/stream", "GET /emby/Videos/" + id + "/stream", "GET /a/b/audio/" + id + "/stream",
		"POST /jellyfin/System/Restart", "GET /jellyfin/LiveTv/LiveStreamFiles/x/stream.ts", "GET /x/y%2FVideos/" + id + "/stream",
		"GET /emby/Startup/User", "POST /a/b/startup/Complete", "GET /emby/Environment/Drives", "GET /emby/Library/VirtualFolders",
		"GET http://x/Videos/" + id + "/stream", "GET http://x/web/index.html", "GET /Artists/Zo\xc3\xab", "GET /web/index.html?\xff", "OPTIONS *", "GET x",
		"get /Videos/" + id + "/stream", "Get /web/index.html", "TRACE /", "CONNECT x:80", "PROPFIND /", "QUERY /Items",
	} {
		if got := e.raw(line + " HTTP/1.1\r\n" + host + "\r\n"); !slices.Equal(got, []int{400}) {
			t.Errorf("%s: %d", line, got)
		}
	}
	for _, header := range []string{
		"X-HTTP-Method-Override: GET", "X-HTTP-Method: GET", "X-Method-Override: GET",
		"Connection: Authorization", "Connection: keep-alive, X-Emby-Token", "Upgrade: h2c\r\nConnection: Upgrade", "Upgrade: websocket",
		"Upgrade: websocket, h2c\r\nConnection: Upgrade", "Upgrade: h2c\r\nConnection: Upgrade, HTTP2-Settings\r\nHTTP2-Settings: AAMAAABkAAQAoAAAAAIAAAAA",
	} {
		if got := e.raw("GET /web/index.html HTTP/1.1\r\n" + host + header + "\r\n\r\n"); !slices.Equal(got, []int{400}) {
			t.Errorf("%s: %d", header, got)
		}
	}
	if arrived, checks := e.requests(); len(arrived)+len(checks) != 0 {
		t.Errorf("the server got %d requests and %d checks", len(arrived), len(checks))
	}

	// Other ways to write the same address are clear, and are checked.
	for _, path := range []string{"/VIDEOS/" + id + "/STREAM", "/%56ideos/" + id + "/s%74ream/", "/Videos/" + strings.ToUpper(id) + "/stream%2Emp4"} {
		e.want(401, "GET", path, core.Secret{})
		e.want(200, "GET", path, e.guest)
	}
	// So are names, which may contain anything.
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	for _, path := range []string{
		"/", "/Artists/AC%2FDC/Images/Primary", "/Genres/R%26B;Soul", "/Persons/Zo%C3%AB", "/Studios/100%25", "/Artists/50%2525", "/Artists/Videos",
		"/FallbackFont/Fonts/%E5%AD%97%E4%BD%93.ttf", "/web/main.jellyfin.bundle.js?abc", "/MyPlugin/%C3%A9t%C3%A9/file.js",
	} {
		e.forget()
		e.want(204, "GET", path, core.Secret{})
		if arrived, _ := e.requests(); len(arrived) != 1 || arrived[0].RequestURI != path {
			t.Errorf("%s arrived as %v", path, arrived)
		}
	}
}

func TestHTTP2IsNotSpoken(t *testing.T) {
	e := newEnv(t, options{})
	got := e.raw("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00")
	if slices.ContainsFunc(got, func(status int) bool { return status < 400 }) {
		t.Errorf("statuses %d", got)
	}
}

func TestBaseURL(t *testing.T) {
	e := newEnv(t, options{base: "/jellyfin"})
	for _, base := range []string{"/jellyfin", "/JellyFin", "/%6aellyfin"} {
		path := base + "/Videos/" + e.film + "/stream"
		e.want(401, "GET", path, core.Secret{})
		e.want(403, "GET", strings.ReplaceAll(path, e.film, e.hidden), e.guest)
		e.want(200, "GET", path, e.guest)
		e.want(401, "POST", base+"/System/Restart", core.Secret{})
	}
	if _, checks := e.requests(); len(checks) != 3 || checks[0].RequestURI != "/jellyfin/Users/Me" ||
		!strings.HasPrefix(checks[1].RequestURI, "/jellyfin/Items/") {
		t.Errorf("checks = %v", checks)
	}
	// Without the base URL Jellyfin only redirects, but we do not rely on it.
	e.want(401, "GET", "/Videos/"+e.film+"/stream", core.Secret{})
	e.want(400, "GET", "/jellyfin/jellyfin/Videos/"+e.film+"/stream", core.Secret{})
	e.want(400, "GET", "/jellyfinVideos/x/Videos/"+e.film+"/stream", core.Secret{})
	e.want(200, "GET", "/jellyfin/System/Info/Public", core.Secret{})
}

func TestTokens(t *testing.T) {
	e := newEnv(t, options{})
	good, other := e.guest.Reveal(), e.sam.Reveal()
	auth := func(s string) http.Header { return http.Header{"Authorization": {s}} }
	path := "/Videos/" + e.film + "/stream"
	for name, x := range map[string]struct {
		query  string
		header http.Header
		want   int
	}{
		"header":                  {"", auth(`MediaBrowser Token="` + good + `"`), 200},
		"no quotes":               {"", auth(`mediabrowser Token=` + good), 200},
		"old scheme":              {"", auth(`Emby Client="x", Token="` + good + `"`), 200},
		"encoded":                 {"", auth(fmt.Sprintf(`MediaBrowser Token="%%%02x%s"`, good[0], good[1:])), 200},
		"comma and equal sign":    {"", auth(`MediaBrowser Device="a, Token=b", Token="` + good + `"`), 200},
		"name before last equal":  {"", auth(`MediaBrowser Client=Token="` + good + `"`), 200},
		"name stays":              {"", auth(`MediaBrowser Token=,` + good), 200},
		"old header":              {"", http.Header{"X-Emby-Authorization": {`MediaBrowser Token="` + good + `"`}}, 200},
		"X-Emby-Token":            {"", http.Header{"X-Emby-Token": {good}}, 200},
		"X-MediaBrowser-Token":    {"", http.Header{"X-Mediabrowser-Token": {good}}, 200},
		"ApiKey":                  {"?ApiKey=" + good, nil, 200},
		"apikey":                  {"?apikey=" + good, nil, 200},
		"encoded name":            {"?%41piKey=" + good, nil, 200},
		"api_key":                 {"?api_key=" + good, nil, 200},
		"the same twice":          {"?ApiKey=" + good, auth(`MediaBrowser Token="` + good + `"`), 200},
		"empty in the header":     {"?ApiKey=" + good, auth(`MediaBrowser Client="x", Token=""`), 200},
		"a proxy's password":      {"?ApiKey=" + good, auth(`Basic eDp5`), 200},
		"bearer":                  {"", auth(`Bearer ` + good), 401},
		"token in lower case":     {"", auth(`MediaBrowser token="` + good + `"`), 401},
		"no space":                {"", auth(`MediaBrowser`), 401},
		"odd characters":          {"?ApiKey=%22x", nil, 401},
		"path in the token":       {"?ApiKey=..%2fx", nil, 401},
		"two in one header":       {"", auth(`MediaBrowser Token="` + good + `", Token="` + other + `"`), 400},
		"header and query":        {"?ApiKey=" + other, auth(`MediaBrowser Token="` + good + `"`), 400},
		"header and old query":    {"?api_key=" + other, auth(`MediaBrowser Token="` + good + `"`), 400},
		"two queries":             {"?ApiKey=" + good + "&api_key=" + other, nil, 400},
		"one query twice":         {"?ApiKey=" + good + "&ApiKey=" + good, nil, 400},
		"two spellings":           {"?ApiKey=" + good + "&apikey=" + other, nil, 400},
		"two headers":             {"", http.Header{"Authorization": {`MediaBrowser Token="` + good + `"`, `MediaBrowser Token="` + other + `"`}}, 400},
		"old and new header":      {"", http.Header{"Authorization": {`MediaBrowser Token="` + good + `"`}, "X-Emby-Token": {other}}, 400},
		"X-Emby-Token twice":      {"", http.Header{"X-Emby-Token": {good, good}}, 400},
		"old header, other token": {"", http.Header{"Authorization": {`MediaBrowser Token="` + good + `"`}, "X-Emby-Authorization": {`Emby Token="` + other + `"`}}, 400},
	} {
		e.forget()
		if x.header == nil {
			x.header = http.Header{}
		}
		if got, _ := e.send("GET", path+x.query, x.header, ""); got != x.want {
			t.Errorf("%s: status %d, want %d", name, got, x.want)
			continue
		}
		arrived, checks := e.requests()
		for _, r := range checks {
			if h := r.Header.Get("Authorization"); h != `MediaBrowser Token="`+good+`"` {
				t.Errorf("%s: the check used %q", name, h)
			}
		}
		if x.want != 200 {
			continue
		}
		// What the client sent goes on as it was.
		if len(arrived) != 1 || arrived[0].RequestURI != path+x.query {
			t.Fatalf("%s: %d requests arrived", name, len(arrived))
		}
		for field := range x.header {
			if !slices.Equal(arrived[0].Header[field], x.header[field]) {
				t.Errorf("%s: %s arrived as %q", name, field, arrived[0].Header[field])
			}
		}
		if len(x.header) == 0 && arrived[0].Header["Authorization"] != nil {
			t.Errorf("%s: the guard added a token", name)
		}
	}
}

// TestSmuggling: whatever a server in front makes of these, a second request in
// the body must not get past the checks.
func TestSmuggling(t *testing.T) {
	e := newEnv(t, options{})
	hidden := "GET /Videos/" + e.film + "/stream HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"
	head := "POST /Sessions/Playing HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\n"
	for name, request := range map[string]string{
		"both lengths":             head + "Content-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n" + hidden,
		"both, body by length":     head + "Transfer-Encoding: chunked\r\nContent-Length: 300\r\n\r\n0\r\n\r\n" + hidden,
		"two lengths":              head + "Content-Length: 0\r\nContent-Length: 9\r\n\r\n" + hidden,
		"negative length":          head + "Content-Length: -1\r\n\r\n" + hidden,
		"length with a sign":       head + "Content-Length: +0\r\n\r\n" + hidden,
		"unknown encoding":         head + "Transfer-Encoding: xchunked\r\n\r\n0\r\n\r\n" + hidden,
		"two encodings":            head + "Transfer-Encoding: chunked\r\nTransfer-Encoding: identity\r\n\r\n0\r\n\r\n" + hidden,
		"space before the colon":   head + "Transfer-Encoding : chunked\r\n\r\n0\r\n\r\n" + hidden,
		"bad chunk size":           head + "Transfer-Encoding: chunked\r\n\r\nzz\r\n" + hidden,
		"huge chunk size":          head + "Transfer-Encoding: chunked\r\n\r\nfffffffffffffffff\r\n" + hidden,
		"chunk without its end":    head + "Transfer-Encoding: chunked\r\n\r\n1\r\nabc\r\n0\r\n\r\n" + hidden,
		"folded header":            head + "X: a\r\n Transfer-Encoding: chunked\r\n\r\n" + hidden,
		"length on the upgrade":    "GET /socket HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nContent-Length: 0\r\n\r\n" + hidden,
		"get with a body":          "GET /web/x HTTP/1.1\r\nHost: x\r\nContent-Length: 3\r\n\r\nabc" + hidden,
		"get with two body limits": "GET /web/x HTTP/1.1\r\nHost: x\r\nContent-Length: 3\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n" + hidden,
		"null in a header":         head + "X: a\x00b\r\n\r\n" + hidden,
	} {
		e.forget()
		statuses := e.raw(request)
		arrived, _ := e.requests()
		for _, r := range arrived {
			if strings.HasPrefix(r.RequestURI, "/Videos/") {
				t.Errorf("%s: the hidden request arrived", name)
			}
			if r.Header["Transfer-Encoding"] != nil || len(r.TransferEncoding) > 0 && r.ContentLength >= 0 {
				t.Errorf("%s: the server got two lengths", name)
			}
		}
		if strings.Contains(request, "chunked") && !strings.Contains(name, "folded") && len(statuses) > 1 {
			t.Errorf("%s: %d answers", name, len(statuses))
		}
	}
}

func TestForwardedHeaders(t *testing.T) {
	claims := http.Header{
		"X-Forwarded-For": {"203.0.113.1, 198.51.100.7:1234", "192.0.2.10"}, "X-Forwarded-Proto": {"https"}, "X-Forwarded-Host": {"jellyfin.example.com"},
		"X-Real-Ip": {"10.0.0.1"}, "Forwarded": {"for=10.0.0.1"}, "X-Forwarded-Prefix": {"/x"}, "X-Original-Url": {"/Videos"}, "X-Rewrite-Url": {"/Videos"},
	}
	for trusted, want := range map[string][3]string{
		"":                          {"127.0.0.1", "http", ""},
		"192.0.2.0/24":              {"127.0.0.1", "http", ""}, // Not who sent it.
		"127.0.0.1":                 {"192.0.2.10", "https", "jellyfin.example.com"},
		"127.0.0.1, 192.0.2.0/24":   {"198.51.100.7", "https", "jellyfin.example.com"},
		"127.0.0.0/8,0.0.0.0/0,::1": {"203.0.113.1", "https", "jellyfin.example.com"},
	} {
		e := newEnv(t, options{trusted: trusted})
		h := claims.Clone()
		h.Set("Authorization", bearer(e.guest).Get("Authorization"))
		if status, _ := e.send("GET", "/Videos/"+e.film+"/stream", h, ""); status != 200 {
			t.Fatalf("status %d", status)
		}
		arrived, checks := e.requests()
		got := arrived[0].Header
		if [3]string{strings.Join(got["X-Forwarded-For"], "+"), got.Get("X-Forwarded-Proto"), got.Get("X-Forwarded-Host")} != want {
			t.Errorf("trusted %q: %v", trusted, got)
		}
		for _, name := range []string{"X-Real-Ip", "Forwarded", "X-Forwarded-Prefix", "X-Original-Url", "X-Rewrite-Url"} {
			if got[name] != nil {
				t.Errorf("%s was passed on", name)
			}
		}
		if from := checks[0].Header.Get("X-Forwarded-For"); from != want[0] {
			t.Errorf("trusted %q: the check came from %q", trusted, from)
		}
	}
	for _, bad := range []string{"proxy", "192.0.2.0/33", "192.0.2.1:80", "fe80::1%eth0"} {
		if _, err := ParseTrusted(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestProxyIsNotTrusted(t *testing.T) {
	for _, x := range []struct {
		trusted, peer string
		forwarded     bool
		lines         int
	}{
		{"", "127.0.0.1:1", true, 1}, {"192.0.2.10", "10.0.0.2:1", true, 1}, {"", "[fd00::2]:1", true, 1}, {"", "100.64.0.1:1", true, 1},
		{"", "[::ffff:192.168.0.2]:1", true, 1}, {"10.0.0.0/8", "10.0.0.2:1", true, 0}, {"", "10.0.0.2:1", false, 0}, {"", "203.0.113.1:1", true, 0},
	} {
		e := newEnv(t, options{trusted: x.trusted})
		for range 3 {
			r, err := http.NewRequest("GET", "/", nil)
			if err != nil {
				t.Fatal(err)
			}
			r.RemoteAddr = x.peer
			if x.forwarded {
				r.Header.Set("X-Forwarded-For", "203.0.113.77")
			}
			e.guard.noticeProxy(r)
		}
		text := e.log.String()
		if strings.Count(text, "\n") != x.lines || strings.Contains(text, "203.0.113.77") ||
			x.lines > 0 && !strings.Contains(text, "--guard-trusted-proxies") {
			t.Errorf("%+v: %s", x, text)
		}
	}
	e := newEnv(t, options{})
	e.send("GET", "/web/index.html", http.Header{"X-Forwarded-For": {"203.0.113.77"}}, "")
	if !strings.Contains(e.log.String(), "address=127.0.0.1") {
		t.Errorf("log: %s", e.log)
	}
}
