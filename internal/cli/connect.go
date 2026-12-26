package cli

import (
	"errors"
	"fmt"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
)

// connectHint adds the command that solves a failed app.Connect, if there is one.
// name is what was given to Connect.
func connectHint(err error, store *config.Store, name string) error {
	switch {
	case errors.Is(err, config.ErrNoDefault):
		return fmt.Errorf("%w: choose one with \"jellyttl server use\", or add one with \"jellyttl server add\"", err)
	case errors.Is(err, config.ErrNoCredential), errors.Is(err, core.ErrUnauthorized), errors.Is(err, core.ErrNotAdmin):
		if name == "" {
			server, defaultErr := store.Default()
			if defaultErr != nil {
				return err
			}
			name = server.Name
		}
		return fmt.Errorf("%w: run \"jellyttl server login %s\"", err, name)
	}
	return err
}
