package guard

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// mediaPaths is every route of Jellyfin 12.4 below /Videos, /Audio and /LiveTv
// that sends content or a playlist. {id} is an item.
var mediaPaths = []string{
	// Without a sign-in.
	"/Videos/{id}/stream", "/Videos/{id}/stream.mp4", "/Audio/{id}/stream", "/Audio/{id}/stream.mp3",
	"/Videos/{id}/hls/list/0.ts", "/Audio/{id}/hls/0/stream.mp3", "/Audio/{id}/hls/0/stream.aac",
	"/Videos/{id}/{id}/Subtitles/2/Stream.vtt", "/Videos/{id}/{id}/Subtitles/2/0/Stream.srt", "/Videos/{id}/{id}/Attachments/3",
	// With one, but not all look at the library.
	"/Videos/{id}/hls/list/stream.m3u8", "/Videos/{id}/{id}/Subtitles/2/subtitles.m3u8",
	"/Videos/{id}/master.m3u8", "/Videos/{id}/main.m3u8", "/Videos/{id}/live.m3u8", "/Videos/{id}/hls1/main/0.ts", "/Videos/{id}/hls1/main/-1.mp4",
	"/Audio/{id}/master.m3u8", "/Audio/{id}/main.m3u8", "/Audio/{id}/hls1/main/0.aac", "/Audio/{id}/universal",
	"/Videos/{id}/Trickplay/320/tiles.m3u8", "/Videos/{id}/Trickplay/320/0.jpg",
}

func TestMediaRoutes(t *testing.T) {
	e := newEnv(t, options{})
	garbage := core.NewSecret("0123456789abcdef0123456789abcdef")
	for _, path := range mediaPaths {
		at := func(id string) string { return strings.ReplaceAll(path, "{id}", id) }
		if to, _ := findRoute("GET", strings.Split(strings.ToLower(at(e.film)[1:]), "/")); to.kind != media {
			t.Errorf("%s is not in the table", path)
		}
		if model("GET", at(e.film), "", append(openContent, limitlessContent...)) == nil {
			t.Errorf("%s is not in the model", path)
		}
		dashed := e.film[:8] + "-" + e.film[8:12] + "-" + e.film[12:16] + "-" + e.film[16:20] + "-" + e.film[20:]
		for _, method := range []string{"GET", "HEAD"} {
			e.forget()
			e.want(401, method, at(e.film), core.Secret{})
			e.want(401, method, at(e.film), garbage)
			e.want(403, method, at(e.hidden), e.guest)
			e.want(403, method, at(garbage.Reveal()), e.admin) // No such item.
			e.want(400, method, at(strings.Repeat("0", 32)), e.admin)
			e.want(400, method, at("%7B"+dashed+"%7D"), e.guest)
			if arrived, _ := e.requests(); len(arrived) != 0 {
				t.Errorf("%s: %s reached the server", path, arrived[0].URL)
			}
			for _, token := range []core.Secret{e.guest, e.sam, e.admin, e.key} {
				e.want(200, method, at(e.film), token)
			}
			e.want(200, method, at(dashed), e.guest)
			e.want(200, method, strings.ToUpper(at(e.film))+"/", e.guest)
			e.want(200, method, at(e.hidden), e.sam)
		}
	}
}

func TestDownloads(t *testing.T) {
	e := newEnv(t, options{trusted: "127.0.0.1"})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("file")) }, nil)
	allow := func(on bool) {
		e.fake.EditPolicy(e.guestID, func(p *core.Policy) { p.SetBool(core.FieldEnableContentDownloading, on) })
		e.clock.Advance(approvalAge)
	}
	each := func(want int, address, item, more string, token core.Secret) {
		t.Helper()
		for _, path := range []string{"/Items/" + item + "/File", "/Items/" + item + "/Download", "/items/" + item + "/download/"} {
			for _, method := range []string{"GET", "HEAD"} {
				e.wantAt(want, address, method, path+more, token)
			}
		}
	}
	each(403, home, e.film, "", e.guest)
	allow(true)
	each(200, home, e.film, "", e.guest)
	each(403, home, e.hidden, "", e.guest)
	each(403, home, e.film, "?itemId="+e.hidden, e.guest)
	each(400, home, "x", "", e.guest)
	each(200, home, e.film, "", e.sam)
	e.wantAt(200, home, "GET", "/Videos/"+e.film+"/stream", e.guest) // This makes a grant,
	each(401, home, e.film, "", nobody)                              // which is not for downloads.
	allow(false)
	each(403, home, e.film, "", e.guest)
	allow(true)
	e.clock.Advance(time.Hour)
	each(401, home, e.film, "", e.guest)
}

