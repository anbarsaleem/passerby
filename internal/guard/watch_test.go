package guard

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
)

// endless sends parts until the client or the guard ends it, and turns an Upgrade
// into a WebSocket that does the same. It fills every buffer on the way.
func endless(w http.ResponseWriter, r *http.Request) {
	block := make([]byte, 64<<10)
	if r.Header.Get("Upgrade") != "" {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		for err = rw.Flush(); err == nil; {
			_, err = conn.Write(block)
		}
		return
	}
	for {
		if _, err := w.Write(block); err != nil {
			return
		}
	}
}

// player is a client that reads only when it is told to.
type player struct {
	t    testing.TB
	conn net.Conn
	r    *bufio.Reader
}

func (e *env) start(path string, header http.Header) *player {
	e.t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = conn.Close() })
	p := &player{e.t, conn, bufio.NewReader(conn)}
	_, _ = io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: x\r\n")
	_ = header.Write(conn)
	_, _ = io.WriteString(conn, "\r\n")
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(p.r, nil) //nolint:bodyclose // The connection is closed.
	if err != nil || resp.StatusCode != 200 && resp.StatusCode != 101 {
		e.t.Fatalf("GET %s: %v, %v", path, resp, err)
	}
	return p
}

// plays reads more than what the buffers on the way can hold.
func (p *player) plays() {
	p.t.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := io.CopyN(io.Discard, p.r, 32<<20); err != nil {
		p.t.Errorf("the answer ended after %d bytes: %v", n, err)
	}
}

func (p *player) isCut() {
	p.t.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, p.r); err != nil && strings.Contains(err.Error(), "timeout") {
		p.t.Error("the answer goes on")
	}
}

func (e *env) runningAnswers() (n int) {
	w := e.guard.watcher
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.signIns {
		n += len(s.running)
	}
	return n
}

func (e *env) wantRunning(n int) {
	e.t.Helper()
	e.eventually(fmt.Sprintf("%d answers are running", n), func() bool { return e.runningAnswers() == n })
}

// callerChecks counts the questions who a token belongs to.
func (e *env) callerChecks() (n int) {
	_, checks := e.requests()
	for _, r := range checks {
		if r.URL.Path == "/Users/Me" {
			n++
		}
	}
	return n
}

// pausing waits until so many watchers have their answers and wait for the time of
// the next question. Moving the clock before that could make them miss it.
func (e *env) pausing(signIns int) {
	e.t.Helper()
	e.eventually("the watchers pause", func() bool { return e.timers.within(watchPause) >= signIns })
}

// tick lets the watchers ask once more and waits for their questions.
func (e *env) tick(signIns int) {
	e.t.Helper()
	before := e.callerChecks()
	e.pausing(signIns)
	e.clock.Advance(watchPause)
	e.eventually("the watchers ask", func() bool { return e.callerChecks() >= before+signIns })
}

func newWatchEnv(t testing.TB) *env {
	t.Helper()
	e := newEnv(t, options{trusted: "127.0.0.1"})
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "PlaybackInfo") {
			e.titles(w, r)
			return
		}
		endless(w, r)
	}, nil)
	return e
}

func upgrade(h http.Header) http.Header {
	h.Set("Connection", "Upgrade")
	h.Set("Upgrade", "websocket")
	return h
}

// extend changes the end of the guest's time.
func (e *env) extend(end time.Time) {
	e.fake.EditPolicy(e.guestID, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: end, Action: core.ActionDelete}); err != nil {
			e.t.Error(err)
		}
	})
}

