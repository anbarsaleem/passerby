package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/anbarsaleem/passerby/internal/core"
)

// A new server takes the calls of its setup wizard from anyone. Once the wizard is
// finished, they need an administrator.

// MakeFirstUser creates the server's first user, an administrator without a
// password, unless there is a user already.
func (c *Client) MakeFirstUser(ctx context.Context) error {
	var out struct{ Name string }
	err := c.do(ctx, request{method: http.MethodGet, path: "/Startup/User", out: &out, anonymous: true})
	if err == nil && out.Name == "" {
		err = errBadAnswer()
	}
	if err != nil {
		return fmt.Errorf("make the first user: %w", err)
	}
	return nil
}

// NameFirstUser gives the first user a name and a password. It returns
// core.ErrForbidden, and changes nothing, if that user has a password already.
func (c *Client) NameFirstUser(ctx context.Context, name string, password core.Secret) error {
	if password.IsEmpty() {
		return fmt.Errorf("name the first user: %w", core.ErrEmptyPassword)
	}
	err := c.do(ctx, request{
		method: http.MethodPost, path: "/Startup/User", body: struct{ Name, Password string }{name, password.Reveal()},
		anonymous: true, sensitive: true,
	})
	if err != nil {
		return fmt.Errorf("name the first user: %w", err)
	}
	return nil
}

// FinishWizard closes the setup wizard. With an administrator's token it works
// even if someone else was faster.
func (c *Client) FinishWizard(ctx context.Context) error {
	if err := c.do(ctx, request{method: http.MethodPost, path: "/Startup/Complete"}); err != nil {
		return fmt.Errorf("finish the setup wizard: %w", err)
	}
	return nil
}

// APIKey is a key as the server lists it. App is untrusted text.
type APIKey struct {
	App string
	Key core.Secret
}

// ListAPIKeys returns the keys of all programs.
func (c *Client) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	var out struct {
		Items []struct {
			AppName     string
			AccessToken core.Secret
		}
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/Auth/Keys", out: &out})
	if err == nil && out.Items == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	keys := make([]APIKey, len(out.Items))
	for i, item := range out.Items {
		keys[i] = APIKey{App: item.AppName, Key: item.AccessToken}
	}
	return keys, nil
}

// CreateAPIKey makes a key. The server does not say which: see ListAPIKeys.
func (c *Client) CreateAPIKey(ctx context.Context, app string) error {
	err := c.do(ctx, request{method: http.MethodPost, path: "/Auth/Keys", query: url.Values{"app": {app}}})
	if err != nil {
		return fmt.Errorf("make an API key: %w", err)
	}
	return nil
}

var plainKey = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)

// DeleteAPIKey revokes a key. It is not an error if there is no such key.
func (c *Client) DeleteAPIKey(ctx context.Context, key core.Secret) error {
	if !plainKey.MatchString(key.Reveal()) {
		return errors.New("delete the API key: it is not one that a Jellyfin server makes")
	}
	// The key is in the path, so nothing that the server answers may be shown.
	err := c.do(ctx, request{method: http.MethodDelete, path: "/Auth/Keys/" + key.Reveal(), sensitive: true})
	if err != nil {
		return fmt.Errorf("delete the API key: %w", err)
	}
	return nil
}