func TestLiveTV(t *testing.T) {
	e := newEnv(t, options{})
	for _, path := range []string{"/LiveTv/LiveRecordings/abc/stream", "/LiveTv/LiveStreamFiles/abc/stream.ts"} {
		if model("GET", path, "", openContent) == nil {
			t.Errorf("%s is not in the model", path)
		}
		e.want(401, "GET", path, core.Secret{})
		e.want(403, "GET", path, e.guest)
		for _, token := range []core.Secret{e.sam, e.admin, e.key} {
			e.want(200, "GET", path, token)
		}
	}
	e.want(200, "GET", "/Videos/"+e.channel+"/stream?mediaSourceId=tuner_1", e.sam)
	e.want(403, "GET", "/Videos/"+e.channel+"/stream", e.guest)
	// Here Jellyfin uses the source as an item.
	e.want(403, "GET", "/Videos/"+e.channel+"/Trickplay/320/0.jpg?mediaSourceId="+e.guestID, e.sam)
	// A live stream says nothing about the item.
	e.want(403, "GET", "/Videos/"+e.film+"/stream?LiveStreamId=x", e.guest)
	e.want(200, "GET", "/Videos/"+e.film+"/stream?LiveStreamId=x", e.sam)
	e.want(400, "GET", "/Videos/"+e.film+"/stream?mediaSourceId=tuner_1", e.sam)
	e.want(200, "GET", "/Videos/"+e.film+"/stream?mediaSourceId=tuner_1", e.key) // It may see everything.
}

func TestEveryIDCounts(t *testing.T) {
	e := newEnv(t, options{})
	good := "/Videos/" + e.film
	for path, want := range map[string]int{
		good + "/stream?mediaSourceId=" + e.film2:                                              200,
		good + "/stream?mediaSourceId=" + e.hidden:                                             403,
		good + "/stream?MEDIASOURCEID=" + e.hidden:                                             403,
		good + "/stream?%6dediaSourceId=" + e.hidden:                                           403,
		good + "/stream?media%53ourceId=" + strings.ToUpper(e.hidden):                          403,
		good + "/stream?itemId=" + e.hidden:                                                    403,
		good + "/stream?mediaSourceId=" + e.film + "&mediaSourceId=" + e.hidden:                400,
		good + "/stream?mediaSourceId=" + e.film + "&MediaSourceId=" + e.hidden:                400,
		good + "/stream?mediaSourceId%3D" + e.hidden:                                           400, // Decoded twice.
		good + "/stream?params=%3B%3B" + e.hidden:                                              400,
		good + "/stream?mediaSourceId=%7B" + e.hidden + "%7D":                                  400,
		good + "/stream?mediaSourceId=%zz":                                                     400,
		good + "/stream?mediaSourceId=":                                                        200,
		good + "/" + e.hidden + "/Subtitles/1/Stream.vtt":                                      403,
		good + "/" + e.film + "/Subtitles/1/Stream.vtt?itemId=" + e.hidden:                     403,
		good + "/" + e.film + "/Subtitles/1/Stream.vtt?mediaSourceId=" + e.hidden:              403,
		good + "/" + e.hidden + "/Attachments/1":                                               403,
		good + "/Trickplay/320/0.jpg?MediaSourceId=" + e.hidden:                                403,
		"/Videos/" + e.hidden + "/" + e.film + "/Subtitles/1/Stream.vtt":                       403,
		"/Videos/" + e.hidden + "/stream?itemId=" + e.film + "&mediaSourceId=" + e.film:        403,
		"/Audio/" + e.film + "/universal?mediaSourceId=" + e.hidden:                            403,
		"/Videos/" + e.film + "/somethingNew?mediaSourceId=" + e.hidden:                        403,
		"/Videos/" + e.film + "/hls1/main/0.ts?runtimeTicks=0&mediaSourceId=" + e.film + "&x=": 200,
	} {
		e.want(want, "GET", path, e.guest)
	}
}

