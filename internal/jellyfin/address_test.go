package jellyfin

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestNewAddress(t *testing.T) {
	const (
		ok       = "ok"
		insecure = "insecure"
		invalid  = "invalid"
	)
	tests := []struct {
		base            string
		strict, relaxed string // Without and with AllowInsecure.
	}{
		{"https://jellyfin.example.com", ok, ok},
		{"HTTPS://jellyfin.example.com:8920/jellyfin/", ok, ok},
		{"http://localhost:8096", ok, ok},
		{"http://127.0.0.1:8096", ok, ok},
		{"http://[::1]:8096", ok, ok},
		{"http://[::ffff:127.0.0.1]", ok, ok},
		{"http://10.0.0.5", insecure, ok},
		{"http://172.16.0.5", insecure, ok},
		{"http://192.168.0.5", insecure, ok},
		{"http://100.64.0.5", insecure, ok},
		{"http://169.254.0.5", insecure, ok},
		{"http://[fd00::5]", insecure, ok},
		{"http://[fe80::5%25eth0]", insecure, ok},
		{"http://mediabox:8096", insecure, ok},
		{"http://mediabox.local", insecure, ok},
		{"http://mediabox.LAN.", insecure, ok},
		{"http://mediabox.internal", insecure, ok},
		{"http://jellyfin.example.com", insecure, insecure},
		{"http://local.example.com", insecure, insecure},
		{"http://localhost.example.com", insecure, insecure},
		{"http://jellyfin\u3002example", insecure, insecure},
		{"http://203.0.113.5", insecure, insecure},
		{"http://172.32.0.5", insecure, insecure},
		{"http://100.128.0.5", insecure, insecure},
		{"http://0.0.0.0", insecure, insecure},
		{"http://[2001:db8::5]", insecure, insecure},
		{"http://[::ffff:203.0.113.5]", insecure, insecure},
		{"", invalid, invalid},
		{"jellyfin.example.com", invalid, invalid},
		{"ftp://jellyfin.example.com", invalid, invalid},
		{"https://", invalid, invalid},
		{"https://:8096", invalid, invalid},
		{"https:jellyfin.example.com", invalid, invalid},
		{"https://alex:hunter2@jellyfin.example.com", invalid, invalid},
		{"https://alex:hunter2@jellyfin.example.com:port", invalid, invalid},
		{"https://jellyfin.example.com?key=hunter2", invalid, invalid},
		{"https://jellyfin.example.com?", invalid, invalid},
		{"https://jellyfin.example.com#", invalid, invalid},
		{"https://jellyfin.example.com:0", invalid, invalid},
		{"https://jellyfin.example.com:99999", invalid, invalid},
		{"https://jellyfin.example.com/a/../b", invalid, invalid},
		{"https://jellyfin.example.com/a/%2e%2e/b", invalid, invalid},
	}
	for _, tt := range tests {
		for _, allow := range []bool{false, true} {
			opts := options(tt.base)
			opts.AllowInsecure = allow
			_, err := New(opts)
			got := ok
			if errors.Is(err, core.ErrInsecureURL) {
				got = insecure
			} else if err != nil {
				got = invalid
			}
			want := tt.strict
			if allow {
				want = tt.relaxed
			}
			if got != want {
				t.Errorf("New(%q, AllowInsecure %v) = %v, want %s", tt.base, allow, err, want)
			}
			if err != nil && strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error shows a password: %v", err)
			}
		}
	}
}

func TestNewOptions(t *testing.T) {
	tests := map[string]func(*Options){
		"no device ID":     func(o *Options) { o.DeviceID = "" },
		"negative timeout": func(o *Options) { o.Timeout = -1 },
		"unknown kind":     func(o *Options) { o.Credential.Kind = "other" },
		"no token":         func(o *Options) { o.Credential.Token = core.Secret{} },
	}
	for name, change := range tests {
		opts := options("https://jellyfin.example.com")
		change(&opts)
		if _, err := New(opts); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	c := newClient(t, options("https://jellyfin.example.com"))
	if c.timeout != defaultTimeout {
		t.Errorf("timeout = %v", c.timeout)
	}
}

// The dialer must refuse by address, whatever the host name looked like.
func TestPlainHTTPDialCheck(t *testing.T) {
	reached := false
	s := serve(t, func(http.ResponseWriter, *http.Request) { reached = true })
	port := netip.MustParseAddrPort(s.Listener.Addr().String()).Port()

	tests := []struct {
		address       string
		allowInsecure bool
	}{
		{"203.0.113.5:80", false},
		{"203.0.113.5:80", true},
		{"[2001:db8::5]:80", true},
		{"192.168.0.5:80", false},
	}
	for _, tt := range tests {
		conn, err := newTransport(true, tt.allowInsecure).DialContext(t.Context(), "tcp", tt.address)
		if err == nil {
			_ = conn.Close()
		}
		if !errors.Is(err, core.ErrInsecureURL) {
			t.Errorf("dial %s: got %v", tt.address, err)
		}
	}
	conn, err := newTransport(true, false).DialContext(t.Context(), "tcp",
		netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port).String())
	if err != nil {
		t.Fatalf("loopback: %v", err)
	}
	_ = conn.Close()

	// The refusal survives the way through net/http as its sentinel.
	opts := options("http://mediabox")
	opts.AllowInsecure = true
	c := newClient(t, opts)
	c.base = "http://203.0.113.5"
	if _, err := c.ListUsers(t.Context()); !errors.Is(err, core.ErrInsecureURL) {
		t.Errorf("got %v", err)
	}
	if reached {
		t.Error("a request was sent")
	}
}

func TestTransportSettings(t *testing.T) {
	plain, secure := newTransport(true, true), newTransport(false, false)
	if plain.Proxy != nil {
		t.Error("plain HTTP may use a proxy")
	}
	if h := secure.HTTP2; h == nil || h.SendPingTimeout <= 0 || h.PingTimeout <= 0 {
		t.Error("dead HTTP/2 connections are not detected")
	}
	if secure.TLSClientConfig.InsecureSkipVerify || secure.TLSClientConfig.MinVersion < 0x0303 {
		t.Error("weak TLS settings")
	}
}
