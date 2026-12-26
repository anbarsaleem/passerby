package reaper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

func TestPassDisablesOrDeletesExpiredUsers(t *testing.T) {
	e := newEnv(t)
	second := e.guest("second", -time.Minute, core.ActionDelete)
	first := e.guest("first", -time.Hour, core.ActionDelete)
	kept := e.guest("kept", 0, core.ActionDisable)
	later := e.guest("later", time.Hour, core.ActionDelete)
	e.guest("latest", 2*time.Hour, core.ActionDelete)
	before := e.policy(kept)

	r := e.reaper()
	res := e.pass(r)
	e.want(res, "first second", "kept", "", "")
	if !res.NextExpiry.Equal(start.Add(time.Hour)) {
		t.Errorf("next expiry: %v", res.NextExpiry)
	}
	if e.exists(first) || e.exists(second) || !e.exists(later) || !e.exists(kept) {
		t.Error("the wrong users were deleted")
	}
	var was, is map[string]any
	if json.Unmarshal([]byte(before), &was) != nil || json.Unmarshal([]byte(e.policy(kept)), &is) != nil {
		t.Fatal("bad policy")
	}
	was["IsDisabled"] = true
	if fmt.Sprint(was) != fmt.Sprint(is) {
		t.Errorf("more than IsDisabled changed:\n%v\n%v", was, is)
	}

	writes, reads := e.writes(), e.count("GET", "/Users/")
	for range 3 {
		e.want(e.pass(r), "", "", "", "")
	}
	if e.writes() != writes || e.count("GET", "/Users/") != reads {
		t.Error("later passes did something about a user who is finished")
	}
}

func TestNeverTouchedInAHundredPasses(t *testing.T) {
	e := newEnv(t)
	expired := fmt.Sprintf("jellyttl.v1.exp=%d.act=delete.by=", start.Add(-time.Hour).Unix())
	ids := map[string]string{"admin": e.admin}
	add := func(name string, tags ...string) {
		ids[name] = e.fake.AddUser(name, "pw", false)
		e.setTags(ids[name], tags...)
	}
	add("no marker")
	add("ordinary tag", "horror")
	add("malformed", "jellyttl.v1.exp=soon.act=delete.by=")
	add("unknown action", strings.Replace(expired, "delete", "explode", 1))
	add("upper case", strings.ToUpper(expired))
	add("duplicate", expired, expired+"x")
	add("future version", strings.Replace(expired, "v1", "v2", 1))
	add("not expired", fmt.Sprintf("jellyttl.v1.exp=%d.act=delete.by=", start.Add(time.Second).Unix()))
	ids["admin with marker"] = e.fake.AddUser("boss", "pw", true)
	e.setTags(ids["admin with marker"], expired)

	before := map[string]string{}
	for name, id := range ids {
		before[name] = e.policy(id)
	}
	r := e.reaper()
	for range 100 {
		res := e.pass(r)
		e.want(res, "", "", "", "boss")
		if len(res.Malformed) != 5 {
			t.Fatalf("malformed: %+v", res.Malformed)
		}
	}
	for name, id := range ids {
		if after := e.policy(id); after != before[name] {
			t.Errorf("%s: the policy changed:\n%s\n%s", name, before[name], after)
		}
	}
	if n := e.writes(); n != 0 {
		t.Errorf("%d requests that change something were sent", n)
	}
}

