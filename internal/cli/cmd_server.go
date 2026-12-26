package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/service"
)

func serverCommands(deps *Deps) []*cobra.Command {
	server := group("server", "Manage the servers jellyttl knows",
		serverAddCommand(deps),
		serverLoginCommand(deps),
		serverListCommand(deps),
		serverUseCommand(deps),
		serverSetHealthCommand(deps),
		serverRemoveCommand(deps),
	)
	return []*cobra.Command{server, whoamiCommand(deps)}
}

// signInFlags choose how to sign in. Quick Connect is the default.
type signInFlags struct {
	password   bool
	apiKeyFile string
}

func (f *signInFlags) add(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.password, "password", false, "ask for a user name and password instead of using Quick Connect")
	cmd.Flags().StringVar(&f.apiKeyFile, "api-key-file", "", "read an API key from this `file`, or from standard input if it is -")
}

// check runs before the server is contacted.
func (f *signInFlags) check(cmd *cobra.Command, deps *Deps) error {
	if cmd.Flags().Changed("api-key-file") {
		if f.password {
			return usageError{errors.New("use either --password or --api-key-file, not both")}
		}
		if f.apiKeyFile == "" {
			return usageError{errors.New("--api-key-file needs a path, or - for standard input")}
		}
	}
	if f.password && !canPrompt(deps) {
		return errors.New("--password needs a terminal: leave it out to use Quick Connect, or use --api-key-file")
	}
	return nil
}

func (f *signInFlags) readKey(ctx context.Context, deps *Deps) (core.Secret, error) {
	if f.apiKeyFile != "-" {
		credential, err := config.ReadCredentialFile(f.apiKeyFile, core.CredentialAPIKey)
		return credential.Token, err
	}
	if canPrompt(deps) {
		return promptSecret(ctx, deps, "API key: ")
	}
	if deps.IsTerminal(deps.In) { // It would be shown while it is typed.
		return core.Secret{}, errors.New("cannot ask for the API key here: use --api-key-file with a path")
	}
	return readPipedSecret(ctx, deps.In)
}

func (f *signInFlags) signIn(ctx context.Context, deps *Deps, flow *app.SignInFlow) (app.SignedIn, error) {
	showFound(deps, flow)
	result, err := f.run(ctx, deps, flow)
	// Run only prints "interrupted" after Ctrl+C, but a token left behind matters.
	if ctx.Err() != nil && (errors.Is(err, app.ErrStillSignedIn) || errors.Is(err, app.ErrCodeStillOpen) || errors.Is(err, core.ErrOutcomeUnknown)) {
		warn(deps, "%s", core.SanitizeTextLimit(err.Error(), maxErrorText))
	}
	return result, err
}

func (f *signInFlags) run(ctx context.Context, deps *Deps, flow *app.SignInFlow) (app.SignedIn, error) {
	switch {
	case f.apiKeyFile != "":
		key, err := f.readKey(ctx, deps)
		if err != nil {
			return app.SignedIn{}, err
		}
		return flow.UseAPIKey(ctx, key)
	case f.password:
		return signInWithPassword(ctx, deps, flow)
	}
	pending, err := flow.StartQuickConnect(ctx)
	if errors.Is(err, app.ErrQuickConnectOff) {
		if !canPrompt(deps) {
			return app.SignedIn{}, fmt.Errorf("%w: use --password in a terminal, or --api-key-file", err)
		}
		progress(deps, "Quick Connect is turned off on this server. Sign in with a password instead, or press Ctrl+C to stop.")
		return signInWithPassword(ctx, deps, flow)
	}
	if err != nil {
		return app.SignedIn{}, err
	}
	progress(deps, "Quick Connect code: %s", pending.Code)
	progress(deps, "Enter it in a Jellyfin app where you are signed in as an administrator, under your user's Quick Connect.")
	progress(deps, "Waiting for up to 5 minutes. Press Ctrl+C to stop.")
	return flow.FinishQuickConnect(ctx, pending)
}

