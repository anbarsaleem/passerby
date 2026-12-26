// Command passerby manages temporary Jellyfin users.
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"golang.org/x/term"

	"github.com/anbarsaleem/passerby/internal/cli"
	"github.com/anbarsaleem/passerby/internal/core"
)

// Set by the linker, see the Makefile.
var version, commit, date string

func main() { os.Exit(run()) }

func run() int {
	// A closed terminal or pipe must not end the program before it has signed out.
	signal.Ignore(syscall.SIGPIPE)
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // As it is under nohup.
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	// After the first signal, restore the default so that a second one ends the
	// program even if something ignores the cancelled context. A closing terminal
	// often sends SIGHUP twice, so that one is ignored from then on.
	context.AfterFunc(ctx, func() {
		signal.Ignore(syscall.SIGHUP)
		stop()
	})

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
