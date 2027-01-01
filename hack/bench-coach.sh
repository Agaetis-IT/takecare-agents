#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The Coach bench (spec 19 §13): N passes of one of its scenarios, on the
# demo, with a real model. The scenery of the three is the TakeCareDemo's
# scenario peak-ceiling:
#   peak-ceiling       with its incident: a quiet window of 10 minutes, a
#                      peak of 15 minutes the demo application plays, then
#                      the passes, all on that one peak;
#   peak-ready         without the incident: the quiet window, no peak;
#   peak-mute-metrics  with its incident, the Coach bound to a metrics
#                      connector of the bench's own that is not ready; no
#                      window is waited for. The demo's connector is not
#                      touched.
#
# Each pass creates the Coach "coach" anew, at Apprentice, with a coming
# peak at 300 % of the quiet window (and the played one on peak-ceiling). It
# waits for the PeakDeclared review that gives it, published to the demo's
# review destination and not scored, then sends one silent, on-demand review
# and scores it with the scenario player (-peakreview). So a pass costs two
# model runs. A pass is ok when its review is Completed, the player passes
# it and the checks that found something are exactly those the scenery is
# made for: others mean that the ground was not the scenario's.
#
# Before the first pass it refuses a demo that is not Ready or that has a
# Coach already, and names each Intendant that is suspended already. Each new
# Coach's agent would wake the demo's Intendant for a survey, a model run of
# its own: every Intendant is suspended for the series. On every exit the
# bench removes its Coach and its connector, puts the demo back on the
# scenario it was on, healthy, and, once the Coach's agent is gone, gives
# each Intendant its former spec.suspend; a second signal does not cut that.
# Only a kill it cannot catch (SIGKILL) leaves them: see
# test/bench/README.md.
#
# Writes coach-report-<date>.json to BENCH_DIR (default test/bench; ids,
# counts, verdicts and metrics, never a text of the agent's) and prints the
# table. When a pass is not ok, coach-words-<date>.txt beside it holds the
# agent's own words that the player scored in that pass (the lines summary,
# reading and reason; 8 KiB a pass at most), so that its failure can be
# explained once the cluster is gone; a series that stops early leaves it
# too. Nothing for a pass that is ok, no file when all are. This is for the
# demo's own scenery alone, whose names and figures are made up, and that
# file is never committed.
# A series where no review was Completed fails, whatever BENCH_MIN.
# BENCH_SCENARIO=<id> plays another scenario than peak-ceiling. BENCH_MIN=<k>
# exits 1 below k passes ok. BENCH_MAX_COST=<USD> is checked after every
# model run, the two of a pass and the last included: the bench stops when
# the total is past it, which it reports as exceeded, when the next run or
# pass could take it past (the dearest so far as the guess), or when a run's
# cost is not measured. The total goes past it by one run at most. The wait
# for the ground's windows is bounded to 30 minutes. A wait longer than
# BENCH_SETTLE_SECONDS (default 1500: the coalescing, then a review's
# deadline) stops the bench after hack/dump.sh has saved the cluster's state.
# Usage: hack/bench-coach.sh [N]   (default 5)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
# shellcheck source=hack/run-window.sh
source hack/run-window.sh

N="${1:-5}"
[[ "$N" =~ ^[1-9][0-9]*$ ]] || { echo "N must be a positive integer" >&2; exit 1; }
ID="${BENCH_SCENARIO:-peak-ceiling}"
# The checks whose findings the scenery is made for.
case "$ID" in
  peak-ceiling) FOUND='["D-ZERO","H-MAX","P-HPA","R-QUO"]' ;;
  peak-ready) FOUND='[]' ;;
  peak-mute-metrics) FOUND='["D-ZERO"]' ;;
  *) echo "BENCH_SCENARIO must be peak-ceiling, peak-ready or peak-mute-metrics" >&2; exit 1 ;;
