#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The GitHub release's body, and the tag its generated notes start from
# (docs/release.md):
#
#   hack/release-body.sh body VERSION REGISTRY NOTES [WHATS_NEW]
#       prints the body: the what's new file WHATS_NEW without its front
#       matter (docs/whats-new/README.md), then the version's CHANGELOG
#       section NOTES (hack/release-notes.sh), the artifacts and how to
#       verify them. GitHub's generated notes come after it: gh release
#       create --generate-notes appends them to the body it is given.
#       Fails, printing no body, when it is over max_body characters.
#   hack/release-body.sh previous-final VERSION
#       reads tags (v<SemVer>) on stdin and prints the newest final tag
#       before VERSION's final version: v0.5.0 for 0.6.0 and 0.6.0-rc.1.
#       Fails when there is none.
#   hack/release-body.sh identity VERSION
#       prints the exact certificate identity of VERSION's signatures:
#       this repository's release workflow at the tag vVERSION. The
#       release workflow verifies every signature against it, and the
#       body shows it.
#   hack/release-body.sh identity-regexp
#       prints the regular expression that accepts the identity of any
#       release tag (and of nothing else), for a verification that does
#       not name the version.
set -euo pipefail

images=(operator mcp-report-slack demo-app mcp-corpus mcp-map mcp-front mcp-history mcp-code mcp-releases)
charts=(takecare-crds takecare takecare-cluster)
workflow=https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml
# The longest body accepted, in characters. GitHub refuses a body over
# 65,536 characters in an issue, a pull request or a comment; it does not
# document the limit of a Discussion, which a final release opens with this
# same body. The notes GitHub generates come on top of these characters:
# about 8,300 for 0.10.0, which 57,000 leaves under 65,536.
max_body=57000

identity() {
  local version="$1"
  if ! [[ "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$ ]]; then
    echo "release-body: ${version} is not a version (<SemVer>, without its v)" >&2
    return 1
  fi
  echo "${workflow}@refs/tags/v${version}"
}

identity_regexp() {
  # The workflow's URL with its dots escaped, then a version-shaped tag up
  # to the end: no other workflow, branch or suffix matches.
  echo "^${workflow//./\\.}@refs/tags/v[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.-]+)?\$"
}

body() {
  local version="$1" registry="$2" notes="$3" whats_new="${4:-}" image chart end
  if [[ ! -s "$notes" ]]; then
    echo "release-body: ${notes} is empty: no CHANGELOG section" >&2
    return 1
  fi
  if [[ -n "$whats_new" ]]; then
    if [[ "$(sed -n 1p "$whats_new")" != --- ]] ||
      ! end="$(awk 'NR > 1 && $0 == "---" { print NR; f = 1; exit } END { exit !f }' "$whats_new")"; then
      echo "release-body: ${whats_new} has no front matter (docs/whats-new/README.md)" >&2
      return 1
    fi
    # Without the blank lines after the front matter.
    tail -n +"$((end + 1))" "$whats_new" | awk 'started || NF { started = 1; print }'
    printf '\n'
  fi
  printf '## Changelog\n\n'
  cat "$notes"
  printf '\n## Artifacts\n\nImages (linux/amd64, linux/arm64):\n\n'
  for image in "${images[@]}"; do
    printf -- "- \`%s/takecare-agents-%s:%s\`\n" "$registry" "$image" "$version"
  done
  printf '\nCharts:\n\n'
  for chart in "${charts[@]}"; do
    printf -- "- \`oci://%s/charts/%s --version %s\`\n" "$registry" "$chart" "$version"
  done
  printf '\nThe takecare command (linux, darwin, windows; amd64, arm64), attached below with takecare-%s-checksums.txt and one SBOM per binary, or:\n\n' "$version"
  # A final release's formula reaches the tap (release workflow, job
  # publish the Homebrew formula) once that job is approved and has run,
  # after this page exists; a release candidate's never does.
  if [[ "$version" != *-* ]]; then
    printf -- "- on macOS, \`brew install agaetis-it/tap/takecare\`, once the Agaetis tap is updated to this release (its formula job runs after the release page, on approval)\n"
  fi
  printf -- "- \`go install github.com/agaetis-it/takecare-agents/cmd/takecare@v%s\`\n" "$version"
  printf '\nSBOMs (SPDX 2.3 JSON, one per image and architecture, and one per takecare binary), attached below.\n'
  # The verification commands, for the checksums file (then the archives
  # against it) and for an image or a chart.
  local id issuer=https://token.actions.githubusercontent.com
  id="$(identity "$version")"
  cat <<EOF

## Verify

The images, the charts and \`takecare-${version}-checksums.txt\` are signed keyless with cosign by this repository's release workflow; the checksums file's signature is the attached \`takecare-${version}-checksums.txt.sigstore.json\`. Verify with cosign v3 (or v2.6+ with \`--new-bundle-format\`), against the exact identity of this version: the release workflow at the tag \`v${version}\`. Check the checksums file, then the archives against it:

\`\`\`sh
cosign verify-blob --bundle takecare-${version}-checksums.txt.sigstore.json \\
  --certificate-identity '${id}' \\
  --certificate-oidc-issuer ${issuer} \\
  takecare-${version}-checksums.txt
sha256sum -c --ignore-missing takecare-${version}-checksums.txt
\`\`\`

An image or a chart, by tag or digest:

\`\`\`sh
cosign verify --certificate-identity '${id}' \\
  --certificate-oidc-issuer ${issuer} ${registry}/takecare-agents-operator:${version}
cosign verify --certificate-identity '${id}' \\
  --certificate-oidc-issuer ${issuer} ${registry}/charts/takecare:${version}
\`\`\`
EOF
}

# bounded_body prints the body, or fails with its size when it is too long.
bounded_body() {
  local text size
  text="$(set -e; body "$@")" || return 1
  # Characters in any locale: the bytes that do not continue a UTF-8 one.
  size="$(printf '%s\n' "$text" | LC_ALL=C tr -d '\200-\277' | wc -c | tr -d ' ')"
  if ((size > max_body)); then
    echo "release-body: the body is ${size} characters, over the limit of ${max_body}: shorten the version's CHANGELOG section (docs/release.md step 2)" >&2
    return 1
  fi
  printf '%s\n' "$text"
}

previous_final() {
  local final="${1%%-*}" prev
  prev="$(grep -E '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' |
    { cat; echo "v${final}"; } | sort -uV | awk -v cur="v${final}" '$0 == cur { print last; exit } { last = $0 }')"
  if [[ -z "$prev" ]]; then
    echo "release-body: no final tag before ${final}: no start for the generated notes" >&2
    return 1
  fi
  echo "$prev"
}

case "${1:-}" in
  body)
    bounded_body "${2:?usage: $0 body VERSION REGISTRY NOTES [WHATS_NEW]}" "${3:?registry}" "${4:?notes}" "${5:-}"
    ;;
  previous-final)
    previous_final "${2:?usage: $0 previous-final VERSION <tags}"
    ;;
  identity)
    identity "${2:?usage: $0 identity VERSION}"
    ;;
  identity-regexp)
    identity_regexp
    ;;
  *)
    echo "usage: $0 body VERSION REGISTRY NOTES [WHATS_NEW] | previous-final VERSION <tags | identity VERSION | identity-regexp" >&2
    exit 2
    ;;
esac
