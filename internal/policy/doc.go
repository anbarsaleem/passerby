// Package policy decides what a temporary user may do.
//
// Planned API:
//
//	type Preset struct{ Name, Description string }
//	func Presets() []Preset
//	type Options struct {
//		Preset     string   // Empty means the default, view only.
//		LibraryIDs []string // Empty means every library.
//		MaxStreams int      // Zero means the preset's value.
//	}
//	func Apply(base core.Policy, opts Options) (core.Policy, error)
//
// Apply starts from the policy the server returned for the new user and never
// changes base. No preset or option can grant admin rights, deletion, or
// control of other users.
package policy
