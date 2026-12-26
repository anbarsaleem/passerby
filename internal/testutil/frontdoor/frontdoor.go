// Package frontdoor stands in front of a fake server in tests. It can change the
// Date header, swap the server behind the address, or be down.
package frontdoor

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Door is one address. It is safe for concurrent use.
type Door struct {
	http  *httptest.Server
	clock core.Clock

	mu     sync.Mutex
	target string
	offset time.Duration
	date   *string
	calls  int
}

// New opens a door to target, whose Date header follows clock.
func New(t testing.TB, clock core.Clock, target string) *Door {
	t.Helper()
	d := &Door{clock: clock, target: target}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			target, err := url.Parse(r.In.Header.Get("X-Target"))
			if err != nil {
				t.Error(err)
				return
			}
			r.Out.Header.Del("X-Target")
			r.SetURL(target)
		},
		ModifyResponse: func(r *http.Response) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.date != nil {
				r.Header["Date"] = []string{*d.date}
			} else {
				r.Header.Set("Date", d.clock.Now().Add(d.offset).UTC().Format(http.TimeFormat))
			}
			return nil
		},
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	}
	d.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.calls++
		target := d.target
		d.mu.Unlock()
		if target == "" {
			panic(http.ErrAbortHandler)
		}
		r.Header.Set("X-Target", target)
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(d.http.Close)
	return d
}

// URL is the address, without a trailing slash.
func (d *Door) URL() string { return d.http.URL }

// SetTarget swaps the server behind the door. An empty address means down.
func (d *Door) SetTarget(address string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.target = address
}

// SetOffset makes the server's clock differ from the test's.
func (d *Door) SetOffset(offset time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.offset, d.date = offset, nil
}

// SetDate sends this text as the Date header.
func (d *Door) SetDate(text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.date = &text
}

// Calls returns the number of requests so far, also while down.
func (d *Door) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}
