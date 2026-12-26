package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

func newPipe(t *testing.T) (*io.PipeReader, io.Writer) {
	t.Helper()
	in, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	return in, io.Discard
}

// script answers the questions in turn.
type script struct {
	mu      sync.Mutex
	answers []string
	asked   []string
	before  func(label string) // Called for each question.
}

func (s *script) Line(ctx context.Context, label string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, label)
	if s.before != nil {
		s.before(label)
	}
	if len(s.answers) == 0 {
		return "", ErrNoMoreInput
	}
	next := s.answers[0]
	s.answers = s.answers[1:]
	return next, ctx.Err()
}

func (s *script) Fresh(ctx context.Context, label string) (string, error) { return s.Line(ctx, label) }

func (s *script) Secret(ctx context.Context, label string) (core.Secret, error) {
	line, err := s.Line(ctx, label)
	return core.NewSecret(line), err
}

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
	// seen is told everything that is written.
	seen func(string)
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.seen != nil {
		o.seen(string(p))
	}
	return o.b.Write(p)
}

func TestPlainInterface(t *testing.T) {
	d := newDriver(t)
	d.addGuest("sam", time.Hour, core.ActionDelete)
	d.addGuest("late", -time.Minute, core.ActionDelete)
	ask := &script{answers: []string{
		"jellyfin.example.com", "", "", // No scheme.
		d.fake.URL(), "", "",
		"2", "alex", "wrong horse",
		"9", "2", "alex", "correct horse",
		"d", "2", "n", "b", "h", "zzz", "s", "b", "q",
	}}
	out := &output{}
	if err := RunPlain(t.Context(), Options{Store: d.store, Clock: d.clock, Version: "v1", Out: out}, ask); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(out.b.String()), " ")
	for _, want := range []string{
		"Welcome!", "Problem: The address must start with", "The user name or the password is wrong", "Done. You are signed in",
		"1. late. Status: OVERDUE. Time left: expired.", "2. sam. Status: active. Time left: 1h.", "2030-01-02 16:04 CET (UTC+01:00)",
		"New temporary user.", "That is not one of the choices", "Background service: not set up",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out.b.String(), "\x1b") || strings.Contains(text, "horse") {
		t.Errorf("escape sequences or a password in the output:\n%s", out.b.String())
	}
	if len(ask.answers) != 0 {
		t.Errorf("unused answers: %q", ask.answers)
	}
}

func TestPlainQuickConnect(t *testing.T) {
	d := newDriver(t)
	code := regexp.MustCompile(`code is (\d{6})`)
	out := &output{seen: func(text string) {
		if m := code.FindStringSubmatch(text); m != nil {
			d.fake.ApproveQuickConnect(m[1], d.admin)
			go func() {
				d.clock.WaitForTimers(t, 1)
				d.clock.Advance(2 * time.Second)
			}()
		}
	}}
	ask := &script{answers: []string{d.fake.URL(), "attic", "", "1"}}
	if err := RunPlain(t.Context(), Options{Store: d.store, Clock: d.clock, Version: "v1", Out: out}, ask); err != nil {
		t.Fatal(err)
	}
	if _, err := d.store.Server("attic"); err != nil {
		t.Error(err)
	}
}

func TestSavedScreensHoldNoSecrets(t *testing.T) {
	files, err := os.ReadDir("testdata")
	if err != nil || len(files) == 0 {
		t.Fatal("no saved screens", err)
	}
	for _, f := range files {
		data, err := os.ReadFile("testdata/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "horse") || strings.Contains(string(data), "\x1b") {
			t.Errorf("%s holds a password or an escape sequence", f.Name())
		}
	}
}

