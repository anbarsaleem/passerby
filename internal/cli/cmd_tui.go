package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

func tuiCommands(_ *Deps) []*cobra.Command {
	return []*cobra.Command{
		stub("tui", "Open the interactive interface"),
	}
}

// runTUI also runs when jellyttl is started in a terminal without arguments.
func runTUI(_ context.Context, _ *Deps) error {
	return fmt.Errorf("the interactive interface is %w, see \"jellyttl help\"", errNotImplemented)
}
