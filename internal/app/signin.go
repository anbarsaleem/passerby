package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
)

// TestedVersion is the Jellyfin release passerby is tested with.
const TestedVersion = "12.4"

const (
	quickConnectPoll     = 2 * time.Second
	quickConnectLifetime = 5 * time.Minute
	// maxPollFailures is how many polls in a row may go unanswered.
	maxPollFailures = 5
	// afterCancel limits what still has to happen once the caller has given up.
	afterCancel = 5 * time.Second
)

// Sentinel errors. Test for them with errors.Is.
var (
	ErrServerExists        = errors.New("a saved server already has this name")
	ErrSetupUnfinished     = errors.New("the server's setup wizard is not finished: complete it in a browser first")
	ErrQuickConnectOff     = errors.New("Quick Connect is turned off on this server") //nolint:staticcheck // A product name.
	ErrQuickConnectExpired = errors.New("the Quick Connect code expired before it was approved")
	ErrQuickConnectLate    = errors.New("the Quick Connect code was approved too late: try again with a new one")
	ErrBadCode             = errors.New("the server sent a Quick Connect code that does not look like one")
	ErrServerChanged       = errors.New("the saved server was changed by another passerby, try again")
	ErrWrongPassword       = errors.New("the user name or password is wrong")
	// ErrStillSignedIn means a new token could not be revoked again.
	ErrStillSignedIn = errors.New(`the new sign-in was not saved, but it stays valid until you remove the device "passerby" in the server's dashboard`)
	// ErrMayBeSignedIn means that nobody knows whether a Quick Connect code was
	// approved. It also matches ErrStillSignedIn.
	ErrMayBeSignedIn error = mayBeSignedIn{}
	// ErrCodeStillOpen means that the person stopped before approving the code,
	// which still works on the server.
	ErrCodeStillOpen = errors.New(`do not approve the Quick Connect code any more: if you already did, remove the new device "passerby" in the server's dashboard`)
)

type mayBeSignedIn struct{}

func (mayBeSignedIn) Error() string {
	return `passerby may still be signed in: do not approve the Quick Connect code any more, ` +
		`and if the server's dashboard shows a new device "passerby", remove it`
}

func (mayBeSignedIn) Is(target error) bool { return target == ErrStillSignedIn }

// Inspection is what a server says about itself before anyone signs in. The name
// and version are untrusted, see core.SanitizeText.
type Inspection struct {
	URL  string
	Info core.ServerInfo
	// Tested is false for a version passerby is not tested with. Only warn then.
	Tested bool
}

