package jellyfin

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// sharedAddresses is the carrier-grade NAT range, also used by mesh VPNs.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// parseBaseURL never repeats the address in an error, as it may hold a password.
func parseBaseURL(raw string, allowInsecure bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("the server address is not a valid URL")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, errors.New("the server address must start with https:// or http://")
	case u.Hostname() == "":
		return nil, errors.New("the server address has no host")
	case u.User != nil:
		return nil, errors.New("the server address must not contain a user name or password")
	case strings.ContainsAny(raw, "?#"):
		return nil, errors.New("the server address must not contain a query or fragment")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("the server address has an invalid port")
		}
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, errors.New("the server address must not contain . or .. in its path")
		}
	}
	if u.Scheme == "http" && !plainHTTPHost(u.Hostname(), allowInsecure) {
		if allowInsecure {
			return nil, fmt.Errorf("%w: plain HTTP is only possible on a private network", core.ErrInsecureURL)
		}
		return nil, core.ErrInsecureURL
	}
	return u, nil
}

// Transport checks an address by the same rules as New and returns it with a new
// transport that keeps to them.
func Transport(address string, allowInsecure bool) (*url.URL, *http.Transport, error) {
	u, err := parseBaseURL(address, allowInsecure)
	if err != nil {
		return nil, nil, err
	}
	return u, newTransport(u.Scheme == "http", allowInsecure), nil
}

func trimmedURL(u *url.URL) string {
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/")
}

// plainHTTPHost judges by name only. The dialer checks the address behind it.
func plainHTTPHost(host string, allowInsecure bool) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return plainHTTPAddr(addr, allowInsecure)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" {
		return true
	}
	if !allowInsecure || host == "" {
		return false
	}
	for _, r := range host {
		if r > 127 { // Some non-ASCII characters are read as a dot.
			return false
		}
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal")
}

func plainHTTPAddr(addr netip.Addr, allowInsecure bool) bool {
	addr = addr.Unmap().WithZone("")
	if addr.IsLoopback() {
		return true
	}
	return allowInsecure && (addr.IsPrivate() || addr.IsLinkLocalUnicast() || sharedAddresses.Contains(addr))
}

func newTransport(plainHTTP, allowInsecure bool) *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	proxy := http.ProxyFromEnvironment
	if plainHTTP {
		// A proxy would see the credential and hide the real address from the check.
		proxy = nil
		dialer.ControlContext = func(_ context.Context, _, address string, _ syscall.RawConn) error {
			dialled, err := netip.ParseAddrPort(address)
			if err != nil || !plainHTTPAddr(dialled.Addr(), allowInsecure) {
				return core.ErrInsecureURL
			}
			return nil
		}
	}
	return &http.Transport{
		Proxy:                  proxy,
		DialContext:            dialer.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    10 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		MaxResponseHeaderBytes: maxHeaderSize,
		ForceAttemptHTTP2:      true,
		// Notice dead pooled connections instead of timing out on each call.
		HTTP2: &http.HTTP2Config{SendPingTimeout: 15 * time.Second, PingTimeout: 5 * time.Second},
	}
}

// redirectError is a redirect that was not followed.
type redirectError struct{ host string }

func (e *redirectError) Error() string { return "refused redirect" }

// checkRedirect only lets reads move within the same origin. net/http can turn a
// redirected write into a GET, whose success would look like the write's.
func checkRedirect(next *http.Request, via []*http.Request) error {
	first := via[0]
	if first.Method != http.MethodGet || len(via) > 3 || origin(next.URL) != origin(first.URL) {
		return &redirectError{host: next.URL.Hostname()}
	}
	return nil
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}
