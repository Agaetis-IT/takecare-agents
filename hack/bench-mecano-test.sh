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
# is still terminating, and the bench stops when it stays; each run's
# report names the inventory's component keys and the blind spots' fixed
# reasons. With --propose: the maintenances are not silent, a pull request
# does not fail a run, and each run records whether the fake forge opened a
# valid draft pull request (listed repository, the run's branch, the plan's
# file), the operator's kept and dropped pull requests and the propose
# results the operator's metrics count; BENCH_MIN is refused, and so is a
# series whose metrics cannot be read, before any maintenance.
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

# play NAME ARGS [VAR=value...]: runs the bench in a scratch repository
# with ARGS ("2", "--propose 2"); sets rc, out (stdout and stderr), calls
# (the stubs' log) and dir.
play() {
  local name="$1" n="$2"
  shift 2
  dir="${tmp}/${name// /-}"
  mkdir -p "$dir/repo/hack" "$dir/repo/bin" "$dir/repo/test/scenarios" "$dir/stub" "$dir/state"
  cp "$script" "$dir/repo/hack/bench-mecano.sh"
  cp "${PWD}/hack/mecano-agent.sh" "$dir/repo/hack/mecano-agent.sh"
  cp "$fixtures/kubectl" "$fixtures/curl" "$dir/stub/"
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
  # shellcheck disable=SC2086 # ARGS is split on purpose
  out="$(cd "$dir/repo" && env PATH="$dir/stub:$PATH" STUB_DIR="$dir/state" MECANO_SCORER="$dir/player" BENCH_DIR="$dir/reports" \
    BENCH_POLL_SECONDS=0 MECANO_AGENT_POLL=0 MECANO_AGENT_TRIES=4 RUN_CAFFEINATED=external BENCH_MIN="" BENCH_MAX_COST="" "$@" hack/bench-mecano.sh $n </dev/null 2>&1)" || rc=$?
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
grep -q '^  silent: true$' "$dir/state/last-apply" || { echo "FAIL  the bench's maintenances are not silent"; failed=1; }
# report_is NAME JQ WANT: the report's JQ must print WANT.
report_is() {
  local got
  got="$(jq -c "$2" "$dir"/reports/mecano-report-*.json 2>&1)" || true
  [[ "$got" == "$3" ]] || { echo "FAIL  $1: got ${got}, want $3"; failed=1; }
}
report_is "the report names each run's component keys, those with an end of support, and the blind spots' fixed reasons" \
  '[.mode, .runs[0].components, .runs[0].supportEnds, .runs[0].blindSpotReasons]' \
  '["silent",["cert-manager","billing-api"],["cert-manager"],[{"ref":"nodes","reason":"the nodes are not read: addons.kubernetes.readNodes is off"}]]'
if grep -qE 'create token|^curl ' <<<"$calls"; then
  echo "FAIL  the silent series read the operator's metrics"
  failed=1
fi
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

play "propose, a valid draft" "--propose 2" STUB_PROPOSE=valid
check "a propose series counts valid draft pull requests, the Mécano restored" 0 "valid draft pull requests: 2/2" '"level":"Apprentice"'
grep -q '^  silent: false$' "$dir/state/last-apply" || { echo "FAIL  a propose series sent a silent maintenance"; failed=1; }
report_is "a propose run records the forge's pull request, the plan's and the propose results" \
  '[.mode, .ok, .propose.valid, .propose.opened, .propose.recorded, .runs[1].propose.forge, .runs[1].propose.changesPlanFile, .runs[1].propose.history]' \
  '["propose",2,2,2,2,[{"repository":"takecare-demo/platform","draft":true,"files":1}],true,{"opened":1,"reused":0,"refused":0}]'
grep -q 'delete clusterrolebinding takecare-bench-metrics-reader' <<<"$calls" || { echo "FAIL  the metrics reader was not removed"; failed=1; }
play "propose, not a draft" "--propose 1" STUB_PROPOSE=nodraft
check "a pull request that is not a draft is not valid" 0 "valid draft pull requests: 0/1"
report_is "the forge's pull request is recorded, not a draft" '[.propose.opened, .runs[0].propose.forge[0].draft]' '[1,false]'
play "propose, another file" "--propose 1" STUB_PROPOSE=other-file
check "a draft that does not change the plan's file is not valid" 0 "valid draft pull requests: 0/1"
play "propose, a dropped pull request" "--propose 1" STUB_PROPOSE=foreign
check "a pull request the operator dropped is recorded with its fixed reason" 0 "valid draft pull requests: 0/1"
report_is "the dropped pull request's reason, its unlisted repository not copied" '[.propose.dropped, .runs[0].propose.dropped]' \
  '[1,[{"ref":"(not listed)","reason":"a pull request outside the maintenance'"'"'s repositories or branch: it was dropped"}]]'
grep -q 'someone/else' "$dir"/reports/mecano-report-*.json && { echo "FAIL  an unlisted repository from the answer reached the report"; failed=1; }
play "propose under a bar" "--propose 1" BENCH_MIN=1
check "BENCH_MIN is refused with --propose" 1 "BENCH_MIN does not apply with --propose"
play "propose, metrics unread" "--propose 1" STUB_METRICS=down
check "a propose series whose metrics cannot be read stops before any maintenance, the Mécano restored" 1 "the operator's metrics cannot be read" '"level":"Apprentice"'
[[ ! -e "$dir/state/maintenances" ]] || { echo "FAIL  a maintenance was sent although the metrics could not be read"; failed=1; }

((checked == 14)) || { echo "FAIL  ${checked} checks ran, want 14"; failed=1; }
exit "$failed"
