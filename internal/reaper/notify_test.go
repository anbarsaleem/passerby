package reaper

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestNoticeReachesOnlyExpiredUsersDevices(t *testing.T) {
	e := newEnv(t)
	item := e.fake.AddItem(e.fake.AddLibrary("Movies", "movies"), "A film")
	other := e.fake.AddUser("other", "pw", false)
	sam := e.guest("sam", 0, core.ActionDelete)
	mine := e.fake.AddSession(sam, "tv")
	mine2 := e.fake.AddSession(sam, "phone")
	theirs := e.fake.AddSession(other, "tv")
	e.fake.AddSession("", "script")
	e.fake.Play(mine.ID, item)
	e.fake.Play(theirs.ID, item)

	e.pass(e.reaper())
	for _, s := range []string{mine.ID, mine2.ID} {
		if e.count("POST", "/Sessions/"+s+"/Message") != 1 || e.count("POST", "/Sessions/"+s+"/Playing/Stop") != 1 {
			t.Error("a device was not told")
		}
	}
	if n := e.count("POST", "/Sessions/"); n != 4 {
		t.Errorf("%d session commands were sent, want 4", n)
	}
	if n := e.count("DELETE", "/Videos"); n != 0 {
		t.Error("StopEncoding was called")
	}
	for i, r := range e.fake.Requests() {
		if r.Path == "/Users/"+sam && i < 6 {
			t.Error("the user lost access before the notice")
		}
	}
}

// The calls ignore even their context, which is worse than any real client.
func TestHangingNoticesDoNotDelayTheDisable(t *testing.T) {
	for _, hang := range []string{"list", "message", "stop"} {
		t.Run(hang, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			const guests = 40
			for i := range guests {
				e.fake.AddSession(e.guest(fmt.Sprintf("guest%d", i), 0, core.ActionDisable), "tv")
			}
			forever := make(chan struct{})
			t.Cleanup(func() { close(forever) })
			server := &hooked{Jellyfin: e.client}
			switch hang {
			case "list":
				server.listSessions = func(context.Context) ([]core.Session, error) { <-forever; return nil, nil }
			case "message":
				server.sendMessage = func(context.Context, string, core.Message) error { <-forever; return nil }
			case "stop":
				server.stopPlayback = func(context.Context, string) error { <-forever; return nil }
			}
			began := time.Now()
			res := e.pass(New(server, e.clock, Options{}))
			if took := time.Since(began); took > 5*time.Second || len(res.Disabled) != guests {
				t.Errorf("%d of %d were disabled in %v", len(res.Disabled), guests, took)
			}
		})
	}
}

func TestFailedNoticesAreIgnored(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 0, core.ActionDelete)
	e.fake.AddSession(id, "tv")
	e.fake.Fail("POST", "/Sessions/*/Message", 500)
	e.fake.Fail("POST", "/Sessions/*/Playing/Stop", 500)
	e.want(e.pass(e.reaper()), "sam", "", "", "")
}
