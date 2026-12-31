#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/check-count.sh: on one copy of the repository with a fault in
# each phase (a check added, one removed, a row added to the table, a phase
# that stops half way), and on small trees for what the real scripts do not
# do (a real kubectl or docker in PATH, a phase that counts nothing, hangs,
# or is not in the final case, an unknown command, a jq that fails, a signal
# to the script alone). The unchanged scripts are make lint's.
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

# mini NAME BODY [TOTALS] [CASE]: a small tree whose smoke has one phase,
# install, then the lines CASE of its final case.
mini() {
  mkdir -p "$tmp/$1/hack"
  git -C "$tmp/$1" init -q
  printf '%s\n' 'cd "$(git rev-parse --show-toplevel)"' 'checks=0 failed=0' 'check() { checks=$((checks + 1)); "${@:2}"; }' \
    'install() {' "$2" '  echo "checks: ${checks} run, all passed"; }' "CHECKS_INSTALL=1${3:-}" 'case "${1:-all}" in' \
    '  install) CHECKS_EXPECTED=$CHECKS_INSTALL install ;;' ${4:+"$4"} 'esac' >"$tmp/$1/hack/chart-smoke.sh"
  printf '%s\n' 'check() { :; }' 'checks=0' 'run() { check a true; echo "checks: ${checks} run, all passed"; }' 'case "${1:-run}" in' 'esac' >"$tmp/$1/hack/e2e.sh"
}
# Real tools stand-ins, which record that they were called, by run.
mkdir "$tmp/bin"
for c in kubectl k3d docker helm curl make go openssl newtool; do
  printf '#!/bin/sh\necho "%s $*" >>"%s/called.${RUN:-none}"\n' "$c" "$tmp" >"$tmp/bin/$c"
done
chmod +x "$tmp"/bin/*
tools='  mkdir -p bin; kubectl get pods >bin/out; docker ps; k3d cluster list; helm list; curl -s http://x; bash -c "kubectl get x; docker ps; curl y"; hack/demo.sh; check a true'
mini tools "$tools"
printf '#!/bin/sh\ndocker run x\necho ran >>"%s/called.tools"\n' "$tmp" >"$tmp/tools/hack/demo.sh"
chmod +x "$tmp/tools/hack/demo.sh"
mini nothing '  :'
mini hangs '  check a true; x="$(tail -f /dev/null)"'
# The stubs' folder removed: what the phases' PATH finds then. Nothing else is
# ever removed, whatever that PATH is.
mini closed "  check a true; case \"\${PATH%%:*}\" in */check-count.*/stubs) rm -rf \"\${PATH%%:*}\"; hash -r; : >\"$tmp/closed.done\" ;; esac
  docker ps 2>/dev/null; k3d cluster list 2>/dev/null; :"
mini orphan '  check a true' ' CHECKS_OTHER=3'
# A phase whose loop depends on a command that is not known, errors hidden.
mini unknown '  for x in $(newtool 2>/dev/null || echo a); do check a true; done'
mini digits '  check a true' ' CHECKS_A2A=9
a2a_phase2() { checks=0; check a true; echo "checks: ${checks} run (expected ${CHECKS_EXPECTED}), 0 failed"; }' \
  '  a2a) CHECKS_EXPECTED=$CHECKS_A2A a2a_phase2 ;;'
mini unread '  check a true' '' '  other) echo first; CHECKS_EXPECTED=9 install ;;'
# A PATH with everything the script needs but jq, and one whose jq fails.
mkdir "$tmp/nojq" "$tmp/badjq"
for c in env git tar perl mktemp cp ln chmod $(sed -n 's/^tools=(\(.*\))$/\1/p' hack/check-count.sh); do
  [[ "$c" == jq ]] || ln -s "$(type -P "$c")" "$tmp/nojq/$c"
done
printf '#!/bin/sh\nexit 1\n' >"$tmp/badjq/jq"
chmod +x "$tmp/badjq/jq"

