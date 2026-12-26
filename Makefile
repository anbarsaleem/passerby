# The race detector and the linter are memory hungry. Override on a big machine.
JOBS ?= 2

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null)
# The commit date, not the build date, so that builds can be reproduced.
DATE    ?= $(shell TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd 2>/dev/null)

LDFLAGS = -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: build test lint vuln licenses check history commands-doc check-commands-doc release-tools snapshot check-dist

# -trimpath and CGO_ENABLED=0 keep paths of the build machine out of the binary.
build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o passerby ./cmd/passerby

test:
	go test -race -p $(JOBS) ./...

lint:
	golangci-lint run --concurrency $(JOBS)

vuln:
	govulncheck ./...

# go-licenses recognises the standard library by GOROOT, which it gets wrong when
# go.mod selects another toolchain than the installed one.
licenses:
	GOROOT="$$(go env GOROOT)" go-licenses check --include_tests --ignore github.com/anbarsaleem/passerby \
		--allowed_licenses=MIT,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0 ./...

check: lint test vuln licenses

# Needs a private string list, see CONTRIBUTING.md. RANGE limits which commits are
# checked, for example: make history RANGE=origin/main..HEAD
# Only a RANGE given on the command line counts, so that one left in the
# environment cannot quietly narrow the check.
history:
	scripts/check-history.sh $(if $(filter command line,$(origin RANGE)),'$(RANGE)')

commands-doc: build
	scripts/commands-doc.sh ./passerby >docs/commands.md

check-commands-doc: build
	@scripts/commands-doc.sh ./passerby | diff docs/commands.md - || { echo "run: make commands-doc" >&2; exit 1; }

release-tools:
	go install github.com/goreleaser/goreleaser/v2@v2.20.7
	go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0

# Builds the files of a release into dist/ and publishes nothing.
snapshot:
	goreleaser check
	goreleaser release --snapshot --clean

# Looks for local paths and private strings in dist/. Needs a private string list,
# see CONTRIBUTING.md.
check-dist:
	scripts/check-dist.sh dist