var (
	plainVersion  = regexp.MustCompile(`^[A-Za-z0-9.+-]{1,32}$`)
	plainCode     = regexp.MustCompile(`^[A-Za-z0-9-]{1,16}$`)
	plainServerID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// DisplayVersion returns a server's version for showing. Free text could pose as
// a prompt.
func DisplayVersion(version string) string {
	if !plainVersion.MatchString(version) {
		return "unknown version"
	}
	return version
}

// Inspect checks an address and reads the server's details without a credential.
func Inspect(ctx context.Context, address string, allowInsecure bool, version string) (Inspection, error) {
	url, err := config.NormalizeURL(address)
	if err != nil {
		return Inspection{}, err
	}
	server := config.Server{URL: url, AllowInsecure: allowInsecure, DeviceID: config.NewDeviceID()}
	_, found, err := inspect(ctx, server, version)
	return found, err
}

func inspect(ctx context.Context, server config.Server, version string) (*jellyfin.Client, Inspection, error) {
	client, err := newClient(server, core.Credential{}, version)
	if err != nil {
		return nil, Inspection{}, err
	}
	info, err := client.ServerInfo(ctx)
	if err != nil {
		return nil, Inspection{}, err
	}
	if !plainServerID.MatchString(info.ID) { // It is shown before anyone signs in.
		return nil, Inspection{}, fmt.Errorf("%w: its ID is not one a Jellyfin server has", core.ErrUnavailable)
	}
	if !info.StartupWizardCompleted {
		return nil, Inspection{}, ErrSetupUnfinished
	}
	tested := info.Version == TestedVersion || strings.HasPrefix(info.Version, TestedVersion+".")
	return client, Inspection{URL: server.URL, Info: info, Tested: tested}, nil
}

func newClient(server config.Server, credential core.Credential, version string) (*jellyfin.Client, error) {
	return jellyfin.New(jellyfin.Options{
		BaseURL:       server.URL,
		Credential:    credential,
		DeviceID:      server.DeviceID,
		Version:       version,
		AllowInsecure: server.AllowInsecure,
	})
}

// checkServerID does not send the client's credential.
func checkServerID(ctx context.Context, client *jellyfin.Client, want string) error {
	info, err := client.ServerInfo(ctx)
	if err != nil {
		return err
	}
	if want == "" || info.ID != want {
		return fmt.Errorf("%w: no credential was sent", core.ErrServerMismatch)
	}
	return nil
}

// SignInDeps is what signing in and out needs. Version is passerby's own.
type SignInDeps struct {
	Store   *config.Store
	Clock   core.Clock
	Version string
	// OnCancel, if set, is called when ctx has ended but a sign-out still has to
	// finish. It may be called more than once, and from another goroutine.
	OnCancel func()
}

// NewServer describes a server to add. HealthURL may be empty.
type NewServer struct {
	Name, URL, HealthURL string
	AllowInsecure        bool
}

// SignInFlow signs in to one inspected server and saves the result.
type SignInFlow struct {
	deps    SignInDeps
	server  config.Server
	found   Inspection
	client  *jellyfin.Client // Has no credential.
	replace bool             // The server is already saved.
}

// SignedIn is a sign-in that has been saved.
type SignedIn struct {
	Server   config.Server
	Identity core.Identity
	// OldAPIKey means the login replaced an API key, which still works.
	OldAPIKey bool
	// OldTokenErr is why the replaced token could not be signed out, if it could not.
	OldTokenErr error
}

// BeginAdd inspects a server that is to be saved under a new name.
func BeginAdd(ctx context.Context, deps SignInDeps, add NewServer) (*SignInFlow, error) {
	if err := config.ValidateName(add.Name); err != nil {
		return nil, err
	}
	url, err := config.NormalizeURL(add.URL)
	if err != nil {
		return nil, err
	}
	if add.HealthURL != "" {
		if add.HealthURL, err = config.NormalizeURL(add.HealthURL); err != nil {
			return nil, fmt.Errorf("health address: %w", err)
		}
	}
	if err := checkNameIsFree(deps.Store, add.Name); err != nil {
		return nil, err
	}
	server := config.Server{
		Name: add.Name, URL: url, HealthURL: add.HealthURL, DeviceID: config.NewDeviceID(),
		AllowInsecure: add.AllowInsecure && strings.HasPrefix(url, "http://"),
	}
	client, found, err := inspect(ctx, server, deps.Version)
	if err != nil {
		return nil, err
	}
	server.ServerID = found.Info.ID
	return &SignInFlow{deps: deps, server: server, found: found, client: client}, nil
}

// BeginLogin inspects a saved server to sign in to it again.
func BeginLogin(ctx context.Context, deps SignInDeps, name string) (*SignInFlow, error) {
	server, _, err := loadServer(deps.Store, name)
	if err != nil {
		return nil, fmt.Errorf("server %q: %w", name, err)
	}
	// The server ends a user's older sign-in on the same device. With a new device
	// ID the saved one keeps working if this attempt fails.
	server.DeviceID = config.NewDeviceID()
	client, found, err := inspect(ctx, server, deps.Version)
	if err != nil {
		return nil, fmt.Errorf("server %q: %w", name, err)
	}
	if found.Info.ID != server.ServerID {
		return nil, fmt.Errorf("server %q: %w: no credential was sent", name, core.ErrServerMismatch)
	}
	return &SignInFlow{deps: deps, server: server, found: found, client: client, replace: true}, nil
}

// loadServer is Store.Load, but a missing credential is not an error.
func loadServer(store *config.Store, name string) (config.Server, core.Credential, error) {
	server, credential, err := store.Load(name)
	if errors.Is(err, config.ErrNoCredential) {
		server, err = store.Server(name)
	}
	return server, credential, err
}

func checkNameIsFree(store *config.Store, name string) error {
	_, _, err := loadServer(store, name)
	switch {
	case err == nil:
		return ErrServerExists
	case errors.Is(err, config.ErrUnknownServer):
		return nil
	}
	return err
}

// Found returns what the server said about itself.
func (f *SignInFlow) Found() Inspection { return f.found }

// Server returns the server as it will be saved, without the account.
func (f *SignInFlow) Server() config.Server { return f.server }

// PendingQuickConnect is a code that waits for approval.
type PendingQuickConnect struct {
	Code    string
	Expires time.Time
	secret  core.Secret
}

// StartQuickConnect returns a code to show, or ErrQuickConnectOff.
func (f *SignInFlow) StartQuickConnect(ctx context.Context) (PendingQuickConnect, error) {
	enabled, err := f.client.QuickConnectEnabled(ctx)
	if err != nil {
		return PendingQuickConnect{}, err
	}
	if !enabled {
		return PendingQuickConnect{}, ErrQuickConnectOff
	}
	request, err := f.client.InitiateQuickConnect(ctx)
	if err != nil {
		return PendingQuickConnect{}, quickConnectError(err)
	}
	if !plainCode.MatchString(request.Code) {
		return PendingQuickConnect{}, ErrBadCode
	}
	return PendingQuickConnect{
		Code: request.Code, Expires: f.deps.Clock.Now().Add(quickConnectLifetime), secret: request.Secret,
	}, nil
}

// FinishQuickConnect waits until the code is approved, then signs in and saves.
func (f *SignInFlow) FinishQuickConnect(ctx context.Context, pending PendingQuickConnect) (SignedIn, error) {
	if code, err := f.waitForApproval(ctx, pending); err != nil {
		return SignedIn{}, f.abandon(ctx, pending, code, err)
	}
	return f.collect(ctx, pending)
}

// collect gets the token of an approved code.
func (f *SignInFlow) collect(ctx context.Context, pending PendingQuickConnect) (SignedIn, error) {
	return f.exchange(ctx, func(ctx context.Context) (core.SignIn, error) {
		in, err := f.client.SignInWithQuickConnect(ctx, pending.secret)
		if err != nil && !isUnclear(err) { // Those are reported by exchange.
			err = leftBehind{tooLate(quickConnectError(err)), ErrStillSignedIn}
		}
		return in, err
	})
}

// codeState is what is known about a code. The server signs the new device in
// when the code is approved, not when the token is asked for.
type codeState int

const (
	codeWaiting codeState = iota
	codeUnknown
	codeApproved // Stays so, whatever the server says later.
	codeDead     // Expired or turned off, and never seen approved.
)

// after returns the state that follows from the result of a poll.
func (c codeState) after(approved bool, err error) codeState {
	switch {
	case approved || c == codeApproved:
		return codeApproved
	case errors.Is(err, ErrQuickConnectExpired), errors.Is(err, ErrQuickConnectOff):
		return codeDead
	case err != nil:
		return codeUnknown
	}
	return codeWaiting
}

// abandon ends the sign-in that an approved code has made although err ended the
// wait. The result also says what may be left on the server.
func (f *SignInFlow) abandon(ctx context.Context, pending PendingQuickConnect, code codeState, err error) error {
	if code == codeDead {
		return err
	}
	patient, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterCancel)
	defer cancel()
	approved, pollErr := f.poll(patient, pending)
	switch code = code.after(approved, pollErr); code {
	case codeWaiting:
		if ctx.Err() != nil {
			return leftBehind{err, ErrCodeStillOpen}
		}
	case codeUnknown:
		if errors.Is(err, ErrQuickConnectExpired) {
			err = errors.New("the Quick Connect code has expired") // Approved or not.
		}
		return leftBehind{err, ErrMayBeSignedIn}
	case codeApproved:
		err = tooLate(err)
		if pollErr == nil {
			defer announce(ctx, f.deps.OnCancel)()
			pollErr = f.collectAndSignOut(patient, pending)
		}
		if pollErr != nil {
			return leftBehind{err, fmt.Errorf("%w (%w)", ErrStillSignedIn, pollErr)}
		}
	}
	return err
}

