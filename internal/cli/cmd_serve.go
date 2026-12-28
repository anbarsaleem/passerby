package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/guard"
	"github.com/anbarsaleem/passerby/internal/service"
)

// Environment variables for running without saved settings, as in a container.
const (
	envURL          = "PASSERBY_URL"
	envKeyFile      = "PASSERBY_API_KEY_FILE"
	envServerID     = "PASSERBY_SERVER_ID"
	envAllowHTTP    = "PASSERBY_ALLOW_HTTP"
	envHealthListen = "PASSERBY_HEALTH_LISTEN"
	envWebhookFile  = "PASSERBY_WEBHOOK_URL_FILE"
	envGuardListen  = "PASSERBY_GUARD_LISTEN"
	envGuardTrusted = "PASSERBY_GUARD_TRUSTED_PROXIES"
	envGuardGrants  = "PASSERBY_GUARD_GRANTS"

	envSetupPassword = "PASSERBY_SETUP_PASSWORD_FILE" //nolint:gosec // G101: the name of a variable.
	envSetupUser     = "PASSERBY_SETUP_USER"
	defaultSetupUser = "admin"
)

// openSecrets are refused, because others can see them there.
var openSecrets = map[string]string{"PASSERBY_API_KEY": envKeyFile, "PASSERBY_SETUP_PASSWORD": envSetupPassword}

const sourceHelp = "Instead of a saved server, the server can come from the environment. These\n" +
	"variables win over the default server and cannot be combined with --server:\n" +
	"  " + envURL + "           address of the server\n" +
	"  " + envKeyFile + "  file with an API key\n" +
	"  " + envServerID + "     ID the server must have (recommended)\n" +
	"  " + envAllowHTTP + "    \"true\" permits plain HTTP on a private network"

const setupHelp = "A new Jellyfin server has no API key yet. To have passerby set the server up, give\n" +
	"it a password instead of a key. passerby then finishes the setup wizard, makes an\n" +
	"API key and keeps it in its settings folder as the server \"" + app.SetupServer + "\":\n" +
	"  " + envSetupPassword + "  file with the administrator's password\n" +
	"  " + envSetupUser + "           the administrator's name (default \"" + defaultSetupUser + "\")"

func serveCommands(deps *Deps) []*cobra.Command {
	var server, listen, webhookFile, guardListen, guardTrusted, guardGrants, format string
	serve := &cobra.Command{
		Use:   "serve",
		Short: "Keep removing users as they expire",
		Long: "Runs until it is stopped and ends the access of each user when their time runs\n" +
			"out. Run it as a service or in a container.\n\n" + sourceHelp + "\n\n" + setupHelp,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			log, err := newLogger(deps, format)
			if err != nil {
				return err
			}
			healthURL := ""
			if listen = healthListen(deps, listen); listen != "off" {
				if err := checkListenAddress(listen); err != nil {
					return err
				}
				if healthURL, err = service.HealthURL(listen); err != nil {
					return err
				}
			}
			target, err := openLink(deps, server, &app.Setup{Log: log, HealthURL: healthURL})
			if err != nil {
				return err
			}
			log.Info("using this server", "address", target.address, "from", target.from)
			if target.overridden {
				log.Warn("the environment variables win over the saved servers, which are not used")
			}
			opts := service.Options{
				Link: target.link, Hint: target.hint, Clock: deps.Clock, Log: log, Version: deps.Version.Version,
			}
			if target.setup != nil {
				opts.LongestPause = setupPause
			}
			if webhookFile == "" {
				webhookFile = deps.Getenv(envWebhookFile)
			}
			if webhookFile != "" {
				opts.OpenWebhook = func() (*service.Webhook, error) { return openWebhook(webhookFile) }
			}
			if listen != "off" {
				opts.Listen = func(ctx context.Context) (net.Listener, error) {
					return new(net.ListenConfig).Listen(ctx, "tcp", listen)
				}
			}
			guardListen = flagOrEnv(deps, guardListen, envGuardListen)
			guardTrusted = flagOrEnv(deps, guardTrusted, envGuardTrusted)
			if guardListen == "" && guardTrusted != "" {
				return errors.New("trusted proxies are given, but the guard is off: set --guard-listen or " + envGuardListen + " too")
			}
			guardGrants = flagOrEnv(deps, guardGrants, envGuardGrants)
			if guardListen == "" && guardGrants != "" {
				return errors.New("a setting for grants is given, but the guard is off: set --guard-listen or " + envGuardListen + " too")
			}
			if guardListen != "" {
				g, err := newGuard(deps, log, target, guardListen, guardTrusted, guardGrants)
				if err != nil {
					return err
				}
				opts.Guard = g.Run
				if target.setup != nil {
					opts.Guard = func(ctx context.Context) error { return guardAfterSetup(ctx, target.setup, g) }
				}
			}
			return service.Run(cmd.Context(), opts)
		},
	}
	serverFlag(serve, &server)
	healthFlag(serve, &listen)
	serve.Flags().StringVar(&webhookFile, "webhook-url-file", "",
		"file with a Discord or Slack webhook address that is told about trouble (or set "+envWebhookFile+")")
	serve.Flags().StringVar(&guardListen, "guard-listen", "",
		"address for the guard, a proxy in front of the server that asks for a sign-in for media, such as 127.0.0.1:8097 (or set "+envGuardListen+")")
	serve.Flags().StringVar(&guardTrusted, "guard-trusted-proxies", "",
		"addresses or networks, separated by commas, of proxies that tell the guard the client's address (or set "+envGuardTrusted+")")
	serve.Flags().StringVar(&guardGrants, "guard-grants", "",
		"who may play without a token what a sign-in at the same address has started: public (default, for public addresses that\n"+
			"a trusted proxy names), all (also private addresses and clients without a proxy) or off (or set "+envGuardGrants+")")
	serve.Flags().StringVar(&format, "log-format", "text", "text or json")

	var checked string
	check := &cobra.Command{
		Use:    "healthcheck",
		Short:  "Ask the service on this machine whether it is healthy",
		Hidden: true, // For the container image, which has no other HTTP client.
		Args:   usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			address := healthListen(deps, checked)
			if address == "off" {
				return errors.New("the health check is turned off")
			}
			return service.CheckHealth(cmd.Context(), address)
		},
	}
	healthFlag(check, &checked)
	return []*cobra.Command{serve, check}
}

