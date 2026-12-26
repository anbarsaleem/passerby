package guard

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

const (
	maxOwned     = 16384
	maxOwnedEach = 128 // For one user, who can only push out their own.
	ownedAge     = 12 * time.Hour
	maxUsesEach  = 8 // Of one user under one name.
	maxUses      = 32
)

// owners remembers whose a play session or a live conversion is. Jellyfin sends
// what runs under such a name, whatever item the request names.
type owners struct {
	clock  core.Clock
	mu     sync.Mutex
	byName map[string]*owned
	byUser map[string][]*owned
	swept  time.Time
}

// owned belongs to the sure users if Jellyfin itself has named it to them. If it
// has not, anyone may have chosen the name, and all of its uses count.
type owned struct {
	name, user string // The user in whose list it is.
	sure       []string
	uses       []use
	used       time.Time
}

// use is an item that a user has started under a name.
type use struct{ user, item string }

func newOwners(clock core.Clock) *owners {
	return &owners{clock: clock, byName: make(map[string]*owned), byUser: make(map[string][]*owned)}
}

// get needs the lock.
func (o *owners) get(name string) *owned {
	e := o.byName[name]
	if e != nil && o.clock.Now().Sub(e.used) >= ownedAge {
		o.remove(e)
		return nil
	}
	return e
}

// allows is false if the name surely belongs to others.
func (o *owners) allows(name, user string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	e := o.get(name)
	return e == nil || len(e.sure) == 0 || slices.Contains(e.sure, user)
}

// own is for a name that Jellyfin has just told a user. Two users can have the
// same conversion of a live channel, but never the same play session.
func (o *owners) own(name, user string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	e := o.get(name)
	if e == nil {
		e = o.add(name, user)
	}
	if !slices.Contains(e.sure, user) {
		e.sure = append(e.sure[max(0, len(e.sure)-maxUses+1):], user)
	}
	e.uses, e.used = nil, o.clock.Now()
}

// start notes what a user starts under a name. It returns the items that others
// have started under it: the user must be allowed to see them all, because any
// of them may be running. undo takes the note back.
func (o *owners) start(name, user string, items []string) (others []string, undo func(), ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	undo = func() {}
	e := o.get(name)
	if e != nil && len(e.sure) > 0 {
		if ok = slices.Contains(e.sure, user); ok {
			e.used = o.clock.Now()
		}
		return nil, undo, ok
	}
	if e == nil {
		e = o.add(name, user)
	}
	e.used = o.clock.Now()
	var added []use
	for _, item := range items {
		u := use{user, item}
		if i := slices.Index(e.uses, u); i >= 0 {
			e.uses = slices.Delete(e.uses, i, i+1)
		} else {
			added = append(added, u)
		}
		e.uses = append(e.uses, u)
	}
	own := 0
	for _, u := range e.uses {
		if u.user == user {
			own++
		} else if !slices.Contains(others, u.item) {
			others = append(others, u.item)
		}
	}
	e.uses = slices.DeleteFunc(e.uses, func(u use) bool { // The user's own oldest ones.
		if u.user != user {
			return false
		}
		own--
		return own >= maxUsesEach
	})
	return others, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		e.uses = slices.DeleteFunc(e.uses, func(u use) bool { return slices.Contains(added, u) })
	}, len(e.uses) <= maxUses
}

// add needs the lock. If there is no room, the entry is not remembered.
func (o *owners) add(name, user string) *owned {
	now := o.clock.Now()
	if own := o.byUser[user]; len(own) >= maxOwnedEach {
		o.leave(slices.MinFunc(own, func(a, b *owned) int { return a.used.Compare(b.used) }))
	}
	if len(o.byName) >= maxOwned && now.Sub(o.swept) >= sweepPause {
		o.swept = now
		for _, e := range o.byName {
			if now.Sub(e.used) >= ownedAge {
				o.remove(e)
			}
		}
	}
	e := &owned{name: strings.Clone(name), user: user, used: now}
	if len(o.byName) < maxOwned {
		o.byName[e.name] = e
		o.byUser[user] = append(o.byUser[user], e)
	}
	return e
}

