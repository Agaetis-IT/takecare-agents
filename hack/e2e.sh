#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The end-to-end test (spec 04): the demo on k3d with the fake model
# provider and the fake Slack, then the complete Doc path on the incident:
# the alert, one investigation Completed, the diagnosis published to the
# on-call channel and checked against a golden, the usage measured, the
# trace in Jaeger, and nothing served but the fixtures. Every check prints
# PASS or FAIL and the run asserts their total.
# Usage: hack/e2e.sh [run|fakes|record|status|down]   (run keeps the cluster
# for inspection and needs a fresh one: make e2e-down before running it
# again; fakes redeploys the fakes and their fixtures; record replaces the
# fixtures with a real model's conversation; status prints what a failed run
# needs, for CI)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
set -a
# shellcheck disable=SC1091
source hack/versions.env
# shellcheck source=hack/local-tags.sh
source hack/local-tags.sh
# shellcheck source=hack/run-window.sh
source hack/run-window.sh
# shellcheck source=hack/mecano-agent.sh
source hack/mecano-agent.sh
set +a

NS=takecare-system
E2E_NS=takecare-e2e
export KUBECONFIG="${PWD}/bin/takecare-demo.kubeconfig"
export DEMO_IMAGES=build DEMO_VALUES=test/e2e/values-e2e.yaml
# A real key, for `record` only, read before the placeholders below: from
# the environment; record reads .env itself. Never printed, never given to
# the demo's gateway.
REAL_MODEL_API_KEY="${TAKECARE_MODEL_API_KEY:-}"
# Placeholders: the fake provider ignores the key, the fake Slack accepts
# this token only. Nothing here is a credential, and .env is not read again.
# EAST_URL is the workload cluster east's MCP endpoint (test/e2e/east.yaml).
EAST_URL=https://takecare-cluster.takecare-east.svc:8443/mcp
# UNLISTED is a knowledge connector the equipment list does not name: the
# runbooks corpus add-on again, by URL (spec 18 §7.2).
UNLISTED=e2e-unlisted

# tools_pinned prints each connector's tool-set digest and ToolsPinned
# condition: why a wait for a digest failed (spec 18 §3.2).
tools_pinned() {
  kubectl -n "$NS" get takecareconnectors \
    -o jsonpath='{range .items[*]}{.metadata.name}: digest "{.status.toolsDigest}", ToolsPinned={.status.conditions[?(@.type=="ToolsPinned")].status} {.status.conditions[?(@.type=="ToolsPinned")].reason}: {.status.conditions[?(@.type=="ToolsPinned")].message}{"\n"}{end}' | cut -c1-600
}

# equipment_live writes bin/demo/digests.yaml: the repository's digests
# file with the add-ons' tool-set digests of this run's cluster, what
# `make equipment-digests` writes, once every add-on connector has one.
equipment_live() {
  cp config/equipment/digests.yaml bin/demo/digests.yaml
  go build -o bin/equipmentdigests ./hack/equipmentdigests || return 1
  for _ in $(seq 36); do
    kubectl -n "$NS" get takecareconnectors -o json >bin/demo/connectors.json
    bin/equipmentdigests -file bin/demo/digests.yaml -addons bin/demo/connectors.json 2>bin/demo/equipmentdigests.err && return 0
    sleep 5
  done
  cat bin/demo/equipmentdigests.err
  tools_pinned
  return 1
}

# digests_match fails when config/equipment/digests.yaml does not hold the
# demo add-ons' live tool-set digests, printing what `make
# equipment-digests` writes from this run's cluster: the file to commit
# (spec 18 §7.2, §7.3).
digests_match() {
  equipment_live || return 1
  diff -u config/equipment/digests.yaml bin/demo/digests.yaml && return 0
  echo "make equipment-digests writes, from this run's cluster:"
  cat bin/demo/digests.yaml
  return 1
}

# equipment_list FILE prints the equipment list in Enforce that names
# FILE's add-ons and instruction sets, and the workload cluster east by its
# URL with its live tool-set digest: east is no add-on, so the file has no
# digest of it.
equipment_list() {
  local east=""
  for _ in $(seq 36); do
    east="$(kubectl -n "$NS" get takecareconnector east -o jsonpath='{.status.toolsDigest}')"
    [[ -n "$east" ]] && break
    sleep 5
  done
  # On stderr: the list is this function's output.
  [[ -n "$east" ]] || { echo "the connector east has no tool-set digest:"; tools_pinned || true; } >&2
  printf 'apiVersion: takecare.agaetis.fr/v1alpha1\nkind: TakeCareEquipmentList\nmetadata:\n  name: main\nspec:\n  enforcement: Enforce\n  mcpServers:\n'
  awk '/^addons:/ {a = 1; next} /^[a-z]/ {a = 0} a && NF == 2 {sub(":", "", $1); printf "    - { name: %s, addon: %s, toolsDigests: [\"%s\"] }\n", $1, $1, $2}' "$1"
  printf '    - { name: east, url: "%s", toolsDigests: ["%s"] }\n' "$EAST_URL" "$east"
  printf '  instructions:\n'
  awk '/^instructions:/ {a = 1; next} /^[a-z]/ {a = 0} a && NF == 2 {sub(":", "", $1); printf "    - { role: %s, digests: [\"%s\"] }\n", $1, $2}' "$1"
}

# equipped prints each role's name and its Equipped reason.
equipped() {
  kubectl -n "$NS" get takecaredocs,takecarekines,takecaremecanos,takecareguides,takecareintendants \
    -o jsonpath='{range .items[*]}{.kind}/{.metadata.name}={.status.conditions[?(@.type=="Equipped")].reason} {end}'
}

# all_equipped waits until the list is Ready, the platform says Enforce
# and every role is Equipped.
all_equipped() {
  local roles="" other
  for _ in $(seq 36); do
    roles="$(equipped)"
    other="$(tr ' ' '\n' <<<"$roles" | sed '/^$/d' | grep -vE '=Equipped$' || true)"
    if [[ "$(kubectl get takecareequipmentlist main -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" == True &&
      "$(kubectl get takecareplatform main -o jsonpath='{.status.conditions[?(@.type=="EquipmentList")].status} {.status.conditions[?(@.type=="EquipmentList")].reason}')" == 'True Enforce' &&
      -n "$roles" && -z "$other" ]]; then
      return 0
    fi
    sleep 5
  done
  echo "list: $(kubectl get takecareequipmentlist main -o jsonpath='{.status.conditions}'); roles: ${roles}"
  return 1
}

# equipment_enforce checks the repository's digests file against the live
# add-ons, then applies the list in Enforce (spec 18 §7.2): built from the
# file, or, when the file did not match (the run has failed already), from
# the live digests, so that the checks after it still say something.
equipment_enforce() {
  check "config/equipment/digests.yaml holds the demo add-ons' live tool-set digests (spec 18 §7.2, §7.3)" digests_match
  local src=config/equipment/digests.yaml
  if [[ -s bin/demo/digests.yaml ]] && ! cmp -s "$src" bin/demo/digests.yaml; then src=bin/demo/digests.yaml; fi
  equipment_list "$src" | kubectl apply -f - >/dev/null
  check "the equipment list in Enforce is Ready, the platform says Enforce, every role is Equipped (spec 18 §5.5)" all_equipped
}

# doc_equipped prints the demo Doc's Equipped condition as
# "status reason: message".
doc_equipped() {
  kubectl -n "$NS" get takecaredoc doc -o jsonpath='{.status.conditions[?(@.type=="Equipped")].status} {.status.conditions[?(@.type=="Equipped")].reason}: {.status.conditions[?(@.type=="Equipped")].message}'
}

# doc_events REASON counts the demo Doc's events of a reason.
doc_events() {
  kubectl -n "$NS" get events --field-selector "reason=$1,involvedObject.kind=TakeCareDoc,involvedObject.name=doc" -o name | wc -l | tr -d ' '
}

# unlisted_bound binds UNLISTED to the demo Doc and checks that the list
# leaves it out (spec 18 §5.3, §7.2): the masked alert's run after it
# completes on the Doc's other connectors.
unlisted_bound() {
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata:
  name: ${UNLISTED}
  namespace: ${NS}
spec:
  types: [knowledge]
  description: The runbooks again, by URL; not in the equipment list
  mcp:
    url: http://takecare-addon-corpus-runbooks.${NS}.svc:8080/mcp
YAML
  kubectl -n "$NS" patch takecaredoc doc --type=json -p "[{\"op\":\"add\",\"path\":\"/spec/connectors/knowledge/-\",\"value\":\"${UNLISTED}\"}]" >/dev/null
  check "a knowledge connector not listed, bound to the Doc: Equipped False NotListed, one EquipmentRefused event (spec 18 §7.2)" \
    bash -c "$(declare -f doc_equipped doc_events); NS=$NS; for _ in \$(seq 36); do [[ \$(doc_equipped) == 'False EquipmentRefused: mcpServer ${UNLISTED}: NotListed' && \$(doc_events EquipmentRefused) == 1 ]] && exit 0; sleep 5; done; echo \"Equipped: \$(doc_equipped); events: \$(doc_events EquipmentRefused)\"; exit 1"
  check "the Doc's route to it is absent from the gateway and its agent is not given it (spec 18 §5.3)" \
    bash -c "! kubectl -n $NS get httproute role-doc-3-doc-mcp-${#UNLISTED}-${UNLISTED} >/dev/null 2>&1 && ! kubectl -n $NS get agentgatewaypolicy role-doc-3-doc-mcp-${#UNLISTED}-${UNLISTED} >/dev/null 2>&1 && [[ \$(kubectl -n kagent get agent takecare-doc-doc -o jsonpath='{.spec.declarative.tools[*].mcpServer.name}') != *${UNLISTED}* ]]"
}

# unlisted_unbound unbinds UNLISTED and deletes it, before the Intendant's
# survey, whose inventory golden lists the connectors: the Doc is equipped
# again and says so once.
unlisted_unbound() {
  local i
  i="$(kubectl -n "$NS" get takecaredoc doc -o json | jq --arg n "$UNLISTED" '.spec.connectors.knowledge | index($n)')"
  kubectl -n "$NS" patch takecaredoc doc --type=json -p "[{\"op\":\"remove\",\"path\":\"/spec/connectors/knowledge/${i}\"}]" >/dev/null
  kubectl -n "$NS" delete takecareconnector "$UNLISTED" --wait >/dev/null
  check "unbound, the Doc is Equipped again with one EquipmentAccepted event (spec 18 §5.5)" \
    bash -c "$(declare -f doc_equipped doc_events); NS=$NS; for _ in \$(seq 36); do [[ \$(doc_equipped) == 'True Equipped: '* && \$(doc_events EquipmentAccepted) == 1 ]] && exit 0; sleep 5; done; echo \"Equipped: \$(doc_equipped); events: \$(doc_events EquipmentAccepted)\"; exit 1"
}

# equipment_add_proposed PHASE DIGEST checks that the survey e2e-equipment
# Completed and that its equipment ConfigMap holds exactly one Add of
# UNLISTED carrying DIGEST; otherwise it prints what it saw: the survey's
# start, engine task and conditions, the connector's digest and
# conditions, the survey's equipment status and its ConfigMap's proposals.
equipment_add_proposed() {
  local cm
  cm="$(kubectl -n "$NS" get configmap survey-e2e-equipment-equipment -o json 2>&1)"
  if [[ "$1" == Completed && -n "$2" ]] &&
    jq -e --arg n "$UNLISTED" --arg d "$2" '[.data | to_entries[] | select(.key != "toolsets") | .value
      | select(test("(^|\n)action: Add") and test("(^|\n)kind: McpServer") and test("(^|\n)name: " + $n + "(\n|$)") and contains($d))] | length == 1' \
      <<<"$cm" >/dev/null 2>&1; then
    return 0
  fi
  echo "survey phase: ${1:-not ended within its bound}; connector digest when the survey started: ${2:-none}"
  # The survey's run: its start, its engine task and its conditions.
  kubectl -n "$NS" get takecaresurvey e2e-equipment -o json |
    jq -c '.status // {} | {startedAt, engine, conditions: [.conditions[]? | {type, status, reason, message, lastTransitionTime}]}' | cut -c1-2000
  kubectl -n "$NS" get takecareconnector "$UNLISTED" \
    -o jsonpath='connector now: digest {.status.toolsDigest}{"\n"}{range .status.conditions[*]}  {.type}={.status} {.reason}: {.message}{"\n"}{end}' | cut -c1-300
  kubectl -n "$NS" get takecaresurvey e2e-equipment -o jsonpath='{.status.equipmentProposals}{"\n"}{.status.layers}{"\n"}' | cut -c1-2000
  jq -r '.data // {} | to_entries[] | select(.key != "toolsets") | "--- \(.key)\n\(.value)"' <<<"$cm" 2>/dev/null | head -60 || echo "$cm" | head -5
  return 1
}

# equipment_review is the e2e's step 3 of spec 18 §7.2: a connector the
# list does not name, bound to no role, a survey proposes its Add with its
# digest (spec 18 §6.1), and `takecare review` writes the survey's
# equipment proposals into a copy of the applied list, which `takecare
# validate --equipment` accepts. The equipment proposals' ids are
# accepted, not `all`: the survey's Map proposals do not apply to the
# empty Map directory of this check. An Update whose entry is full is
# never accepted. The connector calls the map add-on by URL: the corpus
# servers stop answering once intendant() has deleted the TakeCareDemo,
# until kine_review applies it again. It takes a name of its own, not the
# one unlisted_unbound deleted a little before.
equipment_review() {
  log "the Intendant's equipment proposals and takecare review --equipment-file"
  local UNLISTED="${UNLISTED}-again"
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata:
  name: ${UNLISTED}
  namespace: ${NS}
spec:
  types: [knowledge]
  description: The Map again, by URL; not in the equipment list
  mcp:
    url: http://takecare-addon-map.${NS}.svc:8080/mcp
YAML
  local digest="" phase dir=bin/demo/review src=config/equipment/digests.yaml
  for _ in $(seq 60); do
    digest="$(kubectl -n "$NS" get takecareconnector "$UNLISTED" -o jsonpath='{.status.toolsDigest}')"
    [[ -n "$digest" ]] && break
    sleep 5
  done
  phase="$(survey e2e-equipment intendant "$SURVEY_BOUND")"
  check "a survey proposes the Add of a connector the list does not name, with its tool-set digest, in its own ConfigMap (spec 18 §6.1, AC 7)" \
    bash -c "$(declare -f equipment_add_proposed); NS=$NS UNLISTED=$UNLISTED; equipment_add_proposed '$phase' '$digest'"
  rm -rf "$dir" && mkdir -p "$dir/map"
  if [[ -s bin/demo/digests.yaml ]] && ! cmp -s "$src" bin/demo/digests.yaml; then src=bin/demo/digests.yaml; fi
  equipment_list "$src" >"$dir/equipment.yaml"
  # No ConfigMap (a survey that did not Complete): no ids, and the check
  # below fails on its own instead of ending the run here.
  local ids=""
  ids="$(kubectl -n "$NS" get configmap survey-e2e-equipment-equipment -o json |
    jq -r '[.data | to_entries[] | select(.key != "toolsets")
      | select((.value | test("(^|\n)action: Update") and (test("(^|\n)entry:") | not)) | not) | .key] | join(",")')" || ids=""
  go build -o bin/takecare ./cmd/takecare
  check "takecare review --equipment-file writes the accepted equipment proposals, which takecare validate --equipment accepts; nothing pushed (spec 18 §6.2, AC 8)" \
    bash -c "bin/takecare review --namespace $NS --survey e2e-equipment --accept '$ids' --no-commit --map-dir $dir/map --state-dir $dir/state --equipment-file $dir/equipment.yaml >$dir/review.out 2>&1 &&
      grep -q 'name: $UNLISTED' $dir/equipment.yaml && grep -qF '$digest' $dir/equipment.yaml && bin/takecare validate --equipment $dir/equipment.yaml || { echo \"accepted: $ids\"; cat $dir/review.out; tail -30 $dir/equipment.yaml; exit 1; }"
  kubectl -n "$NS" delete takecareconnector "$UNLISTED" --wait >/dev/null
  intendant_idle || true
}

export DEMO_NO_DOTENV=1
export TAKECARE_MODEL_API_KEY=e2e-placeholder TAKECARE_SLACK_BOT_TOKEN=xoxb-e2e-fake
export TAKECARE_SLACK_ONCALL_CHANNEL=C0E2EONCALL TAKECARE_SLACK_REVIEW_CHANNEL=C0E2EREVIEW
CHECKS_EXPECTED=119
# The Rope's private CA, the Guide's test issuer and its key, made at each
# run under bin/ (rope_tls, guide_turn), never in the repository.
ROPE_DIR="${PWD}/bin/demo/rope"
ROPE_HOST=rope.e2e.test
ROPE_ISSUER_HOST=e2e-rope-issuer.takecare-e2e.svc.cluster.local
ROPE_ISSUER="https://${ROPE_ISSUER_HOST}:8443"
FIXTURES=test/fakellm/testdata/e2e

