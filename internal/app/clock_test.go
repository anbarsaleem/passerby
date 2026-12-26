package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

func TestCreateAndExtendCompareTheClocks(t *testing.T) {
	const noDate = time.Duration(-1 << 62)
	for _, c := range []struct {
		server time.Duration // How far its clock is ahead.
		stop   bool
		warn   string
	}{
		{0, false, ""},
		{59 * time.Second, false, ""},
		{-time.Minute, false, "1m0s ahead of the server's, so the access may end earlier or later than you expect: set the wrong one right"},
		{299 * time.Second, false, "4m59s behind the server's"},
		{5 * time.Minute, true, "5m0s behind the server's. To go on, set the wrong one right"},
		{-time.Hour, true, "1h0m0s ahead of the server's"},
		{noDate, false, "does not report its time"},
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		e.fake.SetClock(func() time.Time {
			if c.server == noDate {
				return time.Time{}
			}
			return start.Add(c.server)
		})
		conn, err := connect(t.Context(), e.clock, e.conn.Server, core.Credential{Kind: core.CredentialAPIKey, Token: e.fake.AddAPIKey()}, "v1")
		if err != nil {
			t.Fatal(err)
		}
		s := New(conn, autoClock{e.clock})
		requests, writes := len(e.fake.Requests()), e.writes()

		dry, dryErr := s.Create(t.Context(), CreateRequest{Name: "kim", Limit: ttlOf("1h"), DryRun: true})
		created, createErr := s.Create(t.Context(), CreateRequest{Name: "kim", Limit: ttlOf("1h")})
		extended, extendErr := s.Extend(t.Context(), id, ttlOf("1h"))
		if c.stop {
			for _, err := range []error{dryErr, createErr, extendErr} {
				if !errors.Is(err, ErrClock) || !strings.Contains(err.Error(), c.warn) {
					t.Errorf("%v: %v", c.server, err)
				}
			}
			if e.writes() != writes || len(e.fake.Requests()) != requests {
				t.Errorf("%v: the server was asked although the clocks differ", c.server)
			}
			continue
		}
		if dryErr != nil || createErr != nil || extendErr != nil {
			t.Errorf("%v: %v, %v, %v", c.server, dryErr, createErr, extendErr)
		}
		for _, r := range e.fake.Requests()[requests:] {
			if r.Path == "/System/Info/Public" {
				t.Errorf("%v: another request for the time", c.server)
			}
		}
		for what, list := range map[string][]string{"dry run": dry.Warnings, "create": created.Warnings, "extend": extended.Warnings} {
			said := strings.Join(list, "\n")
			if c.warn == "" && strings.Contains(said, "clock") || !strings.Contains(said, c.warn) {
				t.Errorf("%v: %s warned %q", c.server, what, said)
			}
		}
	}
}
