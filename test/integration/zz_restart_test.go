//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// TestRestartAndRemoteAccess is in the last file, because it restarts the server.
// That records a gap, and is also how the server learns that it may trust the
// X-Forwarded-For header of this machine, which lets a test come from elsewhere.
func TestRestartAndRemoteAccess(t *testing.T) {
	s := Start(t)
	x := signedInTool(t, s)
	g, token := x.signedInGuest("traveller")
	local := x.create("stay at home", "--deny", "remote")

	var network object
	s.get(t, "/System/Configuration/network", &network)
	network["KnownProxies"] = []string{s.oneSession(t, g.ID).RemoteEndPoint}
	s.expect(t, s.AdminToken, http.MethodPost, "/System/Configuration/network", network, http.StatusNoContent)

	const restart = "/System/Restart"
	// The gap: nobody has to be signed in for this on the local network, and behind
	// a proxy that is not in KnownProxies everybody seems to be there.
	if status := s.Call(t, token, http.MethodPost, restart, nil, nil); status != http.StatusNoContent {
		t.Errorf("good news: a guest can no longer restart the server: status %d", status)
		s.expect(t, s.AdminToken, http.MethodPost, restart, nil, http.StatusNoContent)
	}
	s.awaitRestart(t, g.ID)

	from := func(token core.Secret) http.Header {
		h := http.Header{"X-Forwarded-For": {"203.0.113.7"}, "Authorization": {deviceHeader("abroad")}}
		if !token.IsEmpty() {
			h.Set("Authorization", `MediaBrowser Token="`+url.QueryEscape(token.Reveal())+`"`)
		}
		return h
	}
	if status, _ := s.withHeader(t, from(token), http.MethodGet, "/Users/Me", nil); status != http.StatusOK {
		t.Fatalf("a guest from outside: status %d", status)
	}
	if status, _ := s.withHeader(t, from(token), http.MethodPost, restart, nil); status != http.StatusForbidden {
		t.Errorf("a guest restarts the server from outside: status %d", status)
	}
	if status, _ := s.withHeader(t, from(core.Secret{}), http.MethodPost, restart, nil); status != http.StatusUnauthorized {
		t.Errorf("a stranger restarts the server from outside: status %d", status)
	}
	if status, _ := s.withHeader(t, from(core.Secret{}), http.MethodPost, "/Users/AuthenticateByName", credentials(local.Name, local.password)); status/100 == 2 {
		t.Error("a guest without the remote permission signed in from outside")
	}
	token = s.SignIn(t, local.Name, local.password)
	if status, _ := s.withHeader(t, from(token), http.MethodGet, "/Items/"+s.Movie, nil); status/100 == 2 {
		t.Error("a guest without the remote permission got in from outside")
	}
	if !s.alive(t, token) {
		t.Error("a guest without the remote permission cannot use the local network")
	}
	x.run("whoami").succeeds(t)
}

// awaitRestart uses that a new server process knows no sessions yet.
func (s *Server) awaitRestart(t *testing.T, userID string) {
	t.Helper()
	err := s.until(t.Context(), "the restart", func() (bool, error) {
		status, body, err := s.do(t.Context(), core.Secret{}, http.MethodGet, "/health", nil)
		if err != nil || status != http.StatusOK || string(body) != "Healthy" {
			return false, nil
		}
		status, _, err = s.do(t.Context(), s.AdminToken, http.MethodGet, "/Sessions", nil)
		return err == nil && status == http.StatusOK && len(s.sessions(t, userID)) == 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
