#!/bin/sh
# Usage: check-history.sh [REVISION-RANGE]
#
# Checks everything a push could publish for private strings: every commit
# reachable from any ref (added content, file names, message, author, committer)
# and every ref name and tag. Also requires noreply emails and UTC everywhere,
# because the hooks that enforce that can be skipped.
#
# A range such as origin/main..HEAD limits the commits, but not the refs.
#
# Exit status: 0 clean, 1 problem found, 2 could not check.
set -u
. "$(dirname -- "$0")/../.githooks/lib.sh"
setup

# Unlike the hooks, this is only run on purpose, so "nothing checked" must not
# look like "nothing found".
[ "$have_list" = 1 ] || die "no private string list found, nothing was checked"

# Replacement refs would hide the real objects.
GIT_NO_REPLACE_OBJECTS=1
export GIT_NO_REPLACE_OBJECTS

[ $# -le 1 ] || die "expected at most one revision range"

[ "$(git rev-parse --is-shallow-repository)" = false ] ||
	die "this is a shallow clone or not a git repository, fetch the full history first"

if [ $# = 1 ]; then
	scope="the given range"
	[ -n "$1" ] || die "the revision range is empty"
	git rev-list --end-of-options "$1" -- >"$tmp/commits" || die "cannot list the commits in that range"
else
	scope="all refs"
	git rev-list --all >"$tmp/commits" || die "cannot list commits"
fi

# check_header ROLE LABEL: check that identity in the header of $tmp/object.
check_header() {
	sed -n -e '/^$/q' -e "s/^$1 //p" "$tmp/object" >"$tmp/idents"
	while IFS= read -r ident; do
		check_identity "$2: " "$1" "$ident"
	done <"$tmp/idents"
}

total=0
while IFS= read -r commit; do
	total=$((total + 1))
	short=$(printf '%.12s' "$commit")

	# The raw object holds the author, committer, message and any other header.
	git cat-file commit "$commit" >"$tmp/object" || die "cannot read commit $short"
	prepare "$tmp/object" "$tmp/message"
	check_file "$tmp/message" "commit $short: author, committer or message"
	check_header author "commit $short"
	check_header committer "commit $short"

	# -m compares a merge with each parent, so conflict resolutions are covered.
	git diff-tree --root -m -r --raw -z --no-commit-id \
		--no-abbrev --no-renames --no-relative "$commit" >"$tmp/raw" ||
		die "cannot list the changes in commit $short"
	check_changes "$tmp/raw" "commit $short: "
done <"$tmp/commits"

git for-each-ref --format='%(objectname) %(objecttype) %(refname)' >"$tmp/refs" ||
	die "cannot list refs"
number=0
while read -r object type name; do
	number=$((number + 1))
	label="ref $name"
	printf '%s\n' "$name" >"$tmp/name"
	if has_match "$tmp/name"; then
		label="ref number $number (name withheld)"
		check_file "$tmp/name" "$label, in the ref name"
	fi
	# A tag may point at another tag, or at a file outside any commit.
	while [ "$type" = tag ]; do
		git cat-file tag "$object" >"$tmp/object" || die "cannot read a tag"
		prepare "$tmp/object" "$tmp/message"
		check_file "$tmp/message" "$label: tag name, tagger or message"
		check_header tagger "$label"
		type=$(sed -n '2{s/^type //p;q;}' "$tmp/object")
		object=$(sed -n '1{s/^object //p;q;}' "$tmp/object")
	done
	case $type in
	commit) ;;
	blob)
		git cat-file blob "$object" >"$tmp/blob" || die "cannot read a tagged file"
		prepare "$tmp/blob" "$tmp/content"
		check_file "$tmp/content" "$label: tagged file"
		;;
	*) die "$label points at a $type, which this script cannot check" ;;
	esac
done <"$tmp/refs"

if [ "$found" != 0 ]; then
	say "history has problems, see above"
	exit 1
fi
say "checked $total commits from $scope and $number refs, nothing found"
