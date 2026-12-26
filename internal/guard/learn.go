package guard

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	maxLearn       = 1 << 20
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
	session   string
	grant     *grant // The one that was used.
}

type passKey struct{}

// learn reads the answers in which Jellyfin says what belongs to a title. The
// client gets them unchanged.
func (g *Guard) learn(resp *http.Response) error {
	p, _ := resp.Request.Context().Value(passKey{}).(*pass)
	if p == nil || p.lesson == nothing || p.uncertain != "" || resp.StatusCode != http.StatusOK || resp.Header["Content-Encoding"] != nil {
		return nil
	}
	release, ok := g.learning.take(network(p.who.from))
	if !ok {
		return nil // Only grants are lost.
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLearn+1))
	rest := io.Reader(resp.Body)
	if err != nil {
		rest = failing{err}
	}
	resp.Body = &readAgain{io.MultiReader(bytes.NewReader(body), rest), resp.Body, release}
	if err != nil || len(body) > maxLearn {
		return nil
	}
	item, session, found, ok := readNames(p.lesson, body)
	if !ok {
		return nil
	}
	if p.item != "" {
		item = p.item
	}
	// Jellyfin has accepted the token, but the grant needs its user. The player will
	// want the item at once.
	if item != "" {
		_, _ = g.beginItem(resp.Request.Context(), p.who, item)
	}
	c, err := g.caller(resp.Request.Context(), p.who)
	if err != nil || !c.valid || c.key || c.expired(g.clock.Now()) {
		return nil
	}
	g.grants.add(p.who, c.id, item, session, found)
	return nil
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
