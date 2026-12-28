package guard

import "strings"

type kind int

const (
	open        kind = iota
	media            // Needs a sign-in that may see every item named.
	live             // Needs a sign-in that may watch live TV.
	signedIn         // In a place for media, but not in our list.
	power            // Needs an admin.
	notGuests        // Not for temporary users.
	download         // Temporary users need the permission and may only take what they see.
	otherUser        // Temporary users may only ask for themselves.
	newPlaylist      // Temporary users may not make it public.
	oldPlaylist
	playbackInfo // Open, but the answer says what belongs to a title.
	openLive     // The same for a live stream.
)

// route is one line of the table. In a pattern, {item} and {source} are IDs that
// are checked, and * is anything. A star may follow a text, as in stream.*
type route struct {
	kind    kind
	methods string // Empty means all.
	pattern string
}

// grantable is false for addresses that need a sign-in from Jellyfin's side
// anyway, and for those that cannot be tied to a title.
func (r route) grantable() bool {
	switch r.pattern {
	case "/Videos/{item}/stream", "/Videos/{item}/stream.*", "/Audio/{item}/stream", "/Audio/{item}/stream.*",
		"/Videos/{item}/{source}/Subtitles/*/*", "/Videos/{item}/{source}/Subtitles/*/*/*", "/Videos/{item}/{source}/Attachments/*",
		livePart, liveFile:
		return true
	}
	return false
}

const (
	livePart  = "/Videos/{item}/hls/*/*"
	liveFile  = "/LiveTv/LiveStreamFiles/*/*"
	liveParts = "/Videos/{item}/live.m3u8" // The playlist that names them.
)

const reading = "GET HEAD"

// routes were read from the controllers of Jellyfin 12.4. The first match counts.
var routes = []route{
	// Jellyfin serves these without a sign-in.
	{media, reading, "/Videos/{item}/stream"},
	{media, reading, "/Videos/{item}/stream.*"},
	{media, reading, "/Audio/{item}/stream"},
	{media, reading, "/Audio/{item}/stream.*"},
	{media, reading, livePart}, // Also stream.m3u8, which needs one.
	{media, reading, "/Audio/{item}/hls/*/*"},
	{media, reading, "/Videos/{item}/{source}/Subtitles/*/*"}, // Also subtitles.m3u8, which needs one.
	{media, reading, "/Videos/{item}/{source}/Subtitles/*/*/*"},
	{media, reading, "/Videos/{item}/{source}/Attachments/*"},
	{live, reading, "/LiveTv/LiveRecordings/*/stream"},
	{live, reading, liveFile},
	// These need a sign-in, but Jellyfin does not apply library limits to all.
	{media, reading, "/Videos/{item}/master.m3u8"},
	{media, reading, "/Videos/{item}/main.m3u8"},
	{media, reading, liveParts},
	{media, reading, "/Videos/{item}/hls1/*/*"},
	{media, reading, "/Videos/{item}/Trickplay/*/*"},
	{media, reading, "/Audio/{item}/master.m3u8"},
	{media, reading, "/Audio/{item}/main.m3u8"},
	{media, reading, "/Audio/{item}/hls1/*/*"},
	{media, reading, "/Audio/{item}/universal"},

	{power, "", "/System/Restart"},
	{power, "", "/System/Shutdown"},
	// Jellyfin lets everyone use these while its setup wizard is unfinished, as
	// after someone has replaced the server.
	{power, "", "/Startup/**"},
	{power, "", "/Environment/**"},
	{power, "", "/Library/VirtualFolders"},
	{power, "", "/Library/VirtualFolders/*"},
	{power, "", "/Library/VirtualFolders/*/*"},

	{download, "", "/Items/{item}/File"},
	{download, "", "/Items/{item}/Download"},
	{notGuests, "", "/Items/*/Refresh"},
	{notGuests, "", "/Library/Refresh"},
	{notGuests, "", "/Library/Series/*"},
	{notGuests, "", "/Library/Movies/*"},
	{notGuests, "", "/Library/Media/*"},
	{notGuests, "", "/ScheduledTasks/Running/*"},
	{open, "", "/System/Configuration/encoding"}, // The web client needs it to show some subtitles.
	{notGuests, "", "/System/Configuration"},
	{notGuests, "", "/System/Configuration/*"},
	{notGuests, reading, "/Users"},
	{open, "", "/Users/Me"},
	{open, "", "/Users/Public"},
	{otherUser, reading, "/Users/*"},
	{playbackInfo, "GET HEAD POST", "/Items/{item}/PlaybackInfo"},
	{openLive, "POST", "/LiveStreams/Open"},
	{newPlaylist, "POST", "/Playlists"},
	{oldPlaylist, "POST", "/Playlists/*"},

	// Whatever else is there, or comes with a later version.
	{signedIn, "", "/Videos/**"},
	{signedIn, "", "/Audio/**"},
	{signedIn, "", "/LiveTv/**"},
}

type parsedRoute struct {
	route
	segments []string
}

var parsedRoutes = func() (out []parsedRoute) {
	for _, r := range routes {
		out = append(out, parsedRoute{r, strings.Split(strings.ToLower(r.pattern[1:]), "/")})
	}
	return out
}()

// match also returns the segments in the places of {item} and {source}.
func (p *parsedRoute) match(method string, segments []string) (ids []string, ok bool) {
	if p.methods != "" && !strings.Contains(" "+p.methods+" ", " "+method+" ") {
		return nil, false
	}
	if p.segments[len(p.segments)-1] == "**" {
		return nil, len(segments) > 0 && segments[0] == p.segments[0]
	}
	if len(segments) != len(p.segments) {
		return nil, false
	}
	for i, want := range p.segments {
		prefix, star := strings.CutSuffix(want, "*")
		switch {
		case want == "{item}" || want == "{source}":
			ids = append(ids, segments[i])
		case star && strings.HasPrefix(segments[i], prefix) || segments[i] == want:
		default:
			return nil, false
		}
	}
	return ids, true
}

func findRoute(method string, segments []string) (route, []string) {
	for i := range parsedRoutes {
		if ids, ok := parsedRoutes[i].match(method, segments); ok {
			return parsedRoutes[i].route, ids
		}
	}
	return route{kind: open}, nil
}
