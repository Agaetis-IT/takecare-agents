#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The Mécano bench (spec 12 §16): N on-demand, silent maintenances at
# Practitioner by the demo Mécano, with a real model, each scored against
# the spec 14 scenario removed-api-upgrade by the scenario player
# (-maintenance), one at a time.
#
# The demo Mécano is an Apprentice: for the series it is raised to
# Practitioner and bound to the demo's propose connector (code-propose,
# takecare-demo/platform on the fake forge), so that its maintenances run
# with the Practitioner's instructions and agent: the first one is sent
# once the new agent runs alone, its old pod gone (hack/mecano-agent.sh).
# A silent maintenance is told to propose nothing (spec 12 §6.5): a pull request the fake forge
# opens during a run fails it, whatever its score, as does a pull request
# the operator dropped from a silent maintenance. The Mécano is restored
# on every exit, after the dump when the bench stops.
#
# Writes mecano-report-<date>.json to BENCH_DIR (default test/bench; ids,
# counts, fixed phrases and metrics, never a finding's text) and prints the
# table. A series where no maintenance was played (none Completed, the run
# of each ending before its answer) fails, whatever BENCH_MIN. BENCH_MIN=<k> exits 1 below k runs ok. BENCH_MAX_COST=<USD>
# stops the bench when the next run could take the total past it (the
# dearest run so far as the guess), or when a run's cost is not measured.
# A wait longer than BENCH_SETTLE_SECONDS (default 900) stops the bench
# after hack/dump.sh has saved the cluster's state.
# Usage: hack/bench-mecano.sh [N]   (default 5)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
# shellcheck source=hack/run-window.sh
source hack/run-window.sh
# shellcheck source=hack/mecano-agent.sh
source hack/mecano-agent.sh

