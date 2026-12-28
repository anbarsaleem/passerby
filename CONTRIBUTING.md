# Contributing

Thank you for helping. For more than a small fix, please open an issue first, so that nobody works for nothing. Problems
with security go to the [private form](SECURITY.md). Everyone here follows the [code of conduct](CODE_OF_CONDUCT.md).

[docs/architecture.md](docs/architecture.md) shows how the code is organised and which rules must not be broken.

## Set up

You need git, make and the Go version named in `go.mod`. Go downloads that version by itself if yours is a little older.
Turn on the git hooks once per clone:

```sh
git config core.hooksPath .githooks
```

The checks use these tools. Go puts them into `~/go/bin`, which must be in your `PATH`:

```sh
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
go install github.com/google/go-licenses/v2@v2.0.1
go install github.com/zricethezav/gitleaks/v8@v8.30.1   # optional, used by the hook
```

## Check your change

`make check` runs the linter, the tests, the vulnerability check and the licence check. CI runs the same checks. The race
detector needs a C compiler. `make build` writes `./passerby`.

- If you change a command or its help text, run `make commands-doc`, which writes `docs/commands.md`.
- If you change a screen on purpose, run `go test ./internal/tui -update` and look at the difference in
  `internal/tui/testdata`.
- If users will notice the change, add a line to `CHANGELOG.md`.
- To try the build of a release: `make release-tools` once, then `make snapshot`. It writes to `dist/` and publishes
  nothing.

### Tests with a real Jellyfin

The tests in `test/integration` set up a **new, empty** Jellyfin, change it a lot and restart it. They refuse a server that
is already set up or that is not on your own computer. CI runs them for each pull request. To run them yourself with Docker
and ffmpeg:

```sh
mkdir -p "media/movies/Test Pattern (2020)" "media/shows/Test Show (2020)/Season 01"
ffmpeg -f lavfi -i testsrc2=size=320x180:rate=24 -f lavfi -i sine=frequency=440 -t 10 \
  -c:v libx264 -pix_fmt yuv420p -c:a aac "media/movies/Test Pattern (2020)/Test Pattern (2020).mp4"
cp media/movies/*/*.mp4 "media/shows/Test Show (2020)/Season 01/Test Show (2020) S01E01.mp4"

docker run -d --name passerby-test --network host -v "$PWD/media:$PWD/media:ro" jellyfin/jellyfin:12.4
docker run -d --name passerby-test-new -p 127.0.0.1:8097:8096 jellyfin/jellyfin:12.4   # for passerby to set up
PASSERBY_TEST_URL=http://127.0.0.1:8096 PASSERBY_TEST_NEW_URL=http://127.0.0.1:8097 PASSERBY_TEST_MEDIA="$PWD/media" \
  go test -tags integration -count 1 -v ./test/integration/...
docker rm -f passerby-test passerby-test-new
```

Run this in the repository and delete `media` afterwards. Start with new containers each time.

`scripts/test-new-server.sh IMAGE` follows the [example for a new server](examples/README.md#a-new-server) with an image that you
have built. It uses port 8096 as well, so stop other servers first.

Some tests of the guard add films and offer the server a TV channel. For that, the server must share your computer's
network (`--network host`, on Linux) and see the media at the same path as you. While the container runs, the new server can
be reached from your network. Without these two, the tests are skipped: `-v` shows which.

## Keep private details out

This project deals with home servers, so it is easy to paste a real address into a test or a commit message.

- In code, tests and docs use `jellyfin.example.com`, the documentation ranges `192.0.2.0/24`, `198.51.100.0/24`,
  `203.0.113.0/24` and `2001:db8::/32`, and made-up names.
- You can give the hooks a list of strings that must never be committed: your domain, addresses, host names, real name. Put
  one per line in `~/.config/passerby-dev/private-strings`, or point `PASSERBY_PRIVATE_STRINGS` at a file. Save it as UTF-8.
  Blank lines and lines starting with `#` are ignored. Keep the file outside the repository.

With a list in place, a commit is blocked if a listed string is in added content, a file name, the commit message or your
name, if an email is not a `users.noreply.github.com` address, or if the timezone is not UTC (commit with `TZ=UTC`). The
hooks report the file and the line number in the list, never the string. Without a list these checks are skipped.

`make history` checks every commit, branch and tag against the list, and also that every author, committer and tagger has a
noreply email and UTC time. Run it before pushing, because git skips the hooks in some cases, such as a rebase.

A merge made on the GitHub website may carry the timezone of the person who merged. That is reported, and it matters before
a release, but it need not block every later push: `make history RANGE=origin/main..HEAD` checks only the commits you are
about to push. Branch and tag names, and tags themselves, are always all checked.

The checks match text regardless of ASCII case. They cannot see inside compressed files such as images or archives.

`make check-dist` does the same for the files that `make snapshot` made, and also looks for paths of your computer.

## Code

- Do not copy code from Jellyfin or another GPL project. Facts about its HTTP API are fine.
- Dependencies must be under the MIT, BSD, ISC or Apache-2.0 licence. Prefer the standard library.
- Wrap passwords and tokens in `core.Secret`, and show text from a server only through `core.SanitizeText`.
- Keep comments short: what the code cannot say by itself, such as a security rule or an oddity of the server.
- New behaviour needs a test. A safety rule needs one that fails when the rule is broken.

## Texts

Plain and short, for someone who runs Jellyfin at home but does not write programs. Say what happens and what to do next. No
em dashes.

## Licence of your contribution

passerby is under the [MIT licence](LICENSE). By sending a change you agree that it is published under the same licence, and
you say that you have the right to do so. There is nothing to sign.
