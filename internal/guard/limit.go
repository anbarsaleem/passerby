package guard

import (
	"errors"
	"net/netip"
	"sync"
)

const (
	maxChecks          = 64 // Questions to Jellyfin at the same time.
	maxChecksEach      = 16 // Of them for one client address.
	maxPlaylistsAtOnce = 16
	maxPlaylistsEach   = 4
)

var errBusy = errors.New("too much at the same time")

// limiter counts what happens at the same time, in all and for each client address.
type limiter struct {
	all, each int
	mu        sync.Mutex
	total     int
	clients   map[netip.Prefix]int
}

func newLimiter(all, each int) *limiter {
	return &limiter{all: all, each: each, clients: make(map[netip.Prefix]int)}
}

// take does not wait. If it returns true, release must be called once.
func (l *limiter) take(from netip.Addr) (release func(), ok bool) {
	bits := from.BitLen()
	if from.Is6() {
		bits = 64 // One client can have all of these.
	}
	client, _ := from.Prefix(bits) // The zero Prefix if the address is not known.
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.all || l.clients[client] >= l.each {
		return nil, false
	}
	l.total++
	l.clients[client]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.total--
		if l.clients[client]--; l.clients[client] == 0 {
			delete(l.clients, client)
		}
	}, true
}
