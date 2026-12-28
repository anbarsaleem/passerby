package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/jellyfin"
)

// Connection is a server that has been checked and is ready for use.
type Connection struct {
	Client core.Jellyfin
	Server config.Server
	// Identity is whose credential is in use.
	Identity core.Identity
	// Clock compares the clocks as they were when connecting.
	Clock ClockCheck
}

// Connect reaches a saved server. An empty name means the default one. version
// is passerby's own.
func Connect(ctx context.Context, store *config.Store, clock core.Clock, name, version string) (Connection, error) {
	if name == "" {
		server, err := store.Default()
		if err != nil {
			return Connection{}, err
		}
		name = server.Name
	}
	server, credential, err := store.Load(name)
	if err != nil {
		return Connection{}, fmt.Errorf("server %q: %w", name, err)
	}
	conn, err := connect(ctx, clock, server, credential, version)
	if err != nil {
		return Connection{}, fmt.Errorf("server %q: %w", name, err)
	}
	return conn, nil
}

// connect sends the credential only after the server has shown the expected ID.
func connect(ctx context.Context, clock core.Clock, server config.Server, credential core.Credential, version string) (Connection, error) {
	client, err := newClient(server, credential, version)
	if err != nil {
		return Connection{}, err
	}
	before := clock.Now()
	info, err := client.ServerInfo(ctx) // Does not send the credential.
	if err != nil {
		return Connection{}, err
	}
	compared := compareClocks(before, clock.Now(), info.Date)
	if server.ServerID == "" || info.ID != server.ServerID {
		return Connection{}, fmt.Errorf("%w: the credential was not sent", core.ErrServerMismatch)
	}
	identity, err := client.VerifyAdmin(ctx)
	if err != nil {
		return Connection{}, err
	}
	return Connection{Client: client, Server: server, Identity: identity, Clock: compared}, nil
}

// Source is where a server and its credential are read from, each time anew.
type Source struct {
	load func(context.Context) (config.Server, core.Credential, error)
}

// SavedServer reads a saved server. An empty name means the one that is the
// default now. It fails if the server is unknown or its address is not allowed.
func SavedServer(store *config.Store, name string) (Source, error) {
	if name == "" {
		server, err := store.Default()
		if err != nil {
			return Source{}, err
		}
		name = server.Name
	}
	server, err := store.Server(name)
	if err == nil {
		err = checkAddress(server)
	}
	if err != nil {
		return Source{}, fmt.Errorf("server %q: %w", name, err)
	}
	return Source{func(context.Context) (config.Server, core.Credential, error) {
		server, credential, err := store.Load(name)
		if err != nil {
			err = fmt.Errorf("server %q: %w", name, err)
		}
		return server, credential, err
	}}, nil
}

// DirectServer reads an API key from a file and needs no saved settings. Without
// a serverID, the first server that answers is trusted.
func DirectServer(url, keyFile, serverID string, allowInsecure bool) (Source, error) {
	url, err := config.NormalizeURL(url)
	if err != nil {
		return Source{}, err
	}
	server := config.Server{URL: url, ServerID: serverID, DeviceID: "passerby-service", AllowInsecure: allowInsecure}
	if err := checkAddress(server); err != nil {
		return Source{}, err
	}
	return Source{func(context.Context) (config.Server, core.Credential, error) {
		credential, err := config.ReadCredentialFile(keyFile, core.CredentialAPIKey)
		return server, credential, err
	}}, nil
}

func checkAddress(server config.Server) error {
	_, err := newClient(server, core.Credential{}, "")
	return err
}

// Link is a connection for long use, checked again before each use. It is not
// safe for concurrent use.
type Link struct {
	source  Source
	clock   core.Clock
	version string

	client     *jellyfin.Client // Nil until the first load.
	server     config.Server
	credential core.Credential
	identity   core.Identity
	verified   bool   // The credential has admin rights and has not failed since.
	pinned     string // The server ID found, if none was configured.
}

