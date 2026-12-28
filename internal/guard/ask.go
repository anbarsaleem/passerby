package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/marker"
)

const (
	askTimeout = 5 * time.Second
	maxAnswer  = 8 << 20
)

// caller is who a token belongs to. The zero value is nobody.
type caller struct {
	valid  bool
	id     string // Empty for an API key.
	key    bool
	admin  bool
	guest  bool
	liveTV bool
	// downloads is the permission of the policy. Only guests are held to it here.
	downloads bool
	// expires is zero for everyone but a guest whose marker can be read.
	expires time.Time
	asked   time.Time
}

// user tells users apart. An API key counts as one of its own.
func (c caller) user(token string) string {
	if c.key {
		key := keyOf(token)
		return string(key[:])
	}
	return c.id
}

func (c caller) approved() bool { return c.valid }

func (c caller) expired(now time.Time) bool { return !c.expires.IsZero() && !now.Before(c.expires) }

// item is what a caller may do with an item. The zero value is nothing.
type item struct {
	visible bool
	channel bool // Live TV, whose sources are not items.
	invalid bool // The token itself was refused.
}

func (i item) approved() bool { return i.visible }

// credential is all that a check says about the client.
type credential struct {
	token string
	from  netip.Addr // Some users may only sign in from the local network.
}

func callerKey(c credential) cacheKey { return keyOf(c.token, c.from.String()) }

func (g *Guard) caller(ctx context.Context, c credential) (caller, error) {
	e, err := g.callers.begin(ctx, callerKey(c), time.Time{}, func() (func(), bool) { return g.places.take(c) },
		func(ctx context.Context) (caller, error) { return g.askCaller(ctx, c) })
	if err != nil {
		return caller{}, err
	}
	return e.wait(ctx)
}

func (g *Guard) item(ctx context.Context, c credential, id string) (item, error) {
	e, err := g.beginItem(ctx, c, id)
	if err != nil {
		return item{}, err
	}
	return e.wait(ctx)
}

// prepareItem asks without waiting, so that the answer is there sooner. The answer
// alone permits nothing. A made-up token must not cost Jellyfin two questions.
func (g *Guard) prepareItem(ctx context.Context, c credential, id string) {
	if _, known := g.places.userOf(c.token); known {
		_, _ = g.beginItem(ctx, c, id)
	}
}

func (g *Guard) beginItem(ctx context.Context, c credential, id string) (*entry[item], error) {
	return g.items.begin(ctx, keyOf(c.token, c.from.String(), id), time.Time{}, func() (func(), bool) { return g.places.take(c) },
		func(ctx context.Context) (item, error) { return g.askItem(ctx, c, id) })
}

func (g *Guard) askCaller(ctx context.Context, c credential) (caller, error) {
	asked := g.clock.Now()
	who, err := g.whoIs(ctx, c)
	who.asked = asked
	if err == nil {
		g.places.learn(c.token, who)
	}
	return who, err
}

func (g *Guard) whoIs(ctx context.Context, c credential) (caller, error) {
	var user struct {
		ID     string `json:"Id"`
		Policy core.Policy
	}
	status, err := g.ask(ctx, c, "/Users/Me", &user)
	if err != nil {
		return caller{}, err
	}
	if status == http.StatusBadRequest { // Only an API key has no user.
		status, err = g.ask(ctx, c, "/Auth/Providers", nil)
		ok := err == nil && status == http.StatusOK
		return caller{valid: ok, key: ok, admin: ok, liveTV: ok}, err
	}
	id, ok := parseID(user.ID)
	if status != http.StatusOK {
		return caller{}, nil
	}
	if !ok {
		return caller{}, errors.New("the server did not say who the user is")
	}
	admin, adminErr := user.Policy.IsAdministrator()
	found, markerErr := marker.Lookup(user.Policy)
	liveTV, liveErr := user.Policy.Bool(core.FieldEnableLiveTvAccess)
	downloads, downloadsErr := user.Policy.Bool(core.FieldEnableContentDownloading)
	who := caller{
		valid:     true,
		id:        id,
		admin:     adminErr == nil && admin,
		downloads: downloadsErr == nil && downloads,
		liveTV:    adminErr == nil && admin || liveErr == nil && liveTV,
		// A damaged marker or an unreadable policy could be a guest's.
		guest: adminErr != nil || markerErr != nil || !admin && found.State != core.MarkerNone,
	}
	if who.guest && markerErr == nil && found.State == core.MarkerValid {
		who.expires = found.Marker.Expires
	}
	return who, nil
}

func (g *Guard) askItem(ctx context.Context, c credential, id string) (item, error) {
	var found struct {
		ID   string `json:"Id"`
		Type string
	}
	status, err := g.ask(ctx, c, "/Items/"+id, &found)
	if err != nil {
		return item{}, err
	}
	if status != http.StatusOK {
		return item{invalid: status == http.StatusUnauthorized}, nil
	}
	if got, ok := parseID(found.ID); !ok || got != id {
		return item{}, errors.New("the server answered with another item")
	}
	return item{visible: true, channel: found.Type == "TvChannel" || found.Type == "LiveTvChannel"}, nil
}

// ask sends the caller's own token in a form that every Jellyfin accepts. The
// status is 200, 400 or a refusal; everything else is an error.
func (g *Guard) ask(ctx context.Context, c credential, path string, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.server.String()+g.basePath+path, nil) //nolint:gosec,nolintlint // The path is one of ours, with a parsed ID. gosec only finds it in some runs.
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", `MediaBrowser Token="`+url.QueryEscape(c.token)+`"`)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "passerby")
	req.Header.Set(loopHeader, g.id)
	setClient(req.Header, c.from)
	resp, err := g.proxy.Transport.RoundTrip(req) // Follows no redirect.
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body := io.LimitReader(resp.Body, maxAnswer)
	defer func() { _, _ = io.Copy(io.Discard, body) }() // So that the connection can be used again.
	switch resp.StatusCode {
	case http.StatusOK:
		if out == nil {
			return resp.StatusCode, nil
		}
		return resp.StatusCode, json.NewDecoder(body).Decode(out)
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return resp.StatusCode, nil
	}
	return 0, fmt.Errorf("the server answered with status %d", resp.StatusCode)
}
