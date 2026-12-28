// Package guard is an optional reverse proxy in front of Jellyfin. It requires a
// valid sign-in for media addresses, which Jellyfin serves to anyone who knows
// them, and closes a few other gaps for temporary users.
//
// It refuses a request when it cannot tell what it means or whether it is allowed.
package guard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
)

const (
	headerTimeout = 10 * time.Second
	idleTimeout   = 2 * time.Minute
	stopTimeout   = 5 * time.Second
	maxHeader     = 32 << 10
	loopHeader    = "X-Passerby-Guard"
)

// Options configures New.
type Options struct {
	// Server is Jellyfin's address, with its base URL if it has one.
	Server string
	// AllowInsecure permits plain HTTP to private addresses.
	AllowInsecure bool
	// Listen is the address that Run opens.
	Listen string
	// Trusted are the proxies whose word on the client's address is taken.
	Trusted []netip.Prefix
	// Grants says who may play without a token what they have started with one.
	Grants Grants
	Clock  core.Clock
	Log    *slog.Logger
}

// Guard is an http.Handler. It is safe for concurrent use.
type Guard struct {
	listen    string
	server    *url.URL // Without a path.
	base      []string // The segments of the base URL.
	basePath  string
	trusted   []netip.Prefix
	id        string // To notice requests that come back to us.
	transport *http.Transport
	proxy     *httputil.ReverseProxy
	log       *limitedLog
	clock     core.Clock

	callers   *cache[caller]
	items     *cache[item]
	places    *places // Shared by both caches.
	playlists *limiter
	learning  *limiter
	watcher   *watcher
	grants    *grants
	owners    *owners
	grantMode Grants
	own       []netip.Addr
	noGrant   noGrantLog
	untrusted sync.Once // For the warning about a proxy.
}

// New does not contact the server.
func New(opts Options) (*Guard, error) {
	server, transport, err := jellyfin.Transport(opts.Server, opts.AllowInsecure)
	if err != nil {
		return nil, err
	}
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true) // WebSocket needs it.
	transport.ForceAttemptHTTP2, transport.HTTP2 = false, nil
	transport.DisableCompression = true // The client's own wish goes through instead.
	transport.MaxIdleConnsPerHost = 64
	transport.ExpectContinueTimeout = time.Second

	basePath := strings.TrimRight(server.EscapedPath(), "/")
	base, ok := split(basePath)
	if !ok {
		return nil, errors.New("the path in the server's address is not usable")
	}
	for i := range base {
		if base[i], ok = plain(base[i]); !ok {
			return nil, errors.New("the path in the server's address is not usable")
		}
	}
	g := &Guard{
		listen:    opts.Listen,
		server:    &url.URL{Scheme: server.Scheme, Host: server.Host},
		base:      base,
		basePath:  basePath,
		trusted:   opts.Trusted,
		id:        rand.Text(),
		transport: transport,
		log:       newLimitedLog(opts.Log, opts.Clock),
		clock:     opts.Clock,
		callers:   newCache[caller](opts.Clock),
		items:     newCache[item](opts.Clock),
		places:    newPlaces(opts.Clock),
		playlists: newLimiter(maxPlaylistsAtOnce, maxPlaylistsEach),
		learning:  newLimiter(maxLearnAtOnce, maxLearnEach),
		grants:    newGrants(opts.Clock),
		owners:    newOwners(opts.Clock),
		grantMode: opts.Grants,
		own:       ownAddrs(),
	}
	g.watcher = newWatcher(g)
	g.proxy = &httputil.ReverseProxy{
		Rewrite:       g.rewrite,
		Transport:     transport,
		FlushInterval: -1,
		BufferPool:    &bufferPool{},
		ErrorLog:      log.New(io.Discard, "", 0), // It could contain addresses with a token.
		ErrorHandler:  g.serverFailed,

		ModifyResponse: g.learn,
	}
	return g, nil
}