// NewLink does not contact the server. version is passerby's own.
func NewLink(source Source, clock core.Clock, version string) *Link {
	return &Link{source: source, clock: clock, version: version}
}

// Checked is the result of Link.Check.
type Checked struct {
	Connection
	// FoundID is the server's ID if none was configured, and empty otherwise.
	FoundID string
}

// Check makes sure that the right server answers, that the credential has admin
// rights and that the clocks agree. If they do not, the error is ErrClock and the
// other results are still valid. The server ID is checked each time, before any
// credential is sent.
func (l *Link) Check(ctx context.Context) (Checked, error) {
	if !l.verified {
		if err := l.load(ctx); err != nil {
			return Checked{}, err
		}
	}
	before := l.clock.Now()
	info, err := l.client.ServerInfo(ctx) // Does not send the credential.
	if err != nil {
		return Checked{}, err
	}
	clock := compareClocks(before, l.clock.Now(), info.Date)

	want := l.server.ServerID
	if want == "" {
		want = l.pinned
	}
	if want != "" && info.ID != want {
		l.verified = false // The settings may be changed to name this server.
		return Checked{}, fmt.Errorf("%w: the credential was not sent", core.ErrServerMismatch)
	}
	if !l.verified {
		if l.identity, err = l.client.VerifyAdmin(ctx); err != nil {
			return Checked{}, err
		}
		l.verified = true
		if want == "" { // Not earlier: a server that refuses the key is the wrong one.
			l.pinned = info.ID
		}
	}
	return Checked{
		Connection: Connection{Client: l.client, Server: l.server, Identity: l.identity, Clock: clock},
		FoundID:    l.pinned,
	}, clock.err()
}

// Reload makes the next Check read the credential again. Call it when the server
// has refused something.
func (l *Link) Reload() { l.verified = false }

func (l *Link) load(ctx context.Context) error {
	server, credential, err := l.source.load(ctx)
	if err != nil {
		return err
	}
	if l.client != nil && server == l.server && credential.Kind == l.credential.Kind && credential.Token.Equal(l.credential.Token) {
		return nil
	}
	client, err := newClient(server, credential, l.version)
	if err != nil {
		return err
	}
	l.client, l.server, l.credential = client, server, credential
	return nil
}

const (
	clockWarnLimit = time.Minute
	clockStopLimit = 5 * time.Minute
)

// ErrClock means that users could be removed, or their end be set, at the wrong time.
var ErrClock = errors.New("the clocks of this machine and the server differ too much, so no user is changed")

// ClockCheck compares this machine's clock with the server's.
type ClockCheck struct {
	// Known is false if the server did not report its time.
	Known bool
	// Ahead is negative if this machine's clock is behind.
	Ahead time.Duration
}

// compareClocks takes our time before and after the request, so that a slow
// answer does not look like a wrong clock.
func compareClocks(before, after, server time.Time) ClockCheck {
	c := ClockCheck{Known: !server.IsZero()}
	switch {
	case !c.Known:
	case server.Before(before):
		c.Ahead = before.Sub(server)
	case server.After(after):
		c.Ahead = after.Sub(server)
	}
	return c
}

// Warning is empty if the clocks agree.
func (c ClockCheck) Warning() string {
	if !c.Known {
		return "the server does not report its time, so a wrong clock would go unnoticed"
	}
	if c.Ahead.Abs() < clockWarnLimit {
		return ""
	}
	return c.text()
}

func (c ClockCheck) text() string {
	direction := "ahead of"
	if c.Ahead < 0 {
		direction = "behind"
	}
	return fmt.Sprintf("this machine's clock is %v %s the server's", c.Ahead.Abs().Round(time.Second), direction)
}

func (c ClockCheck) err() error {
	if c.Ahead.Abs() < clockStopLimit {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrClock, c.text())
}
