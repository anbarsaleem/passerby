package cli

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// VersionInfo identifies a build.
type VersionInfo struct {
	Version string
	Commit  string
	Date    string // Of the commit, so that builds can be reproduced.
}

// ResolveVersion fills gaps in what the linker set with what the Go toolchain
// recorded, which is all there is after "go install". info may be nil.
func ResolveVersion(linked VersionInfo, info *debug.BuildInfo) VersionInfo {
	v := linked
	if info != nil {
		if v.Version == "" && info.Main.Version != "(devel)" {
			v.Version = info.Main.Version
		}
		modified := false
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if v.Commit == "" {
					v.Commit = s.Value
				}
			case "vcs.time":
				if v.Date == "" {
					v.Date = s.Value
				}
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
		if modified && linked.Commit == "" && v.Commit != "" {
			v.Commit += " (modified)"
		}
	}
	for _, field := range []*string{&v.Version, &v.Commit, &v.Date} {
		if *field == "" {
			*field = "unknown"
		}
	}
	return v
}

func versionCommands(deps *Deps) []*cobra.Command {
	return []*cobra.Command{{
		Use:   "version",
		Short: "Print the version",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(_ *cobra.Command, _ []string) error {
			v := deps.Version
			_, err := fmt.Fprintf(deps.Out, "jellyttl %s\ncommit %s\ndate %s\n",
				core.SanitizeText(v.Version), core.SanitizeText(v.Commit), core.SanitizeText(v.Date))
			return err
		},
	}}
}
