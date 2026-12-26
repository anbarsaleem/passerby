package jellyfin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const (
	clientName      = "jellyttl"
	defaultTimeout  = 15 * time.Second
	maxResponseSize = 8 << 20
	maxHeaderSize   = 64 << 10
)

var _ core.Jellyfin = (*Client)(nil)

// Options configures a Client.
type Options struct {
	// BaseURL is the server's address and may include a path prefix.
	BaseURL string
	// Credential is the zero value before sign-in.
	Credential core.Credential
	// DeviceID must be stable per installation.
	DeviceID string
	// Version is jellyttl's own, shown in the server's device list.
	Version string
	// AllowInsecure permits plain HTTP to private addresses, never to public ones.
	AllowInsecure bool
	// Timeout limits each call. Zero means 15 seconds.
	Timeout time.Duration
}

// Client is a core.Jellyfin. It is safe for concurrent use.
type Client struct {
	base       string // Escaped, without a trailing slash.
	credential core.Credential
	deviceID   string
	version    string
	timeout    time.Duration
	http       *http.Client
}

// New checks the options and makes a client. It does not contact the server.
func New(opts Options) (*Client, error) {
	base, err := parseBaseURL(opts.BaseURL, opts.AllowInsecure)
	if err != nil {
		return nil, err
	}
	if err := checkCredential(opts.Credential); err != nil {
		return nil, err
	}
	// The server rejects sign-ins that lack either value.
	if opts.DeviceID == "" {
		return nil, errors.New("the device ID is empty")
	}
	if opts.Version == "" {
		opts.Version = "unknown"
	}
	if opts.Timeout < 0 {
		return nil, errors.New("the timeout is negative")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	return &Client{
		base:       trimmedURL(base),
		credential: opts.Credential,
		deviceID:   opts.DeviceID,
		version:    opts.Version,
		timeout:    opts.Timeout,
		http: &http.Client{
			Transport:     newTransport(base.Scheme == "http", opts.AllowInsecure),
			CheckRedirect: checkRedirect,
		},
	}, nil
}

func checkCredential(c core.Credential) error {
	if c.Token.IsEmpty() {
		if c.Kind != "" {
			return errors.New("the credential has no token")
		}
		return nil
	}
	switch c.Kind {
	case core.CredentialUserToken, core.CredentialAPIKey:
		return nil
	}
	return errors.New("the credential has an unknown kind")
}

// authorization builds the header value. The server URL-decodes each part.
func (c *Client) authorization(withToken bool) string {
	header := fmt.Sprintf(`MediaBrowser Client="%s", Device="%s", DeviceId="%s", Version="%s"`,
		clientName, clientName, url.QueryEscape(c.deviceID), url.QueryEscape(c.version))
	if withToken {
		header += fmt.Sprintf(`, Token="%s"`, url.QueryEscape(c.credential.Token.Reveal()))
	}
	return header
}
