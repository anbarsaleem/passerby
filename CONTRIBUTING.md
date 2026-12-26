# Contributing

## Set up

You need the Go version named in `go.mod`. Turn on the git hooks once per clone:

```sh
git config core.hooksPath .githooks
```

The checks use these tools:

```sh
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
go install github.com/google/go-licenses/v2@v2.0.1
go install github.com/zricethezav/gitleaks/v8@v8.30.1   # optional, used by the hook
```

## Check your change

`make check` runs the linter, the tests, the vulnerability check and the licence check. CI runs the same checks.
`make build` writes `./jellyttl`.

## Keep private details out

This project deals with home servers, so it is easy to paste a real address into a test or a commit message.

- In code, tests and docs use `jellyfin.example.com`, the documentation ranges `192.0.2.0/24`, `198.51.100.0/24`,
  `203.0.113.0/24` and `2001:db8::/32`, and made-up names.
- You can give the hooks a list of strings that must never be committed: your domain, addresses, host names, real name.
  Put one per line in `~/.config/jellyttl-dev/private-strings`, or point `JELLYTTL_PRIVATE_STRINGS` at a file.
  Save it as UTF-8. Blank lines and lines starting with `#` are ignored. Keep the file outside the repository.

With a list in place, a commit is blocked if a listed string is in added content, a file name, the commit message or your
name, if an email is not a `users.noreply.github.com` address, or if the timezone is not UTC (commit with `TZ=UTC`). The
hooks report the file and the line number in the list, never the string. Without a list these checks are skipped.

`make history` checks every commit, branch and tag against the list, and also that every author, committer and tagger has a
noreply email and UTC time. Run it before pushing, because git skips the hooks in some cases, such as a rebase.

A merge made on the GitHub website may carry the timezone of the person who merged. That is reported, and it matters before
a release, but it need not block every later push: `make history RANGE=origin/main..HEAD` checks only the commits you are
about to push. Branch and tag names, and tags themselves, are always all checked.

The checks match text regardless of ASCII case. They cannot see inside compressed files such as images or archives.

## Code

- Do not copy code from Jellyfin or another GPL project. Facts about its HTTP API are fine.
- Dependencies must be under the MIT, BSD, ISC or Apache-2.0 licence. Prefer the standard library.
- Wrap passwords and tokens in `core.Secret`, and show text from a server only through `core.SanitizeText`.
