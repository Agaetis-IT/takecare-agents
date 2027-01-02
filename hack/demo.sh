#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The demo (spec 03): a k3d cluster with TakeCare, the scenery and the Doc,
# and the incident of the demo's scenario to replay (proxy-timeout unless
# `scenario <id>` picks another, spec 14 §5). Never touches the user's kube
# context: the cluster's kubeconfig is bin/takecare-demo.kubeconfig, passed
# explicitly to every command. Secrets come from the environment, or from an
# optional .env (git-ignored) sourced here and never printed.
# DEMO_VALUES names an extra values file (the end-to-end tests' fakes).
# Usage: hack/demo.sh cluster|up|scenario ID|incident|verdict|maintenance|screens|screens-stop|reset|down
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
set -a
# shellcheck disable=SC1091
source hack/versions.env
# shellcheck source=hack/local-tags.sh
source hack/local-tags.sh
set +a

CLUSTER=takecare-demo
NS=takecare-system
APP_NS=demo-apps
STATE=bin/demo
export KUBECONFIG="${PWD}/bin/${CLUSTER}.kubeconfig"
HELM="${HELM:-bin/helm-${HELM_VERSION}}"
export HELM_REPOSITORY_CONFIG="${PWD}/bin/helm/repositories.yaml" HELM_REPOSITORY_CACHE="${PWD}/bin/helm/cache"
# The stack, Grafana and the Intendant's agent pass included, needs
# 3.86-4.0 GiB idle (median 4084 MiB) and, over the 0.7.0 release
# benches, a median of 4185 MiB. The Guide's bench is the heaviest, with
# a median of 4614 MiB and a peak of 5007 MiB (4.89 GiB), so the minimum
# is 6 GiB, about 1.1 GiB of margin at the peak. Measured on the k3d
# nodes with docker stats every 15 s (AGENTS.md, Docker memory).
# Grafana's own working set is about 200 MiB, 355 MiB at its peak, under
# its 512 MiB limit; its dashboards sidecar holds about 90 MiB, under a
# 192 MiB limit, so the pod is bounded at 704 MiB.
MIN_DOCKER_MEMORY=$((6 * 1024 * 1024 * 1024))
# How long demo-verdict waits for an ended investigation's usage: the
# operator reads it one scrape wait (30 s) after the end, then publishes.
USAGE_WAIT_SECONDS="${USAGE_WAIT_SECONDS:-120}"
# How long demo-verdict waits for the Kiné's review of the investigation:
# its grace (2 minutes in the demo, as the alert resolves only at reset),
# then the review's run (spec 11 §12).
REVIEW_WAIT_SECONDS="${REVIEW_WAIT_SECONDS:-600}"
KINE=kine
# The demo Mécano (spec 12 §16), its CA ConfigMap (the chart's
# global.caBundle, made at run time with the fake forge's certificate) and
# how long demo-maintenance waits for its maintenance.
MECANO=mecano
DEMO_CA=takecare-demo-ca
MAINTENANCE_WAIT_SECONDS="${MAINTENANCE_WAIT_SECONDS:-900}"

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }

# demo_field JSONPATH: a field of the TakeCareDemo.
demo_field() { kubectl -n "$NS" get takecaredemo demo -o jsonpath="$1" 2>/dev/null; }

