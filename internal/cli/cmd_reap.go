package cli

import "github.com/spf13/cobra"

func reapCommands(_ *Deps) []*cobra.Command {
	return []*cobra.Command{
		stub("reap", "Remove expired users once, then exit"),
	}
}
