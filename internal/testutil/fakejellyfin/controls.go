package fakejellyfin

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// Session is a device that AddSession signed in.
type Session struct {
	ID       string
	DeviceID string
	Token    core.Secret
}

// SetInfo changes what the server says about itself.
func (s *Server) SetInfo(info core.ServerInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info = info
}

// SetClock changes what the Date header says. A zero time leaves it out.
func (s *Server) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *Server) dateHeader() []string {
	s.mu.Lock()
	now := s.now
	s.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	if now().IsZero() {
		return nil
	}
	return []string{now().UTC().Format(http.TimeFormat)}
}

// Info returns what the server says about itself.
func (s *Server) Info() core.ServerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// AddUser adds a user with the server's default policy and returns the id.
func (s *Server) AddUser(name, password string, isAdmin bool) string {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validName(name) || s.userByName(name) != nil {
		s.t.Fatalf("fakejellyfin: the name %q is invalid or taken", name)
	}
	u := &user{id: newID(), name: name, password: password, policy: newPolicy()}
	if isAdmin {
		u.policy = newAdminPolicy()
	}
	s.users = append(s.users, u)
	return u.id
}

// User returns the user as the server has it now.
func (s *Server) User(id string) (core.User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.userByID(normalID(id))
	if u == nil {
		return core.User{}, false
	}
	return core.User{
		ID: u.id, Name: u.name, HasPassword: u.password != "",
		LastLogin: u.lastLogin, LastActivity: u.lastActivity, Policy: u.policy,
	}, true
}

// EditPolicy changes a policy directly, without the server's rules or their
// effects: disabling a user this way leaves their tokens in place.
func (s *Server) EditPolicy(userID string, edit func(*core.Policy)) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	edit(&s.mustUser(userID).policy)
}

// RemoveUser deletes a user, as another admin might at any moment.
func (s *Server) RemoveUser(userID string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeUser(s.mustUser(userID))
}

// AddAPIKey returns a new API key.
func (s *Server) AddAPIKey() core.Secret {
	s.mu.Lock()
	defer s.mu.Unlock()
	return core.NewSecret(s.addAPIKey("test"))
}

func (s *Server) addAPIKey(app string) string {
	key := newID()
	s.apiKeys = append(s.apiKeys, apiKey{key, app})
	return key
}

// APIKeys returns the names of the programs that have a key, oldest first.
func (s *Server) APIKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var apps []string
	for _, k := range s.apiKeys {
		apps = append(apps, k.app)
	}
	return apps
}

// APIKeyName returns the name of the program that a key was made for.
func (s *Server) APIKeyName(key core.Secret) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.apiKeys {
		if k.token == key.Reveal() {
			return k.app
		}
	}
	return ""
}

// RevokeAPIKeys deletes all keys.
func (s *Server) RevokeAPIKeys() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeys = nil
}

// ReopenWizard makes the setup wizard unfinished, as on a new server.
func (s *Server) ReopenWizard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info.StartupWizardCompleted = false
}

// StartOver puts a new, empty server in the place of this one.
func (s *Server) StartOver() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users, s.sessions, s.apiKeys = nil, nil, nil
	s.info.ID, s.info.StartupWizardCompleted = newID(), false
}

// AddSession signs a user in on a new device. An empty userID gives a session
// that belongs to an API key, which has no token here. Every user can see it.
func (s *Server) AddSession(userID, deviceName string) Session {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	info := clientInfo{client: "Fake Client", device: deviceName, deviceID: newID(), version: "1.0"}
	if userID == "" {
		x := &session{id: newID(), client: info}
		s.sessions = append(s.sessions, x)
		return Session{ID: x.id, DeviceID: info.deviceID}
	}
	x := s.signIn(s.mustUser(userID), info)
	return Session{ID: x.id, DeviceID: info.deviceID, Token: core.NewSecret(x.token)}
}

// Sessions returns the sessions the server has now.
func (s *Server) Sessions() []core.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []core.Session
	for _, x := range s.sessions {
		out := core.Session{
			ID: x.id, DeviceID: x.client.deviceID, DeviceName: x.client.device, Client: x.client.client, LastActivity: x.last,
		}
		if x.user != nil {
			out.UserID, out.UserName = x.user.id, x.user.name
		}
		if x.nowPlaying != nil {
			playing := *x.nowPlaying
			out.NowPlaying = &playing
		}
		list = append(list, out)
	}
	return list
}

// Play makes a session play an item.
func (s *Server) Play(sessionID, itemID string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.items[itemID]
	for _, x := range s.sessions {
		if ok && x.id == sessionID {
			x.nowPlaying = &core.NowPlaying{ItemID: i.id, Name: i.name}
			return
		}
	}
	s.t.Fatalf("fakejellyfin: no session %q or no item %q", sessionID, itemID)
}

// AddLibrary adds a library and returns its id. The type may be empty.
func (s *Server) AddLibrary(name, collectionType string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := core.Library{ID: newID(), Name: name, CollectionType: collectionType}
	s.libraries = append(s.libraries, l)
	return l.ID
}

// RemoveLibrary removes a library.
func (s *Server) RemoveLibrary(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.libraries = slices.DeleteFunc(s.libraries, func(l core.Library) bool { return l.ID == id })
}

// RenameLibrary changes the name and keeps the id.
func (s *Server) RenameLibrary(id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.libraries {
		if s.libraries[i].ID == id {
			s.libraries[i].Name = name
		}
	}
}

// AddItem adds a playable item to a library and returns its id.
func (s *Server) AddItem(libraryID, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := item{id: newID(), name: name, library: libraryID}
	s.items[i.id] = i
	return i.id
}

// AddChannel adds a live TV channel, which is in no library, and returns its id.
func (s *Server) AddChannel(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := item{id: newID(), name: name, channel: true}
	s.items[i.id] = i
	return i.id
}

// SetQuickConnect turns Quick Connect on or off. It starts on.
func (s *Server) SetQuickConnect(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quickOff = !on
}

// ApproveQuickConnect does what a person does when they enter the code. The server
// signs the new device in at this moment, not when it asks for its token.
func (s *Server) ApproveQuickConnect(code, userID string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.mustUser(userID)
	for _, q := range s.quickConnect {
		if q.code == code {
			q.answer = s.signInJSON(u, q.client)
			return
		}
	}
	s.t.Fatalf("fakejellyfin: no Quick Connect request with code %q", code)
}

// ExpireQuickConnect forgets all pending requests.
func (s *Server) ExpireQuickConnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.quickConnect)
}

func (s *Server) mustUser(id string) *user {
	s.t.Helper()
	u := s.userByID(normalID(id))
	if u == nil {
		s.t.Fatalf("fakejellyfin: no user %q", id)
	}
	return u
}

// newCode returns six digits that no pending request uses.
func (s *Server) newCode() string {
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			panic(err)
		}
		code := fmt.Sprintf("%06d", n)
		taken := false
		for _, q := range s.quickConnect {
			taken = taken || q.code == code
		}
		if !taken {
			return code
		}
	}
}
