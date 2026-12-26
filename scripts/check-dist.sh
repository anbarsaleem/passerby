#!/bin/sh
# Usage: check-dist.sh [--paths-only] FOLDER
#
# Looks into everything that a release would publish: the files that
# FOLDER/checksums.txt names, and the files inside archives. Finds paths of the
# machine that built them, and private strings, see CONTRIBUTING.md.
#
# --paths-only leaves out the private strings, for CI, which has no list of them.
#
# Exit status: 0 clean, 1 problem found, 2 could not check.
set -u
. "$(dirname -- "$0")/../.githooks/lib.sh"
setup

if [ "${1-}" = --paths-only ]; then
	have_list=0
	scope="local paths only"
	shift
else
	[ "$have_list" = 1 ] || die "no private string list found, nothing was checked"
	scope="local paths and private strings"
fi
[ $# = 1 ] || die "expected one folder"
dist=$1
[ -s "$dist/checksums.txt" ] || die "there is no checksums.txt in that folder"

# The folders of this machine, and the places where home folders usually are.
# Not in a pipe, where "die" would only end that part of it.
root=$(cd -- "$(dirname -- "$0")/.." && pwd -P) || die "cannot find the repository"
printf '%s\n' "$HOME" "$root" "${RUNNER_TEMP-}" >"$tmp/all"
if command -v go >/dev/null; then
	go env GOROOT GOMODCACHE GOCACHE >>"$tmp/all" || die "go env failed"
fi
sed -e '/^\/*$/d' -e '/^\/root$/d' "$tmp/all" >"$tmp/folders" && [ -s "$tmp/folders" ] ||
	die "cannot list the folders of this machine"
usual='(/home|/Users|[A-Za-z]:\\+Users)[/\\]+[A-Za-z0-9._-]+[/\\]|/root/'

# has_path FILE: true if a path of the build machine is in FILE. "/Users/Me/" is
# an address of Jellyfin that ends up next to a slash in programs.
has_path() {
	grep -a -q -F -f "$tmp/folders" "$1"
	case $? in 0) return 0 ;; 1) ;; *) die "grep failed" ;; esac
	grep -a -o -E "$usual" "$1" >"$tmp/paths"
	[ $? -le 1 ] || die "grep failed"
	grep -v -q -x '/Users/Me/' "$tmp/paths"
}

checked=0
# check_published FILE LABEL
check_published() {
	checked=$((checked + 1))
	label=$(printf '%s' "$2" | tr '\001-\037\177' '?')
	printf '%s\n' "$2" >"$tmp/name"
	if has_match "$tmp/name"; then
		label="published file number $checked (name withheld)"
	fi
	prepare "$1" "$tmp/content"
	check_file "$tmp/content" "$label"
	if has_path "$tmp/content"; then
		say "$label: has a path of the machine that built it"
		found=1
	fi
}

# The names in checksums.txt are checked with the file itself.
check_published "$dist/checksums.txt" checksums.txt
sed 's/^[0-9a-f]* [ *]//' "$dist/checksums.txt" >"$tmp/published" || die "cannot read checksums.txt"
while IFS= read -r name; do
	case $name in '' | */*) die "checksums.txt is malformed" ;; esac
	[ -f "$dist/$name" ] || die "$name is missing"
	check_published "$dist/$name" "$name"

	rm -rf "$tmp/files"
	mkdir "$tmp/files" || die "cannot create a folder"
	case $name in
	*.tar.gz)
		# The listing has the owner of each file too.
		tar -tvzf "$dist/$name" >"$tmp/listing" && tar -xzf "$dist/$name" -C "$tmp/files" || die "cannot open $name"
		;;
	*.zip)
		unzip -v "$dist/$name" >"$tmp/zip" && sed 1d "$tmp/zip" >"$tmp/listing" &&
			unzip -q "$dist/$name" -d "$tmp/files" || die "cannot open $name"
		;;
	*.json) continue ;;
	*) die "$name is of a kind that this script cannot check" ;;
	esac
	check_published "$tmp/listing" "$name, list of files"
	find "$tmp/files" -type f >"$tmp/inside" || die "cannot list the files in $name"
	[ -s "$tmp/inside" ] || die "$name is empty"
	while IFS= read -r file; do
		check_published "$file" "$name, ${file#"$tmp/files/"}"
	done <"$tmp/inside"
done <"$tmp/published"

if [ "$found" != 0 ]; then
	say "the release has problems, see above"
	exit 1
fi
say "checked $checked files and lists for $scope, nothing found"
