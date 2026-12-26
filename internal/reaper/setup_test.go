package reaper

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
	"github.com/anbarsaleem/passerby/internal/marker"
	"github.com/anbarsaleem/passerby/internal/testutil/fakeclock"
	"github.com/anbarsaleem/passerby/internal/testutil/fakejellyfin"
)

var start = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

type env struct {
	t      *testing.T
	fake   *fakejellyfin.Server
	clock  *fakeclock.Clock
	key    core.Secret
	client *jellyfin.Client
	admin  string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, fake: fakejellyfin.New(t), clock: fakeclock.New(start)}
	e.admin = e.fake.AddUser("alex", "pw", true)
	e.key = e.fake.AddAPIKey()
	e.client = e.newClient(core.Credential{Kind: core.CredentialAPIKey, Token: e.key})
	return e
}

func (e *env) newClient(credential core.Credential) *jellyfin.Client {
	e.t.Helper()
	client, err := jellyfin.New(jellyfin.Options{
		BaseURL: e.fake.URL(), Credential: credential, DeviceID: "test", AllowInsecure: true,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return client
}

func (e *env) reaper() *Reaper { return New(e.client, e.clock, Options{}) }

// guest adds a user whose marker expires at the given time from start.
func (e *env) guest(name string, in time.Duration, action core.ExpiryAction) string {
	e.t.Helper()
	id := e.fake.AddUser(name, "pw", false)
	e.mark(id, in, action)
	return id
}

func (e *env) mark(id string, in time.Duration, action core.ExpiryAction) {
	e.fake.EditPolicy(id, func(p *core.Policy) {
		if err := marker.Set(p, core.Marker{Expires: start.Add(in), Action: action}); err != nil {
			e.t.Error(err)
		}
	})
}

func (e *env) setTags(id string, tags ...string) {
	e.fake.EditPolicy(id, func(p *core.Policy) {
		if err := p.SetList(core.FieldBlockedTags, tags); err != nil {
			e.t.Error(err)
		}
	})
}

func (e *env) setBool(id string, field core.BoolField, value bool) {
	e.fake.EditPolicy(id, func(p *core.Policy) { p.SetBool(field, value) })
}

func (e *env) exists(id string) bool {
	_, ok := e.fake.User(id)
	return ok
}

func (e *env) disabled(id string) bool {
	u, ok := e.fake.User(id)
	disabled, err := u.Policy.IsDisabled()
	return ok && err == nil && disabled
}

func (e *env) policy(id string) string {
	e.t.Helper()
	u, _ := e.fake.User(id)
	data, err := u.Policy.JSON()
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

// count returns how many requests had this method and path prefix.
func (e *env) count(method, prefix string) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == method && strings.HasPrefix(r.Path, prefix) {
			n++
		}
	}
	return n
}

func (e *env) writes() int { return e.count("POST", "/") + e.count("DELETE", "/") }

// pass runs one pass that must not fail as a whole.
func (e *env) pass(r *Reaper) Result {
	e.t.Helper()
	res, err := r.RunOnce(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

// want compares the names in a result. Each argument lists names separated by spaces.
func (e *env) want(res Result, removed, disabled, failed, skipped string) {
	e.t.Helper()
	users := func(list []User) (names []string) {
		for _, u := range list {
			names = append(names, u.Name)
		}
		return names
	}
	var failures, skips []string
	for _, f := range res.Failed {
		failures = append(failures, f.Name)
	}
	for _, s := range res.Skipped {
		skips = append(skips, s.Name)
	}
	for _, c := range []struct {
		what string
		got  []string
		want string
	}{
		{"removed", users(res.Removed), removed}, {"disabled", users(res.Disabled), disabled},
		{"failed", failures, failed}, {"skipped", skips, skipped},
	} {
		if !slices.Equal(c.got, strings.Fields(c.want)) {
			e.t.Errorf("%s: got %q, want %q (result %+v)", c.what, c.got, c.want, res)
		}
	}
}

// hooked replaces single calls to a server.
type hooked struct {
	core.Jellyfin
	listUsers    func(context.Context) ([]core.User, error)
	getUser      func(context.Context, string) (core.User, error)
	setPolicy    func(context.Context, string, core.Policy) error
	deleteUser   func(context.Context, string) error
	listSessions func(context.Context) ([]core.Session, error)
	sendMessage  func(context.Context, string, core.Message) error
	stopPlayback func(context.Context, string) error
}

func (h *hooked) ListUsers(ctx context.Context) ([]core.User, error) {
	if h.listUsers != nil {
		return h.listUsers(ctx)
	}
	return h.Jellyfin.ListUsers(ctx)
}

func (h *hooked) GetUser(ctx context.Context, id string) (core.User, error) {
	if h.getUser != nil {
		return h.getUser(ctx, id)
	}
	return h.Jellyfin.GetUser(ctx, id)
}

func (h *hooked) SetPolicy(ctx context.Context, id string, p core.Policy) error {
	if h.setPolicy != nil {
		return h.setPolicy(ctx, id, p)
	}
	return h.Jellyfin.SetPolicy(ctx, id, p)
}

func (h *hooked) DeleteUser(ctx context.Context, id string) error {
	if h.deleteUser != nil {
		return h.deleteUser(ctx, id)
	}
	return h.Jellyfin.DeleteUser(ctx, id)
}

func (h *hooked) ListSessions(ctx context.Context) ([]core.Session, error) {
	if h.listSessions != nil {
		return h.listSessions(ctx)
	}
	return h.Jellyfin.ListSessions(ctx)
}

func (h *hooked) SendMessage(ctx context.Context, id string, m core.Message) error {
	if h.sendMessage != nil {
		return h.sendMessage(ctx, id, m)
	}
	return h.Jellyfin.SendMessage(ctx, id, m)
}

func (h *hooked) StopPlayback(ctx context.Context, id string) error {
	if h.stopPlayback != nil {
		return h.stopPlayback(ctx, id)
	}
	return h.Jellyfin.StopPlayback(ctx, id)
}
