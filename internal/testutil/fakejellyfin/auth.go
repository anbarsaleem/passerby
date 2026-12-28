package fakejellyfin

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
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
	if slices.ContainsFunc(s.apiKeys, func(k apiKey) bool { return k.token == token }) {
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

// parseAuthorization reads `MediaBrowser Key="value", ...` as loosely as the real
// server: quotes are optional, and only keep a comma from ending a value.
func parseAuthorization(header string) (clientInfo, string) {
	scheme, rest, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, "MediaBrowser") {
		return clientInfo{}, ""
	}
	values := make(map[string]string)
	quoted := false
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool {
		if r == '"' {
			quoted = !quoted
		}
		return r == ',' && !quoted
	}) {
		if key, value, ok := strings.Cut(part, "="); ok {
			values[strings.TrimLeft(key, " ")] = urlDecode(strings.Trim(value, `"`))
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
		s.countWrongPassword(u)
		c.fail(http.StatusUnauthorized)
	default:
		u.policy.SetInt(core.FieldInvalidLoginAttemptCount, 0)
		if s.atLimit(u) { // Also on a device that is signed in.
			c.fail(http.StatusForbidden)
			return
		}
		c.json(s.signInJSON(u, info))
	}
}

func (s *Server) atLimit(u *user) bool {
	limit, err := u.policy.Int(core.FieldMaxActiveSessions)
	n := 0
	for _, x := range s.sessions {
		if x.user == u {
			n++
		}
	}
	return err == nil && limit > 0 && n >= limit
}

// countWrongPassword locks the user at the limit. As on the real server, this
// counts twice then, and the tokens work again once the user is enabled.
func (s *Server) countWrongPassword(u *user) {
	count, countErr := u.policy.Int(core.FieldInvalidLoginAttemptCount)
	limit, limitErr := u.policy.Int(core.FieldLoginAttemptsBeforeLockout)
	if countErr != nil || limitErr != nil {
		return
	}
	count++
	if limit > 0 && count >= limit {
		count++
		u.policy.SetBool(core.FieldIsDisabled, true)
	}
	u.policy.SetInt(core.FieldInvalidLoginAttemptCount, count)
}

func (s *Server) signInJSON(u *user, info clientInfo) map[string]any {
	sess := s.signIn(u, info)
	return map[string]any{
		"User": s.userJSON(u), "SessionInfo": s.sessionJSON(sess), "AccessToken": sess.token, "ServerId": s.info.ID,
	}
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
		"Authenticated": q.answer != nil, "Secret": secret, "Code": q.code, "DateAdded": date(q.added),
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
	case q == nil || q.answer == nil:
		c.fail(http.StatusNotFound)
	default:
		// The same token every time, even if it is dead by now.
		q.answer["ServerId"] = s.info.ID // SetInfo may have changed it.
		c.json(q.answer)
	}
}
