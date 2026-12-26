package guard

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

// Grants says which clients can get a grant.
type Grants int

const (
	// PublicGrants are for public addresses that a trusted proxy names.
	PublicGrants Grants = iota
	// AllGrants are also for private addresses and for clients without a proxy.
	AllGrants
	// NoGrants turns them off.
	NoGrants
)

// ParseGrants reads a setting. Empty means the default.
func ParseGrants(text string) (Grants, error) {
	switch text {
	case "", "public":
		return PublicGrants, nil
	case "all":
		return AllGrants, nil
	case "off":
		return NoGrants, nil
	}
	return NoGrants, errors.New("must be public, all or off")
}

const grantsOff = "grants are off"

// uncertain says why the client's address could stand for many people, or
// returns an empty text.
func (g *Guard) uncertain(r *http.Request) string {
	if g.grantMode == NoGrants {
		return grantsOff
	}
	client, named, more := g.namedClient(r)
	others := false
	for _, name := range []string{"Cf-Connecting-Ip", "True-Client-Ip", "X-Real-Ip", "Forwarded"} {
		for _, value := range r.Header[name] {
			hop, ok := parseHop(strings.TrimSpace(value))
			others = others || !ok || hop != client && !g.trusts(hop)
		}
	}
	switch {
	case !client.IsValid() || !client.IsGlobalUnicast() || ownAddr(g.own, client):
		return "it is an address of this machine or not that of one client"
	case !named && g.trusts(client):
		return "the proxy did not name the client"
	case more || others:
		return "it could belong to a proxy that is not trusted, as the request names another address too"
	case g.grantMode == AllGrants:
		return ""
	case !named:
		return "the client did not come through a trusted proxy"
	case isPrivate(client):
		return "it is a private address, which could stand for everyone behind a container network or router"
	}
	return ""
}

func ownAddr(own []netip.Addr, a netip.Addr) bool {
	for _, o := range own {
		if o == a {
			return true
		}
	}
	return false
}

func ownAddrs() (out []netip.Addr) {
	addrs, _ := net.InterfaceAddrs() // Without them, the other rules still hold.
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}

// noGrantLog writes each reason once. There are only a few.
type noGrantLog struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (g *Guard) logNoGrant(reason string, client netip.Addr) {
	l := &g.noGrant
	l.mu.Lock()
	defer l.mu.Unlock()
	if reason == grantsOff || l.seen[reason] {
		return
	}
	if l.seen == nil {
		l.seen = make(map[string]bool)
	}
	l.seen[reason] = true
	bits := 24
	if client.Is6() {
		bits = 48
	}
	part, _ := client.Prefix(bits) // Not the whole address of a person.
	g.log.log.Warn("players in this network must send their token with every media request, because the address is not certain; "+
		"see --guard-grants and --guard-trusted-proxies", "network", part.Masked().String(), "reason", reason)
}

// passOf is for a request with a token. It also makes the grant for the title, if
// the request itself is enough for that.
func (g *Guard) passOf(r *http.Request, who credential, c caller, to route, ids []string, query map[string][]string) *pass {
	p := &pass{who: who, c: c}
	starts := to.kind == media && len(ids) > 0 && !c.key
	switch {
	case to.kind == playbackInfo:
		p.lesson = playback
	case to.kind == openLive:
		p.lesson = liveOpened
		ids = query["itemid"]
	case to.pattern == liveParts:
		p.lesson = livePlaylist
	}
	if !starts && p.lesson == nothing {
		return p
	}
	if len(ids) == 1 || to.kind == media {
		p.item, _ = parseID(ids[0])
	}
	if p.uncertain = g.uncertain(r); p.uncertain != "" {
		g.logNoGrant(p.uncertain, who.from)
		return p
	}
	if starts {
		session, _ := sessionOf(query) // checkOwner has approved it.
		g.grants.add(who, c.id, p.item, names{sessions: []string{session}})
	}
	return p
}

// checkGrant looks for a sign-in that has started the title from the same
// address, and checks it like one that came with the request.
func (g *Guard) checkGrant(r *http.Request, at target, to route, ids []string, query map[string][]string) (*pass, *refusal) {
	needed := &refusal{http.StatusUnauthorized, "a sign-in is needed", to.pattern}
	w, ok := wishOf(at, to, ids, query)
	if !ok || otherToken(r.Header) || g.uncertain(r) != "" {
		return nil, needed
	}
	for _, found := range g.grants.find(g.clientAddr(r), w) {
		if len(w.items) > 0 {
			g.prepareItem(r.Context(), found.who, w.items[0])
		}
		c, no := g.checkCaller(r.Context(), found.who, to)
		if no == nil {
			if to.kind == live && !c.liveTV {
				continue
			}
			if to.kind == media {
				no = g.checkMedia(r.Context(), found.who, c, to, ids, query)
				if no == nil {
					no = g.checkOwner(r.Context(), found.who, c, at, to, ids, query)
				}
			}
		}
		switch {
		case no == nil:
			return &pass{who: found.who, c: c, grant: found}, nil
		case no.status >= http.StatusInternalServerError:
			return nil, no
		case !c.valid:
			g.grants.drop(found)
		}
	}
	return nil, needed
}

// wishOf returns false if a grant can never permit the request.
func wishOf(at target, to route, ids []string, query map[string][]string) (w wish, ok bool) {
	if !to.grantable() {
		return w, false
	}
	switch to.pattern {
	case liveFile:
		w.file = at.segments[2]
		return w, w.file != ""
	case livePart:
		if w.playlist = at.segments[3]; !partOf(w.playlist, at.segments[4]) {
			return w, false
		}
	}
	single := func(name string) string {
		if len(query[name]) > 1 {
			ok = false
		}
		return strings.Join(query[name], "")
	}
	ok = true
	if id := single("itemid"); id != "" {
		ids = append(ids[:len(ids):len(ids)], id)
	}
	for _, id := range ids {
		id, isID := parseID(id)
		ok = ok && isID
		w.items = append(w.items, id)
	}
	w.source, w.live = nameOf(single("mediasourceid")), strings.ToLower(single("livestreamid"))
	session, named := sessionOf(query)
	w.session = session
	return w, ok && named && len(w.items) > 0 && single("params") == ""
}

// otherToken finds what findToken does not take for a token, although the client
// may have meant one.
func otherToken(header http.Header) bool {
	for _, name := range []string{"Authorization", "X-Emby-Authorization"} {
		for _, line := range header[name] {
			scheme, rest, _ := strings.Cut(line, " ")
			known := strings.EqualFold(scheme, "MediaBrowser") || strings.EqualFold(scheme, "Emby")
			if line != "" && !known || strings.Contains(strings.ToLower(rest), "token") {
				return true
			}
		}
	}
	return false
}
