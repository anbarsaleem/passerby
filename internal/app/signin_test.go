package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

const (
	passwordPath = "/Users/AuthenticateByName"
	quickPath    = "/Users/AuthenticateWithQuickConnect"
	logoutPath   = "/Sessions/Logout"
	infoPath     = "/System/Info/Public"
	adminPath    = "/Auth/Providers"
)

// signInEnv is a fake server with an administrator, alex, and a guest, sam.
type signInEnv struct {
	t            *testing.T
	fake         *fakejellyfin.Server
	admin, guest string
	dir          string
	store        *config.Store
	clock        *fakeclock.Clock
}

func newSignInEnv(t *testing.T) *signInEnv {
	t.Helper()
	fake := fakejellyfin.New(t)
	dir := filepath.Join(t.TempDir(), "config")
	return &signInEnv{
		t: t, fake: fake, dir: dir, store: openStoreIn(t, dir),
		admin: fake.AddUser("alex", "pw", true), guest: fake.AddUser("sam", "pw", false),
		clock: fakeclock.New(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)),
	}
}

func (e *signInEnv) deps() SignInDeps {
	return SignInDeps{Store: e.store, Clock: e.clock, Version: "v1"}
}

func (e *signInEnv) add(name string) *SignInFlow {
	e.t.Helper()
	flow, err := BeginAdd(e.t.Context(), e.deps(), NewServer{Name: name, URL: e.fake.URL() + "/"})
	if err != nil {
		e.t.Fatal(err)
	}
	return flow
}

func (e *signInEnv) login(name string) *SignInFlow {
	e.t.Helper()
	flow, err := BeginLogin(e.t.Context(), e.deps(), name)
	if err != nil {
		e.t.Fatal(err)
	}
	return flow
}

// own counts the sessions that passerby itself opened on the server.
func (e *signInEnv) own() int {
	n := 0
	for _, s := range e.fake.Sessions() {
		if s.Client == "passerby" {
			n++
		}
	}
	return n
}

func (e *signInEnv) requests(path string) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

// becomeAnother swaps in a server with another ID behind the same address.
func (e *signInEnv) becomeAnother() {
	other := e.fake.Info()
	other.ID = "other"
	e.fake.SetInfo(other)
}

func (e *signInEnv) wantNothingSaved() {
	e.t.Helper()
	if n := e.own(); n != 0 {
		e.t.Errorf("%d tokens are still valid on the server", n)
	}
	e.wantNoServer()
}

func (e *signInEnv) wantNoServer() {
	e.t.Helper()
	if list := openStoreIn(e.t, e.dir).Servers(); len(list) != 0 {
		e.t.Errorf("saved: %+v", list)
	}
}

func (e *signInEnv) quickConnect(ctx context.Context, flow *SignInFlow, user string) (SignedIn, error) {
	e.t.Helper()
	pending, err := flow.StartQuickConnect(ctx)
	if err != nil {
		return SignedIn{}, err
	}
	e.fake.ApproveQuickConnect(pending.Code, user)
	wait := e.finish(ctx, flow, pending)
	if ctx.Err() == nil { // Otherwise it stops without waiting for a timer.
		e.clock.WaitForTimers(e.t, 1)
		e.clock.Advance(quickConnectPoll)
	}
	return wait()
}

func (e *signInEnv) finish(ctx context.Context, flow *SignInFlow, pending PendingQuickConnect) func() (SignedIn, error) {
	type result struct {
		in  SignedIn
		err error
	}
	done := make(chan result, 1)
	go func() {
		in, err := flow.FinishQuickConnect(ctx, pending)
		done <- result{in, err}
	}()
	return func() (SignedIn, error) {
		e.t.Helper()
		select {
		case r := <-done:
			return r.in, r.err
		case <-time.After(10 * time.Second):
			e.t.Fatal("the sign-in hangs")
			return SignedIn{}, nil
		}
	}
}

type signInMethod func(context.Context, *signInEnv, *SignInFlow, bool) (SignedIn, error)

var tokenMethods = map[string]signInMethod{
	"quick connect": func(ctx context.Context, e *signInEnv, flow *SignInFlow, admin bool) (SignedIn, error) {
		if admin {
			return e.quickConnect(ctx, flow, e.admin)
		}
		return e.quickConnect(ctx, flow, e.guest)
	},
	"password": func(ctx context.Context, _ *signInEnv, flow *SignInFlow, admin bool) (SignedIn, error) {
		name := "sam"
		if admin {
			name = "alex"
		}
		return flow.SignInWithPassword(ctx, name, core.NewSecret("pw"))
	},
}