log() { printf '\033[1;34m==>\033[0m %s %s\n' "$(date +%H:%M:%S)" "$*"; }
checks=0 failed=0
check() { # NAME COMMAND...
  local name="$1"; shift
  checks=$((checks + 1))
  if "$@"; then printf 'PASS  %s\n' "$name"; else printf 'FAIL  %s\n' "$name"; failed=$((failed + 1)); fi
}

# fixture_usage NAME prints a fake-model fixture's tokens and calls as the
# usage records them: input, output, calls. One fixture per role, so each
# role's usage is checked against its own (spec 02 §5).
fixture_usage() {
  jq -r '[.exchanges[].response.usage] | "\(map(.prompt_tokens) | add) \(map(.completion_tokens) | add) \(length)"' "$FIXTURES/$1.json"
}

# SURVEY_BOUND is a survey's own bound, in seconds from its start: the
# agent pass's timeout (intendant.DefaultPassTimeout, 10 min; the engine
# gets 90% of it) and the wait for the agent's current rendering
# (runs.DefaultAgentWait, 2 min). A survey still Running past it is stuck,
# not slow.
SURVEY_BOUND=$((10 * 60 + 2 * 60))

# survey NAME INTENDANT [BOUND] creates a survey by hand and prints its
# phase once it has ended. Without BOUND it waits 5 min; with it, BOUND
# seconds from the survey's start (5 min to start), so the phase printed
# is its real outcome. An empty phase: it had not ended.
survey() {
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: {name: $1, namespace: $NS}
spec:
  intendantRef: {kind: TakeCareIntendant, name: $2}
EOF
  local phase="" bound="${3:-}" left last="" i
  [[ -z "$bound" ]] || log "survey $1: waiting up to ${bound}s from its start, its own bound" >&2
  for ((i = 1; ; i++)); do
    phase="$(kubectl -n "$NS" get takecaresurvey "$1" -o jsonpath='{.status.phase}')"
    [[ "$phase" =~ ^(Completed|Failed|Dropped)$ ]] && break
    left=""
    if [[ -n "$bound" ]]; then
      left="$(kubectl -n "$NS" get takecaresurvey "$1" -o json |
        jq -r --argjson b "$bound" '.status.startedAt // empty | fromdateiso8601 + $b - now | floor')"
      # A failed read keeps counting down from the last one.
      [[ -n "$left" || -z "$last" ]] || left=$((last - 5))
      last="$left"
    fi
    if [[ -n "$left" ]]; then
      ((left > 0)) || break
    elif ((i >= 60)); then
      break
    fi
    sleep 5
  done
  printf '%s\n' "$phase"
}

# proposals SURVEY prints a survey's record as the golden holds it: each
# layer's counts from its status, then each proposal of its ConfigMap as
# `action key id`, sorted, then its inventory's items, sorted.
proposals() {
  kubectl -n "$NS" get takecaresurvey "$1" \
    -o jsonpath='{range .status.layers[*]}layer {.name} seen={.seen} matched={.matched} proposed={.proposed}{"\n"}{end}'
  kubectl -n "$NS" get configmap "survey-$1-proposals" -o json | jq -r '.data | to_entries[]
    | "\(.value | capture("(^|\n)action: (?<a>\\S+)").a) \(.value | capture("(^|\n)key: (?<k>\\S+)").k) \(.key)"' | sort
  # The inventory (spec 10 §8): agents by name, connectors with their tools.
  kubectl -n "$NS" get takecaresurvey "$1" -o json | jq -r '.status.inventory.items // [] | .[]
    | if .kind == "Agent" then "inventory agent \(.namespace)/\(.name)" else "inventory connector \(.namespace)/\(.name) tools=\(.tools)" end' | sort
}

# intendant_idle waits until no survey of the demo Intendant is queued or
# running: its agent pass calls the model, and the incident starts after it.
intendant_idle() {
  log "waiting for the Intendant's surveys to end"
  local busy
  for _ in $(seq 120); do
    busy="$(kubectl -n "$NS" get takecaresurveys -o jsonpath='{range .items[*]}{.status.phase}{"\n"}{end}' | grep -cE '^(Queued|Running)?$' || true)"
    [[ "$busy" == 0 ]] && return 0
    sleep 5
  done
  echo "the Intendant's surveys did not end" >&2
  return 1
}

# operator_not_forbidden fails when the operator's log has a line saying
# the API server refused it something, and prints the count and the first
# lines: its rights are part of the release.
operator_not_forbidden() {
  local lines
  lines="$(kubectl -n "$NS" logs deploy/takecare-operator 2>/dev/null | grep -i forbidden || true)"
  [[ -z "$lines" ]] && return 0
  echo "$(wc -l <<<"$lines" | tr -d ' ') forbidden lines in the operator's log, the first:" >&2
  head -3 <<<"$lines" | cut -c1-300 >&2
  return 1
}

# resumed restarts the operator after a stop that left a survey Running and
# a Completed survey without its publication, and checks that it takes both
# up (spec 10 §4, §6): the survey is run again to its end, the digest is
# published. The operator is scaled to 0 first, so both states are made by
# hand, not raced.
resumed() {
  log "restarting the operator after a stop (the surveys' resume)"
  check "the operator's log has no forbidden line before the restart" operator_not_forbidden
  # The restart replaces the operator's pod: its log is kept for the dump.
  mkdir -p bin/demo
  kubectl -n "$NS" logs deploy/takecare-operator --timestamps --tail=5000 >bin/demo/operator-before-restart.log 2>&1 || true
  kubectl -n "$NS" scale deploy/takecare-operator --replicas=0 >/dev/null
  kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/component=operator --timeout=120s >/dev/null 2>&1 || true
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: {name: e2e-resume, namespace: $NS}
spec:
  intendantRef: {kind: TakeCareIntendant, name: intendant}
YAML
  kubectl -n "$NS" patch takecaresurvey e2e-resume --subresource=status --type=merge \
    -p "{\"status\":{\"phase\":\"Running\",\"attempts\":1,\"startedAt\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}}" >/dev/null
  kubectl -n "$NS" patch takecaresurvey e2e-first --subresource=status --type=json -p '[{"op":"remove","path":"/status/published"}]' >/dev/null
  kubectl -n "$NS" scale deploy/takecare-operator --replicas=1 >/dev/null
  kubectl -n "$NS" rollout status deploy/takecare-operator --timeout=180s >/dev/null
  local phase=""
  for _ in $(seq 60); do
    phase="$(kubectl -n "$NS" get takecaresurvey e2e-resume -o jsonpath='{.status.phase}')"
    [[ "$phase" =~ ^(Completed|Failed)$ ]] && break
    sleep 5
  done
  check "a survey a stopped operator left Running is run again to its end after the restart (spec 10 §4)" test "$phase" = Completed
  check "a Completed survey whose digest was not recorded is published after the restart (spec 10 §6)" \
    bash -c "for _ in \$(seq 30); do [[ -n \"\$(kubectl -n $NS get takecaresurvey e2e-first -o jsonpath='{.status.published}')\" ]] && exit 0; sleep 2; done; exit 1"
  check "the operator's log has no forbidden line after the restart" operator_not_forbidden
}

# intendant checks the demo's Intendant (spec 10 §11): its survey against
# the golden, a scope nothing reads as a blind spot, and a removal.
intendant() {
  log "surveying the demo with the demo Intendant"
  check "the demo Intendant is Ready, its connectors bound (spec 10)" \
    bash -c "[[ \$(kubectl -n $NS get takecareintendant intendant -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True ]]"
  # The demo's Pisteur (spec 13 §13.6.5): its sweeps complete, the
  # scenery's namespace read through the demo's kubernetes connector.
  check "the demo Pisteur's sweeps complete: Swept=True (spec 13, criterion 29)" \
    bash -c "[[ \$(kubectl get takecarepisteur main -o jsonpath='{.status.conditions[?(@.type==\"Swept\")].status}') == True ]]"
  # The demo's model cap (values-demo.yaml): one budget on each role's
  # route to the default model, the Doc's and the Intendant's, accepted by
  # the gateway (spec 09 §4).
  local route
  for route in role-doc-3-doc-model-7-default role-intendant-9-intendant-model-7-default; do
    check "the demo's model cap on ${route} is accepted by the gateway" \
      bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n $NS get agentgatewaypolicy ranger-cap-${route} -o jsonpath='{.status.ancestors[0].conditions[?(@.type==\"Accepted\")].status}' 2>/dev/null) == True ]] && exit 0; sleep 2; done; exit 1"
  done
  local phase
  phase="$(survey e2e-first intendant)"
  check "a survey by hand of the demo Completes (spec 10 §4)" test "$phase" = Completed
  check "its proposals are the golden's: the demo ground's known difference with the demo Map (spec 10 AC 1)" \
    diff -u test/e2e/intendant-proposals.golden <(proposals e2e-first)
  # The Intendant's Bib (spec 16 §17.1, lot B2, AC 7): its EngineReady
  # Ready, not BibPending; the last survey below reports its agent in force.
  check "the demo Intendant's Bib is in force: EngineReady Ready (spec 16 §17.1)" \
    bash -c "for _ in \$(seq 60); do [[ \$(kubectl -n $NS get takecareintendant intendant -o jsonpath='{.status.conditions[?(@.type==\"EngineReady\")].reason}') == Ready ]] && exit 0; sleep 5; done; exit 1"
  local want
  want="$(fixture_usage intendant-pass)"
  check "its agent pass's usage is its own route's, exactly the fixture's (${want}) (spec 10 §5)" \
    bash -c "[[ \"\$(kubectl -n $NS get takecaresurvey e2e-first -o jsonpath='{.status.usage.inputTokens} {.status.usage.outputTokens} {.status.usage.modelCalls}')\" == '$want' ]]"
  check "its ConfigMap holds every proposal the status counts (spec 10 §7)" \
    bash -c "[[ \$(kubectl -n $NS get configmap survey-e2e-first-proposals -o json | jq '.data | length') == \$(kubectl -n $NS get takecaresurvey e2e-first -o jsonpath='{.status.proposalCounts.total}') ]]"
  # The digest is posted after the survey ends, in its own goroutine.
  for _ in $(seq 30); do
    [[ -n "$(kubectl -n "$NS" get takecaresurvey e2e-first -o jsonpath='{.status.published}')" ]] && break
    sleep 2
  done
  fake_get fake-slack /messages >bin/demo/slack-digest.json
  # A digest is posted only when the proposals changed: e2e-first's own,
  # or the earlier survey's whose proposals it repeats, which its status
  # names.
  local reason shown same="status only: the same proposals as survey "
  reason="$(kubectl -n "$NS" get takecaresurvey e2e-first -o jsonpath='{.status.published.reason}')"
  case "$reason" in
    "") shown=e2e-first ;;
    "$same"*) shown="${reason#"$same"}" ;;
    *) shown="" ;;
  esac
  check "the digest of e2e-first's proposals reached the review channel once, keys and counts only, matching the golden (spec 10 §6)" \
    env E2E_SLACK_MESSAGES="${PWD}/bin/demo/slack-digest.json" E2E_REVIEW_CHANNEL="$TAKECARE_SLACK_REVIEW_CHANNEL" E2E_SURVEY="$shown" \
    go test -tags e2e -count=1 ./test/e2e/ -run 'TestSlackDigest$'
  check "a digest is posted only when the proposals changed: one per survey published, none repeating the one before (spec 10 §6)" \
    env E2E_SLACK_MESSAGES="${PWD}/bin/demo/slack-digest.json" E2E_REVIEW_CHANNEL="$TAKECARE_SLACK_REVIEW_CHANNEL" \
    E2E_POSTED="$(kubectl -n "$NS" get takecaresurveys -o json | jq -r '[.items[] | select(.status.published.ok == true and (.status.published.reason // "") == "") | .metadata.name] | join(" ")')" \
    go test -tags e2e -count=1 ./test/e2e/ -run 'TestSlackDigestsOnChange$'

  # A scope no connector reads, in the e2e only: kube-public.
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareIntendant
metadata: {name: e2e-blind, namespace: $NS}
spec:
  level: Practitioner
  scope: {namespaces: [kube-public]}
  connectors: {map: [map], cluster: [kubernetes]}
EOF
  phase="$(survey e2e-blind-1 e2e-blind)"
  check "a namespace no connector reads is a blind spot of the survey, with its reason (spec 10 AC 5)" \
    bash -c "[[ '$phase' == Completed ]] && kubectl -n $NS get takecaresurvey e2e-blind-1 -o jsonpath='{range .status.blindSpots[*]}{.reason} {.entity} {.message}{\"\n\"}{end}' | grep -qE '^[A-Za-z]+ .*kube-public'"
  kubectl -n "$NS" delete takecareintendant e2e-blind --wait=false >/dev/null

  # Deleting the TakeCareDemo removes its scenery, the app's Deployment
  # among it; the Map still has compute/billing-api.
  kubectl -n "$NS" delete takecaredemo demo --timeout=120s >/dev/null
  phase="$(survey e2e-removed intendant)"
  local removed
  removed="$(kubectl -n "$NS" get configmap survey-e2e-removed-proposals -o json 2>/dev/null |
    jq -r '.data[] | select(test("(^|\n)action: Remove") and test("(^|\n)key: compute/billing-api"))')"
  check "a Deployment deleted from the scenery gives its removal proposal (spec 10 AC 4)" \
    bash -c "[[ '$phase' == Completed && -n \"\$1\" ]]" _ "$removed"
  check "the removal's entry is the Map's, unchanged: validated, its dates kept (spec 10 AC 4)" \
    bash -c "grep -q 'status: validated' <<<\"\$1\" && grep -q 'lastValidated: .*2026-11-05' <<<\"\$1\"" _ "$removed"
  check "that survey reports the Intendant's agent InForce, with its subject (spec 16 §17.1, AC 7)" \
    bash -c "kubectl -n $NS get takecaresurvey e2e-removed -o json | jq -e '[.status.inventory.items[]? | select(.kind == \"Agent\" and .name == \"takecare-intendant-intendant\" and .bib == \"InForce\" and .subject == \"system:serviceaccount:kagent:takecare-intendant-intendant\")] | length == 1' >/dev/null"
}

# fakes builds the fakes' images, imports them and deploys them with their
# fixtures and token, before the charts: the report server is ready only
# once the fake Slack answers auth.test.
fakes() {
  local tag
  tag="$(fakes_tag)"
  log "building and importing the fakes (${tag})"
  make docker-build-e2e VERSION="$tag" LOCAL_LABELS="--label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash=${tag#local-}" >/dev/null
  # Direct mode: in k3d's default tools-node mode the nodes may not find
  # the tarball and k3d still exits 0 (hack/preload-images.sh import).
  k3d image import --mode direct -c takecare-demo "${IMAGE_REGISTRY}/takecare-agents-fake-llm:${tag}" "${IMAGE_REGISTRY}/takecare-agents-fake-slack:${tag}" >/dev/null
  kubectl get namespace "$E2E_NS" >/dev/null 2>&1 || kubectl create namespace "$E2E_NS" >/dev/null
  printf '%s' "$TAKECARE_SLACK_BOT_TOKEN" | kubectl -n "$E2E_NS" create secret generic fake-slack-token \
    --from-file=token=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$E2E_NS" create configmap fake-llm-fixtures --from-file="$FIXTURES"/ \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  sed "s/:TAG$/:${tag}/" test/e2e/fakes.yaml | kubectl apply -f - >/dev/null
  kubectl -n "$E2E_NS" rollout restart deployment/fake-llm >/dev/null
  kubectl -n "$E2E_NS" rollout status deployment/fake-llm deployment/fake-slack --timeout=180s >/dev/null
}

# fake_get SERVICE PATH: a GET on a fake, through a port-forward (which
# its ingress policy does not apply to).
fake_get() {
  kubectl -n "$E2E_NS" port-forward "svc/$1" 18999:8080 >/dev/null 2>&1 &
  local pf=$!
  sleep 2
  curl -s "http://localhost:18999$2" || true
  kill "$pf" 2>/dev/null || true
}

