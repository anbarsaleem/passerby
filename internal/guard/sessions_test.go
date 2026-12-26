package guard

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
)

const madeUp = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1" // As Jellyfin makes play sessions up.

// TestForeignSession is about the session of an admin who plays something that
// the guest may not see. Jellyfin would send that for any item.
func TestForeignSession(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	film, hidden := "/Videos/"+e.film, "/Videos/"+e.hidden
	e.wantAt(200, elsewhere, "GET", hidden+"/live.m3u8?playSessionId=Victim123", e.admin)
	e.play(home, e.guest)
	for _, session := range []string{"victim123", "VICTIM123", "Victim123"} {
		for _, path := range []string{
			film + "/stream?static=true&playSessionId=" + session, film + "/stream.mp4?PLAYSESSIONID=" + session, "/Audio/" + e.film + "/stream?playSessionId=" + session,
		} {
			e.wantAt(403, home, "GET", path, e.guest)
			e.wantAt(401, home, "GET", path, nobody) // Also after the guest has tried it.
		}
		for _, path := range []string{"/master.m3u8", "/main.m3u8", "/live.m3u8", "/hls1/a/0.ts"} {
			e.wantAt(403, home, "GET", film+path+"?playSessionId="+session, e.guest)
		}
	}
	e.wantAt(200, home, "GET", film+"/stream", nobody)
	e.wantAt(401, home, "GET", film+"/stream?playSessionId=unknown", nobody)
	for _, query := range []string{"playSessionId=a&playSessionId=victim123", "playSessionId=a&PlaySessionId=a", "playSessionId=%C4%B0", "playSessionId=" + strings.Repeat("a", 300), "playSessionId=a%09"} {
		e.wantAt(400, home, "GET", film+"/stream?"+query, e.guest)
		e.wantAt(401, home, "GET", film+"/stream?"+query, nobody)
	}
	// The same for a user of the same item, who may see it, and for the admin.
	e.wantAt(200, elsewhere, "GET", hidden+"/stream?playSessionId=victim123", e.sam)
	e.wantAt(200, elsewhere, "GET", hidden+"/stream?playSessionId=victim123", e.admin)
	// A conversion that Jellyfin has named to the admin only.
	part := "/hls/" + conversion + "/" + conversion + "0.ts"
	e.wantAt(403, home, "GET", film+part, e.guest)
	e.wantAt(403, home, "GET", film+"/hls/x/"+strings.ToUpper(conversion)+"0.ts", e.guest)
	e.wantAt(403, home, "GET", "/Audio/"+e.film+"/hls/"+conversion+"0/stream.mp3", e.guest)
	e.wantAt(200, home, "GET", hidden+part, e.admin)
	// Two users may have the same conversion of a channel, and then keep it both.
	e.wantAt(200, home, "GET", film+"/live.m3u8", e.guest)
	e.wantAt(200, home, "GET", film+part, e.guest)
	e.wantAt(200, home, "GET", hidden+part, e.admin)
}

// TestSessionsOfAGrant covers the sessions that Jellyfin has named and those that
// a player has chosen for itself.
func TestSessionsOfAGrant(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	stream := "/Videos/" + e.film + "/stream?playSessionId="
	e.play(home, e.guest) // This names s1.
	for _, session := range []string{"mine", "Mine2"} {
		e.wantAt(401, home, "GET", stream+session, nobody)
		e.wantAt(200, home, "GET", stream+session, e.guest)
	}
	for _, session := range []string{"s1", "S1", "mine", "MINE", "mine2", "", "%20"} {
		e.wantAt(200, home, "GET", stream+session, nobody)
	}
	// A session that is in the grant can still turn into someone else's.
	e.wantAt(200, elsewhere, "GET", "/Videos/"+e.hidden+"/stream?playSessionId=mine", e.admin)
	e.wantAt(401, home, "GET", stream+"mine", nobody)
	e.wantAt(200, home, "GET", stream+"mine2", nobody)
	// What Jellyfin has named belongs to that user alone, even for the same film.
	e.wantAt(403, elsewhere, "GET", stream+"s1", e.sam)
	e.wantAt(403, elsewhere, "DELETE", "/Videos/ActiveEncodings?deviceId=x&playSessionId=s1", e.sam)
	e.wantAt(200, home, "DELETE", "/Videos/ActiveEncodings?deviceId=x&playSessionId=s1", e.guest)
}