func TestAnAdminIsSavedAndAnotherUserIsNot(t *testing.T) {
	for name, signIn := range tokenMethods {
		t.Run(name, func(t *testing.T) {
			e := newSignInEnv(t)
			if _, err := signIn(t.Context(), e, e.add("home"), false); !errors.Is(err, core.ErrNotAdmin) {
				t.Errorf("guest: %v", err)
			}
			e.wantNothingSaved()
			if e.requests(logoutPath) != 1 {
				t.Error("the guest's token was not signed out")
			}

			in, err := signIn(t.Context(), e, e.add("home"), true)
			if err != nil {
				t.Fatal(err)
			}
			if in.Identity.UserID != e.admin || in.OldAPIKey || in.OldTokenErr != nil {
				t.Errorf("got %+v", in)
			}
			conn, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1")
			if err != nil || conn.Server.UserName != "alex" {
				t.Fatalf("got %+v, %v", conn, err)
			}
			for _, s := range e.fake.Sessions() {
				if s.DeviceID != conn.Server.DeviceID {
					t.Error("another device ID was saved than the one that signed in")
				}
			}
		})
	}
}

func TestAPIKeySignIn(t *testing.T) {
	e := newSignInEnv(t)
	guest := e.fake.AddSession(e.guest, "tv").Token
	if _, err := e.add("home").UseAPIKey(t.Context(), guest); !errors.Is(err, core.ErrNotAdmin) {
		t.Errorf("a guest's token: %v", err)
	}
	if _, err := e.add("home").UseAPIKey(t.Context(), core.NewSecret("wrong")); !errors.Is(err, core.ErrUnauthorized) {
		t.Errorf("an unknown key: %v", err)
	}
	if _, err := e.add("home").UseAPIKey(t.Context(), core.Secret{}); err == nil {
		t.Error("an empty key was accepted")
	}
	e.wantNothingSaved()
	in, err := e.add("home").UseAPIKey(t.Context(), e.fake.AddAPIKey())
	if err != nil || !in.Identity.IsAPIKey {
		t.Fatalf("got %+v, %v", in, err)
	}
	if e.requests(logoutPath) != 0 {
		t.Error("an API key was signed out")
	}
	if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
		t.Error(err)
	}
}

func TestInspect(t *testing.T) {
	e := newSignInEnv(t)
	info := e.fake.Info()
	for version, tested := range map[string]bool{
		"12.4.0": true, "12.4": true, "12.40.1": false, "10.11.5": false, "": false,
	} {
		info.Version = version
		e.fake.SetInfo(info)
		found, err := Inspect(t.Context(), e.fake.URL()+"//", false, "v1")
		found.Info.Date = time.Time{} // Not part of info.
		if err != nil || found.Info != info || found.Tested != tested || found.URL != e.fake.URL() {
			t.Errorf("%q: got %+v, %v", version, found, err)
		}
	}
	info.StartupWizardCompleted = false
	e.fake.SetInfo(info)
	if _, err := Inspect(t.Context(), e.fake.URL(), false, "v1"); !errors.Is(err, ErrSetupUnfinished) {
		t.Errorf("unfinished setup: %v", err)
	}
	if _, err := Inspect(t.Context(), "http://192.0.2.1", true, "v1"); !errors.Is(err, core.ErrInsecureURL) {
		t.Errorf("plain HTTP: %v", err)
	}
	if _, err := Inspect(t.Context(), "https://alex:hunter2@jellyfin.example.com", false, "v1"); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("password in the address: %v", err)
	}
}

func TestBeginAddChecksBeforeContactingTheServer(t *testing.T) {
	e := newSignInEnv(t)
	save(t, e.store, "home", e.fake.URL(), "id", core.CredentialAPIKey, core.NewSecret("key"))
	for _, add := range []NewServer{
		{Name: "home", URL: e.fake.URL()},
		{Name: "bad name", URL: e.fake.URL()},
		{Name: "new", URL: "ftp://jellyfin.example.com"},
		{Name: "new", URL: e.fake.URL(), HealthURL: "nonsense"},
	} {
		_, err := BeginAdd(t.Context(), e.deps(), add)
		if err == nil || errors.Is(err, ErrServerExists) != (add.Name == "home") {
			t.Errorf("%+v: %v", add, err)
		}
	}
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

func TestAnotherServerNeverGetsACredential(t *testing.T) {
	e := newSignInEnv(t)
	password, key := e.add("a"), e.add("b")
	save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialAPIKey, e.fake.AddAPIKey())
	other := e.fake.Info()
	other.ID = "other"
	e.fake.SetInfo(other)

	_, err := password.SignInWithPassword(t.Context(), "alex", core.NewSecret("pw"))
	if !errors.Is(err, core.ErrServerMismatch) {
		t.Errorf("password: %v", err)
	}
	if _, err := key.UseAPIKey(t.Context(), core.NewSecret("key")); !errors.Is(err, core.ErrServerMismatch) {
		t.Errorf("API key: %v", err)
	}
	if _, err := BeginLogin(t.Context(), e.deps(), "home"); !errors.Is(err, core.ErrServerMismatch) {
		t.Errorf("login: %v", err)
	}
	if all := len(e.fake.Requests()); all != e.requests(infoPath) {
		t.Errorf("requests: %+v", e.fake.Requests())
	}
}

