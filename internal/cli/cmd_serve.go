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

const sourceHelp = "Without --server, the server can also come from the environment:\n" +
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
			link, hint, err := openLink(deps, server)
			if err != nil {
				return err
			}
			opts := service.Options{Link: link, Clock: deps.Clock, Log: log, Version: deps.Version.Version}
			if webhookFile == "" {
				webhookFile = deps.Getenv(envWebhookFile)
			}
			if webhookFile != "" {
				if opts.Webhook, err = openWebhook(webhookFile); err != nil {
					return err
				}
			}
			if listen = healthListen(deps, listen); listen != "off" {
				var config net.ListenConfig
				if opts.Health, err = config.Listen(cmd.Context(), "tcp", listen); err != nil {
					return fmt.Errorf("cannot answer health checks: %w", err)
				}
			}
			return hint(service.Run(cmd.Context(), opts))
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
	if err != nil {
		return nil, fmt.Errorf("the webhook address file: %w", err)
	}
	return service.NewWebhook(address.Token)
}

// openLink finds the server for commands that run unattended. hint adds the
// solution to an error, if there is one.
func openLink(deps *Deps, name string) (link *app.Link, hint func(error) error, err error) {
	var source app.Source
	if name == "" && usesEnvironment(deps) {
		hint = environmentHint
		source, err = environmentServer(deps)
	} else {
		var store *config.Store
		if store, err = config.Open(deps.Getenv); err != nil {
			return nil, nil, fmt.Errorf("%w, or set %s and %s", err, envURL, envKeyFile)
		}
		hint = func(err error) error { return connectHint(err, store, name) }
		source, err = app.SavedServer(store, name)
		if errors.Is(err, config.ErrNoDefault) {
			return nil, nil, fmt.Errorf("%w, or set %s and %s", hint(err), envURL, envKeyFile)
		}
	}
	if err != nil {
		return nil, nil, hint(err)
	}
	return app.NewLink(source, deps.Clock, deps.Version.Version), hint, nil
}

func usesEnvironment(deps *Deps) bool {
	for _, name := range []string{envURL, envKeyFile, envServerID, envAllowHTTP, "JELLYTTL_API_KEY"} {
		if deps.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func environmentServer(deps *Deps) (app.Source, error) {
	if deps.Getenv("JELLYTTL_API_KEY") != "" {
		return app.Source{}, fmt.Errorf("JELLYTTL_API_KEY is not supported, because others can see it there: "+
			"put the key in a file and set %s to its path", envKeyFile)
	}
	url, keyFile := deps.Getenv(envURL), deps.Getenv(envKeyFile)
	if url == "" || keyFile == "" {
		return app.Source{}, fmt.Errorf("set both %s and %s, or choose a saved server with --server", envURL, envKeyFile)
	}
	allowHTTP := false
	if text := deps.Getenv(envAllowHTTP); text != "" {
		var err error
		if allowHTTP, err = strconv.ParseBool(text); err != nil {
			return app.Source{}, fmt.Errorf("%s must be true or false", envAllowHTTP)
		}
	}
	source, err := app.DirectServer(url, keyFile, deps.Getenv(envServerID), allowHTTP)
	if err != nil {
		return app.Source{}, fmt.Errorf("%s: %w", envURL, err)
	}
	return source, nil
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
	link, hint, err := openLink(deps, name)
	if err != nil {
		return app.Connection{}, err
	}
	checked, err := link.Check(ctx)
	if err != nil {
		return app.Connection{}, hint(err)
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
