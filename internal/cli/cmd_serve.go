package cli

import "github.com/spf13/cobra"

func serveCommands(_ *Deps) []*cobra.Command {
	return []*cobra.Command{
		stub("serve", "Keep removing users as they expire"),
	}
}
