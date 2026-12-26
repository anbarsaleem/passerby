// Package config remembers servers and their credentials between runs.
//
// Planned API:
//
//	type Server struct {
//		Name, URL, ServerID, DeviceID string
//		AllowInsecure                 bool
//	}
//	func Open(getenv func(string) string) (*Store, error)
//	func (*Store) Servers() []Server
//	func (*Store) Default() (Server, error)
//	func (*Store) SetDefault(name string) error
//	func (*Store) Save(Server, core.Credential) error
//	func (*Store) Remove(name string) error
//	func (*Store) Credential(name string) (core.Credential, error)
//
// Credentials are kept apart from the other settings, readable only by the
// owner, and files are replaced atomically.
package config