# workload_cluster installs the takecare-cluster chart in takecare-east as
# the cluster east (ADR 0016), with a CA, the front's certificate and the
# administration cluster's client certificate made here (in a temporary
# directory, never kept), and registers it with test/e2e/east.yaml.
workload_cluster() {
  local ens=takecare-east host=takecare-cluster.takecare-east.svc dir
  dir="$(mktemp -d)"
  log "the workload cluster east (takecare-cluster in ${ens})"
  (
    cd "$dir"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 1 -subj /CN=e2e-ca -out ca.crt
    leaf() { # NAME SAN USAGE
      openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out "$1.key"
      openssl req -new -key "$1.key" -sha256 -subj "/CN=$1" -out "$1.csr"
      printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%s\n' "$2" "$3" >"$1.ext"
      openssl x509 -req -in "$1.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 1 -sha256 -extfile "$1.ext" -out "$1.crt"
    }
    leaf front "$host" serverAuth
    leaf admin admin.e2e.internal clientAuth
  ) >/dev/null 2>&1
  kubectl create namespace "$ens" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$ens" create secret tls front-tls --cert="$dir/front.crt" --key="$dir/front.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$ens" create secret generic front-client-ca --from-file=ca.crt="$dir/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" create secret generic east-ca --from-file=ca.crt="$dir/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" create secret tls east-client --cert="$dir/admin.crt" --key="$dir/admin.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # East's Alertmanager token: the intake knows the cluster by it.
  openssl rand -hex 24 | tr -d '\n' | kubectl -n "$NS" create secret generic east-alerts --from-file=token=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  rm -rf "$dir"
  # k3s serves the API on 6443, the port the package's egress policy admits.
  bin/helm-"${HELM_VERSION}" upgrade --install takecare-cluster charts/takecare-cluster -n "$ens" \
    --set cluster.name=east --set 'cluster.namespaces={demo-apps}' --set service.type=ClusterIP --set apiServer.port=6443 \
    --set tls.secretName=front-tls --set tls.clientCASecretName=front-client-ca --set 'tls.clientNames={admin.e2e.internal}' \
    --set front.image.registry="$IMAGE_REGISTRY" --set front.image.tag="$(cat bin/demo/images)" --wait --timeout 3m >/dev/null
  kubectl apply -f test/e2e/east.yaml >/dev/null
}

# masked_alert posts, with the demo's token, an alert of another service
# of demo-apps (its own incident) whose description carries a card number
# and an email, and waits for its investigation to end: the same
# conversation shape, so the fixtures serve it.
MASKED_CARD="4111 1111 1111 1111" MASKED_EMAIL="oncall.e2e@example.com"
masked_alert() {
  kubectl -n "$NS" port-forward svc/takecare-alerts 18981:8080 >/dev/null 2>&1 &
  local pf=$! now
  sleep 3
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  curl -sf -o /dev/null -X POST -H @- -H 'Content-Type: application/json' http://localhost:18981/v1/alerts \
    --data-binary "{\"version\":\"4\",\"status\":\"firing\",\"alerts\":[{\"status\":\"firing\",\"fingerprint\":\"e2e-masked-1\",\"startsAt\":\"${now}\",\"labels\":{\"alertname\":\"HighErrorRate\",\"namespace\":\"demo-apps\",\"service\":\"e2e-masking\",\"severity\":\"critical\"},\"annotations\":{\"description\":\"Payments refused for card ${MASKED_CARD}; customer ${MASKED_EMAIL} reported it.\"}}]}" \
    <<<"Authorization: Bearer $(kubectl -n "$NS" get secret takecare-alerting -o jsonpath='{.data.token}' | base64 -d)" || log "the intake refused the masked alert"
  kill "$pf" 2>/dev/null || true
  wait "$pf" 2>/dev/null || true
  for _ in $(seq 60); do
    [[ "$(masked_phase)" =~ ^(Completed|Failed|TimedOut)$ ]] && break
    sleep 5
  done
}
masked_phase() {
  kubectl -n "$NS" get takecareinvestigations -o jsonpath='{range .items[?(@.spec.alert.service=="e2e-masking")]}{.status.phase}{end}'
}

# agent_server AGENT CONNECTOR prints the RemoteMCPServer the Agent names
# for a connector: <agent>-<render hash>-<connector> (issue #549). It fails
# when the Agent names none, or more than one.
agent_server() {
  local names
  names="$(kubectl -n kagent get agent "$1" -o jsonpath='{range .spec.declarative.tools[*]}{.mcpServer.name}{"\n"}{end}')" || return 1
  names="$(grep -xE "$1-[0-9a-f]{16}-$2" <<<"$names")" || return 1
  [[ "$names" != *$'\n'* ]] && printf '%s\n' "$names"
}
export -f agent_server

# tool_output_guards checks the Ranger's guards on what a tool returns
# (spec 09 §4), on the Doc's model route through the gateway, the fake
# model's /last showing what the provider received. The order of the
# entries is the guarantee: secret shapes masked whole first, then the PII
# mask, then the Reject. The samples are made up.
# doc_journal: the platform Gateway's access log carries the caller's
# identity on its journal lines (spec 09 §7, lot B3): the demo Doc's agent
# on its model and MCP paths, the operator on its A2A route's. The log is
# captured, then searched, never printed.
doc_journal() {
  local lines agent="system:serviceaccount:kagent:takecare-doc-doc" op="system:serviceaccount:${NS}:takecare-operator"
  lines="$(kubectl -n "$NS" logs -l gateway.networking.k8s.io/gateway-name=agentgateway-proxy --tail=-1 2>/dev/null || true)"
  journal_names "$agent" "/roles/${NS}/doc.doc/models/" <<<"$lines" &&
    journal_names "$agent" "/mcp/${NS}/doc.doc/" <<<"$lines" &&
    journal_names "$op" "/api/a2a/kagent/takecare-doc-doc/" <<<"$lines"
}

# journal_names WHO PATH: a journal line of the log on stdin names WHO as
# its caller on a request below PATH.
journal_names() {
  awk -v who="$1" -v path="$2" 'index($0, "takecare.journal") && index($0, "takecare.caller_identity") && index($0, who) && index($0, path) { found = 1 } END { exit !found }'
}

tool_output_guards() {
  kubectl -n "$NS" port-forward svc/agentgateway-proxy 18982:80 >/dev/null 2>&1 &
  local pf=$! up=false _
  for _ in $(seq 40); do
    if (exec 3<>/dev/tcp/127.0.0.1/18982) 2>/dev/null; then up=true; break; fi
    sleep 0.25
  done
  [[ "$up" == true ]] || echo "the gateway's port-forward never accepted a connection: the tool-output checks will fail" >&2
  local url=http://localhost:18982/roles/${NS}/doc.doc/models/default/v1/chat/completions bib
  # The Doc's model route takes its agent's Bib (ADR 0030): the calls
  # present that agent's token for the gateway's audience, as its sidecar
  # does.
  bib="$(kubectl -n kagent create token takecare-doc-doc --audience takecare-gateway --duration=1h)"
  # The made-up key is assembled, so that a secret scanner does not
  # read the sample as a leaked key.
  local begin='-----BEGIN RSA PRIVATE' end='-----END RSA PRIVATE'
  local key="${begin} KEY-----\nMIIEpAIBAAKCAQEAe2e\n${end} KEY-----"
  local cut="${begin} KEY-----\nMIIEpAIBAAKCAQEAe2e"
  call() { # ROLE CONTENT: one chat request; prints the HTTP status
    local msgs
    if [[ "$1" == tool ]]; then
      msgs='{"role":"user","content":"read the logs"},{"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"pods_log","arguments":"{}"}}]},{"role":"tool","tool_call_id":"t1","content":"'"$2"'"}'
    else
      msgs='{"role":"user","content":"'"$2"'"}'
    fi
    curl -s -o /dev/null -m 15 -w '%{http_code}' -H 'Content-Type: application/json' -H "Authorization: Bearer ${bib}" \
      -d '{"model":"default","messages":[{"role":"system","content":"e2e"},'"$msgs"']}' "$url"
  }
  local code
  # The dates and ids a tool returns must reach the provider as they are,
  # and its phone numbers masked: PhoneNumber is TakeCare's own patterns,
  # not agentgateway's builtin, which takes dates and ids for phone numbers
  # (spec 09 §4). The number is made up (a reserved French range). So is
  # the social security number, and an alert's activeAt keeps its
  # nanosecond fraction, which agentgateway's Ssn builtin took (ADR 0020).
  local kept='created 2026-11-05 at 2026-11-18T09:26:11Z event 2026-11-18 10:54:36.170424 incident INC-2024-0312 activeAt 2026-11-18 20:31:07.123456789 +0000 UTC'
  local phone='+33 1 23 45 67 89' ssn='123-45-6789'
  code="$(call tool "log: ${key} token xoxb-1234567890-abcdefghijkl card ${MASKED_CARD} mail ${MASKED_EMAIL} ${kept} on-call ${phone} end ssn ${ssn} done")"
  fake_get fake-llm /last >bin/demo/fakellm-tool.json
  # The call passes the gateway: the fake model, with no fixture for it,
  # answers 500 (a 000 is a port-forward not up, a 403 the Ranger).
  check "a tool output's private key, Slack token, card and email reach the provider masked whole, the call passing (spec 09 §4)" \
    bash -c "[[ $code == 500 ]] && t=\$(jq -r '.messages[-1].content' bin/demo/fakellm-tool.json) && [[ \$t == *'<masked>'* && \$t == *'<CREDIT_CARD>'* && \$t == *'<EMAIL_ADDRESS>'* && \$t != *PRIVATE* && \$t != *MIIEpA* && \$t != *1234567890* && \$t != *abcdefghijkl* && \$t != *'${MASKED_CARD}'* && \$t != *'${MASKED_EMAIL}'* ]]"
  check "a tool output's date, timestamp, event time, incident id and alert's activeAt reach the provider unchanged (spec 09 §4)" \
    bash -c "t=\$(jq -r '.messages[-1].content' bin/demo/fakellm-tool.json) && [[ \$t == *'${kept}'* && \$t != *'<PHONE_NUMBER>'* && \$t != *'<SSN>'* ]]"
  check "a tool output's phone number reaches the provider masked whole, by TakeCare's own pattern (spec 09 §4)" \
    bash -c "t=\$(jq -r '.messages[-1].content' bin/demo/fakellm-tool.json) && [[ \$t == *'on-call <masked> end'* && \$t != *'45 67 89'* ]]"
  check "a tool output's social security number reaches the provider masked whole, by TakeCare's own pattern (spec 09 §4)" \
    bash -c "t=\$(jq -r '.messages[-1].content' bin/demo/fakellm-tool.json) && [[ \$t == *'ssn <masked> done'* && \$t != *'45-6789'* ]]"
  code="$(call tool "log: ${cut}")"
  fake_get fake-llm /last >bin/demo/fakellm-cut.json
  check "a tool output's key cut before its END line is refused by the Ranger (403), the provider receiving nothing" \
    bash -c "[[ $code == 403 ]] && cmp -s bin/demo/fakellm-tool.json bin/demo/fakellm-cut.json"
  check "a private key in a user message is still refused by the Ranger (403)" \
    test "$(call user "${key}")" = 403
  kill "$pf" 2>/dev/null || true
  wait "$pf" 2>/dev/null || true
}

# east_alert posts HighErrorRate of demo-apps with east's token, once the
# Doc east cannot run (Practitioner without a report connector): its record
# waits Queued and the fake model sees nothing new.
east_alert() {
  kubectl -n "$NS" patch takecaredoc east --type=merge -p '{"spec":{"level":"Practitioner"}}' >/dev/null
  for _ in $(seq 24); do
    [[ "$(kubectl -n "$NS" get takecaredoc east -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')" == False ]] && break
    sleep 5
  done
  kubectl -n "$NS" port-forward svc/takecare-alerts 18980:8080 >/dev/null 2>&1 &
  local pf=$! now
  sleep 3
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  curl -sf -o /dev/null -X POST -H @- -H 'Content-Type: application/json' http://localhost:18980/v1/alerts \
    --data-binary "{\"version\":\"4\",\"status\":\"firing\",\"alerts\":[{\"status\":\"firing\",\"fingerprint\":\"e2e-east-1\",\"startsAt\":\"${now}\",\"labels\":{\"alertname\":\"HighErrorRate\",\"namespace\":\"demo-apps\",\"service\":\"billing-api\",\"severity\":\"critical\"},\"annotations\":{}}]}" \
    <<<"Authorization: Bearer $(kubectl -n "$NS" get secret east-alerts -o jsonpath='{.data.token}' | base64 -d)" || log "the intake refused east's alert"
  kill "$pf" 2>/dev/null || true
  wait "$pf" 2>/dev/null || true
  for _ in $(seq 12); do
    [[ -n "$(kubectl -n "$NS" get takecareinvestigations -l takecare.agaetis.fr/alert-cluster=east -o name)" ]] && break
    sleep 5
  done
}

