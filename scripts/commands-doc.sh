#!/bin/sh
# Usage: commands-doc.sh PROGRAM
#
# Prints docs/commands.md, made from what PROGRAM says with --help.
set -eu
[ $# = 1 ] || { echo "usage: $0 PROGRAM" >&2; exit 2; }
program=$1

# section WORDS...: one command, then the commands below it.
section() {
	help=$("$program" "$@" --help)
	printf '\n## jellyttl%s\n\n```text\n%s\n```\n' "${*:+ $*}" "$help"
	printf '%s\n' "$help" | sed -n '/^Available Commands:/,/^$/s/^  \([a-z-]*\) .*/\1/p' |
		while read -r child; do
			case $child in help | completion) continue ;; esac
			section "$@" "$child"
		done
}

cat <<'END'
# Commands

This page is what each command prints with `--help`. It is made by `make commands-doc`, so do not edit it.
`jellyttl completion --help` explains how to get completion with the Tab key in your shell.

Commands end with status 0 if they worked, 1 if they failed, 2 if they were typed wrongly, and 130 after Ctrl+C.
END
section
