package fakejellyfin

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const maxBody = 1 << 20

// Server is a fake Jellyfin with no users, libraries or items. Its methods are
// safe for concurrent use.
type Server struct {
	t    testing.TB
	http *httptest.Server
	mux  *http.ServeMux
	stop chan struct{}

	mu           sync.Mutex
	info         core.ServerInfo
	now          func() time.Time
	users        []*user
	sessions     []*session
	apiKeys      map[string]bool
	libraries    []core.Library
	items        map[string]item
	quickConnect map[string]*quickConnect // By secret.
	quickOff     bool
	faults       []*fault
	log          []Request
}

type user struct {
	id, name, password      string
	policy                  core.Policy
	lastLogin, lastActivity time.Time
}

// session is a signed-in device. The token is empty if it belongs to an API key.
type session struct {
	id, token  string
	user       *user
	client     clientInfo
	last       time.Time
	nowPlaying *core.NowPlaying
}

type item struct {
	id, name, library string
	channel           bool
}

type quickConnect struct {
	code   string
	client clientInfo
	answer map[string]any // Nil until approved.
	added  time.Time
}

// New starts a server on loopback that stops when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{
		t:            t,
		mux:          http.NewServeMux(),
		stop:         make(chan struct{}),
		info:         core.ServerInfo{ID: newID(), Name: "Fake", Version: "12.4.0", StartupWizardCompleted: true},
		apiKeys:      make(map[string]bool),
		items:        make(map[string]item),
		quickConnect: make(map[string]*quickConnect),
	}
	s.routes()
	s.http = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		close(s.stop)
		s.http.Close()
		s.checkFaults()
	})
	return s
}

// URL is the address of the server, without a trailing slash.
func (s *Server) URL() string { return s.http.URL }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "cannot read the request", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	drop, handled := s.applyFaults(w, r, s.record(r, body))
	if handled {
		return
	}
	// Buffered, so that the lock is not held while a slow client reads.
	answer := httptest.NewRecorder()
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.mux.ServeHTTP(answer, r)
	}()
	if drop {
		panic(http.ErrAbortHandler) // Closes the connection without an answer.
	}
	for name, values := range answer.Header() {
		w.Header()[name] = values
	}
	w.Header()["Date"] = s.dateHeader()
	w.WriteHeader(answer.Code)
	_, _ = w.Write(answer.Body.Bytes())
}

type access int

const (
	public access = iota
	signedIn
	admin
)

// call is one request on its way through a handler.
type call struct {
	http.ResponseWriter
	r   *http.Request
	who caller
}

// route registers a handler. Handlers run with the lock held.
func (s *Server) route(pattern string, need access, h func(*call)) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c := &call{ResponseWriter: w, r: r}
		if r.Method == http.MethodHead && !strings.HasPrefix(r.URL.Path, "/Videos/") {
			c.fail(http.StatusMethodNotAllowed) // The mux would take it for a GET.
			return
		}
		if need != public {
			var ok bool
			if c.who, ok = s.authenticate(r); !ok {
				c.fail(http.StatusUnauthorized)
				return
			}
			if need == admin && !c.who.admin() {
				c.fail(http.StatusForbidden)
				return
			}
		}
		h(c)
	})
}

func (c *call) fail(status int) {
	http.Error(c, "Error processing request.", status)
}

func (c *call) done() { c.WriteHeader(http.StatusNoContent) }

func (c *call) json(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		c.fail(http.StatusInternalServerError)
		return
	}
	c.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = c.Write(data)
}

// read decodes the body, or answers with an error and returns false.
func (c *call) read(v any) bool {
	kind, _, err := mime.ParseMediaType(c.r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		c.fail(http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(c.r.Body).Decode(v); err != nil {
		c.fail(http.StatusBadRequest)
		return false
	}
	return true
}

// id returns the id in the path in the form the server uses itself.
func (c *call) id() string { return normalID(c.r.PathValue("id")) }

func normalID(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // Never fails.
	return hex.EncodeToString(b)
}