# stopped SIGNAL: the signal, to the script's pid alone, once its phase and a
# child of it are calling tools. They stop by themselves when RUN.go is gone.
stopped() {
  local run="stop-$1" pid i
  touch "$tmp/$run.go"
  mkdir "$tmp/$run.tmp"
  mini "$run" "  loop='echo \$\$ >>\"$tmp/$run.pids\"; while [[ -e \"$tmp/$run.go\" ]]; do hash -r; k3d cluster list; docker ps; make -v; go version; openssl version; done'
  mktemp -d >\"$tmp/$run.scratch\"; bash -c \"\$loop\" & eval \"\$loop\"; check a true"
  RUN="$run" PATH="$tmp/bin:$PATH" TMPDIR="$tmp/$run.tmp" CHECK_COUNT_TIMEOUT=60 hack/check-count.sh "$tmp/$run" >"$tmp/$run.out" 2>&1 &
  pid=$!
  for ((i = 0; i < 300; i++)); do
    [[ "$(wc -l 2>/dev/null <"$tmp/$run.pids")" -ge 2 ]] && break
    sleep 0.1
  done
  ls "$tmp/$run.tmp" >"$tmp/$run.before"
  SECONDS=0
  kill -"$1" "$pid"
  i=0
  wait "$pid" || i=$?
  echo "$SECONDS" >"$tmp/$run.took"
  echo "$i" >"$tmp/$run.rc"
  alive "$run" >"$tmp/$run.alive"
  sleep 1 # what a phase still alive would call
  ls "$tmp/$run.tmp" >"$tmp/$run.after"
  rm "$tmp/$run.go"
  for ((i = 0; i < 100; i++)); do [[ -z "$(alive "$run")" ]] && break; sleep 0.1; done
}
alive() { # RUN: the pids of its phase still there
  local p
  while read -r p; do if kill -0 "$p" 2>/dev/null; then echo "$p"; fi; done <"$tmp/$1.pids"
}
stopped TERM &
stopped HUP &
count unknown PATH="$tmp/bin:$PATH" RUN=unknown &
count digits &
count unread &
count nojq PATH="$tmp/nojq" &
count badjq PATH="$tmp/badjq:$PATH" &
count tools PATH="$tmp/bin:$PATH" RUN=tools &
count nothing &
count hangs CHECK_COUNT_TIMEOUT=3 &
count orphan &
count closed PATH="$tmp/bin:$PATH" RUN=closed &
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
check "no real kubectl, docker, k3d, helm or curl was called" test ! -e "$tmp/called.tools"
check "nothing was written in the tree" test ! -e "$tmp/tools/bin"
PATH="$tmp/bin:$PATH" docker ps
check "the stand-ins do record a call" grep -q '^docker ps' "$tmp/called.none"
for s in TERM:143 HUP:129; do
  run="stop-${s%:*}"
  check "${s%:*} to the script alone: its phase had started" test "$(wc -l <"$tmp/$run.pids")" -eq 2 -a -s "$tmp/$run.scratch"
  check "${s%:*} to the script alone: exit ${s#*:}" rc_is "$run" "${s#*:}"
  # Its phase, left alone, would run until its limit of 60 s.
  check "${s%:*} to the script alone: it ended within 30 s" test "$(cat "$tmp/$run.took")" -le 30
  check "${s%:*} to the script alone: no real tool was called" test ! -e "$tmp/called.$run"
  check "${s%:*} to the script alone: no process of the phase is alive" test ! -s "$tmp/$run.alive"
  check "${s%:*} to the script alone: its folder was there, and is gone" test -s "$tmp/$run.before" -a ! -s "$tmp/$run.after"
  check "${s%:*} to the script alone: the phase's own mktemp folder is gone" test ! -e "$(cat "$tmp/$run.scratch")"
done
check "without the stubs' folder: the phase removed it" test -e "$tmp/closed.done"
check "without the stubs' folder: no real tool was called" test ! -e "$tmp/called.closed"
check "an unknown command: refused" rc_is unknown 1
check "an unknown command: named, with no number" says unknown "phase install: nothing was counted, it calls what is neither a stub nor a linked tool of hack/check-count.sh: newtool"
check "an unknown command: not run" test ! -e "$tmp/called.unknown"
check "a phase with a digit in its names: refused" rc_is digits 1
check "a phase with a digit in its names: counted" says digits "phase a2a: CHECKS_A2A declares 9 checks, 1 counted"
check "a phase the script cannot read: refused" rc_is unread 1
check "a phase the script cannot read: named" says unread 'the final case runs "CHECKS_EXPECTED=9 install", which was not counted'
check "no jq: refused" rc_is nojq 1
check "no jq: named, before any count" test "$(cat "$tmp/nojq.out")" = "check-count: jq is needed, and is not in PATH"
check "a jq that fails: refused" rc_is badjq 1
check "a jq that fails: named, before any count" test "$(cat "$tmp/badjq.out")" = "check-count: jq is needed, and does not work"
check "a phase that counts nothing: refused" rc_is nothing 1
check "a phase that counts nothing: named" says nothing "phase install: no check counted"
check "a phase that hangs: refused" rc_is hangs 1
check "a phase that hangs: stopped at its limit" says hangs "phase install: stopped at its limit of 3s"
check "a total no phase uses: refused" rc_is orphan 1
check "a total no phase uses: named" says orphan "CHECKS_OTHER is declared, but no phase"
[[ "$failed" -eq 0 ]] || tail -n 30 "$tmp"/*.out
exit "$failed"
