package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

var start = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

// autoClock lets every wait pass at once.
type autoClock struct{ *fakeclock.Clock }

func (c autoClock) NewTimer(d time.Duration) core.Timer {
	t := c.Clock.NewTimer(d)
	c.Advance(d)
	return t
}

type env struct {
	fake  *fakejellyfin.Server
	clock *fakeclock.Clock
	conn  Connection
	*Service
	admin string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	fake := fakejellyfin.New(t)
	return newEnvAt(t, fake, fake.URL())
}

// newEnvAt reaches the fake through another address.
func newEnvAt(t *testing.T, fake *fakejellyfin.Server, url string) *env {
	t.Helper()
	e := &env{fake: fake, clock: fakeclock.New(start), admin: fake.AddUser("alex", "pw", true)}
	fake.AddUser("root", "pw", true) // So that admins can be demoted, as on a real server.
	fake.SetClock(e.clock.Now)
	var err error
	e.conn, err = connect(t.Context(), e.clock, config.Server{Name: "home", URL: url, ServerID: fake.Info().ID, DeviceID: "test"},
		core.Credential{Kind: core.CredentialUserToken, Token: fake.AddSession(e.admin, "cli").Token}, "v1")
	if err != nil {
		t.Fatal(err)
	}
	e.Service = New(e.conn, autoClock{e.clock})
	return e
}

// addGuest makes a managed user that expires after d.
func (e *env) addGuest(t *testing.T, name string, d time.Duration) string {
	t.Helper()
	id := e.fake.AddUser(name, "pw", false)
	e.fake.EditPolicy(id, func(p *core.Policy) { mark(p, start.Add(d)) })
	return id
}

func mark(p *core.Policy, expires time.Time) {
	if err := marker.Set(p, core.Marker{Expires: expires, Action: core.ActionDelete}); err != nil {
		panic(err)
	}
}

func setBool(f core.BoolField, v bool) func(*core.Policy) {
	return func(p *core.Policy) { p.SetBool(f, v) }
}

func (e *env) user(t *testing.T, id string) core.User {
	t.Helper()
	u, ok := e.fake.User(id)
	if !ok {
		t.Fatalf("user %s is gone", id)
	}
	return u
}

func (e *env) writes() int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method != "GET" {
			n++
		}
	}
	return n
}

func ttlOf(d string) TimeLimit { return TimeLimit{TTL: d} }

func TestFindUser(t *testing.T) {
	const a, b, c = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccc"
	users := []core.User{{ID: a, Name: "Sam"}, {ID: b, Name: "sam"}, {ID: c, Name: a}, {ID: "dd", Name: "Kim"}}
	for text, want := range map[string]string{"kim": "dd", "KIM": "dd", b: b, "BBBBBBBB-bbbb-bbbb-bbbb-bbbbbbbbbbbb": b, "ki": "", "": "", a: a} {
		u, err := findUser(users, text)
		if u.ID != want || (want == "") != errors.Is(err, core.ErrNotFound) {
			t.Errorf("%q: got %+v, %v", text, u, err)
		}
	}
	// The ID wins in any order.
	slices.Reverse(users)
	if u, err := findUser(users, a); u.ID != a {
		t.Errorf("a name won over the ID: %+v, %v", u, err)
	}
	if _, err := findUser(users, "SAM"); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), b) {
		t.Errorf("ambiguous name: %v", err)
	}
}

func TestOnlyManagedUsersCanBeChanged(t *testing.T) {
	e := newEnv(t)
	unmanaged := e.fake.AddUser("family", "pw", false)
	damaged := e.addGuest(t, "damaged", time.Hour)
	e.fake.EditPolicy(damaged, func(p *core.Policy) {
		if err := p.SetList(core.FieldBlockedTags, []string{"passerby.v9.exp=1"}); err != nil {
			panic(err)
		}
	})
	promoted := e.addGuest(t, "promoted", time.Hour)
	e.fake.EditPolicy(promoted, setBool(core.FieldIsAdministrator, true))

	before := e.writes()
	for _, id := range []string{e.admin, unmanaged, damaged, promoted} {
		if _, err := e.Extend(t.Context(), id, ttlOf("1h")); !errors.Is(err, core.ErrNotManaged) {
			t.Errorf("extend %s: %v", id, err)
		}
		if _, err := e.Revoke(t.Context(), id); !errors.Is(err, core.ErrNotManaged) {
			t.Errorf("revoke %s: %v", id, err)
		}
		if _, err := e.Unlock(t.Context(), id, true); !errors.Is(err, core.ErrNotManaged) {
			t.Errorf("unlock %s: %v", id, err)
		}
		if _, err := e.SignOut(t.Context(), id); !errors.Is(err, core.ErrNotManaged) {
			t.Errorf("sign out %s: %v", id, err)
		}
		e.user(t, id)
	}
	if n := e.writes() - before; n != 0 {
		t.Errorf("%d writes were sent", n)
	}
}

func TestPromotedAfterTheUserWasFound(t *testing.T) {
	for name, act := range map[string]func(context.Context, *env, string) error{
		"extend": func(ctx context.Context, e *env, id string) error {
			_, err := e.Extend(ctx, id, ttlOf("1h"))
			return err
		},
		"revoke": func(ctx context.Context, e *env, id string) error { _, err := e.Revoke(ctx, id); return err },
	} {
		e := newEnv(t)
		id := e.addGuest(t, "sam", time.Hour)
		before := e.writes()
		// The user list still showed an ordinary guest.
		e.fake.Before("GET", "/Users/"+id, func() { e.fake.EditPolicy(id, setBool(core.FieldIsAdministrator, true)) })
		if err := act(t.Context(), e, id); !errors.Is(err, core.ErrNotManaged) {
			t.Errorf("%s: %v", name, err)
		}
		if isAdmin, _ := e.user(t, id).Policy.IsAdministrator(); !isAdmin || e.writes() != before {
			t.Errorf("%s changed an administrator", name)
		}
	}
}