func TestAnAnswerFromAnotherServerIsRefused(t *testing.T) {
	for name, path := range map[string]string{"password": passwordPath, "quick connect": quickPath} {
		e := newSignInEnv(t)
		flow := e.add("home")
		e.fake.Before("POST", path, func() {
			other := e.fake.Info()
			other.ID = "other"
			e.fake.SetInfo(other)
		})
		if _, err := tokenMethods[name](t.Context(), e, flow, true); !errors.Is(err, core.ErrServerMismatch) {
			t.Errorf("%s: %v", name, err)
		}
		e.wantNothingSaved()
	}
}

func TestCancelAtEachStep(t *testing.T) {
	steps := map[string][][2]string{
		"password": {{"GET", infoPath}, {"POST", passwordPath}, {"GET", "/Users/Me"}, {"GET", adminPath}},
		"quick connect": {
			{"GET", "/QuickConnect/Enabled"}, {"POST", "/QuickConnect/Initiate"}, {"GET", "/QuickConnect/Connect"},
			{"POST", quickPath}, {"GET", "/Users/Me"}, {"GET", adminPath},
		},
	}
	for name, list := range steps {
		for _, step := range list {
			for _, again := range []bool{false, true} {
				e := newSignInEnv(t)
				old := e.fake.AddSession(e.admin, "old").Token
				var flow *SignInFlow
				if again {
					save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialUserToken, old)
					flow = e.login("home")
				} else {
					flow = e.add("home")
				}
				ctx, cancel := context.WithCancel(t.Context())
				e.fake.Before(step[0], step[1], cancel)
				_, err := tokenMethods[name](ctx, e, flow, true)
				if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStillSignedIn) {
					t.Errorf("%s, %s: %v", name, step[1], err)
				}
				cancel()
				if !again {
					e.wantNothingSaved()
					continue
				}
				if n := e.own(); n != 0 {
					t.Errorf("%s, %s: %d new tokens are still valid", name, step[1], n)
				}
				if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
					t.Errorf("%s, %s: the earlier sign-in is lost: %v", name, step[1], err)
				}
			}
		}
	}
}

func TestCancelledAPIKeyIsNotSaved(t *testing.T) {
	for _, path := range []string{infoPath, adminPath} {
		e := newSignInEnv(t)
		flow, key := e.add("home"), e.fake.AddAPIKey()
		ctx, cancel := context.WithCancel(t.Context())
		e.fake.Before("GET", path, cancel)
		if _, err := flow.UseAPIKey(ctx, key); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", path, err)
		}
		cancel()
		e.wantNothingSaved()
	}
}

func TestQuickConnectProblems(t *testing.T) {
	const poll = "/QuickConnect/Connect"
	cancelled, cancel := context.WithCancel(t.Context())
	defer cancel()
	tests := map[string]struct {
		ctx  context.Context
		act  func(*signInEnv)
		step time.Duration
		want error
	}{
		"expired on the server": {act: func(e *signInEnv) { e.fake.ExpireQuickConnect() }, step: quickConnectPoll, want: ErrQuickConnectExpired},
		"never approved":        {act: func(*signInEnv) {}, step: quickConnectLifetime, want: ErrQuickConnectExpired},
		"turned off meanwhile":  {act: func(e *signInEnv) { e.fake.SetQuickConnect(false) }, step: quickConnectPoll, want: ErrQuickConnectOff},
		"forbidden":             {act: func(e *signInEnv) { e.fake.Fail("GET", poll, http.StatusForbidden) }, step: quickConnectPoll, want: core.ErrForbidden},
		"cancelled":             {ctx: cancelled, act: func(*signInEnv) { cancel() }, want: context.Canceled},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			e := newSignInEnv(t)
			flow := e.add("home")
			pending, err := flow.StartQuickConnect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tc.ctx == nil {
				tc.ctx = t.Context()
			}
			wait := e.finish(tc.ctx, flow, pending)
			e.clock.WaitForTimers(t, 1)
			tc.act(e)
			e.clock.Advance(tc.step)
			if _, err := wait(); !errors.Is(err, tc.want) {
				t.Errorf("got %v", err)
			}
			if e.requests(quickPath) != 0 {
				t.Error("it tried to sign in")
			}
			e.wantNothingSaved()
		})
	}

	e := newSignInEnv(t)
	e.fake.SetQuickConnect(false)
	if _, err := e.add("home").StartQuickConnect(t.Context()); !errors.Is(err, ErrQuickConnectOff) {
		t.Errorf("turned off: %v", err)
	}
	if e.requests("/QuickConnect/Initiate") != 0 {
		t.Error("it asked for a code")
	}
}

