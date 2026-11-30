#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/bench-mecano.sh, the Mécano bench, with stubs of kubectl,
# the scenario player and hack/dump.sh (hack/testdata/bench-mecano/): no
# cluster, no model. Covered: a series where no maintenance was played
# fails whatever BENCH_MIN; a pull request the fake forge opened fails its
# run; a good series passes BENCH_MIN and writes its report; a Mécano that
# is not Ready stops the bench before any change; the Mécano is restored
# whenever it was raised; no maintenance is sent while the agent's old pod
# is still terminating, and the bench stops when it stays.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
fixtures="${PWD}/hack/testdata/bench-mecano"
script="${PWD}/hack/bench-mecano.sh"
failed=0
tmp="$(mktemp -d)"
# shellcheck disable=SC2329 # invoked by the EXIT trap
cleanup() {
  local st=$?
  rm -rf "$tmp"
  exit "$st"
}
trap cleanup EXIT
checked=0

# play NAME N [VAR=value...]: runs the bench in a scratch repository; sets
# rc, out (stdout and stderr), calls (the stubs' log) and dir.
play() {
  local name="$1" n="$2"
  shift 2
  dir="${tmp}/${name// /-}"
  mkdir -p "$dir/repo/hack" "$dir/repo/bin" "$dir/repo/test/scenarios" "$dir/stub" "$dir/state"
  cp "$script" "$dir/repo/hack/bench-mecano.sh"
  cp "${PWD}/hack/mecano-agent.sh" "$dir/repo/hack/mecano-agent.sh"
  cp "$fixtures/kubectl" "$dir/stub/"
  cp "$fixtures/player" "$dir/player"
  printf '%s\n' 'power_guard() { :; }' >"$dir/repo/hack/run-window.sh"
  # shellcheck disable=SC2016 # the stub's script, expanded when it runs
  printf '%s\n' '#!/usr/bin/env bash' 'echo "dump $*" >>"${STUB_DIR}/calls"' 'echo /tmp/dump-stub' >"$dir/repo/hack/dump.sh"
  chmod +x "$dir/repo/hack/dump.sh"
  printf 'id: removed-api-upgrade\nversion: 1\n' >"$dir/repo/test/scenarios/removed-api-upgrade.yaml"
  : >"$dir/repo/bin/takecare-demo.kubeconfig"
  : >"$dir/state/calls"
  git -C "$dir/repo" init -q
  git -C "$dir/repo" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false \
    commit -q --allow-empty --no-verify -m fixture
  rc=0
  out="$(cd "$dir/repo" && env PATH="$dir/stub:$PATH" STUB_DIR="$dir/state" MECANO_SCORER="$dir/player" BENCH_DIR="$dir/reports" \
    BENCH_POLL_SECONDS=0 MECANO_AGENT_POLL=0 MECANO_AGENT_TRIES=4 RUN_CAFFEINATED=external BENCH_MIN="" BENCH_MAX_COST="" "$@" hack/bench-mecano.sh "$n" </dev/null 2>&1)" || rc=$?
  calls="$(cat "$dir/state/calls")"
}

# check NAME WANT_RC WANT_IN_OUTPUT [WANT_IN_CALLS]
check() {
  checked=$((checked + 1))
  local why=""
  [[ "$rc" == "$2" ]] || why="exit ${rc}, want $2"
  grep -qF -- "$3" <<<"$out" || why="${why:+$why; }the output lacks: $3"
  [[ -z "${4:-}" ]] || grep -qF -- "$4" <<<"$calls" || why="${why:+$why; }the calls lack: $4"
  if [[ -z "$why" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: %s\n%s\n--- calls\n%s\n' "$1" "$why" "$out" "$calls"; failed=1; fi
}

play "nothing played" 2 STUB_PHASE=Failed
check "a series where no maintenance was played fails, the Mécano restored" 1 "no maintenance was played" 'patch takecaremecano mecano --type=merge -p {"spec":{"level":"Apprentice"'
play "nothing played under a bar of 0" 1 STUB_PHASE=Failed BENCH_MIN=0
check "no maintenance played fails even under BENCH_MIN=0" 1 "no maintenance was played"
play "a pull request" 2 STUB_PR=1 BENCH_MIN=1
check "a pull request the fake forge opened fails its run" 1 "0/2 ok, under BENCH_MIN=1"
play "a good series" 2 BENCH_MIN=2
check "a good series passes BENCH_MIN=2 and writes its report" 0 "OK: 2/2 · played 2"
if [[ "$(jq -r '"\(.bench) \(.scenario) \(.n) \(.ok) \(.played) \(.pullRequests) \(.totalCost)"' "$dir"/reports/mecano-report-*.json)" != "mecano removed-api-upgrade@1 2 2 2 0 0.02" ]]; then
  echo "FAIL  the report: $(cat "$dir"/reports/mecano-report-*.json)"
  failed=1
fi
grep -q 'silent: true' <<<"$(cat "$script")" || { echo "FAIL  the bench's maintenances are not silent"; failed=1; }
play "a score that fails" 1 STUB_SCORE=false BENCH_MIN=1
check "a pass the player fails is not ok" 1 "0/1 ok, under BENCH_MIN=1"
play "not ready" 1 STUB_READY=False
check "a Mécano that is not Ready stops the bench before any change" 1 "the demo Mécano is not Ready"
if grep -q 'patch takecaremecano' <<<"$calls"; then
  echo "FAIL  the Mécano was patched although it was not Ready"
  failed=1
fi

play "an old pod that goes" 1 STUB_OLD_POD=3 BENCH_MIN=1
check "the first maintenance waits for the agent's old pod to be gone" 0 "OK: 1/1 · played 1"
last_listing="$(grep -n 'get pods -o json' <<<"$calls" | tail -1 | cut -d: -f1 || true)"
first_apply="$(grep -n '^kubectl apply -f -' <<<"$calls" | head -1 | cut -d: -f1 || true)"
if [[ "$(cat "$dir/state/pod-listings" 2>/dev/null || echo 0)" != 4 || -z "$first_apply" ]] || ((${last_listing:-0} > first_apply)); then
  echo "FAIL  a maintenance was sent before the agent's old pod was gone"
  failed=1
fi
play "an old pod that stays" 1 STUB_OLD_POD=99 BENCH_MIN=1
check "an old pod that stays stops the bench with a dump, the Mécano restored" 1 "the demo Mécano's agent does not run alone at Practitioner" "dump bench-mecano"
if [[ -e "$dir/state/maintenances" ]] || ! grep -q '"level":"Apprentice"' <<<"$calls"; then
  echo "FAIL  a maintenance was sent while the agent's old pod stayed, or the Mécano was not restored"
  failed=1
fi

((checked == 8)) || { echo "FAIL  ${checked} checks ran, want 8"; failed=1; }
exit "$failed"
