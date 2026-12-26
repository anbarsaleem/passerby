package core

import "context"

// The interfaces below describe one server, reached with one credential fixed
// when the client was made. Accept the smallest one that does the job.
//
// Rules every implementation follows:
//   - Every method honours ctx and also has a time limit of its own.
//   - Failures match a sentinel error in this package through errors.Is where
//     one applies, and ErrUnavailable if no usable answer came back.
//   - Errors never contain a credential, password or Quick Connect secret. Those
//     can hide in request URLs, which net/http puts in its errors.

// ServerInfoAPI needs no credential.
type ServerInfoAPI interface {
	ServerInfo(ctx context.Context) (ServerInfo, error)
}

// AuthAPI signs in and checks credentials.
//
// The sign-in methods do not change the client they are called on: make a new
// client with the returned token to act as that user.
type AuthAPI interface {
	SignInWithPassword(ctx context.Context, name string, password Secret) (SignIn, error)

	QuickConnectEnabled(ctx context.Context) (bool, error)
	InitiateQuickConnect(ctx context.Context) (QuickConnect, error)
	// QuickConnectApproved asks once whether the person has approved the request.
	// The caller does the waiting. An expired request is ErrNotFound.
	QuickConnectApproved(ctx context.Context, secret Secret) (bool, error)
	// SignInWithQuickConnect exchanges an approved request for a token.
	SignInWithQuickConnect(ctx context.Context, secret Secret) (SignIn, error)

	// VerifyAdmin checks that the client's credential has admin rights and says
	// whose it is. It returns ErrNotAdmin if the credential is valid but has no
	// admin rights, and ErrUnauthorized if it is not valid.
	VerifyAdmin(ctx context.Context) (Identity, error)
	// Logout revokes the client's own user token. It is an error for an API key.
	Logout(ctx context.Context) error
}

// UserAPI manages accounts. It needs admin rights.
type UserAPI interface {
	// ListUsers returns a user whose policy cannot be read with an empty Policy,
	// so one broken account does not hide the others. Reading any field of it
	// fails: never take that for "not an admin" or "no marker".
	ListUsers(ctx context.Context) ([]User, error)
	// GetUser returns ErrNotFound if there is no such user.
	GetUser(ctx context.Context, userID string) (User, error)
	// CreateUser returns ErrEmptyPassword, without contacting the server, if
	// password is empty: the server would create an account anyone can enter.
	//
	// The server gives a new user every library and downloads, so call SetPolicy
	// straight away and delete the user if that fails.
	//
	// On error the account may still exist. If the returned user has an ID, delete
	// it. If the error matches ErrOutcomeUnknown, look for the account by name.
	CreateUser(ctx context.Context, name string, password Secret) (User, error)
	// SetPolicy replaces the whole policy.
	SetPolicy(ctx context.Context, userID string, policy Policy) error
	// DeleteUser removes the user and revokes their tokens. It returns
	// ErrNotFound if the user is already gone. It does not check for a marker:
	// that is the caller's duty.
	DeleteUser(ctx context.Context, userID string) error
}

// SessionAPI watches and controls signed-in devices. It needs admin rights.
type SessionAPI interface {
	ListSessions(ctx context.Context) ([]Session, error)
	SendMessage(ctx context.Context, sessionID string, message Message) error
	StopPlayback(ctx context.Context, sessionID string) error
	// StopEncoding ends transcodes for a device. playSessionID may be empty.
	StopEncoding(ctx context.Context, deviceID, playSessionID string) error
}

// LibraryAPI lists media folders. It needs admin rights.
type LibraryAPI interface {
	ListLibraries(ctx context.Context) ([]Library, error)
}

// Jellyfin is everything jellyttl can ask of a server.
type Jellyfin interface {
	ServerInfoAPI
	AuthAPI
	UserAPI
	SessionAPI
	LibraryAPI
}