run() {
  # The operator's log saved before its restart describes this run only: a
  # copy left by an earlier run must not reach this run's dump.
  rm -f bin/demo/operator-before-restart.log
  # A setup that fails (the cluster, the fakes, the install) is dumped
  # before anything else, as a failed check is.
  set -E
  trap 'd="$(hack/dump.sh "e2e: the setup failed" | tail -1)" && echo "dump: ${d}"; trap - ERR' ERR
  # Last, after the checks' line: whether the machine slept during the run.
  trap power_guard EXIT
  hack/demo.sh cluster
  # The Docker Hub images, pulled once on the host (hack/preload-images.sh).
  hack/preload-images.sh pull
  hack/preload-images.sh import takecare-demo
  fakes
  rope_tls
  # An image that cannot be pulled stops the install with its pod's events
  # instead of the ten minutes of --wait (hack/preload-images.sh watch);
  # either one failing fails the setup.
  hack/demo.sh up &
  local up_pid=$! watch_pid up_rc=0 watch_rc=0
  hack/preload-images.sh watch "$up_pid" &
  watch_pid=$!
  wait "$up_pid" || up_rc=$?
  wait "$watch_pid" || watch_rc=$?
  [[ "$up_rc" -eq 0 && "$watch_rc" -eq 0 ]] || { echo "the demo did not come up (demo.sh exit ${up_rc}, pull watch exit ${watch_rc})" >&2; false; }
  trap - ERR
  kubectl apply -f test/e2e/doc-ops.yaml >/dev/null
  # The demo Kiné (spec 11 §12) would review the run's investigations two
  # minutes after they complete, its model calls mixing with the checks
  # that read the fake model's last request: suspended until its own step,
  # last (kine_review).
  kubectl -n "$NS" patch takecarekine kine --type=merge -p '{"spec":{"suspend":true}}' >/dev/null
  # An Agent in the demo Intendant's scope, for its inventory: no pod.
  kubectl apply -f test/e2e/inventory-agent.yaml >/dev/null
  workload_cluster
  # The equipment list in Enforce, before the incident (spec 18 §7.2): the
  # Doc's investigation below completes with the add-ons as listed.
  equipment_enforce
  # A short ramp: the alert in about 2 minutes instead of 3.
  kubectl -n "$NS" patch takecaredemo demo --type=merge -p '{"spec":{"rampMinutes":2}}' >/dev/null
  # The patch restarts billing-api: wait for the status of the new
  # generation, not the Ready left by the previous one.
  local gen obs phase
  for _ in $(seq 36); do
    read -r gen obs phase < <(kubectl -n "$NS" get takecaredemo demo \
      -o jsonpath='{.metadata.generation} {.status.observedGeneration} {.status.phase}{"\n"}')
    [[ "$gen" == "$obs" && "$phase" == Ready ]] && break
    sleep 5
  done
  check "the Intendant's startup surveys ended before the incident" intendant_idle
  hack/demo.sh incident
  log "waiting for the Doc's investigation to complete"
  local inv=""
  for _ in $(seq 120); do
    inv="$(kubectl -n "$NS" get takecareinvestigations -l takecare.agaetis.fr/alert-namespace=demo-apps \
      -o jsonpath='{range .items[*]}{.metadata.name} {.status.phase}{"\n"}{end}' | awk '$2 ~ /^(Completed|Failed|TimedOut)$/ {print $1; exit}')"
    [[ -n "$inv" ]] && break
    sleep 5
  done
  local get="kubectl -n $NS get takecareinvestigation ${inv:-none} -o jsonpath"
  # A completed run is published once its usage is measured, one scrape
  # interval after it ends: the checks below read the published record.
  if [[ -n "$inv" ]]; then
    for _ in $(seq 24); do
      [[ -n "$(kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='{.status.published.connector}')" ]] && break
      sleep 5
    done
  fi
  check "connector map is Ready with its five read tools, none content (spec 08 §5)" \
    bash -c "[[ \$(kubectl -n $NS get takecareconnector map -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True && \$(kubectl -n $NS get takecareconnector map -o jsonpath='{range .status.tools[*]}{.name}={.class}{.content} {end}') == 'blast_radius=read entry=read map_at=read neighbours=read path=read ' ]]"
  # The history add-on (spec 11 §4) under its real Role, which envtest
  # cannot show: its pod is ready only once its cache listed and watched the
  # records through its egress policy (TCP 443 and 6443, no DNS; k3s
  # enforces NetworkPolicies), and the operator's guard checked its account.
  check "the history server is ready under its egress policy, TCP 443 and 6443 only (spec 11 §4)" \
    bash -c "[[ \$(kubectl -n $NS get networkpolicy takecare-addon-history-egress -o jsonpath='{.spec.egress[*].ports[*].port}') == '443 6443' && \$(kubectl -n $NS get deployment takecare-addon-history -o jsonpath='{.status.readyReplicas}') == 1 ]]"
  check "connector history is Ready with its six read tools, the three gets content (spec 11 §4, spec 12 §3)" \
    bash -c "[[ \$(kubectl -n $NS get takecareconnector history -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True && \$(kubectl -n $NS get takecareconnector history -o jsonpath='{range .status.tools[*]}{.name}={.class}{.content} {end}') == 'investigation_get=readtrue investigations_list=read maintenance_get=readtrue maintenances_list=read review_get=readtrue reviews_list=read ' ]]"
  check "connector history's ServiceAccount passed the read-only guard (spec 04, spec 11 §10)" \
    bash -c "[[ \$(kubectl -n $NS get takecareconnector history -o jsonpath='{.status.conditions[?(@.type==\"ReadOnlyGuard\")].status} {.status.conditions[?(@.type==\"ReadOnlyGuard\")].reason}') == 'True Ready' ]]"
  check "connector map has MapCurrent=True with a revision (spec 08 §9)" \
    bash -c "[[ \"\$(kubectl -n $NS get takecareconnector map -o jsonpath='{.status.conditions[?(@.type==\"MapCurrent\")].status} {.status.conditions[?(@.type==\"MapCurrent\")].message}')\" =~ ^True\ serving\ revision\ [0-9a-f]+ ]]"
  check "the demo Doc's agent is given the map connector's five read tools (spec 08 §9)" \
    bash -c "s=\$(agent_server takecare-doc-doc map) && [[ \$(kubectl -n kagent get agent takecare-doc-doc -o jsonpath=\"{.spec.declarative.tools[?(@.mcpServer.name==\\\"\$s\\\")].mcpServer.toolNames}\") == '[\"blast_radius\",\"entry\",\"map_at\",\"neighbours\",\"path\"]' ]]"
  check "the demo Doc's scope.entities is covered through the Map: no blind spot, ConnectorsReady=True (spec 08 §7)" \
    bash -c "[[ -z \$(kubectl -n $NS get takecaredoc doc -o jsonpath='{.status.blindSpots}') && \$(kubectl -n $NS get takecaredoc doc -o jsonpath='{.spec.scope.entities[0]} {.status.conditions[?(@.type==\"ConnectorsReady\")].status}') == 'service/billing-api True' ]]"
  check "one investigation of demo-apps, Completed, for HighErrorRate, by the demo Doc" \
    bash -c "[[ \$(kubectl -n $NS get takecareinvestigations -l takecare.agaetis.fr/alert-namespace=demo-apps -o name | wc -l) -eq 1 && \$($get='{.status.phase} {.spec.alert.name} {.spec.roleRef.name}') == 'Completed HighErrorRate doc' ]]"
  # Its model and tool calls left by the agent's Bib sidecar on loopback,
  # every route's -bib policy accepted by the gateway (ADR 0030, spec 16
  # §17.1): the investigation above could only complete through it.
  check "the investigation went through the demo Doc's Bib: loopback URLs, sidecar ready, every -bib policy accepted, EngineReady Ready" \
    bash -c "[[ \$(kubectl -n kagent get modelconfig takecare-doc-doc -o jsonpath='{.spec.openAI.baseUrl}') == http://127.0.0.1:15080/roles/$NS/doc.doc/* && \$(kubectl -n kagent get remotemcpserver \"\$(agent_server takecare-doc-doc map)\" -o jsonpath='{.spec.url}') == http://127.0.0.1:15080/mcp/* && \$(kubectl -n kagent get pods -l kagent=takecare-doc-doc -o jsonpath='{.items[*].status.containerStatuses[?(@.name==\"takecare-bib\")].ready}') == true && \$(kubectl -n $NS get takecaredoc doc -o jsonpath='{.status.conditions[?(@.type==\"EngineReady\")].reason}') == Ready ]] && s=\$(kubectl -n $NS get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=doc.doc -o jsonpath='{range .items[*]}{.metadata.name}={.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status}{\"\\n\"}{end}' | grep -- '-bib=') && ! grep -qv '=True\$' <<<\"\$s\""
  log "the demo Doc's Bib sidecar logged $(kubectl -n kagent logs -l kagent=takecare-doc-doc -c takecare-bib --tail=-1 2>/dev/null | grep -c 'doc.doc/' || true) requests on its routes"
  # The platform Gateway's journal names each call's caller at every level
  # (spec 16 §17.1, lot B3): the investigation's model and MCP calls carry
  # the demo Doc's agent, its run on the A2A route the operator.
  check "the gateway's journal names the demo Doc's agent on its model and MCP calls, and the operator on its A2A route" \
    doc_journal
  check "a second Doc with a disjoint scope (ack-system) is Ready beside it and took nothing (ADR 0015 §5)" \
    bash -c "[[ \$(kubectl -n $NS get takecaredoc ops doc -o jsonpath='{range .items[*]}{.status.conditions[?(@.type==\"Ready\")].status} {end}') == 'True True ' && -z \$(kubectl -n $NS get takecareinvestigations -o jsonpath='{.items[?(@.spec.roleRef.name==\"ops\")].metadata.name}') ]]"
  # The workload cluster east (ADR 0016), registered by URL with its client
  # certificate.
  local conn="kubectl -n $NS get takecareconnector east -o jsonpath"
  check "connector east is Ready, its read-only guard read from the front's /guardz (ADR 0016 §4)" \
    bash -c "[[ \$($conn='{.status.conditions[?(@.type==\"Ready\")].status}') == True && \$($conn='{.status.conditions[?(@.type==\"ReadOnlyGuard\")].message}') == *'/guardz'* ]]"
  check "connector east discovered the read tools of the workload cluster (pods_list read)" \
    bash -c "[[ \$($conn='{.status.tools[?(@.name==\"pods_list\")].class}') == read ]]"
  check "the gateway's backend mcp-east is Accepted with the client certificate's TLS (sni the front's name)" \
    bash -c "[[ \$(kubectl -n $NS get agentgatewaybackend mcp-east -o jsonpath='{.status.conditions[?(@.type==\"Accepted\")].status} {.spec.policies.tls.sni} {.spec.policies.tls.mtlsCertificateRef[0].name}') == 'True takecare-cluster.takecare-east.svc east-client' ]]"
  check "the Doc east (demo-apps on east) is Ready, no blind spot, no ScopeOverlap with the demo Doc (ADR 0016 §5)" \
    bash -c "[[ \$(kubectl -n $NS get takecaredoc east -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}{.status.blindSpots}') == True && \$(kubectl -n $NS get takecaredoc doc east -o jsonpath='{.items[*].status.conditions[?(@.type==\"Ready\")].reason}') != *ScopeOverlap* ]]"
  check "the Doc east's agent is given the east connector's tools (pods_list)" \
    bash -c "s=\$(agent_server takecare-doc-east east) && [[ \$(kubectl -n kagent get agent takecare-doc-east -o jsonpath=\"{.spec.declarative.tools[?(@.mcpServer.name==\\\"\$s\\\")].mcpServer.toolNames}\") == *pods_list* ]]"
  check "no investigation routes to the Doc east yet (the alerts are on the unnamed cluster)" \
    bash -c "[[ -z \$(kubectl -n $NS get takecareinvestigations -o jsonpath='{.items[?(@.spec.roleRef.name==\"east\")].metadata.name}') ]]"
  east_alert
  local east_get="kubectl -n $NS get takecareinvestigations -l takecare.agaetis.fr/alert-cluster=east -o jsonpath"
  check "an alert posted with east's token routes to the Doc east, cluster east, Queued; the demo's investigation still Completed (ADR 0016 §5)" \
    bash -c "[[ \$($east_get='{range .items[*]}{.spec.alert.cluster} {.spec.roleRef.name} {.status.phase}{end}') == 'east east Queued' && \$($get='{.status.phase}') == Completed ]]"
  # east's agent never answers in the e2e (no workload cluster model):
  # its record waits, and says why in its own Doc's words (spec 02 §2).
  check "east's Queued record says why it waits: DocNotRunnable, its Doc's words (spec 02 §2)" \
    bash -c "for _ in \$(seq 24); do [[ \$($east_get='{.items[0].status.reason}') == 'DocNotRunnable: the Doc east'* ]] && exit 0; sleep 5; done; exit 1"
  check "east's alert is its own incident, not the demo's (one workload on two clusters)" \
    bash -c "[[ -n \$($east_get='{.items[0].metadata.labels.takecare\\.agaetis\\.fr/incident}') && \$($east_get='{.items[0].metadata.labels.takecare\\.agaetis\\.fr/incident}') != \$($get='{.metadata.labels.takecare\\.agaetis\\.fr/incident}') ]]"
  check "the alert resolved to its Map entry at intake: spec.alert.entity and its label (ADR 0015 §4)" \
    bash -c "[[ \$($get='{.spec.alert.entity} {.metadata.labels.takecare\\.agaetis\\.fr/alert-entity}') == 'service/billing-api service.billing-api' ]]"
  check "completed less than 3 minutes after the alert fired (spec 02 AC 1)" \
    bash -c "f=\$($get='{.spec.alert.firedAt}'); c=\$($get='{.status.completedAt}'); (( \$(date -d \"\$c\" +%s 2>/dev/null || date -j -f %Y-%m-%dT%H:%M:%SZ \"\$c\" +%s) - \$(date -d \"\$f\" +%s 2>/dev/null || date -j -f %Y-%m-%dT%H:%M:%SZ \"\$f\" +%s) < 180 ))"
  check "published to the on-call destination" \
    bash -c "[[ \$($get='{.status.published.ok}') == true ]]"
  # values-e2e scrapes the gateway a second time on purpose: the usage check
  # below guards the deduplication only while that second scrape happens.
  check "the gateway's second scrape (job agentgateway-duplicate) is up" \
    bash -c "kubectl -n $NS port-forward svc/prometheus-server 18990:80 >/dev/null 2>&1 & pf=\$!; sleep 2; curl -s 'http://localhost:18990/api/v1/query?query=up%7Bjob%3D%22agentgateway-duplicate%22%7D' | jq -e '[.data.result[] | select(.value[1] == \"1\")] | length > 0' >/dev/null; r=\$?; kill \$pf; exit \$r"
  # The exact counts the fixtures serve: with the gateway scraped twice, a
  # usage that does not collapse duplicate scrapes fails.
  local want
  want="$(fixture_usage proxy-timeout)"
  check "usage measured exactly: input, output tokens and model calls = the fixtures' (${want})" \
    bash -c "[[ \"\$($get='{.status.usage.inputTokens} {.status.usage.outputTokens} {.status.usage.modelCalls}')\" == '$want' ]]"
  fake_get fake-slack /messages >bin/demo/slack-messages.json
  check "the fake Slack got exactly one message, matching the golden (spec 02 AC 9)" \
    env E2E_SLACK_MESSAGES="${PWD}/bin/demo/slack-messages.json" E2E_ONCALL_CHANNEL="$TAKECARE_SLACK_ONCALL_CHANNEL" \
    E2E_REVIEW_CHANNEL="$TAKECARE_SLACK_REVIEW_CHANNEL" go test -tags e2e -count=1 ./test/e2e/ -run TestSlackMessage
  check "the invoke_agent doc trace is in Jaeger (spec 02 AC 7)" \
    bash -c "kubectl -n $NS port-forward svc/jaeger 18686:16686 >/dev/null 2>&1 & pf=\$!; sleep 2; t=\$($get='{.status.traceID}'); curl -s http://localhost:18686/api/traces/\$t | grep -q '\"operationName\":\"invoke_agent doc\"'; r=\$?; kill \$pf; exit \$r"
  local stats
  stats="$(fake_get fake-llm /stats)"
  check "the fake model served fixtures only (${stats})" \
    bash -c "jq -e '.unknown == 0 and .served > 0' <<<'$stats' >/dev/null"
  # Last, so that its run touches none of the counts above. The Doc is
  # bound to a connector the list leaves out meanwhile: the run completes
  # on its other connectors (spec 18 §7.2).
  unlisted_bound
  masked_alert
  check "an alert whose description carries a card number and an email runs to Completed" \
    bash -c "[[ \$(kubectl -n $NS get takecareinvestigations -o jsonpath='{range .items[?(@.spec.alert.service==\"e2e-masking\")]}{.status.phase}{end}') == Completed ]]"
  fake_get fake-llm /last >bin/demo/fakellm-last.json
  check "the model got that run's request with neither the card number nor the email: masked by the gateway (spec 09 §9)" \
    bash -c "grep -q e2e-masking bin/demo/fakellm-last.json && grep -q 'card <CREDIT_CARD>; customer <EMAIL_ADDRESS>' bin/demo/fakellm-last.json && ! grep -qF '${MASKED_CARD}' bin/demo/fakellm-last.json && ! grep -qF '${MASKED_EMAIL}' bin/demo/fakellm-last.json"
  # The Ranger's alerts (spec 09 §5): the masked request shows on the
  # gateway's guardrail counter, and the Ranger, reading it every minute
  # through the demo's Prometheus, says it in a Warning event.
  check "the gateway's guardrail counter has the Mask action of a request (spec 09 §5)" \
    bash -c "kubectl -n $NS port-forward svc/prometheus-server 18991:80 >/dev/null 2>&1 & pf=\$!; sleep 2; r=1; for _ in \$(seq 24); do curl -s 'http://localhost:18991/api/v1/query?query=agentgateway_guardrail_checks_total%7Bphase%3D%22Request%22%2Caction%3D%22Mask%22%7D' | jq -e '[.data.result[] | select((.value[1] | tonumber) > 0)] | length > 0' >/dev/null && { r=0; break; }; sleep 5; done; kill \$pf; exit \$r"
  # A mask is the Ranger's normal work (spec 09 §5): a Normal event, and
  # never a Warning, so that a regression to Warning fails here.
  check "the Ranger says the masked request in a RequestsMasked Normal event, and in no Warning (spec 09 §5)" \
    bash -c "ev() { kubectl get events -A --field-selector reason=RequestsMasked,type=\$1 -o jsonpath='{range .items[*]}{.involvedObject.kind}{\"\\n\"}{end}'; }; for _ in \$(seq 36); do if ev Normal | grep -q TakeCareRanger; then ! ev Warning | grep -q TakeCareRanger; exit; fi; sleep 5; done; exit 1"
  unlisted_unbound
  tool_output_guards
  intendant
  equipment_review
  resumed
  check "each Registration survey says what changed: the install's additions, then the Doc east's agent removed (spec 10 §3)" survey_reasons
  # The bench's cooldown patch and restore touch the demo Doc.
  check "a bench run that does not settle stops after a dump with every file, and no content in any (spec 04)" bench_dump
  # Last: the Kiné's reviews, the Mécano's maintenances, the Guide's turns
  # and the Coach's reviews call the fake model. The Coach's waits, a quiet
  # window then the 5 minutes before its first review, pass during the
  # Mécano's step and the Guide's.
  kine_review "$inv"
  coach_ground
  mecano_maintenance
  coach_declared
  guide_turn
  coach_reviews
  # Last of all, so that it covers the whole run.
  check "the demo's Grafana and its dashboards sidecar never restarted during the run (values-demo.yaml)" grafana_steady
  if [[ "$checks" -ne "$CHECKS_EXPECTED" || "$failed" -ne 0 ]]; then
    echo "checks: ${checks} run (expected ${CHECKS_EXPECTED}), ${failed} failed"
    local d
    if d="$(hack/dump.sh "e2e: ${failed} of ${checks} checks failed" | tail -1)"; then
      echo "dump: ${d}"
      for f in records.json roles.json tasks.json guards.json; do echo "--- ${f}"; cat "${d}/${f}"; done
    fi
    exit 1
  fi
  echo "checks: ${checks} run, all passed"
}

# grafana_steady checks that both containers of the demo's Grafana pod ran
# the whole e2e without a restart: a container killed out of memory and
# looping in back-off fails here by its name and its last state. It prints,
# for the record, the dashboards sidecar's cgroup memory peak (its image has
# a shell) and each container's working set from the kubelet's summary
# (Grafana's image is distroless); a reading it cannot take is said, not
# failed.
grafana_steady() {
  local pods pod node peak names
  pods="$(kubectl -n takecare-grafana get pods -o json)" || return 1
  if [[ "$(jq '[.items[] | select(.metadata.name | startswith("grafana-"))] | length' <<<"$pods")" -ne 1 ]]; then
    jq -r '.items[].metadata.name' <<<"$pods"
    echo "want one Grafana pod in takecare-grafana"
    return 1
  fi
  pod="$(jq -r '.items[] | select(.metadata.name | startswith("grafana-")) | .metadata.name' <<<"$pods")"
  node="$(jq -r '.items[] | select(.metadata.name | startswith("grafana-")) | .spec.nodeName' <<<"$pods")"
  jq -r '.items[] | select(.metadata.name | startswith("grafana-")) | .status.containerStatuses[]
    | "grafana container \(.name): restarts \(.restartCount), last state \(.lastState.terminated.reason // "none")"' <<<"$pods"
  if peak="$(kubectl -n takecare-grafana exec "$pod" -c grafana-sc-dashboard -- cat /sys/fs/cgroup/memory.peak 2>/dev/null)" &&
    [[ "$peak" =~ ^[0-9]+$ ]]; then
    echo "grafana-sc-dashboard memory.peak: $((peak / 1048576)) MiB"
  else
    echo "grafana-sc-dashboard memory.peak: not readable"
  fi
  kubectl get --raw "/api/v1/nodes/${node}/proxy/stats/summary" 2>/dev/null |
    jq -r --arg pod "$pod" '.pods[] | select(.podRef.name == $pod) | .containers[]
      | "\(.name) working set: \((.memory.workingSetBytes // 0) / 1048576 | floor) MiB"' ||
    echo "Grafana's working set: not readable"
  names="$(jq -r '[.items[] | select(.metadata.name | startswith("grafana-")) | .status.containerStatuses[].name] | sort | join(",")' <<<"$pods")"
  [[ "$names" == "grafana,grafana-sc-dashboard" ]] || { echo "Grafana's containers: ${names}"; return 1; }
  jq -e '[.items[] | select(.metadata.name | startswith("grafana-")) | .status.containerStatuses[]
    | select(.restartCount > 0 or .ready != true)] | length == 0' <<<"$pods" >/dev/null
}

