package cli

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().String()
}

func TestServeWithTheGuard(t *testing.T) {
	for _, byFlag := range []bool{true, false} {
		e := newServeEnv(t, core.RealClock{})
		film := e.fake.AddItem(e.fake.AddLibrary("Films", "movies"), "Film")
		address := freeAddress(t)
		args := []string{"serve", "--health-listen", "off"}
		if byFlag {
			args = append(args, "--guard-listen", address, "--guard-trusted-proxies", "192.0.2.1,198.51.100.0/24", "--guard-grants", "off")
		} else {
			e.env[envGuardListen], e.env[envGuardGrants] = address, "all"
		}
		e.env[envKeyFile] += "-missing" // The guard must not need the key.

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan int, 1)
		go func() {
			code, _, _ := e.run(ctx, args...)
			done <- code
		}()
		get := func(path string) int {
			resp, err := http.Get("http://" + address + path)
			if err != nil {
				return 0
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		for deadline := time.Now().Add(5 * time.Second); get("/System/Info/Public") != 200; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the guard does not answer")
			}
		}
		if status := get("/Videos/" + film + "/stream"); status != 401 {
			t.Errorf("media without a sign-in: status %d", status)
		}
		cancel()
		if code := <-done; code != ExitOK {
			t.Errorf("code %d", code)
		}
		if status := get("/System/Info/Public"); status != 0 {
			t.Error("the guard is still there")
		}
	}
}

func TestServeGuardErrors(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	for args, want := range map[string]string{
		"--guard-listen 8097": "the address for the guard must look like",
		"--guard-listen 127.0.0.1:0 --guard-trusted-proxies proxy": `"proxy" is neither an address nor a network`,
		"--guard-trusted-proxies 192.0.2.1":                        "the guard is off",
		"--guard-grants all":                                       "a setting for grants is given, but the guard is off",
		"--guard-listen 127.0.0.1:0 --guard-grants yes":            "the guard's grants must be public, all or off",
		"--guard-listen " + taken.Addr().String():                  "the guard cannot start",
	} {
		e := newServeEnv(t, core.RealClock{})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		code, _, errOut := e.run(ctx, append([]string{"serve", "--health-listen", "off"}, strings.Fields(args)...)...)
		if code != ExitFailure || !strings.Contains(errOut, want) || ctx.Err() != nil {
			t.Errorf("%s: code %d, err %q", args, code, errOut)
		}
		cancel()
	}
}
