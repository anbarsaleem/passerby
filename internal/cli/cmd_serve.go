package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/service"
)

// Environment variables for running without saved settings, as in a container.
const (
	envURL          = "JELLYTTL_URL"
	envKeyFile      = "JELLYTTL_API_KEY_FILE"
	envServerID     = "JELLYTTL_SERVER_ID"
	envAllowHTTP    = "JELLYTTL_ALLOW_HTTP"
	envHealthListen = "JELLYTTL_HEALTH_LISTEN"
	envWebhookFile  = "JELLYTTL_WEBHOOK_URL_FILE"
)

const sourceHelp = "Instead of a saved server, the server can come from the environment. These\n" +
	"variables win over the default server and cannot be combined with --server:\n" +
	"  " + envURL + "           address of the server\n" +
	"  " + envKeyFile + "  file with an API key\n" +
	"  " + envServerID + "     ID the server must have (recommended)\n" +
	"  " + envAllowHTTP + "    \"true\" permits plain HTTP on a private network"

func serveCommands(deps *Deps) []*cobra.Command {
	var server, listen, webhookFile, format string
	serve := &cobra.Command{
		Use:   "serve",
		Short: "Keep removing users as they expire",
		Long: "Runs until it is stopped and ends the access of each user when their time runs\n" +
			"out. Run it as a service or in a container.\n\n" + sourceHelp,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			log, err := newLogger(deps, format)
			if err != nil {
				return err
			}
			target, err := openLink(deps, server)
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
			if webhookFile == "" {
				webhookFile = deps.Getenv(envWebhookFile)
			}
			if webhookFile != "" {
				opts.OpenWebhook = func() (*service.Webhook, error) { return openWebhook(webhookFile) }
			}
			if listen = healthListen(deps, listen); listen != "off" {
				if err := checkListenAddress(listen); err != nil {
					return err
				}
				opts.Listen = func(ctx context.Context) (net.Listener, error) {
					return new(net.ListenConfig).Listen(ctx, "tcp", listen)
				}
			}
			return service.Run(cmd.Context(), opts)
		},
	}
	serverFlag(serve, &server)
	healthFlag(serve, &listen)
	serve.Flags().StringVar(&webhookFile, "webhook-url-file", "",
		"file with a Discord or Slack webhook address that is told about trouble (or set "+envWebhookFile+")")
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

func healthFlag(cmd *cobra.Command, listen *string) {
	cmd.Flags().StringVar(listen, "health-listen", "",
		"address for health checks, or \"off\" (default "+service.DefaultHealthListen+", or "+envHealthListen+")")
}

func healthListen(deps *Deps, flag string) string {
	if flag != "" {
		return flag
	}
	if address := deps.Getenv(envHealthListen); address != "" {
		return address
	}
	return service.DefaultHealthListen
}

func checkListenAddress(address string) error {
	_, port, err := net.SplitHostPort(address)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		return errors.New("the address for health checks must look like " + service.DefaultHealthListen + ", or be \"off\"")
	}
	return nil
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

	address, from string // For the log.
	overridden    bool   // There are saved servers, but the environment wins.
}

// openLink finds the server without contacting it.
func openLink(deps *Deps, name string) (target, error) {
	if usesEnvironment(deps) {
		if name != "" {
			return target{}, errors.New("--server and the JELLYTTL_ variables for a server contradict each other: use only one of them")
		}
		source, address, err := environmentServer(deps)
		if err != nil {
			return target{}, environmentHint(err)
		}
		store, err := config.Open(deps.Getenv)
		return target{
			link: app.NewLink(source, deps.Clock, deps.Version.Version), hint: environmentHint,
			address: address, from: "environment variables", overridden: err == nil && len(store.Servers()) > 0,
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
		address: server.URL, from: fmt.Sprintf("saved server %q", name),
	}, nil
}

func usesEnvironment(deps *Deps) bool {
	for _, name := range []string{envURL, envKeyFile, envServerID, envAllowHTTP, "JELLYTTL_API_KEY"} {
		if deps.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func environmentServer(deps *Deps) (source app.Source, address string, err error) {
	if deps.Getenv("JELLYTTL_API_KEY") != "" {
		return app.Source{}, "", fmt.Errorf("JELLYTTL_API_KEY is not supported, because others can see it there: "+
			"put the key in a file and set %s to its path", envKeyFile)
	}
	url, keyFile := deps.Getenv(envURL), deps.Getenv(envKeyFile)
	if url == "" || keyFile == "" {
		return app.Source{}, "", fmt.Errorf("set both %s and %s, or choose a saved server with --server", envURL, envKeyFile)
	}
	allowHTTP := false
	if text := deps.Getenv(envAllowHTTP); text != "" {
		if allowHTTP, err = strconv.ParseBool(text); err != nil {
			return app.Source{}, "", fmt.Errorf("%s must be true or false", envAllowHTTP)
		}
	}
	source, err = app.DirectServer(url, keyFile, deps.Getenv(envServerID), allowHTTP)
	if err != nil {
		return app.Source{}, "", fmt.Errorf("%s: %w", envURL, err)
	}
	address, err = config.NormalizeURL(url)
	return source, address, err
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
	target, err := openLink(deps, name)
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
