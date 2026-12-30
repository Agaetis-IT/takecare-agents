#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/bench-intendant.sh, the Intendant bench, with stubs of
# kubectl, go (the scorer it builds), sleep, hack/guardrail-counts.sh and
# hack/dump.sh (hack/testdata/bench-intendant/): no cluster, no model, no
# wait. Covered: a good series passes its bar and reports its total cost;
# the cap stops the bench before the run that could pass it, the dearest
# run so far as the guess, and never after the last run; a cost that was
# not measured, or is not a decimal number, stops a capped series, and only
# a capped one; a stopped series fails whatever BENCH_MIN and still writes
# its report; the Intendant Ready and its first survey of the Map are
# waited for, within a bound; past it, as for a cap that is not an amount,
# the bench stops before any change; the demo Map is put back whenever it
# was changed.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
fixtures="${PWD}/hack/testdata/bench-intendant"
script="${PWD}/hack/bench-intendant.sh"
failed=0
checked=0
tmp="$(mktemp -d)"
# The status survives the cleanup: a test that died midway never passes.
# shellcheck disable=SC2329 # invoked by the EXIT trap
cleanup() {
  local st=$?
  rm -rf "$tmp"
  exit "$st"
}
trap cleanup EXIT

# play NAME N [VAR=value...]: runs the bench in a scratch repository; sets
# rc, out (stdout and stderr), calls (the stubs' log) and dir.
play() {
  local n="$2"
  dir="${tmp}/${1// /-}"
  shift 2
  mkdir -p "$dir/repo/hack" "$dir/repo/bin" "$dir/repo/test/bench/intendant" "$dir/stub" "$dir/state"
  cp "$script" "$dir/repo/hack/"
  cp "$fixtures/kubectl" "$fixtures/go" "$fixtures/score" "$dir/stub/"
  printf '%s\n' '#!/usr/bin/env bash' >"$dir/stub/sleep"
  printf '%s\n' 'power_guard() { :; }' >"$dir/repo/hack/run-window.sh"
  printf '%s\n' '#!/usr/bin/env bash' 'echo "[]"' >"$dir/repo/hack/guardrail-counts.sh"
  # shellcheck disable=SC2016 # the stub's script, expanded when it runs
  printf '%s\n' '#!/usr/bin/env bash' 'echo "dump $*" >>"${STUB_DIR}/calls"' 'echo /tmp/dump-stub' >"$dir/repo/hack/dump.sh"
  chmod +x "$dir/stub/sleep" "$dir/repo/hack/guardrail-counts.sh" "$dir/repo/hack/dump.sh"
  echo 'scenario: demo' >"$dir/repo/test/bench/intendant/expected.yaml"
  : >"$dir/repo/bin/takecare-demo.kubeconfig"
  : >"$dir/state/calls"
  git -C "$dir/repo" init -q
  git -C "$dir/repo" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false \
    commit -q --allow-empty --no-verify -m fixture
  rc=0
  out="$(cd "$dir/repo" && env PATH="$dir/stub:$PATH" STUB_DIR="$dir/state" BENCH_DIR="$dir/reports" \
    BENCH_SETTLE_SECONDS=20 BENCH_MIN="" BENCH_MAX_COST="" "$@" hack/bench-intendant.sh "$n" </dev/null 2>&1)" || rc=$?
  calls="$(cat "$dir/state/calls")"
}

