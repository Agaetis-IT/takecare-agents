#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/release-body.sh: the body's parts in their order (what's
# new without its front matter, the CHANGELOG section, the artifacts,
# the verification), a body without a what's new, a refusal of empty
# notes and of a what's new without front matter, and the tag the
# generated notes start from.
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
expect "the verification names the version" 1 "$(grep -c '^cosign verify-blob --bundle takecare-0.6.0-checksums.txt.sigstore.json' <<<"$body")"
expect "no front matter left" 0 "$(grep -c '^---$\|^version:\|^date:' <<<"$body" || true)"

body="$(hack/release-body.sh body 0.5.1 ghcr.io/example "$tmp/notes.md")"
expect "without a what's new, the body opens with the changelog" '## Changelog' "$(head -n 1 <<<"$body")"

: >"$tmp/empty.md"
fails "empty notes fail" hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/empty.md" "$tmp/wn.md"
printf '## Highlights\n\n- One.\n' >"$tmp/bare.md"
fails "a what's new without front matter fails" hack/release-body.sh body 0.6.0 ghcr.io/example "$tmp/notes.md" "$tmp/bare.md"

tags=$'v0.1.0-rc.1\nv0.1.0\nv0.2.0-rc.1\nv0.2.0\nv0.3.0\nv0.3.1\nv0.4.0\nv0.5.0\nv0.6.0-rc.1\nv0.10.0-rc.1\nnot-a-tag'
expect "a final starts from the previous final" v0.5.0 "$(hack/release-body.sh previous-final 0.6.0 <<<"$tags")"
expect "a release candidate starts from the previous final" v0.5.0 "$(hack/release-body.sh previous-final 0.6.0-rc.2 <<<"$tags")"
expect "a patch starts from its minor" v0.3.0 "$(hack/release-body.sh previous-final 0.3.1 <<<"$tags")"
expect "versions sort as versions" v0.5.0 "$(hack/release-body.sh previous-final 0.10.0 <<<"$tags")"
expect "the tag itself, once pushed, is not its own start" v0.3.0 "$(hack/release-body.sh previous-final 0.3.1 <<<"$tags"$'\nv0.3.1')"
fails "no final before the first" hack/release-body.sh previous-final 0.1.0 <<<"$tags"
exit "$failed"
