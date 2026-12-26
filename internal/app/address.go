package app

import (
	"net/netip"
	"net/url"
	"strings"
)

// sharedAddresses is the carrier-grade NAT range, also used by mesh VPNs.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// LocalAddress reports whether a server address only works on its own network,
// judged without looking the name up.
func LocalAddress(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap().WithZone("")
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() || sharedAddresses.Contains(addr)
	}
	for _, end := range []string{".local", ".localhost", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return !strings.Contains(host, ".")
}