func TestCutAfterRemoval(t *testing.T) {
	e := newWatchEnv(t)
	film := "/Videos/" + e.film + "/stream"
	second := e.fake.AddSession(e.guestID, "phone").Token
	e.play(home, e.guest)
	mine := []*player{
		e.start(film, at(home, e.guest)), e.start(film, at(home, nobody)), // One through the grant.
		e.start("/socket", upgrade(at(home, e.guest))), e.start("/LiveTv/Channels", at(home, e.guest)),
	}
	others := []*player{
		e.start(film, at(home, e.sam)), e.start(film, at(elsewhere, e.admin)), e.start("/socket", upgrade(at(home, e.sam))), e.start(film, at(home, second)),
	}
	e.wantRunning(8)
	e.tick(4)
	mine[1].plays()

	// Only this token is signed out. All stand still, as if they were paused.
	e.send("POST", "/Sessions/Logout", nil, "") // Nothing without a token.
	for _, x := range e.fake.Sessions() {
		if x.DeviceName == "tv" {
			resp := e.asFake("POST", "/Sessions/Logout", e.guest)
			if resp != 204 {
				t.Fatalf("status %d", resp)
			}
		}
	}
	e.tick(4)
	e.wantRunning(4)
	e.eventually("the paused answers end while nobody reads", func() bool { return e.handling.Load() == 4 })
	for _, p := range mine {
		p.isCut()
	}
	for _, p := range others {
		p.plays()
	}
	e.wantAt(401, home, "GET", film, e.guest)
	fresh := e.fake.AddSession(e.guestID, "tv 2").Token // A new sign-in has nothing to do with the old one.
	e.start(film, at(home, fresh)).plays()
	if text := e.log.String(); strings.Count(text, "the guard ended running requests") != 1 || !strings.Contains(text, "requests=4") {
		t.Errorf("log: %s", text)
	}
}

// asFake talks to the fake server directly.
func (e *env) asFake(method, path string, token core.Secret) int {
	e.t.Helper()
	req, err := http.NewRequest(method, e.fake.URL()+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header = bearer(token)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestCutAtTheExactTime(t *testing.T) {
	e := newWatchEnv(t)
	film := "/Videos/" + e.film + "/stream"
	e.clock.Advance(time.Hour - 7*time.Second)
	guest, sam := e.start(film, at(home, e.guest)), e.start(film, at(home, e.sam))
	e.wantRunning(2)
	e.tick(2) // This is also the question shortly before the end.
	e.pausing(2)
	// From here, Jellyfin answers nothing. The end is known without it.
	hold := make(chan struct{})
	e.answer(endless, func(http.ResponseWriter, *http.Request) { <-hold })
	defer close(hold)
	time.Sleep(20 * time.Millisecond) // For the last answers.
	e.clock.Advance(2*time.Second - 1)
	time.Sleep(20 * time.Millisecond)
	if n := e.runningAnswers(); n != 2 {
		t.Fatalf("%d answers are running before the end", n)
	}
	e.clock.Advance(1)
	e.wantRunning(1)
	guest.isCut()
	sam.plays()
}

// sayingGoodbye waits until so many watchers have cut the answers and wait for the
// end of the WebSockets.
func (e *env) sayingGoodbye(signIns int) {
	e.t.Helper()
	e.wantRunning(0)
	e.eventually("the WebSockets have a last moment", func() bool { return e.timers.within(farewell) >= signIns })
}

func TestWebSocketOutlivesTheTime(t *testing.T) {
	e := newWatchEnv(t)
	film := "/Videos/" + e.film + "/stream"
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stream") {
			r.Header.Del("Upgrade") // Jellyfin ignores it there.
		}
		endless(w, r)
	}, nil)
	socket := e.start("/socket", upgrade(at(home, e.guest)))
	films := []*player{e.start(film, at(home, e.guest)), e.start(film, upgrade(at(home, e.guest)))}
	e.wantRunning(3)
	e.pausing(1)
	e.clock.Advance(time.Hour)
	e.sayingGoodbye(1)
	for _, p := range films {
		p.isCut()
	}
	e.eventually("only the WebSocket is left", func() bool { return e.handling.Load() == 1 })
	for _, path := range []string{"/socket", film} {
		if status, _ := e.send("GET", path, upgrade(at(home, e.guest)), ""); status != 401 {
			t.Errorf("a new request for %s: status %d", path, status)
		}
	}
	e.clock.Advance(farewell - 1)
	socket.plays()
	e.clock.Advance(1)
	socket.isCut()
	e.eventually("nothing is left", func() bool { return e.handling.Load() == 0 })
}

