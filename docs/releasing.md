# Releasing

Releases are built by [`.github/workflows/release.yml`](../.github/workflows/release.yml) when a `v*` tag is pushed.

1. On `main`, move the `[Unreleased]` entries of `CHANGELOG.md` under a new `## [X.Y.Z] - YYYY-MM-DD` heading and merge that change.
2. Tag the merge commit and push the tag:

   ```sh
   git switch main && git pull
   git tag -a vX.Y.Z -m "vX.Y.Z"
   git push origin vX.Y.Z
   ```

3. The workflow refuses tags that are not on `main`, runs the tests, then GoReleaser publishes the GitHub Release with:
   - archives for Linux, macOS (amd64, arm64) and Windows (amd64);
   - `checksums.txt`;
   - one SPDX SBOM per archive;
   - a signed build provenance attestation for every archive.

Tags with a pre-release suffix (`v0.2.0-rc.1`) are published as pre-releases.

## Verifying a download

```sh
sha256sum --ignore-missing -c checksums.txt
gh attestation verify mcp-doctor_<version>_<os>_<arch>.tar.gz --repo alestormoody/mcp-doctor
```
