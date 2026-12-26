package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// ListUsers implements core.UserAPI. One unreadable user fails the whole list.
func (c *Client) ListUsers(ctx context.Context) ([]core.User, error) {
	var out []wireUser
	err := c.do(ctx, request{method: http.MethodGet, path: "/Users", out: &out})
	if err == nil && out == nil {
		err = errBadAnswer()
	}
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	users := make([]core.User, 0, len(out))
	for _, w := range out {
		user, err := w.user()
		if err != nil {
			return nil, fmt.Errorf("list users: user %q: %w", core.SanitizeTextLimit(w.ID, 64), err)
		}
		users = append(users, user)
	}
	return users, nil
}

// GetUser implements core.UserAPI.
func (c *Client) GetUser(ctx context.Context, userID string) (core.User, error) {
	if err := checkUserID(userID); err != nil {
		return core.User{}, fmt.Errorf("read user: %w", err)
	}
	var out wireUser
	err := c.do(ctx, request{method: http.MethodGet, path: "/Users/" + userID, out: &out})
	if err != nil {
		return core.User{}, fmt.Errorf("read user: %w", err)
	}
	user, err := out.user()
	if err == nil && plainID(user.ID) != plainID(userID) {
		err = errBadAnswer()
	}
	if err != nil {
		return core.User{}, fmt.Errorf("read user: %w", err)
	}
	return user, nil
}

// CreateUser implements core.UserAPI.
func (c *Client) CreateUser(ctx context.Context, name string, password core.Secret) (core.User, error) {
	if password.IsEmpty() {
		return core.User{}, fmt.Errorf("create user: %w", core.ErrEmptyPassword)
	}
	if name == "" {
		return core.User{}, errors.New("create user: the name is empty")
	}
	var raw json.RawMessage
	err := c.do(ctx, request{
		method: http.MethodPost, path: "/Users/New",
		body: struct{ Name, Password string }{name, password.Reveal()},
		out:  &raw, sensitive: true, creates: true,
	})
	if err != nil {
		return core.User{}, fmt.Errorf("create user: %w", err)
	}
	// Read the ID by itself, so that it survives a problem in any other field.
	var created struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(raw, &created) != nil || checkUserID(created.ID) != nil {
		return core.User{}, fmt.Errorf("create user: %w: %w", core.ErrOutcomeUnknown, errBadAnswer())
	}
	var out wireUser
	if json.Unmarshal(raw, &out) != nil {
		return core.User{ID: created.ID}, fmt.Errorf("create user: %w", errBadAnswer())
	}
	user, err := out.user()
	if err != nil {
		return user, fmt.Errorf("create user: %w", err)
	}
	return user, nil
}

// SetPolicy implements core.UserAPI.
func (c *Client) SetPolicy(ctx context.Context, userID string, policy core.Policy) error {
	if err := checkUserID(userID); err != nil {
		return fmt.Errorf("set policy: %w", err)
	}
	body, err := policy.JSON()
	if err != nil {
		return fmt.Errorf("set policy: %w", err)
	}
	err = c.do(ctx, request{method: http.MethodPost, path: "/Users/" + userID + "/Policy", body: body})
	if err != nil {
		return fmt.Errorf("set policy: %w", err)
	}
	return nil
}

// DeleteUser implements core.UserAPI. A proxy can answer 404 as well, so it only
// reports ErrNotFound once the user list confirms it.
func (c *Client) DeleteUser(ctx context.Context, userID string) error {
	if err := checkUserID(userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	err := c.do(ctx, request{method: http.MethodDelete, path: "/Users/" + userID})
	if errors.Is(err, core.ErrNotFound) {
		err = c.confirmGone(ctx, userID)
	}
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}

// confirmGone returns ErrNotFound if the user does not exist, else ErrUnavailable.
func (c *Client) confirmGone(ctx context.Context, userID string) error {
	users, err := c.ListUsers(ctx)
	if err != nil {
		// Not wrapped: err may itself be ErrNotFound.
		return fmt.Errorf("%w: it answered 404 and the user list could not be read", core.ErrUnavailable)
	}
	for _, user := range users {
		if plainID(user.ID) == plainID(userID) {
			return fmt.Errorf("%w: it answered 404 but the user still exists", core.ErrUnavailable)
		}
	}
	return core.ErrNotFound
}
