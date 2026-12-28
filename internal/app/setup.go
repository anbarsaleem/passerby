package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
)

// SetupServer is the name that Setup saves its server under.
const SetupServer = "jellyfin"

const (
	setupKey   = "passerby" // What the dashboard calls the API key.
	wizardPoll = 2 * time.Second
)

// ErrSetupTaken means that the first user of an unfinished server has a password,
// and not the one that passerby was given.
var ErrSetupTaken = errors.New("someone else has begun to set up this server: its first user has another password")

// ErrNotSetUp is what a Setup with SavedOnly answers if there is no saved key.
var ErrNotSetUp = errors.New("the server is not set up yet")

// Setup makes a server ready for passerby without a person. It finishes the setup
// wizard of a new server and saves an API key for itself. Once a key is saved, it
// only follows changes of the addresses. It never changes a user with a password.
type Setup struct {
	Store   *config.Store
	Clock   core.Clock
	Log     *slog.Logger
	Version string // passerby's own.

	URL           string
	AllowInsecure bool
	ServerID      string // Empty means that the first server that answers is trusted.
	HealthURL     string // May be empty.

	Admin        string // The administrator's name.
	PasswordFile string

	// SavedOnly is for commands that use a finished setup. It changes nothing, in
	// the settings or on the server.
	SavedOnly bool

	refused refusal
}

// refusal is an answer that asking again would not change. The password is not
// sent to that server again, as that could lock the account.
type refusal struct {
	serverID string
	password core.Secret
	err      error
}

// Source returns where a Link gets the server from. Nothing happens before the
// Link asks.
func (s *Setup) Source() (Source, error) {
	if err := checkName(s.Admin); err != nil {
		return Source{}, fmt.Errorf("the administrator's name: %w", err)
	}
	server, err := s.server()
	if err != nil {
		return Source{}, err
	}
	return Source{func(ctx context.Context) (config.Server, core.Credential, error) { return s.load(ctx, server) }}, nil
}

func (s *Setup) server() (config.Server, error) {
	url, err := config.NormalizeURL(s.URL)
	if err != nil {
		return config.Server{}, err
	}
	server := config.Server{
		Name: SetupServer, URL: url, AllowInsecure: s.AllowInsecure && strings.HasPrefix(url, "http://"),
		ServerID: s.ServerID, HealthURL: s.HealthURL, DeviceID: config.NewDeviceID(),
	}
	return server, checkAddress(server)
}

func (s *Setup) load(ctx context.Context, server config.Server) (config.Server, core.Credential, error) {
	saved, credential, err := loadServer(s.Store, SetupServer)
	switch {
	case errors.Is(err, config.ErrUnknownServer):
		return s.begin(ctx, server)
	case err != nil:
		return config.Server{}, core.Credential{}, err
	case s.ServerID != "" && s.ServerID != saved.ServerID:
		return config.Server{}, core.Credential{}, fmt.Errorf("%w: another one is saved", core.ErrServerMismatch)
	}
	server.ServerID, server.DeviceID, server.UserName = saved.ServerID, saved.DeviceID, saved.UserName
	if s.SavedOnly {
		server.HealthURL = saved.HealthURL // Only the service knows its own.
	}
	if credential.Token.IsEmpty() {
		return s.begin(ctx, server)
	}
	if server == saved {
		return saved, credential, nil
	}
	// The key may go to the new address only if the same server answers there.
	client, err := newClient(server, core.Credential{}, s.Version)
	if err == nil {
		err = checkServerID(ctx, client, server.ServerID)
	}
	if err == nil && !s.SavedOnly {
		err = s.Store.Save(server, credential)
	}
	return server, credential, err
}

// begin gets a key with the administrator's password and saves it.
func (s *Setup) begin(ctx context.Context, server config.Server) (config.Server, core.Credential, error) {
	if s.SavedOnly {
		return config.Server{}, core.Credential{}, ErrNotSetUp
	}
	credential, err := s.getKey(ctx, &server)
	if err != nil {
		return config.Server{}, core.Credential{}, fmt.Errorf("set up the server: %w", err)
	}
	return server, credential, nil
}

