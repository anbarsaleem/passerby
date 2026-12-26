// Package cli is the command line. It parses flags, calls the other packages and
// prints results. It holds no rules about users or servers.
//
// Each cmd_*.go file has one function that returns the commands it adds, and
// root.go calls them all. To implement a command, change only its own file.
package cli

import (
	"io"

	"github.com/anbarsaleem/passerby/internal/core"
)

// Deps is everything the commands get from outside. Commands must not use
// os.Stdin, os.Stdout, os.Stderr, os.Getenv or time.Now directly.
type Deps struct {
	In  io.Reader
	Out io.Writer // Results.
	Err io.Writer // Errors, prompts and progress.

	Clock   core.Clock
	Version VersionInfo
	Getenv  func(string) string
	// IsTerminal reports whether In, Out or Err is a terminal.
	IsTerminal func(stream any) bool
}
