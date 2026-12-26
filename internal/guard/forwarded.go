package guard

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

// sharedAddresses is the carrier-grade NAT range, also used by mesh VPNs.
var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

// ParseTrusted reads addresses and networks separated by commas.
func ParseTrusted(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for text := range strings.SplitSeq(list, ",") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			addr, addrErr := netip.ParseAddr(text)
			if addrErr != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("%q is neither an address nor a network such as 192.0.2.0/24", text)
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

func (g *Guard) trusts(a netip.Addr) bool {
	for _, p := range g.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// noticeProxy warns once about what looks like a proxy that was left out of the
// trusted ones.
func (g *Guard) noticeProxy(r *http.Request) {
	peer := peerAddr(r)
	if r.Header["X-Forwarded-For"] == nil || !isPrivate(peer) || g.trusts(peer) {
		return
	}
	g.untrusted.Do(func() {
		g.log.log.Warn("a request with X-Forwarded-For came from a private address that is not trusted; if this is your proxy, "+
			"add it to --guard-trusted-proxies or PASSERBY_GUARD_TRUSTED_PROXIES, or Jellyfin takes everyone for a local user",
			"address", peer.String())
	})
}

func isPrivate(a netip.Addr) bool {
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || sharedAddresses.Contains(a)
}

// clientAddr is the last address that a trusted proxy vouches for.
func (g *Guard) clientAddr(r *http.Request) netip.Addr {
	client, _, _ := g.namedClient(r)
	return client
}

// namedClient also says whether a trusted proxy named the client, and whether the
// client itself claims to speak for someone else.
func (g *Guard) namedClient(r *http.Request) (client netip.Addr, named, more bool) {
	client = peerAddr(r)
	if !g.trusts(client) {
		return client, false, r.Header["X-Forwarded-For"] != nil
	}
	hops := strings.Split(strings.Join(r.Header["X-Forwarded-For"], ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseHop(strings.TrimSpace(hops[i]))
		if !ok {
			break
		}
		client = hop
		if !g.trusts(hop) {
			return client, true, i > 0
		}
	}
	return client, false, false
}

func peerAddr(r *http.Request) netip.Addr {
	peer, _ := parseHop(r.RemoteAddr)
	return peer
}

func parseHop(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil {
		var withPort netip.AddrPort
		if withPort, err = netip.ParseAddrPort(s); err != nil {
			return netip.Addr{}, false
		}
		addr = withPort.Addr()
	}
	return addr.Unmap().WithZone(""), true
}

func setClient(h http.Header, client netip.Addr) {
	if client.IsValid() {
		h.Set("X-Forwarded-For", client.String())
	}
}

// setForwarded replaces everything that claims to come from a proxy.
func (g *Guard) setForwarded(out http.Header, in *http.Request) {
	for name := range out {
		if name == "Forwarded" || name == "X-Real-Ip" || strings.HasPrefix(name, "X-Forwarded-") ||
			strings.HasPrefix(name, "X-Original-") || strings.HasPrefix(name, "X-Rewrite-") {
			delete(out, name)
		}
	}
	setClient(out, g.clientAddr(in))
	scheme := "http"
	if g.trusts(peerAddr(in)) {
		if lastValue(in.Header["X-Forwarded-Proto"]) == "https" {
			scheme = "https"
		}
		if host := lastValue(in.Header["X-Forwarded-Host"]); host != "" {
			out.Set("X-Forwarded-Host", host)
		}
	}
	out.Set("X-Forwarded-Proto", scheme)
}

func lastValue(lines []string) string {
	text := strings.Join(lines, ",")
	return strings.TrimSpace(text[strings.LastIndexByte(text, ',')+1:])
}
