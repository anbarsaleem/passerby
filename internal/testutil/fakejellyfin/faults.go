package fakejellyfin

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

const redacted = "[redacted]"

// Request is one request the server received, with secrets replaced by
// "[redacted]". The Authorization header is left out altogether.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	// Body is a JSON object, or empty if there was no body.
	Body string
}

// Requests returns everything received so far, including failed requests.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.log)
}

type fault struct {
	method, pattern string
	hook            func()
	delay           time.Duration
	status          int
	drop            bool
}

// The methods below act once, on the next request with this method whose path
// matches. A star stands for one path segment, as in "/Users/*/Policy". The test
// fails if no such request comes, because it then tested nothing.

// Fail answers with an error status and changes nothing.
func (s *Server) Fail(method, pattern string, status int) {
	s.t.Helper()
	if status < 400 || status > 599 {
		s.t.Fatalf("fakejellyfin: %d is not an error status", status)
	}
	s.addFault(fault{method: method, pattern: pattern, status: status})
}

// Delay holds the request back before it has any effect. If the client gives up
// in that time, nothing happens.
func (s *Server) Delay(method, pattern string, d time.Duration) {
	s.t.Helper()
	s.addFault(fault{method: method, pattern: pattern, delay: d})
}

// DropAnswer does what was asked, then closes the connection without an answer.
// Note that Go's HTTP client may silently send a GET again.
func (s *Server) DropAnswer(method, pattern string) {
	s.t.Helper()
	s.addFault(fault{method: method, pattern: pattern, drop: true})
}

// Before runs a function just before the request takes effect, to test races.
// It may use the server, but runs outside the test's goroutine: no t.Fatal.
func (s *Server) Before(method, pattern string, hook func()) {
	s.t.Helper()
	s.addFault(fault{method: method, pattern: pattern, hook: hook})
}

func (s *Server) addFault(f fault) {
	s.t.Helper()
	if _, err := path.Match(f.pattern, ""); err != nil || !strings.HasPrefix(f.pattern, "/") {
		s.t.Fatalf("fakejellyfin: bad path pattern %q", f.pattern)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = append(s.faults, &f)
}

func (s *Server) checkFaults() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.faults {
		s.t.Errorf("fakejellyfin: no request matched %s %s", f.method, f.pattern)
	}
}

// record logs a request and takes the faults meant for it: every hook and delay,
// and the first failure or drop.
func (s *Server) record(r *http.Request, body []byte) []*fault {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, Request{
		Method: r.Method, Path: redactPath(r.URL.Path), Query: redactQuery(r.URL.Query()), Body: redactBody(body),
	})
	var mine []*fault
	ends := false
	s.faults = slices.DeleteFunc(s.faults, func(f *fault) bool {
		match, _ := path.Match(f.pattern, r.URL.Path)
		isEnd := f.status != 0 || f.drop
		if !match || f.method != r.Method || isEnd && ends {
			return false
		}
		ends = ends || isEnd
		mine = append(mine, f)
		return true
	})
	return mine
}

// applyFaults reports whether to drop the answer, and whether the request has
// been dealt with already.
func (s *Server) applyFaults(w http.ResponseWriter, r *http.Request, faults []*fault) (drop, handled bool) {
	status := 0
	for _, f := range faults {
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-r.Context().Done():
				return false, true
			case <-s.stop:
				return false, true
			}
		}
		if f.hook != nil {
			f.hook()
		}
		status = max(status, f.status)
		drop = drop || f.drop
	}
	if status != 0 {
		http.Error(w, "failed by the test", status)
		return false, true
	}
	return drop, false
}

func secretName(name string) bool {
	switch strings.ToLower(name) {
	case "apikey", "api_key", "token", "accesstoken", "secret", "pw", "password", "currentpw", "newpw":
		return true
	}
	return false
}

// redactPath hides an API key that is being deleted.
func redactPath(p string) string {
	if keys := "/Auth/Keys/"; strings.HasPrefix(p, keys) {
		return keys + redacted
	}
	return p
}

func redactQuery(q url.Values) url.Values {
	for name := range q {
		if secretName(name) {
			q[name] = []string{redacted}
		}
	}
	return q
}

func redactBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return `{"error":"not a JSON object"}`
	}
	for name := range fields {
		if secretName(name) {
			fields[name] = json.RawMessage(`"` + redacted + `"`)
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return `{"error":"cannot encode"}`
	}
	return string(out)
}