// TestUnknownMedia: a later version may have more than this one.
func TestUnknownMedia(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	for _, path := range []string{"/Videos/new", "/Videos", "/Audio/" + e.film + "/new", "/LiveTv/new", "/LiveTv/Channels", "/videos/ActiveEncodings"} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			e.want(401, method, path, core.Secret{})
			e.want(401, method, path, core.NewSecret("nobody"))
			e.want(204, method, path, e.guest)
		}
	}
	e.want(403, "GET", "/Audio/"+e.hidden+"/new", e.guest)
	e.want(403, "POST", "/Videos/"+e.hidden+"/Subtitles", e.guest)
}

func TestGuestsMayNot(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	damaged := e.fake.AddUser("damaged", "pw", false)
	e.fake.EditPolicy(damaged, func(p *core.Policy) {
		p.SetBool(core.FieldEnableContentDownloading, false)
		if err := p.SetList(core.FieldBlockedTags, []string{"passerby.v1.oops"}); err != nil {
			t.Error(err)
		}
	})
	unclear := e.fake.AddSession(damaged, "x").Token
	for _, r := range []struct{ method, path string }{
		{"GET", "/Items/" + e.film + "/File"}, {"GET", "/Items/" + e.film + "/Download"}, {"HEAD", "/items/" + e.film + "/download/"},
		{"POST", "/Items/" + e.film + "/Refresh"}, {"POST", "/Library/Refresh"}, {"POST", "/ScheduledTasks/Running/x"},
		{"POST", "/Library/Series/Added"}, {"POST", "/Library/Series/Updated"}, {"POST", "/Library/Movies/Added"},
		{"POST", "/Library/Movies/Updated"}, {"POST", "/Library/Media/Updated"},
		{"GET", "/System/Configuration"}, {"GET", "/System/Configuration/livetv"}, {"GET", "/System/Configuration/network"},
		{"GET", "/Users"}, {"GET", "/Users?isDisabled=false"}, {"GET", "/Users/" + e.adminID}, {"GET", "/Users/%7B" + e.adminID + "%7D"},
	} {
		e.want(401, r.method, r.path, core.Secret{})
		e.want(403, r.method, r.path, e.guest)
		e.want(403, r.method, r.path, unclear)
		for _, token := range []core.Secret{e.sam, e.admin, e.key} {
			e.want(204, r.method, r.path, token)
		}
	}
	for _, path := range []string{
		"/Users/" + e.guestID, "/Users/" + strings.ToUpper(e.guestID), "/Users/Me", "/Users/Public", "/System/Configuration/encoding",
		"/System/Info", "/Items/" + e.film, "/Items/" + e.film + "/PlaybackInfo", "/Items/" + e.film + "/Images/Primary",
		"/Library/MediaFolders", "/UserViews", "/socket",
	} {
		e.want(204, "GET", path, e.guest)
	}
	e.want(204, "POST", "/Users/AuthenticateByName", core.Secret{})
	e.want(204, "GET", "/Items/"+e.film+"/Images/Primary", core.Secret{}) // Images stay open.
}

func TestMarkedAdminIsNoGuest(t *testing.T) {
	e := newEnv(t, options{})
	e.fake.EditPolicy(e.guestID, func(p *core.Policy) { p.SetBool(core.FieldIsAdministrator, true) })
	e.want(200, "GET", "/Users", e.guest)
}

func TestRestart(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	for _, path := range []string{"/System/Restart", "/System/Shutdown", "/system/restart/", "/SYSTEM/%53hutdown"} {
		e.want(401, "POST", path, core.Secret{})
		e.want(401, "POST", path, core.NewSecret("nobody"))
		e.want(403, "POST", path, e.guest)
		e.want(403, "POST", path, e.sam) // On what looks like the local network, Jellyfin would do it.
		e.want(204, "POST", path, e.admin)
		e.want(204, "POST", path, e.key)
	}
}

