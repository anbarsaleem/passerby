#!/bin/sh
# Usage: third-party-licenses.sh FILE
#
# Writes the licences of Go and of every module in the released binaries to FILE.
# Their terms ask for that text wherever the program goes. "make licenses" checks
# which licences are allowed.
set -eu
[ $# = 1 ] || { echo "usage: $0 FILE" >&2; exit 2; }
out=$1
cd -- "$(dirname -- "$0")/.."
export LC_ALL=C CGO_ENABLED=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Each system needs a few modules of its own. Keep the list in step with .goreleaser.yaml.
go mod download
for os in linux darwin windows; do
	for arch in amd64 arm64; do
		GOOS=$os GOARCH=$arch go list -deps \
			-f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/passerby >>"$tmp/all"
	done
done
sort -u -o "$tmp/sorted" "$tmp/all"
sed '/^$/d' "$tmp/sorted" >"$tmp/modules"
[ -s "$tmp/modules" ] || { echo "found no modules" >&2; exit 1; }

# add NAME FOLDER: append the licence files in FOLDER.
add() {
	found=
	for file in "$2"/LICEN[CS]E* "$2"/COPYING* "$2"/NOTICE*; do
		[ -f "$file" ] || continue
		found=1
		printf '\n%s\n%s, %s\n%s\n\n' "$line" "$1" "${file##*/}" "$line"
		tr -d '\r' <"$file"
	done >>"$tmp/out"
	[ -n "$found" ] || { echo "$1 has no licence file" >&2; exit 1; }
}

line=================================================================================
echo "passerby contains the software below, under these licences." >"$tmp/out"
goroot=$(go env GOROOT)
add "Go" "$goroot"
while read -r path version dir; do
	add "$path $version" "$dir"
done <"$tmp/modules"
mkdir -p -- "$(dirname -- "$out")"
cp -- "$tmp/out" "$out"