# rope_tls makes, before the install (test/e2e/values-e2e.yaml), a private
# CA and two certificates it signs: the e2e Rope Gateway's, for its host,
# and the Guide's test issuer's (guide_turn). The CA's key is removed at
# once; the rest stays under ROPE_DIR until the Guide's step.
rope_tls() {
  rm -rf "$ROPE_DIR"
  mkdir -p "$ROPE_DIR"
  (
    cd "$ROPE_DIR"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 2 -subj /CN=takecare-e2e-ca -out ca.crt
    for host in "$ROPE_HOST" "$ROPE_ISSUER_HOST"; do
      openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out "${host}.key"
      openssl req -new -key "${host}.key" -sha256 -subj "/CN=${host}" -out "${host}.csr"
      printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$host" >"${host}.ext"
      openssl x509 -req -in "${host}.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 2 -sha256 -extfile "${host}.ext" -out "${host}.crt"
    done
    rm -f ca.key
  ) >/dev/null 2>&1
  kubectl get namespace "$NS" >/dev/null 2>&1 || kubectl create namespace "$NS" >/dev/null
  kubectl -n "$NS" create secret tls takecare-e2e-rope-tls --cert="${ROPE_DIR}/${ROPE_HOST}.crt" --key="${ROPE_DIR}/${ROPE_HOST}.key" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

# rope_rpc SUBJECT BODY posts one JSON-RPC call to the e2e Guide through
# the Rope Gateway (its Service, port-forwarded by guide_turn, over TLS
# verified with the run's CA), with a token of the test issuer for
# SUBJECT, made for this call; no SUBJECT ("-"): no token. It prints the
# HTTP status, then the body.
rope_rpc() {
  local auth=() tok
  if [[ "$1" != - ]]; then
    tok="$("${ROPE_DIR}/guide" token -key "${ROPE_DIR}/issuer.key" -issuer "$ROPE_ISSUER" -subject "$1")" || return 1
    auth=(-H "Authorization: Bearer ${tok}")
  fi
  curl -sS --max-time 120 -w '\n%{http_code}' --resolve "${ROPE_HOST}:18984:127.0.0.1" --cacert "${ROPE_DIR}/ca.crt" \
    -X POST -H 'Content-Type: application/json' ${auth[@]+"${auth[@]}"} --data-binary "$2" "https://${ROPE_HOST}:18984/rope/e2e/"
}

# rope_send SUBJECT ID QUESTION: a SendMessage's JSON-RPC body.
rope_send() {
  jq -cn --arg id "$2" --arg q "$3" '{jsonrpc: "2.0", id: 1, method: "SendMessage", params: {message: {messageId: $id, role: "ROLE_USER", parts: [{text: $q}]}}}'
}

# rope_send_in ID CONTEXT QUESTION: a SendMessage's JSON-RPC body into a
# conversation: its contextId, and no taskId (spec 16 §6.2).
rope_send_in() {
  jq -cn --arg id "$1" --arg c "$2" --arg q "$3" '{jsonrpc: "2.0", id: 1, method: "SendMessage", params: {message: {messageId: $id, contextId: $c, role: "ROLE_USER", parts: [{text: $q}]}}}'
}

# rope_follow SUBJECT OUT prints the task a send returned (OUT, as
# rope_rpc prints it), read again with GetTask as SUBJECT until its turn
# ends, at most three minutes; {} when there is none.
rope_follow() {
  local task id
  task="$(sed '$d' <<<"$2" | jq -c '.result.task // .result // {}' 2>/dev/null)" || task='{}'
  id="$(jq -r '.id // empty' <<<"$task")"
  for _ in $(seq 36); do
    [[ "$(jq -r '.status.state // empty' <<<"$task")" =~ ^TASK_STATE_(COMPLETED|FAILED|REJECTED|INPUT_REQUIRED)$ ]] && break
    sleep 5
    task="$(rope_rpc "$1" "$(jq -cn --arg t "${id:-none}" '{jsonrpc: "2.0", id: 2, method: "GetTask", params: {id: $t}}')" | sed '$d' | jq -c '.result // {}' 2>/dev/null)" || task='{}'
    [[ -n "$task" ]] || task='{}'
  done
  printf '%s\n' "$task"
}

# guide_turn plays the Guide's e2e step (spec 16 §17 G3b): the e2e Guide
# on the demo's runbooks, one assistant's lead-climber call through the
# Rope Gateway with a real token, answered by the fake model in two calls
# (test/fakellm/testdata/e2e/guide-answer.json). The token's issuer is a
# test issuer made here (the Guide bench's, test/bench/guide): its key
# made at each run, its JWKS served over https by the fake Slack image in
# its Rope mode, with a certificate of the run's private CA, which the
# approved list names with caConfigMap (spec 16 §8). No port-forward
# reaches the operator: the only one is to the Rope Gateway's Service. It
# checks the Guide's RopeReady, the record and its one turn (masked
# question, answer, the source a call read kept and the one no call read
# dropped, the runbook step), the task's artifact, the trace in Jaeger,
# and the refusals: no token (the gateway's 401, where the operator would
# answer 403), a listed assistant that is not the Guide's caller, and a
# question carrying a secret shape, refused with no text kept. Then the
# full mode (G5b), through the same gateway with the person's tokens: a
# person's conversation of two turns, the second in the first's context
# and the engine's session (test/fakellm/testdata/e2e/
# guide-conversation.json), one record holding both, ended at the
# Guide's maxTurns, and a later message refused as ended. On a failure it
# prints the Guide's conditions, the records (no text), the fake model's
# unknown requests and the Rope Gateway's last lines.
guide_turn() {
  local before="$failed" g="kubectl -n $NS get takecareguide e2e -o jsonpath" out code task name key pf conv t1 t2
  log "the e2e Guide: a lead-climber call through the Rope Gateway, with a token of a test issuer"
  go build -o "${ROPE_DIR}/guide" ./test/bench/guide
  "${ROPE_DIR}/guide" issuer -dir "$ROPE_DIR"
  kubectl -n "$E2E_NS" create secret tls e2e-rope-issuer-tls --cert="${ROPE_DIR}/${ROPE_ISSUER_HOST}.crt" --key="${ROPE_DIR}/${ROPE_ISSUER_HOST}.key" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$E2E_NS" create configmap e2e-rope-issuer-jwks --from-file=jwks.json="${ROPE_DIR}/jwks.json" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" create configmap e2e-rope-issuer-ca --from-file=ca.crt="${ROPE_DIR}/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  sed "s/:TAG$/:$(fakes_tag)/" test/e2e/guide.yaml | kubectl apply -f - >/dev/null
  check "the Guide's test issuer serves its keys over https in the pod network (its rollout)" \
    kubectl -n "$E2E_NS" rollout status deployment/e2e-rope-issuer --timeout=120s
  check "the e2e Guide's agent is ready in the engine, on the runbooks connector (spec 16 §3.1)" \
    bash -c "for _ in \$(seq 60); do [[ \$($g='{.status.conditions[?(@.type==\"EngineReady\")].status} {.status.conditions[?(@.type==\"ConnectorsReady\")].status}') == 'True True' ]] && exit 0; sleep 5; done; exit 1"
  check "the e2e Guide's Rope is ready: its route and Bib accepted, its issuer's CA found by caConfigMap (spec 16 §8, §11)" \
    bash -c "for _ in \$(seq 60); do [[ \$($g='{.status.conditions[?(@.type==\"RopeReady\")].status}') == True ]] && exit 0; sleep 5; done; exit 1"
  kubectl -n "$NS" port-forward svc/takecare-rope 18984:443 >/dev/null 2>&1 &
  pf=$!
  for _ in $(seq 20); do
    curl -s -o /dev/null --max-time 2 --resolve "${ROPE_HOST}:18984:127.0.0.1" --cacert "${ROPE_DIR}/ca.crt" "https://${ROPE_HOST}:18984/" && break
    sleep 1
  done
  # The refusals first: none of them may reach the model. A listed
  # caller's first call may still meet a gateway that has not fetched the
  # issuer's keys: the no-token call is the gateway's either way.
  out="$(rope_rpc - "$(rope_send - e2e-none 'Who owns billing-api?')")"
  check "a call without a token is refused by the Rope Gateway (401) and writes no record (spec 16 §5.1)" \
    test "$(tail -1 <<<"$out") $(kubectl -n "$NS" get takecareconversations -o name | wc -l | tr -d ' ')" = "401 0"
  for _ in $(seq 30); do
    out="$(rope_rpc e2e-other-subject "$(rope_send - e2e-other 'Who owns billing-api?')")"
    [[ "$(tail -1 <<<"$out")" == 401 ]] || break
    sleep 3
  done
  check "a listed assistant that is not the Guide's caller is refused by the Rope Gateway (403) and writes no record (spec 16 §5.1)" \
    test "$(tail -1 <<<"$out") $(kubectl -n "$NS" get takecareconversations -o name | wc -l | tr -d ' ')" = "403 0"
  # The secret shape is assembled here, never written whole in the
  # repository (gitleaks reads every commit).
  key="$(printf -- '-----%s %s %s-----\nMIIEe2e\n' BEGIN 'RSA PRIVATE' KEY)"
  out="$(rope_rpc e2e-assistant-subject "$(rope_send - e2e-secret "Is this key still valid? ${key}")")"
  name="$(sed '$d' <<<"$out" | jq -r '(.result.task // .result).id // empty' 2>/dev/null)" || name=""
  check "a question carrying a secret shape is refused: a rejected task, its record Refused with no text kept (spec 16 §9)" \
    bash -c "[[ \$(sed '\$d' <<<\"\$1\" | jq -r '(.result.task // .result).status.state') == TASK_STATE_REJECTED ]] && kubectl -n $NS get takecareconversation \"\$2\" -o json | jq -e '.status.outcome == \"Refused\" and (.status.turns | length) == 1 and ((.status.turns[0].question // \"\") == \"\") and ((.status.turns[0].answer // \"\") == \"\") and (tostring | contains(\"PRIVATE\") | not)' >/dev/null" _ "$out" "${name:-none}"
  # The call: answered within the Guide's wait, or followed with GetTask.
  out="$(rope_rpc e2e-assistant-subject "$(rope_send - e2e-call 'Who should we look at for the 504s of billing-api? Mail me at oncall.e2e@example.com')")"
  code="$(tail -1 <<<"$out")"
  task="$(sed '$d' <<<"$out" | jq -c '.result.task // .result // {}' 2>/dev/null)" || task='{}'
  name="$(jq -r '.id // empty' <<<"$task")"
  for _ in $(seq 36); do
    [[ "$(jq -r '.status.state // empty' <<<"$task")" =~ ^TASK_STATE_(COMPLETED|FAILED|REJECTED)$ ]] && break
    sleep 5
    task="$(rope_rpc e2e-assistant-subject "$(jq -cn --arg t "${name:-none}" '{jsonrpc: "2.0", id: 2, method: "GetTask", params: {id: $t}}')" | sed '$d' | jq -c '.result // {}' 2>/dev/null)" || task='{}'
    [[ -n "$task" ]] || task='{}'
  done
  local get="kubectl -n $NS get takecareconversation ${name:-none} -o jsonpath"
  check "the call is answered: 200, a completed task with one artifact, the answer and its data (spec 16 §5.4)" \
    bash -c "[[ '$code' == 200 ]] && jq -e '.status.state == \"TASK_STATE_COMPLETED\" and (.artifacts | length) == 1 and (.artifacts[0].parts[0].text | contains(\"RB-014\")) and (.artifacts[0].parts[0].text | contains(\"TakeCare:\") | not) and (.artifacts[0].parts[0].text | contains(\"\`\`\`json\") | not) and .artifacts[0].parts[1].data.sources == [{\"kind\": \"Runbook\", \"ref\": \"RB-014\"}] and .artifacts[0].parts[1].data.runbook.name == \"RB-014\"' <<<\"\$1\" >/dev/null" _ "$task"
  check "its record: LeadClimber on the Rope, the caller's entry, one Answered turn, the email masked in the question (spec 16 §3.2, §9)" \
    bash -c "[[ \$($get='{.spec.guide} {.spec.mode} {.spec.channel} {.spec.caller} {.status.phase} {.status.outcome} {.status.turnCount}') == 'e2e LeadClimber Rope e2e-assistant Completed Answered 1' ]] && kubectl -n $NS get takecareconversation ${name:-none} -o json | jq -e '(.status.turns[0].question | contains(\"<EMAIL_ADDRESS>\")) and (tostring | contains(\"oncall.e2e@example.com\") | not)' >/dev/null"
  check "the source a call read is kept and the one no call read is dropped; the runbook step is recorded (spec 16 §5.4)" \
    bash -c "kubectl -n $NS get takecareconversation ${name:-none} -o json | jq -e '.status.turns[0].sources == [{\"kind\": \"Runbook\", \"ref\": \"RB-014\"}] and .status.turns[0].runbook == {\"name\": \"RB-014\", \"step\": 4, \"of\": 7}' >/dev/null"
  want="$(fixture_usage guide-answer)"
  check "its usage is its run's, as the engine's task reports it, exactly the fixture's (${want}), and UsageAttributed (spec 16 §12)" \
    bash -c "kubectl -n $NS get takecareconversation ${name:-none} -o json | jq -e --arg w '$want' '\"\\(.status.usage.inputTokens) \\(.status.usage.outputTokens) \\(.status.usage.modelCalls)\" == \$w and (.status.usage.estimatedCost // \"\" | test(\"^[0-9.]+ USD$\")) and ([.status.conditions[] | select(.type == \"UsageAttributed\") | .status] == [\"True\"])' >/dev/null"
  check "the turn's invoke_agent guide trace is in Jaeger (spec 16 §10)" \
    bash -c "kubectl -n $NS port-forward svc/jaeger 18687:16686 >/dev/null 2>&1 & p=\$!; sleep 2; t=\$($get='{.status.traceID}'); r=1; for _ in \$(seq 12); do curl -s http://localhost:18687/api/traces/\$t | grep -q '\"operationName\":\"invoke_agent guide\"' && { r=0; break; }; sleep 5; done; kill \$p; exit \$r"
  # The full mode: a person's conversation, two turns, then its end.
  t1="$(rope_follow e2e-person-subject "$(rope_rpc e2e-person-subject "$(rope_send - e2e-conv-1 'Who should we look at for the 504s of billing-api?')")")"
  conv="$(jq -r '.contextId // empty' <<<"$t1")"
  check "a person's first message opens a conversation: a completed task, turn 1 of the record's context (spec 16 §6.2)" \
    bash -c "jq -e --arg c \"\$2\" '\$c != \"\" and .status.state == \"TASK_STATE_COMPLETED\" and .id == (\$c + \".1\") and .artifacts[0].parts[1].data.turn == 1 and .artifacts[0].parts[1].data.conversation == \$c' <<<\"\$1\" >/dev/null" _ "$t1" "${conv:-none}"
  t2="$(rope_follow e2e-person-subject "$(rope_rpc e2e-person-subject "$(rope_send_in e2e-conv-2 "${conv:-none}" 'Ours is the shorter one. What next?')")")"
  check "the next message, with the contextId and no taskId, is turn 2 in the engine's session; the source turn 1 read is kept, and the answer says it read no connector itself (spec 16 §5.4, §6.2)" \
    bash -c "jq -e --arg c \"\$2\" '.status.state == \"TASK_STATE_COMPLETED\" and .id == (\$c + \".2\") and .contextId == \$c and (.artifacts[0].parts[0].text | contains(\"Step 5 of 7\") and endswith(\"TakeCare: no connector was read for this answer.\")) and .artifacts[0].parts[1].data.turn == 2 and .artifacts[0].parts[1].data.sources == [{\"kind\": \"Runbook\", \"ref\": \"RB-014\"}] and .artifacts[0].parts[1].data.runbook.step == 5' <<<\"\$1\" >/dev/null" _ "$t2" "${conv:-none}"
  check "one record holds the conversation: Full on the CLI channel, the person's entry, two Answered turns with a trace each, Ended at maxTurns (spec 16 §3.2, §6.3, §12)" \
    bash -c "for _ in \$(seq 12); do kubectl -n $NS get takecareconversation \"\$1\" -o json | jq -e '[.spec.mode, .spec.channel, .spec.caller, .status.phase, .status.turnCount] == [\"Full\", \"CLI\", \"e2e-person\", \"Ended\", 2] and ([.status.turns[].outcome] == [\"Answered\", \"Answered\"]) and (.status.turns[0].traceID | length) == 32 and (.status.turns[1].traceID | length) == 32 and .status.turns[0].traceID != .status.turns[1].traceID' >/dev/null && exit 0; sleep 5; done; exit 1" _ "${conv:-none}"
  want="$(jq -rs '[.[].exchanges[].response.usage] | "\(map(.prompt_tokens) | add) \(map(.completion_tokens) | add) \(length)"' "$FIXTURES/guide-answer.json" "$FIXTURES/guide-conversation.json")"
  check "the conversation's usage is the sum of its two turns' runs, exactly the fixtures' (${want}), and UsageAttributed (spec 16 §12)" \
    bash -c "kubectl -n $NS get takecareconversation \"\$1\" -o json | jq -e --arg w '$want' '\"\\(.status.usage.inputTokens) \\(.status.usage.outputTokens) \\(.status.usage.modelCalls)\" == \$w and ([.status.conditions[] | select(.type == \"UsageAttributed\") | .status] == [\"True\"])' >/dev/null" _ "${conv:-none}"
  out="$(rope_rpc e2e-person-subject "$(rope_send_in e2e-conv-3 "${conv:-none}" 'One more question?')")"
  check "a message after maxTurns is rejected with the ended phrase and outcome Ended, and adds no turn (spec 16 §6.3)" \
    bash -c "sed '\$d' <<<\"\$1\" | jq -e '(.result.task // .result) | .status.state == \"TASK_STATE_REJECTED\" and .artifacts[0].parts[0].data.outcome == \"Ended\"' >/dev/null && [[ \$(kubectl -n $NS get takecareconversation \"\$2\" -o jsonpath='{.status.turnCount}') == 2 ]]" _ "$out" "${conv:-none}"
  kill "$pf" 2>/dev/null || true
  check "the operator's log has no forbidden line after the Guide's turns" operator_not_forbidden
  rm -rf "$ROPE_DIR"
  [[ "$failed" -eq "$before" ]] && return
  echo "--- the e2e Guide"
  kubectl -n "$NS" get takecareguide e2e -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' || true
  echo "--- the test issuer's pods"
  kubectl -n "$E2E_NS" get pods -l app=e2e-rope-issuer -o wide || true
  echo "--- the conversations (no text)"
  kubectl -n "$NS" get takecareconversations -o json | jq -c '.items[] | {name: .metadata.name, mode: .spec.mode, caller: .spec.caller, phase: .status.phase,
    outcome: .status.outcome, reason: .status.reason, turns: [.status.turns[]? | {outcome, sources, runbook}]}' || true
  echo "--- the fake model's unknown requests"
  kubectl -n "$E2E_NS" logs deployment/fake-llm | grep 'unknown request' | tail -5 || true
  echo "--- the operator's lines on the Guide"
  kubectl -n "$NS" logs deploy/takecare-operator 2>/dev/null | grep -i -e guide -e rope | grep -v '"Starting ' | tail -20 | cut -c1-600 || true
  echo "--- the Rope Gateway's last lines"
  kubectl -n "$NS" logs -l gateway.networking.k8s.io/gateway-name=takecare-rope --tail=10 2>/dev/null | cut -c1-600 || true
}

