package service

import (
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/reaper"
	"github.com/anbarsaleem/jellyttl/internal/testutil/fakeclock"
)

// noticeEnv drives notices without a service, one pass at a time.
type noticeEnv struct {
	*testing.T
	chat  *chat
	n     *notices
	clock *fakeclock.Clock
	log   *buffer
	// clocks is what every pass finds.
	clocks app.ClockCheck
}

func newNoticeEnv(t *testing.T) *noticeEnv {
	e := &noticeEnv{T: t, clock: fakeclock.New(start), log: &buffer{}, clocks: app.ClockCheck{Known: true}}
	var hook *Webhook
	e.chat, hook = newChat(t)
	e.n = newNotices(e.clock, slog.New(slog.NewTextHandler(e.log, nil)))
	e.n.setWebhook(hook)
	t.Cleanup(func() {
		e.n.close()
		if strings.Contains(e.log.String(), hookSecret) || strings.Contains(e.log.String(), e.chat.http.URL) {
			t.Errorf("the webhook address was logged:\n%s", e.log)
		}
	})
	return e
}

// pass reports a pass after d and returns the messages it caused.
func (e *noticeEnv) pass(d time.Duration, res reaper.Result, err error) []string {
	e.Helper()
	e.clock.Advance(d)
	e.n.update(res, err, e.clocks)
	e.n.sending.Wait()
	return e.chat.take()
}

func (e *noticeEnv) want(got []string, want ...string) {
	e.Helper()
	if len(got) != len(want) {
		e.Fatalf("got messages %q, want %d", got, len(want))
	}
	for i := range want {
		contains(e.T, got[i], want[i])
	}
}

func failed(users ...reaper.User) reaper.Result {
	var res reaper.Result
	for _, u := range users {
		res.Failed = append(res.Failed, reaper.Failure{User: u, Err: errors.New("no")})
	}
	return res
}

var sam = reaper.User{ID: "a1", Name: "sam"}

func TestTroubleIsToldAfterFiveMinutesAndWhenOver(t *testing.T) {
	e := newNoticeEnv(t)
	down := fmt.Errorf("%w: connection failed", core.ErrUnavailable)
	e.want(e.pass(0, reaper.Result{}, down))
	e.want(e.pass(5*time.Minute-1, reaper.Result{}, down))
	e.want(e.pass(1, reaper.Result{}, down), "the server is unavailable: connection failed")
	e.want(e.pass(time.Minute, reaper.Result{}, down))
	e.want(e.pass(time.Minute, reaper.Result{}, nil))
	e.want(e.pass(5*time.Minute-1, reaper.Result{}, nil))
	e.want(e.pass(1, reaper.Result{}, nil), "being removed again. (since 2030-01-02 03:07 UTC)")
	e.want(e.pass(24*time.Hour, reaper.Result{}, nil))
}

func TestShortTroubleIsNotTold(t *testing.T) {
	e := newNoticeEnv(t)
	for range 20 {
		e.want(e.pass(3*time.Minute, reaper.Result{}, core.ErrUnavailable))
		e.want(e.pass(time.Minute, reaper.Result{}, nil))
	}
}

func TestAProblemThatComesBackIsReportedAtOnce(t *testing.T) {
	e := newNoticeEnv(t)
	fine := reaper.Result{}
	e.want(e.pass(0, failed(sam), nil), "sam")
	e.want(e.pass(time.Minute, fine, nil))
	e.want(e.pass(time.Minute, failed(sam), nil)) // Never told that it was over.
	e.want(e.pass(time.Minute, fine, nil))
	e.want(e.pass(quietDelay, fine, nil), "No expired user is left")
	e.want(e.pass(time.Minute, failed(sam), nil), "sam")

	// It flaps, so the next good news needs an hour of quiet.
	e.want(e.pass(time.Minute, fine, nil))
	e.want(e.pass(time.Hour-1, fine, nil))
	e.want(e.pass(1, fine, nil), "No expired user is left")
	// After a long time it is an ordinary problem again.
	e.want(e.pass(2*time.Hour, failed(sam), nil), "sam")
	e.want(e.pass(time.Minute, fine, nil))
	e.want(e.pass(quietDelay, fine, nil), "No expired user is left")
}

func TestFlappingIsBoundedAndNeverEndsOnGoodNews(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 30 {
		e := newNoticeEnv(t)
		var sent []time.Time
		last := ""
		bad, left := false, 0
		for range 24 * 60 {
			if left == 0 {
				bad, left = !bad, 1+random.IntN([]int{3, 12, 90}[random.IntN(3)])
			}
			left--
			res := reaper.Result{}
			if bad {
				res = failed(reaper.User{ID: fmt.Sprint(random.IntN(2)), Name: "sam"})
			}
			for _, text := range e.pass(time.Minute, res, nil) {
				last = text
				sent = append(sent, e.clock.Now())
			}
			if bad && !strings.Contains(last, "Could not remove") {
				t.Fatalf("users cannot be removed, but the last message is %q", last)
			}
		}
		for i := 3; i < len(sent); i++ {
			if sent[i].Sub(sent[i-3]) < time.Hour {
				t.Fatalf("four messages within an hour: %v", sent[i-3:i+1])
			}
		}
	}
}