func (f *SignInFlow) collectAndSignOut(ctx context.Context, pending PendingQuickConnect) error {
	in, err := f.client.SignInWithQuickConnect(ctx, pending.secret)
	if err != nil {
		return err
	}
	client, err := newClient(f.server, core.Credential{Kind: core.CredentialUserToken, Token: in.Token}, f.deps.Version)
	if err != nil {
		return err
	}
	return signOut(ctx, client, nil)
}

// tooLate corrects an error about a code that was approved after all.
func tooLate(err error) error {
	if errors.Is(err, ErrQuickConnectExpired) {
		return ErrQuickConnectLate
	}
	return err
}

// leftBehind adds what is left on the server to the reason for giving up.
type leftBehind struct{ reason, note error }

func (l leftBehind) Error() string {
	if errors.Is(l.reason, context.Canceled) {
		return l.note.Error() // They know that they cancelled.
	}
	return l.reason.Error() + "; " + l.note.Error()
}

func (l leftBehind) Unwrap() []error { return []error{l.reason, l.note} }

func (f *SignInFlow) waitForApproval(ctx context.Context, pending PendingQuickConnect) (codeState, error) {
	timer := f.deps.Clock.NewTimer(quickConnectPoll)
	defer timer.Stop()
	code := codeWaiting
	for failures := 0; ; timer.Reset(quickConnectPoll) {
		select {
		case <-ctx.Done():
			return code, ctx.Err()
		case <-timer.C():
		}
		if !f.deps.Clock.Now().Before(pending.Expires) {
			return code, ErrQuickConnectExpired
		}
		approved, err := f.poll(ctx, pending)
		code = code.after(approved, err)
		switch {
		case ctx.Err() != nil:
			return code, ctx.Err()
		case errors.Is(err, core.ErrUnavailable) && failures+1 < maxPollFailures:
			failures++
		case err != nil:
			return code, err
		case approved:
			return code, nil
		default:
			failures = 0
		}
	}
}

