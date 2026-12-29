#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/check-count.sh: on one copy of the repository with a fault in
# each phase (a check added, one removed, a row added to the table, a phase
# that stops half way), and on small trees for what the real scripts do not
# do (a real kubectl or docker in PATH, a phase that counts nothing, hangs,
# or is not in the final case). The unchanged scripts are make lint's.
# shellcheck disable=SC2016,SC2329 # the small trees' text; functions called through check
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
check() { # NAME CONDITION...
  if "${@:2}"; then echo "PASS  $1"; else echo "FAIL  $1"; failed=1; fi
}
says() { grep -qF -- "$2" "$tmp/$1.out"; } # RUN TEXT
rc_is() { [[ "$(cat "$tmp/$1.rc")" == "$2" ]]; } # RUN EXIT
count() { # RUN [ENV...]: counts the tree $tmp/RUN
  local rc=0
  env "${@:2}" hack/check-count.sh "$tmp/$1" >"$tmp/$1.out" 2>&1 || rc=$?
  echo "$rc" >"$tmp/$1.rc"
}

# The real scripts, with their faults.
mkdir "$tmp/real"
git ls-files -z -co --exclude-standard | perl -0 -ne 'chomp; print "$_\0" if -e || -l' | tar --null -T - -cf - | tar -xf - -C "$tmp/real"
git -C "$tmp/real" init -q
smoke="$tmp/real/hack/chart-smoke.sh" table=internal/mcp/testdata/rules-args.json
perl -0 -pi -e 's/(\nurl_connector\(\) \{\n  checks=0 failed=0\n)/$1  check "one more" true\n/;
  s/\n  check ("a client certificate with another name is 403")/\n  : $1/;
  s/\n  rope_open_gateway\n/\n  exit 1\n  rope_open_gateway\n/' "$smoke"
perl -pi -e 's/^  check ("published to the on-call destination")/  : $1/' "$tmp/real/hack/e2e.sh"
jq '. + [.[0]]' "$table" >"$tmp/real/$table"
declared() { grep -oE "\b$2=[0-9]+" "$1" | head -1 | cut -d= -f2; } # FILE VARIABLE
count real &

# mini NAME BODY [CASE]: a small tree whose smoke has one phase, install.
mini() {
  mkdir -p "$tmp/$1/hack"
  git -C "$tmp/$1" init -q
  printf '%s\n' 'cd "$(git rev-parse --show-toplevel)"' 'checks=0 failed=0' 'check() { checks=$((checks + 1)); "${@:2}"; }' \
    'install() {' "$2" '  echo "checks: ${checks} run, all passed"; }' "CHECKS_INSTALL=1${3:-}" 'case "${1:-all}" in' \
    '  install) CHECKS_EXPECTED=$CHECKS_INSTALL install ;;' 'esac' >"$tmp/$1/hack/chart-smoke.sh"
  printf '%s\n' 'check() { :; }' 'checks=0' 'run() { check a true; echo "checks: ${checks} run, all passed"; }' 'case "${1:-run}" in' 'esac' >"$tmp/$1/hack/e2e.sh"
}
# Real tools stand-ins, which record that they were called.
mkdir "$tmp/bin"
for c in kubectl k3d docker helm curl; do
  printf '#!/bin/sh\necho "%s $*" >>"%s/called"\n' "$c" "$tmp" >"$tmp/bin/$c"
done
chmod +x "$tmp"/bin/*
tools='  mkdir -p bin; kubectl get pods >bin/out; docker ps; k3d cluster list; helm list; curl -s http://x; bash -c "kubectl get x; docker ps; curl y"; hack/demo.sh; check a true'
mini tools "$tools"
printf '#!/bin/sh\ndocker run x\necho ran >>"%s/called"\n' "$tmp" >"$tmp/tools/hack/demo.sh"
chmod +x "$tmp/tools/hack/demo.sh"
mini nothing '  :'
mini hangs '  check a true; x="$(tail -f /dev/null)"'
mini orphan '  check a true' ' CHECKS_OTHER=3'
count tools PATH="$tmp/bin:$PATH" &
count nothing &
count hangs CHECK_COUNT_TIMEOUT=3 &
count orphan &
wait

check "real scripts with faults: refused" rc_is real 1
n="$(declared "$smoke" CHECKS_URL)"
check "a check added" says real "phase url: CHECKS_URL declares $n checks, $((n + 1)) counted"
n="$(declared "$smoke" CHECKS_CLUSTER)"
check "a check removed" says real "phase cluster: CHECKS_CLUSTER declares $n checks, $((n - 1)) counted"
n="$(declared "$smoke" CHECKS_INSTALL)"
check "a row added to the table, install" says real "phase install: CHECKS_INSTALL declares $n checks, $((n + 1)) counted"
n="$(declared "$smoke" CHECKS_UPGRADE)"
check "a row added to the table, upgrade" says real "phase upgrade: CHECKS_UPGRADE declares $n checks, $((n + 1)) counted"
check "a phase that stops half way" says real "phase rope: it did not reach its end"
n="$(declared "$tmp/real/hack/e2e.sh" CHECKS_EXPECTED)"
check "a check removed from the e2e" says real "phase run: CHECKS_EXPECTED declares $n checks, $((n - 1)) counted"

check "a phase that calls every tool is counted" says tools "phase install: 1 checks, as declared"
check "no real kubectl, docker, k3d, helm or curl was called" test ! -e "$tmp/called"
check "nothing was written in the tree" test ! -e "$tmp/tools/bin"
PATH="$tmp/bin:$PATH" docker ps
check "the stand-ins do record a call" grep -q '^docker ps' "$tmp/called"
check "a phase that counts nothing: refused" rc_is nothing 1
check "a phase that counts nothing: named" says nothing "phase install: no check counted"
check "a phase that hangs: refused" rc_is hangs 1
check "a phase that hangs: stopped at its limit" says hangs "phase install: stopped at its limit of 3s"
check "a total no phase uses: refused" rc_is orphan 1
check "a total no phase uses: named" says orphan "CHECKS_OTHER is declared, but no phase"
[[ "$failed" -eq 0 ]] || tail -n 30 "$tmp"/*.out
exit "$failed"