func signInWithPassword(ctx context.Context, deps *Deps, flow *app.SignInFlow) (app.SignedIn, error) {
	name, err := promptLine(ctx, deps, "User name: ")
	if err != nil {
		return app.SignedIn{}, err
	}
	password, err := promptSecret(ctx, deps, "Password (not shown): ")
	if err != nil {
		return app.SignedIn{}, err
	}
	return flow.SignInWithPassword(ctx, name, password)
}

func showFound(deps *Deps, flow *app.SignInFlow) {
	found := flow.Found()
	version := app.DisplayVersion(found.Info.Version)
	progress(deps, "Found %q, Jellyfin %s, server ID %q",
		core.SanitizeTextLimit(found.Info.Name, maxServerName), version, core.SanitizeText(found.Info.ID))
	if !found.Tested {
		warn(deps, "jellyttl is tested with Jellyfin %s, not with %s", app.TestedVersion, version)
	}
	if flow.Server().AllowInsecure {
		warn(deps, "this address uses plain HTTP: anyone on the network path can read the sign-in")
	}
}

// maxServerName leaves no room for a server's name to pose as other output.
const maxServerName = 60

func signInDeps(deps *Deps, store *config.Store) app.SignInDeps {
	return app.SignInDeps{
		Store: store, Clock: deps.Clock, Version: deps.Version.Version,
		OnCancel: sync.OnceFunc(func() { progress(deps, "Cancelling, waiting for the sign-out to finish...") }),
	}
}

func serverAddCommand(deps *Deps) *cobra.Command {
	var how signInFlags
	var add app.NewServer
	cmd := &cobra.Command{
		Use:   "add NAME --url URL",
		Short: "Add a server and sign in as an administrator",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if add.URL == "" {
				return usageError{errors.New("--url is required")}
			}
			if err := how.check(cmd, deps); err != nil {
				return err
			}
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			add.Name = args[0]
			flow, err := app.BeginAdd(ctx, signInDeps(deps, store), add)
			switch {
			case errors.Is(err, app.ErrServerExists):
				return fmt.Errorf("%w: use \"jellyttl server login %s\" to sign in again", err, add.Name)
			case errors.Is(err, core.ErrInsecureURL) && !add.AllowInsecure:
				return fmt.Errorf("%w: use https://, or --allow-http for a server on a private network", err)
			case err != nil:
				return err
			}
			result, err := how.signIn(ctx, deps, flow)
			if err != nil {
				return err
			}
			return printLine(deps, "Added server %q, signed in with %s", add.Name, account(result.Identity))
		},
	}
	how.add(cmd)
	cmd.Flags().StringVar(&add.URL, "url", "", "the server's address, such as https://jellyfin.example.com")
	cmd.Flags().StringVar(&add.HealthURL, "health-url", "", "the health address of jellyttl's background service, saved but not contacted")
	cmd.Flags().BoolVar(&add.AllowInsecure, "allow-http", false, "allow plain HTTP to a private address")
	return cmd
}

func serverLoginCommand(deps *Deps) *cobra.Command {
	var how signInFlags
	cmd := &cobra.Command{
		Use:   "login NAME",
		Short: "Sign in to a saved server again",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, name := cmd.Context(), args[0]
			if err := how.check(cmd, deps); err != nil {
				return err
			}
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			flow, err := app.BeginLogin(ctx, signInDeps(deps, store), name)
			if errors.Is(err, core.ErrServerMismatch) {
				return fmt.Errorf("%w: if the server was set up anew, remove it here and add it again", err)
			}
			if err != nil {
				return err
			}
			result, err := how.signIn(ctx, deps, flow)
			if err != nil {
				return err
			}
			if result.OldAPIKey {
				warn(deps, "the API key used before still works: revoke it in the server's dashboard if you no longer need it")
			}
			if result.OldTokenErr != nil {
				warn(deps, "the earlier sign-in could not be ended and stays valid until you revoke it in the server's dashboard: %s",
					core.SanitizeTextLimit(result.OldTokenErr.Error(), maxErrorText))
			}
			return printLine(deps, "Signed in to server %q with %s", name, account(result.Identity))
		},
	}
	how.add(cmd)
	return cmd
}