func TestRefusedEndIsSentAgain(t *testing.T) {
	e := newNoticeEnv(t)
	e.want(e.pass(0, failed(sam), nil), "sam")
	e.chat.setAnswer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	e.pass(time.Minute, reaper.Result{}, nil)
	e.pass(quietDelay, reaper.Result{}, nil)
	if n := e.chat.count(); n != 2 {
		t.Fatalf("%d calls", n)
	}
	e.chat.setAnswer(nil)
	e.want(e.pass(time.Minute-1, reaper.Result{}, nil))
	e.want(e.pass(1, reaper.Result{}, nil), "No expired user is left")
}

func TestClockTroubleIsTold(t *testing.T) {
	for want, clock := range map[string]app.ClockCheck{
		"does not report its time": {},
		"clock is 2m0s ahead of":   {Known: true, Ahead: 2 * time.Minute},
		"clock is 1m0s behind":     {Known: true, Ahead: -time.Minute},
	} {
		e := newNoticeEnv(t)
		e.clocks = clock
		e.want(e.pass(0, reaper.Result{}, nil))
		e.want(e.pass(5*time.Minute, reaper.Result{}, nil), want)
		e.want(e.pass(time.Minute, reaper.Result{}, nil))
		e.clocks = app.ClockCheck{Known: true, Ahead: 59 * time.Second}
		e.want(e.pass(time.Minute, reaper.Result{}, nil))
		e.want(e.pass(4*time.Minute, reaper.Result{}, core.ErrUnavailable)) // Says nothing about clocks.
		e.want(e.pass(5*time.Minute-1, reaper.Result{}, nil))
		e.want(e.pass(1, reaper.Result{}, nil), "agree again")
	}
}

func TestUsersAreToldAtOnceWithTheirIDs(t *testing.T) {
	e := newNoticeEnv(t)
	res := failed(sam)
	res.Malformed = []reaper.User{{ID: "b2", Name: "kim"}}
	e.want(e.pass(0, res, nil), "", "")
	e.want(e.pass(time.Minute, res, nil))
	e.want(e.pass(2*time.Hour, res, nil)) // Nothing new.
	res = failed(sam, reaper.User{ID: "c3", Name: "lee"})
	res.Malformed = []reaper.User{{ID: "b2", Name: "kim"}}
	e.want(e.pass(time.Minute, res, nil), "sam (ID a1), lee (ID c3)")
	e.want(e.pass(time.Minute, reaper.Result{}, core.ErrUnavailable)) // Says nothing about users.
	e.want(e.pass(2*time.Hour, res, core.ErrUnavailable), "not being removed")
	e.want(e.pass(24*time.Hour, res, nil), "", "") // Reminders.
	e.want(e.pass(quietDelay, res, nil), "being removed again")
}

func TestNamesCannotMentionAnyone(t *testing.T) {
	e := newNoticeEnv(t)
	got := e.pass(0, failed(
		reaper.User{ID: "a1", Name: "@everyone"}, reaper.User{ID: "b2", Name: "<!channel> <@123> <@&9>"},
		reaper.User{ID: "c3", Name: "[x](https://example.com/y) `*_~|"}), nil)
	e.want(got, "(at)everyone (ID a1)")
	if text := strings.TrimPrefix(got[0], "jellyttl: "); strings.ContainsAny(text, "@<>&[]`*_~|/") {
		t.Errorf("unsafe message %q", text)
	}
}

func TestLongMessagesAreCut(t *testing.T) {
	e := newNoticeEnv(t)
	var users []reaper.User
	for range 50 {
		users = append(users, reaper.User{ID: strings.Repeat("f", 64), Name: strings.Repeat("@", 64)})
	}
	got := e.pass(0, failed(users...), nil)
	e.want(got, "jellyttl: ")
	if n := len([]rune(got[0])); n > maxMessage {
		t.Errorf("%d characters", n)
	}
	if text, _ := listUsers(users); !strings.HasSuffix(text, "and 40 more") {
		t.Errorf("got %q", text)
	}
}

func TestRefusedMessageIsSentAgain(t *testing.T) {
	e := newNoticeEnv(t)
	e.chat.setAnswer(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, hookSecret, http.StatusInternalServerError)
	})
	e.pass(0, failed(sam), nil)
	e.pass(time.Minute-1, failed(sam), nil)
	if n := e.chat.count(); n != 1 {
		t.Fatalf("%d calls within a minute", n)
	}
	e.pass(1, failed(sam), nil)
	e.chat.setAnswer(nil)
	e.want(e.pass(time.Minute, failed(sam), nil))
	e.want(e.pass(time.Minute, failed(sam), nil), "sam")
	contains(t, e.log.String(), "could not be delivered", "HTTP status 500")
}

