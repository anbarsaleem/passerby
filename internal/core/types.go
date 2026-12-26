package core

import "time"

// ServerInfo is what a server tells anyone who asks.
type ServerInfo struct {
	ID                     string
	Name                   string
	Version                string
	StartupWizardCompleted bool
	// Date is the server's clock, in whole seconds. It is zero if not reported.
	Date time.Time
}

// User is a Jellyfin account. Name is untrusted, see SanitizeText.
type User struct {
	ID          string
	Name        string
	HasPassword bool
	// LastLogin and LastActivity are zero if the server did not report them.
	LastLogin    time.Time
	LastActivity time.Time
	Policy       Policy
}

// Session is one signed-in device. All its text is untrusted, see SanitizeText.
type Session struct {
	ID string
	// UserID is empty for a session that belongs to an API key.
	UserID       string
	UserName     string
	DeviceID     string
	DeviceName   string
	Client       string
	RemoteAddr   string
	LastActivity time.Time
	// PlaySessionID is empty if the server did not report one.
	PlaySessionID string
	// NowPlaying is nil when nothing is playing.
	NowPlaying *NowPlaying
}

// NowPlaying is the item a session is playing.
type NowPlaying struct {
	ItemID string
	Name   string
}

// Library is a top-level media folder. ID is what FieldEnabledFolders takes.
type Library struct {
	ID   string
	Name string
	// CollectionType is the server's name for the kind of media, such as
	// "movies". It is empty for a mixed library.
	CollectionType string
}

// Identity is who a credential belongs to. An API key has no user, so UserID
// and UserName are empty when IsAPIKey is true.
type Identity struct {
	UserID   string
	UserName string
	IsAPIKey bool
}

// CredentialKind says what a credential's token is. The values are stable and
// may be stored.
type CredentialKind string

// The kinds of credential.
const (
	CredentialUserToken CredentialKind = "user-token"
	CredentialAPIKey    CredentialKind = "api-key"
)

// Credential authenticates requests to one server.
type Credential struct {
	Kind  CredentialKind
	Token Secret
}

// SignIn is the result of a successful sign-in. ServerID lets the caller check
// that the answer came from the server it meant to talk to.
type SignIn struct {
	User     User
	Token    Secret
	ServerID string
}

// QuickConnect is a pending Quick Connect request. The person approves Code in
// an app where they are signed in. Secret identifies the request to the server.
type QuickConnect struct {
	Code   string
	Secret Secret
}

// Message is a notice shown on a user's screen.
type Message struct {
	Header string
	Text   string
	// Timeout is how long the notice stays. Zero leaves it to the client.
	Timeout time.Duration
}