// TestLeavingDuringTheGoodbye: the watcher must not wait for the rest of the time.
func TestLeavingDuringTheGoodbye(t *testing.T) {
	e := newWatchEnv(t)
	socket := e.start("/socket", upgrade(at(home, e.guest)))
	e.wantRunning(1)
	w := e.guard.watcher
	w.mu.Lock()
	var watched *signIn
	for _, s := range w.signIns {
		watched = s
	}
	w.mu.Unlock()
	e.pausing(1)
	e.clock.Advance(time.Hour)
	e.sayingGoodbye(1)
	_ = socket.conn.Close()
	select {
	case <-watched.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher still waits")
	}
}

func TestDownloadIsCut(t *testing.T) {
	e := newWatchEnv(t)
	e.fake.EditPolicy(e.guestID, func(p *core.Policy) { p.SetBool(core.FieldEnableContentDownloading, true) })
	guest, sam := e.start("/Items/"+e.film+"/Download", at(home, e.guest)), e.start("/Items/"+e.film+"/Download", at(home, e.sam))
	e.wantRunning(2)
	e.pausing(2)
	e.clock.Advance(time.Hour)
	e.wantRunning(1)
	guest.isCut()
	sam.plays()
}

func TestExtendedWhileWatching(t *testing.T) {
	e := newWatchEnv(t)
	guest := e.start("/Videos/"+e.film+"/stream", at(home, e.guest))
	e.wantRunning(1)
	end := start.Add(time.Hour)
	for e.clock.Now().Before(end.Add(-3 * time.Second)) {
		if e.clock.Now().Add(watchPause).After(end.Add(-3 * time.Second)) {
			break
		}
		e.tick(1)
	}
	e.pausing(1)
	time.Sleep(20 * time.Millisecond)
	e.extend(end.Add(time.Hour)) // After the last usual question.
	before := e.callerChecks()
	e.clock.Advance(end.Add(-watchLead).Sub(e.clock.Now()))
	e.eventually("the guard asks before the end", func() bool { return e.callerChecks() > before })
	time.Sleep(20 * time.Millisecond)
	e.clock.Advance(watchLead + time.Second)
	time.Sleep(20 * time.Millisecond)
	if e.runningAnswers() != 1 {
		t.Fatal("an extended guest was cut")
	}
	guest.plays()
	e.extend(e.clock.Now().Add(-time.Second)) // Shortened.
	e.pausing(1)
	e.clock.Advance(watchPause)
	e.wantRunning(0)
	guest.isCut()
}

func TestJellyfinIsAwayForAWhile(t *testing.T) {
	e := newWatchEnv(t)
	sam := e.start("/Videos/"+e.film+"/stream", at(home, e.sam))
	e.wantRunning(1)
	away := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
	rounds := int(watchPatience / watchPause)
	e.answer(endless, away)
	for range rounds {
		e.tick(1)
		time.Sleep(5 * time.Millisecond)
	}
	if e.runningAnswers() != 1 {
		t.Fatal("cut too early")
	}
	e.answer(endless, nil) // It is back, and the patience starts again.
	e.tick(1)
	time.Sleep(20 * time.Millisecond)
	e.answer(endless, away)
	for range rounds {
		e.tick(1)
		time.Sleep(5 * time.Millisecond)
	}
	if e.runningAnswers() != 1 {
		t.Fatal("cut too early the second time")
	}
	sam.plays()
	e.tick(1)
	e.wantRunning(0)
	sam.isCut()
}

func TestOneQuestionForManyAnswers(t *testing.T) {
	e := newWatchEnv(t)
	for i := range 50 {
		h := at(home, e.sam)
		if i%2 == 0 {
			e.start("/Videos/"+e.film+"/stream", h)
		} else {
			e.start("/socket", upgrade(h))
		}
	}
	e.wantRunning(50)
	for range 3 {
		e.forget()
		e.tick(1)
		time.Sleep(20 * time.Millisecond)
		if n := e.callerChecks(); n != 1 {
			t.Errorf("%d questions", n)
		}
	}
}

