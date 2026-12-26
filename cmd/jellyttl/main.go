// Command jellyttl manages temporary Jellyfin users.
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"golang.org/x/term"

	"github.com/anbarsaleem/jellyttl/internal/cli"
	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Set by the linker, see the Makefile.
var version, commit, date string

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, restore the default so that a second one ends the
	// program even if something ignores the cancelled context.
	context.AfterFunc(ctx, stop)

	info, _ := debug.ReadBuildInfo()
	return cli.Run(ctx, os.Args[1:], &cli.Deps{
		In:         os.Stdin,
		Out:        os.Stdout,
		Err:        os.Stderr,
		Clock:      core.RealClock{},
		Version:    cli.ResolveVersion(cli.VersionInfo{Version: version, Commit: commit, Date: date}, info),
		Getenv:     os.Getenv,
		IsTerminal: isTerminal,
	})
}

func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
