// Package ttl turns what a person types into an expiry time, and back.
//
// Planned API:
//
//	func Parse(s string) (time.Duration, error)               // "90m", "12h", "3d", "2w", "1d12h"
//	func ParseExpiry(s string, now time.Time) (time.Time, error) // A duration or a date and time.
//	func Format(time.Duration) string                         // "2d 4h"
//
// It is pure: no I/O and no clock of its own. It rejects zero, negative,
// overflowing and absurdly long values.
package ttl