// poll checks the server before each use of the secret, also the one that follows
// an approval. The code may be approved even if it returns an error.
func (f *SignInFlow) poll(ctx context.Context, pending PendingQuickConnect) (bool, error) {
	if err := checkServerID(ctx, f.client, f.server.ServerID); err != nil {
		return false, err
	}
	approved, err := f.client.QuickConnectApproved(ctx, pending.secret)
	if err != nil || !approved {
		return false, quickConnectError(err)
	}
	return true, checkServerID(ctx, f.client, f.server.ServerID)
}

func quickConnectError(err error) error {
	switch {
	case errors.Is(err, core.ErrNotFound):
		return ErrQuickConnectExpired
	case errors.Is(err, core.ErrUnauthorized):
		return ErrQuickConnectOff
	}
	return err
}

// SignInWithPassword signs in and saves the token. It never saves the password.
func (f *SignInFlow) SignInWithPassword(ctx context.Context, name string, password core.Secret) (SignedIn, error) {
	if name == "" {
		return SignedIn{}, errors.New("the user name is empty")
	}
	// Typing takes a while, so check again right before sending the password.
	if err := checkServerID(ctx, f.client, f.server.ServerID); err != nil {
		return SignedIn{}, err
	}
	if err := ctx.Err(); err != nil {
		return SignedIn{}, err
	}
	return f.exchange(ctx, func(ctx context.Context) (core.SignIn, error) {
		in, err := f.client.SignInWithPassword(ctx, name, password)
		if errors.Is(err, core.ErrUnauthorized) {
			err = ErrWrongPassword
		}
		return in, err
	})
}

