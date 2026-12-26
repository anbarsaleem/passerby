#!/bin/sh
# Usage: sbom.sh PROGRAM FILE DATE
#
# Writes the bill of materials of a program to FILE. The time of the build, in the
# zone of this machine, and the hashes of the tool would make each build differ.
set -eu
[ $# = 3 ] || { echo "usage: $0 PROGRAM FILE DATE" >&2; exit 2; }
cyclonedx-gomod bin -json -noserial "$1" >"$2.tmp"
jq --arg date "$3" '.metadata.timestamp = $date | del(.metadata.tools[].hashes)' "$2.tmp" >"$2"
rm -- "$2.tmp"
