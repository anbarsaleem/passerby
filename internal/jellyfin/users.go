package jellyfin

import (
	"context"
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
			return nil, fmt.Errorf("list users: %w", err)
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

// CreateUser implements core.UserAPI. If the account was made but its policy is
// unreadable, it returns an error and a user with the ID, which should be deleted.
func (c *Client) CreateUser(ctx context.Context, name string, password core.Secret) (core.User, error) {
	if password.IsEmpty() {
		return core.User{}, fmt.Errorf("create user: %w", core.ErrEmptyPassword)
	}
	if name == "" {
		return core.User{}, errors.New("create user: the name is empty")
	}
	var out wireUser
	err := c.do(ctx, request{
		method: http.MethodPost, path: "/Users/New",
		body: struct{ Name, Password string }{name, password.Reveal()},
		out:  &out, secrets: []core.Secret{password},
	})
	if err != nil {
		return core.User{}, fmt.Errorf("create user: %w", err)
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

// DeleteUser implements core.UserAPI.
func (c *Client) DeleteUser(ctx context.Context, userID string) error {
	if err := checkUserID(userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := c.do(ctx, request{method: http.MethodDelete, path: "/Users/" + userID}); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}
