package jellyfin

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// wireTime reads the server's dates. They are for display, so a missing or
// unreadable one becomes the zero time instead of failing the whole answer.
type wireTime struct{ time.Time }

func (t *wireTime) UnmarshalJSON(data []byte) error {
	t.Time = time.Time{}
	var text string
	if json.Unmarshal(data, &text) != nil {
		return nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
		if parsed, err := time.Parse(layout, text); err == nil {
			t.Time = parsed.UTC()
			return nil
		}
	}
	return nil
}

type wireUser struct {
	ID               string `json:"Id"`
	Name             string
	HasPassword      bool
	LastLoginDate    wireTime
	LastActivityDate wireTime
	Policy           json.RawMessage
}

// user returns what it could read even when the policy is unusable, so that the
// caller of CreateUser can still delete the account.
func (w wireUser) user() (core.User, error) {
	if checkUserID(w.ID) != nil {
		return core.User{}, errBadAnswer()
	}
	u := core.User{
		ID:           w.ID,
		Name:         w.Name,
		HasPassword:  w.HasPassword,
		LastLogin:    w.LastLoginDate.Time,
		LastActivity: w.LastActivityDate.Time,
	}
	policy, err := core.ParsePolicy(w.Policy)
	if err != nil {
		reason := strings.TrimPrefix(err.Error(), core.ErrPolicyField.Error()+": ")
		return u, fmt.Errorf("%w: user %s: %s", core.ErrPolicyField, w.ID, cleanText(reason, nil))
	}
	u.Policy = policy
	return u, nil
}

// checkUserID also protects paths: an empty or crafted ID would reach another endpoint.
func checkUserID(id string) error {
	if len(id) > 64 || strings.Trim(id, "-") == "" || strings.Trim(id, "0123456789abcdefABCDEF-") != "" {
		return errors.New("invalid user ID")
	}
	return nil
}

func checkSessionID(id string) error {
	if id == "" || len(id) > 128 {
		return errors.New("invalid session ID")
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' && r != '_' {
			return errors.New("invalid session ID")
		}
	}
	return nil
}

// plainID removes the differences between the ways to write one ID.
func plainID(id string) string {
	return strings.ToLower(strings.ReplaceAll(id, "-", ""))
}
