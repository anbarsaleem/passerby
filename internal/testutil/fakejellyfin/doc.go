// Package fakejellyfin is an in-memory Jellyfin server for tests.
//
// It imitates the behaviour that matters for safety, such as a new user having
// full access. It is written from the behaviour of the HTTP API and its public
// description, not from Jellyfin's source code.
//
// It limits items by library only. It stores but does not apply blocked tags,
// ratings, schedules and playback rights. The limit of sessions holds only for
// sign-ins with a password.
package fakejellyfin