// TestNobodyIsLockedOut lets someone else use a session first.
func TestNobodyIsLockedOut(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	stream := "/Videos/" + e.film + "/stream?playSessionId="
	// Jellyfin's answer decides, whoever came first.
	e.wantAt(200, elsewhere, "GET", stream+"s1", e.sam)
	e.wantAt(200, elsewhere, "GET", "/Videos/"+e.hidden+"/stream?playSessionId=s1", e.sam)
	e.wantAt(403, home, "GET", stream+"s1", e.guest)
	e.play(home, e.guest)
	e.wantAt(200, home, "GET", stream+"s1", e.guest)
	e.wantAt(403, elsewhere, "GET", stream+"s1", e.sam)
	// Without one, both may go on if they may see what the other one has started.
	e.wantAt(200, home, "GET", stream+"guessed", e.guest)
	e.wantAt(200, elsewhere, "GET", "/Videos/"+e.hidden+"/stream?playSessionId=guessed", e.sam)
	e.wantAt(200, elsewhere, "GET", stream+"guessed", e.admin)
	e.wantAt(403, home, "GET", stream+"guessed", e.guest)
	o := e.guard.owners
	e.wantAt(403, home, "GET", "/Videos/"+e.film2+"/stream?playSessionId=guessed", e.guest)
	if slices.Contains(o.byName[sessionName("guessed")].uses, use{e.guestID, e.film2}) || o.byName[sessionName("s1")].uses != nil {
		t.Error("something is remembered that does not count")
	}
	// A refused request leaves nothing behind that could refuse others.
	e.wantAt(403, home, "GET", "/Videos/"+e.hidden+"/stream?playSessionId=new", e.guest)
	e.wantAt(200, elsewhere, "GET", stream+"new", e.sam)
	// A live stream counts, too.
	e.wantAt(200, elsewhere, "GET", stream+"tv&liveStreamId=x", e.sam)
	e.wantAt(403, home, "GET", stream+"tv", e.guest)
	// So does an API key.
	e.wantAt(200, elsewhere, "GET", "/Videos/"+e.hidden+"/stream?playSessionId=key", e.key)
	e.wantAt(403, home, "GET", stream+"key", e.guest)
	e.wantAt(200, elsewhere, "GET", stream+"guessed", e.key)
}

// TestOwnersAreAlwaysLearned has answers that the guard does not read as a whole,
// and clients that get no grants.
func TestOwnersAreAlwaysLearned(t *testing.T) {
	end := `"}],"PlaySessionId":"` + madeUp + `"}`
	for name, test := range map[string]struct {
		mode    Grants
		address string
		size    int
		busy    bool
	}{
		"no grants": {mode: NoGrants, address: home}, "private address": {address: "192.168.1.2"},
		"long": {address: home, size: 3 * maxLearn}, "just too long": {address: home, size: maxLearn}, "no place": {address: home, busy: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGrantEnv(t, test.mode)
			answer := `{"MediaSources":[{"Name":"\"PlaySessionId\":\"` + conversion + `\"` + strings.Repeat("a", test.size) + end
			e.answer(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "PlaybackInfo") {
					_, _ = io.WriteString(w, answer)
				}
			}, nil)
			if test.busy {
				for range maxLearnEach {
					release, ok := e.guard.learning.take(network(netip.MustParseAddr(test.address)))
					if !ok {
						t.Fatal("no place")
					}
					defer release()
				}
			}
			req, _ := http.NewRequest("GET", e.url+"/Items/"+e.film+"/PlaybackInfo", nil)
			req.Header = at(test.address, e.guest)
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || string(got) != answer {
				t.Errorf("%d bytes of %d arrived, %v", len(got), len(answer), err)
			}
			if n := e.guard.grants.total; n != 0 {
				t.Errorf("%d grants", n)
			}
			stream := "/Videos/" + e.film + "/stream?playSessionId="
			e.wantAt(403, elsewhere, "GET", stream+madeUp, e.sam)
			e.wantAt(200, test.address, "GET", stream+madeUp, e.guest)
			e.wantAt(200, elsewhere, "GET", stream+conversion, e.sam) // Only a part of a name.
		})
	}
}

