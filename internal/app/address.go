package app

import (
	"net/netip"
	"net/url"
	"strings"
)

// sharedAddresses is the carrier-grade NAT range, also used by mesh VPNs.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// LocalAddress reports whether a server address probably works only on its own
// network, judged without looking the name up.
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
	// Names in ts.net are private too, unless their owner made them public.
	for _, end := range []string{".local", ".localhost", ".localdomain", ".lan", ".home", ".internal", ".home.arpa", ".fritz.box", ".ts.net"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return !strings.Contains(host, ".")
}
