package guard

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
)

func TestLimiter(t *testing.T) {
	l := newLimiter(5, 2)
	var releases []func()
	take := func(from string, want bool) {
		t.Helper()
		addr, _ := netip.ParseAddr(from)
		release, ok := l.take(network(addr))
		if ok != want {
			t.Errorf("%q: %t", from, ok)
		}
		if ok {
			releases = append(releases, release)
		}
	}
	take("203.0.113.1", true)
	take("203.0.113.1", true)
	take("203.0.113.1", false)
	take("203.0.113.2", true)
	take("2001:db8::1", true)
	take("2001:db8::2:0:0:2", true)
	take("2001:db8:0:1::1", false) // Too many in all.
	releases[0]()
	take("2001:db8::3", false) // The same network as the other two.
	take("", true)             // An unknown address counts as well.
	for _, release := range releases[1:] {
		release()
	}
	if l.total != 0 || len(l.owners) != 0 {
		t.Errorf("%d and %v are left", l.total, l.owners)
	}
}

// TestFloodOfTokens: made-up tokens must neither pile up at Jellyfin nor stop
// others.
func TestFloodOfTokens(t *testing.T) {
	e := newEnv(t, options{trusted: "127.0.0.1"})
	from := func(token core.Secret, address string) http.Header {
		h := bearer(token)
		h.Set("X-Forwarded-For", address)
		return h
	}
	film := "/Videos/" + e.film + "/stream"
	if status, _ := e.send("GET", film, from(e.sam, "203.0.113.200"), ""); status != 200 {
		t.Fatalf("status %d", status)
	}
	e.forget()
	release := make(chan struct{})
	e.answer(nil, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusUnauthorized)
	})
	var wg sync.WaitGroup
	statuses := make(chan int, 1000)
	flood := func(address string, n int) {
		for i := range n {
			wg.Go(func() {
				status, _ := e.send("GET", film, from(core.NewSecret(fmt.Sprintf("%x%04x", address, i)), address), "")
				statuses <- status
			})
		}
	}
	refused := func(n int) {
		t.Helper()
		for range n {
			select {
			case status := <-statuses:
				if status != 503 {
					t.Errorf("status %d", status)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the guard waits instead of refusing")
			}
		}
	}
	flood("203.0.113.1", maxNewChecksEach+20)
	refused(20)
	for i := range maxNewChecks/maxNewChecksEach - 1 {
		flood(fmt.Sprintf("203.0.113.%d", i+2), maxNewChecksEach)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, checks := e.requests(); len(checks) == maxNewChecks {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("%d checks wait", len(checks))
		}
	}
	flood("203.0.113.100", 3)
	refused(3)
	if status, _ := e.send("GET", film, from(e.sam, "203.0.113.200"), ""); status != 200 {
		t.Errorf("someone who is known: status %d", status)
	}
	close(release)
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != 401 {
			t.Errorf("status %d", status)
		}
	}
	if _, checks := e.requests(); len(checks) != maxNewChecks {
		t.Errorf("%d checks", len(checks))
	}
	e.answer(nil, nil)
	if status, _ := e.send("GET", film, from(e.guest, "203.0.113.1"), ""); status != 200 {
		t.Errorf("after the flood: status %d", status)
	}
}

