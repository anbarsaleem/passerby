package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
	"github.com/anbarsaleem/passerby/internal/marker"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

// front sits before the fake and breaks the request with the number at, counted
// from when it was armed. It also remembers the password.
type front struct {
	*httptest.Server
	mu       sync.Mutex
	count    int
	at       int
	mode     string
	cancel   context.CancelFunc
	password string
}

func newFront(t *testing.T, fake *fakejellyfin.Server) *front {
	target, err := url.Parse(fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	f := &front{}
	proxy := httputil.NewSingleHostReverseProxy(target)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		f.mu.Lock()
		if r.URL.Path == "/Users/New" {
			var in struct{ Password string }
			_ = json.Unmarshal(body, &in)
			f.password = in.Password
		}
		mode := ""
		if f.count == f.at {
			mode = f.mode
		}
		if f.mode == "swallows all" && f.at >= 0 && f.count >= f.at {
			mode = "swallowed"
		}
		f.count++
		cancel := f.cancel
		f.mu.Unlock()

		carryOut := func() { proxy.ServeHTTP(httptest.NewRecorder(), r.WithContext(context.WithoutCancel(r.Context()))) }
		switch mode {
		case "":
			proxy.ServeHTTP(w, r)
		case "refused":
			http.Error(w, "no", http.StatusBadRequest)
		case "broken":
			http.Error(w, "no", http.StatusBadGateway)
		case "lost":
			carryOut()
			panic(http.ErrAbortHandler)
		case "garbage":
			carryOut()
			_, _ = w.Write([]byte(`{"Id":7}`))
		case "swallowed": // Like a broken proxy: a good answer for a change that was not made.
			if r.Method == http.MethodGet {
				proxy.ServeHTTP(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "ctrl-c before":
			cancel()
			panic(http.ErrAbortHandler)
		case "ctrl-c after":
			carryOut()
			cancel()
			panic(http.ErrAbortHandler)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *front) arm(at int, mode string, cancel context.CancelFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count, f.at, f.mode, f.cancel = 0, at, mode, cancel
}

func (f *front) state() (count int, password string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count, f.password
}

func TestCreateFailsSafelyAtEveryStep(t *testing.T) {
	request := CreateRequest{Name: "sam", Limit: ttlOf("3d"), Libraries: []string{"Movies"}}
	setup := func(t *testing.T) (*env, *front, string) {
		fake := fakejellyfin.New(t)
		f := newFront(t, fake)
		e := newEnvAt(t, fake, f.URL)
		fake.AddLibrary("Movies", "movies")
		return e, f, fake.AddUser("family", "pw", false)
	}
	e, f, _ := setup(t)
	f.arm(-1, "", nil)
	if _, err := e.Create(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	steps, _ := f.state()
	if steps < 7 {
		t.Fatalf("only %d steps", steps)
	}
	for at := range steps {
		for _, mode := range []string{"refused", "broken", "lost", "garbage", "ctrl-c before", "ctrl-c after"} {
			e, f, family := setup(t)
			before := e.user(t, family)
			ctx, cancel := context.WithCancel(t.Context())
			f.arm(at, mode, cancel)
			var said []string
			e.OnProgress = func(text string) { said = append(said, text) }
			created, err := e.Create(ctx, request)
			cancel()
			_, password := f.state()
			u, exists := e.byName(t, "sam")
			switch {
			case err == nil && mode != "lost":
				t.Errorf("step %d, %s: no error", at, mode)
			case err == nil:
				// Go repeats a read whose answer was lost.
				limited, _ := u.Policy.Bool(core.FieldEnableAllFolders)
				if !exists || limited || created.Password.Reveal() != password || created.Guest.ID != u.ID {
					t.Errorf("step %d, %s: succeeded with %+v", at, mode, u)
				}
			default:
				if exists {
					t.Errorf("step %d, %s: the user is still there after %v", at, mode, err)
				}
				if !reflect.DeepEqual(created, Created{}) {
					t.Errorf("step %d, %s: a result came with the error", at, mode)
				}
				if password != "" && strings.Contains(err.Error()+strings.Join(said, " "), password) {
					t.Errorf("step %d, %s: the password leaked", at, mode)
				}
				if strings.HasPrefix(mode, "ctrl-c") && !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "not known") {
					t.Errorf("step %d, %s: %v", at, mode, err)
				}
			}
			if after := e.user(t, family); !reflect.DeepEqual(before, after) {
				t.Errorf("step %d, %s: another user was changed", at, mode)
			}
		}
	}
}

// byName asks the fake directly, whatever stands in front of it.
func (e *env) byName(t *testing.T, name string) (core.User, bool) {
	t.Helper()
	client, err := jellyfin.New(jellyfin.Options{
		BaseURL: e.fake.URL(), DeviceID: "check", Credential: core.Credential{Kind: core.CredentialAPIKey, Token: e.fake.AddAPIKey()},
	})
	if err != nil {
		t.Fatal(err)
	}
	users, err := client.ListUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Name == name {
			return u, true
		}
	}
	return core.User{}, false
}

func TestCreatedGuestCanOnlyWatch(t *testing.T) {
	e := newEnv(t)
	movies, shows := e.fake.AddLibrary("Movies", "movies"), e.fake.AddLibrary("Shows", "tvshows")
	film, episode := e.fake.AddItem(movies, "Film"), e.fake.AddItem(shows, "Episode")
	for name, limited := range map[string]bool{"sam": false, "kim": true} {
		req := CreateRequest{Name: name, Limit: ttlOf("3d")}
		if limited {
			req.Libraries = []string{"MOVIES", movies}
		}
		created, err := e.Create(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		u := e.user(t, created.Guest.ID)
		m, err := managed(u)
		if want := (core.Marker{Expires: start.Add(72 * time.Hour), Action: core.ActionDelete, CreatedBy: e.admin}); err != nil || m != want {
			t.Errorf("marker %+v, %v", m, err)
		}
		if !created.Guest.Expires.Equal(m.Expires) || created.Address != e.fake.URL() || len(created.Warnings) != 1 {
			t.Errorf("result: %+v", created)
		}
		signIn, err := e.client.SignInWithPassword(t.Context(), name, created.Password)
		if err != nil {
			t.Fatal(err)
		}
		other := http.StatusOK
		if limited {
			other = http.StatusNotFound
		}
		for _, c := range []struct {
			method, path string
			want         int
		}{
			{"GET", "/Items/" + film + "/File", http.StatusOK},
			{"GET", "/Items/" + episode + "/File", other},
			{"GET", "/Items/" + film + "/Download", http.StatusForbidden},
			{"GET", "/Auth/Providers", http.StatusForbidden},
			{"GET", "/Library/MediaFolders", http.StatusForbidden},
			{"POST", "/Users/New", http.StatusForbidden},
			{"POST", "/Users/" + u.ID + "/Policy", http.StatusForbidden},
			{"DELETE", "/Users/" + e.admin, http.StatusForbidden},
		} {
			r, err := http.NewRequestWithContext(t.Context(), c.method, e.fake.URL()+c.path, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", `MediaBrowser Token="`+signIn.Token.Reveal()+`"`)
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != c.want {
				t.Errorf("%s %s %s: %d, want %d", name, c.method, c.path, resp.StatusCode, c.want)
			}
		}
	}
}

func TestCreateChecksBeforeWriting(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser("Sam", "pw", false)
	e.fake.AddLibrary("Movies", "movies")
	a, b := e.fake.AddLibrary("Kids", "movies"), e.fake.AddLibrary("kids", "tvshows")
	ok := ttlOf("1h")
	for want, req := range map[string]CreateRequest{
		"is empty":                {Limit: ok},
		"no space at either end":  {Name: "x ", Limit: ok},
		"letters, digits":         {Name: "\x1b[31mx", Limit: ok},
		"and - '":                 {Name: "a\u3164b", Limit: ok}, // A letter, but invisible.
		"longer than":             {Name: strings.Repeat("x", 256), Limit: ok},
		"name is taken":           {Name: "sAM", Limit: ok},
		"time limit":              {Name: "x"},
		"either a duration":       {Name: "x", Limit: TimeLimit{TTL: "1h", Until: "2030-01-05"}},
		"maximum is 90d":          {Name: "x", Limit: ttlOf("91d")},
		"maximum is 2h":           {Name: "x", Limit: TimeLimit{TTL: "3h", Maximum: "2h"}},
		"not in the future":       {Name: "x", Limit: TimeLimit{Until: "2029-01-01"}},
		"unknown preset":          {Name: "x", Limit: ok, Preset: "admin"},
		"unknown permission":      {Name: "x", Limit: ok, Allow: []string{"admin"}},
		"max sessions":            {Name: "x", Limit: ok, MaxSessions: -1},
		"unknown action":          {Name: "x", Limit: ok, OnExpiry: "explode"},
		`the server has "Movies"`: {Name: "x", Limit: ok, Libraries: []string{"Movies", "Music"}},
		a + `), "kids" (ID ` + b:  {Name: "x", Limit: ok, Libraries: []string{"kids"}},
	} {
		created, err := e.Create(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), want) || !created.Password.IsEmpty() {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	req := CreateRequest{Name: "x", Limit: ok, Libraries: []string{b}, DryRun: true}
	dry, err := e.Create(t.Context(), req)
	if err != nil || !dry.DryRun || !dry.Password.IsEmpty() || dry.Guest.ID != "" || dry.Guest.Left != time.Hour {
		t.Errorf("dry run: %+v, %v", dry, err)
	}
	if n := e.writes(); n != 0 {
		t.Errorf("%d writes were sent", n)
	}
}

func TestHealthCheck(t *testing.T) {
	e := newEnv(t)
	status := http.StatusOK
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the credential was sent")
		}
		if status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		if r.URL.Path == "/elsewhere" {
			return
		}
		w.WriteHeader(status)
	}))
	defer health.Close()
	e.server.HealthURL = health.URL + "/healthz"
	req := CreateRequest{Name: "sam", Limit: ttlOf("1h"), DryRun: true}
	if c, err := e.Create(t.Context(), req); err != nil || len(c.Warnings) != 0 {
		t.Errorf("healthy: %+v, %v", c, err)
	}
	for _, status = range []int{http.StatusNoContent, http.StatusFound, http.StatusServiceUnavailable} {
		if _, err := e.Create(t.Context(), req); err == nil {
			t.Errorf("status %d was accepted", status)
		}
	}
	health.Close()
	if _, err := e.Create(t.Context(), req); err == nil {
		t.Error("a dead service was accepted")
	}
	req.SkipHealthCheck = true
	if c, err := e.Create(t.Context(), req); err != nil || len(c.Warnings) != 1 {
		t.Errorf("skipped: %+v, %v", c, err)
	}
}

func TestUnknownOutcomeNeverDeletesAnotherUser(t *testing.T) {
	req := CreateRequest{Name: "sam", Limit: ttlOf("1h")}

	// Another admin takes the name, so ours is never made and no answer comes.
	e := newEnv(t)
	var other string
	e.fake.Before("POST", "/Users/New", func() { other = e.fake.AddUser("Sam", "theirs", false) })
	e.fake.DropAnswer("POST", "/Users/New")
	_, err := e.Create(t.Context(), req)
	if err == nil || !strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), "dashboard") {
		t.Errorf("got %v", err)
	}
	e.user(t, other)
	signIns := 0
	for _, r := range e.fake.Requests() {
		if r.Path == "/Users/AuthenticateByName" {
			signIns++
		}
	}
	if signIns != 1 {
		t.Errorf("%d sign-ins could lock someone else's account", signIns)
	}

	// The server answers with a user who was there before.
	e = newEnv(t)
	family := e.fake.AddUser("family", "pw", false)
	before := e.user(t, family)
	e.client = wrongID{e.client, family}
	if _, err := e.Create(t.Context(), req); err == nil || !reflect.DeepEqual(before, e.user(t, family)) {
		t.Errorf("an existing user was touched: %v", err)
	}

	// An existing user is renamed to the name and accepts any password.
	e = newEnv(t)
	family = e.fake.AddUser("family", "pw", false)
	e.client = renamed{e.client, family}
	if _, err := e.Create(t.Context(), req); err == nil || !strings.Contains(err.Error(), family) {
		t.Errorf("got %v", err)
	}
	e.user(t, family)
}

