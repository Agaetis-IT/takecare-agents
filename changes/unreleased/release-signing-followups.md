Changed

- The README, `docs/release.md` and the release notes say which cosign verifies the release's signatures: cosign v3 (or v2.6+ with `--new-bundle-format`). A failed chart push in the release workflow now prints Helm's error instead of hiding it.