func TestUnansweredMessageCountsAsSent(t *testing.T) {
	e := newNoticeEnv(t)
	e.n.webhook.timeout = 50 * time.Millisecond
	e.chat.setAnswer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	e.pass(0, failed(sam), nil)
	e.chat.setAnswer(nil)
	e.want(e.pass(time.Hour-1, failed(sam), nil))
	e.want(e.pass(1, failed(sam), nil), "sam")
}

func TestRedirectIsNotFollowed(t *testing.T) {
	e := newNoticeEnv(t)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") }))
	defer other.Close()
	for _, code := range []int{302, 307} {
		e.chat.setAnswer(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+"/"+hookSecret, code) })
		e.pass(time.Hour, failed(sam), nil)
		contains(t, e.log.String(), fmt.Sprintf("HTTP status %d", code))
	}
}

func TestWebhookAddressRules(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://chat.example.com/x": true,
		"http://127.0.0.1/x":         true,
		"http://[::1]/x":             true,
		"http://10.1.2.3/x":          true,
		"http://chat.lan/x":          true, // The address behind the name is checked later.
		"http://203.0.113.5/x":       false,
		"http://[2001:db8::1]/x":     false,
		"ftp://10.1.2.3/x":           false,
		"https://":                   false,
		"hunter2":                    false,
		"https://%zz/hunter2":        false,
	} {
		_, err := NewWebhook(core.NewSecret(address))
		if (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the address: %v", err)
		}
	}
}

func TestPlainHTTPNameMustLeadToAPrivateAddress(t *testing.T) {
	hook, err := NewWebhook(core.NewSecret("http://chat.example.com/" + hookSecret))
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := hook.client.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil {
		t.Fatal("a proxy would hide the address")
	}
	// The dialer sees the address after the name was looked up.
	if _, err := transport.DialContext(t.Context(), "tcp", "203.0.113.5:80"); !errors.Is(err, errPublicHTTP) {
		t.Errorf("got %v", err)
	}
}

func TestConnectionErrorsDoNotShowTheAddress(t *testing.T) {
	hook, err := NewWebhook(core.NewSecret("http://127.0.0.1:1/" + hookSecret))
	if err != nil {
		t.Fatal(err)
	}
	if err := hook.send(t.Context(), "x"); err == nil || strings.Contains(err.Error(), hookSecret) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("got %v", err)
	}
}

func TestHangingWebhookDoesNotDelayAPass(t *testing.T) {
	e := newEnv(t)
	c, hook := newChat(t)
	e.webhook = hook
	c.setAnswer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	bad := e.fake.AddUser("damaged", "pw", false)
	e.fake.EditPolicy(bad, func(p *core.Policy) {
		if err := p.SetList(core.FieldBlockedTags, []string{"jellyttl.v1.damaged"}); err != nil {
			t.Error(err)
		}
	})
	guest := e.guest("sam", 15*time.Second)
	cancel, wait := e.start()
	e.clock.WaitForTimers(t, 1)
	eventually(t, "a call to the webhook", func() bool { return c.count() == 1 })

	began := time.Now()
	e.step(15 * time.Second)
	if e.exists(guest) {
		t.Error("the guest is still there")
	}
	cancel()
	if err := wait(); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > webhookTimeout/2 {
		t.Errorf("the pass and the stop took %v", took)
	}
	if strings.Contains(e.log.String(), hookSecret) {
		t.Error("the webhook address was logged")
	}
}

func TestServiceTellsAboutAnOutageAtTheStart(t *testing.T) {
	e := newEnv(t)
	c, hook := newChat(t)
	e.webhook = hook
	e.door.SetTarget("")
	e.start()
	e.clock.WaitForTimers(t, 1)
	for range 10 {
		e.step(time.Minute)
	}
	eventually(t, "one message", func() bool { return c.count() == 1 })
	contains(t, strings.Join(c.take(), "\n"), "not being removed", "unavailable")
}

func TestHealthTroubleIsToldAgainAfterUnansweredGoodNews(t *testing.T) {
	e := newNoticeEnv(t)
	fine := reaper.Result{}
	e.n.setHealth(true)
	e.pass(0, fine, nil)
	e.want(e.pass(troubleDelay, fine, nil), "Health checks are not answered")
	e.n.setHealth(false)
	e.n.webhook.timeout = 50 * time.Millisecond
	e.chat.setAnswer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	e.pass(quietDelay, fine, nil)
	e.chat.setAnswer(nil)
	e.n.setHealth(true)
	e.want(e.pass(troubleDelay, fine, nil), "Health checks are not answered")
}
