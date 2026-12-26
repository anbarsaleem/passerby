package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	maxPlaylist     = 128 << 10
	playlistTimeout = 10 * time.Second
)

// refusal says why a request does not get through. The reason is shown to the
// client and must not repeat anything from the request.
type refusal struct {
	status int
	reason string
	route  string // A pattern, never the real address.
}

func ambiguous(route string) *refusal {
	return &refusal{http.StatusBadRequest, "the request is ambiguous", route}
}

func notValid(route string) *refusal {
	return &refusal{http.StatusUnauthorized, "the sign-in is not valid", route}
}

func notAllowed(route string) *refusal {
	return &refusal{http.StatusForbidden, "this user may not do that", route}
}

func checkFailed(route string, err error) *refusal {
	if errors.Is(err, errBusy) {
		return &refusal{http.StatusServiceUnavailable, "too many requests are being checked at the same time", route}
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return &refusal{http.StatusServiceUnavailable, "the server does not answer in time", route}
	}
	return &refusal{http.StatusBadGateway, "the server cannot be reached or gave an unexpected answer", route}
}

// check returns a refusal or a pass, never both.
func (g *Guard) check(w http.ResponseWriter, r *http.Request) (*pass, *refusal) {
	if r.Header.Get(loopHeader) == g.id {
		return nil, &refusal{http.StatusLoopDetected, "the server's address leads back to the guard", ""}
	}
	at, ok := parseTarget(r.RequestURI, g.base)
	if !ok || !plainRequest(r) {
		return nil, ambiguous("")
	}
	if r.Method == http.MethodOptions {
		return &pass{}, nil // A browser asks this without a token, and Jellyfin never sends content for it.
	}
	to, ids := findRoute(r.Method, at.segments)
	webSocket := r.Header["Upgrade"] != nil // Someone has to own it. plainRequest has made sure of GET.
	if to.kind == open && !webSocket {
		return &pass{}, nil
	}

	query, ok := parameters(at.query)
	token, state := findToken(r.Header, query)
	learns := to.kind == playbackInfo || to.kind == openLive
	if learns && !webSocket {
		if !ok || state != oneToken {
			return &pass{}, nil // Jellyfin decides alone, and nobody gets a grant.
		}
		return g.passOf(r, credential{token, g.clientAddr(r)}, caller{}, to, ids, query), nil
	}
	if !ok {
		return nil, ambiguous(to.pattern)
	}
	switch state {
	case oneToken:
	case noToken:
		if to.kind == open || learns {
			return &pass{}, nil // Jellyfin itself refuses these.
		}
		return g.checkGrant(r, at, to, ids, query)
	case badToken:
		return nil, notValid(to.pattern)
	default:
		return nil, &refusal{http.StatusBadRequest, "the request has more than one token", to.pattern}
	}

	who := credential{token, g.clientAddr(r)}
	if to.kind == media {
		if id, ok := parseID(ids[0]); ok {
			g.prepareItem(r.Context(), who, id)
		}
	}
	c, no := g.checkCaller(r.Context(), who, to)
	if no == nil {
		no = g.checkRight(w, r, who, c, at, to, ids, query)
	}
	if no == nil {
		no = g.checkOwner(r.Context(), who, c, at, to, ids, query)
	}
	if no != nil {
		return nil, no
	}
	return g.passOf(r, who, c, to, ids, query), nil
}

func (g *Guard) checkCaller(ctx context.Context, who credential, to route) (caller, *refusal) {
	c, err := g.caller(ctx, who)
	switch {
	case err != nil:
		return c, checkFailed(to.pattern, err)
	case !c.valid:
		return c, notValid(to.pattern)
	case c.expired(g.clock.Now()):
		return c, &refusal{http.StatusUnauthorized, "the time of this user is over", to.pattern}
	}
	return c, nil
}

func (g *Guard) checkRight(
	w http.ResponseWriter, r *http.Request, who credential, c caller, at target, to route, ids []string, query map[string][]string,
) *refusal {
	ok := true
	switch to.kind {
	case media:
		return g.checkMedia(r.Context(), who, c, to, ids, query)
	case signedIn:
		if len(at.segments) > 1 {
			if id, ok := parseID(at.segments[1]); ok && at.segments[0] != "livetv" {
				return g.checkMedia(r.Context(), who, c, to, []string{id}, query)
			}
		}
	case live:
		ok = c.liveTV
	case power:
		ok = c.admin
	case notGuests:
		ok = !c.guest
	case download:
		if c.guest && c.downloads {
			return g.checkMedia(r.Context(), who, c, to, ids, query)
		}
		ok = !c.guest
	case otherUser:
		id, isID := parseID(at.segments[1])
		ok = !c.guest || isID && id == c.id
	case newPlaylist, oldPlaylist:
		if !c.guest {
			return nil
		}
		release, ok := g.playlists.take(network(who.from))
		if !ok {
			return checkFailed(to.pattern, errBusy)
		}
		context.AfterFunc(r.Context(), release) // The body stays in memory until then.
		return checkPlaylist(w, r, to)
	}
	if !ok {
		return notAllowed(to.pattern)
	}
	return nil
}

