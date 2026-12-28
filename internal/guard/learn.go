package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	maxLearn       = 1 << 20
	maxLearnList   = 16 << 10
	maxLearnAtOnce = 16
	maxLearnEach   = 4
)

type lesson int

const (
	nothing lesson = iota
	playback
	liveOpened
	livePlaylist
)

// pass is what the guard knows about a request that it lets through.
type pass struct {
	who       credential
	c         caller // Not valid if nobody asked who it is.
	uncertain string // Why there can be no grant for the address, or empty.
	lesson    lesson
	item      string
	grant     *grant // The one that was used.
	run       *running
}

type passKey struct{}

// learn reads the answers in which Jellyfin says what belongs to a title. The
// client gets them unchanged, but not before the guard knows whose the play
// session is: otherwise someone else could take it first.
func (g *Guard) learn(resp *http.Response) error {
	p, _ := resp.Request.Context().Value(passKey{}).(*pass)
	if p != nil && p.run != nil && resp.StatusCode == http.StatusSwitchingProtocols {
		p.run.socket.Store(true)
	}
	if p == nil || p.lesson == nothing || resp.StatusCode != http.StatusOK || resp.Header["Content-Encoding"] != nil {
		return nil
	}
	ctx := resp.Request.Context()
	limit, release := maxLearn, func() {}
	if p.lesson == livePlaylist {
		limit = maxLearnList // All of its lines have the same name.
	} else {
		var ok bool
		if release, ok = g.learning.take(network(p.who.from)); !ok {
			resp.Body = &readAgain{g.lastPart(ctx, p, resp.Body), resp.Body, func() {}}
			return nil // There is no grant, but the play session has an owner.
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	rest := io.Reader(resp.Body)
	if err != nil {
		rest = failing{err}
	}
	whole := io.MultiReader(bytes.NewReader(body), rest)
	resp.Body = &readAgain{whole, resp.Body, release}
	if err != nil {
		return nil
	}
	if len(body) > limit && p.lesson != livePlaylist {
		resp.Body = &readAgain{g.lastPart(ctx, p, whole), resp.Body, func() {}}
		return nil
	}
	item, session, found, ok := readNames(p.lesson, body)
	if !ok {
		return nil
	}
	if p.item != "" {
		item = p.item
	}
	// Jellyfin has accepted the token, but the guard needs its user. The player will
	// want the item at once.
	if item != "" {
		_, _ = g.beginItem(ctx, p.who, item)
	}
	return g.remember(ctx, p, item, session, found)
}

func (g *Guard) remember(ctx context.Context, p *pass, item, session string, found names) error {
	c, err := g.caller(ctx, p.who)
	if err != nil {
		return err
	}
	if !c.valid || c.expired(g.clock.Now()) {
		return nil
	}
	user := c.user(p.who.token)
	if session, ok := foldSession(session); ok && session != "" {
		found.sessions = []string{session}
		g.owners.own(sessionName(session), user)
	}
	for _, id := range found.playlists {
		g.owners.own(conversionName(id), user)
	}
	if !c.key && p.uncertain == "" && (item != "" || len(found.files) > 0) {
		g.grants.add(p.who, user, item, found)
	}
	return nil
}

// sessionAtEnd is where Jellyfin writes the play session. Quotes inside of names
// are escaped, so none of them can look like this.
var sessionAtEnd = regexp.MustCompile(`(?i)"PlaySessionId":"([0-9a-f]{32})"`)

// lastPart passes an answer on that is too long to keep, and holds back its end
// until the play session in it has an owner.
func (g *Guard) lastPart(ctx context.Context, p *pass, from io.Reader) io.Reader {
	return &lastPart{from: from, seen: func(end []byte) error {
		all := sessionAtEnd.FindAllSubmatch(end, -1)
		if len(all) == 0 {
			return nil
		}
		return g.remember(ctx, p, "", string(all[len(all)-1][1]), names{})
	}}
}

type lastPart struct {
	from  io.Reader
	seen  func(end []byte) error
	held  []byte
	ended error
}

func (l *lastPart) Read(b []byte) (int, error) {
	const hold = 512
	for l.ended == nil && len(l.held) <= hold {
		part := make([]byte, 8<<10)
		n, err := l.from.Read(part)
		l.held = append(l.held, part[:n]...)
		if l.ended = err; errors.Is(err, io.EOF) {
			if no := l.seen(l.held); no != nil {
				l.held, l.ended = nil, no
			}
		}
	}
	free := l.held
	if l.ended == nil {
		free = free[:len(free)-hold]
	}
	if len(free) == 0 {
		return 0, l.ended
	}
	n := copy(b, free)
	l.held = append(l.held[:0], l.held[n:]...)
	return n, nil
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

type readAgain struct {
	io.Reader
	body    io.Closer
	release func()
}

func (r *readAgain) Close() error {
	if r.release != nil {
		r.release()
		r.release = nil
	}
	return r.body.Close()
}

func readNames(what lesson, body []byte) (item, session string, found names, ok bool) {
	if what == livePlaylist {
		found.playlists = playlistNames(string(body))
		return "", "", found, true
	}
	type source struct{ ID, LiveStreamID, Path, TranscodingURL string }
	var answer struct {
		MediaSources  []source
		MediaSource   *source
		PlaySessionID string
	}
	if json.Unmarshal(body, &answer) != nil {
		return "", "", found, false
	}
	if answer.MediaSource != nil {
		answer.MediaSources = append(answer.MediaSources, *answer.MediaSource)
	}
	for _, s := range answer.MediaSources[max(0, len(answer.MediaSources)-maxNames):] {
		found.sources = append(found.sources, nameOf(s.ID))
		if s.LiveStreamID == "" {
			continue
		}
		found.live = append(found.live, strings.ToLower(s.LiveStreamID))
		found.files = append(found.files, segmentAfter(s.Path, "/livetv/livestreamfiles/"))
		if id, ok := parseID(segmentAfter(s.TranscodingURL, "/videos/")); ok && what == liveOpened {
			item = id
		}
	}
	return item, answer.PlaySessionID, found, true
}

// nameOf writes an ID as it is compared. Those of live sources can be any text.
func nameOf(s string) string {
	if id, ok := parseID(s); ok {
		return id
	}
	return strings.ToLower(s)
}

// segmentAfter returns the part of a path that follows a known beginning.
func segmentAfter(address, prefix string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	_, rest, _ := strings.Cut(strings.ToLower(u.Path), prefix)
	name, _, _ := strings.Cut(rest, "/")
	return name
}

// playlistNames finds the running conversion in lines like hls/NAME/NAME12.ts.
func playlistNames(text string) (out []string) {
	for line := range strings.Lines(text) {
		parts := strings.Split(strings.ToLower(strings.TrimSpace(line)), "/")
		if len(parts) != 3 || parts[0] != "hls" || !partOf(parts[1], parts[2]) {
			continue
		}
		out = merge(out, []string{parts[1]})
	}
	return out
}

// partOf reports whether a file belongs to a playlist. Jellyfin itself would send
// that of another one, too.
func partOf(playlist, file string) bool {
	if _, ok := parseID(playlist); !ok {
		return false
	}
	rest, ok := strings.CutPrefix(file, playlist)
	number, kind, dot := strings.Cut(strings.TrimPrefix(rest, "-"), ".")
	digits := number != "" && strings.Trim(number, "0123456789") == ""
	return ok && dot && digits && (kind == "ts" || kind == "mp4")
}
