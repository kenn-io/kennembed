---
name: kennembed-release
description: Publish standalone Kennembed native bundles and hand off verified installer pins to Kit.
---

# Release Kennembed

1. Confirm the requested version and reviewed main commit. Check standalone tags and the last Kit bundle tag. Pick a higher unoccupied version to avoid collisions in the shared installer cache.
2. Check that the candidate passed the native bundle matrix and dashboard build. Verify the Go vanity URL resolves the module before publishing. Review any release notes under `release-notes/vX.Y.Z.md`.
3. When authorized, tag the exact commit with an annotated `vX.Y.Z` tag and push that tag alone. The release workflow builds and publishes the archives.
4. Check the published release for five archives, `SHA256SUMS` and `bundles.go`. Verify archive sizes and hashes against both the manifest and generated pins.
5. Hand the verified release to Kit’s `kit-release` skill for adoption. The server release and the installer update are separate changes.
