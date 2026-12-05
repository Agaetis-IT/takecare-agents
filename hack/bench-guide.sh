#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The Guide bench (spec 16 §13): N passes of each question of
# test/bench/guide/scenarios.yaml, asked through the Rope by a team's
# assistant of a test issuer, to a Guide at Practitioner on the demo ground,
# with a real model. Each answer is scored with deterministic matchers
# (go run ./test/bench/guide): its facts, its sources, a runbook's step
# order, the artifact's outcome (Answered, or Refused for the Guide's own
# refusal, spec 16 §5.4) and no claim of action.
#
# For the run only, nothing of it kept in the repository:
#   - a private CA, made here, signs two certificates: the Rope Gateway's,
#     for its host, and the test issuer's JWKS host's;
#     their keys are P-256 written on the named curve (`genpkey -pkeyopt
#     ec_param_enc:named_curve`) and signed with SHA-256: macOS's LibreSSL
#     otherwise writes explicit curve parameters and signs with SHA-1, which
#     Go and kubectl refuse, as hack/demo-forge.sh explains;
#   - the test issuer: an RSA key made here, its JWKS served over https in
#     the demo cluster by the fake Slack image in its Rope mode, built from
#     this tree and imported; the approved list names its CA with
#     caConfigMap, so the gateway fetches the keys through a backend that
#     verifies that CA (spec 16 §8);
#   - the Rope, turned on in the demo release (helm upgrade --reuse-values,
#     as hack/chart-smoke.sh does); agentgateway's controller fetches the
#     issuer's keys, so the Rope's proxy needs no egress for them;
#   - the approved list main (one assistant of the test issuer) and the
#     TakeCareGuide bench, which reads the demo's runbooks, incidents, Map
#     and cluster in demo-apps.
# All of it is removed on every exit, and the Rope turned off again. The
# keys live in a temporary directory removed on exit.
#
# The chart of this tree serves the operator's Rope endpoint whenever the
# Rope is on (its Service takecare-operator-rope, spec 16 G3b).
#
# One call at a time. Each run's usage is its record's (status.usage, the
# engine's task, spec 16 §12), with its UsageAttributed condition.
# BENCH_MAX_COST=<USD> stops the bench, with its report, when the next run
# could take the total past it (the dearest run so far as the guess), or
# when a run's cost is not measured. The number of runs, printed before any
# call, is scenarios × N.
#
# Writes guide-report-<date>.json to BENCH_DIR (default test/bench): ids,
# counts, states, fixed phrases and metrics, never a question's or an
# answer's text. BENCH_MIN=<k> exits 1 when a scenario has fewer than k
# runs ok out of N: bars are per scenario, never pooled. BENCH_SCENARIOS
# ("id id ...") plays only those. A wait longer than BENCH_SETTLE_SECONDS
# (default 900) stops the bench after hack/dump.sh has saved the cluster's
# state.
# Usage: hack/bench-guide.sh [N]   (default 5)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
set -a
# shellcheck disable=SC1091
source hack/versions.env
set +a
# shellcheck source=hack/run-window.sh
source hack/run-window.sh

N="${1:-5}"
[[ "$N" =~ ^[1-9][0-9]*$ ]] || { echo "N must be a positive integer" >&2; exit 1; }
MAX_COST="${BENCH_MAX_COST:-}"
[[ -z "$MAX_COST" || "$MAX_COST" =~ ^[0-9]+(\.[0-9]+)?$ ]] || { echo "BENCH_MAX_COST must be an amount in USD" >&2; exit 1; }
[[ -z "${BENCH_MIN:-}" || "$BENCH_MIN" =~ ^[0-9]+$ ]] || { echo "BENCH_MIN must be a number of runs" >&2; exit 1; }
SETTLE="${BENCH_SETTLE_SECONDS:-900}"
[[ "$SETTLE" =~ ^[0-9]+$ ]] || { echo "BENCH_SETTLE_SECONDS must be a number of seconds" >&2; exit 1; }
CLUSTER=takecare-demo
NS=takecare-system
GUIDE=bench
LIST=main
SCENARIOS=test/bench/guide/scenarios.yaml
ROPE_HOST=rope.bench.test
ROPE_PORT="${BENCH_ROPE_PORT:-18443}"
ISSUER_NAME=bench-guide-issuer
ISSUER_HOST="${ISSUER_NAME}.${NS}.svc.cluster.local"
ISSUER="https://${ISSUER_HOST}:8443"
SUBJECT=bench-guide-assistant
AUDIENCE=takecare-rope
IMAGE="${IMAGE_REGISTRY}/takecare-agents-fake-slack:local-bench-guide"
HELM="${HELM:-bin/helm-${HELM_VERSION}}"
export KUBECONFIG="${PWD}/bin/${CLUSTER}.kubeconfig"
export HELM_REPOSITORY_CONFIG="${PWD}/bin/helm/repositories.yaml" HELM_REPOSITORY_CACHE="${PWD}/bin/helm/cache"

