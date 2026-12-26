package cli

import "github.com/spf13/cobra"

func userCommands(_ *Deps) []*cobra.Command {
	return []*cobra.Command{
		stub("create", "Create a temporary user"),
		stub("list", "List temporary users"),
		stub("show", "Show one temporary user"),
		stub("extend", "Change when a temporary user expires"),
		stub("revoke", "End a temporary user's access now"),
		stub("libraries", "List the server's libraries"),
		stub("presets", "List the permission presets"),
	}
}
