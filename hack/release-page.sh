#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The GitHub release's page, last job of the release workflow
# (docs/release.md), from the files the build job wrote under bin/ and the
# checksums file's signature the sign job wrote:
#
#   hack/release-page.sh rc|final
#
# with VERSION, TAG, REPO, REGISTRY, WHATS_NEW, NOTES_START,
# SIGNED_CHECKSUMS_SHA256 and GH_TOKEN in the environment. "final" opens
# the release's announcement in Discussions in the same call, "rc" marks it
# prerelease; the mode must agree with the version, so that a release
# candidate never announces. The page is created only once the attached
# files are exactly the ones built and signed: thirteen takecare files
# whose checksums file is the one the sign job signed and whose archives
# and SBOMs match it, three chart packages, eighteen image SBOMs.
set -euo pipefail

mode="${1:-}"
case "$mode" in
  rc) [[ "$VERSION" == *-* ]] || { echo "release-page: ${VERSION} is a final version, not a release candidate" >&2; exit 1; } ;;
  final) [[ "$VERSION" != *-* ]] || { echo "release-page: ${VERSION} is a release candidate, not a final version" >&2; exit 1; } ;;
  *) echo "usage: $0 rc|final" >&2; exit 2 ;;
esac
[[ "$TAG" == "v${VERSION}" ]] || { echo "release-page: tag ${TAG} is not v${VERSION}" >&2; exit 1; }

checksums="bin/dist/takecare-${VERSION}-checksums.txt"
bundle="bin/sigstore/takecare-${VERSION}-checksums.txt.sigstore.json"
test "$(find bin/dist -maxdepth 1 -type f | wc -l)" -eq 13
got="$(sha256sum "$checksums" | cut -d' ' -f1)"
if [[ "$got" != "$SIGNED_CHECKSUMS_SHA256" ]]; then
  echo "release-page: ${checksums} is not the file the sign job signed (sha256 ${got}, signed ${SIGNED_CHECKSUMS_SHA256})" >&2
  exit 1
fi
(cd bin/dist && sha256sum -c --strict "takecare-${VERSION}-checksums.txt")
test -s "$bundle"
for chart in takecare-crds takecare takecare-cluster; do
  test -s "bin/charts/${chart}-${VERSION}.tgz"
done
test "$(find bin/sbom -maxdepth 1 -name '*.spdx.json' | wc -l)" -eq 18

hack/release-notes.sh "$VERSION" >"$RUNNER_TEMP/notes.md"
hack/release-body.sh body "$VERSION" "$REGISTRY" "$RUNNER_TEMP/notes.md" ${WHATS_NEW:+"$WHATS_NEW"} >"$RUNNER_TEMP/release.md"

extra=(--prerelease)
[[ "$mode" == rc ]] || extra=(--discussion-category Announcements)
gh release create "$TAG" "${extra[@]}" --verify-tag --title "TakeCare Agents ${VERSION}" \
  --notes-file "$RUNNER_TEMP/release.md" --generate-notes --notes-start-tag "$NOTES_START" \
  "bin/charts/takecare-crds-${VERSION}.tgz" "bin/charts/takecare-${VERSION}.tgz" \
  "bin/charts/takecare-cluster-${VERSION}.tgz" bin/sbom/*.spdx.json bin/dist/* "$bundle"
if [[ "$mode" == final ]]; then
  url="$(gh api "repos/${REPO}/releases/tags/${TAG}" --jq '.discussion_url // empty')"
  if [[ -z "$url" ]]; then
    echo "the release ${TAG} has no discussion: open its announcement by hand in Announcements (docs/release.md step 5)" >&2
    exit 1
  fi
  echo "announced at ${url}"
fi
