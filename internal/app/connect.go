package app

import (
	"context"
	"fmt"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/jellyfin"
)

// Connection is a server that has been checked and is ready for use.
type Connection struct {
	Client core.Jellyfin
	Server config.Server
	// Identity is whose credential is in use.
	Identity core.Identity
}

// Connect reaches a saved server. An empty name means the default one. version
// is jellyttl's own.
func Connect(ctx context.Context, store *config.Store, name, version string) (Connection, error) {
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
	conn, err := connect(ctx, server, credential, version)
	if err != nil {
		return Connection{}, fmt.Errorf("server %q: %w", name, err)
	}
	return conn, nil
}

// connect sends the credential only after the server has shown the expected ID.
func connect(ctx context.Context, server config.Server, credential core.Credential, version string) (Connection, error) {
	client, err := jellyfin.New(jellyfin.Options{
		BaseURL:       server.URL,
		Credential:    credential,
		DeviceID:      server.DeviceID,
		Version:       version,
		AllowInsecure: server.AllowInsecure,
	})
	if err != nil {
		return Connection{}, err
	}
	info, err := client.ServerInfo(ctx) // Does not send the credential.
	if err != nil {
		return Connection{}, err
	}
	if server.ServerID == "" || info.ID != server.ServerID {
		return Connection{}, fmt.Errorf("%w: the credential was not sent", core.ErrServerMismatch)
	}
	identity, err := client.VerifyAdmin(ctx)
	if err != nil {
		return Connection{}, err
	}
	return Connection{Client: client, Server: server, Identity: identity}, nil
}
