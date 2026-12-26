package guard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
)

func TestCacheAge(t *testing.T) {
	e := newEnv(t, options{})
	film, hidden := "/Videos/"+e.film+"/stream", "/Videos/"+e.hidden+"/stream"
	checks := func(want int) {
		t.Helper()
		if _, got := e.requests(); len(got) != want {
			t.Errorf("%d checks, want %d", len(got), want)
		}
	}
	e.want(200, "GET", film, e.guest)
	e.want(200, "GET", film, e.guest)
	checks(2)                       // Who it is, and the item.
	e.want(200, "GET", film, e.sam) // Another token.
	checks(4)
	e.want(403, "GET", hidden, e.guest) // Another item.
	e.want(403, "GET", hidden, e.guest)
	checks(5)

	e.clock.Advance(refusalAge)
	e.want(200, "GET", film, e.guest)
	checks(5)
	e.want(403, "GET", hidden, e.guest)
	checks(6)

	e.fake.RemoveUser(e.guestID)
	e.want(200, "GET", film, e.guest) // For a few seconds.
	e.clock.Advance(approvalAge - refusalAge)
	e.want(401, "GET", film, e.guest)
	if refusalAge > approvalAge || approvalAge > 10*time.Second {
		t.Error("answers are kept for too long")
	}
}

type yes bool

func (y yes) approved() bool { return bool(y) }

func ask1(ctx context.Context, c *cache[yes], key cacheKey, ask func(context.Context) (yes, error)) (yes, error) {
	e, err := c.begin(ctx, key, time.Time{}, func() (func(), bool) { return func() {}, true }, ask)
	if err != nil {
		return false, err
	}
	return e.wait(ctx)
}

func TestCacheLimit(t *testing.T) {
	clock := fakeclock.New(start)
	c := newCache[yes](clock)
	get := func(i int) {
		if _, err := ask1(t.Context(), c, keyOf(fmt.Sprint(i)), func(context.Context) (yes, error) { return i%2 == 0, nil }); err != nil {
			t.Error(err)
		}
	}
	for i := range cacheSize + 500 {
		get(i)
	}
	if len(c.known) != cacheSize {
		t.Errorf("%d entries", len(c.known))
	}
	clock.Advance(refusalAge) // The odd ones expire.
	get(-1)
	if n := len(c.known); n > cacheSize*2/3 {
		t.Errorf("%d entries after some expired", n)
	}
	if keyOf("a", "bc") == keyOf("ab", "c") {
		t.Error("two questions share a key")
	}
}

