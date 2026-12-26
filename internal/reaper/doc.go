// Package reaper ends the access of users whose time has run out.
//
// Planned API:
//
//	type Options struct {
//		Interval time.Duration
//		DryRun   bool
//		Log      *slog.Logger
//	}
//	func New(server core.Jellyfin, clock core.Clock, opts Options) *Reaper
//	func (*Reaper) RunOnce(context.Context) (Result, error)
//	func (*Reaper) Run(context.Context) error // Until ctx is cancelled.
//
// It reads each user again just before acting, and acts only on one with a
// valid, expired marker who is not an admin. One user's failure does not stop
// the others. It wakes at short intervals instead of sleeping until an expiry,
// because timers may stand still while a machine sleeps.
package reaper