func TestGivingUpOnAnApprovedCodeSignsOut(t *testing.T) {
	for name, logoutFails := range map[string]bool{"signed out": false, "sign-out fails": true} {
		t.Run(name, func(t *testing.T) {
			e := newSignInEnv(t)
			flow := e.add("home")
			pending, err := flow.StartQuickConnect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			wait := e.finish(ctx, flow, pending)
			e.clock.WaitForTimers(t, 1)
			e.fake.ApproveQuickConnect(pending.Code, e.admin)
			if logoutFails {
				e.fake.Fail("POST", logoutPath, http.StatusInternalServerError)
			}
			cancel() // Before the next poll.
			_, err = wait()
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStillSignedIn) != logoutFails {
				t.Errorf("got %v", err)
			}
			if !logoutFails {
				e.wantNothingSaved()
			}
		})
	}
}

// TestGivingUpSaysWhatMayBeLeft ends the wait by a cancel or by the time limit.
func TestGivingUpSaysWhatMayBeLeft(t *testing.T) {
	const poll = "/QuickConnect/Connect"
	unavailable := func(method, path string) func(*signInEnv) {
		return func(e *signInEnv) { e.fake.Fail(method, path, http.StatusServiceUnavailable) }
	}
	tests := map[string]struct {
		approved bool
		act      func(*signInEnv)
		want     error // What is said besides the reason, nil for nothing.
		late     error // The reason after the time limit, nil for any.
		silent   bool  // Without an OnCancel notice.
	}{
		"signed out":               {approved: true, late: ErrQuickConnectLate},
		"no server ID":             {approved: true, act: unavailable("GET", infoPath), want: ErrMayBeSignedIn, silent: true},
		"no poll":                  {approved: true, act: unavailable("GET", poll), want: ErrMayBeSignedIn, silent: true},
		"no exchange":              {approved: true, act: unavailable("POST", quickPath), want: ErrStillSignedIn, late: ErrQuickConnectLate},
		"no sign-out":              {approved: true, act: unavailable("POST", logoutPath), want: ErrStillSignedIn, late: ErrQuickConnectLate},
		"swapped after the poll":   {approved: true, act: func(e *signInEnv) { e.fake.Before("GET", poll, e.becomeAnother) }, want: ErrStillSignedIn, late: ErrQuickConnectLate, silent: true},
		"no poll, not approved":    {act: unavailable("GET", poll), want: ErrMayBeSignedIn, silent: true},
		"not approved":             {want: ErrCodeStillOpen, late: ErrQuickConnectExpired, silent: true},
		"expired on the server":    {act: func(e *signInEnv) { e.fake.ExpireQuickConnect() }, late: ErrQuickConnectExpired, silent: true},
		"Quick Connect turned off": {act: func(e *signInEnv) { e.fake.SetQuickConnect(false) }, late: ErrQuickConnectExpired, silent: true},
	}
	notes := []error{ErrStillSignedIn, ErrMayBeSignedIn, ErrCodeStillOpen}
	for name, tc := range tests {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, late %v", name, late), func(t *testing.T) {
				e := newSignInEnv(t)
				flow := e.add("home")
				var notices atomic.Int32
				flow.deps.OnCancel = func() { notices.Add(1) }
				pending, err := flow.StartQuickConnect(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				wait := e.finish(ctx, flow, pending)
				e.clock.WaitForTimers(t, 1)
				if tc.approved {
					e.fake.ApproveQuickConnect(pending.Code, e.admin)
				}
				if tc.act != nil {
					tc.act(e)
				}
				reason, want := context.Canceled, tc.want
				if late {
					reason = tc.late
					if errors.Is(want, ErrCodeStillOpen) {
						want = nil // Only said after a cancel.
					}
					e.clock.Advance(quickConnectLifetime)
				} else {
					cancel()
				}
				_, err = wait()
				if err == nil || reason != nil && !errors.Is(err, reason) {
					t.Errorf("got %v, want %v", err, reason)
				}
				for _, note := range notes {
					// ErrMayBeSignedIn counts as ErrStillSignedIn too.
					if expected := want != nil && errors.Is(want, note); errors.Is(err, note) != expected {
						t.Errorf("%v: says %q: %v", err, note, !expected)
					}
				}
				if want != nil && !strings.Contains(err.Error(), want.Error()) || strings.Contains(err.Error(), "canceled") && want != nil && !late {
					t.Errorf("the text is %q", err)
				}
				if tc.approved && strings.Contains(err.Error(), "before it was approved") {
					t.Errorf("wrong reason: %v", err)
				}
				if told := notices.Load() > 0; told != (!late && !tc.silent) {
					t.Errorf("OnCancel called: %v", told)
				}
				if want == nil {
					e.wantNothingSaved()
				}
			})
		}
	}
}