// leave forgets what an entry says about the user in whose list it is. What it
// says about others stays, or that user could make the guard forget it.
func (o *owners) leave(e *owned) {
	o.remove(e)
	for {
		e.sure = slices.DeleteFunc(e.sure, func(user string) bool { return user == e.user })
		e.uses = slices.DeleteFunc(e.uses, func(u use) bool { return u.user == e.user })
		switch {
		case len(e.sure) > 0:
			e.user = e.sure[0]
		case len(e.uses) > 0:
			e.user = e.uses[0].user
		default:
			return
		}
		if len(o.byUser[e.user]) < maxOwnedEach { // Or users could fill each other's lists.
			o.byName[e.name] = e
			o.byUser[e.user] = append(o.byUser[e.user], e)
			return
		}
	}
}

func (o *owners) remove(e *owned) {
	delete(o.byName, e.name)
	left := slices.DeleteFunc(o.byUser[e.user], func(x *owned) bool { return x == e })
	if o.byUser[e.user] = left; len(left) == 0 {
		delete(o.byUser, e.user)
	}
}

func sessionName(session string) string { return "session/" + session }

func conversionName(id string) string { return "hls/" + id }

// sessionOf returns the play session that a request names, as Jellyfin compares
// it. ok is false if that is not clear.
func sessionOf(query map[string][]string) (session string, ok bool) {
	values := query["playsessionid"]
	if len(values) > 1 {
		return "", false
	}
	return foldSession(strings.Join(values, ""))
}

func foldSession(s string) (string, bool) {
	if strings.Trim(s, " ") == "" {
		return "", true
	}
	if len(s) > maxName || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) {
		return "", false
	}
	return strings.ToLower(s), true
}

// liveUse stands for a live stream, which can take the place of any item.
const liveUse = "live"

// checkOwner refuses what belongs to another user's playback. It comes after
// checkRight, which has approved the items that the request names.
func (g *Guard) checkOwner(ctx context.Context, who credential, c caller, at target, to route, ids []string, query map[string][]string) *refusal {
	if len(at.segments) == 0 || at.segments[0] != "videos" && at.segments[0] != "audio" {
		return nil
	}
	other := &refusal{http.StatusForbidden, "this playback belongs to another user", to.pattern}
	user := c.user(who.token)
	if len(at.segments) > 3 && at.segments[2] == "hls" {
		for _, file := range at.segments[3:] {
			if id, ok := parseID(file[:min(32, len(file))]); ok && !g.owners.allows(conversionName(id), user) {
				return other
			}
		}
	}
	session, ok := sessionOf(query)
	if !ok {
		return ambiguous(to.pattern)
	}
	if session == "" {
		return nil
	}
	if to.kind != media {
		if !g.owners.allows(sessionName(session), user) {
			return other
		}
		return nil
	}
	var items []string
	for _, id := range slices.Concat(ids, query["itemid"], query["mediasourceid"]) {
		if id, ok := parseID(id); ok {
			items = append(items, id)
		}
	}
	if strings.Join(query["livestreamid"], "") != "" {
		items = append(items, liveUse)
	}
	others, undo, ok := g.owners.start(sessionName(session), user, items)
	if !ok {
		undo()
		return other
	}
	if c.key {
		return nil // It may see everything.
	}
	for _, id := range others {
		if id == liveUse {
			ok = c.liveTV
		} else {
			i, err := g.item(ctx, who, id)
			if err != nil {
				undo()
				return checkFailed(to.pattern, err)
			}
			ok = i.visible && (!i.channel || c.liveTV)
		}
		if !ok {
			undo()
			return other
		}
	}
	return nil
}
