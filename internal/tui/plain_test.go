package tui

import (
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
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
}

func (s *script) Line(ctx context.Context, label string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, label)
	if len(s.answers) == 0 {
		return "", ErrNoMoreInput
	}
	next := s.answers[0]
	s.answers = s.answers[1:]
	return next, ctx.Err()
}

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
		"d", "2", "n", "h", "zzz", "s", "b", "q",
	}}
	out := &output{}
	if err := RunPlain(t.Context(), Options{Store: d.store, Clock: d.clock, Version: "v1", Out: out}, ask); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(out.b.String()), " ")
	for _, want := range []string{
		"Welcome!", "Problem: The address must start with", "The user name or the password is wrong", "Done. You are signed in",
		"1. late. Status: OVERDUE. Time left: expired.", "2. sam. Status: active. Time left: 1h.", "2030-01-02 16:04 CET (UTC+01:00)",
		"coming soon", "That is not one of the choices", "Background service: not set up",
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
