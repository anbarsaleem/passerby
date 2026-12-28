package guard

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// target is a request's address as Jellyfin will understand it.
type target struct {
	segments []string // Of the path below the base URL, decoded, in lower case.
	query    string   // As it came.
}

// freeText says from which segment on a path holds names, which may contain
// anything. The first segment decides where a request goes, so these are safe.
var freeText = map[string]int{
	"artists": 1, "genres": 1, "musicgenres": 1, "persons": 1, "studios": 1, "packages": 1, "fallbackfont": 2,
}

// known are the other first segments that Jellyfin 12.4 serves.
var known = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`albums api-docs audio auth backup branding channels clientlog collections devices
		displaypreferences environment favicon.ico getutctime health items libraries library livestreams livetv localization
		mediasegments metrics movies playback playingitems playlists plugins providers quickconnect repositories robots.txt
		scheduledtasks search sessions shows socket songs startup syncplay system trailers useritems userfavoriteitems
		userimage userplayeditems users userviews videos web years`) {
		known[name] = true
	}
	for name := range freeText {
		known[name] = true
	}
}

// parseTarget returns false for an address that servers could read in different
// ways. It never repairs one.
func parseTarget(uri string, base []string) (target, bool) {
	for i := range len(uri) {
		if c := uri[i]; c <= ' ' || c > '~' || c == '#' {
			return target{}, false
		}
	}
	path, query, _ := strings.Cut(uri, "?")
	raw, ok := split(path)
	if !ok {
		return target{}, false
	}
	segments := make([]string, len(raw))
	for i := range raw {
		if i == 0 || i <= len(base) {
			// These decide what the rest means.
			if segments[i], ok = plain(raw[i]); !ok {
				return target{}, false
			}
		}
	}
	skip := 0
	if len(base) > 0 && len(segments) >= len(base) && slices.Equal(segments[:len(base)], base) {
		skip = len(base)
	}
	segments, raw = segments[skip:], raw[skip:]
	if len(segments) == 0 {
		return target{query: query}, true
	}

	first := segments[0]
	free, named := freeText[first]
	var all []string // With the parts of free text one by one.
	for i := range raw {
		if !known[first] && i > 0 || named && i >= free {
			var parts []string
			segments[i], parts, ok = text(raw[i])
			all = append(all, parts...)
		} else {
			segments[i], ok = plain(raw[i])
			all = append(all, segments[i])
		}
		if !ok {
			return target{}, false
		}
	}
	// The base URL may not be what we think it is.
	if !known[first] && hidesGuarded(all) {
		return target{}, false
	}
	return target{segments, query}, true
}

// split cuts a path into its raw segments. One slash at the end is allowed,
// because Jellyfin ignores it.
func split(path string) ([]string, bool) {
	if path == "" || path == "/" {
		return nil, true
	}
	if path[0] != '/' {
		return nil, false
	}
	segments := strings.Split(strings.TrimSuffix(path[1:], "/"), "/")
	return segments, !slices.Contains(segments, "")
}

// plain decodes a segment that holds only ordinary characters.
func plain(raw string) (string, bool) {
	s, err := url.PathUnescape(raw)
	if err != nil || s == "." || s == ".." {
		return "", false
	}
	for i := range len(s) {
		if c := s[i]; c < ' ' || c > '~' || strings.IndexByte(`/\%;?#`, c) >= 0 {
			return "", false
		}
	}
	return strings.ToLower(s), true
}

const maxDecoding = 4

// text decodes a segment that holds a name, such as AC%2FDC. However often it is
// decoded, it must not lead to another place.
func text(raw string) (s string, parts []string, ok bool) {
	for i := 0; ; i++ {
		next, err := url.PathUnescape(raw)
		if i > 0 && (err != nil || next == raw) {
			return strings.ToLower(s), parts, true
		}
		if err != nil || i == maxDecoding || !utf8.ValidString(next) ||
			strings.ContainsFunc(next, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }) {
			return "", nil, false
		}
		if i == 0 {
			s = next
		}
		raw, parts = next, strings.Split(strings.ToLower(next), "/")
		if slices.Contains(parts, ".") || slices.Contains(parts, "..") {
			return "", nil, false
		}
	}
}

// hidesGuarded looks for a guarded address behind an unknown beginning.
func hidesGuarded(segments []string) bool {
	for i := 1; i+1 < len(segments); i++ {
		next := segments[i+1]
		switch segments[i] {
		case "videos", "audio":
			if _, ok := parseID(next); ok {
				return true
			}
		case "livetv":
			if next == "liverecordings" || next == "livestreamfiles" {
				return true
			}
		case "system":
			if next == "restart" || next == "shutdown" {
				return true
			}
		case "startup", "environment":
			return true
		case "library":
			if next == "virtualfolders" {
				return true
			}
		}
	}
	return false
}

// parseID accepts the two usual ways to write an ID. Jellyfin knows more, which no
// client uses.
func parseID(s string) (string, bool) {
	if len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' {
		s = s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:]
	}
	if len(s) != 32 || s == strings.Repeat("0", 32) { // Zeros mean the root folder.
		return "", false
	}
	for i := range len(s) {
		if c := s[i] | 0x20; (s[i] < '0' || s[i] > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return strings.ToLower(s), true
}

// parameters are those of a query by name in lower case. ok is false if it is not
// clear what Jellyfin makes of the query.
func parameters(query string) (values map[string][]string, ok bool) {
	values = make(map[string][]string)
	for part := range strings.SplitSeq(query, "&") {
		if part == "" {
			continue
		}
		rawName, rawValue, _ := strings.Cut(part, "=")
		name, err := url.QueryUnescape(rawName)
		value, valueErr := url.QueryUnescape(rawValue)
		// Jellyfin decodes a query a second time if all of it is one encoded name.
		if err != nil || valueErr != nil || strings.Contains(name, "=") || strings.ContainsRune(name+value, 0) {
			return nil, false
		}
		name = foldName(name)
		values[name] = append(values[name], value)
	}
	return values, true
}

// foldName is strings.ToLower for everything that strings.EqualFold finds equal.
func foldName(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < utf8.RuneSelf {
				return f
			}
		}
		return r
	}, s))
}

// plainRequest refuses what could make Jellyfin see another request than we do.
func plainRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default: // Jellyfin also accepts "get".
		return false
	}
	for _, name := range []string{"X-Http-Method-Override", "X-Http-Method", "X-Method-Override"} {
		if _, found := r.Header[name]; found {
			return false
		}
	}
	// Headers named in Connection are not sent on, so a token could disappear.
	upgrade := false
	for _, line := range r.Header["Connection"] {
		for option := range strings.SplitSeq(line, ",") {
			switch strings.ToLower(strings.TrimSpace(option)) {
			case "", "close", "keep-alive", "te":
			case "upgrade":
				upgrade = true
			default:
				return false
			}
		}
	}
	protocols := r.Header["Upgrade"]
	return len(protocols) == 0 ||
		len(protocols) == 1 && upgrade && r.Method == http.MethodGet && strings.EqualFold(protocols[0], "websocket")
}
