package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/tui"
)

func tuiCommands(deps *Deps) []*cobra.Command {
	var server string
	var accessible bool
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive interface",
		Long: "Open the interactive interface, as \"jellyttl\" without arguments does.\n\n" +
			"With --accessible, or if ACCESSIBLE=1 is set, it uses plain questions and answers\n" +
			"that work with a screen reader. A yes or no must then be typed after its question.\n" +
			"All other answers are read in order, also if they were typed or sent ahead.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return openTUI(cmd.Context(), deps, server, accessible)
		},
	}
	serverFlag(cmd, &server)
	cmd.Flags().BoolVar(&accessible, "accessible", false, "use plain questions and answers, for screen readers")
	return []*cobra.Command{cmd}
}

// runTUI also runs when jellyttl is started in a terminal without arguments.
func runTUI(ctx context.Context, deps *Deps) error { return openTUI(ctx, deps, "", false) }

func openTUI(ctx context.Context, deps *Deps, server string, accessible bool) error {
	if !deps.IsTerminal(deps.In) || !deps.IsTerminal(deps.Out) {
		return errors.New("the interactive interface needs a terminal: see \"jellyttl help\" for the commands")
	}
	store, err := config.Open(deps.Getenv)
	if err != nil {
		return err
	}
	if server != "" {
		if _, err := store.Server(server); err != nil {
			return fmt.Errorf("server %q: %w", server, err)
		}
	}
	opts := tui.Options{
		Store: store, Clock: deps.Clock, Version: deps.Version.Version, Server: server,
		In: deps.In, Out: deps.Out, NoColor: deps.Getenv("NO_COLOR") != "",
	}
	// A dumb terminal cannot move the cursor.
	if accessible || isOn(deps.Getenv("ACCESSIBLE")) || deps.Getenv("TERM") == "dumb" {
		if !canPrompt(deps) {
			return errors.New("the accessible interface asks its questions on standard error, which is not a terminal")
		}
		return tui.RunPlain(ctx, opts, prompter{deps})
	}
	warnings, err := tui.Run(ctx, opts)
	for _, text := range warnings {
		warn(deps, "%s", text)
	}
	return err
}

func isOn(value string) bool {
	switch strings.ToLower(value) {
	case "", "0", "false", "no":
		return false
	}
	return true
}

type prompter struct{ deps *Deps }

func (p prompter) Line(ctx context.Context, label string) (string, error) {
	line, err := promptLine(ctx, p.deps, label)
	return line, inputEnded(err)
}

func (p prompter) Fresh(ctx context.Context, label string) (string, error) {
	line, err := promptFresh(ctx, p.deps, label)
	return line, inputEnded(err)
}

func (p prompter) Secret(ctx context.Context, label string) (core.Secret, error) {
	secret, err := promptSecret(ctx, p.deps, label)
	return secret, inputEnded(err)
}

func inputEnded(err error) error {
	if errors.Is(err, errNoInput) {
		return tui.ErrNoMoreInput
	}
	return err
}
