package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Exit codes.
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitUsage       = 2
	ExitInterrupted = 130
)

// maxErrorText leaves room for a wrapped error with some detail.
const maxErrorText = 2000

var errNotImplemented = errors.New("not implemented yet")

// usageError marks a mistake in how the command was typed.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// Run executes the command line, without the program name, and returns the exit
// code. Errors are printed to deps.Err.
func Run(ctx context.Context, args []string, deps *Deps) int {
	root := newRoot(deps)
	if args == nil {
		args = []string{} // Cobra would fall back to os.Args.
	}
	root.SetArgs(args)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(deps.Err, "jellyttl: interrupted")
		return ExitInterrupted
	}
	// An error may quote text from the server.
	_, _ = fmt.Fprintln(deps.Err, "jellyttl:", core.SanitizeTextLimit(err.Error(), maxErrorText))
	if _, ok := errors.AsType[usageError](err); ok {
		_, _ = fmt.Fprintln(deps.Err, `Run "jellyttl help" for usage.`)
		return ExitUsage
	}
	return ExitFailure
}

func newRoot(deps *Deps) *cobra.Command {
	root := &cobra.Command{
		Use:   "jellyttl",
		Short: "Temporary, view-only users for Jellyfin",
		Long: "jellyttl creates Jellyfin users that can watch but not change anything, and\n" +
			"removes them when their time runs out.\n\n" +
			"Run it without arguments in a terminal for the interactive interface.",
		Args:          usageArgs(cobra.NoArgs),
		SilenceErrors: true, // Run prints them.
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsTerminal(deps.In) && deps.IsTerminal(deps.Out) {
				return runTUI(cmd.Context(), deps)
			}
			return cmd.Help()
		},
	}
	root.SetIn(deps.In)
	root.SetOut(deps.Out)
	root.SetErr(deps.Err)
	root.SetFlagErrorFunc(flagError)

	for _, add := range []func(*Deps) []*cobra.Command{
		serverCommands,
		userCommands,
		reapCommands,
		serveCommands,
		tuiCommands,
		versionCommands,
	} {
		root.AddCommand(add(deps)...)
	}
	return root
}

// flagError keeps what was typed out of the message, since someone may try
// --password=SECRET.
func flagError(_ *cobra.Command, err error) error {
	if bad, ok := errors.AsType[*pflag.InvalidValueError](err); ok {
		flag := bad.GetFlag()
		if flag.Value.Type() == "bool" {
			err = fmt.Errorf("--%s takes no value", flag.Name)
		} else {
			err = fmt.Errorf("the value of --%s is not a valid %s", flag.Name, flag.Value.Type())
		}
	} else if missing, ok := errors.AsType[*pflag.ValueRequiredError](err); ok {
		err = fmt.Errorf("--%s needs a value", missing.GetFlag().Name)
	} else if unknown, ok := errors.AsType[*pflag.NotExistError](err); ok && unknown.GetSpecifiedShortnames() != "" {
		err = errors.New("unknown short flag")
	} else if _, ok := errors.AsType[*pflag.InvalidSyntaxError](err); ok {
		err = errors.New("a flag is malformed")
	}
	return usageError{err}
}

// usageArgs makes a failed argument check exit with ExitUsage. Wrap the Args of
// every command in it.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError{err}
		}
		return nil
	}
}

// group is a command that only holds other commands. Without the argument check
// Cobra would answer a mistyped subcommand with help and success.
func group(use, short string, children ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  usageArgs(cobra.NoArgs),
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(children...)
	return cmd
}

// stub stands in for a planned command. It is left out of the help.
func stub(use, short string) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		Hidden:             true,
		DisableFlagParsing: true, // Its flags do not exist yet.
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("%s: %w", cmd.CommandPath(), errNotImplemented)
		},
	}
}