// UseAPIKey checks and saves an API key. It never signs the key out.
func (f *SignInFlow) UseAPIKey(ctx context.Context, key core.Secret) (SignedIn, error) {
	if key.IsEmpty() {
		return SignedIn{}, errors.New("the API key is empty")
	}
	credential := core.Credential{Kind: core.CredentialAPIKey, Token: key}
	client, err := newClient(f.server, credential, f.deps.Version)
	if err != nil {
		return SignedIn{}, err
	}
	if err := checkServerID(ctx, client, f.server.ServerID); err != nil {
		return SignedIn{}, err
	}
	return f.verifyAndSave(ctx, client, credential)
}

// exchange gets a token and either saves it or signs it out again. It asks for
// the token even if ctx has ended, as an approved code has one already.
func (f *SignInFlow) exchange(ctx context.Context, signIn func(context.Context) (core.SignIn, error)) (SignedIn, error) {
	// Giving up halfway could lose an answer that holds a live token.
	patient, stop := outlive(ctx)
	defer stop()
	announced := announce(ctx, f.deps.OnCancel)
	in, err := signIn(patient)
	announced()
	if err != nil {
		if isUnclear(err) {
			err = fmt.Errorf("%w; %w: if the server's dashboard shows a new device \"passerby\", remove it", err, core.ErrOutcomeUnknown)
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return SignedIn{}, err
	}

	credential := core.Credential{Kind: core.CredentialUserToken, Token: in.Token}
	client, err := newClient(f.server, credential, f.deps.Version)
	if err != nil {
		return SignedIn{}, fmt.Errorf("%w; %w", err, ErrStillSignedIn)
	}
	var result SignedIn
	if in.ServerID != f.server.ServerID {
		err = fmt.Errorf("sign in: %w", core.ErrServerMismatch)
	} else {
		result, err = f.verifyAndSave(ctx, client, credential)
	}
	if err != nil {
		if outErr := signOut(ctx, client, f.deps.OnCancel); outErr != nil {
			err = fmt.Errorf("%w; %w (%w)", err, ErrStillSignedIn, outErr)
		}
		return SignedIn{}, err
	}
	return result, nil
}

// isUnclear is true if the server may have signed in without a usable answer.
func isUnclear(err error) bool {
	return errors.Is(err, core.ErrUnavailable) || errors.Is(err, core.ErrPolicyField)
}

// outlive returns a context that ends a little later than ctx.
func outlive(ctx context.Context) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(afterCancel, cancel) })
	return out, func() {
		stop()
		cancel()
	}
}

// announce calls notice if ctx ends before the returned function is called.
func announce(ctx context.Context, notice func()) (done func()) {
	if notice == nil {
		return func() {}
	}
	// In its own goroutine, so that a stuck terminal cannot hold up a sign-out.
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(finished)
		notice()
	})
	return func() {
		if !stop() {
			<-finished
		}
	}
}

// signOut works even if ctx has ended. A token that is already invalid is fine.
func signOut(ctx context.Context, client *jellyfin.Client, onCancel func()) error {
	defer announce(ctx, onCancel)()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterCancel)
	defer cancel()
	if err := client.Logout(ctx); err != nil && !errors.Is(err, core.ErrUnauthorized) {
		return err
	}
	return nil
}

func (f *SignInFlow) verifyAndSave(ctx context.Context, client *jellyfin.Client, credential core.Credential) (SignedIn, error) {
	identity, err := client.VerifyAdmin(ctx)
	if err != nil {
		return SignedIn{}, err
	}
	server := f.server
	server.UserName = identity.UserName
	old, oldCredential, err := f.current()
	if err != nil {
		return SignedIn{}, err
	}
	if f.replace {
		server.HealthURL = old.HealthURL
	}
	if err := ctx.Err(); err != nil {
		return SignedIn{}, err
	}
	if err := f.deps.Store.Save(server, credential); err != nil {
		f.undoSave(old, oldCredential)
		return SignedIn{}, err
	}

	result := SignedIn{Server: server, Identity: identity}
	switch oldCredential.Kind {
	case core.CredentialAPIKey:
		result.OldAPIKey = !oldCredential.Token.Equal(credential.Token)
	case core.CredentialUserToken:
		result.OldTokenErr = f.signOutOld(ctx, old, oldCredential)
	}
	return result, nil
}

