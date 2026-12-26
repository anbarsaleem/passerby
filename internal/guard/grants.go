package guard

import (
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	grantIdle     = 2 * time.Hour // Long enough for a pause.
	grantAge      = 12 * time.Hour
	maxGrants     = 4096
	maxGrantsEach = 64 // For one user.
	maxNames      = 64 // Of each kind in one grant.
	maxName       = 256
	sweepPause    = time.Minute
)

// grant remembers that a sign-in has started a title from an address. It permits
// nothing by itself: every use checks the sign-in and the item again.
type grant struct {
	who     credential // Its address is the only one that can use the grant.
	user    string
	item    string // Empty if only a live stream is known.
	session string
	names   names
	made    time.Time // When the sign-in last proved itself with its token.
	used    time.Time
	running int
}

// names are what Jellyfin's own answers named for a title, in lower case.
type names struct {
	sources, live, files, playlists []string
}

func (g *grant) over(now time.Time) bool {
	return now.Sub(g.made) >= grantAge || g.running == 0 && now.Sub(g.used) >= grantIdle
}

// wish is what a request without a token wants.
type wish struct {
	items                        []string // Items or sources, at least one unless file is set.
	source, live, file, playlist string
	session                      string
}

func (g *grant) covers(w wish) bool {
	in := func(list []string, name string) bool { return name == "" || slices.Contains(list, name) }
	isItem := func(id string) bool { return g.item != "" && (id == g.item || slices.Contains(g.names.sources, id)) }
	return !slices.ContainsFunc(w.items, func(id string) bool { return !isItem(id) }) &&
		(w.source == "" || isItem(w.source)) &&
		in(g.names.live, w.live) && in(g.names.files, w.file) && in(g.names.playlists, w.playlist)
}

// grants is safe for concurrent use.
type grants struct {
	clock  core.Clock
	mu     sync.Mutex
	byAddr map[netip.Addr][]*grant
	byUser map[string][]*grant
	total  int
	swept  time.Time
}

func newGrants(clock core.Clock) *grants {
	return &grants{clock: clock, byAddr: make(map[netip.Addr][]*grant), byUser: make(map[string][]*grant)}
}

// add makes a grant or renews the one that the sign-in has for the item. A user
// can only push out their own.
func (s *grants) add(who credential, user, item, session string, found names) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	s.sweep(now, false)
	if item == "" { // The answer to opening a live stream may not say for which item.
		for _, g := range s.byAddr[who.from] {
			if g.who == who && slices.ContainsFunc(found.sources, func(id string) bool { return slices.Contains(g.names.sources, id) }) {
				item = g.item
			}
		}
	}
	i := slices.IndexFunc(s.byAddr[who.from], func(g *grant) bool { return g.who == who && g.item == item })
	if i < 0 {
		if own := s.byUser[user]; len(own) >= maxGrantsEach {
			s.remove(slices.MinFunc(own, func(a, b *grant) int { return a.used.Compare(b.used) }))
		}
		if s.total >= maxGrants {
			s.sweep(now, true)
		}
		if s.total >= maxGrants {
			return
		}
		g := &grant{who: who, user: user, item: item}
		i = len(s.byAddr[who.from])
		s.byAddr[who.from] = append(s.byAddr[who.from], g)
		s.byUser[user] = append(s.byUser[user], g)
		s.total++
	}
	g := s.byAddr[who.from][i]
	g.made, g.used = now, now
	if session != "" && len(session) <= maxName {
		g.session = session
	}
	g.names.sources = merge(g.names.sources, found.sources)
	g.names.live = merge(g.names.live, found.live)
	g.names.files = merge(g.names.files, found.files)
	g.names.playlists = merge(g.names.playlists, found.playlists)
}

// merge drops the oldest names if there are too many. It never changes list.
func merge(list, more []string) []string {
	out := list
	for _, name := range more {
		if name != "" && len(name) <= maxName && !slices.Contains(out, name) {
			out = append(slices.Clip(out), strings.Clone(name))
		}
	}
	return out[max(0, len(out)-maxNames):]
}

// find returns the grants for a request, the most likely one first: that of the
// same play session, then the newest.
func (s *grants) find(from netip.Addr, w wish) []*grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	s.sweep(now, false)
	var out []*grant
	for _, g := range s.byAddr[from] {
		if !g.over(now) && g.covers(w) {
			out = append(out, g)
		}
	}
	slices.SortStableFunc(out, func(a, b *grant) int {
		if x, y := a.session == w.session, b.session == w.session; w.session != "" && x != y {
			if x {
				return -1
			}
			return 1
		}
		return b.made.Compare(a.made)
	})
	return out
}

// use marks a grant as in use until the returned function is called.
func (s *grants) use(g *grant) (end func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g.used = s.clock.Now()
	g.running++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		g.used = s.clock.Now()
		g.running--
	}
}

func (s *grants) drop(g *grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove(g)
}

// remove and sweep need the lock.
func (s *grants) remove(g *grant) {
	if without(s.byAddr, g.who.from, g) {
		without(s.byUser, g.user, g)
		s.total--
	}
}

func without[K comparable](lists map[K][]*grant, key K, g *grant) bool {
	i := slices.Index(lists[key], g)
	if i < 0 {
		return false
	}
	if lists[key] = slices.Delete(lists[key], i, i+1); len(lists[key]) == 0 {
		delete(lists, key)
	}
	return true
}

func (s *grants) sweep(now time.Time, always bool) {
	if !always && now.Sub(s.swept) < sweepPause {
		return
	}
	s.swept = now
	var over []*grant
	for _, list := range s.byAddr {
		for _, g := range list {
			if g.over(now) {
				over = append(over, g)
			}
		}
	}
	for _, g := range over {
		s.remove(g)
	}
}