func TestUnreadablePolicyIsNotActedOn(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 0, core.ActionDelete)
	for _, field := range []string{"IsAdministrator", "IsDisabled", "BlockedTags"} {
		server := &hooked{Jellyfin: e.client}
		damage := func(u core.User) core.User {
			var fields map[string]json.RawMessage
			if u.ID != id || json.Unmarshal([]byte(e.policy(id)), &fields) != nil {
				return u
			}
			delete(fields, field)
			data, _ := json.Marshal(fields)
			u.Policy, _ = core.ParsePolicy(data)
			return u
		}
		server.getUser = func(ctx context.Context, id string) (core.User, error) {
			u, err := e.client.GetUser(ctx, id)
			return damage(u), err
		}
		res := e.pass(New(server, e.clock, Options{}))
		e.want(res, "", "", "sam", "")

		server.listUsers = func(ctx context.Context) ([]core.User, error) {
			users, err := e.client.ListUsers(ctx)
			for i := range users {
				users[i] = damage(users[i])
			}
			return users, err
		}
		res = e.pass(New(server, e.clock, Options{}))
		if len(res.Failed)+len(res.Malformed) != 1 || len(res.Removed)+len(res.Disabled) != 0 {
			t.Errorf("%s missing: %+v", field, res)
		}
	}
	if n := e.count("DELETE", "/") + e.count("POST", "/Users"); n != 0 {
		t.Errorf("%d writes", n)
	}
}

// Each change lands just before the reaper reads the user again.
func TestChangeDuringThePassWins(t *testing.T) {
	changes := map[string]func(e *env, id string){
		"extended": func(e *env, id string) {
			e.mark(id, time.Hour, core.ActionDelete)
			e.setBool(id, core.FieldIsDisabled, false)
		},
		"extended but still disabled": func(e *env, id string) { e.mark(id, time.Hour, core.ActionDelete) },
		"marker removed":              func(e *env, id string) { e.setTags(id) },
		"marker damaged":              func(e *env, id string) { e.setTags(id, "jellyttl.v1.oops") },
		"promoted to admin":           func(e *env, id string) { e.setBool(id, core.FieldIsAdministrator, true) },
	}
	for name, change := range changes {
		t.Run(name+" before the disable", func(t *testing.T) {
			e := newEnv(t)
			id := e.guest("sam", 0, core.ActionDelete)
			after := ""
			e.fake.Before("GET", "/Users/*", func() { change(e, id); after = e.policy(id) })
			res := e.pass(e.reaper())
			e.want(res, "", "", "", "sam")
			if e.policy(id) != after || e.count("POST", "/Users") != 0 || e.count("DELETE", "/") != 0 {
				t.Error("the user was changed")
			}
			if strings.HasPrefix(name, "extended") && !res.NextExpiry.Equal(start.Add(time.Hour)) {
				t.Errorf("next expiry: %v", res.NextExpiry)
			}
		})
		t.Run(name+" between disable and delete", func(t *testing.T) {
			e := newEnv(t)
			id := e.guest("sam", 0, core.ActionDelete)
			after := ""
			e.fake.Before("POST", "/Users/*/Policy", func() {
				e.fake.Before("GET", "/Users/*", func() { change(e, id); after = e.policy(id) })
			})
			e.want(e.pass(e.reaper()), "", "sam", "", "sam")
			if !e.exists(id) || e.policy(id) != after || e.count("DELETE", "/") != 0 {
				t.Error("the user was changed or deleted")
			}
		})
	}
}

func TestExtensionWhileOthersAreBeingDeletedWins(t *testing.T) {
	e := newEnv(t)
	const guests = 2*workers + 1 // Some still wait when the first deletion runs.
	for i := range guests {
		e.guest(fmt.Sprintf("guest%d", i), 0, core.ActionDelete)
	}
	var mu sync.Mutex
	reads := map[string]int{}
	extended := ""
	server := &hooked{Jellyfin: e.client}
	server.getUser = func(ctx context.Context, id string) (core.User, error) {
		mu.Lock()
		reads[id]++
		mu.Unlock()
		return e.client.GetUser(ctx, id)
	}
	server.deleteUser = func(ctx context.Context, id string) error {
		mu.Lock()
		for other, n := range reads {
			if extended == "" && n == 1 { // Disabled, but not read again for the removal.
				extended = other
				e.mark(other, time.Hour, core.ActionDelete)
			}
		}
		mu.Unlock()
		return e.client.DeleteUser(ctx, id)
	}
	res := e.pass(New(server, e.clock, Options{}))
	if !e.exists(extended) || len(res.Removed) != guests-1 || len(res.Skipped) != 1 {
		t.Errorf("extended %q, got %+v", extended, res)
	}
}

