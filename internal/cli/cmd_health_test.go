package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerSetHealth(t *testing.T) {
	e := newServerEnv(t)
	e.addWithPassword("home")
	status := http.StatusOK
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer service.Close()
	address := service.URL + "/healthz"

	e.want(e.run("", "server", "set-health", "home", address), ExitOK, `Saved the health address of server "home"`, "")
	if s, _ := e.store().Server("home"); s.HealthURL != address {
		t.Errorf("saved %q", s.HealthURL)
	}
	for _, args := range [][]string{{"home", ""}, {"home", "--clear"}, {"home", "", "--clear"}} {
		e.run("", "server", "set-health", "home", address)
		e.want(e.run("", append([]string{"server", "set-health"}, args...)...), ExitOK, "has no health address now", "")
		if s, _ := e.store().Server("home"); s.HealthURL != "" {
			t.Errorf("%q: still %q", args, s.HealthURL)
		}
	}
	status = http.StatusServiceUnavailable
	e.want(e.run("", "server", "set-health", "home", address), ExitOK, "Saved", "Warning: the address was saved, but")
	e.want(e.run("", "server", "set-health", "home"), ExitUsage, "", "or --clear to remove it")
	e.want(e.run("", "server", "set-health", "home", address, "--clear"), ExitUsage, "", "not both")
	e.want(e.run("", "server", "set-health", "home", "nonsense"), ExitUsage, "", "must start with http")
	e.want(e.run("", "server", "set-health", "nobody", address), ExitFailure, "", "no saved server has this name")
	if _, _, err := e.store().Load("home"); err != nil {
		t.Error("the sign-in was lost")
	}
}
