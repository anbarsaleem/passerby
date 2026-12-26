package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/marker"
	"github.com/anbarsaleem/jellyttl/internal/policy"
)

const maxNameLength = 255

// CreateRequest describes a new temporary user.
type CreateRequest struct {
	Name  string
	Limit TimeLimit
	// Preset may be empty for the default one.
	Preset string
	// Allow and Deny hold permission names. Deny wins.
	Allow []string
	Deny  []string
	// Libraries holds names or IDs. None means every library.
	Libraries []string
	// MaxSessions is 0 for the preset's value.
	MaxSessions int
	// OnExpiry may be empty for core.ActionDelete.
	OnExpiry core.ExpiryAction
	// SkipHealthCheck creates the user even if nothing may remove it.
	SkipHealthCheck bool
	// DryRun does every check and changes nothing.
	DryRun bool
}

// Created is the result of Create.
type Created struct {
	Address string
	// Password is empty after a dry run.
	Password core.Secret
	// Guest has no ID after a dry run.
	Guest    Guest
	DryRun   bool
	Warnings []string
}

// plan is a request that passed every check.
type plan struct {
	req     CreateRequest
	options policy.Options
	marker  core.Marker // Expires is an estimate until the user exists.
	policy  core.Policy // For showing in a dry run only.
	// existing holds the plain IDs of the users that were there before.
	existing map[string]bool
	warnings []string
}

// Create makes a user and returns the password only when the server is known to
// hold the right policy. If anything fails, it removes the user again, also when
// ctx is cancelled.
func (s *Service) Create(ctx context.Context, req CreateRequest) (Created, error) {
	p, err := s.plan(ctx, req)
	if err != nil {
		return Created{}, err
	}
	result := Created{Address: s.server.URL, DryRun: req.DryRun, Warnings: p.warnings}
	if req.DryRun {
		result.Guest = s.guest(core.User{Name: req.Name, Policy: p.policy}, nil)
		return result, nil
	}
	password, err := newPassword()
	if err != nil {
		return Created{}, err
	}
	s.progress("Creating the user")
	user, err := s.client.CreateUser(ctx, req.Name, password)
	if user.ID != "" && !p.existing[plainID(user.ID)] {
		// First of all, so that the admin can find it if the process is killed now.
		if s.OnUser != nil {
			s.OnUser(user.ID)
		}
		s.progress(fmt.Sprintf("Created user %q (ID %s), not restricted yet", req.Name, user.ID))
	}
	switch {
	case user.ID != "" && p.existing[plainID(user.ID)]:
		return Created{}, fmt.Errorf("create %q: the server answered with user ID %s, which existed before; that user was not changed",
			req.Name, user.ID)
	case err != nil && user.ID != "":
		return Created{}, s.undo(ctx, req.Name, user.ID, err)
	case errors.Is(err, core.ErrOutcomeUnknown):
		return Created{}, s.undoUnknown(ctx, p, password, err)
	case err != nil:
		return Created{}, err
	}
	stored, err := s.restrict(ctx, user, p)
	if err != nil {
		return Created{}, s.undo(ctx, req.Name, user.ID, err)
	}
	result.Guest = s.guest(stored, nil)
	result.Password = password
	return result, nil
}

func (s *Service) plan(ctx context.Context, req CreateRequest) (plan, error) {
	p := plan{req: req, options: policy.Options{
		Preset: req.Preset, Allow: req.Allow, Deny: req.Deny, MaxSessions: req.MaxSessions,
	}}
	if err := CheckName(req.Name); err != nil {
		return plan{}, err
	}
	action := req.OnExpiry
	if action == "" {
		action = core.ActionDelete
	}
	if _, err := core.ParseExpiryAction(string(action)); err != nil {
		return plan{}, InputError{err}
	}
	now := s.clock.Now()
	expires, err := req.Limit.expiry(now, now)
	if err != nil {
		return plan{}, err
	}
	p.marker = core.Marker{Expires: expires, Action: action}
	if _, err := p.apply(samplePolicy()); err != nil {
		return plan{}, InputError{err}
	}
	if p.warnings, err = s.checkClock(); err != nil {
		return plan{}, err
	}

	s.progress("Checking the server")
	identity, err := s.client.VerifyAdmin(ctx)
	if err != nil {
		return plan{}, err
	}
	p.marker.CreatedBy = identity.UserID
	if p.options.LibraryIDs, err = s.resolveLibraries(ctx, req.Libraries); err != nil {
		return plan{}, err
	}
	if p.policy, err = p.apply(samplePolicy()); err != nil {
		return plan{}, err
	}
	warning, err := s.checkHealth(ctx, req.SkipHealthCheck)
	if err != nil {
		return plan{}, err
	}
	if warning != "" {
		p.warnings = append(p.warnings, warning)
	}
	p.existing, err = s.checkFree(ctx, req.Name)
	return p, err
}

