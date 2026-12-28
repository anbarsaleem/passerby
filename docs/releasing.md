# Making a release

For maintainers. The [release workflow](../.github/workflows/release.yml) does the work when a version tag arrives. It runs
only in the public repository, builds everything there and publishes without any stored password.

## Once, in the repository's settings

- Under "Security", turn on private vulnerability reporting. The links in `SECURITY.md`, `CODE_OF_CONDUCT.md` and the issue
  forms need it.
- Under "Rules", add a ruleset for tags that match `v*`: only maintainers may create them, and nobody may move or delete
  them. This is the real lock, as a tag brings its own version of the workflow, which could leave out every check below.
- Under "Environments", make one with the name `release`. Add yourself as a required reviewer, turn off "Allow
  administrators to bypass", and under "Deployment branches and tags" allow only tags that match `v*`. The jobs that publish
  then wait for you. Do this before the first tag: GitHub makes a missing environment by itself, without any protection.
- After the first release, make the package `passerby` public, and check that it is linked to the repository.

## For each release

1. In `CHANGELOG.md`, turn "Unreleased" into the version, or check that it has an entry. The workflow uses it as the text of the
   release. Look at the versions that `README.md` and `examples/` name, too.
2. If commands changed, run `make commands-doc`. In `README.md`, set the version of the container image.
3. Run `make check history`, then try the files on your machine. `check-dist` also looks for your private strings, which CI
   cannot do:

   ```sh
   make release-tools   # once: installs GoReleaser and the tool for the bill of materials
   make snapshot check-dist
   ```

4. Once CI has passed on the main branch, tag that commit in UTC. A tag has a name, an address and a text of its own, and
   the hooks do not look at tags. So check again **before** you push it, together with the files as they will be:

   ```sh
   TZ=UTC git tag -a v1.0.0 -m "Version 1.0.0"
   goreleaser release --clean --skip=publish
   make check-dist history && git push origin v1.0.0
   ```

   If the check finds something, delete the tag with `git tag -d v1.0.0` and make it again.

   A tag such as `v1.1.0-rc.1` makes a test version. It is not offered as the latest one.
5. The workflow tests, builds, and then waits for you. Look at the files that it built, with your private strings and in a
   new folder:

   ```sh
   gh run list --workflow release.yml --limit 1     # shows the ID of the run
   built=$(mktemp -d)                               # not in the repository, which must stay clean
   gh run download ID_OF_THE_RUN --name files --dir "$built"
   (cd "$built" && sha256sum --check checksums.txt)
   diff dist/checksums.txt "$built/checksums.txt"   # the same as what you built in step 4
   scripts/check-dist.sh "$built"
   ```

6. On the page of the run, make sure that it is for the tagged commit, that this commit is on the main branch, and that all
   jobs of the workflow are there. Then approve the job for the image, and after it the one for the release. If something is
   wrong, reject it and delete the run: there is no release yet, but anyone with a GitHub account can download the files of
   a run. If you had already approved the image, it is public, also as `latest`: delete that version on the page of the
   package, and give `latest` back to the one before.

## What comes out

- An archive for each system, with the program, the documentation, the examples and all licences.
- A software bill of materials for each program (`*.sbom.json`, in the CycloneDX format).
- `checksums.txt`, and an attestation by GitHub that this workflow made these files from this commit.
- The image `ghcr.io/anbarsaleem/passerby`, built from the `Dockerfile`, with an attestation too.

The files can be reproduced: the tagged commit, the same version of Go and the tools from `make release-tools` give the same
checksums, as in step 4.

## Renewing BuildKit

BuildKit builds the image. `release.yml` names its version and digest, which Dependabot does not see. Before a release, look
for a [newer version](https://github.com/moby/buildkit/releases), get its digest, and put both into `driver-opts`:

```sh
docker buildx imagetools inspect moby/buildkit:v0.35.2 --format '{{.Manifest.Digest}}'
```
