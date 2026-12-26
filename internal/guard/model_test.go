package guard

import (
	"net/url"
	"slices"
	"strings"
)

// This file is a small model of how Jellyfin 12.4 reads a request: the web server
// cleans the path, the router ignores case, and some values in the query win over
// those in the path. Where in doubt, it finds content rather than not, so that a
// test with it is stricter than the real server.

// content is what Jellyfin would send to anyone.
type content struct {
	route string
	ids   []string // Of the items it would come from.
	live  bool     // It comes from an open live stream.

	admins bool // It is what the admin of FuzzGuard plays.
}

// openContent lists the routes of Jellyfin that serve media without a sign-in.
var openContent = []string{
	"Audio/{item}/stream", "Audio/{item}/stream.*", "Videos/{item}/stream", "Videos/{item}/stream.*",
	"Audio/{any}/hls/*/stream.mp3", "Audio/{any}/hls/*/stream.aac", "Videos/{any}/hls/*/*",
	"Videos/{item}/{source}/Subtitles/*/*", "Videos/{item}/{source}/Subtitles/*/*/*",
	"Videos/{item}/{source}/Attachments/*",
	"LiveTv/LiveRecordings/{live}/stream", "LiveTv/LiveStreamFiles/{live}/stream.*",
}

// limitlessContent needs a sign-in, but some of it ignores library limits.
var limitlessContent = []string{
	"Videos/{item}/master.m3u8", "Videos/{item}/main.m3u8", "Videos/{item}/live.m3u8", "Videos/{item}/hls1/*/*",
	"Audio/{item}/master.m3u8", "Audio/{item}/main.m3u8", "Audio/{item}/hls1/*/*",
	"Audio/{item}/universal", "Videos/{item}/Trickplay/*/*", "Videos/{item}/{source}/Subtitles/*/subtitles.m3u8",
}

func modelPath(raw, base string) ([]string, bool) {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			if c, err := url.PathUnescape(raw[i : i+3]); err == nil && c != "/" {
				b.WriteString(c)
				i += 2
				continue
			}
		}
		b.WriteByte(raw[i])
	}
	var out []string
	for s := range strings.SplitSeq(b.String(), "/") {
		switch s {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, s)
		}
	}
	if base != "" {
		if len(out) == 0 || !strings.EqualFold(out[0], base) {
			return nil, false
		}
		out = out[1:]
	}
	return out, true
}

func modelQuery(raw string) map[string][]string {
	parse := func(s string) (names []string, values map[string][]string) {
		values = make(map[string][]string)
		for part := range strings.SplitSeq(s, "&") {
			if part == "" {
				continue
			}
			name, value, _ := strings.Cut(part, "=")
			if d, err := url.QueryUnescape(name); err == nil {
				name = d
			}
			if d, err := url.QueryUnescape(value); err == nil {
				value = d
			}
			names = append(names, name)
			name = strings.ToLower(name)
			values[name] = append(values[name], value)
		}
		return names, values
	}
	names, values := parse(raw)
	if len(values) == 1 && strings.Contains(names[0], "=") && values[strings.ToLower(names[0])][0] == "" {
		_, values = parse(names[0])
	}
	return values
}

// modelID accepts every way to write an ID that .NET knows.
func modelID(s string) string {
	return strings.ToLower(strings.Trim(strings.ReplaceAll(strings.TrimSpace(s), "-", ""), "{}()"))
}

func model(method, uri, base string, patterns []string) *content {
	if !strings.EqualFold(method, "GET") && !strings.EqualFold(method, "HEAD") {
		return nil
	}
	if i := strings.Index(uri, "://"); i > 0 && !strings.HasPrefix(uri, "/") { // An absolute address.
		uri = uri[i+3:]
		uri = uri[max(strings.IndexByte(uri, '/'), 0):]
	}
	path, query, _ := strings.Cut(uri, "?")
	segments, ok := modelPath(path, base)
	if !ok {
		return nil
	}
	for _, pattern := range patterns {
		want := strings.Split(pattern, "/")
		if len(want) != len(segments) {
			continue
		}
		c := &content{route: pattern}
		matches := true
		for i, w := range want {
			prefix, star := strings.CutSuffix(w, "*")
			switch {
			case w == "{live}":
				c.live = true
			case w == "{any}":
			case w == "{item}", w == "{source}":
				c.ids = append(c.ids, modelID(segments[i]))
			case star && len(segments[i]) > len(prefix) && strings.EqualFold(segments[i][:len(prefix)], prefix):
			case !star && strings.EqualFold(segments[i], w):
			default:
				matches = false
			}
			c.admins = c.admins || i > 2 && len(want) > 3 && want[2] == "hls" && strings.HasPrefix(strings.ToLower(segments[i]), other)
		}
		if !matches {
			continue
		}
		if len(c.ids) == 0 {
			return c
		}
		values := modelQuery(query)
		if s := strings.Trim(strings.ToLower(first(values["playsessionid"])), " "); !c.fixed() && (s == "admins" || s == "hidden") {
			c.admins = true
		}
		if params := first(values["params"]); params != "" {
			for i, v := range strings.Split(params, ";") {
				if i == 2 && v != "" {
					c.ids = append(c.ids, modelID(v))
				}
				c.live = c.live || i == 22 && v != ""
				c.admins = c.admins || i == 20 && (strings.EqualFold(v, "admins") || strings.EqualFold(v, "hidden"))
			}
		}
		for _, name := range []string{"itemid", "mediasourceid"} {
			if v := first(values[name]); v != "" {
				c.ids = append(c.ids, modelID(v))
			}
		}
		c.live = c.live || first(values["livestreamid"]) != ""
		slices.Sort(c.ids)
		c.ids = slices.Compact(c.ids)
		return c
	}
	return nil
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