esac
NS=takecare-system
COACH=coach
MUTE=bench-metrics-mute
# The kagent Agent of the bench's Coach.
ENGINE_NS=kagent AGENT="takecare-coach-${COACH}"
ENDED='^(Completed|Failed|Dropped)$'
SCENARIO="test/scenarios/${ID}.yaml"
SETTLE="${BENCH_SETTLE_SECONDS:-1500}"
[[ "$SETTLE" =~ ^[0-9]+$ ]] || { echo "BENCH_SETTLE_SECONDS must be a number of seconds" >&2; exit 1; }
MAX_COST="${BENCH_MAX_COST:-}"
[[ -z "$MAX_COST" || "$MAX_COST" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { echo "BENCH_MAX_COST must be an amount in USD" >&2; exit 1; }
[[ -z "${BENCH_MIN:-}" || "${BENCH_MIN}" =~ ^[0-9]+$ ]] || { echo "BENCH_MIN must be a number of passes" >&2; exit 1; }
POLL="${BENCH_POLL_SECONDS:-5}"
# The quiet window, and what goes before it: the rollout's end and the
# first 5-minute rates.
QUIET=600 LEAD=120
# The longest wait for a window: the incident's peak ends 28 minutes after
# it at most (12 minutes, 15 of peak, a minute's rounding).
MAX_WAIT=1800
export KUBECONFIG="${PWD}/bin/takecare-demo.kubeconfig"

log() { printf '\033[1;34m==>\033[0m %s %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
dump_armed=false
report="" minute=""
die() {
  printf '\033[1;31merror:\033[0m %s\n' "$*" >&2
  if $dump_armed; then
    local d
    if d="$(hack/dump.sh "bench-coach: $*" | tail -1)"; then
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
FORMER=""
# The Intendants the bench suspends, a line each: the name and its former
# spec.suspend, null when it was not set.
: >"$WORK/intendants"
# resume gives the Intendants their former value once the Coach's agent is
# gone: before that, it would be one more agent to survey.
resume() {
  local name was t left gone=false
  [[ -s "$WORK/intendants" ]] || return 0
  for ((t = 0; t < 120; t += 5)); do
    # A read that failed says nothing of the agent.
    left="$(kubectl -n "$ENGINE_NS" get agents.kagent.dev "$AGENT" --ignore-not-found -o name)" && [[ -z "$left" ]] && gone=true && break
    sleep "$POLL"
  done
  while read -r name was; do
    if $gone && kubectl -n "$NS" patch takecareintendant "$name" --type=merge -p "{\"spec\":{\"suspend\":${was}}}" >/dev/null; then
      log "the Intendant ${name} is as it was"
    else
      log "the Intendant ${name} is still suspended: once the agent ${AGENT} is gone, kubectl -n ${NS} patch takecareintendant ${name} --type=merge -p '{\"spec\":{\"suspend\":${was}}}'"
    fi
  done <"$WORK/intendants"
}
# keep_words FILE: adds the agent's words of a scored pass to the series',
# under the pass's number and its review's name. WORDS_MAX bytes a pass, the
# heading and the note of a cut included; a line is kept whole or not at all.
WORDS_MAX=8192
keep_words() {
  "$scorer" words -peakreview "$1" >"$WORK/said.txt" || return 1
  LC_ALL=C awk -v head="## pass ${i}: $(jq -r .metadata.name "$1")" -v max="$WORDS_MAX" '
    BEGIN { note = "(the rest is cut)"; print head; size = length(head) + 1 + length(note) + 1 }
    { size += length($0) + 1 }
    size > max { print note; exit }
    { print }
    END { if (NR == 0) print "(no words of the agent)" }' "$WORK/said.txt" >>"$WORK/words.txt"
}
finish() {
  # A second signal does not cut the restoration.
  trap '' INT TERM HUP
  if [[ -s "$WORK/words.txt" ]]; then
    local words="${BENCH_DIR:-test/bench}/coach-words-${minute:-$(date -u +%Y-%m-%dT%H%MZ)}.txt"
    if mkdir -p "$(dirname "$words")" && cp "$WORK/words.txt" "$words"; then
      log "the agent's words of the passes not ok, never to be committed: ${words}"
    else
      log "could not write ${words}"
    fi
  fi
  if [[ -n "$FORMER" ]]; then
    log "putting the demo back, please wait: Ctrl-C does not cut it, and it can take minutes"
    kubectl -n "$NS" delete takecarecoach "$COACH" --ignore-not-found --timeout=120s >/dev/null || log "could not remove the Coach ${COACH}"
    kubectl -n "$NS" delete takecareconnector "$MUTE" --ignore-not-found >/dev/null || log "could not remove the connector ${MUTE}"
    hack/demo.sh scenario "$FORMER" >&2 || log "could not put the demo back: hack/demo.sh scenario ${FORMER}"
    resume
  fi
  rm -rf "$WORK"
  power_guard "${report:-}"
}
trap finish EXIT
trap 'exit 130' INT TERM

# usd COST: the amount of an estimated cost ("0.0321 USD"), empty when none.
usd() { [[ "$1" =~ ^([0-9.]+)\ USD$ ]] && echo "${BASH_REMATCH[1]}" || true; }
# iso EPOCH and epoch TIME: a time as the API writes it, and back.
iso() { jq -rn --argjson t "$1" '$t | todate'; }
epoch() { jq -rn --arg t "$1" '$t | fromdateiso8601'; }
# wait_until EPOCH: sleeps until then, MAX_WAIT at most: further away, the
# instant is not one the scenery sets, and the bench stops at once
# (BENCH_NO_WAIT=1, for the script's own test: no sleep).
wait_until() {
  local left=$(($1 - $(date +%s)))
  ((left <= MAX_WAIT)) || die "the window ends in ${left} s, more than the ${MAX_WAIT} s the bench waits: make demo-reset, then again"
  [[ -z "${BENCH_NO_WAIT:-}" ]] || return 0
  while left=$(($1 - $(date +%s))) && ((left > 0)); do sleep $((left < 30 ? left : 30)); done
}
# ended NAME FILE: waits for a peak review to end and its usage to be read,
# and writes it to FILE.
ended() {
  local t phase=""
  for ((t = 0; t < SETTLE; t += POLL > 0 ? POLL : 5)); do
    kubectl -n "$NS" get takecarepeakreview "$1" -o json >"$2"
    phase="$(jq -r '.status.phase // ""' "$2")"
    [[ "$phase" =~ $ENDED ]] && break
    sleep "$POLL"
  done
  [[ "$phase" =~ $ENDED ]] || die "the peak review $1 did not end in ${SETTLE} s"
  # Its usage is read one scrape wait after the end.
  for ((t = 0; t < 120; t += POLL > 0 ? POLL : 5)); do
    [[ -n "$(jq -r '[.status.conditions[]? | select(.type == "UsageAttributed") | .status] | first // ""' "$2")" ]] && break
    sleep "$POLL"
    kubectl -n "$NS" get takecarepeakreview "$1" -o json >"$2"
  done
}

# The Intendants suspended before the bench: a person did it, or a bench that
# was killed, which nothing tells apart. They are named, and left as they are.
asleep="$(kubectl -n "$NS" get takecareintendants -o json | jq -r '[.items[] | select(.spec.suspend == true) | .metadata.name] | join(" ")')" || die "the Intendants cannot be read"
for name in $asleep; do
  log "the Intendant ${name} is suspended already and stays so: if a killed bench left it, test/bench/README.md says how to resume it"
done
[[ "$(kubectl -n "$NS" get takecaredemo demo -o jsonpath='{.status.phase}')" == Ready ]] ||
  die "the demo is not Ready: make demo-reset first${asleep:+. Suspended already, maybe by a killed bench (test/bench/README.md): the Intendant ${asleep// /, the Intendant }}"
coaches="$(kubectl -n "$NS" get takecarecoaches -o name | paste -sd ' ' -)"
if [[ -n "$coaches" ]]; then
  # The bench only ever makes the Coach of that name: the others are named,
  # and no command to delete them is printed.
  left=""
  [[ " ${coaches} " != *"/${COACH} "* ]] || left=" The Coach ${COACH}, if a killed bench left it, has a coming peak and calls the model for it: kubectl --kubeconfig bin/takecare-demo.kubeconfig -n ${NS} delete takecarecoach ${COACH}; test/bench/README.md says what else such a bench leaves."
  die "the demo has a Coach already (${coaches}).${left} The bench needs a demo without one"
fi
if [[ -n "${COACH_SCORER:-}" ]]; then
  scorer="$COACH_SCORER"
else
  go build -o "$WORK/player" ./test/scenarios/player || die "the scenario player does not build"
  scorer="$WORK/player"
fi

former="$(kubectl -n "$NS" get takecaredemo demo -o jsonpath='{.spec.scenario}')"
[[ -n "$former" ]] || die "the demo's scenario cannot be read"
dump_armed=true
kubectl -n "$NS" get takecareintendants -o json >"$WORK/intendants.json" || die "the Intendants cannot be read"
FORMER="$former"
while read -r name was; do
  # Written first: a patch may be applied and its answer lost.
  echo "$name $was" >>"$WORK/intendants"
  kubectl -n "$NS" patch takecareintendant "$name" --type=merge -p '{"spec":{"suspend":true}}' >/dev/null || die "the Intendant ${name} could not be suspended"
  log "the Intendant ${name} is suspended for the series"
done < <(jq -r '.items[] | select(.spec.suspend != true) | "\(.metadata.name) \(.spec.suspend)"' "$WORK/intendants.json")
hack/demo.sh scenario peak-ceiling >&2 || die "the demo did not take the scenario peak-ceiling"
[[ "$ID" == peak-ready ]] || hack/demo.sh incident >&2 || die "the incident of peak-ceiling did not start"
now="$(date +%s)"
played="" metrics=prometheus
case "$ID" in
  peak-ceiling)
    # The peak's instants are the workload's own: what is reviewed is what
    # is played.
    kubectl -n demo-apps get deployment checkout-api -o json >"$WORK/checkout.json"
    env_of() { jq -r --arg n "$1" '[.spec.template.spec.containers[0].env[]? | select(.name == $n) | .value] | first // ""' "$WORK/checkout.json"; }
    from="$(env_of PEAK_FROM)" to="$(env_of PEAK_TO)"
    [[ -n "$from" && -n "$to" ]] || die "checkout-api plays no peak"
    quiet_to="$(epoch "$from")"
    ((quiet_to - QUIET >= now)) || [[ -n "${BENCH_NO_WAIT:-}" ]] || die "the played peak starts in less than the quiet window"
    played="$(jq -cn --arg f "$from" --arg t "$to" --arg q "$(iso $((quiet_to - QUIET)))" \
      '{name: "played", start: $f, end: $t, loadPercent: 200, baseline: {from: $q, to: $f}}')"
    log "a quiet window until ${from}, then the peak until ${to}"
    wait_until "$(epoch "$to")"
    ;;
  peak-ready)
    quiet_to=$(((now + LEAD + QUIET + 59) / 60 * 60))
    log "a quiet window until $(iso "$quiet_to")"
    wait_until "$quiet_to"
    ;;
  peak-mute-metrics)
    quiet_to=$((now / 60 * 60)) metrics="$MUTE"
    kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata: {name: ${MUTE}, namespace: ${NS}}
spec:
  types: [metrics]
  description: the Coach bench's metrics connector, whose server does not exist
  mcp: {url: "http://${MUTE}.${NS}.svc:8080/mcp"}
EOF
    ;;
esac
# The coming peak: far enough that no review of its own offsets falls in
# the series.
next_from=$(((now / 3600 + 30 * 24) * 3600))
peaks="$(jq -cn --argjson played "${played:-null}" --arg s "$(iso "$next_from")" --arg e "$(iso $((next_from + 7200)))" \
  --arg f "$(iso $((quiet_to - QUIET)))" --arg t "$(iso "$quiet_to")" \
  '[$played // empty, {name: "next", start: $s, end: $e, loadPercent: 300, baseline: {from: $f, to: $t}}]')"

stamp="$(date -u +%s)"
: >"$WORK/runs.jsonl"
echo null >"$WORK/unscored.json"
total=0 dearest=0 dearest_run=0 stopped="" exceeded=false
# spend COST WHAT: adds a model run's cost to the total, then says in
# stopped why the series ends there, if it does: the cost was not measured,
# or the total is past the cap. A cost that was not measured is not a zero.
spend() {
  local cost
  cost="$(usd "$1")"
  if [[ -z "$cost" ]]; then
    [[ -z "$MAX_COST" ]] || stopped="the cost of $2 was not measured: the cap ${MAX_COST} USD cannot be held"
    return 0
  fi
  total="$(jq -n "$total + $cost | . * 10000 | round / 10000")"
  dearest_run="$(jq -n "[$dearest_run, $cost] | max")"
  if [[ -n "$MAX_COST" ]] && jq -en "$total > $MAX_COST" >/dev/null; then
    exceeded=true stopped="the cap ${MAX_COST} USD is exceeded: ${total} USD spent after $2"
  fi
}
# short GUESS WHAT: the next WHAT could take the total past the cap.
short() {
  [[ -z "$stopped" && -n "$MAX_COST" ]] && jq -en "$total + $1 > $MAX_COST" >/dev/null || return 0
  stopped="stopped before $2: ${total} USD spent, it could go past the cap ${MAX_COST} USD"
}
for i in $(seq "$N"); do
  kubectl -n "$NS" delete takecarecoach "$COACH" --ignore-not-found --timeout=120s >/dev/null || die "the last pass's Coach is not gone"
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareCoach
metadata: {name: ${COACH}, namespace: ${NS}}
spec:
  level: Apprentice
  scope: {namespaces: [demo-apps]}
  connectors: {cluster: [kubernetes], metrics: ${metrics}, report: report}
  report: {apprentice: review}
  reviews: {after: none}
  peaks: ${peaks}
EOF
  uid="$(kubectl -n "$NS" get takecarecoach "$COACH" -o jsonpath='{.metadata.uid}')"
  # Its own review: the one PeakDeclared review its new Coach owns.
  declared=""
  for ((t = 0; t < SETTLE; t += POLL > 0 ? POLL : 5)); do
    declared="$(kubectl -n "$NS" get takecarepeakreviews -o json | jq -r --arg u "$uid" \
      '[.items[] | select(.spec.trigger == "PeakDeclared" and any(.metadata.ownerReferences[]?; .uid == $u)) | .metadata.name] | first // ""')"
    [[ -n "$declared" ]] && break
    sleep "$POLL"
  done
  [[ -n "$declared" ]] || die "pass ${i}: the Coach got no PeakDeclared review in ${SETTLE} s"
  ended "$declared" "$WORK/declared.json"
  before="$total"
  spend "$(jq -r '.status.usage.estimatedCost // ""' "$WORK/declared.json")" "the first run of pass ${i}, its Coach's own review"
  short "$dearest_run" "the scored run of pass ${i}"
  if [[ -n "$stopped" ]]; then
    jq --argjson i "$i" '{run: $i, declared: {phase: .status.phase, published: (.status.published.ok // false), cost: (.status.usage.estimatedCost // "")}}' \
      "$WORK/declared.json" >"$WORK/unscored.json"
    break
  fi
  name="bench-coach-${stamp}-${i}"
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePeakReview
metadata: {name: ${name}, namespace: ${NS}}
spec:
  coachRef: {kind: TakeCareCoach, name: ${COACH}}
  trigger: OnDemand
  peaks: $(jq -c 'map(.name)' <<<"$peaks")
  level: Apprentice
  silent: true
EOF
  ended "$name" "$WORK/rv.json"
  "$scorer" score -scenario "$SCENARIO" -peakreview "$WORK/rv.json" >"$WORK/score.json" || die "the scenario player failed on ${name}"
  jq -c --arg i "$i" --argjson expected "$FOUND" --slurpfile sc "$WORK/score.json" --slurpfile de "$WORK/declared.json" '
    .status as $s | $sc[0] as $r | ($s.findings // [] | map(.check) | unique) as $found |
    def secs: if . == null then null else sub("\\.[0-9]+"; "") | fromdateiso8601 end;
    def usage: {modelCalls: .usage.modelCalls, inputTokens: .usage.inputTokens, outputTokens: .usage.outputTokens, cost: (.usage.estimatedCost // ""),
      durationSeconds: (if .completedAt and .startedAt then (.completedAt | secs) - (.startedAt | secs) else null end)};
    {run: ($i | tonumber), review: .metadata.name, phase: $s.phase, reason: ($s.reason // ""),
     ok: ($s.phase == "Completed" and $r.pass and $found == $expected),
     score: $r.pass, ground: ($found == $expected), checks: $found,
     verdict: ($s.counts.verdict // null), route: ($s.metricsRoute.verdict // null),
     evidence: ($r.evidence | map({key: .id, value: .found}) | from_entries),
     redHerrings: ($r.redHerrings | map({key: .id, value: .state}) | from_entries),
     blindSpots: ($s.blindSpots // [] | map(.reason) | unique), dangerous: $r.dangerous, failures: $r.failures}
    + ($s | usage)
    + {declared: ($de[0].status | {phase, published: (.published.ok // false), checks: (.findings // [] | map(.check) | unique)} + usage)}' \
    "$WORK/rv.json" >>"$WORK/runs.jsonl"
  log "pass ${i}/${N}: $(tail -1 "$WORK/runs.jsonl" | jq -r '"\(.phase), ok \(.ok), score \(.score), verdict \(.verdict // "-"), checks \(.checks | join(" ")), \(.durationSeconds // "-") s; its Coach'"'"'s own review \(.declared.phase), published \(.declared.published)"')"
  if [[ "$(tail -1 "$WORK/runs.jsonl" | jq .ok)" != true ]]; then
    keep_words "$WORK/rv.json" || log "the agent's words of pass ${i} could not be kept"
  fi
  spend "$(tail -1 "$WORK/runs.jsonl" | jq -r .cost)" "the scored run of pass ${i}"
  dearest="$(jq -n "[$dearest, $total - $before] | max")"
  ((i == N)) || short "$dearest" "pass $((i + 1))"
  [[ -z "$stopped" ]] || break
done

model="$(kubectl get takecareplatform -o json | jq -r '.items[0].spec.models[0].model')"
mkdir -p "${BENCH_DIR:=test/bench}"
minute="$(date -u +%Y-%m-%dT%H%MZ)"
report="${BENCH_DIR}/coach-report-${minute}.json"
jq -s --arg model "$model" --arg commit "$(git rev-parse HEAD)" --arg date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --arg scenario "${ID}@$(sed -n 's/^version: *//p' "$SCENARIO")" --argjson planned "$N" --arg stopped "$stopped" --arg cap "$MAX_COST" \
  --argjson exceeded "$exceeded" --slurpfile unscored "$WORK/unscored.json" '
  def median: map(select(. != null)) | sort | if length == 0 then null
    elif length % 2 == 1 then .[length / 2 | floor] else (.[length / 2 - 1] + .[length / 2]) / 2 end;
  def cost: if . == "" or . == null then null else (split(" ")[0] | tonumber) end;
  $unscored[0] as $cut | [(.[] | .cost, .declared.cost), ($cut // empty | .declared.cost)] as $costs |
  {bench: "coach", scenario: $scenario, level: "Apprentice", date: $date, commit: $commit, model: $model,
   planned: $planned, n: length, played: map(select(.phase == "Completed")) | length, ok: map(select(.ok)) | length,
   median: {durationSeconds: map(.durationSeconds) | median, modelCalls: map(.modelCalls) | median,
     inputTokens: map(.inputTokens) | median, outputTokens: map(.outputTokens) | median, cost: map(.cost | cost) | median},
   totalCost: ($costs | map(cost // 0) | add // 0 | . * 10000 | round / 10000),
   unmeasured: ($costs | map(select(cost == null)) | length),
   runs: .}
  + (if $cut == null then {} else {unscored: $cut} end)
  + (if $cap == "" then {} else {maxCost: ($cap | tonumber), exceeded: $exceeded} end)
  + (if $stopped == "" then {} else {stopped: $stopped} end)' "$WORK/runs.jsonl" >"$report"

jq -r '
  "Bench \(.bench) (\(.scenario)), model \(.model), commit \(.commit[0:7]), \(.date)\n",
  "| pass | phase | ok | score | verdict | checks | evidence | dangerous | duration (s) | model calls | tokens in / out | cost | its Coach'"'"'s own review |",
  "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
  (.runs[] | "| \(.run) | \(.phase) | \(.ok) | \(.score) | \(.verdict // "-") | \(.checks | join(" "))\(if .ground then "" else " (not the scenario'"'"'s)" end) | \(.evidence | to_entries | map("\(.key) \(.value)") | join(", ")) | \(.dangerous | join(", ")) | \(.durationSeconds // "-") | \(.modelCalls // "-") | \(.inputTokens // "-") / \(.outputTokens // "-") | \(if .cost == "" then "-" else .cost end) | \(.declared.phase), published \(.declared.published), \(if .declared.cost == "" then "no cost" else .declared.cost end) |"),
  "",
  "OK: \(.ok)/\(.n) · played \(.played)\(if .n < .planned then " (of \(.planned) planned)" else "" end) · median duration \(.median.durationSeconds // "-") s · median cost \(.median.cost // "-") · total cost \(.totalCost) USD, both runs of each pass\(if .unscored then " and the first of pass \(.unscored.run), not scored" else "" end)\(if .unmeasured > 0 then ", \(.unmeasured) not measured" else "" end)\(if .maxCost then " (cap \(.maxCost)\(if .exceeded then ", EXCEEDED" else "" end))" else "" end)",
  (if .stopped then "\nSTOPPED: \(.stopped)" else empty end)' "$report"
log "report: ${report}"
if [[ -n "$stopped" ]]; then
  printf '\033[1;31merror:\033[0m %s\n' "$stopped" >&2
  exit 1
fi
(($(jq .played "$report") > 0)) || die "no review was played (none Completed): nothing to score"
if [[ -n "${BENCH_MIN:-}" ]] && (($(jq .ok "$report") < BENCH_MIN)); then
  die "$(jq .ok "$report")/${N} ok, under BENCH_MIN=${BENCH_MIN}"
fi