func TestSetupWizard(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil) // As an unfinished server.
	for _, call := range []string{
		"GET /Startup/User", "POST /Startup/User", "GET /Startup/FirstUser", "POST /Startup/Complete", "GET /startup/Configuration/",
		"POST /St%61rtup/RemoteAccess", "GET /Environment/Drives", "GET /Environment/DirectoryContents?path=/", "GET /Library/VirtualFolders",
		"POST /Library/VirtualFolders?name=x", "DELETE /library/virtualfolders/Paths", "POST /Library/VirtualFolders/Paths/Update",
	} {
		method, path, _ := strings.Cut(call, " ")
		e.want(401, method, path, core.Secret{})
		e.want(401, method, path, core.NewSecret("nobody"))
		e.want(403, method, path, e.guest)
		e.want(403, method, path, e.sam)
		e.want(204, method, path, e.admin)
	}
}

func TestPlaylists(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	const list, made = "/Playlists", "/Playlists/0123456789abcdef0123456789abcdef"
	for _, x := range []struct {
		path, body string
		want       int
	}{
		{list, `{"Name":"a","IsPublic":false}`, 204},
		{list, `{"Name":"a","isPublic":false}`, 204},
		{list, `{"Name":"a","IsPublic":true}`, 403},
		{list, `{"Name":"a","ISPUBLIC":true}`, 403},
		{list, `{"Name":"a","\u0049sPublic":true}`, 403},
		{list, `{"Name":"a","IsPublic":true,"IsPublic":false}`, 403},
		{list, `{"Name":"a","IsPublic":"true"}`, 403},
		{list, `{"Name":"a"}`, 403}, // Public if left out.
		{list, ``, 204},             // Not public in this case.
		{list, `{"Name":"a",/* */"IsPublic":true}`, 400},
		{list, `[]`, 400},
		{list, `{"a":1}{"IsPublic":true}`, 400},
		{made, `{"Name":"b"}`, 204},
		{made, `{"IsPublic":null}`, 204},
		{made, `{"IsPublic":true}`, 403},
		{made + "/Items?ids=x", `{"IsPublic":true}`, 204},
	} {
		if got, _ := e.send("POST", x.path, bearer(e.guest), x.body); got != x.want {
			t.Errorf("%s %s: status %d, want %d", x.path, x.body, got, x.want)
		}
		if got, _ := e.send("POST", x.path, bearer(e.sam), x.body); got != 204 {
			t.Errorf("%s %s by someone else: status %d", x.path, x.body, got)
		}
	}
	for name, value := range map[string]string{
		"Content-Type": "application/json; charset=utf-16", "Content-Encoding": "gzip",
	} {
		h := bearer(e.guest)
		h.Set("Content-Type", "application/json")
		h.Set(name, value)
		if got, _ := e.send("POST", list, h, `{"IsPublic":false}`); got != 400 {
			t.Errorf("%s %s: status %d", name, value, got)
		}
	}
	if got, _ := e.send("POST", list, bearer(e.guest), `{"IsPublic":false,"x":"`+strings.Repeat("x", maxPlaylist)+`"}`); got != 413 {
		t.Errorf("a huge playlist: status %d", got)
	}
}

func TestPlaylistArrivesWhole(t *testing.T) {
	e := newEnv(t, options{})
	got := make(chan string, 1)
	e.answer(func(_ http.ResponseWriter, r *http.Request) {
		b := new(strings.Builder)
		_ = r.Write(b)
		got <- b.String()
	}, nil)
	body := `{"Name":"a","IsPublic":false}`
	e.raw("POST /Playlists HTTP/1.1\r\nHost: x\r\nAuthorization: " + bearer(e.guest).Get("Authorization") +
		"\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n1d\r\n" + body + "\r\n0\r\n\r\n")
	if text := <-got; !strings.HasSuffix(text, body) || !strings.Contains(text, "Content-Length: 29") {
		t.Errorf("got %q", text)
	}
}
