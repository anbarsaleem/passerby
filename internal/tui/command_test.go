package tui_test

import (
	"bytes"
	"context"
	"strings"

	"github.com/anbarsaleem/jellyttl/internal/cli"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/tui"
)

// The commands import package tui, so only this package can import both.
func init() {
	tui.RunCommand = func(dir string, clock core.Clock, args ...string) (int, string) {
		var out bytes.Buffer
		code := cli.Run(context.Background(), args, &cli.Deps{
			In: strings.NewReader(""), Out: &out, Err: &out, Clock: clock, Version: cli.VersionInfo{Version: "v1"},
			Getenv: func(name string) string {
				return map[string]string{"JELLYTTL_CONFIG_DIR": dir}[name]
			},
			IsTerminal: func(any) bool { return false },
		})
		return code, out.String()
	}
}