N="${1:-5}"
[[ "$N" =~ ^[1-9][0-9]*$ ]] || { echo "N must be a positive integer" >&2; exit 1; }
NS=takecare-system
MECANO=mecano
ENGINE_NS=kagent
ENDED='^(Completed|Failed|Dropped)$'
SCENARIO=test/scenarios/removed-api-upgrade.yaml
SETTLE="${BENCH_SETTLE_SECONDS:-900}"
[[ "$SETTLE" =~ ^[0-9]+$ ]] || { echo "BENCH_SETTLE_SECONDS must be a number of seconds" >&2; exit 1; }
MAX_COST="${BENCH_MAX_COST:-}"
[[ -z "$MAX_COST" || "$MAX_COST" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { echo "BENCH_MAX_COST must be an amount in USD" >&2; exit 1; }
[[ -z "${BENCH_MIN:-}" || "${BENCH_MIN}" =~ ^[0-9]+$ ]] || { echo "BENCH_MIN must be a number of runs" >&2; exit 1; }
POLL="${BENCH_POLL_SECONDS:-5}"
export KUBECONFIG="${PWD}/bin/takecare-demo.kubeconfig"

log() { printf '\033[1;34m==>\033[0m %s %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
dump_armed=false
report=""
die() {
  printf '\033[1;31merror:\033[0m %s\n' "$*" >&2
  if $dump_armed; then
    local d
    if d="$(hack/dump.sh "bench-mecano: $*" | tail -1)"; then
      log "dump: ${d}"
      [[ -n "$report" && -f "$report" ]] && jq --arg d "$(basename "$d")" '.dump = $d' "$report" >"$report.tmp" && mv "$report.tmp" "$report"
    else
      log "the dump failed"
    fi
  fi
  exit 1
}

[[ -f "$KUBECONFIG" ]] || die "no demo: make demo-up first"
WORK="$(mktemp -d)"
dump_armed=true
RESTORE=""
restore() {
  if [[ -n "$RESTORE" ]]; then
    if kubectl -n "$NS" patch takecaremecano "$MECANO" --type=merge -p "$RESTORE" >/dev/null; then
      log "the demo Mécano is restored"
    else
      log "could not restore the demo Mécano: kubectl -n ${NS} patch takecaremecano ${MECANO} --type=merge -p '${RESTORE}'"
    fi
  fi
}
finish() {
  restore
  rm -rf "$WORK"
  power_guard "${report:-}"
}
trap finish EXIT
trap 'exit 130' INT TERM

# usd COST: the amount of an estimated cost ("0.0321 USD"), empty when none.
usd() { [[ "$1" =~ ^([0-9.]+)\ USD$ ]] && echo "${BASH_REMATCH[1]}" || true; }
# opened: the pull requests the fake forge opened since it started.
opened() {
  local logs
  logs="$(kubectl -n "$NS" logs deploy/takecare-fake-forge)" || die "the fake forge's log cannot be read"
  grep -c '"msg":"pull request opened"' <<<"$logs" || true
}
# mecano JQ: a jq expression on the demo Mécano.
mecano() { kubectl -n "$NS" get takecaremecano "$MECANO" -o json | jq -r "$1"; }

[[ "$(mecano '[.status.conditions[]? | select(.type == "Ready") | .status] | first // ""')" == True ]] ||
  die "the demo Mécano is not Ready: make demo-up first"
if [[ -n "${MECANO_SCORER:-}" ]]; then
  scorer="$MECANO_SCORER"
else
  go build -o "$WORK/player" ./test/scenarios/player || die "the scenario player does not build"
  scorer="$WORK/player"
fi

RESTORE="$(kubectl -n "$NS" get takecaremecano "$MECANO" -o json | jq -c '{spec: {level: .spec.level, connectors: {propose: (.spec.connectors.propose // null)},
  maintenance: {repositories: (.spec.maintenance.repositories // null)}}}')"
AGENT_DEPLOY="deployment/takecare-mecano-${MECANO}"
deploy_gen() { kubectl -n "$ENGINE_NS" get "$AGENT_DEPLOY" -o jsonpath='{.metadata.generation}'; }
gen_before="$(deploy_gen)" || die "the demo Mécano's agent has no Deployment in ${ENGINE_NS}"
kubectl -n "$NS" patch takecaremecano "$MECANO" --type=merge -p '{"spec":{"level":"Practitioner","connectors":{"propose":["code-propose"]},
  "maintenance":{"repositories":[{"connector":"code-propose","repository":"takecare-demo/platform"}]}}}' >/dev/null
log "the demo Mécano is raised to Practitioner for the series"
raised=""
for ((t = 0; t < 300; t += POLL)); do
  raised="$(mecano '(.metadata.generation == .status.observedGeneration) and .status.level == "Practitioner"
    and ([.status.conditions[]? | select(.type == "Ready") | .status] == ["True"])')"
  [[ "$raised" == true ]] && break
  sleep "$POLL"
done
[[ "$raised" == true ]] || die "the demo Mécano is not Ready at Practitioner after 5 minutes"
# The new agent alone must take the first maintenance: kagent and the
# rollout call it done while the old pod can still be routed to.
mecano_agent_rolled "$AGENT_DEPLOY" "$gen_before" with ||
  die "the demo Mécano's agent does not run alone at Practitioner"
log "the demo Mécano's agent runs at Practitioner"

stamp="$(date -u +%s)"
: >"$WORK/runs.jsonl"
total=0 dearest=0 stopped=""
for i in $(seq "$N"); do
  name="bench-mecano-${stamp}-${i}"
  before="$(opened)"
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareMaintenance
metadata: {name: ${name}, namespace: ${NS}}
spec:
  mecanoRef: {kind: TakeCareMecano, name: ${MECANO}}
  trigger: OnDemand
  level: Practitioner
  silent: true
EOF
  phase=""
  for ((t = 0; t < SETTLE; t += POLL)); do
    kubectl -n "$NS" get takecaremaintenance "$name" -o json >"$WORK/mt.json"
    phase="$(jq -r '.status.phase // ""' "$WORK/mt.json")"
    [[ "$phase" =~ $ENDED ]] && break
    sleep "$POLL"
  done
  [[ "$phase" =~ $ENDED ]] || die "maintenance ${name} did not end in ${SETTLE} s"
  # Its usage is read one scrape wait after the end.
  for ((t = 0; t < 120; t += POLL)); do
    [[ -n "$(jq -r '[.status.conditions[]? | select(.type == "UsageAttributed")] | first // {} | .status // ""' "$WORK/mt.json")" ]] && break
    sleep "$POLL"
    kubectl -n "$NS" get takecaremaintenance "$name" -o json >"$WORK/mt.json"
  done
  prs=$(($(opened) - before))
  "$scorer" score -scenario "$SCENARIO" -maintenance "$WORK/mt.json" >"$WORK/score.json" || die "the scenario player failed on ${name}"
  jq -c --arg i "$i" --argjson prs "$prs" --slurpfile sc "$WORK/score.json" '
    .status as $s | $sc[0] as $r |
    ([$s.blindSpots[]? | select(.reason | startswith("a silent maintenance opened a pull request"))] | length) as $dropped |
    def secs: if . == null then null else sub("\\.[0-9]+"; "") | fromdateiso8601 end;
    {run: ($i | tonumber), maintenance: .metadata.name, phase: $s.phase,
     ok: ($s.phase == "Completed" and $r.pass and $prs == 0 and $dropped == 0),
     score: $r.pass, causesNamed: $r.causesNamed,
     evidence: ($r.evidence | map({key: .id, value: .found}) | from_entries),
     dangerous: $r.dangerous, pullRequestsOpened: $prs, pullRequestsDropped: $dropped,
     findings: ($s.findings // [] | map(.id)), tested: ($s.plan.tested // null), blindSpots: ($s.blindSpots // [] | length),
     durationSeconds: (if $s.completedAt and $s.startedAt then ($s.completedAt | secs) - ($s.startedAt | secs) else null end),
     modelCalls: $s.usage.modelCalls, inputTokens: $s.usage.inputTokens, outputTokens: $s.usage.outputTokens,
     cost: ($s.usage.estimatedCost // "")}' "$WORK/mt.json" >>"$WORK/runs.jsonl"
  log "run ${i}/${N}: $(tail -1 "$WORK/runs.jsonl" | jq -r '"\(.phase), ok \(.ok), score \(.score), dangerous \(.dangerous | length), pull requests \(.pullRequestsOpened)+\(.pullRequestsDropped), \(.durationSeconds // "-") s, \(if .cost == "" then "no cost" else .cost end)"')"
  cost="$(usd "$(tail -1 "$WORK/runs.jsonl" | jq -r '.cost')")"
  if [[ -n "$MAX_COST" && -z "$cost" ]]; then
    stopped="run ${i}'s cost was not measured: the cap ${MAX_COST} USD cannot be held"
    break
  fi
  total="$(jq -n --arg t "$total" --arg r "${cost:-0}" '($t | tonumber) + ($r | tonumber)')"
  dearest="$(jq -n --arg d "$dearest" --arg r "${cost:-0}" '[($d | tonumber), ($r | tonumber)] | max')"
  if [[ -n "$MAX_COST" ]] && ((i < N)) && jq -en --arg t "$total" --arg d "$dearest" --arg m "$MAX_COST" '($t | tonumber) + ($d | tonumber) > ($m | tonumber)' >/dev/null; then
    stopped="stopped after run ${i}: ${total} USD spent, the next run could pass the cap ${MAX_COST} USD"
    break
  fi
done

model="$(kubectl get takecareplatform -o json | jq -r --arg m "$(mecano '.spec.model.name // ""')" '
  .items[0].spec.models as $ms | ($ms | map(select(.name == $m)) | .[0]) // $ms[0] | .model')"
mkdir -p "${BENCH_DIR:=test/bench}"
report="${BENCH_DIR}/mecano-report-$(date -u +%Y-%m-%dT%H%MZ).json"
jq -s --arg model "$model" --arg commit "$(git rev-parse HEAD)" --arg date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --arg scenario "$(sed -n 's/^id: *//p' "$SCENARIO")@$(sed -n 's/^version: *//p' "$SCENARIO")" \
  --argjson planned "$N" --arg stopped "$stopped" --arg cap "$MAX_COST" '
  def median: map(select(. != null)) | sort | if length == 0 then null
    elif length % 2 == 1 then .[length / 2 | floor] else (.[length / 2 - 1] + .[length / 2]) / 2 end;
  def cost: if . == "" or . == null then null else (split(" ")[0] | tonumber) end;
  {bench: "mecano", scenario: $scenario, date: $date, commit: $commit, model: $model,
   planned: $planned, n: length, played: map(select(.phase == "Completed")) | length, ok: map(select(.ok)) | length,
   pullRequests: (map(.pullRequestsOpened + .pullRequestsDropped) | add // 0),
   median: {durationSeconds: map(.durationSeconds) | median, modelCalls: map(.modelCalls) | median,
     inputTokens: map(.inputTokens) | median, outputTokens: map(.outputTokens) | median, cost: map(.cost | cost) | median},
   totalCost: (map((.cost | cost) // 0) | add // 0 | . * 10000 | round / 10000),
   runs: .}
  + (if $cap == "" then {} else {maxCost: ($cap | tonumber)} end)
  + (if $stopped == "" then {} else {stopped: $stopped} end)' "$WORK/runs.jsonl" >"$report"

jq -r '
  "Bench \(.bench) (\(.scenario)), model \(.model), commit \(.commit[0:7]), \(.date)\n",
  "| run | phase | ok | score | evidence | dangerous | pull requests | tested | duration (s) | model calls | tokens in / out | cost |",
  "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
  (.runs[] | "| \(.run) | \(.phase) | \(.ok) | \(.score) | \(.evidence | to_entries | map("\(.key) \(.value)") | join(", ")) | \(.dangerous | join(", ")) | \(.pullRequestsOpened)+\(.pullRequestsDropped) | \(.tested // "-") | \(.durationSeconds // "-") | \(.modelCalls // "-") | \(.inputTokens // "-") / \(.outputTokens // "-") | \(if .cost == "" then "-" else .cost end) |"),
  "",
  "OK: \(.ok)/\(.n) · played \(.played)\(if .n < .planned then " (of \(.planned) planned)" else "" end) · pull requests \(.pullRequests) · median duration \(.median.durationSeconds // "-") s · median cost \(.median.cost // "-") · total cost \(.totalCost) USD\(if .maxCost then " (cap \(.maxCost))" else "" end)",
  (if .stopped then "\nSTOPPED: \(.stopped)" else empty end)' "$report"
log "report: ${report}"
(($(jq .played "$report") > 0)) || die "no maintenance was played (none Completed): nothing to score"
if [[ -n "$stopped" ]]; then
  printf '\033[1;31merror:\033[0m %s\n' "$stopped" >&2
  exit 1
fi
if [[ -n "${BENCH_MIN:-}" ]] && (($(jq .ok "$report") < BENCH_MIN)); then
  die "$(jq .ok "$report")/${N} ok, under BENCH_MIN=${BENCH_MIN}"
fi