# check NAME WANT_RC WANT_IN_OUTPUT
check() {
  checked=$((checked + 1))
  local why=""
  [[ "$rc" == "$2" ]] || why="exit ${rc}, want $2"
  grep -qF -- "$3" <<<"$out" || why="${why:+$why; }the output lacks: $3"
  if [[ -z "$why" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: %s\n%s\n--- calls\n%s\n' "$1" "$why" "$out" "$calls"; failed=1; fi
}
# is NAME GOT WANT
is() {
  checked=$((checked + 1))
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: got %s, want %s\n' "$1" "$2" "$3"; failed=1; fi
}
report() { jq -c "$1" "$dir"/reports/intendant-report-*.json 2>&1 || true; }
# changes: the Map written and the surveys sent, in order.
changes() { grep -E '^(map|survey) ' <<<"$calls" | sed 's/^survey .*/survey/' | paste -sd ' ' - || true; }

play "a good series" 2 BENCH_MIN=2 STUB_COSTS="0.0100 0.0250"
check "a good series passes BENCH_MIN=2 and prints its total cost" 0 "total cost 0.035 USD"
is "its report: the counts, the total, no cap and no stop" \
  "$(report '[.planned, .n, .ok, .totalCost, .median.cost, has("maxCost"), has("stopped")]')" '[2,2,2,0.035,0.0175,false,false]'
is "the bench's Map, one survey a run, then the demo Map" "$(changes)" "map bench survey survey map demo"

# 0.02 + 0.02 = 0.04 passes under 0.05; after run 2, 0.04 + 0.02 does not.
play "the cap" 5 BENCH_MAX_COST=0.05 STUB_COSTS=0.0200
check "the cap stops the bench before the run that could pass it" 1 "stopped after run 2: 0.04 USD spent, the next run could pass the cap 0.05 USD"
is "the report of a stopped series keeps the runs done" \
  "$(report '[.planned, .n, .ok, .totalCost, .maxCost, .stopped]')" \
  '[5,2,2,0.04,0.05,"stopped after run 2: 0.04 USD spent, the next run could pass the cap 0.05 USD"]'
is "no survey is sent after the stop, the demo Map put back" "$(changes)" "map bench survey survey map demo"
check "the table says that the series stopped" 1 "OK: 2/2 (of 5 planned)"

# The dearest run is the guess, not the last: 0.04 + 0.03 passes 0.06.
play "the dearest" 3 BENCH_MAX_COST=0.06 STUB_COSTS="0.0300 0.0100"
check "the dearest run so far is the guess of the next" 1 "stopped after run 2: 0.04 USD spent"
play "the last run" 2 BENCH_MAX_COST=0.05 BENCH_MIN=2 STUB_COSTS=0.0200
check "the cap does not stop a series that is over" 0 "total cost 0.04 USD (cap 0.05)"
play "a cap under a bar of 0" 3 BENCH_MAX_COST=0.03 BENCH_MIN=0 STUB_COSTS=0.0200
check "a stopped series fails even under BENCH_MIN=0" 1 "stopped after run 1"

play "a cost not measured" 3 BENCH_MAX_COST=1 STUB_COSTS="0.0100 none"
check "a cost that was not measured stops a capped series" 1 "run 2's cost was not measured: the cap 1 USD cannot be held"
play "a cost not measured, no cap" 2 STUB_COSTS="0.0100 none" BENCH_MIN=2
check "without a cap, a cost that was not measured stops nothing" 0 "total cost 0.01 USD"

play "under the bar" 1 STUB_OK=false BENCH_MIN=1 BENCH_MAX_COST=1
check "a series under its bar fails" 1 "0/1 ok, under BENCH_MIN=1"
play "not an amount" 1 BENCH_MAX_COST=0,40
check "a cap that is not an amount is refused" 1 "BENCH_MAX_COST must be an amount in USD"
is "nothing was read or changed under a wrong cap" "$calls" ""
play "not ready" 1 STUB_READY=False BENCH_MAX_COST=1
check "an Intendant that is not Ready in time stops the bench" 1 "the demo Intendant is not Ready after 20 s"
is "nothing was changed on an Intendant that is not Ready" "$(changes)" ""

# Right after make demo-up: the Intendant is not Ready yet, or has no first
# survey yet. The bench waits (20 s here, 4 reads) before it writes its Map.
play "ready later" 1 BENCH_MIN=1 STUB_READY_AFTER=2
check "an Intendant Ready at the third read is waited for" 0 "OK: 1/1"
play "surveyed later" 1 BENCH_MIN=1 STUB_REVISION_AFTER=3
check "a first survey seen at the fourth read is waited for" 0 "OK: 1/1"
# The lastMapRevision reads up to the Map's change: 3 empty, the fourth,
# then the one the bench's Map is compared with.
is "the Map is written after a revision was read" \
  "$(sed '/^map bench/,$d' <<<"$calls" | grep -c 'jsonpath={.status.lastMapRevision}' || true)" 5
play "never surveyed" 1 STUB_REVISION_AFTER=1000
check "no first survey in time stops the bench" 1 "the demo Intendant has surveyed no revision of the Map after 20 s"
is "nothing was changed without a first survey" "$(changes)" ""
play "no Intendant" 1 STUB_ABSENT=1
check "no Intendant stops the bench at once" 1 "no demo Intendant: make demo-up first"

# A cost that is not a decimal number is a cost that was not measured, in
# the cap and in the report.
for wrong in abc 1.2.3 .; do
  play "cost ${wrong} capped" 3 BENCH_MAX_COST=1 STUB_COSTS="0.0100 ${wrong}"
  check "a cost of ${wrong} stops a capped series" 1 "run 2's cost was not measured: the cap 1 USD cannot be held"
  is "its report is written, without that cost" "$(report '[.n, .totalCost, .median.cost == 0.01]')" '[2,0.01,true]'
  play "cost ${wrong}" 2 BENCH_MIN=2 STUB_COSTS="0.0100 ${wrong}"
  check "without a cap, a cost of ${wrong} stops nothing" 0 "total cost 0.01 USD"
done

# Every case ran: a case lost on the way is a failure, not a pass.
((checked == 32)) || { echo "FAIL  ${checked} checks ran, want 32"; failed=1; }
exit "$failed"