// CheckNewName reports whether Create would accept the name now.
func (s *Service) CheckNewName(ctx context.Context, name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	_, err := s.checkFree(ctx, name)
	return err
}

// checkFree returns the plain IDs of all users if none has the name.
func (s *Service) checkFree(ctx context.Context, name string) (map[string]bool, error) {
	users, err := s.client.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]bool, len(users))
	for _, u := range users {
		if strings.EqualFold(u.Name, name) {
			return nil, fmt.Errorf("the name is taken by user %s", label(u))
		}
		existing[plainID(u.ID)] = true
	}
	return existing, nil
}

func (p plan) apply(base core.Policy) (core.Policy, error) {
	applied, err := policy.Apply(base, p.options)
	if err != nil {
		return core.Policy{}, err
	}
	return applied, marker.Set(&applied, p.marker)
}

// samplePolicy has just enough fields to try out the options before there is a
// user. It is never sent.
func samplePolicy() core.Policy {
	var p core.Policy
	p.SetText(core.FieldAuthenticationProviderID, "sample")
	p.SetText(core.FieldPasswordResetProviderID, "sample")
	_ = p.SetList(core.FieldBlockedTags, nil) // Cannot fail without items.
	return p
}

// restrict sets the policy and proves that the server stored it.
func (s *Service) restrict(ctx context.Context, user core.User, p plan) (core.User, error) {
	now := s.clock.Now()
	var err error
	if p.marker.Expires, err = p.req.Limit.expiry(now, now); err != nil {
		return core.User{}, err
	}
	sent, err := p.apply(user.Policy)
	if err != nil {
		return core.User{}, err
	}
	s.progress("Setting the permissions")
	if err := s.client.SetPolicy(ctx, user.ID, sent); err != nil {
		return core.User{}, err
	}
	stored, err := s.client.GetUser(ctx, user.ID)
	if err != nil {
		return core.User{}, err
	}
	if err := checkMarker(stored, p.marker); err != nil {
		return core.User{}, err
	}
	if diff := policy.Compare(sent, stored.Policy); len(diff) > 0 {
		return core.User{}, fmt.Errorf("the server did not store the permissions: %s is %s instead of %s",
			diff[0].Field, diff[0].Got, diff[0].Sent)
	}
	return stored, ctx.Err()
}

// CheckName checks the form of a new user's name, without the server.
func CheckName(name string) error {
	if err := checkName(name); err != nil {
		return InputError{err}
	}
	return nil
}

func checkName(name string) error {
	const rule = "a user name may have letters, digits, spaces and - ' . _ @ +, and no space at either end"
	allowed := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" -'._@+", r)
	}
	switch {
	case name == "":
		return errors.New("the user name is empty")
	case utf8.RuneCountInString(name) > maxNameLength:
		return fmt.Errorf("the user name is longer than %d characters", maxNameLength)
	case strings.ContainsFunc(name, func(r rune) bool { return !allowed(r) }),
		// Some letters are invisible, which SanitizeText knows.
		core.SanitizeTextLimit(name, maxNameLength) != name:
		return errors.New(rule)
	case userID.MatchString(plainID(name)):
		return errors.New("a user name must not look like a user ID, which is 32 digits and letters from a to f")
	}
	return nil
}

// resolveLibraries returns nil, which means every library, if wanted is empty.
func (s *Service) resolveLibraries(ctx context.Context, wanted []string) ([]string, error) {
	if len(wanted) == 0 {
		return nil, nil
	}
	libraries, err := s.client.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(wanted))
	for _, text := range wanted {
		id, err := findLibrary(libraries, text)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func findLibrary(libraries []core.Library, text string) (string, error) {
	var found []core.Library
	for _, l := range libraries {
		if plainID(l.ID) == plainID(text) {
			return l.ID, nil
		}
		if strings.EqualFold(l.Name, text) {
			found = append(found, l)
		}
	}
	text = core.SanitizeText(text)
	switch len(found) {
	case 1:
		return found[0].ID, nil
	case 0:
		if len(libraries) == 0 {
			return "", fmt.Errorf("unknown library %q: the server has none", text)
		}
		return "", fmt.Errorf("unknown library %q: the server has %s", text, libraryNames(libraries))
	}
	return "", fmt.Errorf("more than one library is called %q, use an ID: %s", text, libraryNames(found))
}

func libraryNames(libraries []core.Library) string {
	var names []string
	for _, l := range libraries {
		names = append(names, fmt.Sprintf("%q (ID %s)", core.SanitizeText(l.Name), core.SanitizeText(l.ID)))
	}
	return strings.Join(names, ", ")
}

// Libraries lists the server's libraries.
func (s *Service) Libraries(ctx context.Context) ([]core.Library, error) {
	return s.client.ListLibraries(ctx)
}