// checkMedia asks for every item that the request names, in the path or the query.
func (g *Guard) checkMedia(ctx context.Context, who credential, c caller, to route, ids []string, query map[string][]string) *refusal {
	hidden := func(i item) *refusal {
		if i.invalid {
			return notValid(to.pattern)
		}
		return &refusal{http.StatusForbidden, "this user may not see that item", to.pattern}
	}
	for _, name := range []string{"itemid", "mediasourceid", "livestreamid", "params"} {
		if len(query[name]) > 1 {
			return ambiguous(to.pattern)
		}
	}
	value := func(name string) string { return strings.Join(query[name], "") }
	if value("params") != "" {
		return ambiguous(to.pattern) // An old way to give all the others in one.
	}
	if id := value("itemid"); id != "" {
		ids = append(ids, id)
	}

	asked := make(map[string]item, 2)
	ask := func(text string) (item, *refusal) {
		id, ok := parseID(text)
		if !ok {
			return item{}, ambiguous(to.pattern)
		}
		if c.key {
			return item{visible: true}, nil // It may see everything, and Jellyfin would want a user's ID.
		}
		if i, ok := asked[id]; ok {
			return i, nil
		}
		i, err := g.item(ctx, who, id)
		if err != nil {
			return item{}, checkFailed(to.pattern, err)
		}
		asked[id] = i
		return i, nil
	}
	needLive := value("livestreamid") != "" // It replaces the item, and says nothing about which one it is.
	var main item
	for n, id := range ids {
		i, no := ask(id)
		if no != nil {
			return no
		}
		if !i.visible {
			return hidden(i)
		}
		if n == 0 {
			main = i
		}
		needLive = needLive || i.channel
	}
	// The sources of a channel are not items, and Jellyfin only looks among those of
	// the channel. Elsewhere a source is the ID of a version of the item.
	if source := value("mediasourceid"); source != "" && !c.key && (!main.channel || !takesChannels(to)) {
		i, no := ask(source)
		if no != nil {
			return no
		}
		if !i.visible {
			return hidden(i)
		}
	}
	if needLive && !c.liveTV {
		return notAllowed(to.pattern)
	}
	return nil
}

// takesChannels is false where Jellyfin uses the source as an item.
func takesChannels(to route) bool {
	return to.kind == media && !strings.Contains(to.pattern, "Trickplay") && !strings.Contains(to.pattern, "{source}")
}

// checkPlaylist reads the body, which says whether a playlist is public. Jellyfin
// makes a new one public if the body leaves it out.
func checkPlaylist(w http.ResponseWriter, r *http.Request, to route) *refusal {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(playlistTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPlaylist))
	if err != nil {
		return &refusal{http.StatusRequestEntityTooLarge, "the playlist is too large or came too slowly", to.pattern}
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
	if len(body) == 0 {
		return nil // Not public.
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	charset, given := params["charset"]
	if err != nil || len(r.Header["Content-Type"]) != 1 || !strings.HasSuffix(kind, "json") ||
		given && !strings.EqualFold(charset, "utf-8") || r.Header["Content-Encoding"] != nil {
		return ambiguous(to.pattern)
	}
	public, found, ok := readPublic(body)
	if !ok {
		return ambiguous(to.pattern)
	}
	if public || !found && to.kind == newPlaylist {
		return &refusal{http.StatusForbidden, "this user may not make a playlist public", to.pattern}
	}
	return nil
}

// readPublic looks at every spelling of IsPublic, as Jellyfin ignores case.
func readPublic(body []byte) (public, found, ok bool) {
	if !json.Valid(body) {
		return false, false, false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return false, false, false
	}
	for d.More() {
		name, err := d.Token()
		text, isText := name.(string)
		var value json.RawMessage
		if err != nil || !isText || d.Decode(&value) != nil {
			return false, false, false
		}
		if strings.EqualFold(text, "IsPublic") {
			found = true
			public = public || string(value) != "false" && string(value) != "null"
		}
	}
	return public, found, true
}
