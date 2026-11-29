Added

- The release signs its artifacts keyless with cosign, through the release workflow's GitHub OIDC token, with no key stored: the nine images and the three charts by digest in the registry, and `takecare-x.y.z-checksums.txt`, whose Sigstore bundle `takecare-x.y.z-checksums.txt.sigstore.json` is attached to the release. The workflow verifies every signature before the release page exists, and the README, `docs/release.md` and the release notes give the `cosign verify` and `cosign verify-blob` commands, with the workflow's identity and GitHub's OIDC issuer.
