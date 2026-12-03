#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/registry-retry.sh with a fake push command (no network, no
# registry) and a fake sleep that records its pauses: a push failing twice
# then succeeding passes on the third attempt, one failing three times stops
# the step after exactly three attempts, a package changed between attempts
# is never sent again, and a bad pause setting runs nothing.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
check() { # NAME CONDITION...
  if "${@:2}"; then echo "PASS  $1"; else echo "FAIL  $1"; failed=1; fi
}

# The fake push: counts its calls in $tmp/calls, fails while the count is at
# most FAIL_TIMES, and with TOUCH set rewrites that file when it fails.
cat >"$tmp/push" <<'EOF'
#!/usr/bin/env bash
n=$(($(cat "$CALLS" 2>/dev/null || echo 0) + 1))
echo "$n" >"$CALLS"
if ((n <= FAIL_TIMES)); then
  [[ -z "${TOUCH:-}" ]] || echo "rebuilt $n" >>"$TOUCH"
  echo "Error: failed to perform \"Tag\" on destination: attempt $n: not found" >&2
  exit 1
fi
echo "Pushed: ghcr.io/example/charts/demo:1.2.3"
echo "Digest: sha256:$(printf 'a%.0s' {1..64})"
EOF
mkdir -p "$tmp/bin"
cat >"$tmp/bin/sleep" <<EOF
#!/bin/sh
echo "\$1" >>"$tmp/slept"
EOF
chmod +x "$tmp/push" "$tmp/bin/sleep"
echo "package" >"$tmp/pkg.tgz"

run() { # FAIL_TIMES ARGS...: runs the script, leaves rc, out, calls, slept
  rm -f "$tmp/calls" "$tmp/slept"
  set +e
  CALLS="$tmp/calls" FAIL_TIMES="$1" PATH="$tmp/bin:$PATH" \
    hack/registry-retry.sh "${@:2}" >"$tmp/out" 2>"$tmp/err"
  rc=$?
  set -e
  out="$(cat "$tmp/out")"
  calls="$(cat "$tmp/calls" 2>/dev/null || echo 0)"
  slept="$(paste -sd' ' "$tmp/slept" 2>/dev/null || true)"
}

run 0 "push demo" "$tmp/push"
check "a first success runs once and does not wait" \
  test "$rc/$calls/$slept" = "0/1/"
check "a first success passes the command's output through" \
  grep -q '^Digest: sha256:a\{64\}$' "$tmp/out"

run 2 --same-file "$tmp/pkg.tgz" "push demo" "$tmp/push"
check "two failures then a success pass on the third attempt" \
  test "$rc/$calls" = "0/3"
check "the pauses are 10 s, then 30 s, by default" test "$slept" = "10 30"
check "each failure is printed with its output" \
  grep -q 'attempt 1/3 failed (exit 1)' "$tmp/err"
check "the second failure is printed too" grep -q 'attempt 2: not found' "$tmp/err"
check "the success's digest reaches stdout, the failures do not" \
  test "$(grep -c '' "$tmp/out")/$(grep -c 'not found' "$tmp/out" || true)" = "2/0"

run 3 "push demo" "$tmp/push"
check "three failures stop the call with exit 1" test "$rc" = 1
check "three failures make exactly three attempts" test "$calls" = 3
check "three failures wait twice, never after the last" test "$slept" = "10 30"
check "three failures end with a loud message" grep -q 'failed 3 times, giving up' "$tmp/err"
check "three failures print nothing on stdout" test -z "$out"

TOUCH="$tmp/pkg.tgz" run 1 --same-file "$tmp/pkg.tgz" "push demo" "$tmp/push"
check "a package changed after a failure is never sent again" \
  test "$rc/$calls" = "1/1"
check "a changed package is named in the error" grep -q 'changed since the first attempt' "$tmp/err"

RETRY_PAUSES="0 0" run 1 "push demo" "$tmp/push"
check "RETRY_PAUSES sets the pauses" test "$rc/$calls/$slept" = "0/2/0"
RETRY_PAUSES="5" run 0 "push demo" "$tmp/push"
check "RETRY_PAUSES with one pause is refused before any call" test "$rc/$calls" = "2/0"
RETRY_PAUSES="5 10 20" run 0 "push demo" "$tmp/push"
check "RETRY_PAUSES with three pauses is refused (three attempts at most)" test "$rc/$calls" = "2/0"
RETRY_PAUSES="5 x" run 0 "push demo" "$tmp/push"
check "RETRY_PAUSES that is not whole seconds is refused" test "$rc/$calls" = "2/0"
run 0 --same-file "$tmp/absent.tgz" "push demo" "$tmp/push"
check "a missing package is refused before any call" test "$rc/$calls" = "1/0"
run 0 "push demo"
check "a call without a command is refused" test "$rc/$calls" = "2/0"

exit "$failed"