// TestCutSparesTheNextRequest: a connection of the proxy in front is used for
// others afterwards.
func TestCutSparesTheNextRequest(t *testing.T) {
	e := newWatchEnv(t)
	var reached atomic.Int32
	e.answer(func(w http.ResponseWriter, _ *http.Request) { reached.Add(1); _, _ = io.WriteString(w, "media") }, nil)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	for i, token := range []core.Secret{e.guest, e.sam, e.sam} {
		_, _ = fmt.Fprintf(conn, "GET /Videos/%s/stream?ApiKey=%s HTTP/1.1\r\nHost: x\r\n\r\n", e.film, token.Reveal())
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		e.wantRunning(0)
		if i == 0 {
			e.fake.RemoveUser(e.guestID)
		}
		e.clock.Advance(watchPause)
	}
	if reached.Load() != 3 {
		t.Errorf("%d requests", reached.Load())
	}
}

func TestWebSocketNeedsAValidSignIn(t *testing.T) {
	e := newWatchEnv(t)
	e.clock.Advance(time.Hour)
	for path, want := range map[string]int{
		"/socket?ApiKey=0123": 401, "/socket?ApiKey=" + e.guest.Reveal(): 401, "/socket?ApiKey=0123&api_key=4567": 400, "/socket?x=%": 400,
	} {
		if got := e.raw("GET " + path + " HTTP/1.1\r\nHost: x\r\nConnection: Upgrade, close\r\nUpgrade: websocket\r\n\r\n"); len(got) == 0 || got[0] != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// TestUpgradeAvoidsNoCheck: with Upgrade, Jellyfin may open a WebSocket at any address.
func TestUpgradeAvoidsNoCheck(t *testing.T) {
	e := newWatchEnv(t)
	routes := []string{"/Items/" + e.film + "/PlaybackInfo", "/LiveStreams/Open", "/socket", "/System/Info/Public", "/web/", "/Items/" + e.film + "/Images/Primary"}
	e.answer(endless, nil)
	var players []*player
	for _, path := range routes {
		if status, _ := e.send("GET", path, upgrade(at(home, core.NewSecret("0123"))), ""); status != 401 {
			t.Errorf("%s with a made-up token: status %d", path, status)
		}
		for _, method := range []string{"POST", "HEAD", "OPTIONS"} {
			if status, _ := e.send(method, path, upgrade(at(home, e.guest)), ""); status != 400 {
				t.Errorf("%s %s: status %d", method, path, status)
			}
		}
		players = append(players, e.start(path, upgrade(at(home, e.guest))))
	}
	e.wantRunning(len(players))
	e.pausing(1)
	e.clock.Advance(time.Hour)
	e.sayingGoodbye(1)
	e.clock.Advance(farewell)
	for _, p := range players {
		p.isCut()
	}
	for _, path := range routes {
		if status, _ := e.send("GET", path, upgrade(at(home, e.guest)), ""); status != 401 {
			t.Errorf("%s of an expired guest: status %d", path, status)
		}
	}
}

// TestRaces mixes starting, leaving, signing out, extending and new sign-ins.
// Whoever is valid must never be cut, and everyone else must be.
func TestRaces(t *testing.T) {
	e := newWatchEnv(t)
	film := "/Videos/" + e.film + "/stream"
	stop := make(chan struct{})
	var ticking, wg sync.WaitGroup
	ticking.Go(func() {
		for end := start.Add(time.Hour); ; time.Sleep(2 * time.Millisecond) {
			select {
			case <-stop:
				return
			default:
				if e.clock.Now().After(end.Add(-30 * time.Minute)) {
					end = end.Add(time.Hour)
					e.extend(end)
				}
				e.clock.Advance(time.Second)
			}
		}
	})
	steady := []*player{e.start(film, at(home, e.sam)), e.start(film, at(home, e.guest)), e.start("/socket", upgrade(at(home, e.sam)))}
	var wrong atomic.Int32
	for range 8 {
		wg.Go(func() {
			for range 15 {
				token := e.fake.AddSession(e.guestID, "x").Token
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				req, _ := http.NewRequestWithContext(ctx, "GET", e.url+film, nil)
				req.Header = at(home, token)
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil {
					wrong.Add(1)
					cancel()
					continue
				}
				if resp.StatusCode != 200 {
					wrong.Add(1)
				}
				if rand.IntN(3) == 0 {
					cancel() // The client leaves by itself.
				} else {
					e.asFake("POST", "/Sessions/Logout", token)
					if _, _ = io.Copy(io.Discard, resp.Body); ctx.Err() != nil {
						wrong.Add(1)
					}
				}
				_ = resp.Body.Close()
				cancel()
			}
		})
	}
	wg.Wait()
	close(stop)
	ticking.Wait()
	if n := wrong.Load(); n != 0 {
		t.Errorf("%d went wrong", n)
	}
	for _, p := range steady {
		p.plays()
	}
	e.wantRunning(3)
}

// TestNothingIsLeft starts thousands of answers and grants.
func TestNothingIsLeft(t *testing.T) {
	e := newEnv(t, options{trusted: "127.0.0.1"})
	e.answer(e.titles, nil)
	film := "/Videos/" + e.film + "/stream"
	memory := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	var played atomic.Int32
	round := func(n int) {
		var wg sync.WaitGroup
		for w := range 8 {
			wg.Go(func() {
				for i := range n / 8 {
					from := netip.AddrFrom4([4]byte{198, 51, byte(w), byte(i)}).String()
					h := at(from, e.sam)
					for _, request := range []struct {
						path   string
						header http.Header
					}{{"/Items/" + e.film + "/PlaybackInfo", h}, {film, at(from, nobody)}} {
						// One user's grants push each other out, so a few come too late.
						if status, _ := e.send("GET", request.path, request.header, ""); status == 200 {
							played.Add(1)
						} else if status != 401 {
							t.Errorf("%s: status %d", request.path, status)
						}
					}
				}
			})
		}
		wg.Wait()
		e.forget()
		new(http.Client).CloseIdleConnections()
	}
	round(400)
	e.wantRunning(0)
	time.Sleep(50 * time.Millisecond)
	goroutines, heap := runtime.NumGoroutine(), memory()
	for range 5 {
		round(1000)
	}
	e.wantRunning(0)
	if n := played.Load(); n < 2*5400*9/10 {
		t.Errorf("only %d of %d were answered", n, 2*5400)
	}
	e.eventually("the goroutines end", func() bool { return runtime.NumGoroutine() <= goroutines+10 })
	if after := memory(); after > heap+6<<20 {
		t.Errorf("the heap grew from %d to %d KB", heap>>10, after>>10)
	}
	if n := e.guard.grants.total; n == 0 || n > maxGrantsEach {
		t.Errorf("%d grants", n)
	}
}

// TestManyAtOnce ends a thousand answers of one sign-in and none of another.
func TestManyAtOnce(t *testing.T) {
	e := newWatchEnv(t)
	quiet := func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}
	e.answer(quiet, nil)
	before := runtime.NumGoroutine()
	var players []*player
	for i := range 1000 {
		token := e.guest
		if i%10 == 0 {
			token = e.sam
		}
		players = append(players, e.start("/Videos/"+e.film+"/stream", at(home, token)))
	}
	e.wantRunning(1000)
	e.fake.RemoveUser(e.guestID)
	e.tick(2)
	e.wantRunning(100)
	for i, p := range players {
		if i%10 != 0 {
			p.isCut()
		}
		_ = p.conn.Close()
	}
	e.wantRunning(0)
	new(http.Client).CloseIdleConnections()
	e.eventually("the goroutines end", func() bool { return runtime.NumGoroutine() <= before+80 }) // Idle connections to the server.
}