// TestFloodFromOneAddress: with a proxy that names nobody, all users share one
// address with whoever sends made-up tokens.
func TestFloodFromOneAddress(t *testing.T) {
	e := newEnv(t, options{})
	film := "/Videos/" + e.film + "/stream"
	e.want(200, "GET", film, e.sam)
	e.want(200, "GET", film, e.guest)
	e.clock.Advance(time.Minute) // Their answers are old, but not forgotten.
	release := make(chan struct{})
	hold := func(token string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.Header.Get("Authorization"), token) {
				<-release
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			e.toFake.ServeHTTP(w, r)
		}
	}
	e.answer(nil, hold("ff00"))
	var wg sync.WaitGroup
	for i := range 3 * maxNewChecksEach {
		wg.Go(func() { e.send("GET", film, bearer(core.NewSecret(fmt.Sprintf("ff00%d", i))), "") })
	}
	total := func(l *limiter) int {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.total
	}
	held := func(token string) int {
		_, checks := e.requests()
		return len(slices.DeleteFunc(checks, func(r *http.Request) bool { return !strings.Contains(r.Header.Get("Authorization"), token) }))
	}
	e.eventually("the places are taken", func() bool { return held("ff00") == maxNewChecksEach })
	e.want(503, "GET", film, core.NewSecret("ff01"))
	e.want(200, "GET", film, e.sam)
	e.want(200, "GET", film, e.guest)

	// A known user cannot take the places of the others either.
	e.answer(nil, hold(e.guest.Reveal()))
	e.clock.Advance(approvalAge - 1)
	for i := range 2 * maxKnownChecksEach {
		item := e.fake.AddItem(e.films, fmt.Sprint("Part ", i))
		wg.Go(func() { e.send("GET", "/Videos/"+item+"/stream", bearer(e.guest), "") })
	}
	e.eventually("the places of the user are taken", func() bool { return total(e.guard.places.proven) == maxKnownChecksEach })
	e.clock.Advance(approvalAge)
	e.want(200, "GET", film, e.sam)
	e.wantRunning(0) // A running answer would keep the sign-in known.
	e.clock.Advance(knownAge)
	e.want(503, "GET", film, e.sam) // Now it could be anyone.
	close(release)
	wg.Wait()
	e.answer(nil, nil)
	e.want(200, "GET", film, e.sam)
	if len(e.guard.places.known) > 2 {
		t.Errorf("%d tokens are known", len(e.guard.places.known))
	}
	if n := total(e.guard.places.unknown) + total(e.guard.places.proven); n != 0 {
		t.Errorf("%d places are still taken", n)
	}
}

func TestKnownTokens(t *testing.T) {
	e := newEnv(t, options{})
	p := e.guard.places
	for i := range cacheSize + 10 {
		p.learn(fmt.Sprint(i), caller{valid: true, id: "u"})
	}
	if len(p.known) != cacheSize {
		t.Errorf("%d tokens", len(p.known))
	}
	e.clock.Advance(knownAge)
	p.learn("last", caller{valid: true, id: "u"})
	if _, ok := p.userOf("last"); !ok || len(p.known) != 1 {
		t.Errorf("%d tokens after a while", len(p.known))
	}
	p.learn("last", caller{})
	if _, ok := p.userOf("last"); ok {
		t.Error("an ended sign-in is still known")
	}
}

// TestAsksAtTheSameTime: the user and the item, but only for a known sign-in.
func TestAsksAtTheSameTime(t *testing.T) {
	e := newEnv(t, options{})
	e.want(200, "GET", "/Videos/"+e.film+"/stream", e.sam)
	e.clock.Advance(approvalAge)
	both := make(chan struct{}, 2)
	e.answer(nil, func(w http.ResponseWriter, r *http.Request) {
		both <- struct{}{}
		for deadline := time.Now().Add(3 * time.Second); len(both) < 2; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("one waits for the other")
				break
			}
		}
		e.toFake.ServeHTTP(w, r)
	})
	e.want(200, "GET", "/Videos/"+e.film2+"/stream", e.sam)
	e.answer(nil, nil)
	e.forget()
	e.want(401, "GET", "/Videos/"+e.film+"/stream", core.NewSecret("0123"))
	time.Sleep(10 * time.Millisecond)
	if _, checks := e.requests(); len(checks) != 1 {
		t.Errorf("%d checks for a made-up token", len(checks))
	}
}

