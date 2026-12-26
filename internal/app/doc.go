// Package app holds the operations that the command line and the terminal UI
// share, so that both follow the same rules.
//
// Connect reaches a saved server. Planned API for the rest:
//
//	type Service struct{ ... }
//	func New(server core.Jellyfin, clock core.Clock) *Service
//	func (*Service) Create(context.Context, CreateRequest) (Created, error)
//	func (*Service) List(context.Context) ([]Guest, error)
//	func (*Service) Show(ctx context.Context, user string) (Guest, error)
//	func (*Service) Extend(ctx context.Context, user string, expires time.Time) (Guest, error)
//	func (*Service) Revoke(ctx context.Context, user string) error
//
// Create verifies that the caller is an admin first, and deletes the new user if
// their policy cannot be set. Every change to an existing user requires a valid
// marker and a user who is not an admin.
package app