// TestCancelRightAfterTheApproval cancels in the last request of the wait.
func TestCancelRightAfterTheApproval(t *testing.T) {
	for _, fails := range []bool{false, true} {
		e := newSignInEnv(t)
		flow := e.add("home")
		pending, err := flow.StartQuickConnect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.fake.ApproveQuickConnect(pending.Code, e.admin)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// The wait saw the approval, so FinishQuickConnect goes on to exchange.
		if code, err := waitApproved(t, e, flow, pending); err != nil || code != codeApproved {
			t.Fatal(code, err)
		}
		cancel()
		if fails {
			e.fake.Fail("POST", quickPath, http.StatusNotFound)
		}
		_, err = flow.collect(ctx, pending)
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStillSignedIn) != fails {
			t.Errorf("exchange fails %v: %v", fails, err)
		}
		if !fails {
			e.wantNothingSaved()
		}
	}
}

func waitApproved(t *testing.T, e *signInEnv, flow *SignInFlow, pending PendingQuickConnect) (code codeState, err error) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, err = flow.waitForApproval(t.Context(), pending)
	}()
	e.clock.WaitForTimers(t, 1)
	e.clock.Advance(quickConnectPoll)
	<-done
	return code, err
}

func TestQuickConnectSurvivesAShortOutage(t *testing.T) {
	for _, path := range []string{infoPath, "/QuickConnect/Connect"} {
		testQuickConnectOutage(t, path)
	}
}

func testQuickConnectOutage(t *testing.T, path string) {
	t.Helper()
	for _, outage := range []int{maxPollFailures - 1, maxPollFailures} {
		e := newSignInEnv(t)
		flow := e.add("home")
		pending, err := flow.StartQuickConnect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.fake.ApproveQuickConnect(pending.Code, e.admin)
		for range outage {
			e.fake.Fail("GET", path, http.StatusServiceUnavailable)
		}
		wait := e.finish(t.Context(), flow, pending)
		for range maxPollFailures {
			e.clock.WaitForTimers(t, 1)
			e.clock.Advance(quickConnectPoll)
		}
		if _, err := wait(); errors.Is(err, core.ErrUnavailable) != (outage == maxPollFailures) {
			t.Errorf("%s, %d failures: %v", path, outage, err)
		}
	}
}

func TestPasswordRefused(t *testing.T) {
	e := newSignInEnv(t)
	_, err := e.add("home").SignInWithPassword(t.Context(), "alex", core.NewSecret("hunter2"))
	if !errors.Is(err, ErrWrongPassword) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
	e.wantNothingSaved()
}

func TestATokenThatMayBeLeftBehindIsReported(t *testing.T) {
	e := newSignInEnv(t)
	flow := e.add("home")
	e.fake.Fail("POST", logoutPath, http.StatusInternalServerError)
	_, err := flow.SignInWithPassword(t.Context(), "sam", core.NewSecret("pw"))
	if !errors.Is(err, ErrStillSignedIn) || !errors.Is(err, core.ErrNotAdmin) {
		t.Errorf("failed sign-out: %v", err)
	}

	e.fake.DropAnswer("POST", passwordPath)
	_, err = flow.SignInWithPassword(t.Context(), "alex", core.NewSecret("pw"))
	if !errors.Is(err, core.ErrOutcomeUnknown) {
		t.Errorf("lost answer: %v", err)
	}
}

