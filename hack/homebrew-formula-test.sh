#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/homebrew-formula.sh: the formula written from a checksums
# file against its golden (hack/testdata/homebrew-formula/takecare.rb,
# rewritten with UPDATE=1 and reviewed like code), each archive's SHA-256
# taken from its own line, and the refusals: a release candidate, a
# version with its v, a missing file, and a checksums file with a missing,
# repeated or malformed archive line.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
data=hack/testdata/homebrew-formula
failed=0
expect() { # NAME WANT GOT
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s\nwant:\n%s\ngot:\n%s\n' "$1" "$2" "$3"; failed=1; fi
}
fails() { # NAME ARGS...
  local name="$1"
  shift
  if "$@" >/dev/null 2>&1; then echo "FAIL  ${name}: passed"; failed=1; else echo "PASS  ${name}"; fi
}

hack/homebrew-formula.sh 1.2.3 "$data/checksums.txt" >"$tmp/takecare.rb"
if [[ "${UPDATE:-}" == 1 ]]; then
  cp "$tmp/takecare.rb" "$data/takecare.rb"
  echo "UPDATE ${data}/takecare.rb"
fi
if diff -u "$data/takecare.rb" "$tmp/takecare.rb"; then echo "PASS  the formula matches its golden"; else echo "FAIL  the formula differs from its golden"; failed=1; fi

# Each archive's url is followed by the sha256 of its own line.
for platform in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do
  name="takecare-1.2.3-${platform}.tar.gz"
  want="$(awk -v n="$name" '$2 == n { print $1 }' "$data/checksums.txt")"
  got="$(grep -A1 -F "/v1.2.3/${name}\"" "$tmp/takecare.rb" | sed -nE 's/^ *sha256 "([0-9a-f]{64})"$/\1/p')"
  expect "the sha256 of ${platform}" "$want" "$got"
done
expect "four archives, no windows one" 4 "$(grep -c '^ *url "' "$tmp/takecare.rb")"
expect "no SBOM or zip in the formula" 0 "$(grep -cE 'spdx|\.zip' "$tmp/takecare.rb" || true)"
expect "the test reads the version" 1 "$(grep -cF 'assert_match "takecare v#{version}", shell_output("#{bin}/takecare version")' "$tmp/takecare.rb")"

fails "a release candidate is refused" hack/homebrew-formula.sh 1.2.3-rc.1 "$data/checksums.txt"
fails "a version with its v is refused" hack/homebrew-formula.sh v1.2.3 "$data/checksums.txt"
fails "a missing checksums file is refused" hack/homebrew-formula.sh 1.2.3 "$tmp/none.txt"
fails "another version's checksums are refused" hack/homebrew-formula.sh 1.2.4 "$data/checksums.txt"
grep -v 'darwin-arm64\.tar\.gz' "$data/checksums.txt" >"$tmp/missing.txt"
fails "a missing archive line is refused" hack/homebrew-formula.sh 1.2.3 "$tmp/missing.txt"
{ cat "$data/checksums.txt"; grep 'linux-amd64\.tar\.gz' "$data/checksums.txt"; } >"$tmp/repeated.txt"
fails "a repeated archive line is refused" hack/homebrew-formula.sh 1.2.3 "$tmp/repeated.txt"
sed -E '/linux-arm64\.tar\.gz/ s/^[0-9a-f]{2}/ZZ/' "$data/checksums.txt" >"$tmp/malformed.txt"
fails "a malformed sha256 is refused" hack/homebrew-formula.sh 1.2.3 "$tmp/malformed.txt"
sed -E '/darwin-amd64\.tar\.gz/ s/^([0-9a-f]{64})  /\1 /' "$data/checksums.txt" >"$tmp/onespace.txt"
fails "a line not in sha256sum's form is refused" hack/homebrew-formula.sh 1.2.3 "$tmp/onespace.txt"

exit "$failed"
