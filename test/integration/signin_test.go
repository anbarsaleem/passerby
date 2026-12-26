//go:build integration

package integration

import (
	"context"
	"net/http"
	"regexp"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/cli"
	"github.com/anbarsaleem/jellyttl/internal/core"
)

var codePattern = regexp.MustCompile(`Quick Connect code: ([0-9]+)`)

// approve gives the input for a sign-in by Quick Connect that a user approves.
func (s *Server) approve(t *testing.T, by core.Secret) input {
	t.Helper()
	done := false
	return input{seen: func(printed string) {
		if code := codePattern.FindStringSubmatch(printed); code != nil && !done {
			done = true
			if status := s.Call(t, by, http.MethodPost, "/QuickConnect/Authorize?code="+code[1], nil, nil); status != http.StatusOK {
				t.Errorf("approving the code: status %d", status)
			}
		}
	}}
}

func typed(name string, password core.Secret) input {
	return input{text: name + "\n" + password.Reveal() + "\n", terminal: true}
}

type identity struct {
	Credential string
	ServerID   string `json:"server_id"`
	UserName   string `json:"user_name"`
	UserID     string `json:"user_id"`
}

func TestAdminSignsIn(t *testing.T) {
	s := Start(t)
	for name, how := range map[string]struct {
		in   input
		args []string
	}{
		"quick connect": {in: s.approve(t, s.AdminToken)},
		"password":      {in: typed(s.AdminName, s.AdminPassword), args: []string{"--password"}},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTool(t, s)
			x.runWith(how.in, x.add(how.args...)...).succeeds(t)
			var who identity
			x.json(&who, "whoami")
			if who.Credential != "user-token" || who.UserName != s.AdminName || who.ServerID != s.ID {
				t.Errorf("whoami = %+v", who)
			}
			token := x.wire.lastToken(t)
			var me account
			if status := s.Call(t, token, http.MethodGet, "/Users/Me", nil, &me); status != http.StatusOK || me.ID != who.UserID {
				t.Errorf("the token belongs to %q, status %d", me.ID, status)
			}

			x.run("server", "remove", "home", "--yes").succeeds(t)
			s.dead(t, token, "the token of a removed server")
			if !s.alive(t, s.AdminToken) {
				t.Error("another sign-in of the same admin ended too")
			}
		})
	}
	t.Run("API key", func(t *testing.T) {
		x := newTool(t, s)
		key := s.newAPIKey(t)
		x.runWith(input{text: key.Reveal() + "\n"}, x.add("--api-key-file", "-")...).succeeds(t)
		var who identity
		x.json(&who, "whoami")
		if who.Credential != "api-key" || who.UserID != "" || who.ServerID != s.ID {
			t.Errorf("whoami = %+v", who)
		}
		x.run("server", "remove", "home", "--yes").succeeds(t)
		s.expect(t, key, http.MethodGet, "/Auth/Providers", nil, http.StatusOK) // Only the dashboard can revoke it.
	})
}

func TestOthersCannotSignIn(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("sam-password")
	sam := s.newUser(t, "sam", password, false)
	token := s.SignIn(t, sam.Name, password)

	const notAdmin = "not a Jellyfin administrator"
	for name, tc := range map[string]struct {
		in     input
		args   []string
		want   string
		issued int
	}{
		"quick connect":  {s.approve(t, token), nil, notAdmin, 1},
		"password":       {typed(sam.Name, password), []string{"--password"}, notAdmin, 1},
		"wrong password": {typed(s.AdminName, password), []string{"--password"}, "password", 0},
		// Not from this sign-in, so it is left alone.
		"token as a key": {input{text: token.Reveal()}, []string{"--api-key-file", "-"}, notAdmin, 0},
		"no such key":    {input{text: "0123456789abcdef0123456789abcdef"}, []string{"--api-key-file", "-"}, "no longer valid", 0},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTool(t, s)
			x.runWith(tc.in, x.add(tc.args...)...).fails(t, tc.want)
			tokens := x.wire.issued()
			if len(tokens) != tc.issued {
				t.Fatalf("%d sign-ins, want %d", len(tokens), tc.issued)
			}
			for _, refused := range tokens {
				s.dead(t, refused, "the refused token")
			}
			x.run("whoami").fails(t, "")
		})
	}
	if !s.alive(t, token) || len(s.sessions(t, sam.ID)) != 1 {
		t.Error("the user's own sign-in was touched")
	}
}

// The server signs a device in when its code is approved, so giving up right after
// that must end a sign-in the tool has not even asked for.
func TestCancelAfterTheApproval(t *testing.T) {
	s := Start(t)
	password := core.NewSecret("morgan-password")
	morgan := s.newUser(t, "morgan", password, true)
	in := s.approve(t, s.SignIn(t, morgan.Name, password))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	approve := in.seen
	in.ctx, in.seen = ctx, func(printed string) {
		approve(printed)
		if codePattern.MatchString(printed) {
			cancel()
		}
	}
	x := newTool(t, s)
	if o := x.runWith(in, x.add()...); o.code != cli.ExitInterrupted {
		t.Errorf("exit code %d: %s", o.code, o.err)
	}
	if n := len(s.sessions(t, morgan.ID)); n != 1 {
		t.Errorf("%d sessions, want only the one that approved", n)
	}
	for _, token := range x.wire.issued() {
		s.dead(t, token, "the token of a cancelled sign-in")
	}
}

func TestLoginReplacesTheToken(t *testing.T) {
	s := Start(t)
	x := newTool(t, s)
	x.runWith(typed(s.AdminName, s.AdminPassword), x.add("--password")...).succeeds(t)
	first := x.wire.lastToken(t)

	x.runWith(typed(s.AdminName, core.NewSecret("wrong")), "server", "login", "home", "--password").fails(t, "password")
	if !s.alive(t, first) {
		t.Fatal("a failed login ended the earlier sign-in")
	}
	x.runWith(s.approve(t, s.AdminToken), "server", "login", "home").succeeds(t)
	second := x.wire.lastToken(t)
	s.dead(t, first, "the replaced token")
	if !s.alive(t, second) {
		t.Error("the new token does not work")
	}
	x.run("whoami").succeeds(t)
	x.run("server", "remove", "home", "--yes").succeeds(t)
	s.dead(t, second, "the token of a removed server")
}