func TestPlaylistsAtOnce(t *testing.T) {
	e := newEnv(t, options{})
	held := make(chan struct{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		<-held // The body is still in memory while Jellyfin works on it.
		w.WriteHeader(204)
	}, nil)
	const body = `{"IsPublic":false}`
	head := "POST /Playlists HTTP/1.1\r\nHost: x\r\nAuthorization: " + bearer(e.guest).Get("Authorization") +
		"\r\nContent-Type: application/json\r\nConnection: close\r\nContent-Length: " + fmt.Sprint(len(body)) + "\r\n\r\n"
	var conns []net.Conn
	for i := range maxPlaylistsEach {
		conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(conn, head+body[:len(body)-i%2]) // Every second one is slow.
		conns = append(conns, conn)
	}
	running := func() int {
		e.guard.playlists.mu.Lock()
		defer e.guard.playlists.mu.Unlock()
		return e.guard.playlists.total
	}
	waitFor := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); running() != n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d are running, want %d", running(), n)
			}
		}
	}
	waitFor(maxPlaylistsEach)
	if status, _ := e.send("POST", "/Playlists", bearer(e.guest), body); status != 503 {
		t.Errorf("one more: status %d", status)
	}
	close(held)
	for i, conn := range conns {
		_, _ = io.WriteString(conn, body[len(body)-i%2:])
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil) //nolint:bodyclose // The connection is closed.
		if err != nil || resp.StatusCode != 204 {
			t.Errorf("%v, %v", resp, err)
		}
	}
	waitFor(0)
	if status, _ := e.send("POST", "/Playlists", bearer(e.guest), body); status != 204 {
		t.Errorf("afterwards: status %d", status)
	}
}

func TestExpiredGuest(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, nil)
	guarded := []struct{ method, path string }{
		{"GET", "/Videos/" + e.film + "/stream"}, {"HEAD", "/Audio/" + e.film2 + "/stream.mp3"}, {"GET", "/Videos/" + e.film + "/new"},
		{"GET", "/LiveTv/Channels"}, {"GET", "/Videos/new"}, {"GET", "/Users/" + e.guestID}, {"POST", "/Playlists"},
	}
	each := func(want int, token core.Secret) {
		t.Helper()
		for _, r := range guarded {
			e.want(want, r.method, r.path, token)
		}
	}
	e.clock.Advance(time.Hour - time.Second)
	each(204, e.guest)
	e.clock.Advance(time.Second) // Although Jellyfin still knows the user.
	each(401, e.guest)
	e.want(204, "GET", "/web/index.html", e.guest)
	e.forget()
	each(401, e.guest)
	if _, checks := e.requests(); len(checks) != 0 {
		t.Errorf("%d checks while the answer is known", len(checks))
	}
	e.clock.Advance(approvalAge)
	each(401, e.guest)
	_, checks := e.requests()
	if n := len(slices.DeleteFunc(checks, func(r *http.Request) bool { return r.URL.Path != "/Users/Me" })); n != 1 {
		t.Errorf("%d checks for one token", n)
	}

	set := func(edit func(p *core.Policy) error) {
		e.fake.EditPolicy(e.guestID, func(p *core.Policy) {
			if err := edit(p); err != nil {
				t.Error(err)
			}
		})
		e.clock.Advance(approvalAge)
	}
	set(func(p *core.Policy) error {
		return marker.Set(p, core.Marker{Expires: e.clock.Now().Add(time.Hour), Action: core.ActionDisable})
	})
	each(204, e.guest) // Extended.
	set(func(p *core.Policy) error {
		return p.SetList(core.FieldBlockedTags, []string{fmt.Sprintf("passerby.v1.exp=%d.oops", start.Unix())})
	})
	each(204, e.guest) // Nobody knows when a damaged marker ends,
	e.want(403, "GET", "/Users", e.guest)
	set(func(p *core.Policy) error {
		p.SetBool(core.FieldIsAdministrator, true)
		return p.SetList(core.FieldBlockedTags, []string{fmt.Sprintf("passerby.v1.exp=%d.act=delete.by=", start.Unix())})
	})
	each(204, e.guest) // and an admin is no temporary user.
}

func TestCostOfManyItems(t *testing.T) {
	e := newEnv(t, options{})
	const n = 10
	for i := range n {
		e.want(200, "GET", "/Videos/"+e.fake.AddItem(e.films, fmt.Sprint("Part ", i))+"/stream", e.guest)
	}
	if _, checks := e.requests(); len(checks) != n+1 {
		t.Errorf("%d checks for %d items", len(checks), n)
	}
}
