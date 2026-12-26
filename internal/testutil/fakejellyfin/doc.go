// Package fakejellyfin is an in-memory Jellyfin server for tests.
//
// Planned API:
//
//	func New(t testing.TB) *Server // Listens on loopback and closes with the test.
//	func (*Server) URL() string
//	func (*Server) AddUser(name, password string, admin bool) (userID string)
//	func (*Server) AddAPIKey() core.Secret
//	func (*Server) AddSession(userID string) (sessionID string)
//	func (*Server) Fail(method, path string, status int) // The next matching request.
//	func (*Server) Requests() []Request
//
// It imitates the behaviour that matters for safety: a new user can see and
// download everything, a policy write replaces the whole policy, lists are
// joined with commas, and disabling or deleting a user revokes their tokens.
// It is written from observed behaviour, not from Jellyfin's source code.
package fakejellyfin
