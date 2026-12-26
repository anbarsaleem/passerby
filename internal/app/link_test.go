package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakejellyfin"
	"github.com/anbarsaleem/jellyttl/internal/testutil/frontdoor"
)

func keyFile(t *testing.T, key core.Secret) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(key.Reveal()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func directLink(t *testing.T, clock core.Clock, url, serverID string, key core.Secret) *Link {
	t.Helper()
	source, err := DirectServer(url, keyFile(t, key), serverID, true)
	if err != nil {
		t.Fatal(err)
	}
	return NewLink(source, clock, "v1")
}

func TestLinkComparesTheClocks(t *testing.T) {
	fake := fakejellyfin.New(t)
	clock := fakeclock.New(time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC))
	door := frontdoor.New(t, clock, fake.URL())
	link := directLink(t, clock, door.URL(), fake.Info().ID, fake.AddAPIKey())

	for _, tc := range []struct {
		offset time.Duration
		warn   string
		stop   bool
	}{
		{0, "", false},
		{-59 * time.Second, "", false},
		{59 * time.Second, "", false},
		{-time.Minute, "1m0s ahead of", false},
		{time.Minute, "1m0s behind", false},
		{-5*time.Minute + time.Second, "4m59s ahead of", false},
		{5*time.Minute - time.Second, "4m59s behind", false},
		{-5 * time.Minute, "5m0s ahead of", true},
		{5 * time.Minute, "5m0s behind", true},
		{-24 * time.Hour, "24h0m0s ahead of", true},
	} {
		door.SetOffset(tc.offset)
		checked, err := link.Check(t.Context())
		if errors.Is(err, ErrClock) != tc.stop || err != nil && !tc.stop {
			t.Errorf("%v: error %v", tc.offset, err)
		}
		if tc.stop && !strings.Contains(err.Error(), tc.warn) {
			t.Errorf("%v: the error does not say why: %v", tc.offset, err)
		}
		warning := checked.Clock.Warning()
		if tc.warn == "" && warning != "" || !strings.Contains(warning, tc.warn) {
			t.Errorf("%v: warning %q", tc.offset, warning)
		}
	}
	for _, date := range []string{"", "yesterday"} {
		door.SetDate(date)
		if checked, err := link.Check(t.Context()); err != nil || checked.Clock.Known || checked.Clock.Warning() == "" {
			t.Errorf("date %q: %+v, %v", date, checked.Clock, err)
		}
	}
}

func TestASlowAnswerIsNotAWrongClock(t *testing.T) {
	before := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	for _, server := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute} {
		if c := compareClocks(before, before.Add(10*time.Minute), before.Add(server)); c.Ahead != 0 {
			t.Errorf("%v: %+v", server, c)
		}
	}
}

func TestLinkPinsTheFirstServerItFinds(t *testing.T) {
	first, second := fakejellyfin.New(t), fakejellyfin.New(t)
	door := frontdoor.New(t, core.RealClock{}, first.URL())
	link := directLink(t, core.RealClock{}, door.URL(), "", first.AddAPIKey())
	checked, err := link.Check(t.Context())
	if err != nil || checked.FoundID != first.Info().ID || !checked.Identity.IsAPIKey {
		t.Fatalf("got %+v, %v", checked, err)
	}
	door.SetTarget(second.URL())
	link.Reload() // Reading the key again must not forget the ID.
	if _, err := link.Check(t.Context()); !errors.Is(err, core.ErrServerMismatch) {
		t.Errorf("got %v", err)
	}
	for _, r := range second.Requests() {
		if r.Path != "/System/Info/Public" {
			t.Errorf("the other server was asked for %s", r.Path)
		}
	}
}

func TestAServerThatRefusesTheKeyIsNotPinned(t *testing.T) {
	right, wrong := fakejellyfin.New(t), fakejellyfin.New(t)
	door := frontdoor.New(t, core.RealClock{}, wrong.URL())
	link := directLink(t, core.RealClock{}, door.URL(), "", right.AddAPIKey())
	if _, err := link.Check(t.Context()); !errors.Is(err, core.ErrUnauthorized) {
		t.Errorf("got %v", err)
	}
	door.SetTarget(right.URL())
	if checked, err := link.Check(t.Context()); err != nil || checked.FoundID != right.Info().ID {
		t.Errorf("got %+v, %v", checked, err)
	}
}

func TestLinkSendsTheKeyOnlyWhereItBelongs(t *testing.T) {
	fake := fakejellyfin.New(t)
	link := directLink(t, core.RealClock{}, fake.URL(), "expected", fake.AddAPIKey())
	if _, err := link.Check(t.Context()); !errors.Is(err, core.ErrServerMismatch) {
		t.Errorf("got %v", err)
	}
	if n := len(fake.Requests()); n != 1 {
		t.Errorf("%d requests, want only the one for the ID", n)
	}
}

func TestSavedServerKeepsTheDefaultOfTheStart(t *testing.T) {
	fake := fakejellyfin.New(t)
	store := openStore(t)
	save(t, store, "home", fake.URL(), fake.Info().ID, core.CredentialAPIKey, fake.AddAPIKey())
	source, err := SavedServer(store, "")
	if err != nil {
		t.Fatal(err)
	}
	save(t, store, "other", "http://127.0.0.1:1", "x", core.CredentialAPIKey, core.NewSecret("x"))
	if err := store.SetDefault("other"); err != nil {
		t.Fatal(err)
	}
	checked, err := NewLink(source, core.RealClock{}, "v1").Check(t.Context())
	if err != nil || checked.Server.Name != "home" || checked.FoundID != "" {
		t.Errorf("got %+v, %v", checked, err)
	}
}