type wrongID struct {
	core.Jellyfin
	id string
}

func (c wrongID) CreateUser(ctx context.Context, _ string, _ core.Secret) (core.User, error) {
	return c.GetUser(ctx, c.id)
}

// renamed is a server where the user id gets the new name during the request.
type renamed struct {
	core.Jellyfin
	id string
}

func (c renamed) CreateUser(context.Context, string, core.Secret) (core.User, error) {
	return core.User{}, core.ErrOutcomeUnknown
}

func (c renamed) ListUsers(ctx context.Context) ([]core.User, error) {
	users, err := c.Jellyfin.ListUsers(ctx)
	for i := range users {
		if _, waiting := ctx.Deadline(); waiting && users[i].ID == c.id {
			users[i].Name = "sam"
		}
	}
	return users, err
}

func (c renamed) SignInWithPassword(ctx context.Context, _ string, _ core.Secret) (core.SignIn, error) {
	u, err := c.GetUser(ctx, c.id)
	return core.SignIn{User: u}, err
}

func TestUndoFallsBackToDisabling(t *testing.T) {
	for _, disableWorks := range []bool{true, false} {
		e := newEnv(t)
		e.fake.Fail("POST", "/Users/*/Policy", http.StatusInternalServerError)
		for range undoTries {
			e.fake.Fail("DELETE", "/Users/*", http.StatusInternalServerError)
			if !disableWorks {
				e.fake.Fail("POST", "/Users/*/Policy", http.StatusInternalServerError)
			}
		}
		created, err := e.Create(t.Context(), CreateRequest{Name: "sam", Limit: ttlOf("1h")})
		left, ok := errors.AsType[*LeftoverError](err)
		if !ok || left.Disabled != disableWorks || !created.Password.IsEmpty() {
			t.Fatalf("got %v", err)
		}
		if disabled, _ := e.user(t, left.UserID).Policy.IsDisabled(); disabled != disableWorks {
			t.Errorf("disabled = %v", disabled)
		}
		for _, want := range []string{"sam", left.UserID, "dashboard"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q is missing in %v", want, err)
			}
		}
	}
}