func TestFailedSaveSignsOut(t *testing.T) {
	for name, signIn := range tokenMethods {
		e := newSignInEnv(t)
		old := e.fake.AddSession(e.admin, "old").Token
		save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialUserToken, old)
		path := filepath.Join(e.dir, "credentials.json")
		good, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, begin := range []func() *SignInFlow{
			func() *SignInFlow { return e.add("new") }, func() *SignInFlow { return e.login("home") },
		} {
			flow := begin()
			e.fake.Before("GET", adminPath, func() { _ = os.WriteFile(path, []byte("{"), 0o600) })
			if _, err := signIn(t.Context(), e, flow, true); err == nil {
				t.Errorf("%s: no error", name)
			}
			if n := e.own(); n != 0 {
				t.Errorf("%s: %d tokens are still valid", name, n)
			}
			if err := os.WriteFile(path, good, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
				t.Errorf("%s: the earlier sign-in is lost: %v", name, err)
			}
		}
	}
}

// fillCredentials leaves room for only a few more bytes in the credential file,
// so that a save fails after the settings have been written.
func fillCredentials(t *testing.T, path string) {
	t.Helper()
	const limit = 1<<20 - 2
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var content struct {
		Version     int                       `json:"version"`
		Credentials map[string]map[string]any `json:"credentials"`
	}
	if err := json.Unmarshal(data, &content); err != nil {
		t.Fatal(err)
	}
	var last map[string]any
	for i := range 270 { // More than fits, by less than one token.
		last = map[string]any{"url": "x", "server_id": "x", "kind": "api-key", "token": strings.Repeat("x", 3780)}
		content.Credentials[fmt.Sprintf("filler-%d", i)] = last
	}
	data, _ = json.MarshalIndent(content, "", "  ")
	excess := len(data) - limit
	if excess < 0 || excess >= 3780 {
		t.Fatalf("the filler is off by %d bytes", excess)
	}
	last["token"] = strings.Repeat("x", 3780-excess)
	data, _ = json.MarshalIndent(content, "", "  ")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAHalfFinishedSaveIsUndone(t *testing.T) {
	e := newSignInEnv(t)
	save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialAPIKey, e.fake.AddAPIKey())
	before, _ := e.store.Server("home")
	fillCredentials(t, filepath.Join(e.dir, "credentials.json"))

	for name, flow := range map[string]*SignInFlow{"add": e.add("new"), "login": e.login("home")} {
		_, err := flow.SignInWithPassword(t.Context(), "alex", core.NewSecret("pw"))
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s: %v", name, err)
		}
		if n := e.own(); n != 0 {
			t.Errorf("%s: %d tokens are still valid", name, n)
		}
	}
	if list := openStoreIn(t, e.dir).Servers(); len(list) != 1 || list[0] != before {
		t.Errorf("saved: %+v", list)
	}
	if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
		t.Errorf("the API key is lost: %v", err)
	}
}

func TestANameTakenMeanwhileIsKept(t *testing.T) {
	e := newSignInEnv(t)
	flow := e.add("home")
	save(t, openStoreIn(t, e.dir), "home", "https://jellyfin.example.com", "id", core.CredentialAPIKey, core.NewSecret("key"))
	if _, err := flow.SignInWithPassword(t.Context(), "alex", core.NewSecret("pw")); !errors.Is(err, ErrServerExists) {
		t.Errorf("got %v", err)
	}
	if n := e.own(); n != 0 {
		t.Errorf("%d tokens are still valid", n)
	}
	if server, _ := openStoreIn(t, e.dir).Server("home"); server.ServerID != "id" {
		t.Errorf("replaced by %+v", server)
	}
}

func TestLoginReplacesTheOldToken(t *testing.T) {
	for name, signIn := range tokenMethods {
		e := newSignInEnv(t)
		first, err := e.add("home").SignInWithPassword(t.Context(), "alex", core.NewSecret("pw"))
		if err != nil {
			t.Fatal(err)
		}
		_, old, _ := e.store.Load("home")
		in, err := signIn(t.Context(), e, e.login("home"), true)
		if err != nil || in.OldTokenErr != nil {
			t.Fatalf("%s: %+v, %v", name, in, err)
		}
		_, now, _ := e.store.Load("home")
		if now.Token.Equal(old.Token) || in.Server.DeviceID == first.Server.DeviceID || e.own() != 1 {
			t.Errorf("%s: the old token was not replaced and signed out", name)
		}
		if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		// If the old token cannot be signed out, the new one stays and it is said.
		e.fake.Fail("POST", logoutPath, http.StatusInternalServerError)
		if in, err = signIn(t.Context(), e, e.login("home"), true); err != nil || in.OldTokenErr == nil {
			t.Errorf("%s: %+v, %v", name, in, err)
		}
	}
}

