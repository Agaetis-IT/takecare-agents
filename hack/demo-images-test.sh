#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks that `hack/demo.sh up` with DEMO_IMAGES=build stops at the step
# that failed when building or importing the images, instead of going on to
# the install and failing later on an image no node holds. It runs a copy of
# the script in a throwaway repository, with docker, k3d, kubectl and make
# stubbed on the PATH: no image is built and no cluster is touched. Each
# stub logs its call; the run must end on the failed step, with its reason,
# and leave no build stamp behind a failed build.
# Then checks hack/k3d-import.sh, the time limit and the single retry every
# script's image import goes through, with a k3d that hangs or fails.
# The stubs' bodies are single-quoted on purpose: they expand when a stub runs.
# shellcheck disable=SC2016
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
repo="${work}/repo" stubs="${work}/stubs"
mkdir -p "${repo}/hack" "$stubs"
cp "${root}/hack/demo.sh" "${root}/hack/versions.env" "${root}/hack/local-tags.sh" "${root}/hack/k3d-import.sh" "${repo}/hack/"
# The sources demo_tag hashes.
mkdir -p "${repo}/cmd" "${repo}/api" "${repo}/internal"
for f in cmd/main.go api/types.go internal/x.go go.mod go.sum Dockerfile .dockerignore; do
  echo "$f" >"${repo}/${f}"
done
command git -C "$repo" init -q

# stub NAME BODY: a command that logs its arguments, then runs BODY.
stub() {
  printf '#!/usr/bin/env bash\necho "%s $*" >>"$STUB_LOG"\n%s\n' "$1" "$2" >"${stubs}/$1"
  chmod +x "${stubs}/$1"
}
stub kubectl 'exit 0'

failed=0
# check NAME LAST-CALL REASON: runs `demo.sh up`; it must fail, its last
# stubbed call must start with LAST-CALL and its errors must hold REASON.
check() {
  local out rc=0 last
  : >"${work}/calls"
  rm -rf "${repo:?}/bin"
  out="$(cd "$repo" && PATH="${stubs}:${PATH}" STUB_LOG="${work}/calls" DEMO_IMAGES=build DEMO_NO_DOTENV=1 \
    TAKECARE_MODEL_API_KEY=unused hack/demo.sh up 2>&1)" || rc=$?
  last="$(tail -1 "${work}/calls")"
  if [[ "$rc" == 0 ]]; then
    printf 'FAIL  %s: exit 0\n%s\n' "$1" "$out"; failed=1
  elif [[ "$last" != "$2"* ]]; then
    printf 'FAIL  %s: went on after the failed step, last call %q\n%s\n' "$1" "$last" "$out"; failed=1
  elif [[ "$out" != *"$3"* ]]; then
    printf 'FAIL  %s: no %q in\n%s\n' "$1" "$3" "$out"; failed=1
  elif [[ "$2" == "make docker-build"* && -e "${repo}/bin/demo/images" ]]; then
    printf 'FAIL  %s: a failed build left a stamp\n' "$1"; failed=1
  else
    echo "PASS  $1"
  fi
}

# docker: the daemon's memory, no local image, one server node that holds
# no image.
stub docker 'case "$1" in
  info) [[ "$*" == *MemTotal* ]] && echo 8589934592; exit 0 ;;
  ps) echo "k3d-takecare-demo-server-0 server" ;;
  image|exec) exit 1 ;;
esac'
stub k3d 'source hack/versions.env; [[ "$1" == version ]] && echo "k3d version ${K3D_VERSION}"; exit 0'
stub make '[[ "$1" == docker-build ]] && exit 2; exit 0'
check "a failed make docker-build stops the run" "make docker-build" "make docker-build failed"

stub make 'exit 0'
stub k3d 'source hack/versions.env; [[ "$1" == version ]] && echo "k3d version ${K3D_VERSION}"; [[ "$*" == "image import"* ]] && exit 1; exit 0'
check "a failed k3d image import stops the run" "k3d image import" "k3d image import failed"

# k3d-import.sh, alone, on a k3d that plays one word of PLAN per call: ok,
# fail, or hang, which ignores SIGTERM like its child and would succeed after
# HANG_SECONDS, so that an import without a limit ends with the wrong result
# instead of holding the tests.
cat >"${stubs}/k3d" <<'EOF'
#!/usr/bin/env bash
echo "k3d $*" >>"$STUB_LOG"
read -r -a plan <<<"$PLAN"
case "${plan[$(grep -c '' "$STUB_LOG") - 1]:-none}" in
  ok) exit 0 ;;
  hang)
    trap '' TERM
    sleep "$HANG_SECONDS" &
    echo "$$ $!" >>"$STUB_PIDS"
    wait ;;
  *) echo "ERRO no import" >&2; exit 7 ;;
esac
EOF
chmod +x "${stubs}/k3d"
export STUB_LOG="${work}/calls" STUB_PIDS="${work}/pids" HANG_SECONDS=20
import="${root}/hack/k3d-import.sh"

