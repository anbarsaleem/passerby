package core

import (
	"errors"
	"fmt"
)

// Sentinel errors. Wrap them with %w and test for them with errors.Is.
var (
	// ErrUnauthorized means the server did not accept the credential or password.
	ErrUnauthorized = errors.New("not signed in, or the credential is no longer valid")
	// ErrForbidden means the credential is valid but may not do this.
	ErrForbidden = errors.New("the server refused permission")
	// ErrNotFound means the user, session or request does not exist.
	ErrNotFound = errors.New("not found")
	// ErrNotAdmin means the signed-in account has no admin rights.
	ErrNotAdmin = errors.New("the account is not a Jellyfin administrator")
	// ErrServerMismatch means the server is not the one that was set up.
	ErrServerMismatch = errors.New("the server's ID is not the expected one")
	// ErrInsecureURL means a credential would have travelled unencrypted.
	ErrInsecureURL = errors.New("the server address does not use HTTPS")
	// ErrUnsupportedVersion means the server is too old or too new.
	ErrUnsupportedVersion = errors.New("unsupported Jellyfin version")
	// ErrUnavailable means the server could not be reached or gave no usable answer.
	ErrUnavailable = errors.New("the server is unavailable")
	// ErrOutcomeUnknown means a request may have been carried out without a usable
	// answer. It says nothing about whether it was.
	ErrOutcomeUnknown = errors.New("it is unknown whether the server did this")
	// ErrNotManaged means the user has no valid marker, so passerby must not
	// change or remove it.
	ErrNotManaged = errors.New("the user is not managed by passerby")
	// ErrEmptyPassword means an account without a password was about to be made.
	ErrEmptyPassword = errors.New("the password is empty")
	// ErrPolicyField means a policy field is missing or has the wrong type.
	ErrPolicyField = errors.New("unexpected user policy")

	// ErrMalformedMarker means there is a marker that cannot be trusted. It also
	// matches ErrNotManaged, so checking for that alone is always safe.
	ErrMalformedMarker = fmt.Errorf("%w: its marker is malformed", ErrNotManaged)
)