func TestDeleteNeedsADisabledUserAndADeleteMarker(t *testing.T) {
	for name, c := range map[string]struct {
		change          func(e *env, id string)
		failed, skipped string
	}{
		"enabled again":     {func(e *env, id string) { e.setBool(id, core.FieldIsDisabled, false) }, "sam", ""},
		"action is disable": {func(e *env, id string) { e.mark(id, 0, core.ActionDisable) }, "", "sam"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.guest("sam", 0, core.ActionDelete)
			e.fake.Before("POST", "/Users/*/Policy", func() {
				e.fake.Before("GET", "/Users/*", func() { c.change(e, id) })
			})
			e.want(e.pass(e.reaper()), "", "sam", c.failed, c.skipped)
			if !e.exists(id) {
				t.Error("the user was deleted")
			}
		})
	}
}

func TestAnswerAboutAnotherUserIsRefused(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 0, core.ActionDelete)
	other := e.guest("kim", 0, core.ActionDelete)
	server := &hooked{Jellyfin: e.client}
	server.getUser = func(ctx context.Context, _ string) (core.User, error) { return e.client.GetUser(ctx, other) }
	res := e.pass(New(server, e.clock, Options{}))
	if !e.exists(id) || e.disabled(id) || len(res.Failed) != 1 {
		t.Errorf("got %+v", res)
	}
}

func TestEveryoneIsDisabledBeforeAnyoneIsDeleted(t *testing.T) {
	e := newEnv(t)
	for i := range 10 {
		e.guest(fmt.Sprintf("guest%d", i), 0, core.ActionDelete)
	}
	e.pass(e.reaper())
	policies := 0
	for _, r := range e.fake.Requests() {
		if strings.HasSuffix(r.Path, "/Policy") {
			policies++
		}
		if r.Method == "DELETE" && policies != 10 {
			t.Fatalf("a user was deleted after only %d of 10 were disabled", policies)
		}
	}
	if n := e.count("DELETE", "/Users/"); n != 10 {
		t.Errorf("%d deletions", n)
	}
}

func TestOneFailureDoesNotStopTheOthers(t *testing.T) {
	for name, c := range map[string]struct {
		method, path              string
		status                    int
		removed, disabled, failed string
	}{
		"policy write fails":            {"POST", "/Users/*/Policy", 500, "kim", "", "sam"},
		"delete fails after disable":    {"DELETE", "/Users/*", 500, "kim", "sam", "sam"},
		"read fails":                    {"GET", "/Users/*", 500, "kim", "", "sam"},
		"proxy answers a read with 404": {"GET", "/Users/*", 404, "kim", "", "sam"},
		"proxy answers a write 404":     {"POST", "/Users/*/Policy", 404, "kim", "", "sam"},
		"proxy answers a delete 404":    {"DELETE", "/Users/*", 404, "kim", "sam", "sam"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			sam := e.guest("sam", -time.Hour, core.ActionDelete)
			kim := e.guest("kim", 0, core.ActionDelete)
			e.fake.Fail(c.method, strings.Replace(c.path, "*", sam, 1), c.status)
			r := e.reaper()
			e.want(e.pass(r), c.removed, c.disabled, c.failed, "")
			if !e.exists(sam) || e.exists(kim) || e.disabled(sam) != (c.disabled != "") {
				t.Error("the wrong state after the failure")
			}
			e.want(e.pass(r), "sam", "", "", "")
			if e.exists(sam) {
				t.Error("the next pass did not finish the job")
			}
		})
	}
}