type serverJSON struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	ServerID  string `json:"server_id"`
	UserName  string `json:"user_name,omitempty"`
	HealthURL string `json:"health_url,omitempty"`
	AllowHTTP bool   `json:"allow_http"`
	Default   bool   `json:"default"`
}

func serverListCommand(deps *Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the servers",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(_ *cobra.Command, _ []string) error {
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			standard, _ := store.Default() // Without one, no name matches.
			list := []serverJSON{}
			for _, s := range store.Servers() {
				list = append(list, serverJSON{
					Name: s.Name, URL: core.SanitizeTextLimit(s.URL, maxErrorText), ServerID: s.ServerID, UserName: s.UserName,
					HealthURL: core.SanitizeTextLimit(s.HealthURL, maxErrorText), AllowHTTP: s.AllowInsecure, Default: s.Name == standard.Name,
				})
			}
			if asJSON {
				return printJSON(deps.Out, map[string]any{"servers": list})
			}
			if len(list) == 0 {
				return printLine(deps, `No servers yet. Add one with "jellyttl server add".`)
			}
			table := tabwriter.NewWriter(deps.Out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "NAME\tDEFAULT\tACCOUNT\tURL")
			for _, s := range list {
				mark, who := "", s.UserName
				if s.Default {
					mark = "yes"
				}
				if who == "" {
					who = "(API key)"
				}
				_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", s.Name, mark, who, s.URL)
			}
			return table.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func serverUseCommand(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "use NAME",
		Short: "Choose the default server",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(_ *cobra.Command, args []string) error {
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			if err := store.SetDefault(args[0]); err != nil {
				return fmt.Errorf("server %q: %w", args[0], err)
			}
			return printLine(deps, "The default server is now %q", args[0])
		},
	}
}

func serverSetHealthCommand(deps *Deps) *cobra.Command {
	var remove bool
	cmd := &cobra.Command{
		Use:   "set-health NAME (URL | --clear)",
		Short: "Change the health address of the background service",
		Long: "Save where jellyttl can ask whether its background service is running, such as\n" +
			"http://" + service.DefaultHealthListen + "/healthz. An empty URL removes the address, as --clear does.",
		Args: usageArgs(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, address := args[0], ""
			if len(args) == 2 {
				address = args[1]
			}
			switch {
			case len(args) == 1 && !remove:
				return usageError{errors.New("give the health address, or --clear to remove it")}
			case address != "" && remove:
				return usageError{errors.New("use either a health address or --clear, not both")}
			}
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			if err := app.SetHealthURL(store, name, address); err != nil {
				return userInput(err)
			}
			if address == "" {
				return printLine(deps, "Server %q has no health address now", name)
			}
			if err := app.CheckHealthURL(cmd.Context(), address); err != nil {
				if ctxErr := cmd.Context().Err(); ctxErr != nil {
					progress(deps, "The health address was saved but not checked.")
					return ctxErr
				}
				warn(deps, "the address was saved, but %s", core.SanitizeTextLimit(err.Error(), maxErrorText))
			}
			return printLine(deps, "Saved the health address of server %q", name)
		},
	}
	cmd.Flags().BoolVar(&remove, "clear", false, "remove the health address")
	return cmd
}

