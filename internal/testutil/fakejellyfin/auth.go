package fakejellyfin

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// clientInfo is what a client says about itself in the Authorization header.
type clientInfo struct{ client, device, deviceID, version string }

func (c clientInfo) complete() bool {
	return c.client != "" && c.device != "" && c.deviceID != "" && c.version != ""
}

// caller is who a request comes from: a user with a session, or an API key.
type caller struct{ session *session }

func (c caller) user() *user {
	if c.session == nil {
		return nil
	}
	return c.session.user
}

func (c caller) admin() bool { return c.user() == nil || c.user().admin() }

func (u *user) admin() bool {
	v, err := u.policy.IsAdministrator()
	return err == nil && v
}

// disabled is true if the policy cannot be read.
func (u *user) disabled() bool {
	v, err := u.policy.IsDisabled()
	return err != nil || v
}

func (s *Server) authenticate(r *http.Request) (caller, bool) {
	_, token := parseAuthorization(r.Header.Get("Authorization"))
	if token == "" {
		token = r.URL.Query().Get("ApiKey")
	}
	if token == "" {
		return caller{}, false
	}
	if s.apiKeys[token] {
		return caller{}, true
	}
	for _, sess := range s.sessions {
		if sess.token == token && !sess.user.disabled() {
			sess.last = time.Now()
			sess.user.lastActivity = sess.last
			return caller{session: sess}, true
		}
	}
	return caller{}, false
}

// parseAuthorization reads `MediaBrowser Key="value", ...`. A header in another
// form gives nothing. Commas and escaped quotes may appear inside a value.
func parseAuthorization(header string) (clientInfo, string) {
	rest, ok := strings.CutPrefix(header, "MediaBrowser ")
	if !ok {
		return clientInfo{}, ""
	}
	values := make(map[string]string)
	for rest = strings.TrimSpace(rest); rest != ""; {
		key, after, ok := strings.Cut(rest, `="`)
		if !ok {
			return clientInfo{}, ""
		}
		var value strings.Builder
		end := -1
		for i := 0; i < len(after); i++ {
			if after[i] == '"' {
				end = i
				break
			}
			if after[i] == '\\' && i+1 < len(after) && after[i+1] == '"' {
				i++
			}
			value.WriteByte(after[i])
		}
		if end < 0 {
			return clientInfo{}, ""
		}
		values[strings.TrimSpace(key)] = urlDecode(value.String())
		rest = strings.TrimSpace(after[end+1:])
		if rest != "" {
			if rest, ok = strings.CutPrefix(rest, ","); !ok {
				return clientInfo{}, ""
			}
			rest = strings.TrimSpace(rest)
		}
	}
	return clientInfo{values["Client"], values["Device"], values["DeviceId"], values["Version"]}, values["Token"]
}

// urlDecode also turns a plus into a space. Text that is not encoded properly
// stays as it is.
func urlDecode(s string) string {
	if decoded, err := url.QueryUnescape(s); err == nil {
		return decoded
	}
	return s
}

func (s *Server) signInWithPassword(c *call) {
	var in struct{ Username, Pw string }
	if !c.read(&in) {
		return
	}
	info, _ := parseAuthorization(c.r.Header.Get("Authorization"))
	if !info.complete() {
		c.fail(http.StatusBadRequest)
		return
	}
	u := s.userByName(in.Username)
	switch {
	case u == nil:
		c.fail(http.StatusUnauthorized)
	case u.disabled():
		c.fail(http.StatusForbidden)
	case u.password != in.Pw:
		c.fail(http.StatusUnauthorized)
	default:
		s.finishSignIn(c, u, info)
	}
}

func (s *Server) finishSignIn(c *call, u *user, info clientInfo) {
	sess := s.signIn(u, info)
	c.json(map[string]any{
		"User": s.userJSON(u), "SessionInfo": s.sessionJSON(sess), "AccessToken": sess.token, "ServerId": s.info.ID,
	})
}

// signIn replaces an earlier sign-in of the same user on the same device.
func (s *Server) signIn(u *user, info clientInfo) *session {
	s.endSessions(func(x *session) bool { return x.user == u && x.client.deviceID == info.deviceID })
	now := time.Now()
	u.lastLogin, u.lastActivity = now, now
	sess := &session{id: newID(), token: newID(), user: u, client: info, last: now}
	s.sessions = append(s.sessions, sess)
	return sess
}

// endSessions revokes tokens too, because a session holds its token.
func (s *Server) endSessions(match func(*session) bool) {
	s.sessions = slices.DeleteFunc(s.sessions, match)
}

func (s *Server) logout(c *call) {
	if c.who.session != nil {
		s.endSessions(func(x *session) bool { return x == c.who.session })
	}
	c.done()
}

func (s *Server) initiateQuickConnect(c *call) {
	info, _ := parseAuthorization(c.r.Header.Get("Authorization"))
	switch {
	case s.quickOff:
		c.fail(http.StatusUnauthorized)
		return
	case !info.complete():
		c.fail(http.StatusBadRequest)
		return
	}
	secret := newID()
	s.quickConnect[secret] = &quickConnect{code: s.newCode(), client: info, added: time.Now()}
	s.writeQuickConnect(c, secret)
}

func (s *Server) quickConnectState(c *call) {
	secret := c.r.URL.Query().Get("secret")
	switch {
	case secret == "":
		c.fail(http.StatusBadRequest)
	case s.quickOff:
		c.fail(http.StatusUnauthorized)
	case s.quickConnect[secret] == nil:
		c.fail(http.StatusNotFound)
	default:
		s.writeQuickConnect(c, secret)
	}
}

func (s *Server) writeQuickConnect(c *call, secret string) {
	q := s.quickConnect[secret]
	c.json(map[string]any{
		"Authenticated": q.user != nil, "Secret": secret, "Code": q.code, "DateAdded": q.added.UTC(),
		"DeviceId": q.client.deviceID, "DeviceName": q.client.device, "AppName": q.client.client, "AppVersion": q.client.version,
	})
}

func (s *Server) signInWithQuickConnect(c *call) {
	var in struct{ Secret string }
	if !c.read(&in) {
		return
	}
	q := s.quickConnect[in.Secret]
	switch {
	case in.Secret == "":
		c.fail(http.StatusBadRequest)
	case s.quickOff:
		c.fail(http.StatusUnauthorized)
	case q == nil:
		c.fail(http.StatusNotFound)
	case q.user == nil:
		c.fail(http.StatusUnauthorized)
	case q.user.disabled():
		c.fail(http.StatusForbidden)
	default:
		delete(s.quickConnect, in.Secret)
		s.finishSignIn(c, q.user, q.client)
	}
}