# review_verdict REVIEW: records the cluster admin's verdict on the review
# through the takecare command, with an item on its first action, and
# waits for the operator to say it counts, whose actor and item it reads
# back.
review_verdict() {
  local action v
  go build -o bin/takecare ./cmd/takecare || return 1
  action="$(kubectl -n "$NS" get takecarereview "$1" -o jsonpath='{.status.actions[0].id}')"
  [[ -n "$action" ]] || { echo "the review $1 has no action" >&2; return 1; }
  v="$(bin/takecare verdict review "$1" partly --namespace "$NS" --item "${action}=right" --output json | jq -er .verdict)" || return 1
  kubectl -n "$NS" wait takecareverdict "$v" --for=condition=Recorded --timeout=60s >/dev/null || return 1
  kubectl -n "$NS" get takecareverdict "$v" -o json | jq -e --arg r "$1" --arg a "$action" --arg me "$(kubectl auth whoami -o jsonpath='{.status.userInfo.username}')" \
    '.spec | .targetRef == {kind: "TakeCareReview", name: $r} and .value == "Partly" and .items == [{id: $a, value: "Right"}] and .actor == $me' >/dev/null
}

# kine_review INV first brings the demo back: the Intendant's removal
# check deleted the TakeCareDemo, and its corpus ConfigMaps with it, so the
# corpus servers the Kiné reads (its knowledge, tickets and changes
# connectors) stop answering and its tools change from call to call. A
# TakeCareDemo applied without the reset annotation deletes no
# investigation. Then it lifts the demo Kiné's suspension at Practitioner,
# bound to the report connector's review destination (a patch: a second Kiné on
# demo-apps would be refused, ScopeOverlap), and checks its review of the
# Doc's investigation (spec 11 §13): Completed with the fixture's answer,
# its usage attributed, published once to the fake Slack, matching the
# golden. The run's other investigation of demo-apps, the masked alert's,
# gets its own review; both are waited for. A review that ended Failed
# before its run, the Kiné or the gateway not ready, is followed by
# another naming the same investigation (spec 11 §3, §6): it is not the
# one checked. On a failure it prints the Kiné's reviews (name, phase,
# reason) and what the fake model saw (its counts, the last request's tool
# names, its unknown requests' fingerprints): no message content.
kine_review() {
  local inv="$1" kine="kubectl -n $NS get takecarekine kine -o jsonpath" n="" phase="" review rv before="$failed"
  # shellcheck disable=SC2016 # $i is jq's variable, not the shell's
  local mine='.spec.kineRef.name == "kine" and ((.spec.investigations // []) | index($i)) and
    ((.status.phase == "Failed" and ((.status.reason // "") | test("^the (Kiné is not ready to review|gateway is not ready)$"))) | not)'
  log "reviewing the run's investigations with the demo Kiné, at Practitioner"
  kubectl apply -f demo/manifests/demo.yaml >/dev/null
  check "the demo is back with its corpus: the Kiné's incidents, runbooks, support and deployments connectors are Ready (spec 11 §13)" \
    bash -c "for c in incidents runbooks support deployments; do ok=''; for _ in \$(seq 60); do [[ \$(kubectl -n $NS get takecareconnector \$c -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True ]] && { ok=1; break; }; sleep 5; done; [[ -n \$ok ]] || { echo \"connector \$c is not Ready\" >&2; exit 1; }; done"
  # Practitioner and its report connector first, still suspended: the
  # connectors applied again are pinned anew, and under the list's Enforce
  # the Kiné is equipped with them only once each has its tool-set digest
  # (spec 18 §5.2). It is unsuspended once Equipped, its agent given its
  # corpus' tools again and rolled out, so that no review meets a pod
  # being replaced.
  kubectl -n "$NS" patch takecarekine kine --type=merge \
    -p '{"spec":{"level":"Practitioner","connectors":{"report":"report"},"report":{"practitioner":"review"}}}' >/dev/null
  local servers
  for _ in $(seq 60); do
    servers="$(kubectl -n kagent get agent takecare-kine-kine -o jsonpath='{.spec.declarative.tools[*].mcpServer.name}')"
    [[ "$(kubectl -n "$NS" get takecarekine kine -o jsonpath='{.status.conditions[?(@.type=="Equipped")].reason}')" == Equipped &&
      "$servers" == *-incidents* && "$servers" == *-runbooks* && "$servers" == *-support* && "$servers" == *-deployments* ]] && break
    sleep 5
  done
  # Each connector pinned re-renders the agent: its pod serves the last
  # rendering only once the engine has rolled it out (as hack/bench-kine.sh
  # waits after a level change), once the engine has read its last change.
  local agen aobs
  for _ in $(seq 60); do
    read -r agen aobs < <(kubectl -n kagent get agent takecare-kine-kine -o jsonpath='{.metadata.generation} {.status.observedGeneration}{"\n"}')
    [[ -n "$agen" && "$agen" == "$aobs" ]] && break
    sleep 2
  done
  kubectl -n kagent rollout status deployment/takecare-kine-kine --timeout=300s >/dev/null ||
    log "the demo Kiné's agent did not roll out in 5 minutes"
  kubectl -n "$NS" patch takecarekine kine --type=merge -p '{"spec":{"suspend":false}}' >/dev/null
  check "the demo Kiné is Ready at Practitioner, bound to the report connector (spec 11 §7)" \
    bash -c "for _ in \$(seq 60); do [[ \$($kine='{.status.level} {.status.conditions[?(@.type==\"Ready\")].status}') == 'Practitioner True' ]] && exit 0; sleep 5; done; exit 1"
  rv="kubectl -n $NS get takecarereviews -o json"
  for _ in $(seq 120); do
    read -r n phase < <($rv | jq -r --arg i "${inv:-none}" "[.items[] | select(${mine})]"'
      | "\(length) \(map(.status.phase // "") | join(","))"')
    # One review naming it, ended, and none of the Kiné's left to run.
    if [[ "$n" == 1 && "$phase" =~ ^(Completed|Failed|Dropped)$ ]] &&
      [[ "$($rv | jq '[.items[] | select(.spec.kineRef.name == "kine" and ((.status.phase // "") | test("^(Queued|Running)?$")))] | length')" == 0 ]]; then
      break
    fi
    sleep 5
  done
  review="$($rv | jq -r --arg i "${inv:-none}" "[.items[] | select(${mine})][0].metadata.name // \"none\"")"
  local get="kubectl -n $NS get takecarereview $review -o jsonpath"
  check "one review of the Doc's investigation, by the Kiné, Investigation-triggered, Completed with its answer read (spec 11 §3, §6)" \
    bash -c "[[ \$($get='{.spec.trigger} {.spec.level} {.status.phase} {.status.reason}') == 'Investigation Practitioner Completed ' && -n \$($get='{.status.problem.statement}') ]]"
  check "at Practitioner it records the recurrence, the earlier undone action, a new one and the post-mortem draft (spec 11 §7, AC 5)" \
    bash -c "[[ \$($get='{.status.problem.recurrences[0].record} {.status.actionCounts.total} {.status.actionCounts.open} {.status.actions[?(@.origin==\"New\")].state}') == 'INC-2024-0312 3 2 Proposed' && -n \$($get='{.status.postMortem}') ]]"
  check "its usage is attributed and measured (spec 11 AC 6)" \
    bash -c "for _ in \$(seq 24); do s=\$($get='{.status.conditions[?(@.type==\"UsageAttributed\")].status}'); [[ -n \$s ]] && { [[ \$s == True && \$($get='{.status.usage.modelCalls}') -ge 1 ]]; exit; }; sleep 5; done; exit 1"
  for _ in $(seq 30); do
    [[ -n "$(kubectl -n "$NS" get takecarereview "$review" -o jsonpath='{.status.published}')" ]] && break
    sleep 2
  done
  fake_get fake-slack /messages >bin/demo/slack-review.json
  check "published once to the review destination, matching the golden (spec 11 §8, AC 5)" \
    bash -c "[[ \$($get='{.status.published.ok}') == true ]] && E2E_SLACK_MESSAGES='${PWD}/bin/demo/slack-review.json' E2E_REVIEW_CHANNEL='$TAKECARE_SLACK_REVIEW_CHANNEL' E2E_INVESTIGATION='${inv:-none}' E2E_REVIEW='$review' go test -tags e2e -count=1 ./test/e2e/ -run 'TestSlackReview\$'"
  check "a person's verdict on the review, with an item per action, is created and recorded (ADR 0023, spec 13 AC 26)" review_verdict "$review"
  check "the operator's log has no forbidden line after the Kiné's reviews" operator_not_forbidden
  [[ "$failed" -eq "$before" ]] && return
  echo "--- the Kiné's reviews"
  $rv | jq -r '.items[] | select(.spec.kineRef.name == "kine")
    | "\(.metadata.name) \(.spec.trigger) \(.spec.investigations // []) \(.status.phase // "") \(.status.reason // "")"' || true
  echo "--- the Kiné's EngineReady and its agent's pods (containers ready, restarts)"
  kubectl -n "$NS" get takecarekine kine \
    -o jsonpath='{.status.conditions[?(@.type=="EngineReady")].reason} {.status.conditions[?(@.type=="EngineReady")].message}{"\n"}' || true
  kubectl -n kagent get pods -l kagent=takecare-kine-kine \
    -o jsonpath='{range .items[*]}{.metadata.name} {.metadata.creationTimestamp} {range .status.containerStatuses[*]}{.name}={.ready}/{.restartCount} {end}{"\n"}{end}' || true
  echo "--- the fake model: counts, the last request's tools"
  fake_get fake-llm /stats
  echo
  fake_get fake-llm /last | jq -c '{model, roles: [.messages[]?.role], tools: ([.tools[]?.function.name] | sort)}' || true
  echo "--- the fake model's unknown requests"
  kubectl -n "$E2E_NS" logs deployment/fake-llm | grep 'unknown request' | tail -5 || true
}

# mecano_maintenance plays the Mécano's e2e step (spec 12 §17): the demo
# Mécano raised to Practitioner, bound to the propose connector on the
# fake forge's three repositories (GitHub and GitLab, protected, and the
# unprotected sandbox) and to the report connector's review destination;
# one on-demand maintenance, Completed with a draft pull request on the
# GitHub side and a draft merge request on the GitLab side on its branch,
# the sandbox named DefaultBranchUnprotected with no write on it, the
# inventory read from the cluster and the demo repository, published once
# to the fake Slack. Then, its repositories removed (no propose route),
# the next maintenance finds the same and posts nothing, as the weekly one
# would after a quiet week. On a failure it prints the maintenances, the
# fake forge's log lines and the fake model's unknown requests.
mecano_maintenance() {
  local before="$failed" mt="kubectl -n $NS get takecaremaintenance" forge
  local m="kubectl -n $NS get takecaremecano mecano -o jsonpath" agent="deployment/takecare-mecano-mecano" gen
  log "the demo Mécano at Practitioner, on the fake forge"
  check "the code connector reads the demo repository from the fake forge, the code-propose connector is Ready with propose_change classed propose (spec 12 §16)" \
    bash -c "for _ in \$(seq 60); do [[ \$(kubectl -n $NS get takecareconnector code -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True && \$(kubectl -n $NS get takecareconnector code-propose -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status} {.status.tools[?(@.name==\"propose_change\")].class}') == 'True propose' ]] && exit 0; sleep 5; done; exit 1"
  gen="$(kubectl -n kagent get "$agent" -o jsonpath='{.metadata.generation}' 2>/dev/null || echo 0)"
  kubectl -n "$NS" patch takecaremecano mecano --type=merge -p '{"spec":{"level":"Practitioner","report":{"practitioner":"review"},
    "connectors":{"propose":["code-propose"]},"maintenance":{"repositories":[
      {"connector":"code-propose","repository":"takecare-demo/platform"},
      {"connector":"code-propose","repository":"takecare-demo/infra/platform"},
      {"connector":"code-propose","repository":"takecare-demo/sandbox"}]}}}' >/dev/null
  check "the demo Mécano is Ready at Practitioner, its propose route enforced by the gateway (spec 12 §6.4)" \
    bash -c "for _ in \$(seq 60); do [[ \$($m='{.status.level} {.status.conditions[?(@.type==\"Ready\")].status} {.status.conditions[?(@.type==\"ConnectorsReady\")].status}') == 'Practitioner True True' ]] && exit 0; sleep 5; done; exit 1"
  mecano_agent_rolled "$agent" "$gen" with || log "the first maintenance is sent anyway"
  mecano_new e2e-maintenance
  # The agent's log of the first maintenance, before the next rendering
  # rolls its pod away: printed on a failure.
  kubectl -n kagent logs "$agent" --tail=200 >bin/demo/mecano-agent-first.log 2>&1 || true
  check "the maintenance is Completed at Practitioner, on demand, its answer read with its two findings (spec 12 §9)" \
    bash -c "[[ \$($mt e2e-maintenance -o jsonpath='{.spec.trigger} {.status.phase} {.status.reason} {.status.counts.findings}') == 'OnDemand Completed  2' ]]"
  # The demo Mécano's Bib (spec 16 §17.1, lot B2, AC 7): in force, every
  # route's -bib policy accepted, its EngineReady Ready, not BibPending.
  check "the demo Mécano's Bib is in force: every -bib policy accepted, EngineReady Ready (spec 16 §17.1)" \
    bash -c "for _ in \$(seq 60); do s=\$(kubectl -n $NS get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=mecano.mecano -o jsonpath='{range .items[*]}{.metadata.name}={.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status}{\"\\n\"}{end}' | grep -- '-bib='); [[ -n \$s && \$($m='{.status.conditions[?(@.type==\"EngineReady\")].reason}') == Ready ]] && ! grep -qv '=True\$' <<<\"\$s\" && exit 0; sleep 5; done; exit 1"
  check "its inventory holds the demo repository's HPA on autoscaling/v2beta2 and the drift of the demo application (spec 12 §4, AC 2)" \
    bash -c "$mt e2e-maintenance -o json | jq -e '[.status.inventory.apis[]? | select(.apiVersion == \"autoscaling/v2beta2\" and .kind == \"HorizontalPodAutoscaler\")] | length == 1' >/dev/null && $mt e2e-maintenance -o json | jq -e '[.status.inventory.components[]? | select(.key == \"ghcr.io/agaetis-it/takecare-agents-demo-app\" and .declared == \"0.5.0\" and .drift == \"Version\")] | length == 1' >/dev/null"
  forge="$(kubectl -n "$NS" logs deploy/takecare-fake-forge)"
  check "a draft pull request on the fake forge's GitHub side and a draft merge request on its GitLab side, on the maintenance's branch (spec 12 §6, AC 4)" \
    bash -c "[[ \$($mt e2e-maintenance -o json | jq -r '[.status.plan.pullRequests[]? | \"\(.repository) \(.branch) \(.url)\"] | sort | join(\";\")') == 'takecare-demo/infra/platform takecare/mecano/e2e-maintenance https://takecare-fake-forge.takecare-system.svc/takecare-demo/infra/platform/-/merge_requests/1;takecare-demo/platform takecare/mecano/e2e-maintenance https://takecare-fake-forge.takecare-system.svc/takecare-demo/platform/pull/1' ]] && [[ \$(grep '\"msg\":\"pull request opened\"' <<<\"\$1\" | grep -c '\"draft\":true') == 2 ]] && ! grep '\"msg\":\"pull request opened\"' <<<\"\$1\" | grep -q '\"draft\":false'" _ "$forge"
  check "the unprotected sandbox got no branch and no pull request, and is named DefaultBranchUnprotected in the blind spots (spec 12 §6.3.3, AC 7)" \
    bash -c "$mt e2e-maintenance -o json | jq -e '[.status.blindSpots[]? | select(.ref == \"takecare-demo/sandbox\" and (.reason | startswith(\"DefaultBranchUnprotected:\")))] | length == 1' >/dev/null && ! grep -q 'takecare-demo/sandbox' <<<\"\$1\"" _ "$forge"
  check "the fake forge saw no refused credential and no call the propose server never makes (spec 12 §6.2, AC 4)" \
    bash -c "! grep -q -e '\"msg\":\"unexpected call\"' -e '\"msg\":\"refused credential\"' -e '\"msg\":\"refused forced commit\"' <<<\"\$1\"" _ "$forge"
  check "its usage is attributed and measured (spec 12 AC 10)" \
    bash -c "for _ in \$(seq 24); do s=\$($mt e2e-maintenance -o jsonpath='{.status.conditions[?(@.type==\"UsageAttributed\")].status}'); [[ -n \$s ]] && { [[ \$s == True && \$($mt e2e-maintenance -o jsonpath='{.status.usage.modelCalls}') -ge 2 ]]; exit; }; sleep 5; done; exit 1"
  mecano_published e2e-maintenance
  fake_get fake-slack /messages >bin/demo/slack-mecano.json
  check "published once, to the review destination (spec 12 §11, AC 9)" \
    bash -c "[[ \$($mt e2e-maintenance -o jsonpath='{.status.published.ok} {.status.published.destination}') == 'true review' ]] && [[ \$(jq '[.[] | select(tostring | contains(\"Mécano · maintenance on demand\"))] | length' bin/demo/slack-mecano.json) == 1 ]] && [[ \$(jq -r '[.[] | select(tostring | contains(\"Mécano · maintenance on demand\"))][0].channel' bin/demo/slack-mecano.json) == '$TAKECARE_SLACK_REVIEW_CHANNEL' ]]"
  # The next maintenance, nothing changed: its repositories removed, the
  # agent is offered no propose_change (another fixture), and it finds the
  # same.
  gen="$(kubectl -n kagent get "$agent" -o jsonpath='{.metadata.generation}')"
  kubectl -n "$NS" patch takecaremecano mecano --type=json -p '[{"op":"remove","path":"/spec/maintenance/repositories"},{"op":"remove","path":"/spec/connectors/propose"}]' >/dev/null
  mecano_agent_rolled "$agent" "$gen" without || log "the next maintenance is sent anyway"
  mecano_new e2e-next
  mecano_published e2e-next
  fake_get fake-slack /messages >bin/demo/slack-mecano-next.json
  check "the next maintenance finds the same and posts nothing: unchanged since the first (spec 12 §11, AC 9)" \
    bash -c "[[ \$($mt e2e-next -o jsonpath='{.status.phase} {.status.counts.findings} {.status.published.ok} {.status.published.reason}') == 'Completed 2 true status only: findings unchanged since maintenance e2e-maintenance' ]] && [[ \$(jq '[.[] | select(tostring | contains(\"Mécano · maintenance on demand\"))] | length' bin/demo/slack-mecano-next.json) == 1 ]]"
  check "the operator's log has no forbidden line after the Mécano's maintenances" operator_not_forbidden
  [[ "$failed" -eq "$before" ]] && return
  echo "--- the Mécano's maintenances"
  kubectl -n "$NS" get takecaremaintenances -o json | jq -c '.items[] | {name: .metadata.name, phase: .status.phase, reason: .status.reason,
    counts: .status.counts, prs: [.status.plan.pullRequests[]?.url], blindSpots: .status.blindSpots, published: .status.published,
    started: .status.startedAt, engine: .status.engine, conditions: [.status.conditions[]? | "\(.type)=\(.status) \(.reason): \(.message)"]}' || true
  echo "--- the Mécano"
  kubectl -n "$NS" get takecaremecano mecano -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' || true
  echo "--- the fake forge's log"
  kubectl -n "$NS" logs deploy/takecare-fake-forge --tail=40 || true
  echo "--- the fake model's unknown requests"
  kubectl -n "$E2E_NS" logs deployment/fake-llm | grep 'unknown request' | tail -5 || true
  echo "--- the fake model: counts"
  fake_get fake-llm /stats || true
  echo
  echo "--- the Mécano's agent at the first maintenance: the end of its log, warnings and errors"
  grep -v -e '"GET /.well-known' -e 'UserWarning' -e '^  ' bin/demo/mecano-agent-first.log | tail -60 | cut -c1-500 || true
  echo "--- the Mécano's agent: its pods and the end of its log"
  kubectl -n kagent get pods -o wide | grep takecare-mecano || true
  kubectl -n kagent logs "$agent" --tail=80 2>&1 | cut -c1-400 || true
  echo "--- the operator's lines on the Mécano"
  kubectl -n "$NS" logs deploy/takecare-operator 2>/dev/null | grep -i -e mecano -e maintenance | grep -v '"Starting ' | tail -20 | cut -c1-600 || true
}

# mecano_new NAME creates an on-demand maintenance of the demo Mécano and
# waits for its end.
mecano_new() {
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareMaintenance
metadata: {name: $1, namespace: $NS}
spec:
  mecanoRef: {kind: TakeCareMecano, name: mecano}
  trigger: OnDemand
YAML
  for _ in $(seq 120); do
    [[ "$(kubectl -n "$NS" get takecaremaintenance "$1" -o jsonpath='{.status.phase}')" =~ ^(Completed|Failed|Dropped)$ ]] && return 0
    sleep 5
  done
}

# mecano_published NAME waits for a completed maintenance's publication
# record, posted or status only.
mecano_published() {
  for _ in $(seq 60); do
    [[ -n "$(kubectl -n "$NS" get takecaremaintenance "$1" -o jsonpath='{.status.published}')" ]] && return 0
    sleep 3
  done
}

# coach_ground puts the demo on the scenario peak-ceiling with its incident
# (spec 19 §13, §17): the first half of the Coach's e2e step. The three
# minutes that follow the scenery's first two are the quiet window the
# Coach's peak is projected from: the load is steady, and the peak the
# scenery plays starts later. That peak is not reviewed here: P-HPA needs
# five minutes at the maximum, which the bench waits for.
coach_ground() {
  log "the Coach's ground: the demo on peak-ceiling, its incident started"
  hack/demo.sh scenario peak-ceiling
  hack/demo.sh incident
  COACH_QUIET=$((($(date +%s) + 179) / 60 * 60))
  check "peak-ceiling's scenery is in place: checkout-api's autoscaler at 3 pods at most, the quota at 8 pods, orders-api's budget at its 2 pods (spec 19 §13)" \
    bash -c "[[ \$(kubectl -n demo-apps get hpa checkout-api -o jsonpath='{.spec.minReplicas} {.spec.maxReplicas}') == '2 3' && \$(kubectl -n demo-apps get resourcequota demo-apps -o jsonpath='{.spec.hard.pods}') == 8 && \$(kubectl -n demo-apps get pdb orders-api -o jsonpath='{.spec.minAvailable}') == 2 && \$(kubectl -n demo-apps get deployment orders-api -o jsonpath='{.status.readyReplicas}') == 2 ]]"
}

# coach_declared creates the Coach once the quiet window is over, with one
# coming peak at 300 % of it.
coach_declared() {
  local left=$((COACH_QUIET + 180 - $(date +%s))) next=$((($(date +%s) / 3600 + 720) * 3600)) c="kubectl -n $NS get takecarecoach coach -o jsonpath"
  ((left <= 0)) || sleep "$left"
  log "the Coach, with a coming peak at 300 % of the quiet window"
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareCoach
metadata: {name: coach, namespace: $NS}
spec:
  level: Apprentice
  scope: {namespaces: [demo-apps]}
  connectors: {cluster: [kubernetes], metrics: prometheus, report: report}
  report: {apprentice: review}
  reviews: {after: none}
  peaks: $(jq -cn --argjson n "$next" --argjson q "$COACH_QUIET" '[{name: "next", start: ($n | todate), end: ($n + 7200 | todate), loadPercent: 300,
    baseline: {from: ($q | todate), to: ($q + 180 | todate)}}]')
YAML
  check "the Coach is Ready at Apprentice and Equipped under the list's Enforce (spec 19 §3.1, spec 18 §5)" \
    bash -c "for _ in \$(seq 60); do [[ \$($c='{.status.level} {.status.conditions[?(@.type==\"Ready\")].status} {.status.conditions[?(@.type==\"Equipped\")].reason}') == 'Apprentice True Equipped' ]] && exit 0; sleep 5; done; exit 1"
}

# coach_review_new NAME asks the Coach for a silent review by hand, and
# coach_review_ended NAME waits for a review's end.
coach_review_new() {
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePeakReview
metadata: {name: $1, namespace: $NS}
spec:
  coachRef: {kind: TakeCareCoach, name: coach}
  trigger: OnDemand
  silent: true
YAML
}
coach_review_ended() {
  for _ in $(seq 120); do
    [[ "$(kubectl -n "$NS" get takecarepeakreview "$1" -o jsonpath='{.status.phase}')" =~ ^(Completed|Failed|Dropped)$ ]] && return 0
    sleep 5
  done
}

# coach_canaries REVIEW prints how long the canaries of a review took, in
# milliseconds: its span "check call rule" in Jaeger. Nothing when it has
# none.
coach_canaries() {
  local trace pf ms=""
  trace="$(kubectl -n "$NS" get takecarepeakreview "$1" -o jsonpath='{.status.traceID}')"
  kubectl -n "$NS" port-forward svc/jaeger 18688:16686 >/dev/null 2>&1 &
  pf=$!
  for _ in $(seq 12); do
    sleep 5
    ms="$(curl -s "http://localhost:18688/api/traces/${trace:-none}" |
      jq -r '[.data[0].spans[]? | select(.operationName == "check call rule") | .duration / 1000 | floor] | first // empty' 2>/dev/null)" || ms=""
    [[ -n "$ms" ]] && break
  done
  kill "$pf" 2>/dev/null || true
  echo "$ms"
}

