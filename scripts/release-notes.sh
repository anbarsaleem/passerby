#!/bin/sh
# Usage: release-notes.sh TAG
#
# Prints what CHANGELOG.md says about the version of a tag such as v1.0.0, and
# fails if that is nothing. A test version such as v1.0.0-rc.1 uses the entry of
# 1.0.0 if it has none of its own.
set -eu
[ $# = 1 ] || { echo "usage: $0 TAG" >&2; exit 2; }
file=$(dirname -- "$0")/../CHANGELOG.md
version=${1#v}

entry() {
	awk -v want="## [$1]" '
		/^## / { on = index($0, want) == 1; next }
		/^\[[^]]*\]: / { on = 0 }
		on' "$file"
}
for name in "$version" "${version%%-*}"; do
	text=$(entry "$name")
	if [ -n "$text" ]; then
		printf '%s\n' "$text"
		exit 0
	fi
done
echo "CHANGELOG.md has no entry for $version" >&2
exit 1
