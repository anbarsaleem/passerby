package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/config"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/reaper"
)

func reapCommands(deps *Deps) []*cobra.Command {
	var server string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "reap",
		Short: "Remove expired users once, then exit",
		Long: "Ends the access of every user whose time has run out, then exits. Run it from\n" +
			"cron if you do not use the background service. It fails if any user could not\n" +
			"be dealt with, or has an expiry that cannot be read; the next run tries again.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := config.Open(deps.Getenv)
			if err != nil {
				return err
			}
			conn, err := app.Connect(cmd.Context(), store, server, deps.Version.Version)
			if err != nil {
				return err
			}
			res, err := reaper.New(conn.Client, deps.Clock, reaper.Options{DryRun: dryRun}).RunOnce(cmd.Context())
			if err != nil && len(res.Removed)+len(res.Disabled)+len(res.Failed) == 0 {
				return err // A summary of nothing would look like success.
			}
			printErr := printReap(deps.Out, res, dryRun)
			if err != nil {
				return err
			}
			if n := len(res.Failed); n > 0 {
				return fmt.Errorf("could not finish with %d expired user(s)", n)
			}
			if n := len(res.Malformed); n > 0 { // They may be guests who never expire.
				return fmt.Errorf("%d user(s) need a look in the dashboard: they may be temporary, but their expiry cannot be read", n)
			}
			return printErr
		},
	}
	cmd.Flags().StringVar(&server, "server", "", "name of the saved server (default: the default server)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would happen, without changing anything")
	return []*cobra.Command{cmd}
}

func printReap(w io.Writer, res reaper.Result, dryRun bool) error {
	var b strings.Builder
	line := func(what string, u reaper.User, detail string) {
		if detail != "" {
			detail = ": " + core.SanitizeTextLimit(detail, maxErrorText)
		}
		fmt.Fprintf(&b, "%s %s (%s)%s\n", what, u.Name, u.ID, detail)
	}
	removed, disabled := "removed", "disabled"
	if dryRun {
		removed, disabled = "would remove", "would disable"
	}
	for _, u := range res.Removed {
		line(removed, u, "")
	}
	for _, u := range res.Disabled {
		line(disabled, u, "")
	}
	for _, f := range res.Failed {
		line("failed", f.User, f.Err.Error())
	}
	for _, s := range res.Skipped {
		line("skipped", s.User, s.Reason)
	}
	for _, u := range res.Malformed {
		line("left alone", u, "its marker is malformed or its policy cannot be read")
	}
	fmt.Fprintf(&b, "%d %s, %d %s, %d failed, %d skipped, %d malformed\n", len(res.Removed), removed,
		len(res.Disabled), disabled, len(res.Failed), len(res.Skipped), len(res.Malformed))
	if !res.NextExpiry.IsZero() {
		fmt.Fprintf(&b, "next expiry: %s\n", res.NextExpiry.UTC().Format(time.RFC3339))
	}
	_, err := io.WriteString(w, b.String())
	return err
}