func serverRemoveCommand(deps *Deps) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "remove NAME",
		Short: "Sign out of a server and forget it",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, name := cmd.Context(), args[0]
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			server, err := store.Server(name)
			if err != nil {
				return fmt.Errorf("server %q: %w", name, err)
			}
			if !yes {
				if !canPrompt(deps) {
					return usageError{errors.New("removing a server needs --yes when there is no terminal to ask in")}
				}
				question := fmt.Sprintf("Sign out of and forget server %q (%s)?", name, core.SanitizeTextLimit(server.URL, maxErrorText))
				ok, err := confirm(ctx, deps, question)
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("nothing was removed")
				}
			}
			removed, err := app.RemoveServer(ctx, signInDeps(deps, store), name)
			if err != nil {
				return err
			}
			explainRemoved(deps, removed)
			return printLine(deps, "Removed server %q", name)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}

func explainRemoved(deps *Deps, removed app.Removed) {
	switch {
	case removed.SignOutErr != nil:
		warn(deps, "could not sign out, so the sign-in stays valid until you revoke it in the server's dashboard: %s",
			core.SanitizeTextLimit(removed.SignOutErr.Error(), maxErrorText))
	case removed.Kind == core.CredentialAPIKey:
		warn(deps, "the API key itself still works: revoke it in the server's dashboard if you no longer need it")
	case removed.Kind == "":
		warn(deps, "there was no saved credential to sign out with: check the server's dashboard for an old device \"jellyttl\"")
	}
	if removed.WasDefault {
		progress(deps, `There is no default server now. Choose one with "jellyttl server use".`)
	}
}

type whoamiJSON struct {
	Server     string              `json:"server"`
	URL        string              `json:"url"`
	ServerID   string              `json:"server_id"`
	ServerName string              `json:"server_name"`
	Version    string              `json:"version"`
	Credential core.CredentialKind `json:"credential"`
	UserID     string              `json:"user_id,omitempty"`
	UserName   string              `json:"user_name,omitempty"`
}

func whoamiCommand(deps *Deps) *cobra.Command {
	var asJSON bool
	var name string
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show the server and the account in use",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			conn, err := connect(cmd.Context(), deps, name)
			if err != nil {
				return err
			}
			info, err := conn.Client.ServerInfo(cmd.Context())
			if err != nil {
				return err
			}
			who := whoamiJSON{
				Server: conn.Server.Name, URL: core.SanitizeTextLimit(conn.Server.URL, maxErrorText), ServerID: conn.Server.ServerID,
				ServerName: core.SanitizeTextLimit(info.Name, maxServerName), Version: app.DisplayVersion(info.Version),
				Credential: core.CredentialUserToken, UserID: conn.Identity.UserID, UserName: core.SanitizeText(conn.Identity.UserName),
			}
			if conn.Identity.IsAPIKey {
				who.Credential = core.CredentialAPIKey
			}
			if asJSON {
				return printJSON(deps.Out, who)
			}
			signedIn, kind := fmt.Sprintf("%q (user ID %s)", who.UserName, who.UserID), "user token"
			if conn.Identity.IsAPIKey {
				signedIn, kind = "none", "API key"
			}
			return printLine(deps, "Server:     %s (%s)\nJellyfin:   %q, %s, ID %s\nAccount:    %s\nCredential: %s",
				who.Server, who.URL, who.ServerName, who.Version, who.ServerID, signedIn, kind)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	serverFlag(cmd, &name)
	return cmd
}

// account describes whose credential is in use.
func account(who core.Identity) string {
	if who.IsAPIKey {
		return "an API key"
	}
	return fmt.Sprintf("the account %q (user ID %s)", core.SanitizeText(who.UserName), who.UserID)
}

func printLine(deps *Deps, format string, args ...any) error {
	_, err := fmt.Fprintf(deps.Out, format+"\n", args...)
	return err
}

func printJSON(out io.Writer, v any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(v)
}

func progress(deps *Deps, format string, args ...any) {
	_, _ = fmt.Fprintf(deps.Err, format+"\n", args...)
}

func warn(deps *Deps, format string, args ...any) { progress(deps, "Warning: "+format, args...) }
