package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// ServerInfo implements core.ServerInfoAPI. It does not send the credential, so
// the server's ID can be checked before trusting it with one.
func (c *Client) ServerInfo(ctx context.Context) (core.ServerInfo, error) {
	var out struct {
		ID                     string `json:"Id"`
		ServerName             string
		Version                string
		StartupWizardCompleted bool
	}
	var header http.Header
	err := c.do(ctx, request{method: http.MethodGet, path: "/System/Info/Public", out: &out, anonymous: true, header: &header})
	if err != nil {
		return core.ServerInfo{}, fmt.Errorf("read server information: %w", err)
	}
	if out.ID == "" {
		return core.ServerInfo{}, fmt.Errorf("read server information: %w", errBadAnswer())
	}
	date, err := http.ParseTime(header.Get("Date"))
	if err != nil {
		date = time.Time{}
	}
	return core.ServerInfo{
		ID:                     out.ID,
		Name:                   out.ServerName,
		Version:                out.Version,
		StartupWizardCompleted: out.StartupWizardCompleted,
		Date:                   date,
	}, nil
}

// SignInWithPassword implements core.AuthAPI.
func (c *Client) SignInWithPassword(ctx context.Context, name string, password core.Secret) (core.SignIn, error) {
	return c.signIn(ctx, "/Users/AuthenticateByName", struct{ Username, Pw string }{name, password.Reveal()})
}

// SignInWithQuickConnect implements core.AuthAPI.
func (c *Client) SignInWithQuickConnect(ctx context.Context, secret core.Secret) (core.SignIn, error) {
	if secret.IsEmpty() {
		return core.SignIn{}, errors.New("sign in: the Quick Connect secret is empty")
	}
	return c.signIn(ctx, "/Users/AuthenticateWithQuickConnect", struct{ Secret string }{secret.Reveal()})
}

func (c *Client) signIn(ctx context.Context, path string, body any) (core.SignIn, error) {
	var out struct {
		User        wireUser
		AccessToken core.Secret
		ServerID    string `json:"ServerId"`
	}
	err := c.do(ctx, request{
		method: http.MethodPost, path: path, body: body, out: &out,
		anonymous: true, sensitive: true,
	})
	if err != nil {
		return core.SignIn{}, fmt.Errorf("sign in: %w", err)
	}
	if out.AccessToken.IsEmpty() || out.ServerID == "" {
		return core.SignIn{}, fmt.Errorf("sign in: %w", errBadAnswer())
	}
	user, err := out.User.user()
	if err != nil {
		return core.SignIn{}, fmt.Errorf("sign in: %w", err)
	}
	return core.SignIn{User: user, Token: out.AccessToken, ServerID: out.ServerID}, nil
}

// QuickConnectEnabled implements core.AuthAPI.
func (c *Client) QuickConnectEnabled(ctx context.Context) (bool, error) {
	var out *bool
	err := c.do(ctx, request{method: http.MethodGet, path: "/QuickConnect/Enabled", out: &out, anonymous: true})
	if err == nil && out == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return false, fmt.Errorf("check Quick Connect: %w", err)
	}
	return *out, nil
}

// InitiateQuickConnect implements core.AuthAPI.
func (c *Client) InitiateQuickConnect(ctx context.Context) (core.QuickConnect, error) {
	var out struct {
		Code   string
		Secret core.Secret
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/QuickConnect/Initiate", out: &out, anonymous: true})
	if err == nil && (out.Code == "" || out.Secret.IsEmpty()) {
		err = errBadAnswer()
	}
	if err != nil {
		return core.QuickConnect{}, fmt.Errorf("start Quick Connect: %w", err)
	}
	return core.QuickConnect{Code: out.Code, Secret: out.Secret}, nil
}

// QuickConnectApproved implements core.AuthAPI. The server only accepts the
// secret in the query, which is why errors must never show a URL.
func (c *Client) QuickConnectApproved(ctx context.Context, secret core.Secret) (bool, error) {
	if secret.IsEmpty() {
		return false, errors.New("check Quick Connect approval: the secret is empty")
	}
	var out struct{ Authenticated *bool }
	err := c.do(ctx, request{
		method: http.MethodGet, path: "/QuickConnect/Connect", query: url.Values{"secret": {secret.Reveal()}},
		out: &out, anonymous: true, sensitive: true,
	})
	if err == nil && out.Authenticated == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return false, fmt.Errorf("check Quick Connect approval: %w", err)
	}
	return *out.Authenticated, nil
}

// VerifyAdmin implements core.AuthAPI.
func (c *Client) VerifyAdmin(ctx context.Context) (core.Identity, error) {
	identity, err := c.verifyAdmin(ctx)
	if err != nil {
		return core.Identity{}, fmt.Errorf("check admin rights: %w", err)
	}
	return identity, nil
}

func (c *Client) verifyAdmin(ctx context.Context) (core.Identity, error) {
	identity := core.Identity{IsAPIKey: c.credential.Kind == core.CredentialAPIKey}
	if !identity.IsAPIKey {
		// API keys have no user, so only user tokens can ask this.
		user, err := c.currentAdmin(ctx)
		if err != nil {
			return core.Identity{}, err
		}
		identity.UserID, identity.UserName = user.ID, user.Name
	}
	// Only admins may call this endpoint, so it proves the rights of either kind.
	var providers []struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/Auth/Providers", out: &providers})
	switch {
	case errors.Is(err, core.ErrForbidden):
		return core.Identity{}, core.ErrNotAdmin
	case err != nil:
		return core.Identity{}, err
	}
	for _, provider := range providers {
		if provider.ID != "" {
			return identity, nil
		}
	}
	return core.Identity{}, errBadAnswer() // A real server always has a provider.
}

func (c *Client) currentAdmin(ctx context.Context) (core.User, error) {
	var out wireUser
	if err := c.do(ctx, request{method: http.MethodGet, path: "/Users/Me", out: &out}); err != nil {
		return core.User{}, err
	}
	user, err := out.user()
	if err != nil {
		return core.User{}, err
	}
	disabled, err := user.Policy.IsDisabled()
	if err != nil {
		return core.User{}, err
	}
	admin, err := user.Policy.IsAdministrator()
	if err != nil {
		return core.User{}, err
	}
	if disabled {
		return core.User{}, fmt.Errorf("%w: it is disabled", core.ErrNotAdmin)
	}
	if !admin {
		return core.User{}, core.ErrNotAdmin
	}
	return user, nil
}

// Logout implements core.AuthAPI.
func (c *Client) Logout(ctx context.Context) error {
	if c.credential.Kind == core.CredentialAPIKey {
		return errors.New("sign out: an API key cannot sign out, revoke it in the dashboard")
	}
	if err := c.do(ctx, request{method: http.MethodPost, path: "/Sessions/Logout"}); err != nil {
		return fmt.Errorf("sign out: %w", err)
	}
	return nil
}
