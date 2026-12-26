package cli

import "github.com/spf13/cobra"

func serverCommands(_ *Deps) []*cobra.Command {
	server := group("server", "Manage the servers jellyttl knows",
		stub("add", "Add a server and sign in as an administrator"),
		stub("list", "List the servers"),
		stub("remove", "Forget a server and its credential"),
		stub("use", "Choose the default server"),
	)
	server.Hidden = true // Until its commands exist.
	return []*cobra.Command{
		server,
		stub("whoami", "Show the server and the account in use"),
	}
}