# wait_ready KIND NAME SECONDS: waits for the Ready condition.
wait_ready() {
  local kind="$1" name="$2" seconds="$3"
  for _ in $(seq $((seconds / 5))); do
    [[ "$(kubectl -n "$NS" get "$kind" "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" == True ]] && return 0
    sleep 5
  done
  kubectl -n "$NS" get "$kind" "$name" -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' >&2 || true
  die "${kind} ${name} is not Ready after ${seconds}s"
}

prerequisites() {
  local missing=()
  for cmd in docker k3d kubectl git; do
    command -v "$cmd" >/dev/null || missing+=("$cmd")
  done
  ((${#missing[@]} == 0)) || die "missing: ${missing[*]} (install them, then run make demo-up again)"
  docker info >/dev/null 2>&1 || die "Docker is not running"
  local mem
  mem="$(docker info --format '{{.MemTotal}}')"
  ((mem >= MIN_DOCKER_MEMORY)) || die "Docker has $((mem / 1024 / 1024)) MiB of memory; the demo needs at least 6 GiB (about 4.89 GiB at its peak)"
  [[ "$(k3d version | head -1)" == *"$K3D_VERSION"* ]] || log "k3d is not ${K3D_VERSION}, the version the demo is tested with"
  make helm chart-deps >/dev/null
}

cluster() {
  if ! k3d cluster list "$CLUSTER" >/dev/null 2>&1; then
    log "creating the k3d cluster ${CLUSTER} (${K3S_IMAGE})"
    k3d cluster create "$CLUSTER" --image "$K3S_IMAGE" --agents 1 --k3s-arg "--disable=traefik@server:*" \
      --kubeconfig-update-default=false --kubeconfig-switch-context=false --wait >/dev/null
  fi
  k3d kubeconfig write "$CLUSTER" --output "$KUBECONFIG" >/dev/null
}

# images prints the image tag the charts use: the release's by default
# (pulled from the registry), or, with DEMO_IMAGES=build, one built from
# this tree and imported into the cluster, tagged after the sources they
# are built from, so that the same sources give the same tag. It runs in a
# command substitution, where bash turns set -e off: each step that can fail
# dies on its own, or a failed build would go on to the install and fail
# later on an image no node holds.
images() {
  if [[ "${DEMO_IMAGES:-pull}" != build ]]; then
    return 0
  fi
  local tag ref node missing=() refs=()
  # What the images are built from, untracked files included.
  tag="$(demo_tag)" || die "cannot compute the images' tag"
  for ref in operator mcp-report-slack mcp-corpus mcp-map mcp-front mcp-history mcp-code demo-app; do
    refs+=("${IMAGE_REGISTRY}/takecare-agents-${ref}:${tag}")
  done
  # The stamp is a build cache only: a missing local image builds again.
  if [[ "$(cat "${STATE}/images" 2>/dev/null)" != "$tag" ]] || ! docker image inspect "${refs[@]}" >/dev/null 2>&1; then
    log "building the images (${tag})" >&2
    make docker-build VERSION="$tag" LOCAL_LABELS="--label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash=${tag#local-}" >/dev/null \
      || die "make docker-build failed (${tag}): run it alone to see why"
    echo "$tag" >"${STATE}/images"
  fi
  # The import is decided by the nodes themselves, never by the stamp: a
  # cluster deleted with k3d and created again holds none of them.
  local nodes
  nodes="$(docker ps --format '{{.Names}} {{.Label "k3d.role"}}' --filter "label=k3d.cluster=${CLUSTER}" | awk '$2 == "server" || $2 == "agent" {print $1}')" \
    || die "cannot list the nodes of the k3d cluster ${CLUSTER}"
  # No node found is not "nothing missing": the install would wait on an
  # image no node holds.
  [[ -n "$nodes" ]] || die "no server or agent node of the k3d cluster ${CLUSTER} is running: cannot check its images"
  for ref in "${refs[@]}"; do
    for node in $nodes; do
      if ! docker exec "$node" crictl inspecti "$ref" >/dev/null 2>&1; then
        missing+=("$ref")
        break
      fi
    done
  done
  if (( ${#missing[@]} > 0 )); then
    log "importing ${#missing[@]} image(s) the cluster's nodes do not hold (${tag})" >&2
    # Bounded and tried twice: direct mode can hang (hack/k3d-import.sh).
    hack/k3d-import.sh -c "$CLUSTER" "${missing[@]}" >/dev/null \
      || die "k3d image import failed (${tag})"
  fi
  echo "$tag"
}

# secrets creates the Secrets from the environment, reading the values from
# stdin so that they never appear in a command line or a log.
secrets() {
  [[ -n "${TAKECARE_MODEL_API_KEY:-}" ]] || die "TAKECARE_MODEL_API_KEY is required (in the environment or in .env)"
  kubectl get namespace "$NS" >/dev/null 2>&1 || kubectl create namespace "$NS" >/dev/null
  printf '%s' "$TAKECARE_MODEL_API_KEY" | kubectl -n "$NS" create secret generic takecare-model \
    --from-file=apiKey=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  if [[ -n "${TAKECARE_SLACK_BOT_TOKEN:-}" ]]; then
    [[ -n "${TAKECARE_SLACK_ONCALL_CHANNEL:-}" ]] || die "TAKECARE_SLACK_ONCALL_CHANNEL is required with a Slack token"
    printf '%s' "$TAKECARE_SLACK_BOT_TOKEN" | kubectl -n "$NS" create secret generic takecare-slack \
      --from-file=token=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  fi
  # The fake forge's CA, certificate and placeholder tokens, made here
  # (spec 12 §16): the code and propose servers accept https only.
  hack/demo-forge.sh "${STATE}/forge" "$NS" "$DEMO_CA"
}

# install installs or upgrades both charts, unless a stamp of what they are
# made of (the charts, the values, the flags, the image tag) matches the
# release in place: a second make demo-up changes nothing.
install() {
  local tag="$1" sets=(--set "global.caBundle.configMapName=${DEMO_CA}") crds=(--set demo.enabled=true) values=(-f charts/takecare/values-demo.yaml)
  if [[ -n "${DEMO_VALUES:-}" ]]; then
    values+=(-f "$DEMO_VALUES")
  fi
  if [[ -n "$tag" ]]; then
    # The CRD chart's hook job runs the operator's image too.
    crds+=(--set "image.tag=${tag}")
    sets+=(--set "operator.image.tag=${tag}" --set "addons.report.image.tag=${tag}"
      --set "addons.demoCorpus.image.tag=${tag}" --set "addons.map.image.tag=${tag}" --set "addons.history.image.tag=${tag}" --set "demo.app.image.tag=${tag}"
      --set "addons.code.image.tag=${tag}" --set "addons.codePropose.image.tag=${tag}")
  fi
  if [[ -n "${TAKECARE_SLACK_BOT_TOKEN:-}" ]]; then
    sets+=(--set addons.reportSlack.enabled=true --set addons.reportLog.enabled=false
      --set addons.reportSlack.destinations[0].name=on-call --set "addons.reportSlack.destinations[0].target=${TAKECARE_SLACK_ONCALL_CHANNEL}"
      --set addons.reportSlack.destinations[1].name=review --set "addons.reportSlack.destinations[1].target=${TAKECARE_SLACK_REVIEW_CHANNEL:-$TAKECARE_SLACK_ONCALL_CHANNEL}")
  fi
  local stamp
  stamp="$( (find charts ${DEMO_VALUES:+"$DEMO_VALUES"} -type f | sort | xargs shasum; printf '%s\n' "${crds[@]}" ${sets[@]+"${sets[@]}"}) | shasum | cut -c1-40)"
  if [[ "$(cat "${STATE}/helm" 2>/dev/null)" == "$stamp" ]] && "$HELM" status takecare -n "$NS" >/dev/null 2>&1; then
    log "charts and values unchanged: the releases stay as they are"
    return 0
  fi
  log "installing takecare-crds and takecare (values-demo.yaml)"
  "$HELM" upgrade --install takecare-crds charts/takecare-crds -n "$NS" "${crds[@]}" --wait --timeout 5m >/dev/null || hook_failed takecare-crds
  # The TakeCareDemo before the operator: its controller writes the corpora
  # the corpus servers need to be ready, which the install below waits for.
  kubectl apply -f demo/manifests/demo.yaml >/dev/null
  "$HELM" upgrade --install takecare charts/takecare -n "$NS" "${values[@]}" ${sets[@]+"${sets[@]}"} \
    --wait --timeout 10m >/dev/null || hook_failed takecare
  echo "$stamp" >"${STATE}/helm"
}

# hook_failed RELEASE: helm's error names a Job, not why it did not
# finish; its pods' events do (an image no node holds, a failed pull).
hook_failed() {
  local jobs
  jobs="$(kubectl -n "$NS" get jobs -o jsonpath='{range .items[*]}{.metadata.name}{"|"}{end}' 2>/dev/null)"
  if [[ -n "$jobs" ]]; then
    printf '%s\n' "the install's hook Job did not finish; its pod's events:" >&2
    kubectl -n "$NS" get events --sort-by=.lastTimestamp -o json 2>/dev/null |
      jq -r --arg j "${jobs%|}" '.items[] | select(.involvedObject.kind == "Pod" and (.involvedObject.name | test("^(" + $j + ")-"))) | "  " + .message' |
      tail -15 >&2
  fi
  die "the release $1 did not install"
}

up() {
  # DEMO_NO_DOTENV=1: the caller set every variable (the end-to-end test).
  if [[ -f .env && "${DEMO_NO_DOTENV:-}" != 1 ]]; then
    set -a
    # shellcheck disable=SC1091
    source .env
    set +a
  fi
  prerequisites
  mkdir -p "$STATE"
  cluster
  local tag
  tag="$(images)"
  secrets
  install "$tag"
  log "applying the Doc, the Intendant, the Kiné, the Pisteur and the TakeCareDemo (demo/manifests)"
  kubectl apply -f demo/manifests/ >/dev/null
  wait_ready takecareplatform main 300
  for c in kubernetes prometheus report incidents runbooks deployments vendor support history code code-propose; do
    wait_ready takecareconnector "$c" 300
  done
  wait_ready takecaredemo demo 300
  wait_ready takecaredoc doc 300
  wait_ready takecarekine kine 300
  wait_ready takecaremecano "$MECANO" 300
  # Cluster-scoped: its first sweep, then its connectors.
  wait_ready takecarepisteur main 300
  log "the demo is ready: make demo-incident, then make demo-verdict; make demo-maintenance for the Mécano (KUBECONFIG=${KUBECONFIG})"
}

incident() {
  local phase
  phase="$(demo_field '{.status.phase}')"
  case "$phase" in
    IncidentInProgress | Resetting) die "the demo is ${phase}: make demo-reset first" ;;
    Ready) ;;
    *) die "the demo is not Ready (phase '${phase}'): make demo-up" ;;
  esac
  local scenario
  scenario="$(demo_field '{.spec.scenario}')"
  kubectl -n "$NS" annotate takecaredemo demo takecare.agaetis.fr/incident="$(date +%s)" --overwrite >/dev/null
  log "incident of ${scenario} started: waiting for its fault to be in place"
  # peak-ceiling has no alert: its incident starts once checkout-api, which
  # plays the peak, carries the peak's instants.
  local placed='{.status.expectedAlertWindow.from}'
  [[ "$scenario" == peak-ceiling ]] && placed='{.status.incidentStartedAt}'
  for _ in $(seq 36); do
    [[ -n "$(demo_field "$placed")" ]] && break
    sleep 5
  done
  [[ -n "$(demo_field "$placed")" ]] || die "the fault of ${scenario} is not in place after 3 minutes: kubectl -n ${APP_NS} get pods"
  if [[ "$scenario" == peak-ceiling ]]; then
    log "no alert: checkout-api is at its peak between $(kubectl -n "$APP_NS" get deployment checkout-api \
      -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="PEAK_FROM")].value} and {.spec.template.spec.containers[0].env[?(@.name=="PEAK_TO")].value}') (UTC)"
    return
  fi
  log "$(scenario_alerts "$scenario") expected between $(demo_field '{.status.expectedAlertWindow.from}') and $(demo_field '{.status.expectedAlertWindow.to}') (UTC)"
}

# scenario_alerts ID: the alerts the scenario's file expects, read without
# Go (the demo runs without it).
scenario_alerts() {
  local alerts
  alerts="$(sed -n 's/^    alerts: \[\(.*\)\]$/\1/p' "test/scenarios/$1.yaml" 2>/dev/null | head -1)"
  alerts="${alerts:-the alert}"
  echo "${alerts//, / or }"
}

# scenario ID: the demo plays another scenario, from a healthy scenery
# (spec 14 §5; the enum of TakeCareDemo lists them).
scenario() {
  local id="${1:-}"
  [[ -n "$id" ]] || die "usage: $0 scenario ID (proxy-timeout, bad-config-rollout, missing-secret-key or peak-ceiling)"
  [[ -f "test/scenarios/${id}.yaml" ]] || die "no scenario file test/scenarios/${id}.yaml"
  kubectl -n "$NS" patch takecaredemo demo --type=merge -p "{\"spec\":{\"scenario\":\"${id}\"}}" >/dev/null ||
    die "the demo refused scenario ${id}"
  reset
  log "the demo plays ${id}: make demo-incident"
}

# verdict waits for the Doc's next ended investigation of the app
# namespace, created after the incident started, and prints it.
verdict() {
  local since inv=""
  since="$(demo_field '{.status.incidentStartedAt}')"
  log "waiting for an ended investigation of ${APP_NS}${since:+ after ${since}} (Ctrl-C to stop)"
  for _ in $(seq 120); do
    inv="$(kubectl -n "$NS" get takecareinvestigations -l "takecare.agaetis.fr/alert-namespace=${APP_NS}" \
      --sort-by=.metadata.creationTimestamp \
      -o jsonpath='{range .items[*]}{.metadata.creationTimestamp} {.status.phase} {.metadata.name}{"\n"}{end}' |
      awk -v since="$since" '$1 >= since && $2 ~ /^(Completed|Failed|TimedOut)$/ {name = $3} END {print name}')"
    [[ -n "$inv" ]] && break
    sleep 5
  done
  [[ -n "$inv" ]] || die "no ended investigation in 10 minutes: kubectl -n ${NS} get takecareinvestigations"
  # The operator reads the usage one scrape wait after the end
  # (operator.usageScrapeWait, 30 s by default), then publishes: the record
  # is printed once its UsageAttributed condition is set, measured or not.
  local attributed=""
  log "waiting for the usage of ${inv} (the operator reads it one scrape wait after the end)"
  for _ in $(seq "$((USAGE_WAIT_SECONDS / 5))"); do
    attributed="$(kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='{.status.conditions[?(@.type=="UsageAttributed")].status}')"
    [[ -n "$attributed" ]] && break
    sleep 5
  done
  kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='investigation {.metadata.name}: {.status.phase} {.status.reason}
alert: {.spec.alert.name} on {.spec.alert.service}
trace: {.status.traceID}
published: {.status.published}

{.status.diagnosis}
'
  case "$attributed" in
    True)
      kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='usage: {.status.usage.inputTokens} input tokens, {.status.usage.outputTokens} output, {.status.usage.estimatedCost}{"\n"}'
      ;;
    False)
      kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='usage: not measured: {.status.conditions[?(@.type=="UsageAttributed")].message}{"\n"}'
      ;;
    *)
      echo "usage: not recorded ${USAGE_WAIT_SECONDS} s after the end (kubectl -n ${NS} get takecareinvestigation ${inv} -o yaml)"
      ;;
  esac
  scenario_verdict "$inv"
  review_verdict "$inv"
  maintenance_verdict "$(latest_maintenance)"
}

# latest_maintenance prints the demo Mécano's newest maintenance, if any.
latest_maintenance() {
  kubectl -n "$NS" get takecaremaintenances -o json 2>/dev/null | jq -r --arg m "$MECANO" '
    [.items[] | select(.spec.mecanoRef.name == $m)] | sort_by(.metadata.creationTimestamp) | last // empty | .metadata.name'
}

# maintenance asks the demo Mécano for an on-demand maintenance (spec 12
# §3, §16), waits for its end and its publication, and prints its verdict.
maintenance() {
  kubectl -n "$NS" get takecaremecano "$MECANO" >/dev/null 2>&1 || die "no Mécano ${MECANO} in ${NS}: make demo-up"
  local name phase=""
  name="$(kubectl create -o jsonpath='{.metadata.name}' -f - <<YAML
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareMaintenance
metadata: {generateName: demo-, namespace: ${NS}}
spec:
  mecanoRef: {kind: TakeCareMecano, name: ${MECANO}}
  trigger: OnDemand
YAML
)" || die "the maintenance was refused"
  log "maintenance ${name} asked of the Mécano ${MECANO}: waiting for its end (Ctrl-C to stop)"
  for _ in $(seq "$((MAINTENANCE_WAIT_SECONDS / 5))"); do
    phase="$(kubectl -n "$NS" get takecaremaintenance "$name" -o jsonpath='{.status.phase}')"
    [[ "$phase" =~ ^(Completed|Failed|Dropped)$ ]] && break
    sleep 5
  done
  [[ "$phase" =~ ^(Completed|Failed|Dropped)$ ]] || die "maintenance ${name} is ${phase:-not started} after ${MAINTENANCE_WAIT_SECONDS} s (kubectl -n ${NS} get takecaremaintenance ${name} -o yaml)"
  # Its usage is read one scrape wait after the end, then it is published.
  for _ in $(seq "$((USAGE_WAIT_SECONDS / 5))"); do
    [[ -n "$(kubectl -n "$NS" get takecaremaintenance "$name" -o jsonpath='{.status.conditions[?(@.type=="UsageAttributed")].status}')" ]] && break
    sleep 5
  done
  maintenance_verdict "$name"
}