func TestLoginOverAnAPIKeyOrNothing(t *testing.T) {
	e := newSignInEnv(t)
	key := e.fake.AddAPIKey()
	save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialAPIKey, key)
	if in, err := e.login("home").UseAPIKey(t.Context(), key); err != nil || in.OldAPIKey {
		t.Errorf("same key: %+v, %v", in, err)
	}
	if in, err := e.login("home").UseAPIKey(t.Context(), e.fake.AddAPIKey()); err != nil || !in.OldAPIKey {
		t.Errorf("other key: %+v, %v", in, err)
	}
	if e.requests(logoutPath) != 0 {
		t.Error("an API key was signed out")
	}
	if err := os.Remove(filepath.Join(e.dir, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	if in, err := e.login("home").UseAPIKey(t.Context(), key); err != nil || in.OldAPIKey {
		t.Errorf("no credential: %+v, %v", in, err)
	}
	if _, err := BeginLogin(t.Context(), e.deps(), "nobody"); !errors.Is(err, config.ErrUnknownServer) {
		t.Errorf("unknown server: %v", err)
	}
}

func TestRemoveServer(t *testing.T) {
	type outcome struct {
		kind    core.CredentialKind
		err     error
		logouts int
	}
	const token, apiKey = core.CredentialUserToken, core.CredentialAPIKey
	for name, tc := range map[string]struct {
		kind core.CredentialKind
		act  func(*signInEnv)
		url  string
		want outcome
	}{
		"up":      {kind: token, want: outcome{token, nil, 1}},
		"down":    {kind: token, url: "http://127.0.0.1:1", want: outcome{token, core.ErrUnavailable, 0}},
		"API key": {kind: apiKey, want: outcome{apiKey, nil, 0}},
		"another server": {kind: token, want: outcome{token, core.ErrServerMismatch, 0}, act: func(e *signInEnv) {
			other := e.fake.Info()
			other.ID = "other"
			e.fake.SetInfo(other)
		}},
		"already signed out": {kind: token, want: outcome{token, nil, 1}, act: func(e *signInEnv) { e.fake.RemoveUser(e.guest) }},
		"sign-out fails": {kind: token, want: outcome{token, core.ErrUnavailable, 1}, act: func(e *signInEnv) {
			e.fake.Fail("POST", logoutPath, http.StatusInternalServerError)
		}},
		"no credential": {kind: token, want: outcome{"", nil, 0}, act: func(e *signInEnv) {
			_ = os.Remove(filepath.Join(e.dir, "credentials.json"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSignInEnv(t)
			if tc.url == "" {
				tc.url = e.fake.URL()
			}
			secret := e.fake.AddAPIKey()
			if tc.kind == token { // Not an admin any more, which must not matter.
				secret = e.fake.AddSession(e.guest, "cli").Token
			}
			save(t, e.store, "home", tc.url, e.fake.Info().ID, tc.kind, secret)
			if tc.act != nil {
				tc.act(e)
			}
			got, err := RemoveServer(t.Context(), e.deps(), "home")
			if err != nil || got.Kind != tc.want.kind || !errors.Is(got.SignOutErr, tc.want.err) || !got.WasDefault {
				t.Errorf("got %+v, %v", got, err)
			}
			if n := e.requests(logoutPath); n != tc.want.logouts {
				t.Errorf("%d sign-outs", n)
			}
			if _, _, err := e.store.Load("home"); !errors.Is(err, config.ErrUnknownServer) {
				t.Errorf("still saved: %v", err)
			}
		})
	}
}

func TestCancelledRemoveKeepsTheServer(t *testing.T) {
	e := newSignInEnv(t)
	save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialUserToken, e.fake.AddSession(e.admin, "cli").Token)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.fake.Before("GET", infoPath, cancel)
	if _, err := RemoveServer(ctx, e.deps(), "home"); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
		t.Error(err)
	}
}

// endedContext has ended, but does not interrupt requests.
type endedContext struct{ context.Context }

func (endedContext) Err() error { return context.Canceled }

func TestNothingIsSavedOnceTheContextHasEnded(t *testing.T) {
	e := newSignInEnv(t)
	flow := e.add("home")
	key := core.Credential{Kind: core.CredentialAPIKey, Token: e.fake.AddAPIKey()}
	client, err := newClient(flow.server, key, "v1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := endedContext{context.WithoutCancel(t.Context())}
	if _, err := flow.verifyAndSave(ctx, client, key); !errors.Is(err, context.Canceled) || e.requests(adminPath) != 1 {
		t.Errorf("got %v", err)
	}
	e.wantNothingSaved()
}

func TestQuickConnectStopsWhenTheServerIsSwapped(t *testing.T) {
	const poll = "/QuickConnect/Connect"
	for name, polls := range map[string]int{"while waiting": 0, "after the approval": 1} {
		e := newSignInEnv(t)
		flow := e.add("home")
		pending, err := flow.StartQuickConnect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		e.fake.ApproveQuickConnect(pending.Code, e.admin)
		if polls == 0 {
			e.becomeAnother()
		} else {
			e.fake.Before("GET", poll, e.becomeAnother)
		}
		wait := e.finish(t.Context(), flow, pending)
		e.clock.WaitForTimers(t, 1)
		e.clock.Advance(quickConnectPoll)
		if _, err := wait(); !errors.Is(err, core.ErrServerMismatch) {
			t.Errorf("%s: %v", name, err)
		}
		if e.requests(poll) != polls || e.requests(quickPath) != 0 {
			t.Errorf("%s: the other server got the secret", name)
		}
		e.wantNoServer() // Only the right server could end the approved sign-in.
	}
}

func TestQuickConnectCodeMustLookLikeOne(t *testing.T) {
	for code, ok := range map[string]bool{
		"123456": true, "AB-12": true, "": false, "12345678901234567": false,
		"1\nPassword:": false, "Password: ": false, "12\u00e9": false,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var answer any = true
			switch r.URL.Path {
			case infoPath:
				answer = map[string]any{"Id": "id", "Version": "12.4.0", "StartupWizardCompleted": true}
			case "/QuickConnect/Initiate":
				answer = map[string]any{"Code": code, "Secret": "secret"}
			}
			_ = json.NewEncoder(w).Encode(answer)
		}))
		e := newSignInEnv(t)
		flow, err := BeginAdd(t.Context(), e.deps(), NewServer{Name: "home", URL: server.URL})
		if err != nil {
			t.Fatal(err)
		}
		pending, err := flow.StartQuickConnect(t.Context())
		if (err == nil) != ok || ok && pending.Code != code || err != nil && strings.Contains(err.Error(), "Password") {
			t.Errorf("%q: got %q, %v", code, pending.Code, err)
		}
		server.Close()
	}
}

