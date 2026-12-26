package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
)

// serverFlag adds --server, whose value goes to connect.
func serverFlag(cmd *cobra.Command, name *string) {
	cmd.Flags().StringVar(name, "server", "", "saved server to use instead of the default one")
}

// connect reaches a saved server, or the default one if name is empty.
func connect(ctx context.Context, deps *Deps, name string) (app.Connection, error) {
	store, err := config.Open(deps.Getenv)
	if err != nil {
		return app.Connection{}, err
	}
	conn, err := app.Connect(ctx, store, deps.Clock, name, deps.Version.Version)
	if err != nil {
		return app.Connection{}, connectHint(err, store, name)
	}
	return conn, nil
}

// connectHint adds the command that solves a failed app.Connect, if there is one.
// name is what was given to Connect.
func connectHint(err error, store *config.Store, name string) error {
	switch {
	case errors.Is(err, config.ErrNoDefault):
		return fmt.Errorf("%w: choose one with \"passerby server use\", or add one with \"passerby server add\"", err)
	case errors.Is(err, config.ErrNoCredential), errors.Is(err, core.ErrUnauthorized), errors.Is(err, core.ErrNotAdmin):
		if name == "" {
			server, defaultErr := store.Default()
			if defaultErr != nil {
				return err
			}
			name = server.Name
		}
		return fmt.Errorf("%w: run \"passerby server login %s\"", err, name)
	}
	return err
}
