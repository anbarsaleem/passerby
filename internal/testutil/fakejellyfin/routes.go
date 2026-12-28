package fakejellyfin

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/anbarsaleem/passerby/internal/core"
)

func (s *Server) routes() {
	s.route("GET /System/Info/Public", public, func(c *call) {
		c.json(map[string]any{
			"LocalAddress": s.http.URL, "ServerName": s.info.Name, "Version": s.info.Version,
			"ProductName": "Jellyfin Server", "Id": s.info.ID, "StartupWizardCompleted": s.info.StartupWizardCompleted,
		})
	})

	s.route("POST /Users/AuthenticateByName", public, s.signInWithPassword)
	s.route("GET /QuickConnect/Enabled", public, func(c *call) { c.json(!s.quickOff) })
	s.route("POST /QuickConnect/Initiate", public, s.initiateQuickConnect)
	s.route("GET /QuickConnect/Connect", public, s.quickConnectState)
	s.route("POST /Users/AuthenticateWithQuickConnect", public, s.signInWithQuickConnect)
	s.route("POST /Sessions/Logout", signedIn, s.logout)
	s.route("GET /Auth/Providers", admin, func(c *call) {
		c.json([]map[string]string{{"Name": "Default", "Id": "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider"}})
	})

	s.route("GET /Auth/Keys", admin, func(c *call) {
		list := []any{}
		for _, k := range s.apiKeys {
			list = append(list, map[string]any{"AccessToken": k.token, "AppName": k.app})
		}
		c.json(map[string]any{"Items": list, "TotalRecordCount": len(list), "StartIndex": 0})
	})
	s.route("POST /Auth/Keys", admin, func(c *call) {
		if c.r.URL.Query().Get("app") == "" {
			c.fail(http.StatusBadRequest)
			return
		}
		s.addAPIKey(c.r.URL.Query().Get("app"))
		c.done()
	})
	s.route("DELETE /Auth/Keys/{key}", admin, func(c *call) {
		s.apiKeys = slices.DeleteFunc(s.apiKeys, func(k apiKey) bool { return k.token == c.r.PathValue("key") })
		c.done() // Also if there was none.
	})

	s.route("GET /Startup/User", public, s.wizard(func(c *call) {
		if len(s.users) == 0 {
			s.users = append(s.users, &user{id: newID(), name: "first", policy: newAdminPolicy()})
		}
		c.json(map[string]any{"Name": s.users[0].name})
	}))
	s.route("POST /Startup/User", public, s.wizard(s.nameFirstUser))
	s.route("POST /Startup/Complete", public, s.wizard(func(c *call) {
		s.info.StartupWizardCompleted = true
		c.done()
	}))

	s.route("GET /Users/Me", signedIn, func(c *call) {
		if c.who.user() == nil {
			c.fail(http.StatusBadRequest) // An API key has no user.
			return
		}
		c.json(s.userJSON(c.who.user()))
	})
	// Any signed-in user may list the users, so this says nothing about admin rights.
	s.route("GET /Users", signedIn, func(c *call) {
		list := []any{}
		for _, u := range s.users {
			list = append(list, s.userJSON(u))
		}
		c.json(list)
	})
	s.route("GET /Users/{id}", signedIn, s.withUser(func(c *call, u *user) { c.json(s.userJSON(u)) }))
	s.route("POST /Users/New", admin, s.createUser)
	s.route("POST /Users/{id}/Policy", admin, s.withUser(s.setPolicy))
	s.route("DELETE /Users/{id}", admin, s.withUser(s.deleteUser))

	s.route("GET /Sessions", signedIn, func(c *call) {
		list := []any{}
		for _, x := range s.sessions {
			if c.who.admin() || x.user == nil || x.user == c.who.user() {
				list = append(list, s.sessionJSON(x))
			}
		}
		c.json(list)
	})
	s.route("POST /Sessions/{id}/Playing/Stop", signedIn, s.withSession(func(c *call, _ *session) {
		c.done() // It only asks the player to stop.
	}))
	s.route("POST /Sessions/{id}/Message", signedIn, s.withSession(func(c *call, _ *session) {
		var in struct {
			Header, Text string
			TimeoutMs    *int64
		}
		if !c.read(&in) {
			return
		}
		if in.Text == "" {
			c.fail(http.StatusBadRequest)
			return
		}
		c.done()
	}))
	s.route("DELETE /Videos/ActiveEncodings", signedIn, func(c *call) {
		if q := c.r.URL.Query(); q.Get("deviceId") == "" || q.Get("playSessionId") == "" {
			c.fail(http.StatusBadRequest)
			return
		}
		c.done()
	})

	s.route("GET /Library/MediaFolders", admin, func(c *call) {
		list := []any{}
		for _, l := range s.libraries {
			folder := map[string]any{"Id": l.ID, "Name": l.Name, "ServerId": s.info.ID, "IsFolder": true, "Type": "CollectionFolder"}
			if l.CollectionType != "" {
				folder["CollectionType"] = l.CollectionType
			}
			list = append(list, folder)
		}
		c.json(map[string]any{"Items": list, "TotalRecordCount": len(list), "StartIndex": 0})
	})
	s.route("GET /Items/{id}", signedIn, s.withItem(func(c *call, i item) {
		if c.who.user() == nil {
			c.fail(http.StatusBadRequest) // An API key has to name a user.
			return
		}
		kind := "Movie"
		if i.channel {
			kind = "TvChannel"
		}
		c.json(map[string]any{"Id": i.id, "Name": i.name, "ServerId": s.info.ID, "ParentId": i.library, "MediaType": "Video", "Type": kind})
	}))
	s.route("GET /Items/{id}/File", signedIn, s.withItem(serveMedia))
	s.route("GET /Items/{id}/Download", signedIn, func(c *call) {
		if u := c.who.user(); u != nil {
			if ok, err := u.policy.Bool(core.FieldEnableContentDownloading); err != nil || !ok {
				c.fail(http.StatusForbidden)
				return
			}
		}
		s.withItem(serveMedia)(c)
	})
	// The real server does not ask who is calling here either.
	s.route("GET /Videos/{id}/{file}", public, func(c *call) {
		file := c.r.PathValue("file")
		i, ok := s.items[c.id()]
		if !ok || file != "stream" && !strings.HasPrefix(file, "stream.") {
			c.fail(http.StatusNotFound)
			return
		}
		serveMedia(c, i)
	})
}