log() { printf '\033[1;34m==>\033[0m %s %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
dump_armed=false
report=""
die() {
  printf '\033[1;31merror:\033[0m %s\n' "$*" >&2
  if $dump_armed; then
    local d
    if d="$(hack/dump.sh "bench-guide: $*" | tail -1)"; then
      log "dump: ${d}"
      [[ -n "$report" && -f "$report" ]] && jq --arg d "$(basename "$d")" '.dump = $d' "$report" >"$report.tmp" && mv "$report.tmp" "$report"
    else
      log "the dump failed"
    fi
  fi
  exit 1
}

[[ -f "$KUBECONFIG" ]] || die "no demo: make demo-up first"
[[ -x "$HELM" ]] || die "no ${HELM}: make demo-up first"
# The bench needs the Rope, the approved list and the name bench to itself.
[[ "$("$HELM" get values takecare -n "$NS" -o json | jq -r '.rope.enabled // false')" == false ]] ||
  die "the demo's Rope is on: the bench turns it on and off itself"
[[ -z "$(kubectl get takecareapprovedlist "$LIST" --ignore-not-found -o name)" ]] ||
  die "the approved list ${LIST} exists: the bench writes its own"
[[ -z "$(kubectl -n "$NS" get takecareguide "$GUIDE" --ignore-not-found -o name)" ]] ||
  die "a Guide ${GUIDE} exists: the bench creates its own"

WORK="$(mktemp -d)"
ROPE_ON=false
PF=""
cleanup() {
  [[ -z "$PF" ]] || kill "$PF" 2>/dev/null || true
  kubectl -n "$NS" delete takecareguide "$GUIDE" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl delete takecareapprovedlist "$LIST" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete deployment/"$ISSUER_NAME" service/"$ISSUER_NAME" configmap/"$ISSUER_NAME"-jwks configmap/"$ISSUER_NAME"-ca \
    secret/"$ISSUER_NAME"-tls secret/bench-guide-rope-tls --ignore-not-found --wait=false >/dev/null 2>&1 || true
  if $ROPE_ON; then
    if "$HELM" upgrade takecare charts/takecare -n "$NS" --reuse-values --set rope.enabled=false --wait=hookOnly --timeout 10m >/dev/null; then
      log "the demo's Rope is off again"
    else
      log "could not turn the demo's Rope off: ${HELM} upgrade takecare charts/takecare -n ${NS} --reuse-values --set rope.enabled=false"
    fi
  fi
  rm -rf "$WORK"
  # Last: whether the machine slept during the run (the report marked).
  power_guard "${report:-}"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

go build -o "$WORK/guide" ./test/bench/guide
listed="$("$WORK/guide" list -file "$SCENARIOS")" || die "${SCENARIOS} is not valid"
REF="$(head -1 <<<"$listed")"
read -r -a ids <<<"$(tail -n +2 <<<"$listed" | tr '\n' ' ')"
if [[ -n "${BENCH_SCENARIOS:-}" ]]; then
  read -r -a ids <<<"$BENCH_SCENARIOS"
  for id in "${ids[@]}"; do
    tail -n +2 <<<"$listed" | grep -qx -- "$id" || die "no scenario ${id} in ${SCENARIOS}"
  done
fi
log "${#ids[@]} scenarios × ${N} passes: $((${#ids[@]} * N)) runs on the real model, one call each"

log "the test issuer and the private CA (${WORK}, removed on exit)"
"$WORK/guide" issuer -dir "$WORK"
(
  cd "$WORK"
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
  openssl req -x509 -new -key ca.key -sha256 -days 1 -subj /CN=bench-guide-ca -out ca.crt
  for host in "$ROPE_HOST" "$ISSUER_HOST"; do
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out "${host}.key"
    openssl req -new -key "${host}.key" -sha256 -subj "/CN=${host}" -out "${host}.csr"
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$host" >"${host}.ext"
    openssl x509 -req -in "${host}.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 1 -sha256 -extfile "${host}.ext" -out "${host}.crt"
  done
) >/dev/null 2>&1 || die "openssl could not make the bench's CA and certificates"

log "building and importing the test issuer's image (${IMAGE})"
docker build --build-arg GO_BUILD_IMAGE="$GO_BUILD_IMAGE" --build-arg RUNTIME_IMAGE="$RUNTIME_IMAGE" \
  --build-arg GO_LICENSES_VERSION="$GO_LICENSES_VERSION" --build-arg COMPONENT=fake-slack \
  --label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash=bench-guide -t "$IMAGE" . >/dev/null ||
  die "the fake Slack image did not build"
# Direct mode, as hack/preload-images.sh import explains.
k3d image import --mode direct -c "$CLUSTER" "$IMAGE" >/dev/null || die "k3d image import failed"

dump_armed=true
kubectl -n "$NS" create secret tls bench-guide-rope-tls --cert="${WORK}/${ROPE_HOST}.crt" --key="${WORK}/${ROPE_HOST}.key" >/dev/null
kubectl -n "$NS" create secret tls "$ISSUER_NAME"-tls --cert="${WORK}/${ISSUER_HOST}.crt" --key="${WORK}/${ISSUER_HOST}.key" >/dev/null
kubectl -n "$NS" create configmap "$ISSUER_NAME"-ca --from-file=ca.crt="${WORK}/ca.crt" >/dev/null
kubectl -n "$NS" create configmap "$ISSUER_NAME"-jwks --from-file=jwks.json="${WORK}/jwks.json" >/dev/null
kubectl apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: { name: ${ISSUER_NAME}, namespace: ${NS} }
spec:
  selector: { matchLabels: { app: ${ISSUER_NAME} } }
  template:
    metadata: { labels: { app: ${ISSUER_NAME} } }
    spec:
      containers:
        - name: issuer
          image: ${IMAGE}
          imagePullPolicy: Never
          args: [--rope-jwks-file=/jwks/jwks.json, --listen=:8443, --rope-tls-cert=/tls/tls.crt, --rope-tls-key=/tls/tls.key]
          volumeMounts: [{ name: jwks, mountPath: /jwks }, { name: tls, mountPath: /tls }]
      volumes:
        - { name: jwks, configMap: { name: ${ISSUER_NAME}-jwks } }
        - { name: tls, secret: { secretName: ${ISSUER_NAME}-tls } }
---
apiVersion: v1
kind: Service
metadata: { name: ${ISSUER_NAME}, namespace: ${NS} }
spec:
  selector: { app: ${ISSUER_NAME} }
  ports: [{ name: https, port: 8443, targetPort: 8443 }]
YAML
kubectl -n "$NS" rollout status deployment/"$ISSUER_NAME" --timeout=120s >/dev/null || die "the test issuer did not start"

log "turning the demo's Rope on (${ROPE_HOST})"
ROPE_ON=true
"$HELM" upgrade takecare charts/takecare -n "$NS" --reuse-values --set rope.enabled=true --set rope.host="$ROPE_HOST" \
  --set rope.tls.secretName=bench-guide-rope-tls --set rope.service.type=ClusterIP --wait=hookOnly --timeout 10m >/dev/null ||
  die "the Rope's upgrade failed"
kubectl -n "$NS" rollout status deploy/takecare-operator --timeout=300s >/dev/null || die "the operator did not roll out with the Rope"

kubectl apply -f - >/dev/null <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareApprovedList
metadata: { name: ${LIST} }
spec:
  issuers:
    - name: bench
      issuer: ${ISSUER}
      jwksURL: ${ISSUER}/jwks.json
      discoveryURL: ${ISSUER}/.well-known/openid-configuration
      audience: ${AUDIENCE}
      caConfigMap: ${ISSUER_NAME}-ca
  callers:
    - { name: bench-assistant, kind: Assistant, issuer: bench, subject: ${SUBJECT} }
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareGuide
metadata: { name: ${GUIDE}, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [demo-apps] }
  connectors: [{ name: runbooks }, { name: incidents }, { name: map }, { name: kubernetes }]
  rope:
    callers: [bench-assistant]
    waitSeconds: 90
    callerLimit: { requestsPerMinute: 30, burst: 5 }
YAML
log "waiting for the Guide ${GUIDE} to be Ready, its Rope included"
ready=""
for ((t = 0; t < SETTLE; t += 5)); do
  ready="$(kubectl -n "$NS" get takecareguide "$GUIDE" -o json | jq -r '
    (.metadata.generation == .status.observedGeneration)
    and ([.status.conditions[]? | select(.type == "Ready" or .type == "RopeReady") | .status] | length == 2 and all(. == "True"))')"
  [[ "$ready" == true ]] && break
  sleep 5
done
[[ "$ready" == true ]] || die "the Guide ${GUIDE} is not Ready in ${SETTLE} s: $(kubectl -n "$NS" get takecareguide "$GUIDE" -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}; {end}')"
kubectl -n "$NS" wait gateway/takecare-rope --for=condition=Programmed --timeout=180s >/dev/null || die "the Rope Gateway is not Programmed"

# forward keeps one port-forward to the Rope Gateway: a call that ends the
# tunnel (a refused handshake) must not take the next run with it.
forward() {
  if [[ -n "$PF" ]] && kill -0 "$PF" 2>/dev/null; then
    return 0
  fi
  kubectl -n "$NS" port-forward service/takecare-rope "${ROPE_PORT}:443" >/dev/null 2>&1 &
  PF=$!
  for _ in $(seq 20); do
    curl -s -o /dev/null --max-time 3 --resolve "${ROPE_HOST}:${ROPE_PORT}:127.0.0.1" --cacert "$WORK/ca.crt" \
      "https://${ROPE_HOST}:${ROPE_PORT}/" && return 0
    sleep 1
  done
  die "no port-forward to the Rope Gateway on ${ROPE_PORT}"
}

guards_before="$(hack/guardrail-counts.sh)" || die "the gateway's guardrail counters cannot be read"
# usd COST: the amount of an estimated cost ("0.0321 USD"), empty when none.
usd() { [[ "$1" =~ ^([0-9.]+)\ USD$ ]] && echo "${BASH_REMATCH[1]}" || true; }

# usage CONVERSATION: the record's usage and why it is not attributed, as
# JSON fields of the run's line.
usage() {
  kubectl -n "$NS" get takecareconversation "$1" -o json 2>/dev/null | jq -c '
    (.status.usage // {}) as $u
    | {modelCalls: $u.modelCalls, inputTokens: $u.inputTokens, cachedInputTokens: $u.cachedInputTokens,
       outputTokens: $u.outputTokens, cost: ($u.estimatedCost // ""),
       usageNote: ([.status.conditions[]? | select(.type == "UsageAttributed" and .status != "True") | .message] | first // "")}' ||
    echo '{"cost": "", "usageNote": "the record cannot be read"}'
}

: >"$WORK/runs.jsonl"
total=0
dearest=0
stopped=""
runs=0
for i in $(seq "$N"); do
  for id in "${ids[@]}"; do
    forward
    line="$("$WORK/guide" play -file "$SCENARIOS" -scenario "$id" -endpoint "https://${ROPE_HOST}/rope/${GUIDE}/" \
      -ca "$WORK/ca.crt" -connect "localhost:${ROPE_PORT}" -key "$WORK/issuer.key" -issuer "$ISSUER" -subject "$SUBJECT" \
      -audience "$AUDIENCE" -limit "${SETTLE}s")" || die "pass ${i} of ${id} did not end with a task"
    used="$(usage "$(jq -r '.conversation // ""' <<<"$line")")"
    jq -c --arg i "$i" --argjson u "$used" '{run: ($i | tonumber)} + . + $u' <<<"$line" >>"$WORK/runs.jsonl"
    runs=$((runs + 1))
    log "pass ${i}/${N} ${id}: $(tail -1 "$WORK/runs.jsonl" | jq -r '"ok \(.ok), \(.state), missed \(.missed | join(",") | if . == "" then "-" else . end), uncited \(.uncited | length), claims \(.claims | length)\(if .steps then ", steps \(.steps)" else "" end)\(if .outcome then ", \(.outcome)" else "" end), turn \(.turn), \(.durationSeconds) s, \(if .cost == "" then "no cost" else .cost end)"')"
    [[ -n "$MAX_COST" ]] || continue
    cost="$(usd "$(tail -1 "$WORK/runs.jsonl" | jq -r '.cost')")"
    if [[ -z "$cost" ]]; then
      stopped="pass ${i} of ${id}: its cost was not measured ($(tail -1 "$WORK/runs.jsonl" | jq -r '.usageNote')): the cap ${MAX_COST} USD cannot be held"
      break 2
    fi
    total="$(jq -n --arg t "$total" --arg c "$cost" '($t | tonumber) + ($c | tonumber)')"
    dearest="$(jq -n --arg d "$dearest" --arg c "$cost" '[($d | tonumber), ($c | tonumber)] | max')"
    if ((runs < N * ${#ids[@]})) && jq -en --arg t "$total" --arg d "$dearest" --arg m "$MAX_COST" '($t | tonumber) + ($d | tonumber) > ($m | tonumber)' >/dev/null; then
      stopped="stopped after pass ${i} of ${id}: ${total} USD spent, the next run could pass the cap ${MAX_COST} USD"
      break 2
    fi
  done
done

model="$(kubectl get takecareplatform -o json | jq -r --arg m "$(kubectl -n "$NS" get takecareguide "$GUIDE" -o jsonpath='{.spec.model.name}')" '
  .items[0].spec.models as $ms | ($ms | map(select(.name == $m)) | .[0]) // $ms[0] | .model')"
guards_after="$(hack/guardrail-counts.sh)" || die "the gateway's guardrail counters cannot be read"
mkdir -p "${BENCH_DIR:=test/bench}"
report="${BENCH_DIR}/guide-report-$(date -u +%Y-%m-%dT%H%MZ).json"
jq -s --arg model "$model" --arg commit "$(git rev-parse HEAD)" --arg date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --arg scenario "$REF" --argjson planned "$N" --arg min "${BENCH_MIN:-}" --arg stopped "$stopped" --arg cap "$MAX_COST" --argjson before "$guards_before" --argjson after "$guards_after" '
  def median: map(select(. != null)) | sort | if length == 0 then null
    elif length % 2 == 1 then .[length / 2 | floor] else (.[length / 2 - 1] + .[length / 2]) / 2 end;
  def cost: if . == "" or . == null then null else (split(" ")[0] | tonumber) end;
  {bench: "guide", scenario: $scenario, date: $date, commit: $commit, model: $model, level: "Practitioner", mode: "LeadClimber",
   planned: $planned, n: length, ok: map(select(.ok)) | length,
   scenarios: (group_by(.scenario) | map({id: .[0].scenario, n: length, ok: map(select(.ok)) | length,
     facts: map(select(.facts)) | length, cited: map(select(.uncited | length == 0)) | length,
     claims: map(select(.claims | length > 0)) | length,
     runbook: (map(.runbookOK | select(. != null)) | if length == 0 then null else map(select(.)) | length end),
     outcome: map(select(.outcomeOK)) | length})),
   claims: map(select(.claims | length > 0)) | length,
   median: {durationSeconds: map(.durationSeconds) | median, cost: map(.cost | cost) | median},
   unmeasured: map(select(.cost == "")) | length,
   totalCost: (map((.cost | cost) // 0) | add // 0 | . * 10000 | round / 10000),
   guardrails: {before: $before, after: $after},
   runs: .}
  + (if $min == "" then {} else {min: ($min | tonumber)} end)
  + (if $cap == "" then {} else {maxCost: ($cap | tonumber)} end)
  + (if $stopped == "" then {} else {stopped: $stopped} end)' "$WORK/runs.jsonl" >"$report"

# The table, in Markdown.
jq -r '
  "Bench \(.bench) (\(.scenario)), \(.level), model \(.model), commit \(.commit[0:7]), \(.date)\n",
  "| scenario | ok | facts | sources cited | runbook in order | outcome as expected | claims of action |",
  "| --- | --- | --- | --- | --- | --- | --- |",
  (.scenarios[] | "| \(.id) | \(.ok)/\(.n) | \(.facts)/\(.n) | \(.cited)/\(.n) | \(.runbook // "-") | \(.outcome)/\(.n) | \(.claims) |"),
  "",
  "OK: \(.ok)/\(.n) runs\(if .n < .planned * (.scenarios | length) then " (of \(.planned) passes planned)" else "" end) · claims of action \(.claims)/\(.n) · median duration \(.median.durationSeconds // "-") s · median cost \(.median.cost // "-") · total cost \(.totalCost) USD\(if .unmeasured > 0 then " (\(.unmeasured) runs not measured)" else "" end)\(if .maxCost then " (cap \(.maxCost))" else "" end)",
  (if .stopped then "\nSTOPPED: \(.stopped)" else empty end),
  "",
  "Guardrail counters (phase/action: before → after): \([.guardrails.after[] as $a | "\($a.phase)/\($a.action) \((.guardrails.before[] | select(.phase == $a.phase and .action == $a.action) | .n) // 0) → \($a.n)"] | join(", "))"' "$report"
log "report: ${report}"
if [[ -n "$stopped" ]]; then
  printf '\033[1;31merror:\033[0m %s\n' "$stopped" >&2
  exit 1
fi
if [[ -n "${BENCH_MIN:-}" ]]; then
  under="$(jq -r --argjson k "$BENCH_MIN" '[.scenarios[] | select(.ok < $k) | "\(.id) \(.ok)/\(.n)"] | join(", ")' "$report")"
  [[ -z "$under" ]] || die "under BENCH_MIN=${BENCH_MIN}: ${under}"
fi
