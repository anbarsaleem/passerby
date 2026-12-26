package guard

import (
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	// Questions to Jellyfin at the same time. Sign-ins that were valid a short while
	// ago have places of their own, so that made-up tokens cannot take them all.
	maxNewChecks       = 32
	maxNewChecksEach   = 8 // For one client address.
	maxKnownChecks     = 64
	maxKnownChecksEach = 16 // For one user, as all users can share one address.
	knownAge           = 10 * time.Minute

	maxPlaylistsAtOnce = 16
	maxPlaylistsEach   = 4
)

var errBusy = errors.New("too much at the same time")

// limiter counts what happens at the same time, in all and for each owner.
type limiter struct {
	all, each int
	mu        sync.Mutex
	total     int
	owners    map[any]int
}

func newLimiter(all, each int) *limiter {
	return &limiter{all: all, each: each, owners: make(map[any]int)}
}

// network is the owner of a client's address. One client can have a whole /64.
func network(from netip.Addr) netip.Prefix {
	bits := from.BitLen()
	if from.Is6() {
		bits = 64
	}
	client, _ := from.Prefix(bits) // The zero Prefix if the address is not known.
	return client
}

// take does not wait. If it returns true, release must be called once.
func (l *limiter) take(owner any) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.all || l.owners[owner] >= l.each {
		return nil, false
	}
	l.total++
	l.owners[owner]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.total--
		if l.owners[owner]--; l.owners[owner] == 0 {
			delete(l.owners, owner)
		}
	}, true
}

// places gives out the places for questions to Jellyfin.
type places struct {
	clock           core.Clock
	unknown, proven *limiter
	mu              sync.Mutex
	known           map[cacheKey]knownToken
}

type knownToken struct {
	user  string
	until time.Time
}

func newPlaces(clock core.Clock) *places {
	return &places{
		clock: clock, unknown: newLimiter(maxNewChecks, maxNewChecksEach), proven: newLimiter(maxKnownChecks, maxKnownChecksEach),
		known: make(map[cacheKey]knownToken),
	}
}

// userOf returns the user of a token that was valid a short while ago.
func (p *places) userOf(token string) (user string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k, found := p.known[keyOf(token)]
	return k.user, found && p.clock.Now().Before(k.until)
}

func (p *places) take(who credential) (release func(), ok bool) {
	if user, ok := p.userOf(who.token); ok {
		return p.proven.take(user)
	}
	return p.unknown.take(network(who.from))
}

// learn notes what Jellyfin said about a token.
func (p *places) learn(token string, c caller) {
	key, now := keyOf(token), p.clock.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !c.valid {
		delete(p.known, key)
		return
	}
	if _, found := p.known[key]; !found && len(p.known) >= cacheSize {
		for k, v := range p.known {
			if !now.Before(v.until) {
				delete(p.known, k)
			}
		}
		for k := range p.known {
			if len(p.known) < cacheSize {
				break
			}
			delete(p.known, k)
		}
	}
	user := c.id
	if c.key {
		user = string(key[:])
	}
	p.known[key] = knownToken{user, now.Add(knownAge)}
}