// current reads what is saved under the name now, as another process may have
// changed it during the sign-in.
func (f *SignInFlow) current() (config.Server, core.Credential, error) {
	if !f.replace {
		return config.Server{}, core.Credential{}, checkNameIsFree(f.deps.Store, f.server.Name)
	}
	old, credential, err := loadServer(f.deps.Store, f.server.Name)
	if err != nil {
		return config.Server{}, core.Credential{}, err
	}
	if old.URL != f.server.URL || old.ServerID != f.server.ServerID || old.AllowInsecure != f.server.AllowInsecure {
		return config.Server{}, core.Credential{}, ErrServerChanged
	}
	return old, credential, nil
}

// undoSave cleans up after a save that failed halfway. The device ID shows
// whether the entry is from this flow.
func (f *SignInFlow) undoSave(old config.Server, oldCredential core.Credential) {
	now, _, err := loadServer(f.deps.Store, f.server.Name)
	if err != nil || now.DeviceID != f.server.DeviceID {
		return
	}
	if !f.replace {
		_ = f.deps.Store.Remove(f.server.Name)
	} else if !oldCredential.Token.IsEmpty() {
		_ = f.deps.Store.Save(old, oldCredential)
	}
}

func (f *SignInFlow) signOutOld(ctx context.Context, old config.Server, credential core.Credential) error {
	client, err := newClient(old, credential, f.deps.Version)
	if err != nil {
		return err
	}
	return signOut(ctx, client, f.deps.OnCancel)
}

// Removed says what happened to the credential of a forgotten server.
type Removed struct {
	// Kind is empty if there was no usable credential.
	Kind core.CredentialKind
	// SignOutErr is why a user token is still valid, or nil if it is not.
	SignOutErr error
	WasDefault bool
}

// RemoveServer signs a user token out if it can, then forgets the server. If the
// saved entry changes meanwhile, it stays: its new token has not been signed out.
func RemoveServer(ctx context.Context, deps SignInDeps, name string) (Removed, error) {
	server, credential, err := loadServer(deps.Store, name)
	if err != nil {
		return Removed{}, fmt.Errorf("server %q: %w", name, err)
	}
	removed := Removed{Kind: credential.Kind}
	if current, err := deps.Store.Default(); err == nil {
		removed.WasDefault = current.Name == name
	}
	if credential.Kind == core.CredentialUserToken {
		removed.SignOutErr = checkAndSignOut(ctx, deps, server, credential)
	}
	// Someone who gave up before the sign-out still has the server.
	if removed.SignOutErr != nil && ctx.Err() != nil {
		return Removed{}, ctx.Err()
	}
	now, nowCredential, err := loadServer(deps.Store, name)
	if err == nil && (now != server || nowCredential.Kind != credential.Kind || !nowCredential.Token.Equal(credential.Token)) {
		err = fmt.Errorf("%w: it is still saved", ErrServerChanged)
	}
	if err != nil {
		return Removed{}, fmt.Errorf("server %q: %w", name, err)
	}
	if err := deps.Store.Remove(name); err != nil {
		return Removed{}, fmt.Errorf("server %q: %w", name, err)
	}
	return removed, nil
}

func checkAndSignOut(ctx context.Context, deps SignInDeps, server config.Server, credential core.Credential) error {
	client, err := newClient(server, credential, deps.Version)
	if err != nil {
		return err
	}
	if err := checkServerID(ctx, client, server.ServerID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err // Cancelled just as the answer came in: signOut would go ahead.
	}
	return signOut(ctx, client, deps.OnCancel)
}