func TestDisplayVersion(t *testing.T) {
	for version, want := range map[string]string{
		"12.4.0": "12.4.0", "12.5.0-rc1+build": "12.5.0-rc1+build", "": "unknown version",
		"1. Password:": "unknown version", "12.4\n": "unknown version", strings.Repeat("1", 33): "unknown version",
	} {
		if got := DisplayVersion(version); got != want {
			t.Errorf("%q: got %q", version, got)
		}
	}
}

func TestRemoveKeepsAnEntryThatChangedMeanwhile(t *testing.T) {
	e := newSignInEnv(t)
	save(t, e.store, "home", e.fake.URL(), e.fake.Info().ID, core.CredentialUserToken, e.fake.AddSession(e.admin, "old").Token)
	before, _ := e.store.Server("home")
	token := e.fake.AddSession(e.admin, "new").Token
	// Only the token differs, which is the hardest change to notice.
	e.fake.Before("POST", logoutPath, func() {
		_ = openStoreIn(t, e.dir).Save(before, core.Credential{Kind: core.CredentialUserToken, Token: token})
	})
	if _, err := RemoveServer(t.Context(), e.deps(), "home"); !errors.Is(err, ErrServerChanged) {
		t.Errorf("got %v", err)
	}
	if _, err := Connect(t.Context(), e.store, core.RealClock{}, "home", "v1"); err != nil {
		t.Errorf("the new sign-in is lost: %v", err)
	}
}

func TestCancelNoticeDoesNotDelayTheSignOut(t *testing.T) {
	e := newSignInEnv(t)
	flow := e.add("home")
	signedOut := make(chan struct{})
	flow.deps.OnCancel = func() { // Like a terminal that is stuck until then.
		select {
		case <-signedOut:
		case <-time.After(5 * time.Second):
			t.Error("the sign-out waits for the notice")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.fake.Before("GET", adminPath, cancel)
	e.fake.Before("POST", logoutPath, func() { close(signedOut) })
	if _, err := flow.SignInWithPassword(ctx, "alex", core.NewSecret("pw")); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	e.wantNothingSaved()
}

func TestInspectRefusesAnIDThatCouldPoseAsAPrompt(t *testing.T) {
	e := newSignInEnv(t)
	info := e.fake.Info()
	info.ID = "a" + strings.Repeat(" ", 60) + "Password (not shown):"
	e.fake.SetInfo(info)
	_, err := Inspect(t.Context(), e.fake.URL(), true, "v1")
	if !errors.Is(err, core.ErrUnavailable) || strings.Contains(err.Error(), "Password") {
		t.Errorf("got %v", err)
	}
}