# expect NAME CONDITION...: PASS when the condition holds.
expect() {
  if "${@:2}"; then echo "PASS  $1"; else printf 'FAIL  %s: exit %s, calls:\n%s\nerrors:\n%s\n' "$1" "$rc" "$(cat "$STUB_LOG")" "$(cat "${work}/err")"; failed=1; fi
}
# ended HANGS: HANGS imports hung, and none of their processes is left.
# shellcheck disable=SC2329 # called through expect
ended() {
  local p child
  [[ "$(grep -c '' "$STUB_PIDS")" == "$1" ]] || return 1
  while read -r p child; do
    ! kill -0 "$p" 2>/dev/null || return 1
    ! kill -0 "$child" 2>/dev/null || return 1
  done <"$STUB_PIDS"
}
# import_with PLAN: leaves rc, the calls, the hung processes and the errors.
import_with() {
  rc=0
  : >"$STUB_LOG"
  : >"$STUB_PIDS"
  PLAN="$1" PATH="${stubs}:${PATH}" K3D_IMPORT_TIMEOUT=1 K3D_IMPORT_GRACE=1 \
    "$import" -c demo image:1 2>"${work}/err" || rc=$?
}
call='k3d image import --mode direct -c demo image:1'

import_with "ok"
expect "an import that works runs once, without a word" \
  test "$rc/$(cat "$STUB_LOG")/$(cat "${work}/err")" = "0/${call}/"

import_with "hang ok"
expect "an import that hangs is stopped and runs again" test "$rc/$(cat "$STUB_LOG")" = "0/${call}"$'\n'"${call}"
# Never "after 1 s": the 1 s limit would then not have passed in full.
expect "the hang is told with its attempt, its time and its command" \
  grep -qE "attempt 1 of 2 hung, stopped after [2-9] s \(limit 1 s\): ${call}\$" "${work}/err"
expect "the hung k3d and its child are gone, SIGTERM ignored or not" ended 1

import_with "hang hang ok"
expect "an import that hangs twice stops with exit 124, after two attempts" test "$rc/$(grep -c '' "$STUB_LOG")" = "124/2"
expect "the second hang is told too" grep -q "attempt 2 of 2 hung" "${work}/err"
expect "two hung imports leave no process" ended 2

import_with "fail fail ok"
expect "an import that fails twice stops with its exit code, after two attempts" test "$rc/$(grep -c '' "$STUB_LOG")" = "7/2"
expect "a failure is told with its exit code, k3d's own message kept" \
  test "$(grep -cE 'attempt [12] of 2 failed after [0-9]+ s \(exit 7\): |^ERRO no import$' "${work}/err")" = 4

# Ctrl-C and a cancelled CI job reach the script, not the import's own
# process group: the script must take it down.
: >"$STUB_LOG"
: >"$STUB_PIDS"
PLAN="hang" PATH="${stubs}:${PATH}" K3D_IMPORT_TIMEOUT=15 K3D_IMPORT_GRACE=1 "$import" -c demo image:1 2>"${work}/err" &
pid=$!
for _ in $(seq 100); do [[ -s "$STUB_PIDS" ]] && break; sleep 0.1; done
kill -TERM "$pid"
rc=0
wait "$pid" || rc=$?
expect "a stopped script stops its import, and does not run it again" test "$rc/$(grep -c '' "$STUB_LOG")" = "143/1"
expect "a stopped script leaves no process" ended 1

# Ctrl-C reaches a calling script and k3d-import.sh, and must stop both: the
# caller only stops if k3d-import.sh died of SIGINT itself. perl gives them a
# process group of their own, as a terminal does, and SIGINT's default: a
# background job ignores it, which bash cannot undo, and would test nothing.
cat >"${work}/caller" <<'EOF'
#!/usr/bin/env bash
trap 'echo "exit trap"' EXIT
"$1" -c demo image:1 || echo "went on after exit $?"
echo "next step"
EOF
chmod +x "${work}/caller"
: >"$STUB_LOG"
: >"$STUB_PIDS"
PLAN="hang" PATH="${stubs}:${PATH}" K3D_IMPORT_TIMEOUT=15 K3D_IMPORT_GRACE=1 \
  perl -e 'setpgrp(0, 0); $SIG{INT} = "DEFAULT"; exec @ARGV or die "exec: $!"' "${work}/caller" "$import" >"${work}/out" 2>"${work}/err" &
pid=$!
for _ in $(seq 100); do [[ -s "$STUB_PIDS" ]] && break; sleep 0.1; done
kill -INT -- "-$pid"
rc=0
wait "$pid" 2>/dev/null || rc=$?
rc="${rc}, caller: $(cat "${work}/out")"
expect "Ctrl-C stops the calling script too, its exit trap run" test "$rc/$(grep -c '' "$STUB_LOG")" = "130, caller: exit trap/1"
expect "Ctrl-C leaves no process" ended 1

# No other script calls k3d image import itself, with a flag or an image
# first; "k3d image import failed" is a message. The list of its callers
# must not be empty: a search that found nothing checked nothing.
callers="$(cd "$root" && grep -lE '^[^#]*hack/k3d-import\.sh -c ' hack/*.sh | grep -v -- '-test\.sh$' || true)"
direct="$(cd "$root" && grep -nE '^[^#]*k3d image import ["$-]' hack/*.sh | grep -vE '^hack/(k3d-import|[^:]*-test)\.sh:' || true)"
rc="callers: ${callers:-none}; direct calls: ${direct:-none}"
expect "every script imports its images through hack/k3d-import.sh" test -n "$callers" -a -z "$direct"

exit "$failed"
