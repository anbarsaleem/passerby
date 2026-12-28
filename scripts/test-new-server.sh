#!/bin/sh
# Usage: test-new-server.sh IMAGE
#
# Follows "A new server" in examples/README.md with an image of passerby, without
# and with the guard, and checks that everything works. Needs Docker, curl, openssl
# and sudo, and port 8096. Removes what it made.
set -eu
[ $# = 1 ] || { echo "usage: $0 IMAGE" >&2; exit 2; }
image=$1
example=$(cd -- "$(dirname -- "$0")/../examples/new-server" && pwd)
work=$(mktemp -d)
base=http://127.0.0.1:8096
device='Authorization: MediaBrowser Client="test", Device="test", DeviceId="test", Version="1"'

compose() { docker compose --project-name passerby-example --project-directory "$work" $files "$@"; }
passerby() { compose exec -T passerby /passerby "$@"; }
status() { curl --silent --max-time 10 --output /dev/null --write-out '%{http_code}' "$@" || true; }
fail() {
	echo "FAILED: $*" >&2
	compose logs --tail 40 >&2 || true
	exit 1
}
clean() {
	compose down --volumes --timeout 5 >/dev/null 2>&1 || true
	sudo rm -rf -- "${work:?}"
}
expect() { # WHAT WANTED GOT
	[ "$2" = "$3" ] || fail "$1: $3 instead of $2"
	echo "ok: $1"
}
# ready also makes sure that nobody could use the setup wizard meanwhile, if
# everyone has to go through the guard, which opens a little later.
ready() {
	n=0
	until passerby healthcheck >/dev/null 2>&1 && [ "$(status "$base/Startup/User")" = 401 ]; do
		if [ "$guarded" = yes ]; then
			case $(status "$base/Startup/User") in
			000 | 401) ;;
			*) fail "the setup wizard can be reached through the guard" ;;
			esac
		fi
		n=$((n + 1))
		[ $n -lt 120 ] || fail "passerby is not ready"
		sleep 1
	done
	echo "ok: passerby is ready, and the setup wizard is closed"
}
sign_in() {
	sudo cat "$work/secrets/jellyfin-admin-password" | tr -d '\n' |
		sed 's/.*/{"Username":"admin","Pw":"&"}/' |
		status --header "$device" --header 'Content-Type: application/json' --data @- "$base/Users/AuthenticateByName"
}

cp "$example"/compose*.yaml "$work/"
printf 'services:\n  passerby:\n    image: %s\n    pull_policy: never\n' "$image" >"$work/image.yaml"
cd "$work"
files=
trap clean EXIT
sudo install -d -m 0711 secrets
sudo install -o 65532 -g 65532 -m 0400 /dev/null secrets/jellyfin-admin-password
openssl rand -hex 24 | sudo tee secrets/jellyfin-admin-password >/dev/null

for guarded in no yes; do
	echo "== guard: $guarded"
	files="--file compose.yaml"
	[ $guarded = no ] || files="$files --file compose.guard.yaml"
	files="$files --file image.yaml"
	compose up --detach --quiet-pull
	ready

	expect "the administrator can sign in" 200 "$(sign_in)"
	passerby create sam --ttl 1h >/dev/null || fail "cannot create a guest"
	passerby list | grep -q sam || fail "the guest is not in the list"
	echo "ok: guests can be made in the container"

	film=$base/Videos/0123456789abcdef0123456789abcdef/stream
	if [ $guarded = yes ]; then
		expect "media need a sign-in" 401 "$(status "$film")"
		[ -z "$(compose port jellyfin 8096 2>/dev/null | grep -v ':0$')" ] || fail "Jellyfin can be reached past the guard"
		echo "ok: Jellyfin's own port is closed"
	fi

	compose up --detach --force-recreate passerby
	ready
	compose logs passerby | grep -q 'connected to the server' || fail "no connection after a restart"
	! compose logs passerby | grep -q 'made an API key' || fail "a second key was made"
	passerby list | grep -q sam || fail "the guest is gone"
	echo "ok: a new container goes on with the saved key"
	compose down --volumes --timeout 5
done
echo "all good"