func TestCacheAsksOnce(t *testing.T) {
	c := newCache[yes](core.RealClock{})
	var asked atomic.Int32
	release := make(chan struct{})
	ask := func(ctx context.Context) (yes, error) {
		asked.Add(1)
		<-release
		return true, ctx.Err()
	}
	gone, leave := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		_, err := ask1(gone, c, keyOf("k"), ask)
		first <- err
	}()
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	leave() // The others must still get their answer.
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the one who left: %v", err)
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if ok, err := ask1(t.Context(), c, keyOf("k"), ask); !ok.approved() || err != nil {
				t.Errorf("got %v, %v", ok, err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestCacheForgetsFailures(t *testing.T) {
	c := newCache[yes](core.RealClock{})
	broken := errors.New("broken")
	for want := 1; want <= 2; want++ {
		asked := 0
		_, err := ask1(t.Context(), c, keyOf("k"), func(context.Context) (yes, error) { asked++; return true, broken })
		if asked != 1 || !errors.Is(err, broken) {
			t.Errorf("round %d: asked %d times, %v", want, asked, err)
		}
	}
}

// TestCacheCountsFromTheQuestion: a user may lose access while the answer is on
// its way.
func TestCacheCountsFromTheQuestion(t *testing.T) {
	clock := fakeclock.New(start)
	c := newCache[yes](clock)
	asked := 0
	ask := func(context.Context) (yes, error) {
		asked++
		clock.Advance(approvalAge)
		return true, nil
	}
	for range 2 {
		if _, err := ask1(t.Context(), c, keyOf("k"), ask); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
}

func TestServerTrouble(t *testing.T) {
	e := newEnv(t, options{})
	paths := []string{"/Videos/" + e.film + "/stream", "/Users", "/LiveTv/LiveStreamFiles/x/stream.ts"}
	each := func(what string, wants ...int) {
		t.Helper()
		for _, path := range paths {
			got, _ := e.send("GET", path, bearer(e.sam), "")
			ok := false
			for _, want := range wants {
				ok = ok || got == want
			}
			if !ok {
				t.Errorf("%s, GET %s: status %d", what, path, got)
			}
		}
		if arrived, _ := e.requests(); len(arrived) != 0 {
			t.Errorf("%s: %d requests got through", what, len(arrived))
		}
	}
	for _, status := range []int{204, 206, 301, 302, 418, 429, 500, 502, 503} {
		e.answer(nil, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/System/Info/Public")
			w.WriteHeader(status)
		})
		each(fmt.Sprint("status ", status), 502)
	}
	for _, body := range []string{"", "<html>", "{}", `{"Id":""}`, `{"Id":"` + strings.Repeat("a", 32) + `"`, "null"} {
		e.answer(nil, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		each("answer "+body, 502)
	}
	e.answer(nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Id":"` + strings.Repeat("a", 32) + `"}`)) // Another item, and a user without a policy.
	})
	e.want(502, "GET", paths[0], e.sam)
	e.want(403, "GET", paths[1], e.sam)
	for _, policy := range []string{`{"IsAdministrator":false}`, `{"IsAdministrator":false,"BlockedTags":1}`, `{"BlockedTags":[]}`} {
		e.clock.Advance(approvalAge)
		e.answer(nil, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Id":"` + strings.Repeat("a", 32) + `","Policy":` + policy + `}`))
		})
		e.want(403, "GET", paths[1], e.sam) // It could be a guest's.
	}
	e.answer(nil, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	e.guard.callers, e.guard.items = newCache[caller](e.clock), newCache[item](e.clock)
	each("dropped", 502)
	// A question about an item may still be open, and a new request would share it.
	e.eventually("no failure is remembered", func() bool {
		e.guard.items.mu.Lock()
		defer e.guard.items.mu.Unlock()
		return len(e.guard.items.known) == 0
	})

	e.answer(nil, nil)
	e.want(200, "GET", paths[0], e.sam) // It recovers at once.
	e.forget()
	e.clock.Advance(approvalAge)
	e.front.Close()
	each("down", 502)
}

func TestServerSlow(t *testing.T) {
	e := newEnv(t, options{})
	e.answer(nil, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	began := time.Now()
	e.want(503, "GET", "/Videos/"+e.film+"/stream", e.sam)
	if took := time.Since(began); took > askTimeout+2*time.Second {
		t.Errorf("it took %v", took)
	}
	if arrived, _ := e.requests(); len(arrived) != 0 {
		t.Error("the request got through")
	}
}

func TestLoop(t *testing.T) {
	e := newEnv(t, options{})
	e.want(200, "GET", "/Videos/"+e.film+"/stream", e.guest)
	arrived, checks := e.requests()
	h := http.Header{loopHeader: arrived[0].Header[loopHeader]}
	if h[loopHeader] == nil || checks[0].Header.Get(loopHeader) != h[loopHeader][0] {
		t.Error("a request does not say that it comes from the guard")
	}
	if status, _ := e.send("GET", "/", h, ""); status != http.StatusLoopDetected {
		t.Errorf("status %d", status)
	}
}

func TestLog(t *testing.T) {
	e := newEnv(t, options{})
	path := "/Videos/" + e.film + "/stream?ApiKey=0123456789"
	for range 5 {
		e.want(401, "GET", path, core.Secret{})
	}
	e.want(401, "GET", "/Audio/"+e.film+"/stream", core.Secret{}) // Another kind.
	if n := strings.Count(e.log.String(), "\n"); n != 2 {
		t.Errorf("%d lines: %s", n, e.log)
	}
	e.clock.Advance(logPause)
	e.want(401, "GET", path, core.Secret{})
	text := e.log.String()
	if !strings.Contains(text, "not_logged_before=4") || !strings.Contains(text, "route=/Videos/{item}/stream") || strings.Contains(text, "0123456789") {
		t.Errorf("log: %s", text)
	}
}