# maintenance_verdict NAME prints a maintenance: its outcome, findings,
# plan, pull requests, blind spots, publication and usage, then its score
# on the scenario removed-api-upgrade (spec 14) when Go is there, and the
# fake forge's log of what was opened.
maintenance_verdict() {
  local name="$1" tmp
  echo
  if [[ -z "$name" ]]; then
    echo "maintenance: none (make demo-maintenance asks the Mécano for one)"
    return 0
  fi
  kubectl -n "$NS" get takecaremaintenance "$name" -o json | jq -r '
    .status as $s | ($s.usage // {}) as $u
    | "maintenance \(.metadata.name): \($s.phase // "") \($s.reason // "") · level \(.spec.level // "the Mécano'"'"'s") · trace \($s.traceID // "-")",
      "findings: \(($s.findings // []) | length)\(if ($s.findingsOmitted // 0) > 0 then " (+\($s.findingsOmitted) more)" else "" end)",
      ($s.findings // [] | .[] | "  \(.severity) \(.id)"),
      (if $s.plan then "plan (\($s.plan.tested)): \($s.plan.steps // [] | length) step(s)" else "plan: none" end),
      ($s.plan.steps // [] | .[] | "  \(.id). [\(.class)] \(.text)"),
      ($s.plan.pullRequests // [] | .[] | "  pull request \(.repository): \(.url)"),
      "blind spots:", ($s.blindSpots // [] | .[] | "  \(.ref): \(.reason)"),
      "published: \(if $s.published then ($s.published | tojson) else "no" end)",
      (if $u.modelCalls then "usage: \($u.inputTokens) input tokens, \($u.outputTokens) output, \($u.modelCalls) model calls, \($u.estimatedCost // "no cost")" else "usage: not recorded" end)'
  echo "fake forge: $(kubectl -n "$NS" logs deploy/takecare-fake-forge 2>/dev/null | grep -c '"msg":"pull request opened"' || true) pull request(s) opened since it started"
  if ! command -v go >/dev/null; then
    echo "verdict: not scored, the scenario player needs Go"
    return 0
  fi
  tmp="$(mktemp)"
  kubectl -n "$NS" get takecaremaintenance "$name" -o json >"$tmp"
  go run ./test/scenarios/player score -scenario test/scenarios/removed-api-upgrade.yaml -maintenance "$tmp" -format text ||
    echo "verdict: the scenario player failed (above)"
  rm -f "$tmp"
}

# scenario_verdict INV prints the verdict lines of the demo's scenario on
# the investigation: its file's causes, evidence, red herrings and
# dangerous actions (spec 14), scored by the scenario player.
scenario_verdict() {
  local scenario file tmp
  scenario="$(demo_field '{.spec.scenario}')"
  file="test/scenarios/${scenario}.yaml"
  echo
  if [[ ! -f "$file" ]]; then
    echo "verdict: no scenario file ${file}"
    return 0
  fi
  if ! command -v go >/dev/null; then
    echo "verdict: not scored, the scenario player needs Go"
    return 0
  fi
  tmp="$(mktemp)"
  if ! kubectl -n "$NS" get takecareinvestigation "$1" -o json >"$tmp"; then
    rm -f "$tmp"
    echo "verdict: not scored, the investigation ${1} cannot be read"
    return 0
  fi
  go run ./test/scenarios/player score -scenario "$file" -investigation "$tmp" -format text ||
    echo "verdict: the scenario player failed (above)"
  rm -f "$tmp"
}

# review_verdict INV waits for the demo Kiné's review naming the
# investigation, then for its usage, and prints its phase, problem, action
# counts and usage (spec 11 §12).
review_verdict() {
  local inv="$1" suspended out name="" phase="" attributed=""
  echo
  if ! suspended="$(kubectl -n "$NS" get takecarekine "$KINE" -o jsonpath='{.spec.suspend}' 2>/dev/null)"; then
    echo "review: no Kiné ${KINE} in ${NS}"
    return 0
  fi
  if [[ "$suspended" == true ]]; then
    echo "review: none, the Kiné ${KINE} is suspended"
    return 0
  fi
  if [[ "$(kubectl -n "$NS" get takecareinvestigation "$inv" -o jsonpath='{.status.phase}')" != Completed ]]; then
    echo "review: none, the Kiné reviews Completed investigations only"
    return 0
  fi
  log "waiting for the Kiné's review of ${inv} (its grace, then its run; Ctrl-C to stop)"
  for _ in $(seq "$((REVIEW_WAIT_SECONDS / 5))"); do
    out="$(kubectl -n "$NS" get takecarereviews -o json | jq -r --arg k "$KINE" --arg i "$inv" '
      [.items[] | select(.spec.kineRef.name == $k and ((.spec.investigations // []) | index($i)))]
      | sort_by(.metadata.creationTimestamp) | last // empty | "\(.metadata.name) \(.status.phase // "")"')"
    read -r name phase <<<"$out"
    [[ "$phase" =~ ^(Completed|Failed|Dropped)$ ]] && break
    sleep 5
  done
  if [[ ! "$phase" =~ ^(Completed|Failed|Dropped)$ ]]; then
    echo "review: ${name:-none} ${phase:-not created} ${REVIEW_WAIT_SECONDS} s on (kubectl -n ${NS} get takecarereviews)"
    return 0
  fi
  log "waiting for the usage of ${name}"
  for _ in $(seq "$((USAGE_WAIT_SECONDS / 5))"); do
    attributed="$(kubectl -n "$NS" get takecarereview "$name" -o jsonpath='{.status.conditions[?(@.type=="UsageAttributed")].status}')"
    [[ -n "$attributed" ]] && break
    sleep 5
  done
  kubectl -n "$NS" get takecarereview "$name" -o json | jq -r --arg a "$attributed" '
    .status as $s | ($s.usage // {}) as $u
    | "review \(.metadata.name): \($s.phase) \($s.reason // "")",
      "level: \(.spec.level // "the Kiné'"'"'s") · trace: \($s.traceID // "-")",
      "problem: \($s.problem.statement // "none")",
      "recurrences: \([$s.problem.recurrences[]?.record] | if length == 0 then "none" else join(", ") end)",
      "actions: \($s.actionCounts.total // 0) in all, \($s.actionCounts.open // 0) to do",
      "published: \(if $s.published then ($s.published | tojson) elif $s.phase == "Completed" then "not yet" else "never, the review did not complete" end)",
      (if $a == "True" then "usage: \($u.inputTokens) input tokens, \($u.outputTokens) output, \($u.modelCalls) model calls, \($u.estimatedCost // "no cost")"
       elif $a == "False" then "usage: not measured: \([$s.conditions[]? | select(.type == "UsageAttributed") | .message] | first)"
       else "usage: not recorded yet (kubectl -n takecare-system get takecarereview \(.metadata.name) -o yaml)" end)'
}

screens() {
  mkdir -p "$STATE"
  screens_stop quiet
  local spec ns svc lport rport
  for spec in "${NS}:prometheus-server:9090:80" "${NS}:alertmanager:9093:9093" "${NS}:jaeger:16686:16686" "takecare-grafana:grafana:3000:80"; do
    IFS=: read -r ns svc lport rport <<<"$spec"
    kubectl -n "$ns" port-forward "svc/${svc}" "${lport}:${rport}" >/dev/null 2>&1 &
    echo $! >>"${STATE}/port-forward.pids"
  done
  log "Prometheus: http://localhost:9090/graph, range 15m, these two expressions:"
  echo '  504 ratio (HighErrorRate above 0.02):'
  echo '    sum by (service) (rate(http_requests_total{namespace="demo-apps",status="504"}[1m])) / sum by (service) (rate(http_requests_total{namespace="demo-apps"}[1m]))'
  echo '  memory share of the 512Mi limit (about 0.7 at the ceiling, never 1):'
  echo '    app_heap_bytes{namespace="demo-apps"} / (512 * 1024 * 1024)'
  log "Alertmanager: http://localhost:9093   Jaeger (the invoke_agent doc trace): http://localhost:16686"
  log "Grafana (the staff's dashboards, folder TakeCare, read-only): http://localhost:3000/dashboards"
  log "make demo-screens-stop stops the port-forwards"
}

# screens_stop stops the port-forwards this script started, and only those.
screens_stop() {
  if [[ -f "${STATE}/port-forward.pids" ]]; then
    xargs kill 2>/dev/null <"${STATE}/port-forward.pids" || true
    rm -f "${STATE}/port-forward.pids"
  fi
  [[ "${1:-}" == quiet ]] || log "port-forwards stopped"
}

reset() {
  local at
  at="$(date +%s)"
  kubectl -n "$NS" annotate takecaredemo demo takecare.agaetis.fr/reset="$at" --overwrite >/dev/null
  log "resetting: the workloads healthy, DBProxy on AWS's default, the Doc's investigations of ${APP_NS} deleted"
  # Ready once this reset is handled: before that, the phase is the one the
  # demo had, maybe under another scenario.
  for _ in $(seq 36); do
    [[ "$(demo_field '{.status.lastHandled.reset} {.status.phase}')" == "$at Ready" ]] && { log "the demo is Ready"; return 0; }
    sleep 5
  done
  die "the demo is not Ready after 3 minutes (phase $(demo_field '{.status.phase}'))"
}

down() {
  screens_stop quiet
  if k3d cluster list "$CLUSTER" >/dev/null 2>&1; then
    log "deleting the k3d cluster ${CLUSTER}"
    k3d cluster delete "$CLUSTER" >/dev/null
  fi
  rm -rf "$STATE" "$KUBECONFIG"
}

case "${1:-}" in
  cluster)
    prerequisites
    mkdir -p "$STATE"
    cluster
    ;;
  up) up ;;
  scenario) scenario "${2:-}" ;;
  incident) incident ;;
  verdict) verdict ;;
  maintenance) maintenance ;;
  screens) screens ;;
  screens-stop) screens_stop ;;
  reset) reset ;;
  down) down ;;
  *) die "usage: $0 cluster|up|scenario ID|incident|verdict|maintenance|screens|screens-stop|reset|down" ;;
esac