// wizard lets everyone in until the setup is finished, and then administrators.
func (s *Server) wizard(h func(*call)) func(*call) {
	return func(c *call) {
		if s.info.StartupWizardCompleted {
			who, ok := s.authenticate(c.r)
			if !ok {
				c.fail(http.StatusUnauthorized)
				return
			}
			if !who.admin() {
				c.fail(http.StatusForbidden)
				return
			}
		}
		h(c)
	}
}

func (s *Server) nameFirstUser(c *call) {
	var in struct{ Name, Password string }
	if !c.read(&in) {
		return
	}
	switch {
	case len(s.users) == 0:
		c.fail(http.StatusNotFound)
	case s.users[0].password != "":
		c.fail(http.StatusForbidden)
	case in.Password == "" || !validName(in.Name):
		c.fail(http.StatusBadRequest)
	default:
		s.users[0].name, s.users[0].password = in.Name, in.Password
		c.done()
	}
}

func (s *Server) withUser(h func(*call, *user)) func(*call) {
	return func(c *call) {
		if id := c.id(); !isID(id) || strings.Trim(id, "0") == "" {
			c.fail(http.StatusBadRequest)
			return
		}
		if u := s.userByID(c.id()); u != nil {
			h(c, u)
			return
		}
		c.fail(http.StatusNotFound)
	}
}

// withSession lets a user without admin rights reach only their own sessions and
// those of API keys.
func (s *Server) withSession(h func(*call, *session)) func(*call) {
	return func(c *call) {
		for _, x := range s.sessions {
			if x.id != c.id() {
				continue
			}
			if !c.who.admin() && x.user != nil && x.user != c.who.user() {
				c.fail(http.StatusForbidden)
				return
			}
			h(c, x)
			return
		}
		c.fail(http.StatusNotFound)
	}
}

func (s *Server) withItem(h func(*call, item)) func(*call) {
	return func(c *call) {
		i, ok := s.items[c.id()]
		if !ok || !i.channel && !canSee(c.who.user(), i.library) {
			c.fail(http.StatusNotFound)
			return
		}
		h(c, i)
	}
}

// canSee is always true for an API key, which has no user.
func canSee(u *user, library string) bool {
	if u == nil {
		return true
	}
	if all, err := u.policy.Bool(core.FieldEnableAllFolders); err == nil && all {
		return true
	}
	folders, err := u.policy.List(core.FieldEnabledFolders)
	return err == nil && slices.Contains(folders, library)
}

