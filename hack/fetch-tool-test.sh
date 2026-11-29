#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/fetch-tool.sh on local files (file:// URLs, no network): a
# download is installed only when its sha256 is the pinned one, from an
# archive (helm, syft) or as a bare binary (cosign); a mismatch, a missing
# pin or a missing file installs nothing.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
sum() { shasum -a 256 "$1" | cut -d' ' -f1; }
installs() { # NAME DEST ARGS...: fetch-tool.sh succeeds and DEST is the tool
  if hack/fetch-tool.sh "${@:3}" >/dev/null 2>&1 && [[ -x "$2" ]] && [[ "$("$2")" == "tool ok" ]]; then
    echo "PASS  $1"
  else
    echo "FAIL  $1"; failed=1
  fi
}
refuses() { # NAME DEST ARGS...: fetch-tool.sh fails and DEST does not exist
  if hack/fetch-tool.sh "${@:3}" >/dev/null 2>&1 || [[ -e "$2" ]]; then
    echo "FAIL  $1"; failed=1
  else
    echo "PASS  $1"
  fi
}

mkdir -p "$tmp/src/sub"
printf '#!/bin/sh\necho "tool ok"\n' >"$tmp/src/sub/tool"
chmod +x "$tmp/src/sub/tool"
tar -czf "$tmp/tool.tar.gz" -C "$tmp/src" sub/tool
cp "$tmp/src/sub/tool" "$tmp/tool-bare"
archive="file://$tmp/tool.tar.gz" bare="file://$tmp/tool-bare"
zeros="$(printf '0%.0s' {1..64})"

installs "an archive with its pinned sha256 is installed" "$tmp/bin/a" \
  tool v1 "$archive" "$(sum "$tmp/tool.tar.gz")" sub/tool "$tmp/bin/a"
installs "a bare binary with its pinned sha256 is installed" "$tmp/bin/b" \
  tool v1 "$bare" "$(sum "$tmp/tool-bare")" "" "$tmp/bin/b"
refuses "an archive with another sha256 is refused" "$tmp/bin/c" \
  tool v1 "$archive" "$zeros" sub/tool "$tmp/bin/c"
refuses "a bare binary with another sha256 is refused" "$tmp/bin/d" \
  tool v1 "$bare" "$zeros" "" "$tmp/bin/d"
refuses "a bare binary checked against the archive's sha256 is refused" "$tmp/bin/e" \
  tool v1 "$bare" "$(sum "$tmp/tool.tar.gz")" "" "$tmp/bin/e"
refuses "no pin for the platform is refused" "$tmp/bin/f" \
  tool v1 "$bare" "" "" "$tmp/bin/f"
refuses "a missing download is refused" "$tmp/bin/g" \
  tool v1 "file://$tmp/absent" "$zeros" "" "$tmp/bin/g"

# Every pinned COSIGN_SHA256_* is a full sha256, and the Makefile's
# platforms all have one: an empty pin would fail only on that platform.
# shellcheck disable=SC1091
source hack/versions.env
for key in LINUX_AMD64 LINUX_ARM64 DARWIN_AMD64 DARWIN_ARM64; do
  var="COSIGN_SHA256_${key}"
  if [[ "${!var:-}" =~ ^[0-9a-f]{64}$ ]]; then echo "PASS  ${var} is pinned"; else echo "FAIL  ${var} is pinned"; failed=1; fi
done
if [[ "${COSIGN_VERSION:-}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then echo "PASS  COSIGN_VERSION is pinned"; else echo "FAIL  COSIGN_VERSION is pinned"; failed=1; fi

exit "$failed"