func flagOrEnv(deps *Deps, flag, variable string) string {
	if flag != "" {
		return flag
	}
	return deps.Getenv(variable)
}

func newGuard(deps *Deps, log *slog.Logger, target target, listen, trusted, grants string) (*guard.Guard, error) {
	if !validListenAddress(listen) {
		return nil, errors.New("the address for the guard must look like 127.0.0.1:8097")
	}
	proxies, err := guard.ParseTrusted(trusted)
	if err != nil {
		return nil, fmt.Errorf("the guard's trusted proxies: %w", err)
	}
	who, err := guard.ParseGrants(grants)
	if err != nil {
		return nil, fmt.Errorf("the guard's grants %w", err)
	}
	return guard.New(guard.Options{
		Server: target.address, AllowInsecure: target.insecure, Listen: listen, Trusted: proxies, Grants: who, Clock: deps.Clock, Log: log,
	})
}

// setupPause is short, because a new server is open to everyone until it is set up.
const setupPause = 5 * time.Second

// guardAfterSetup keeps the guard closed while the setup wizard is open to everyone.
func guardAfterSetup(ctx context.Context, setup *app.Setup, g *guard.Guard) error {
	if err := setup.AwaitWizard(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return g.Run(ctx)
}

func healthFlag(cmd *cobra.Command, listen *string) {
	cmd.Flags().StringVar(listen, "health-listen", "",
		"address for health checks, or \"off\" (default "+service.DefaultHealthListen+", or "+envHealthListen+")")
}

func healthListen(deps *Deps, flag string) string {
	if address := flagOrEnv(deps, flag, envHealthListen); address != "" {
		return address
	}
	return service.DefaultHealthListen
}

func checkListenAddress(address string) error {
	if !validListenAddress(address) {
		return errors.New("the address for health checks must look like " + service.DefaultHealthListen + ", or be \"off\"")
	}
	return nil
}

func validListenAddress(address string) bool {
	_, port, err := net.SplitHostPort(address)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	return err == nil
}

func newLogger(deps *Deps, format string) (*slog.Logger, error) {
	switch format {
	case "text":
		return slog.New(slog.NewTextHandler(deps.Err, nil)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(deps.Err, nil)), nil
	}
	return nil, usageError{errors.New("--log-format must be text or json")}
}

func openWebhook(path string) (*service.Webhook, error) {
	// The same rules on who may read the file apply as for an API key.
	address, err := config.ReadCredentialFile(path, core.CredentialAPIKey)
	if errors.Is(err, config.ErrInvalidToken) {
		err = fmt.Errorf("%w: %w", service.ErrBadWebhook, err)
	}
	if err != nil {
		return nil, fmt.Errorf("the webhook address file: %w", err)
	}
	return service.NewWebhook(address.Token)
}

// target is the server that an unattended command works on.
type target struct {
	link *app.Link
	hint func(error) error // Adds the solution to an error, if there is one.

	address, from string     // For the log.
	insecure      bool       // Plain HTTP is allowed on a private network.
	overridden    bool       // There are saved servers, but the environment wins.
	setup         *app.Setup // Nil unless the environment asks for one.
}

// openLink finds the server without contacting it. A setup that is asked for in the
// environment is completed from there. Without one, the server must be set up already.
func openLink(deps *Deps, name string, setup *app.Setup) (target, error) {
	if usesEnvironment(deps) {
		if name != "" {
			return target{}, errors.New("--server and the PASSERBY_ variables for a server contradict each other: use only one of them")
		}
		if deps.Getenv(envSetupPassword) != "" || deps.Getenv(envSetupUser) != "" || deps.Getenv("PASSERBY_SETUP_PASSWORD") != "" {
			found, err := setupServer(deps, setup)
			if err != nil {
				return target{}, setupHint(err)
			}
			return found, nil
		}
		source, address, insecure, err := environmentServer(deps)
		if err != nil {
			return target{}, environmentHint(err)
		}
		store, err := config.Open(deps.Getenv)
		return target{
			link: app.NewLink(source, deps.Clock, deps.Version.Version), hint: environmentHint,
			address: address, from: "environment variables", insecure: insecure,
			overridden: err == nil && len(store.Servers()) > 0,
		}, nil
	}
	store, err := config.Open(deps.Getenv)
	if err != nil {
		return target{}, fmt.Errorf("%w, or set %s and %s", err, envURL, envKeyFile)
	}
	hint := func(err error) error { return connectHint(err, store, name) }
	if name == "" {
		server, err := store.Default()
		if err != nil {
			return target{}, fmt.Errorf("%w, or set %s and %s", hint(err), envURL, envKeyFile)
		}
		name = server.Name
	}
	source, err := app.SavedServer(store, name)
	if err != nil {
		return target{}, hint(err)
	}
	server, err := store.Server(name)
	if err != nil {
		return target{}, err
	}
	return target{
		link: app.NewLink(source, deps.Clock, deps.Version.Version), hint: hint,
		address: server.URL, from: fmt.Sprintf("saved server %q", name), insecure: server.AllowInsecure,
	}, nil
}

func usesEnvironment(deps *Deps) bool {
	for _, name := range []string{envURL, envKeyFile, envServerID, envAllowHTTP, envSetupPassword, envSetupUser} {
		if deps.Getenv(name) != "" {
			return true
		}
	}
	for name := range openSecrets {
		if deps.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func refuseOpenSecrets(deps *Deps) error {
	for name, file := range openSecrets {
		if deps.Getenv(name) != "" {
			return fmt.Errorf("%s is not supported, because others can see it there: put its value in a file and set %s to its path", name, file)
		}
	}
	return nil
}

func allowsHTTP(deps *Deps) (bool, error) {
	text := deps.Getenv(envAllowHTTP)
	if text == "" {
		return false, nil
	}
	allow, err := strconv.ParseBool(text)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", envAllowHTTP)
	}
	return allow, nil
}

func environmentServer(deps *Deps) (source app.Source, address string, allowHTTP bool, err error) {
	if err := refuseOpenSecrets(deps); err != nil {
		return app.Source{}, "", false, err
	}
	url, keyFile := deps.Getenv(envURL), deps.Getenv(envKeyFile)
	if url == "" || keyFile == "" {
		return app.Source{}, "", false, fmt.Errorf("set both %s and %s, or choose a saved server with --server", envURL, envKeyFile)
	}
	if allowHTTP, err = allowsHTTP(deps); err != nil {
		return app.Source{}, "", false, err
	}
	source, err = app.DirectServer(url, keyFile, deps.Getenv(envServerID), allowHTTP)
	if err != nil {
		return app.Source{}, "", false, fmt.Errorf("%s: %w", envURL, err)
	}
	address, err = config.NormalizeURL(url)
	return source, address, allowHTTP, err
}

// setupServer is environmentServer for a server that passerby sets up itself.
func setupServer(deps *Deps, setup *app.Setup) (target, error) {
	if err := refuseOpenSecrets(deps); err != nil {
		return target{}, err
	}
	url, passwordFile := deps.Getenv(envURL), deps.Getenv(envSetupPassword)
	if url == "" || passwordFile == "" {
		return target{}, fmt.Errorf("to set up a server, set both %s and %s", envURL, envSetupPassword)
	}
	if deps.Getenv(envKeyFile) != "" {
		return target{}, fmt.Errorf("%s and %s contradict each other: use the first if you have an API key, and the second to have passerby make one",
			envKeyFile, envSetupPassword)
	}
	allowHTTP, err := allowsHTTP(deps)
	if err != nil {
		return target{}, err
	}
	store, err := config.Open(deps.Getenv)
	if err != nil {
		return target{}, err
	}
	found := target{hint: setupHint, from: "environment variables, with setup", setup: setup}
	var source app.Source
	if setup == nil {
		if source, err = app.SavedServer(store, app.SetupServer); errors.Is(err, config.ErrUnknownServer) {
			err = errors.New("the server is not set up yet: \"passerby serve\" does that")
		}
	} else {
		setup.Store, setup.Clock, setup.Version = store, deps.Clock, deps.Version.Version
		setup.URL, setup.AllowInsecure, setup.ServerID = url, allowHTTP, deps.Getenv(envServerID)
		setup.Admin, setup.PasswordFile = cmp.Or(deps.Getenv(envSetupUser), defaultSetupUser), passwordFile
		source, err = setup.Source()
	}
	if err != nil {
		return target{}, err
	}
	found.link = app.NewLink(source, deps.Clock, deps.Version.Version)
	found.insecure = allowHTTP
	found.address, err = config.NormalizeURL(url)
	return found, err
}

func setupHint(err error) error {
	const again = "run \"passerby server remove " + app.SetupServer + "\" with the same settings folder, and passerby sets it up again"
	switch {
	case errors.Is(err, core.ErrInsecureURL):
		return environmentHint(err)
	case errors.Is(err, core.ErrServerMismatch):
		return fmt.Errorf("%w: check %s and %s. If you replaced the server on purpose, %s", err, envURL, envServerID, again)
	case errors.Is(err, app.ErrSetupTaken):
		return fmt.Errorf("%w: nothing was changed. If that was not you, start over with an empty server. If it was, finish the setup in a browser, "+
			"put your password in the file that %s names and restart passerby", err, envSetupPassword)
	case errors.Is(err, app.ErrWrongPassword):
		return fmt.Errorf("%w: it is not tried again. Correct %s or the file that %s names, or use an API key with %s, and restart passerby",
			err, envSetupUser, envSetupPassword, envKeyFile)
	case errors.Is(err, core.ErrNotAdmin), errors.Is(err, core.ErrForbidden):
		return fmt.Errorf("%w: %s must name an administrator who is not disabled. Correct that and restart passerby", err, envSetupUser)
	case errors.Is(err, core.ErrUnauthorized):
		return fmt.Errorf("%w: if someone deleted the API key \"passerby\", %s", err, again)
	}
	return err
}

func environmentHint(err error) error {
	switch {
	case errors.Is(err, core.ErrInsecureURL):
		return fmt.Errorf("%w: use https://, or set %s=true on a private network", err, envAllowHTTP)
	case errors.Is(err, core.ErrServerMismatch):
		return fmt.Errorf("%w: check %s and %s", err, envURL, envServerID)
	case errors.Is(err, core.ErrUnauthorized), errors.Is(err, core.ErrNotAdmin):
		return fmt.Errorf("%w: put a valid API key in the file that %s names", err, envKeyFile)
	}
	return err
}

// connectOnce is connect for commands that run unattended. It also compares the
// clocks and accepts a server from the environment.
func connectOnce(ctx context.Context, deps *Deps, name string) (app.Connection, error) {
	target, err := openLink(deps, name, nil)
	if err != nil {
		return app.Connection{}, err
	}
	checked, err := target.link.Check(ctx)
	if err != nil {
		return app.Connection{}, target.hint(err)
	}
	if warning := checked.Clock.Warning(); warning != "" {
		_, _ = fmt.Fprintln(deps.Err, "Warning:", warning)
	}
	if checked.FoundID != "" {
		_, _ = fmt.Fprintf(deps.Err, "Warning: no server ID is configured. Set %s=%s, so that no other server is trusted.\n",
			envServerID, core.SanitizeText(checked.FoundID))
	}
	return checked.Connection, nil
}