// What the server stored differs from what was sent, although it said yes.
func TestCreateChecksWhatWasStored(t *testing.T) {
	for name, edit := range map[string]func(*core.Policy){
		"downloads":  setBool(core.FieldEnableContentDownloading, true),
		"admin":      setBool(core.FieldIsAdministrator, true),
		"no marker":  func(p *core.Policy) { _ = marker.Remove(p) },
		"later time": func(p *core.Policy) { mark(p, start.Add(48*time.Hour)) },
	} {
		e := newEnv(t)
		e.fake.Before("POST", "/Users/*/Policy", func() {
			e.fake.Before("GET", "/Users/*", func() {
				u, _ := e.byName(t, "sam")
				e.fake.EditPolicy(u.ID, edit)
			})
		})
		if _, err := e.Create(t.Context(), CreateRequest{Name: "sam", Limit: ttlOf("1h")}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, exists := e.byName(t, "sam"); exists {
			t.Errorf("%s: the user is still there", name)
		}
	}
}

func TestPassword(t *testing.T) {
	seen := make(map[rune]bool)
	for _, r := range passwordLetters {
		if seen[r] || strings.ContainsRune("ilo", r) || r < 'a' || r > 'z' {
			t.Errorf("bad letter %q", r)
		}
		seen[r] = true
	}
	if bits := math.Log2(float64(len(seen))) * passwordLength; bits < 95 {
		t.Errorf("only %.1f bits", bits)
	}
	used := make(map[string]bool)
	letters := make(map[rune]bool)
	for range 200 {
		p, err := newPassword()
		if err != nil || len(p.Reveal()) != passwordLength || used[p.Reveal()] {
			t.Fatalf("bad password: %v", err)
		}
		used[p.Reveal()] = true
		for _, r := range p.Reveal() {
			letters[r] = true
		}
	}
	if len(letters) != len(seen) {
		t.Errorf("only %d letters are used", len(letters))
	}
}

// quirky changes what single calls do.
type quirky struct {
	core.Jellyfin
	createErr error
	afterGet  func()
	// deletes is how many deletions to claim without doing them.
	deletes int
}

func (c *quirky) CreateUser(ctx context.Context, name string, password core.Secret) (core.User, error) {
	u, err := c.Jellyfin.CreateUser(ctx, name, password)
	return u, errors.Join(err, c.createErr)
}

func (c *quirky) GetUser(ctx context.Context, id string) (core.User, error) {
	u, err := c.Jellyfin.GetUser(ctx, id)
	if c.afterGet != nil {
		c.afterGet()
	}
	return u, err
}

func (c *quirky) DeleteUser(ctx context.Context, id string) error {
	if c.deletes--; c.deletes >= 0 {
		return nil
	}
	return c.Jellyfin.DeleteUser(ctx, id)
}

func TestCreateUndoesInEveryCase(t *testing.T) {
	for name, c := range map[string]*quirky{
		"user returned with an error":   {createErr: core.ErrPolicyField},
		"deletion claimed but not done": {createErr: core.ErrPolicyField, deletes: 1},
		"cancelled after the last read": {},
	} {
		e := newEnv(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c.Jellyfin = e.client
		if c.createErr == nil {
			c.afterGet = cancel
		}
		e.client = c
		created, err := e.Create(ctx, CreateRequest{Name: "sam", Limit: ttlOf("1h")})
		if err == nil || !created.Password.IsEmpty() {
			t.Errorf("%s: %v", name, err)
		}
		if _, exists := e.byName(t, "sam"); exists {
			t.Errorf("%s: the user is still there", name)
		}
	}
}

func TestCreateNamesTheAccountBeforeAnythingElse(t *testing.T) {
	e := newEnv(t)
	e.fake.Fail("POST", "/Users/*/Policy", http.StatusBadGateway)
	var id string
	var said []string
	e.OnProgress = func(text string) {
		if u, exists := e.byName(t, "sam"); exists {
			id = u.ID
			said = append(said, text)
		}
	}
	if _, err := e.Create(t.Context(), CreateRequest{Name: "sam", Limit: ttlOf("1h")}); err == nil {
		t.Fatal("no error")
	}
	if len(said) != 3 || !strings.HasPrefix(said[0], "Created user \"sam\" (ID "+id) ||
		!strings.Contains(said[2], id) || !strings.Contains(said[2], "Stopping now would leave it behind") {
		t.Errorf("progress: %q", said)
	}
}
