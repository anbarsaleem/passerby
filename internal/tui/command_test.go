package tui_test

import (
	"bytes"
	"context"
	"strings"

	"github.com/anbarsaleem/passerby/internal/cli"
	"github.com/anbarsaleem/passerby/internal/core"
	"github.com/anbarsaleem/passerby/internal/tui"
)

// The commands import package tui, so only this package can import both.
func init() {
	tui.RunCommand = func(dir string, clock core.Clock, args ...string) (int, string) {
		var out bytes.Buffer
		code := cli.Run(context.Background(), args, &cli.Deps{
			In: strings.NewReader(""), Out: &out, Err: &out, Clock: clock, Version: cli.VersionInfo{Version: "v1"},
			Getenv: func(name string) string {
				return map[string]string{"PASSERBY_CONFIG_DIR": dir}[name]
			},
			IsTerminal: func(any) bool { return false },
		})
		return code, out.String()
	}
}