// ServeHTTP answers a refused request itself and sends the others on.
func (g *Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if len(r.TransferEncoding) > 0 {
		// net/http lets chunks win over a Content-Length. A proxy in front may see it
		// differently, so nothing that follows on this connection is taken for a request.
		w.Header().Set("Connection", "close")
	}
	g.noticeProxy(r)
	p, no := g.check(w, r)
	if no != nil {
		g.refuse(w, r, no)
		return
	}
	// Otherwise net/http makes up these two when Jellyfin has not sent them.
	w.Header()["Content-Type"], w.Header()["Date"] = nil, nil
	ctx := context.WithValue(r.Context(), passKey{}, p)
	if p.c.valid {
		if p.grant != nil {
			defer g.grants.use(p.grant)()
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		p.run = &running{control: http.NewResponseController(w), cancel: cancel}
		defer g.watcher.add(p.who, p.c, p.run)()
	}
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (g *Guard) rewrite(p *httputil.ProxyRequest) {
	// Opaque and RawQuery keep every byte of what was checked.
	path, query, hasQuery := strings.Cut(p.In.RequestURI, "?")
	p.Out.URL = &url.URL{Scheme: g.server.Scheme, Host: g.server.Host, Opaque: path, RawQuery: query, ForceQuery: hasQuery}
	p.Out.Host = p.In.Host
	g.setForwarded(p.Out.Header, p.In)
	p.Out.Header.Set(loopHeader, g.id)
	if known, _ := p.In.Context().Value(passKey{}).(*pass); known != nil && known.lesson != nothing {
		p.Out.Header.Del("Accept-Encoding") // So that learn can read the answer.
	}
}

func (g *Guard) refuse(w http.ResponseWriter, r *http.Request, no *refusal) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler) // The client has gone, or the guard ends. This closes the connection.
	}
	g.log.refused(no)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "Refused: "+no.reason+".", no.status)
}

func (g *Guard) serverFailed(w http.ResponseWriter, r *http.Request, err error) {
	g.refuse(w, r, checkFailed("", err))
}

// Run opens the port and serves until ctx ends. Then it lets running requests
// finish for a short time.
func (g *Guard) Run(ctx context.Context) error {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", g.listen)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("the guard cannot start: %w", err)
	}
	g.log.log.Info("guarding the server", "address", listener.Addr().String())
	return g.serve(ctx, listener)
}

func (g *Guard) serve(ctx context.Context, listener net.Listener) error {
	// Requests must not end with ctx, but at the end of the grace period. This also
	// reaches WebSocket connections, which Shutdown does not know.
	requests, cut := context.WithCancel(context.WithoutCancel(ctx))
	defer cut()
	server := g.newServer(requests)
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	defer g.transport.CloseIdleConnections()
	select {
	case err := <-failed:
		return fmt.Errorf("the guard stopped: %w", err)
	case <-ctx.Done():
	}
	grace, cancel := context.WithTimeout(requests, stopTimeout)
	defer cancel()
	if server.Shutdown(grace) != nil {
		_ = server.Close()
	}
	return nil // Now the rest is cut.
}

// newServer has no limit for a whole request or answer: a film takes hours.
func (g *Guard) newServer(requests context.Context) *http.Server {
	server := &http.Server{
		Handler:           g,
		ReadHeaderTimeout: headerTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeader,
		ErrorLog:          log.New(io.Discard, "", 0),
		BaseContext:       func(net.Listener) context.Context { return requests },
		Protocols:         new(http.Protocols),

		DisableGeneralOptionsHandler: true,
	}
	server.Protocols.SetHTTP1(true)
	return server
}

type bufferPool struct{ pool sync.Pool }

func (p *bufferPool) Get() []byte {
	if b, ok := p.pool.Get().(*[]byte); ok {
		return *b
	}
	return make([]byte, 32<<10)
}

func (p *bufferPool) Put(b []byte) { p.pool.Put(&b) }