func TestLostAnswers(t *testing.T) {
	for _, method := range []string{"DELETE", "POST"} {
		e := newEnv(t)
		id := e.guest("sam", 0, core.ActionDelete)
		path := "/Users/*"
		if method == "POST" {
			path += "/Policy"
		}
		e.fake.DropAnswer(method, path)
		r := e.reaper()
		if res := e.pass(r); len(res.Failed) != 1 || len(res.Removed) != 0 {
			t.Errorf("%s: got %+v", method, res)
		}
		if res := e.pass(r); len(res.Failed) != 0 || e.exists(id) {
			t.Errorf("%s: the second pass gave %+v", method, res)
		}
	}
}

func TestUserDeletedBySomeoneElse(t *testing.T) {
	for _, c := range []struct{ method, path, removed, skipped string }{
		{"GET", "/Users/*", "", "sam"},
		{"POST", "/Users/*/Policy", "", "sam"},
		{"DELETE", "/Users/*", "sam", ""},
	} {
		e := newEnv(t)
		id := e.guest("sam", 0, core.ActionDelete)
		e.fake.Before(c.method, c.path, func() { e.fake.RemoveUser(id) })
		e.want(e.pass(e.reaper()), c.removed, "", "", c.skipped)
	}
}

func TestTwoReapersAtOnce(t *testing.T) {
	e := newEnv(t)
	for i := range 20 {
		e.guest(fmt.Sprintf("guest%d", i), 0, core.ActionDelete)
	}
	stays := e.guest("stays", time.Hour, core.ActionDelete)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			res, err := e.reaper().RunOnce(t.Context())
			if err != nil || len(res.Failed) != 0 {
				t.Errorf("got %+v, %v", res, err)
			}
		})
	}
	wg.Wait()
	users, err := e.client.ListUsers(t.Context())
	if err != nil || len(users) != 2 || !e.exists(stays) || !e.exists(e.admin) {
		t.Errorf("%d users are left, %v", len(users), err)
	}
}

func TestGuestIsLockedOutAfterAPass(t *testing.T) {
	for _, action := range []core.ExpiryAction{core.ActionDelete, core.ActionDisable} {
		e := newEnv(t)
		id := e.guest("sam", 0, action)
		token := e.fake.AddSession(id, "tv").Token
		guest := e.newClient(core.Credential{Kind: core.CredentialUserToken, Token: token})
		if _, err := guest.ListUsers(t.Context()); err != nil {
			t.Fatalf("%s: the token must work before the pass: %v", action, err)
		}
		if _, err := guest.SignInWithPassword(t.Context(), "sam", core.NewSecret("pw")); err != nil {
			t.Fatalf("%s: sign-in must work before the pass: %v", action, err)
		}
		e.pass(e.reaper())
		if _, err := guest.ListUsers(t.Context()); !errors.Is(err, core.ErrUnauthorized) {
			t.Errorf("%s: old token: %v", action, err)
		}
		_, err := guest.SignInWithPassword(t.Context(), "sam", core.NewSecret("pw"))
		if !errors.Is(err, core.ErrUnauthorized) && !errors.Is(err, core.ErrForbidden) {
			t.Errorf("%s: new sign-in: %v", action, err)
		}
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	e := newEnv(t)
	id := e.guest("sam", 0, core.ActionDelete)
	e.guest("kim", 0, core.ActionDisable)
	e.fake.AddSession(id, "tv")
	e.want(e.pass(New(e.client, e.clock, Options{DryRun: true})), "sam", "kim", "", "")
	if n := e.writes(); n != 0 {
		t.Errorf("%d requests that change something were sent", n)
	}
}

func TestSlowUserDoesNotHoldUpTheOthers(t *testing.T) {
	e := newEnv(t)
	slow := e.guest("slow", -time.Hour, core.ActionDisable)
	const others = 10
	var done sync.WaitGroup
	done.Add(others)
	for i := range others {
		e.guest(fmt.Sprintf("guest%d", i), 0, core.ActionDisable)
	}
	server := &hooked{Jellyfin: e.client}
	server.setPolicy = func(ctx context.Context, id string, p core.Policy) error {
		if id == slow {
			done.Wait() // The test hangs here if the others have to queue behind.
		} else {
			defer done.Done()
		}
		return e.client.SetPolicy(ctx, id, p)
	}
	if res := e.pass(New(server, e.clock, Options{})); len(res.Disabled) != others+1 {
		t.Errorf("got %+v", res)
	}
}

func TestUnreadableUserDoesNotStopTheOthers(t *testing.T) {
	e := newEnv(t)
	broken := e.guest("broken", 0, core.ActionDelete)
	e.guest("sam", 0, core.ActionDelete)
	before := e.policy(broken)
	var logged bytes.Buffer
	server := &hooked{Jellyfin: e.client}
	server.listUsers = func(ctx context.Context) ([]core.User, error) {
		users, err := e.client.ListUsers(ctx)
		for i := range users {
			if users[i].ID == broken {
				users[i].Policy = core.Policy{} // As the client reports it.
			}
		}
		return users, err
	}
	r := New(server, e.clock, Options{Log: slog.New(slog.NewTextHandler(&logged, nil))})
	removed := "sam"
	for range 3 {
		res := e.pass(r)
		e.want(res, removed, "", "", "")
		if len(res.Malformed) != 1 || res.Malformed[0].ID != broken {
			t.Errorf("malformed: %+v", res.Malformed)
		}
		removed = ""
	}
	if e.policy(broken) != before || e.count("GET", "/Users/"+broken) != 0 {
		t.Error("the unreadable user was touched")
	}
	if n := strings.Count(logged.String(), "unreadable policy"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, logged.String())
	}
}

