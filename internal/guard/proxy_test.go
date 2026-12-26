package guard

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// open sends a request as the guest and leaves the answer to the caller.
func (e *env) open(ctx context.Context, method, path string, header http.Header, body io.Reader) *http.Response {
	e.t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, e.url+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header = bearer(e.guest)
	for name, values := range header {
		req.Header[name] = values
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (e *env) stream() string { return "/Videos/" + e.film + "/stream?static=true" }

func TestRange(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"a"`)
		http.ServeContent(w, r, "film.mp4", start, strings.NewReader("0123456789"))
	}, nil)
	for _, x := range []struct {
		header http.Header
		status int
		body   string
		ranges string
	}{
		{http.Header{"Range": {"bytes=2-4"}}, 206, "234", "bytes 2-4/10"},
		{http.Header{"Range": {"bytes=7-"}, "If-Range": {`"a"`}}, 206, "789", "bytes 7-9/10"},
		{http.Header{"Range": {"bytes=7-"}, "If-Range": {`"b"`}}, 200, "0123456789", ""},
		{http.Header{"Range": {"bytes=20-"}}, 416, "invalid range: failed to overlap\n", "bytes */10"},
		{http.Header{"If-None-Match": {`"a"`}}, 304, "", ""},
	} {
		resp := e.open(t.Context(), "GET", e.stream(), x.header, nil) //nolint:bodyclose // open closes it.
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != x.status || string(body) != x.body || resp.Header.Get("Content-Range") != x.ranges {
			t.Errorf("%v: %d %q %q", x.header, resp.StatusCode, body, resp.Header.Get("Content-Range"))
		}
	}
}

// TestNothingIsAdded: headers that the server left out must not be made up.
func TestNothingIsAdded(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Date"], w.Header()["Content-Type"] = nil, nil
		w.Header()["X-Two"] = []string{"a", "b"}
		if r.Header["Accept-Encoding"] != nil || r.Header["User-Agent"] != nil {
			w.WriteHeader(500)
		}
		_, _ = io.WriteString(w, "<html>")
	}, nil)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: jellyfin.example.com\r\nConnection: close\r\n\r\n")
	answer, _ := io.ReadAll(conn)
	if want := "HTTP/1.1 200 OK\r\nContent-Length: 6\r\nX-Two: a\r\nX-Two: b\r\nConnection: close\r\n\r\n<html>"; string(answer) != want {
		t.Errorf("got %q", answer)
	}
	if arrived, _ := e.requests(); arrived[0].Host != "jellyfin.example.com" {
		t.Errorf("host %q", arrived[0].Host)
	}
}

// TestStreaming: each part must arrive before the next one is made, and leaving
// must end the request at the server.
func TestStreaming(t *testing.T) {
	e := newEnv(t, options{})
	next, ended := make(chan struct{}), make(chan struct{})
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000") // Without one, the proxy flushes by itself.
		for {
			_, _ = io.WriteString(w, "part")
			_ = http.NewResponseController(w).Flush()
			select {
			case <-next:
			case <-r.Context().Done():
				close(ended)
				return
			}
		}
	}, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	resp := e.open(ctx, "GET", e.stream(), nil, nil) //nolint:bodyclose // open closes it.
	for range 3 {
		if _, err := io.ReadFull(resp.Body, make([]byte, 4)); err != nil {
			t.Fatal(err)
		}
		next <- struct{}{}
	}
	leave()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the server goes on after the client has left")
	}
}

func TestUploadIsNotCollected(t *testing.T) {
	e := newEnv(t, options{})
	seen := make(chan string)
	e.answer(func(_ http.ResponseWriter, r *http.Request) {
		b := make([]byte, 5)
		for {
			if _, err := io.ReadFull(r.Body, b); err != nil {
				return
			}
			seen <- string(b)
		}
	}, nil)
	body, client := io.Pipe()
	go func() {
		for _, part := range []string{"first", "after"} {
			_, _ = io.WriteString(client, part)
			if got := <-seen; got != part { // The rest is only sent once this has arrived.
				t.Errorf("got %q", got)
			}
		}
		_ = client.Close()
	}()
	if resp := e.open(t.Context(), "POST", "/ClientLog/Document", nil, body); resp.StatusCode != 200 { //nolint:bodyclose // open closes it.
		t.Errorf("status %d", resp.StatusCode)
	}
}

func TestWebSocket(t *testing.T) {
	e := newEnv(t, options{})
	closed := make(chan struct{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nhello")
		_ = rw.Flush()
		_, _ = io.Copy(conn, rw) // Echo.
		_ = conn.Close()
		close(closed)
	}, nil)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprintf(conn, "GET /socket?ApiKey=%s&deviceId=x HTTP/1.1\r\nHost: x\r\nConnection: keep-alive, Upgrade\r\nUpgrade: WebSocket\r\nSec-WebSocket-Key: x\r\n\r\n", e.guest.Reveal())
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil) //nolint:bodyclose // It has none.
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("%v, %v", resp, err)
	}
	got := make([]byte, 9)
	_, _ = io.WriteString(conn, "ping")
	if _, err := io.ReadFull(r, got); err != nil || string(got) != "helloping" {
		t.Errorf("got %q, %v", got, err)
	}
	_ = conn.Close()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the connection to the server stays open")
	}

	// An Upgrade does not open media.
	got2 := e.raw("GET /Videos/" + e.film + "/stream HTTP/1.1\r\nHost: x\r\nConnection: Upgrade, close\r\nUpgrade: websocket\r\n\r\n")
	if len(got2) != 1 || got2[0] != 401 {
		t.Errorf("media with an Upgrade: %d", got2)
	}
}

func TestLargeAnswerNeedsLittleMemory(t *testing.T) {
	const size = 200 << 20
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(size))
		block := make([]byte, 64<<10)
		for range size / len(block) {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
	}, nil)
	resp := e.open(t.Context(), "GET", e.stream(), nil, nil) //nolint:bodyclose // open closes it.
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before, most, total := heap(), uint64(0), int64(0)
	for {
		n, err := io.CopyN(io.Discard, resp.Body, size/10)
		total += n
		most = max(most, heap())
		if err != nil {
			break
		}
	}
	if total != size {
		t.Errorf("%d bytes arrived", total)
	}
	if most > before+8<<20 {
		t.Errorf("the heap grew from %d to %d MB", before>>20, most>>20)
	}
}

func TestHeaderLimits(t *testing.T) {
	e := newEnv(t, options{})
	if got := e.raw("GET / HTTP/1.1\r\nHost: x\r\nX: " + strings.Repeat("a", 2*maxHeader) + "\r\n\r\n"); len(got) != 1 || got[0] != 431 {
		t.Errorf("a huge header: %d", got)
	}
	server := e.guard.newServer(t.Context())
	if server.ReadHeaderTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Error("slow headers are not limited")
	}
	if server.ReadTimeout != 0 || server.WriteTimeout != 0 || e.guard.transport.ResponseHeaderTimeout != 0 {
		t.Error("long playback is limited")
	}
}

// runGuard starts Run on a free port.
func (e *env) runGuard() (address string, stop func(), done chan error) {
	e.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	address = listener.Addr().String()
	_ = listener.Close()
	g, err := New(Options{Server: e.front.URL, Listen: address, Clock: core.RealClock{}, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	e.t.Cleanup(stop)
	done = make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if conn, err := net.Dial("tcp", address); err == nil {
			_ = conn.Close()
			return address, stop, done
		}
		if time.Now().After(deadline) {
			e.t.Fatal("the guard does not start")
		}
	}
}

func TestRunLetsRequestsFinish(t *testing.T) {
	e := newEnv(t, options{})
	begun, finish := make(chan struct{}), make(chan struct{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		close(begun)
		<-finish
		_, _ = io.WriteString(w, "done")
	}, nil)
	address, stop, done := e.runGuard()
	e.url = "http://" + address
	got := make(chan string, 1)
	go func() {
		_, body := e.send("GET", "/", nil, "")
		got <- body
	}()
	<-begun
	stop()
	select {
	case err := <-done:
		t.Fatalf("Run did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(finish)
	if body := <-got; body != "done" {
		t.Errorf("got %q", body)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestRunCutsEndlessRequests(t *testing.T) {
	e := newEnv(t, options{})
	ended := make(chan struct{})
	e.answer(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		close(ended)
	}, nil)
	address, stop, done := e.runGuard()
	e.url = "http://" + address
	resp := e.open(t.Context(), "GET", "/", nil, nil) //nolint:bodyclose // open closes it.
	began := time.Now()
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took < stopTimeout/2 || took > stopTimeout+2*time.Second {
		t.Errorf("Run took %v", took)
	}
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the client takes the answer for complete")
	}
	<-ended
}

// TestRunEndsWebSockets: Shutdown does not know them.
func TestRunEndsWebSockets(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nhello")
		_ = rw.Flush()
		_, _ = io.Copy(io.Discard, conn)
		_ = conn.Close()
	}, nil)
	address, stop, done := e.runGuard()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(stopTimeout + 5*time.Second))
	_, _ = io.WriteString(conn, "GET /socket HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	r := bufio.NewReader(conn)
	if _, err := r.ReadString('o'); err != nil { // Of hello or Protocols: it is open.
		t.Fatal(err)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Errorf("the connection stays open: %v", err)
	}
}

func TestRunNeedsItsPort(t *testing.T) {
	e := newEnv(t, options{})
	address, _, _ := e.runGuard()
	g, err := New(Options{Server: e.front.URL, Listen: address, Clock: core.RealClock{}, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "the guard cannot start") {
		t.Errorf("Run returned %v", err)
	}
}

func TestNewChecksTheAddress(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://jellyfin.example.com/jellyfin/": true, "http://192.168.0.2:8096": false, "http://jellyfin.example.com": false,
		"https://x/a%2fb": false, "ftp://x": false, "": false,
	} {
		_, err := New(Options{Server: address, Clock: core.RealClock{}, Log: slog.New(slog.DiscardHandler)})
		if (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// BenchmarkGuard shows what the guard adds to a request.
func BenchmarkGuard(b *testing.B) {
	e := newEnv(b, options{})
	e.answer(func(http.ResponseWriter, *http.Request) {}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Id":"`+e.film+`","Type":"Movie"}`)
	})
	for name, path := range map[string]string{"direct": "", "open": "/web/index.html", "cached": e.stream(), "checked": e.stream()} {
		b.Run(name, func(b *testing.B) {
			address := e.url + path
			if path == "" {
				address = e.front.URL + e.stream()
			}
			for b.Loop() {
				if name == "checked" {
					e.clock.Advance(approvalAge)
				}
				req, err := http.NewRequest("GET", address, nil)
				if err != nil {
					b.Fatal(err)
				}
				req.Header = bearer(e.guest)
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil || resp.StatusCode != 200 {
					b.Fatal(resp, err)
				}
				_ = resp.Body.Close()
			}
		})
	}
}