# coach_reviews checks the Coach's reviews (spec 19 §17), on the real
# gateway, Prometheus and API server, with the fake model's answer
# (test/fakellm/testdata/e2e/coach-review.json). Its PeakDeclared review:
# the metrics route proven, the scenery's findings (others may join them
# on a small runner, so they are looked for, not counted; the bench holds
# the exact list), the agent's words, the floor, one post. A silent one
# posts nothing. Then the argument rule of a scope that moved: 63 names
# beside demo-apps, replaced four times, leave the 192 namespaces a proof
# tries at most. A connector that answers nobody declares these names: the
# rule holds those a cluster connector declares. The next review sends 195 canaries, one on each of them
# and three fixed; Proven says that the gateway refused every one with the
# rule's 403, in the minute they have. How long they took is printed.
coach_reviews() {
  local before="$failed" rv="" c="kubectl -n $NS get takecarecoach coach -o jsonpath" posts="[.[] | select(tostring | contains(\"Coach · \"))]" names round ms
  local policy="agentgatewaypolicy/role-coach-5-coach-mcp-10-prometheus-calls" note='{.metadata.annotations.takecare\.agaetis\.fr/call-rule-namespaces}'
  log "the Coach's reviews"
  for _ in $(seq 120); do
    rv="$(kubectl -n "$NS" get takecarepeakreviews -o jsonpath='{range .items[?(@.spec.trigger=="PeakDeclared")]}{.metadata.name}{"\n"}{end}' | head -1)"
    [[ -n "$rv" ]] && break
    sleep 5
  done
  coach_review_ended "${rv:-none}"
  local get="kubectl -n $NS get takecarepeakreview ${rv:-none} -o"
  check "one PeakDeclared review of the new Coach, Completed, its answer read (spec 19 §7, §9)" \
    bash -c "[[ \$($get jsonpath='{.spec.coachRef.name} {.spec.peaks[0]} {.status.phase} {.status.reason}') == 'coach next Completed ' && \$(kubectl -n $NS get takecarepeakreviews -o json | jq '[.items[] | select(.spec.trigger == \"PeakDeclared\")] | length') == 1 ]]"
  check "its canaries proved the argument rule of its metrics route on the gateway (spec 19 §11)" \
    bash -c "[[ \$($get jsonpath='{.status.metricsRoute.connector} {.status.metricsRoute.verdict}') == 'prometheus Proven' ]]"
  check "its findings hold checkout-api's maximum, the quota and orders-api's budget, its verdict NotReady (spec 19 §5)" \
    bash -c "$get json | jq -e '([.status.findings[]? | \"\\(.id) \\(.severity)\"] | contains([\"H-MAX/next/demo-apps/Deployment/checkout-api Gives\", \"R-QUO/next/demo-apps/ResourceQuota/demo-apps Gives\", \"D-ZERO/next/demo-apps/Deployment/orders-api Tight\"])) and .status.verdicts[0].verdict == \"NotReady\"' >/dev/null"
  check "the agent's words are beside the facts they are about: the peak's summary and the first finding's text (spec 19 §9)" \
    bash -c "$get json | jq -e '(.status.verdicts[0].summary // \"\" | startswith(\"checkout-api gives first\")) and ([.status.findings[]? | select(.check == \"H-MAX\") | .text // \"\" | startswith(\"Gives first\")] == [true])' >/dev/null"
  check "the floor of the coming peak is on the Coach's status, checkout-api's line in it (spec 19 §6.3)" \
    bash -c "for _ in \$(seq 12); do $c='{range .status.floor[*]}{.peak} {.workload.name}{\"\\n\"}{end}' | grep -qx 'next checkout-api' && exit 0; sleep 5; done; exit 1"
  for _ in $(seq 60); do
    [[ -n "$(kubectl -n "$NS" get takecarepeakreview "${rv:-none}" -o jsonpath='{.status.published}')" ]] && break
    sleep 3
  done
  fake_get fake-slack /messages >bin/demo/slack-coach.json
  check "it is published once, to the review destination (spec 19 §10)" \
    bash -c "[[ \$($get jsonpath='{.status.published.ok} {.status.published.destination}') == 'true review' && \$(jq -c '${posts} | map(.channel)' bin/demo/slack-coach.json) == '[\"$TAKECARE_SLACK_REVIEW_CHANNEL\"]' ]]"
  check "its usage is attributed and measured (spec 19 §9)" \
    bash -c "for _ in \$(seq 24); do s=\$($get jsonpath='{.status.conditions[?(@.type==\"UsageAttributed\")].status}'); [[ -n \$s ]] && { [[ \$s == True && \$($get jsonpath='{.status.usage.modelCalls}') -ge 1 ]]; exit; }; sleep 5; done; exit 1"
  coach_review_new e2e-peaks
  coach_review_ended e2e-peaks
  # Its publication would follow the measure of its usage.
  for _ in $(seq 24); do
    [[ -n "$(kubectl -n "$NS" get takecarepeakreview e2e-peaks -o jsonpath='{.status.conditions[?(@.type=="UsageAttributed")].status}')" ]] && break
    sleep 5
  done
  sleep 10
  fake_get fake-slack /messages >bin/demo/slack-coach-silent.json
  check "a silent review by hand is Completed on every coming peak and posts nothing (spec 19 §3.3)" \
    bash -c "[[ \$(kubectl -n $NS get takecarepeakreview e2e-peaks -o jsonpath='{.status.phase} {.status.peaks[*].name}') == 'Completed next' && \$(jq '${posts} | length' bin/demo/slack-coach-silent.json) == 1 ]]"
  log "the Coach's scope: 63 names beside demo-apps, replaced four times"
  names="$(jq -cn '[range(0; 5) as $r | range(1; 64) | "e2e-gone-\($r)-\(.)"]')"
  kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata: {name: e2e-places, namespace: $NS}
spec:
  types: [cluster]
  kubernetes: {namespaces: ${names}}
  mcp: {url: http://e2e-places.${NS}.svc:8080/mcp}
YAML
  kubectl -n "$NS" patch takecarecoach coach --type=merge -p '{"spec":{"connectors":{"cluster":["kubernetes","e2e-places"]}}}' >/dev/null
  for round in 0 1 2 3 4; do
    names="$(jq -cn --arg r "$round" '["demo-apps"] + [range(1; 64) | "e2e-gone-\($r)-\(.)"]')"
    kubectl -n "$NS" patch takecarecoach coach --type=merge -p "{\"spec\":{\"scope\":{\"namespaces\":${names}}}}" >/dev/null
    # Each scope is in the rule before the next takes its place.
    for _ in $(seq 60); do
      [[ ",$(kubectl -n "$NS" get "$policy" -o jsonpath="$note")," == *",e2e-gone-${round}-63,"* ]] && break
      sleep 1
    done
  done
  check "the rule's policy remembers the 192 newest namespaces that left the scope, beside its 64 (spec 19 §11)" \
    bash -c "[[ \$(kubectl -n $NS get $policy -o jsonpath='$note' | tr ',' '\\n' | sort -u | wc -l | tr -d ' ') == 256 ]]"
  coach_review_new e2e-scope
  coach_review_ended e2e-scope
  ms="$(coach_canaries e2e-scope)"
  log "the review's 195 canaries took ${ms:-an unknown number of} ms"
  check "the gateway refused each of the 195 canaries with the rule's 403: the route is Proven (spec 19 §11)" \
    bash -c "[[ \$(kubectl -n $NS get takecarepeakreview e2e-scope -o jsonpath='{.status.metricsRoute.verdict}') == Proven ]]"
  check "the 195 canaries took less than the minute they have (${ms:-not measured} ms)" \
    test "${ms:-60000}" -lt 60000
  check "the operator's log has no forbidden line after the Coach's reviews" operator_not_forbidden
  kubectl -n "$NS" delete takecarecoach coach --timeout=60s >/dev/null || true
  kubectl -n "$NS" delete takecareconnector e2e-places --timeout=60s >/dev/null || true
  [[ "$failed" -eq "$before" ]] && return
  echo "--- the Coach's reviews (no text of the agent's)"
  kubectl -n "$NS" get takecarepeakreviews -o json | jq -c '.items[] | {name: .metadata.name, trigger: .spec.trigger, phase: .status.phase, reason: .status.reason,
    route: .status.metricsRoute, verdicts: [.status.verdicts[]? | {peak, verdict}], findings: [.status.findings[]? | {id, severity, facts}],
    blindSpots: .status.blindSpots, notes: .status.notes, published: .status.published, started: .status.startedAt, completed: .status.completedAt}' || true
  echo "--- demo-apps: the autoscaler, the quota and the pods"
  kubectl -n demo-apps get hpa,resourcequota,pdb,pods -o wide || true
  echo "--- the fake model's unknown requests"
  kubectl -n "$E2E_NS" logs deployment/fake-llm | grep 'unknown request' | tail -5 || true
  echo "--- the operator's lines on the Coach"
  kubectl -n "$NS" logs deploy/takecare-operator 2>/dev/null | grep -i -e coach -e 'metrics route' | grep -v '"Starting ' | tail -20 | cut -c1-600 || true
}