func TestExpiredGuestOwnsNothing(t *testing.T) {
	e := newGrantEnv(t, PublicGrants)
	e.clock.Advance(time.Hour)
	e.play(home, e.guest) // Jellyfin itself does not know the time.
	if len(e.guard.owners.byName) != 0 || e.guard.grants.total != 0 {
		t.Error("the guard learned from the answer")
	}
}

func TestOwnerLimits(t *testing.T) {
	clock := fakeclock.New(start)
	o := newOwners(clock)
	hidden := func(name string) bool {
		others, undo, ok := o.start(name, "asks", []string{"film"})
		undo()
		return !ok || slices.Contains(others, "hidden")
	}
	// The greedy user has started the names, but cannot make the guard forget the victim.
	o.start("chosen", "greedy", []string{"film"})
	o.start("chosen", "victim", []string{"hidden"})
	o.own("shared", "greedy")
	o.own("shared", "victim")
	o.own("sure", "victim")
	for i := range 3 * maxOwnedEach {
		clock.Advance(time.Millisecond)
		o.start(fmt.Sprint("greedy", i), "greedy", []string{"film"})
	}
	if n := len(o.byUser["greedy"]); n != maxOwnedEach {
		t.Errorf("%d names of one user", n)
	}
	if !hidden("chosen") || o.allows("sure", "asks") || o.allows("shared", "greedy") || !o.allows("shared", "victim") {
		t.Error("a user has pushed out what others own")
	}
	// Neither by many items under the same name.
	for i := range 100 {
		if _, _, ok := o.start("chosen", "greedy", []string{fmt.Sprint(i)}); !ok {
			t.Fatal("no room for one's own items")
		}
	}
	if n := len(o.byName["chosen"].uses); n != maxUsesEach+1 {
		t.Errorf("%d items under one name", n)
	}
	if others, _, _ := o.start("chosen", "greedy", nil); fmt.Sprint(others) != "[hidden]" {
		t.Errorf("items of others: %v", others)
	}
	for u := range maxUses {
		_, undo, ok := o.start("crowd", fmt.Sprint("u", u), []string{"a", "b"})
		if want := u < maxUses/2; ok != want {
			t.Errorf("user %d: %t", u, ok)
		}
		if !ok {
			undo()
		}
	}
	for u := range 2 * maxOwned / maxOwnedEach {
		for i := range maxOwnedEach {
			o.own(fmt.Sprint(u, "-", i), fmt.Sprint("many", u))
		}
	}
	if len(o.byName) != maxOwned || !hidden("chosen") || o.allows("sure", "asks") {
		t.Errorf("%d names", len(o.byName))
	}
	clock.Advance(ownedAge - time.Second)
	if o.allows("sure", "asks") {
		t.Error("forgotten too early")
	}
	o.start("sure", "victim", nil) // It is still in use.
	clock.Advance(time.Second)
	o.own("late", "asks")
	if len(o.byName) != 2 || len(o.byUser) != 2 || o.allows("sure", "asks") {
		t.Errorf("%d names after a pause", len(o.byName))
	}
	clock.Advance(ownedAge)
	if !o.allows("sure", "asks") || !o.allows("late", "x") || len(o.byName) != 0 || len(o.byUser) != 0 {
		t.Errorf("%d names after a long pause", len(o.byName))
	}
}

// TestTwoUsersCannotFillTheOwners: names that both have used move to the list of
// the other one when the first forgets them.
func TestTwoUsersCannotFillTheOwners(t *testing.T) {
	o := newOwners(fakeclock.New(start))
	for i := range 20 * maxOwnedEach {
		first, second := "a", "b"
		if i/maxOwnedEach%2 == 1 {
			first, second = second, first
		}
		o.start(fmt.Sprint(i), first, []string{"x"})
		o.start(fmt.Sprint(i), second, []string{"x"})
	}
	if a, b := len(o.byUser["a"]), len(o.byUser["b"]); a > maxOwnedEach || b > maxOwnedEach || a+b != len(o.byName) {
		t.Errorf("%d and %d of %d names", a, b, len(o.byName))
	}
	o.own("new", "victim")
	if o.allows("new", "a") {
		t.Error("the victim's session is not remembered")
	}
}