func (d *driver) plain(ctx context.Context, answers ...string) (text string, err error) {
	d.t.Helper()
	ask, out := &script{answers: answers}, &output{}
	err = RunPlain(ctx, Options{Store: d.store, Clock: d.clock, Version: "v1", Out: out}, ask)
	if len(ask.answers) != 0 {
		d.t.Errorf("unused answers: %q\n%s", ask.answers, out.b.String())
	}
	return strings.Join(strings.Fields(out.b.String()+strings.Join(ask.asked, " ")), " "), err
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

func TestPlainUsers(t *testing.T) {
	d := newDriver(t)
	d.fake.AddLibrary("Movies", "movies")
	shows := d.fake.AddLibrary("Shows", "tvshows")
	d.fake.AddUser("kim", "pw", false)
	d.save("home")
	text, err := d.plain(t.Context(), "n", "a/b", "kim", "sam",
		"5", "3 days", "5", "2030-01-05 18:00", // The end.
		"2",                // Disable.
		"2", "7", "", "2 ", // Libraries.
		"2", "8", "3", "1", // Permissions.
		"no", "b", "2", "2", "1", "yes",
		"q")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "This gives more than watching", "The name is taken by", `Invalid duration "3 days"`,
		"Ends: 2030-01-05 18:00 CET (UTC+01:00)", "Type at least one number from 1 to 2", "only 1 of 2: Shows", "in 3d 2h, then disabled",
		"be signed in on 3 devices", "Warning: no health address", "No user was created.", "Done. The password is shown only now.",
		"The libraries that the guest can see: - Shows Name", "Guests outside this network probably cannot use this address.")
	contains(t, text[strings.Index(text, "Done."):], "Warning: no health address")
	u, ok := d.user("sam")
	if !ok {
		t.Fatal("no user")
	}
	libraries, _ := u.Policy.List(core.FieldEnabledFolders)
	downloads, _ := u.Policy.Bool(core.FieldEnableContentDownloading)
	if len(libraries) != 1 || libraries[0] != shows || !downloads {
		t.Errorf("libraries %v, downloads %v", libraries, downloads)
	}
	password := regexp.MustCompile(`Password: (\w+)`).FindStringSubmatch(text)
	if password == nil {
		t.Fatal("no password")
	}
	if _, err := signIn(d, "sam", password[1]); err != nil {
		t.Error(err)
	}

	text, err = d.plain(t.Context(), "e", "1", "2", "no", "e", "1", "5", "2030-01-04", "yes", "x", "1", "", "x", "1", "yes", "q")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "Old end: 2030-01-05 18:00", "New end: 2030-01-06 18:00", "This is EARLIER than the old end", "Nothing was changed.",
		"Done. The new end is saved.", "Signed-in devices, which lose access at once", "Done. The user was deleted", u.ID)
	if _, ok := d.user("sam"); ok {
		t.Error("the user is still there")
	}
}

func TestPlainRefusesOthers(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	id := d.addGuest("sam", time.Hour, core.ActionDelete)
	d.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(core.FieldIsAdministrator, true) })
	text, err := d.plain(t.Context(), "e", "1", "x", "1", "q")
	if err != nil || d.changes() != 0 {
		t.Errorf("%v, %d changes", err, d.changes())
	}
	contains(t, text, "someone made this account an administrator", "Nothing was changed.")
}

func TestPlainCancelling(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	ctx, cancel := context.WithCancel(t.Context())
	d.fake.Before("POST", "/Users/*/Policy", cancel)
	text, err := d.plain(ctx, "n", "sam", "1", "1", "1", "1", "yes")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	contains(t, text, `removing the new user "sam" (ID `)
	if _, ok := d.user("sam"); ok {
		t.Error("the user was left behind")
	}
}

func TestPlainHealthAddress(t *testing.T) {
	d := newDriver(t)
	d.save("home")
	closed := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(closed.Close)
	text, err := d.plain(t.Context(), "c", "nonsense", "c", closed.URL, "no", "c", closed.URL, "yes", "c", "none", "c", "b", "q")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, usualHealth, "must start with http", "HTTP status 404", "The health address is saved.", "The health address was removed.",
		"Saved now: "+closed.URL, "NOT REACHABLE", "Type c to set it up.")
}

func TestPlainCancellingAnOpenCode(t *testing.T) {
	d := newDriver(t)
	ctx, cancel := context.WithCancel(t.Context())
	out := &output{seen: func(text string) {
		if strings.Contains(text, "Your Quick Connect code is") {
			cancel()
		}
	}}
	ask := &script{answers: []string{d.fake.URL(), "attic", "", "1"}}
	err := RunPlain(ctx, Options{Store: d.store, Clock: d.clock, Version: "v1", Out: out}, ask)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	contains(t, out.b.String(), "Do not approve the Quick Connect code any more")
}
