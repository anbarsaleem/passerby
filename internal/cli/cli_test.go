package cli

import (
	"bytes"
	"context"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// run executes args and returns the exit code and both outputs.
func run(ctx context.Context, terminal bool, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(ctx, args, &Deps{
		In: strings.NewReader(""), Out: &out, Err: &errOut,
		Clock:      core.RealClock{},
		Version:    VersionInfo{Version: "v1.2.3", Commit: "abc", Date: "2030-01-02"},
		Getenv:     func(string) string { return "" },
		IsTerminal: func(any) bool { return terminal },
	})
	return code, out.String(), errOut.String()
}

func TestExitCodesAndStreams(t *testing.T) {
	tests := []struct {
		args     string
		terminal bool
		code     int
		out, err string
	}{
		{args: "", code: ExitOK, out: "Usage:"},
		{args: "", terminal: true, code: ExitFailure, err: "interactive interface is not implemented"},
		{args: "version", code: ExitOK, out: "jellyttl v1.2.3\ncommit abc\ndate 2030-01-02\n"},
		{args: "version extra", code: ExitUsage, err: "extra"},
		{args: "bogus", code: ExitUsage, err: `unknown command "bogus"`},
		{args: "--bogus", code: ExitUsage, err: "--bogus"},
		{args: "server bogus", code: ExitUsage, err: `unknown command "bogus"`},
		{args: "server", code: ExitOK, out: "server"},
		{args: "create --ttl 3d sam", code: ExitFailure, err: "jellyttl create: not implemented yet"},
	}
	for _, name := range []string{
		"server add", "server list", "server remove", "server use", "whoami", "create", "list",
		"show", "extend", "revoke", "libraries", "presets", "reap", "serve", "tui",
	} {
		tests = append(tests, struct {
			args     string
			terminal bool
			code     int
			out, err string
		}{args: name, code: ExitFailure, err: name + ": not implemented yet"})
	}
	for _, tc := range tests {
		code, out, errOut := run(t.Context(), tc.terminal, strings.Fields(tc.args)...)
		if code != tc.code || !strings.Contains(out, tc.out) || !strings.Contains(errOut, tc.err) {
			t.Errorf("%q: code %d, out %q, err %q", tc.args, code, out, errOut)
		}
		if code == ExitOK && errOut != "" || code != ExitOK && out != "" {
			t.Errorf("%q: output on the wrong stream: out %q, err %q", tc.args, out, errOut)
		}
	}
}

func TestErrorTextIsSanitized(t *testing.T) {
	_, _, errOut := run(t.Context(), false, "\x1b[31mred\nline")
	if strings.ContainsAny(strings.TrimSuffix(errOut, "\n"), "\x1b") {
		t.Errorf("escape sequence printed: %q", errOut)
	}
}

func TestResolveVersion(t *testing.T) {
	info := &debug.BuildInfo{Main: debug.Module{Version: "v0.9.0"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "def"}, {Key: "vcs.time", Value: "then"}, {Key: "vcs.modified", Value: "true"},
	}}
	unknown := VersionInfo{"unknown", "unknown", "unknown"}
	tests := []struct {
		linked VersionInfo
		info   *debug.BuildInfo
		want   VersionInfo
	}{
		{VersionInfo{}, nil, unknown},
		{VersionInfo{}, &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, unknown},
		{VersionInfo{}, info, VersionInfo{"v0.9.0", "def (modified)", "then"}},
		{VersionInfo{"v1", "abc", "now"}, info, VersionInfo{"v1", "abc", "now"}},
	}
	for _, tc := range tests {
		if got := ResolveVersion(tc.linked, tc.info); got != tc.want {
			t.Errorf("got %+v, want %+v", got, tc.want)
		}
	}
}
