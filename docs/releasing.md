# Making a release

For maintainers. The [release workflow](../.github/workflows/release.yml) does the work when a version tag arrives. It runs
only in the public repository, builds everything there and publishes without any stored password.

## Once, in the repository's settings

- Under "Security", turn on private vulnerability reporting. The links in `SECURITY.md`, `CODE_OF_CONDUCT.md` and the issue
  forms need it.
- Protect tags that match `v*` with a ruleset, so that only maintainers can make them and nobody can move them.
- After the first release, make the package `jellyttl` public, and check that it is linked to the repository.

## For each release

1. Check in `CHANGELOG.md` that the version has an entry. The workflow uses it as the text of the release.
2. If commands changed, run `make commands-doc`. In `README.md`, set the version of the container image.
3. Run `make check history`, then try the files on your machine. `check-dist` also looks for your private strings, which CI
   cannot do:

   ```sh
   make release-tools   # once: installs GoReleaser and the tool for the bill of materials
   make snapshot check-dist
   ```

4. Once CI has passed on the main branch, tag the commit in UTC and push the tag:

   ```sh
   TZ=UTC git tag -a v1.0.0 -m "jellyttl 1.0.0"
   git push origin v1.0.0
   ```

   A tag such as `v1.1.0-rc.1` makes a test version. It is not offered as the latest one.

## What comes out

- An archive for each system, with the program, the documentation, the examples and all licences.
- A software bill of materials for each program (`*.sbom.json`, in the CycloneDX format).
- `checksums.txt`, and an attestation by GitHub that this workflow made these files from this commit.
- The image `ghcr.io/anbarsaleem/jellyttl`, built from the `Dockerfile`, with an attestation too.

The archives can be reproduced. With the tag checked out, the same version of Go and the tools from `make release-tools`,
this makes files with the same checksums:

```sh
goreleaser release --clean --skip=publish
```