func TestChangesNeedAnAdmin(t *testing.T) {
	e := newEnv(t)
	id := e.addGuest(t, "sam", time.Hour)
	e.fake.EditPolicy(e.admin, setBool(core.FieldIsAdministrator, false))
	_, createErr := e.Create(t.Context(), CreateRequest{Name: "kim", Limit: ttlOf("1h")})
	_, extendErr := e.Extend(t.Context(), id, ttlOf("1h"))
	_, revokeErr := e.Revoke(t.Context(), id)
	for _, err := range []error{createErr, extendErr, revokeErr} {
		if !errors.Is(err, core.ErrNotAdmin) {
			t.Errorf("got %v", err)
		}
	}
	if e.writes() != 0 {
		t.Error("a write was sent")
	}
}

func TestListAndShow(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser("family", "pw", false)
	soon := e.addGuest(t, "soon", time.Hour)
	late := e.addGuest(t, "late", -time.Hour)
	done := e.addGuest(t, "done", -2*time.Hour)
	e.fake.EditPolicy(done, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: start.Add(-2 * time.Hour), Action: core.ActionDisable}); err != nil {
			panic(err)
		}
		p.SetBool(core.FieldIsDisabled, true)
	})
	damaged := e.fake.AddUser("damaged", "pw", false)
	e.fake.EditPolicy(damaged, func(p *core.Policy) {
		if err := p.SetList(core.FieldBlockedTags, []string{"PasserBy.?"}); err != nil {
			panic(err)
		}
	})
	session := e.fake.AddSession(soon, "TV")
	e.fake.Play(session.ID, e.fake.AddItem(e.fake.AddLibrary("Movies", "movies"), "Film"))

	guests, err := e.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, g := range guests {
		ids = append(ids, g.ID)
	}
	if want := []string{damaged, done, late, soon}; strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Fatalf("got %+v", guests)
	}
	if g := guests[0]; !g.Damaged || g.Overdue || !g.Expires.IsZero() {
		t.Errorf("damaged: %+v", g)
	}
	if g := guests[1]; g.Overdue || !g.Disabled {
		t.Errorf("a user who was disabled on time is not overdue: %+v", g)
	}
	if g := guests[2]; !g.Overdue || g.Left != -time.Hour {
		t.Errorf("late: %+v", g)
	}
	g := guests[3]
	if g.Overdue || g.Disabled || g.Left != time.Hour || g.OnExpiry != core.ActionDelete || g.LastActivity.IsZero() || len(g.Permissions) == 0 ||
		len(g.Sessions) != 1 || g.Sessions[0].NowPlaying == nil || g.Sessions[0].NowPlaying.Name != "Film" {
		t.Errorf("soon: %+v", g)
	}
	if g, err := e.Show(t.Context(), "DAMAGED"); err != nil || !g.Damaged {
		t.Errorf("show damaged: %+v, %v", g, err)
	}
	if _, err := e.Show(t.Context(), "family"); !errors.Is(err, core.ErrNotManaged) {
		t.Errorf("show unmanaged: %v", err)
	}
}

// unreadable adds a user whose policy could not be read to every list.
type unreadable struct {
	core.Jellyfin
	user core.User
}

func (c unreadable) ListUsers(ctx context.Context) ([]core.User, error) {
	users, err := c.Jellyfin.ListUsers(ctx)
	return append(users, c.user), err
}

func TestUserWithAnUnreadablePolicy(t *testing.T) {
	e := newEnv(t)
	good := e.addGuest(t, "sam", time.Hour)
	bad := core.User{ID: strings.Repeat("ab", 16), Name: "Kim"}
	e.client = unreadable{e.client, bad}

	guests, err := e.List(t.Context())
	if err != nil || len(guests) != 2 || guests[0].ID != bad.ID || !guests[0].Unreadable || guests[0].Damaged || guests[0].Overdue || guests[1].ID != good {
		t.Errorf("list: %+v, %v", guests, err)
	}
	for _, text := range []string{"kim", bad.ID} {
		if g, err := e.Show(t.Context(), text); err != nil || g.ID != bad.ID || !g.Unreadable || !g.Expires.IsZero() {
			t.Errorf("show %s: %+v, %v", text, g, err)
		}
		if _, err := e.Extend(t.Context(), text, ttlOf("1h")); !errors.Is(err, core.ErrNotManaged) || !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("extend %s: %v", text, err)
		}
		if _, err := e.Revoke(t.Context(), text); !errors.Is(err, core.ErrNotManaged) || !errors.Is(err, core.ErrPolicyField) {
			t.Errorf("revoke %s: %v", text, err)
		}
	}
	if _, err := e.Create(t.Context(), CreateRequest{Name: "KIM", Limit: ttlOf("1h")}); err == nil || !strings.Contains(err.Error(), "taken") {
		t.Errorf("create: %v", err)
	}
	if n := e.writes(); n != 0 {
		t.Errorf("%d writes were sent", n)
	}
}
