#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/release-body.sh: the body's parts in their order (what's
# new without its front matter, the CHANGELOG section, the artifacts,
# the verification), a body without a what's new, a refusal of empty
# notes, of a what's new without front matter and of a body over the
# limit, and the tag the generated notes start from.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
expect() { # NAME WANT GOT
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s\nwant:\n%s\ngot:\n%s\n' "$1" "$2" "$3"; failed=1; fi
}
fails() { # NAME ARGS...
  local name="$1"
  shift
  if "$@" >/dev/null 2>&1; then echo "FAIL  ${name}: passed"; failed=1; else echo "PASS  ${name}"; fi
}

printf '### Added\n\n- Six.\n' >"$tmp/notes.md"
printf -- '---\nversion: 0.6.0\ndate: 2026-12-10\n---\n\n## Highlights\n\n- One.\n' >"$tmp/wn.md"
body="$(hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/notes.md" "$tmp/wn.md")"

expect "the body opens with the what's new, without its front matter" $'## Highlights\n\n- One.\n\n## Changelog\n\n### Added\n\n- Six.' "$(head -n 9 <<<"$body")"
expect "the parts in their order" $'## Highlights\n## Changelog\n### Added\n## Artifacts\n## Verify' "$(grep -E '^#' <<<"$body")"
# shellcheck disable=SC2016 # backquotes, not expansions
expect "nine images" 9 "$(grep -c '^- `ghcr.io/example/takecare-agents-.*:0.6.0`$' <<<"$body")"
# shellcheck disable=SC2016 # backquotes, not expansions
expect "three charts" 3 "$(grep -c '^- `oci://ghcr.io/example/charts/.* --version 0.6.0`$' <<<"$body")"
expect "the go install line" 1 "$(grep -c 'cmd/takecare@v0.6.0`$' <<<"$body")"
# shellcheck disable=SC2016 # backquotes, not expansions
expect "a final names its Homebrew formula" 1 "$(grep -c '^- on macOS, `brew install agaetis-it/tap/takecare`' <<<"$body")"
# shellcheck disable=SC2016 # backquotes, not expansions
expect "the brew line waits for the tap update" 1 "$(grep -c '^- on macOS, `brew install agaetis-it/tap/takecare`, once the Agaetis tap is updated to this release' <<<"$body")"
expect "the verification names the version" 1 "$(grep -c '^cosign verify-blob --bundle takecare-0.6.0-checksums.txt.sigstore.json' <<<"$body")"
id=https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v0.6.0
expect "every verification names the exact identity of the version" 3 "$(grep -cF -- "--certificate-identity '${id}' " <<<"$body")"
expect "no regexp in the body" 0 "$(grep -c 'identity-regexp' <<<"$body" || true)"
expect "no front matter left" 0 "$(grep -c '^---$\|^version:\|^date:' <<<"$body" || true)"

rc_body="$(hack/release-body.sh body 0.6.0-rc.1 ghcr.io/example "$tmp/notes.md" "$tmp/wn.md")"
expect "a release candidate names no formula" 0 "$(grep -c 'brew install' <<<"$rc_body" || true)"
expect "a release candidate keeps its go install line" 1 "$(grep -c 'cmd/takecare@v0.6.0-rc.1`$' <<<"$rc_body")"

body="$(hack/release-body.sh body 0.5.1 ghcr.io/example "$tmp/notes.md")"
expect "without a what's new, the body opens with the changelog" '## Changelog' "$(head -n 1 <<<"$body")"

: >"$tmp/empty.md"
fails "empty notes fail" hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/empty.md" "$tmp/wn.md"
printf '## Highlights\n\n- One.\n' >"$tmp/bare.md"
fails "a what's new without front matter fails" hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/notes.md" "$tmp/bare.md"

# The limit, at the character: NOTES padded with a two-byte letter, so that
# a count of bytes would refuse the body that just fits.
limit="$(sed -n 's/^max_body=//p' hack/release-body.sh)"
chars() { LC_ALL=C tr -d '\200-\277' <"$1" | wc -c | tr -d ' '; }
pad() { # COUNT
  cat "$tmp/notes.md"
  awk -v n="$1" 'BEGIN { for (i = 0; i < n; i++) printf "é"; print "" }'
}
pad 0 >"$tmp/long.md"
hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/long.md" >"$tmp/out.md"
room=$((limit - $(chars "$tmp/out.md")))
pad "$room" >"$tmp/long.md"
rc=0
hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/long.md" >"$tmp/out.md" 2>"$tmp/err" || rc=$?
expect "a body at the limit passes" "0 ${limit}" "${rc} $(chars "$tmp/out.md")"
pad "$((room + 1))" >"$tmp/long.md"
rc=0
hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/long.md" >"$tmp/out.md" 2>"$tmp/err" || rc=$?
expect "a body one character over the limit fails and prints nothing" "1 0" "${rc} $(chars "$tmp/out.md")"
expect "the refusal gives the size and the limit" 1 "$(grep -c "is $((limit + 1)) characters, over the limit of ${limit}:" "$tmp/err")"

expect "the identity of a final" "$id" "$(hack/release-body.sh identity 0.6.0)"
expect "the identity of a release candidate" "${id}-rc.1" "$(hack/release-body.sh identity 0.6.0-rc.1)"
fails "a version with its v is refused" hack/release-body.sh identity v0.6.0
fails "a ref that is not a version is refused" hack/release-body.sh identity 0.6.0/x
re="$(hack/release-body.sh identity-regexp)"
for good in "$id" "${id}-rc.1" "$(hack/release-body.sh identity 10.20.30)"; do
  expect "the regexp accepts ${good##*@}" 1 "$(grep -cE "$re" <<<"$good")"
done
for bad in "${id%@*}@refs/heads/main" "${id}/x" "${id%.0}" "${id/release.yaml/releaseXyaml}" "${id/github.com/githubXcom}" \
  "https://github.com/Agaetis-IT/takecare-agents/xgithub/workflows/release.yaml@refs/tags/v0.6.0" "${id/takecare-agents\//takecare-agents-fork/}" "x${id}"; do
  expect "the regexp refuses ${bad}" 0 "$(grep -cE "$re" <<<"$bad" || true)"
done

tags=$'v0.1.0-rc.1\nv0.1.0\nv0.2.0-rc.1\nv0.2.0\nv0.3.0\nv0.3.1\nv0.4.0\nv0.5.0\nv0.6.0-rc.1\nv0.10.0-rc.1\nnot-a-tag'
expect "a final starts from the previous final" v0.5.0 "$(hack/release-body.sh previous-final 0.6.0 <<<"$tags")"
expect "a release candidate starts from the previous final" v0.5.0 "$(hack/release-body.sh previous-final 0.6.0-rc.2 <<<"$tags")"
expect "a patch starts from its minor" v0.3.0 "$(hack/release-body.sh previous-final 0.3.1 <<<"$tags")"
expect "versions sort as versions" v0.5.0 "$(hack/release-body.sh previous-final 0.10.0 <<<"$tags")"
expect "the tag itself, once pushed, is not its own start" v0.3.0 "$(hack/release-body.sh previous-final 0.3.1 <<<"$tags"$'\nv0.3.1')"
fails "no final before the first" hack/release-body.sh previous-final 0.1.0 <<<"$tags"
exit "$failed"
