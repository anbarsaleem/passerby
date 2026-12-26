// Package guard is an optional reverse proxy that requires a valid sign-in for
// media addresses.
//
// Jellyfin serves some of them to anyone, so a saved address would keep working
// after a user has expired.
//
// Planned API:
//
//	type Options struct {
//		Upstream *url.URL
//		CacheTTL time.Duration // How long a token check may be reused.
//		Log      *slog.Logger
//	}
//	func New(Options) (http.Handler, error)
//
// It denies a request when it cannot tell whether the sign-in is valid.
package guard
