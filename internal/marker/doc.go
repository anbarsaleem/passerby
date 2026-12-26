// Package marker stores a core.Marker in a user's policy and reads it back.
//
// The marker is a blocked tag, so it lives on the server with the user and
// jellyttl needs no database. This package alone defines its format.
//
// Planned API:
//
//	func Lookup(core.Policy) (core.MarkerLookup, error)
//	func Set(*core.Policy, core.Marker) error // Replaces any earlier marker.
//	func Remove(*core.Policy) error
//
// Lookup fails closed: anything that resembles a marker but is damaged,
// duplicated or of an unknown version is core.MarkerMalformed, and an error means
// the policy could not be read at all. Set and Remove leave other tags alone.
// The format must not contain a comma, because the server uses it as a separator.
package marker
