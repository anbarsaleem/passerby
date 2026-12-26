package guard

import (
	"net/http"
	"net/url"
	"strings"
)

type tokenState int

const (
	noToken tokenState = iota
	oneToken
	badToken  // Not in a form that Jellyfin gives out.
	manyToken // More than one, and which one counts depends on the server's settings.
)

// findToken looks in every place that Jellyfin may read, also those that only an
// old setting turns on.
func findToken(header http.Header, query map[string][]string) (string, tokenState) {
	var found []string
	for _, name := range []string{"Authorization", "X-Emby-Authorization"} {
		lines := header[name]
		if len(lines) > 1 {
			return "", manyToken
		}
		if len(lines) == 1 {
			found = append(found, authorizationTokens(lines[0])...)
		}
	}
	for _, values := range [][]string{
		header["X-Emby-Token"], header["X-Mediabrowser-Token"], query["apikey"], query["api_key"],
	} {
		if len(values) > 1 {
			return "", manyToken
		}
		found = append(found, values...)
	}
	token := ""
	for _, t := range found {
		if t == "" {
			continue
		}
		if token != "" && t != token {
			return "", manyToken
		}
		token = t
	}
	switch {
	case token == "":
		return "", noToken
	case !validToken(token):
		return "", badToken
	}
	return token, oneToken
}

func validToken(s string) bool {
	if len(s) > 256 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' && r != '_'
	})
}

// authorizationTokens returns every value of Token in a header such as
// `MediaBrowser Client="x", Token="y"`. It follows Jellyfin where a header is odd:
// quotes only protect commas and equal signs, and the name is what stands before
// the last equal sign.
func authorizationTokens(header string) (tokens []string) {
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "MediaBrowser") && !strings.EqualFold(scheme, "Emby") {
		return nil
	}
	var (
		name   string
		start  int
		quoted bool
	)
	end := func(i int) {
		if start == i {
			return // The name stays, so that `Token=,x` gives x.
		}
		if name == "Token" {
			value := strings.Trim(rest[start:i], `"`)
			if decoded, err := url.QueryUnescape(value); err == nil {
				value = decoded
			}
			tokens = append(tokens, value)
		}
		name = ""
	}
	for i := range len(rest) {
		switch c := rest[i]; {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == ',':
			end(i)
			start = i + 1
		case c == '=':
			name, start = strings.TrimSpace(rest[start:i]), i+1
		}
	}
	end(len(rest))
	return tokens
}
