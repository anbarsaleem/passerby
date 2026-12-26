# Shared by the git hooks and scripts/check-history.sh. Source it, do not run it.
#
# It looks for private strings (host names, addresses, real names) that must
# never reach a public repository. The strings live in a file outside the
# repository. Nothing here may print a private string or a line containing one:
# output goes to terminals, logs and chat, which are also places to leak from.
# shellcheck shell=sh

# Byte semantics: arbitrary binary data must not upset grep, sed or tr.
# The consequence is that only ASCII letters match case-insensitively.
LC_ALL=C
export LC_ALL

found=0
have_list=0
tab=$(printf '\t')

say() { printf 'leak check: %s\n' "$*" >&2; }

# Exit 2 means "could not check", which must block just as a hit does.
die() {
	say "$*"
	exit 2
}

setup() {
	tmp=$(mktemp -d) || die "cannot create a temporary directory"
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM

	list=${JELLYTTL_PRIVATE_STRINGS:-${XDG_CONFIG_HOME:-$HOME/.config}/jellyttl-dev/private-strings}
	list_dir=$(dirname -- "$list")
	if [ -d "$list_dir" ] && [ ! -x "$list_dir" ]; then
		# The list may well exist in there, so do not mistake this for "missing".
		die "cannot look inside the directory of the private string list"
	fi
	if [ ! -e "$list" ] && [ ! -L "$list" ]; then
		return 0
	fi
	if [ ! -f "$list" ] || ! cat -- "$list" >/dev/null 2>&1; then
		die "the private string list exists but cannot be read"
	fi
	have_list=1
}

# The list with surrounding whitespace trimmed. Line numbers are preserved.
list_lines() {
	tr -d '\r' <"$list" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//'
}

# has_match FILE: true if any private string is in FILE.
# Patterns go through a pipe so they never show up in a process listing.
has_match() {
	[ "$have_list" = 1 ] || return 1
	list_lines | sed -e '/^#/d' -e '/^$/d' | grep -i -F -q -f - "$1"
	case $? in
	0) return 0 ;;
	1) return 1 ;;
	*) die "grep failed" ;;
	esac
}

# matching_lines FILE: the list line numbers that match, for example "3 7".
matching_lines() {
	list_lines | {
		number=0
		numbers=
		while IFS= read -r pattern || [ -n "$pattern" ]; do
			number=$((number + 1))
			case $pattern in '' | '#'*) continue ;; esac
			if printf '%s\n' "$pattern" | grep -i -F -q -f - "$1"; then
				numbers="$numbers $number"
			fi
		done
		printf '%s' "${numbers# }"
	}
}

# check_file FILE LABEL: report LABEL if FILE has a private string.
check_file() {
	if has_match "$1"; then
		say "$2: matches private string list line(s) $(matching_lines "$1")"
		found=1
	fi
}

# prepare IN OUT: make arbitrary bytes safe for every grep, some of which stop
# at a NUL. The second copy has the NULs removed, which exposes UTF-16 text.
prepare() {
	tr '\000' '\001' <"$1" >"$tmp/marked" || die "cannot prepare content"
	tr -d '\001' <"$tmp/marked" >"$tmp/joined" || die "cannot prepare content"
	cat "$tmp/marked" "$tmp/joined" >"$2" || die "cannot prepare content"
}

# check_changes RAW PREFIX: check names and added content for a listing made by
# "git diff-index" or "git diff-tree" in raw format with full object names.
# Working from object names avoids passing odd file names back to git.
check_changes() {
	entry=0
	prefix=$2
	while IFS= read -r line; do
		entry=$((entry + 1))
		path=${line#*"$tab"}
		# shellcheck disable=SC2086 # The fields are meant to split.
		set -- ${line%%"$tab"*}
		new_mode=$2 old=$3 new=$4 status=$5
		# Removing a private string or a badly named file must stay possible.
		[ "$status" = D ] && continue

		label="$prefix$path"
		printf '%s\n' "$path" >"$tmp/name"
		if has_match "$tmp/name"; then
			# The name is itself private, so point at it without printing it.
			label="${prefix}changed file number $entry (name withheld)"
			check_file "$tmp/name" "$label, in the file name"
		fi

		# A submodule entry is a commit id with no content here.
		[ "$new_mode" = 160000 ] && continue
		case $new in *[!0]*) ;; *) die "a changed file has no stored content" ;; esac
		case $old in
		*[!0]*) old_type=$(git cat-file -t "$old") || die "cannot read a changed file" ;;
		*) old_type=none ;;
		esac
		if [ "$old_type" = blob ]; then
			git diff --text --unified=0 --no-color --no-ext-diff --no-textconv \
				"$old" "$new" >"$tmp/diff" || die "git diff failed"
			# Mark NULs before grep so that every grep sees whole lines.
			tr '\000' '\001' <"$tmp/diff" >"$tmp/diff.text" || die "cannot prepare content"
			grep '^+' "$tmp/diff.text" >"$tmp/added"
			[ $? -le 1 ] || die "grep failed"
			prepare "$tmp/added" "$tmp/content"
		else
			git cat-file blob "$new" >"$tmp/blob" || die "cannot read a changed file"
			prepare "$tmp/blob" "$tmp/content"
		fi
		check_file "$tmp/content" "$label"
	done <"$1"
}
