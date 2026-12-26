// Package jellyfin talks to a Jellyfin server over HTTP.
//
// It is the only package that knows URLs, headers and wire formats. Everyone
// else uses the interfaces in core.
//
// Planned API:
//
//	type Options struct {
//		BaseURL       string          // May include a path prefix.
//		Credential    core.Credential // Zero before sign-in.
//		DeviceID      string          // Stable per installation.
//		Version       string          // Of jellyttl, shown in the server's device list.
//		AllowInsecure bool            // Permit plain HTTP to a host that is not loopback.
//	}
//	func New(Options) (*Client, error) // core.ErrInsecureURL unless allowed.
//	// *Client implements core.Jellyfin.
//
// The client bounds every call in time and every response in size, does not
// send its credential to another host on a redirect, and keeps secrets out of
// errors, including the ones net/http builds from a URL.
package jellyfin