func TestRemovalsHaveATimeLimitTogether(t *testing.T) {
	e := newEnv(t)
	var names []string
	for i := range 2 * workers { // More than can even be started.
		names = append(names, fmt.Sprintf("guest%d", i))
		e.guest(names[i], time.Duration(i-100)*time.Second, core.ActionDelete)
	}
	all := strings.Join(names, " ")
	hang := true
	server := &hooked{Jellyfin: e.client}
	server.deleteUser = func(ctx context.Context, id string) error {
		if hang {
			<-ctx.Done()
			return ctx.Err()
		}
		return e.client.DeleteUser(ctx, id)
	}
	r := New(server, e.clock, Options{})
	r.removeLimit = 100 * time.Millisecond
	for range 2 { // In the second pass they are disabled already.
		began := time.Now()
		res := e.pass(r)
		if took := time.Since(began); took > 3*time.Second {
			t.Errorf("the pass took %v", took)
		}
		e.want(res, "", all, all, "")
		for _, f := range res.Failed {
			if !errors.Is(f.Err, errOutOfTime) {
				t.Errorf("%s: %v", f.Name, f.Err)
			}
		}
	}
	hang = false
	r.removeLimit = removeLimit
	e.want(e.pass(r), all, "", "", "")
}

func TestHangingRemovalsDoNotStarveTheOthers(t *testing.T) {
	e := newEnv(t)
	stuck := map[string]bool{}
	for i := range workers { // They expired first and take every worker.
		stuck[e.guest(fmt.Sprintf("stuck%d", i), time.Duration(i-100)*time.Second, core.ActionDelete)] = true
	}
	sam := e.guest("sam", 0, core.ActionDelete)
	server := &hooked{Jellyfin: e.client}
	server.deleteUser = func(ctx context.Context, id string) error {
		if stuck[id] {
			<-ctx.Done()
			return ctx.Err()
		}
		return e.client.DeleteUser(ctx, id)
	}
	r := New(server, e.clock, Options{})
	r.removeLimit = 100 * time.Millisecond
	for range 50 {
		e.pass(r)
		if _, ok := e.fake.User(sam); !ok {
			return
		}
	}
	t.Error("sam never got their turn")
}
