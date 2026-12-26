#!/bin/sh
# Checks everything a push could publish for private strings: every commit
# reachable from any ref (added content, file names, message, author, committer)
# and every ref name and tag.
#
# Exit status: 0 clean, 1 private string found, 2 could not check.
set -u
. "$(dirname -- "$0")/../.githooks/lib.sh"
setup

# Unlike the hooks, this is only run on purpose, so "nothing checked" must not
# look like "nothing found".
[ "$have_list" = 1 ] || die "no private string list found, nothing was checked"

# Replacement refs would hide the real objects.
GIT_NO_REPLACE_OBJECTS=1
export GIT_NO_REPLACE_OBJECTS

[ "$(git rev-parse --is-shallow-repository)" = false ] ||
	die "this is a shallow clone or not a git repository, fetch the full history first"

git rev-list --all >"$tmp/commits" || die "cannot list commits"
total=0
while IFS= read -r commit; do
	total=$((total + 1))
	short=$(printf '%.12s' "$commit")

	# The raw object holds the author, committer, message and any other header.
	git cat-file commit "$commit" >"$tmp/object" || die "cannot read commit $short"
	prepare "$tmp/object" "$tmp/message"
	check_file "$tmp/message" "commit $short: author, committer or message"

	# -m compares a merge with each parent, so conflict resolutions are covered.
	git -c core.quotePath=false diff-tree --root -m -r --raw --no-commit-id \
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
	say "private strings found in history"
	exit 1
fi
say "checked $total commits and $number refs, nothing found"