func (s *Setup) getKey(ctx context.Context, server *config.Server) (core.Credential, error) {
	password, err := config.ReadPasswordFile(s.PasswordFile)
	if err != nil {
		return core.Credential{}, fmt.Errorf("the administrator's password: %w", err)
	}
	if err := s.Store.CheckWritable(); err != nil { // Before anything changes on the server.
		return core.Credential{}, fmt.Errorf("the API key could not be saved: %w", err)
	}

	client, err := newClient(*server, core.Credential{}, s.Version)
	if err != nil {
		return core.Credential{}, err
	}
	info, err := client.ServerInfo(ctx)
	if err != nil {
		return core.Credential{}, err
	}
	if !plainServerID.MatchString(info.ID) {
		return core.Credential{}, fmt.Errorf("%w: its ID is not one a Jellyfin server has", core.ErrUnavailable)
	}
	if server.ServerID != "" && info.ID != server.ServerID {
		return core.Credential{}, fmt.Errorf("%w: the password was not sent", core.ErrServerMismatch)
	}
	server.ServerID = info.ID
	if s.refused.err != nil && s.refused.serverID == info.ID && s.refused.password.Equal(password) {
		return core.Credential{}, s.refused.err
	}
	if !info.StartupWizardCompleted {
		if err := s.claim(ctx, client, password); err != nil {
			return core.Credential{}, err
		}
	}

	patient, stop := outlive(ctx) // Giving up halfway could leave a sign-in or a key.
	defer stop()
	in, err := client.SignInWithPassword(patient, s.Admin, password)
	if err != nil {
		if errors.Is(err, core.ErrUnauthorized) {
			err = ErrWrongPassword
			if !info.StartupWizardCompleted {
				err = ErrSetupTaken
			}
		}
		return core.Credential{}, s.remember(info.ID, password, err)
	}
	user, err := newClient(*server, core.Credential{Kind: core.CredentialUserToken, Token: in.Token}, s.Version)
	if err != nil {
		return core.Credential{}, err
	}
	defer func() {
		if err := signOut(ctx, user, nil); err != nil {
			s.Log.Warn("the sign-in for the setup could not be ended: remove the device \"passerby\" in the server's dashboard", "error", err.Error())
		}
	}()
	if in.ServerID != server.ServerID {
		return core.Credential{}, core.ErrServerMismatch
	}
	if _, err := user.VerifyAdmin(patient); err != nil {
		return core.Credential{}, s.remember(info.ID, password, err)
	}
	if !info.StartupWizardCompleted {
		if err := user.FinishWizard(patient); err != nil {
			return core.Credential{}, err
		}
		s.Log.Info("the server's setup wizard is finished", "administrator", s.Admin)
	}
	return s.saveKey(patient, *server, user)
}

// claim gives a new server its administrator. If its first user has a password
// already, nothing changes, and signing in shows whether that is ours.
func (s *Setup) claim(ctx context.Context, client *jellyfin.Client, password core.Secret) error {
	err := client.MakeFirstUser(ctx)
	if err == nil {
		err = client.NameFirstUser(ctx, s.Admin, password)
	}
	switch {
	case errors.Is(err, core.ErrForbidden):
		return nil
	case errors.Is(err, core.ErrUnauthorized):
		return fmt.Errorf("%w: someone else has just finished its setup wizard", core.ErrUnavailable)
	}
	return err
}

func (s *Setup) remember(serverID string, password core.Secret, err error) error {
	for _, final := range []error{ErrWrongPassword, ErrSetupTaken, core.ErrNotAdmin, core.ErrForbidden} {
		if errors.Is(err, final) {
			s.refused = refusal{serverID, password, err}
		}
	}
	return err
}

func (s *Setup) saveKey(ctx context.Context, server config.Server, user *jellyfin.Client) (core.Credential, error) {
	key, err := makeKey(ctx, user)
	if err != nil {
		return core.Credential{}, err
	}
	credential := core.Credential{Kind: core.CredentialAPIKey, Token: key}
	if err := s.checkAndSave(ctx, server, credential); err != nil {
		if _, saved, loadErr := loadServer(s.Store, SetupServer); loadErr == nil && saved.Token.Equal(key) {
			return credential, nil
		}
		if deleteErr := user.DeleteAPIKey(ctx, key); deleteErr != nil {
			err = fmt.Errorf("%w; %w (%w)", err, errKeyLeft, deleteErr)
		}
		return core.Credential{}, err
	}
	s.Log.Info("made an API key and saved it", "key", setupKey, "server", SetupServer, "server_id", server.ServerID)
	return credential, nil
}

var errKeyLeft = errors.New("an API key \"" + setupKey + "\" that nobody uses may be left: look for it in the server's dashboard and delete it")

// makeKey returns a new key. The server only answers that it made one, so this
// looks for a key that was not there before.
func makeKey(ctx context.Context, user *jellyfin.Client) (core.Secret, error) {
	before, err := user.ListAPIKeys(ctx)
	if err != nil {
		return core.Secret{}, err
	}
	makeErr := user.CreateAPIKey(ctx, setupKey) // It may exist even if the answer was lost.
	after, err := user.ListAPIKeys(ctx)
	if err != nil {
		return core.Secret{}, fmt.Errorf("%w; %w", cmp.Or(makeErr, err), errKeyLeft)
	}
	for _, k := range after {
		if k.App == setupKey && !k.Key.IsEmpty() && !hasKey(before, k.Key) {
			return k.Key, nil
		}
	}
	return core.Secret{}, cmp.Or(makeErr, fmt.Errorf("%w: the new API key is not in its list", core.ErrUnavailable))
}

func hasKey(keys []jellyfin.APIKey, key core.Secret) bool {
	for _, k := range keys {
		if k.Key.Equal(key) {
			return true
		}
	}
	return false
}

func (s *Setup) checkAndSave(ctx context.Context, server config.Server, credential core.Credential) error {
	client, err := newClient(server, credential, s.Version)
	if err != nil {
		return err
	}
	if _, err := client.VerifyAdmin(ctx); err != nil {
		return err
	}
	return s.Store.Save(server, credential)
}

// AwaitWizard returns nil once the server's setup wizard is finished, by
// whomever. Until then, anyone who reaches the server can make themselves its
// administrator.
func (s *Setup) AwaitWizard(ctx context.Context) error {
	server, err := s.server()
	if err != nil {
		return err
	}
	client, err := newClient(server, core.Credential{}, s.Version)
	if err != nil {
		return err
	}
	for told := false; ; {
		if info, err := client.ServerInfo(ctx); err == nil && info.StartupWizardCompleted {
			return nil
		}
		if !told {
			told = true
			s.Log.Info("the guard opens once the server answers and its setup wizard is finished")
		}
		timer := s.Clock.NewTimer(wizardPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C():
		}
	}
}