func serveMedia(c *call, i item) {
	c.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(c, c.r, "", time.Time{}, strings.NewReader("media of "+i.name))
}

func (s *Server) userByID(id string) *user {
	for _, u := range s.users {
		if u.id == id {
			return u
		}
	}
	return nil
}

func (s *Server) userByName(name string) *user {
	for _, u := range s.users {
		if strings.EqualFold(u.name, name) {
			return u
		}
	}
	return nil
}

func validName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -'._@+", r)
	})
}

// createUser makes an account without a password if none is given, as the real
// server does.
func (s *Server) createUser(c *call) {
	var in struct{ Name, Password string }
	if !c.read(&in) {
		return
	}
	if !validName(in.Name) || s.userByName(in.Name) != nil {
		c.fail(http.StatusBadRequest)
		return
	}
	u := &user{id: newID(), name: in.Name, password: in.Password, policy: newPolicy()}
	s.users = append(s.users, u)
	c.json(s.userJSON(u))
}

func (s *Server) setPolicy(c *call, u *user) {
	var sent map[string]json.RawMessage
	if !c.read(&sent) {
		return
	}
	p, err := storedPolicy(sent)
	if err != nil {
		c.fail(http.StatusBadRequest)
		return
	}
	next := user{policy: p}
	if u.admin() && (next.disabled() || !next.admin() && s.admins() == 1) {
		c.fail(http.StatusForbidden)
		return
	}
	before := u.disabled()
	u.policy = p
	if !before && u.disabled() {
		s.endSessions(func(x *session) bool { return x.user == u })
	}
	c.done()
}

// deleteUser signs the user out even if it then refuses to delete them.
func (s *Server) deleteUser(c *call, u *user) {
	s.endSessions(func(x *session) bool { return x.user == u })
	switch {
	case len(s.users) == 1:
		c.fail(http.StatusInternalServerError)
		return
	case u.admin() && s.admins() == 1:
		c.fail(http.StatusBadRequest)
		return
	}
	s.removeUser(u)
	c.done()
}

func (s *Server) removeUser(u *user) {
	s.endSessions(func(x *session) bool { return x.user == u })
	s.users = slices.DeleteFunc(s.users, func(x *user) bool { return x == u })
}

func (s *Server) admins() int {
	n := 0
	for _, u := range s.users {
		if u.admin() {
			n++
		}
	}
	return n
}

// date writes up to seven decimals, and all seven if they are zeros, as the server does.
func date(t time.Time) string {
	t = t.UTC().Truncate(100 * time.Nanosecond)
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05.0000000Z")
	}
	return t.Format("2006-01-02T15:04:05.9999999Z")
}

func (s *Server) userJSON(u *user) map[string]any {
	out := map[string]any{
		"Name": u.name, "ServerId": s.info.ID, "Id": u.id, "EnableAutoLogin": false,
		"HasPassword": u.password != "", "HasConfiguredPassword": u.password != "", "HasConfiguredEasyPassword": false,
		"Configuration": map[string]any{"PlayDefaultAudioTrack": true, "SubtitleMode": "Default"},
		"Policy":        u.policy,
	}
	if !u.lastLogin.IsZero() {
		out["LastLoginDate"] = date(u.lastLogin)
	}
	if !u.lastActivity.IsZero() {
		out["LastActivityDate"] = date(u.lastActivity)
	}
	return out
}

func (s *Server) sessionJSON(x *session) map[string]any {
	out := map[string]any{
		"Id": x.id, "ServerId": s.info.ID, "Client": x.client.client, "ApplicationVersion": x.client.version,
		"DeviceId": x.client.deviceID, "DeviceName": x.client.device, "RemoteEndPoint": "192.0.2.10",
		"LastActivityDate": date(x.last), "IsActive": true, "UserId": strings.Repeat("0", 32),
		"PlayState": map[string]any{"CanSeek": x.nowPlaying != nil, "IsPaused": false},
	}
	if x.user != nil {
		out["UserId"], out["UserName"] = x.user.id, x.user.name
	}
	if x.nowPlaying != nil {
		out["NowPlayingItem"] = map[string]any{"Id": x.nowPlaying.ItemID, "Name": x.nowPlaying.Name, "MediaType": "Video"}
	}
	return out
}