# survey_reasons: the operator says why it created each Registration
# survey (spec 10 §3): the install's names what was added, and the one
# after the e2e removed the Doc east's agent names that removal.
survey_reasons() {
  local reasons=""
  for _ in $(seq 36); do
    reasons="$(kubectl -n "$NS" get takecaresurveys -o json |
      jq -r '[.items[] | select(.spec.trigger == "Registration") | .spec.reason // ""] | join("\n")')"
    if grep -q '^the registrations changed: .* added' <<<"$reasons" &&
      grep -qF 'agent kagent/takecare-doc-east removed' <<<"$reasons"; then
      return 0
    fi
    sleep 5
  done
  echo "Registration surveys' reasons: ${reasons}"
  return 1
}

# The words of the recorded Doc's answer, of its instructions and of two
# tool outputs (the demo app's log line, internal/demoapp/app.go, and
# RB-014's procedure as runbooks_get returns it,
# internal/demo/corpus/seed/runbooks.json): a dump holds none of them. Each
# is content's own words, never a phrase a component writes too: a bare
# "connection reset by peer" is also the network error kagent's events
# report about a server that went away.
DUMP_MARKERS=("Ruled-out leads" "on-call diagnostician of a TakeCare staff" "db connection reset by peer, retrying"
  "recycle BEFORE the most impatient element of the path")

# bench_dump: a bench whose wait runs out stops only after hack/dump.sh has
# saved the cluster's state (spec 04): every file is there and not empty,
# the agents' log says it is filtered, and no file holds the recorded
# answer, a prompt, a tool output or the masked alert's card and email.
bench_dump() {
  local out d f m
  if out="$(BENCH_SETTLE_SECONDS=0 BENCH_DIR="$(mktemp -d)" DUMP_DIR="$(mktemp -d)" hack/bench.sh 1 2>&1)"; then
    echo "the bench did not stop: ${out}"
    return 1
  fi
  d="$(sed -n 's/.*dump: //p' <<<"$out" | tail -1)"
  [[ -n "$d" && -d "$d" ]] || { echo "no dump directory in: ${out}"; return 1; }
  for f in README.txt records.json roles.json pods.txt events-takecare-system.txt events-kagent.txt \
    events-demo-apps.txt operator.log agents.log tasks.json guards.json operator-before-restart.log hooks.txt node-images.txt; do
    [[ -s "${d}/${f}" ]] || { echo "dump ${f}: missing or empty"; return 1; }
  done
  head -1 "${d}/agents.log" | grep -q '^# filtered' || { echo "agents.log: no filtered header"; return 1; }
  grep -q "takecare-operator before its restart: replaced at .*; its log saved before" "${d}/README.txt" ||
    { echo "README.txt: no line for the operator's replaced pod"; return 1; }
  jq -e 'type == "array" and length > 0' "${d}/records.json" >/dev/null || { echo "records.json: no record"; return 1; }
  jq -e 'type == "array" and length > 0' "${d}/guards.json" >/dev/null || { echo "guards.json: no counter"; return 1; }
  for m in "${DUMP_MARKERS[@]}" "$MASKED_CARD" "$MASKED_EMAIL"; do
    if grep -rlF -- "$m" "$d"; then
      echo "the dump holds '${m}'"
      return 1
    fi
  done
}

# record replaces the fixtures with a real model's conversation: the fake
# model in record mode, forwarding to FAKELLM_UPSTREAM with the key
# FAKELLM_UPSTREAM_KEY (or TAKECARE_MODEL_API_KEY from the environment or
# .env), for the model FAKELLM_UPSTREAM_MODEL (both by default the demo's).
# Run on a demo brought up by `hack/e2e.sh run` or `fakes` + `demo.sh up`;
# costs one real investigation.
record() {
  record_mode
  hack/demo.sh reset
  hack/demo.sh incident
  hack/demo.sh verdict
  fake_get fake-llm /recorded | fixture_clean >"${FIXTURES}/proxy-timeout.json"
  echo "recorded into ${FIXTURES}/proxy-timeout.json: review it like code, then run make e2e"
}

# record_intendant replaces the Intendant's fixture with a real model's
# answer to one survey of the demo: its agent pass alone (spec 10 §5).
# Costs one survey's pass on the real model.
record_intendant() {
  record_mode
  kubectl -n "$NS" delete takecaresurvey e2e-record --ignore-not-found >/dev/null
  kubectl apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: {name: e2e-record, namespace: $NS}
spec:
  intendantRef: {kind: TakeCareIntendant, name: intendant}
EOF
  local phase=""
  for _ in $(seq 150); do
    phase="$(kubectl -n "$NS" get takecaresurvey e2e-record -o jsonpath='{.status.phase}')"
    [[ "$phase" =~ ^(Completed|Failed|Dropped)$ ]] && break
    sleep 5
  done
  echo "survey ${phase:-not ended}; its agent layer: $(kubectl -n "$NS" get takecaresurvey e2e-record -o jsonpath='{.status.layers[?(@.name=="agent")]}')"
  fake_get fake-llm /recorded | fixture_clean >"${FIXTURES}/intendant-pass.json"
  echo "recorded into ${FIXTURES}/intendant-pass.json: read it whole, review it like code, then run make e2e"
}

# fixture_clean reads a recording on stdin and writes it in the hand-written
# fixtures' shape: the model's tool calls, its final content and its token
# counts, nothing of the provider's (its name, the real model, tiers, ids,
# cost, reasoning text or encrypted reasoning). The model is the one the
# request named, ids and tool call ids are sequential.
fixture_clean() {
  jq '{source, date, exchanges: [.exchanges | to_entries[] | .key as $i | .value | {
        fingerprint,
        response: {
          id: "e2e-\($i + 1)", object: "chat.completion", created: (1793433601 + $i), model: .fingerprint.model,
          choices: [.response.choices[] | {index, finish_reason, message: ({role: .message.role, content: .message.content}
            + (if ((.message.tool_calls // []) | length) > 0
               then {tool_calls: [.message.tool_calls | to_entries[] | {id: "call_\($i + 1)_\(.key + 1)", type: "function", function: {name: .value.function.name, arguments: .value.function.arguments}}]}
               else {} end))}],
          usage: {prompt_tokens: .response.usage.prompt_tokens, completion_tokens: .response.usage.completion_tokens, total_tokens: .response.usage.total_tokens}
        }}]}'
}

# record_mode turns the fake model into a recording proxy to a real model.
record_mode() {
  local key="${FAKELLM_UPSTREAM_KEY:-${REAL_MODEL_API_KEY:-}}"
  if [[ -z "$key" && -f .env ]]; then
    # shellcheck disable=SC1091
    key="$(set -a && source .env && printf '%s' "${TAKECARE_MODEL_API_KEY:-}")"
  fi
  [[ -n "$key" ]] || { echo "FAKELLM_UPSTREAM_KEY (a real model key) is required" >&2; exit 1; }
  printf '%s' "$key" | kubectl -n "$E2E_NS" create secret generic fake-llm-upstream \
    --from-file=key=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # By default, the demo's own provider and model (values-demo.yaml).
  local upstream model
  upstream="${FAKELLM_UPSTREAM:-$(awk '$1 == "baseURL:" {print $2; exit}' charts/takecare/values-demo.yaml)}"
  model="${FAKELLM_UPSTREAM_MODEL:-$(awk '$1 == "model:" {print $2; exit}' charts/takecare/values-demo.yaml)}"
  [[ -n "$upstream" && -n "$model" ]] || { echo "no provider or model in values-demo.yaml: set FAKELLM_UPSTREAM and FAKELLM_UPSTREAM_MODEL" >&2; exit 1; }
  local patch='[{"op":"replace","path":"/spec/template/spec/containers/0/args","value":["--mode=record","--upstream='"$upstream"'","--upstream-model='"$model"'","--api-key-file=/upstream/key","--out=/tmp/recorded.json"]}'
  # The volumes once: a second recording on the same cluster replaces the
  # args only (a restarted pod starts a new recording).
  if ! kubectl -n "$E2E_NS" get deployment fake-llm -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -qw upstream; then
    patch+=',{"op":"add","path":"/spec/template/spec/volumes/-","value":{"name":"upstream","secret":{"secretName":"fake-llm-upstream"}}}'
    patch+=',{"op":"add","path":"/spec/template/spec/volumes/-","value":{"name":"tmp","emptyDir":{}}}'
    patch+=',{"op":"add","path":"/spec/template/spec/containers/0/volumeMounts/-","value":{"name":"upstream","mountPath":"/upstream","readOnly":true}}'
    patch+=',{"op":"add","path":"/spec/template/spec/containers/0/volumeMounts/-","value":{"name":"tmp","mountPath":"/tmp"}}'
  fi
  kubectl -n "$E2E_NS" patch deployment fake-llm --type=json -p "${patch}]" >/dev/null
  kubectl -n "$E2E_NS" rollout restart deployment/fake-llm >/dev/null
  kubectl -n "$E2E_NS" rollout status deployment/fake-llm --timeout=120s >/dev/null
}

# The agents' log lines status prints: hack/dump.sh's filter (a level, a
# task's life or an error, never a line that names content) for the
# engine's container; the Bib sidecar's access log (methods, path and
# query, statuses, durations: no body, no header). Then, for every
# container and kagent's events, no line naming a credential: a database
# URL (kagent's controller logs its own), a URL with a user, an
# Authorization header, a bearer or a JWT, a password, an API key, a
# Slack token, a token, a secret or a cookie (a query string can carry
# one).
AGENT_KEEP='(ERROR|WARN|error|warn|[Tt]ask|cancel|[Tt]imeout|[Ss]tart|[Ss]hutdown|[Ee]xception|Traceback)'
AGENT_DROP='([Cc]ontent|[Pp]rompt|[Mm]essage|"text"|[Aa]rguments|[Rr]esult|[Aa]rtifact|[Hh]istory|[Pp]arts)'
CREDENTIAL_DROP='(postgres|mysql|sqlite|database|dsn|://[^/[:space:]]*@|authorization|bearer|eyJ[A-Za-z0-9_-]{8,}|passw|api[_-]?key|xox[a-z]-|token|secret|cookie)'

# credential_free reads lines on stdin and leaves out every line naming a
# credential (CREDENTIAL_DROP).
credential_free() {
  grep -viE -- "$CREDENTIAL_DROP" || true
}

# agent_logs POD prints the filtered log of every container of a kagent
# agent pod, the previous instance's too when it restarted.
agent_logs() {
  local c keep restarts prev
  for c in $(kubectl -n kagent get "$1" -o jsonpath='{.spec.containers[*].name}'); do
    keep="$AGENT_KEEP"
    [[ "$c" == takecare-bib ]] && keep='.'
    restarts="$(kubectl -n kagent get "$1" -o jsonpath="{.status.containerStatuses[?(@.name==\"${c}\")].restartCount}")" || true
    for prev in false true; do
      [[ "$prev" == false || "${restarts:-0}" -gt 0 ]] || continue
      echo "## ${1#pod/} ${c}, restarts: ${restarts:-0}$([[ "$prev" == false ]] || echo ', the previous instance')"
      { kubectl -n kagent logs "$1" -c "$c" --tail=300 --timestamps --previous="$prev" 2>&1 |
        grep -E -- "$keep" | grep -vE -- "$AGENT_DROP" | credential_free; } || true
    done
  done
}

# status prints the cluster's state after a failed run: the pods not
# running, the TakeCare objects, the surveys that did not Complete, the
# Intendant's, the Doc's and the e2e Guide's agents (logs filtered, the
# Guide's Bib access log showing how its tool calls ended) with kagent's events,
# and the logs of the operator and the fakes.
status() {
  kubectl get pods -A --field-selector=status.phase!=Running,status.phase!=Succeeded || true
  kubectl get takecare -A || true
  kubectl -n "$NS" get takecareinvestigations -o yaml || true
  local s pod
  for s in $(kubectl -n "$NS" get takecaresurveys -o json | jq -r '.items[] | select(.status.phase != "Completed") | .metadata.name'); do
    kubectl -n "$NS" get takecaresurvey "$s" -o yaml --show-managed-fields=false || true
  done
  { kubectl -n kagent get events --sort-by=.lastTimestamp 2>&1 | credential_free; } || true
  for pod in $(kubectl -n kagent get pods -o name | grep -E '^pod/takecare-(intendant-intendant|doc-doc|guide-e2e)-'); do
    agent_logs "$pod"
  done
  kubectl -n "$NS" logs deployment/takecare-operator --tail=200 || true
  kubectl -n "$E2E_NS" logs deployment/fake-llm --tail=100 || true
  kubectl -n "$E2E_NS" logs deployment/fake-slack --tail=50 || true
  # The demo's Grafana (charts/takecare/values-demo.yaml): its pod in full
  # (probes, limits, restarts, last state; Secret references, never their
  # values), its namespace's events, and the logs of Grafana and of its
  # sidecar, the previous container's included.
  kubectl -n takecare-grafana describe pods || true
  kubectl -n takecare-grafana get events --sort-by=.lastTimestamp || true
  kubectl -n takecare-grafana logs deployment/grafana --all-containers --prefix --tail=100 || true
  kubectl -n takecare-grafana logs deployment/grafana --all-containers --prefix --tail=100 --previous 2>/dev/null || true
}

case "${1:-run}" in
  run) run ;;
  record) record ;;
  record-intendant) record_intendant ;;
  fakes) fakes ;;
  status) status ;;
  down) hack/demo.sh down ;;
  *) echo "usage: $0 [run|fakes|record|record-intendant|status|down]" >&2; exit 1 ;;
esac
