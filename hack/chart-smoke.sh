#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Installs and upgrades both charts for real, with the pinned Helm 4, on a
# k3d cluster: what helm lint, helm template and kubeconform cannot see
# (hook jobs, server-side apply of the third-party charts, readiness).
# Then checks, on the cluster, the installation requirements of ADR 0007:
# the kagent controller's RBAC stays inside its namespace and the controller
# is reachable through the gateway only. Never touches the user's kube
# context: the cluster's kubeconfig is written under ./bin.
# Then installs the workload-cluster chart (ADR 0016) and reads its front.
# Then turns the Rope on (spec 16 §14) and checks the Bib on its Gateway,
# then a Guide's real route with an https issuer behind a private CA.
# Usage: hack/chart-smoke.sh [up|install|fixtures|upgrade|url|cluster|rope|job-a|job-b|status|mask-test|down|all]
# job-a and job-b are the two halves of all, one per CI job (see the end).
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
set -a
# shellcheck disable=SC1091
source hack/versions.env
set +a

CLUSTER="${CLUSTER:-takecare-smoke}"
NS=takecare-system
# The demo's Grafana and its dashboards (charts/takecare/values-demo.yaml).
GRAFANA_NS=takecare-grafana
# A tag per run by default, so that a rebuilt image changes the Deployment
# and rolls the operator; a fixed tag with pullPolicy IfNotPresent would keep
# the previous binary running after `k3d image import`.
IMAGE_TAG="${IMAGE_TAG:-smoke-$(date +%s)}"
IMAGE="${IMAGE_REGISTRY}/takecare-agents-operator:${IMAGE_TAG}"
REPORT_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-report-slack:${IMAGE_TAG}"
CORPUS_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-corpus:${IMAGE_TAG}"
MAP_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-map:${IMAGE_TAG}"
DEMO_APP_IMAGE="${IMAGE_REGISTRY}/takecare-agents-demo-app:${IMAGE_TAG}"
FRONT_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-front:${IMAGE_TAG}"
HISTORY_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-history:${IMAGE_TAG}"
CODE_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-code:${IMAGE_TAG}"
RELEASES_IMAGE="${IMAGE_REGISTRY}/takecare-agents-mcp-releases:${IMAGE_TAG}"
# Test only: the fake Slack image, here as a customer's MCP server.
FAKE_SLACK_IMAGE="${IMAGE_REGISTRY}/takecare-agents-fake-slack:${IMAGE_TAG}"
# The smoke's CA, the chart's global.caBundle: made at run time, never kept
# in the repository.
CA_DIR="${PWD}/bin/${CLUSTER}-ca"
CUSTOMER_HOST=fake-customer.smoke-customer.svc.cluster.local
# The demo corpus sources (values.yaml addons.demoCorpus.sources).
CORPUS_SOURCES=(incidents runbooks deployments vendor support)
HELM="${HELM:-bin/helm-${HELM_VERSION}}"
export KUBECONFIG="${PWD}/bin/${CLUSTER}.kubeconfig"
export HELM_REPOSITORY_CONFIG="${PWD}/bin/helm/repositories.yaml" HELM_REPOSITORY_CACHE="${PWD}/bin/helm/cache"

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }

up() {
  if ! k3d cluster list "$CLUSTER" >/dev/null 2>&1; then
    log "creating k3d cluster ${CLUSTER} (${K3S_IMAGE})"
    k3d cluster create "$CLUSTER" --image "$K3S_IMAGE" --agents 1 \
      --k3s-arg "--disable=traefik@server:*" \
      --kubeconfig-update-default=false --kubeconfig-switch-context=false --wait
  fi
  k3d kubeconfig write "$CLUSTER" --output "$KUBECONFIG" >/dev/null
  log "building and importing ${IMAGE}, ${REPORT_IMAGE}, ${CORPUS_IMAGE}, ${MAP_IMAGE}, ${DEMO_APP_IMAGE}, ${FRONT_IMAGE}, ${HISTORY_IMAGE}, ${CODE_IMAGE} and ${RELEASES_IMAGE}"
  make docker-build OPERATOR_IMG="$IMAGE" REPORT_SLACK_IMG="$REPORT_IMAGE" MCP_CORPUS_IMG="$CORPUS_IMAGE" MCP_MAP_IMG="$MAP_IMAGE" DEMO_APP_IMG="$DEMO_APP_IMAGE" MCP_FRONT_IMG="$FRONT_IMAGE" MCP_HISTORY_IMG="$HISTORY_IMAGE" MCP_CODE_IMG="$CODE_IMAGE" MCP_RELEASES_IMG="$RELEASES_IMAGE" \
    LOCAL_LABELS="--label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash=${IMAGE_TAG}" >/dev/null
  # In CI, the fake Slack's layers come from the Actions cache too, in the
  # e2e's scope (Makefile, DOCKER_BUILD).
  local build=(docker build)
  if [[ -n "${ACTIONS_RUNTIME_TOKEN:-}" ]]; then
    build=(docker buildx build --load --cache-from "type=gha,scope=fake-slack" --cache-to "type=gha,mode=max,scope=fake-slack")
  fi
  "${build[@]}" --build-arg GO_BUILD_IMAGE="$GO_BUILD_IMAGE" --build-arg RUNTIME_IMAGE="$RUNTIME_IMAGE" \
    --build-arg GO_LICENSES_VERSION="$GO_LICENSES_VERSION" --build-arg COMPONENT=fake-slack \
    --label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash="${IMAGE_TAG}" -t "$FAKE_SLACK_IMAGE" . >/dev/null
  # Bounded and tried twice: direct mode can hang (hack/k3d-import.sh).
  hack/k3d-import.sh -c "$CLUSTER" "$IMAGE" "$REPORT_IMAGE" "$CORPUS_IMAGE" "$MAP_IMAGE" "$DEMO_APP_IMAGE" "$FRONT_IMAGE" "$HISTORY_IMAGE" "$CODE_IMAGE" "$RELEASES_IMAGE" "$FAKE_SLACK_IMAGE" >/dev/null
  make chart-deps >/dev/null
  # The Docker Hub images, pulled once on the host (hack/preload-images.sh).
  hack/preload-images.sh pull
  hack/preload-images.sh import "$CLUSTER"
}

# Every check prints PASS or FAIL and each phase asserts its total, so that a
# check that did not run cannot pass silently.
checks=0 failed=0
# DIAG collects what a failing check says about its cause (mcp_diagnose):
# check prints it under its FAIL line, and empties it for the next check.
DIAG="$(mktemp "${TMPDIR:-/tmp}/chart-smoke-diag.XXXXXX")"
# The canary checks' Gateway-level Override policy opens every route below
# it while it stands, and the gateway-cap check sets a low gateway limit
# that would starve the checks after it; the server-lock checks create an
# account that may read Secrets; the listener check creates a namespace:
# all are undone right after their checks, and again on any exit. The
# per-agent check also sets the Ranger's level, restored after its caps
# (the API refuses a budget per agent below Expert).
RANGER_CAPS_SAVED="" RANGER_LEVEL_SAVED=""
# The Ranger's spec.models as found before the Kiné's deny check (empty
# when absent), and whether the check changed them.
RANGER_MODELS_SAVED=""
RANGER_MODELS_TOUCHED=""
# The Doc's Bib token (ADR 0030) its routes' calls present, and the
# ten-minute token minted with it, checked expired at the Doc's end.
BIB_TOKEN="" BIB_EXPIRED="" BIB_MINTED=0
# shellcheck source=hack/run-window.sh
source hack/run-window.sh
trap 'c1_cleanup 2>/dev/null || true; url_cleanup 2>/dev/null || true; rope_cleanup 2>/dev/null || true; kubectl delete namespace smoke-foreign --ignore-not-found --wait=false --request-timeout=5s >/dev/null 2>&1 || true; rm -f "$DIAG"; kubectl -n "$NS" delete agentgatewaypolicy smoke-override smoke-bib-allow smoke-foreign-jwt --ignore-not-found --request-timeout=5s >/dev/null 2>&1 || true; [[ -z "$RANGER_CAPS_SAVED" ]] || kubectl patch takecareranger main --type=json -p "[{\"op\":\"replace\",\"path\":\"/spec/caps\",\"value\":${RANGER_CAPS_SAVED}}]" --request-timeout=5s >/dev/null 2>&1 || true; [[ -z "$RANGER_LEVEL_SAVED" ]] || kubectl patch takecareranger main --type=merge -p "{\"spec\":{\"level\":\"${RANGER_LEVEL_SAVED}\"}}" --request-timeout=5s >/dev/null 2>&1 || true; [[ -z "$RANGER_MODELS_TOUCHED" ]] || ranger_models_restore >/dev/null 2>&1 || true; power_guard' EXIT
check() { # NAME COMMAND...: PASS when the command succeeds
  local name="$1"; shift
  checks=$((checks + 1))
  : >"$DIAG"
  if "$@" >/dev/null 2>&1; then printf 'PASS  %s\n' "$name"; else printf 'FAIL  %s\n' "$name"; cat "$DIAG"; failed=$((failed + 1)); fi
}
check_not() { # NAME COMMAND...: PASS when the command fails
  local name="$1"; shift
  checks=$((checks + 1))
  : >"$DIAG"
  if "$@" >/dev/null 2>&1; then printf 'FAIL  %s\n' "$name"; failed=$((failed + 1)); else printf 'PASS  %s\n' "$name"; fi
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
# twin_doc_gone ROLE_INSTANCE DOC_AGENT INTENDANT_AGENT: once the Doc named
# like the Intendant is deleted, nothing of it is left, on the gateway or in
# kagent, and the Intendant's route, agent and map server are still there.
# Every kubectl must succeed: an API error is a failure, never an empty list.
twin_doc_gone() {
  local instance="$1" docagent="$2" iagent="$3" routes kagent server
  routes="$(kubectl -n "$NS" get httproutes,agentgatewaypolicies -l "takecare.agaetis.fr/role-instance=${instance}" -o name)" || return 1
  kagent="$(kubectl -n kagent get agents,remotemcpservers -o name)" || return 1
  [[ -z "$routes" ]] || return 1
  ! grep -qE "/${docagent}(-|\$)" <<<"$kagent" || return 1
  grep -qx "agent[.a-z0-9]*/${iagent}" <<<"$kagent" || return 1
  server="$(agent_server "$iagent" map)" || return 1
  grep -qx "remotemcpserver[.a-z0-9]*/${server}" <<<"$kagent" || return 1
  kubectl -n "$NS" get httproute role-intendant-15-smoke-intendant-mcp-10-prometheus >/dev/null
}
retry_twin_doc_gone() { # the garbage collection is asynchronous: the last try decides
  local _
  for _ in $(seq 29); do twin_doc_gone "$@" 2>/dev/null && return 0; sleep 2; done
  twin_doc_gone "$@"
}
# ranger_models_restore puts the Ranger's spec.models back as saved:
# removed when it was absent.
ranger_models_restore() {
  if [[ -z "$RANGER_MODELS_SAVED" ]]; then
    kubectl patch takecareranger main --type=json -p '[{"op":"remove","path":"/spec/models"}]' --request-timeout=10s >/dev/null
  else
    kubectl patch takecareranger main --type=json -p "[{\"op\":\"replace\",\"path\":\"/spec/models\",\"value\":${RANGER_MODELS_SAVED}}]" --request-timeout=10s >/dev/null
  fi
  RANGER_MODELS_TOUCHED=""
}
assert_checks() { # EXPECTED
  if [[ "$checks" -ne "$1" || "$failed" -ne 0 ]]; then
    echo "checks: ${checks} run (expected $1), ${failed} failed"
    # The cluster's state before anything else touches it (hack/dump.sh).
    local d
    d="$(hack/dump.sh "smoke: ${failed} of ${checks} checks failed" | tail -1)" && echo "dump: ${d}"
    exit 1
  fi
  echo "checks: ${checks} run, all passed"
}

install() {
  checks=0 failed=0
  install_charts check
  verify
}

# install_charts [check] installs both charts as the install phase does.
# With "check", the two hook checks run; without, the charts are only
# installed (job B, whose install job A checks on its own cluster).
install_charts() {
  log "takecare-crds (hook job installs the Gateway API CRDs)"
  "$HELM" upgrade --install takecare-crds charts/takecare-crds -n "$NS" --create-namespace \
    --set image.tag="$IMAGE_TAG" --set image.pullPolicy=IfNotPresent --set demo.enabled=true --wait --timeout 5m
  if [[ "${1:-}" == check ]]; then
    check "gateway API CRDs at ${GATEWAY_API_VERSION}" \
      test "$(kubectl get crd gateways.gateway.networking.k8s.io -o jsonpath='{.metadata.annotations.gateway\.networking\.k8s\.io/bundle-version}')" = "$GATEWAY_API_VERSION"
    check "hook objects deleted after success" \
      test -z "$(kubectl get job,sa -n "$NS" -o name | grep gateway-api-crds)$(kubectl get clusterrole,clusterrolebinding -o name | grep gateway-api-crds)"
  fi
  log "takecare, demo profile"
  # The provider key Secret the demo platform names; a placeholder here, the
  # gateway never gets a request in this run.
  kubectl -n "$NS" create secret generic takecare-model --from-literal=apiKey=smoke-placeholder \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  empty_corpora
  propose_token
  # The demo profile's fake forge (spec 12 §16): its certificate signed by
  # the smoke's CA, which the code, propose and releases servers trust
  # through global.caBundle, and its placeholder tokens.
  smoke_ca
  hack/demo-forge.sh "$CA_DIR" "$NS"
  # An image that cannot be pulled stops the install with its pod's events
  # instead of the ten minutes of --wait (hack/preload-images.sh watch);
  # either one failing fails the install.
  "$HELM" upgrade --install takecare charts/takecare -n "$NS" \
    -f charts/takecare/values-demo.yaml \
    --set operator.image.tag="$IMAGE_TAG" --set addons.report.image.tag="$IMAGE_TAG" --set addons.demoCorpus.image.tag="$IMAGE_TAG" --set addons.map.image.tag="$IMAGE_TAG" --set addons.history.image.tag="$IMAGE_TAG" --set demo.app.image.tag="$IMAGE_TAG" "${PROPOSE_VALUES[@]}" "${FORGE_VALUES[@]}" --set ranger.caps.gateway.requestsPerMinute=600 --set-json 'ranger.caps.models=[{"name":"default","requestsPerMinute":2,"burst":1}]' --wait --timeout 10m &
  local helm_pid=$! watch_pid helm_rc=0 watch_rc=0
  hack/preload-images.sh watch "$helm_pid" &
  watch_pid=$!
  wait "$helm_pid" || helm_rc=$?
  wait "$watch_pid" || watch_rc=$?
  if [[ "$helm_rc" -ne 0 || "$watch_rc" -ne 0 ]]; then
    echo "the takecare release did not install (helm exit ${helm_rc}, pull watch exit ${watch_rc})" >&2
    exit 1
  fi
  kubectl -n kagent rollout status deploy/kagent-controller --timeout=180s >/dev/null
}

# upgrade_fixtures leaves on the chart's own objects what the install
# pass's checks leave there, with the same kubectl gestures and no check
# (job B): the upgrade then server-side applies the charts over the same
# field managers as when it follows the install pass. The install pass's
# other objects (demo, Doc, Intendant, Kiné, pods, namespaces, grants) are
# deleted by that pass, and its empty corpora are the ones install wrote.
upgrade_fixtures() {
  log "fixtures: the install pass's writes on the chart's objects, without its checks"
  # The Ranger's caps: the gateway-cap check's patch, then its restore.
  RANGER_CAPS_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.caps}')"
  kubectl patch takecareranger main --type=merge \
    -p '{"spec":{"caps":{"gateway":{"requestsPerMinute":30,"burst":30},"models":[{"name":"default","requestsPerMinute":1000,"burst":1000}]}}}' >/dev/null
  kubectl patch takecareranger main --type=json -p "[{\"op\":\"replace\",\"path\":\"/spec/caps\",\"value\":${RANGER_CAPS_SAVED}}]" >/dev/null
  [[ "$(kubectl get takecareranger main -o jsonpath='{.spec.caps}')" == "$RANGER_CAPS_SAVED" ]] || { echo "fixtures: the Ranger's caps were not restored" >&2; exit 1; }
  RANGER_CAPS_SAVED=""
  # The Ranger's models: the Kiné's deny, then its restore.
  RANGER_MODELS_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.models}')"
  RANGER_MODELS_TOUCHED=1
  kubectl patch takecareranger main --type=merge -p '{"spec":{"models":[{"kind":"TakeCareKine","allowed":["smoke-other"]}]}}' >/dev/null
  ranger_models_restore
  [[ "$(kubectl get takecareranger main -o jsonpath='{.spec.models}')" == "$RANGER_MODELS_SAVED" ]] || { echo "fixtures: the Ranger's models were not restored" >&2; exit 1; }
  # The kubernetes connector: pods_log reclassified act, then the chart's
  # overrides put back (AC 4), and the two discovery annotations.
  local tools
  tools="$(kubectl -n "$NS" get takecareconnector kubernetes -o jsonpath='{.spec.tools}')"
  kubectl -n "$NS" patch takecareconnector kubernetes --type=merge -p '{"spec":{"tools":[{"name":"pods_log","class":"act"}]}}' >/dev/null
  kubectl -n "$NS" patch takecareconnector kubernetes --type=merge -p "{\"spec\":{\"tools\":${tools:-null}}}" >/dev/null
  [[ "$(kubectl -n "$NS" get takecareconnector kubernetes -o jsonpath='{.spec.tools}')" == "$tools" ]] || { echo "fixtures: the kubernetes connector's tools were not restored" >&2; exit 1; }
  kubectl -n "$NS" annotate takecareconnector kubernetes takecare.agaetis.fr/discover="$(date +%s)" --overwrite >/dev/null
  kubectl -n "$NS" annotate takecareconnector kubernetes takecare.agaetis.fr/discover="$(date +%s)-cleared" --overwrite >/dev/null
}

# connector_ready NAME waits for a connector's Ready condition.
connector_ready() {
  wait_condition takecareconnector "$1" Ready True
}

# empty_corpora writes empty corpora where the TakeCareDemo controller writes
# its own, so that the corpus servers are ready without a TakeCareDemo (helm
# --wait); the controller replaces them, and they go with their demo. They
# carry the demo's label, as the controller's own do: the operator's
# admission policy (spec 02 section 3) lets it update only a corpus
# ConfigMap labelled for the demo, before and after the write.
empty_corpora() {
  for src in "${CORPUS_SOURCES[@]}"; do
    kubectl -n "$NS" create configmap "takecare-demo-corpus-${src}" --from-literal=data.json='[]' \
      --dry-run=client -o yaml | kubectl label --local -f - takecare.agaetis.fr/demo=demo -o yaml \
      | kubectl apply -f - >/dev/null
  done
}

# The propose add-on (spec 12 §6), on one listed repository whose forge
# does not resolve: a call the gateway lets through reaches the server,
# which cannot read the default branch's protection (ProtectionUnknown)
# and writes nothing anywhere. Its token is a placeholder.
PROPOSE_VALUES=(--set addons.codePropose.enabled=true --set addons.codePropose.image.tag="$IMAGE_TAG"
  --set addons.codePropose.tokenSecret.name=smoke-propose-token
  --set-json 'addons.codePropose.repositories=[{"forge":"github","apiURL":"https://forge.smoke.invalid","repository":"smoke/listed","tokenKey":"token","paths":["deploy/**/*.yaml"]}]')

# The demo profile's code server reads the demo repository from the fake
# forge (values-demo.yaml), over the smoke's CA; the releases add-on, off
# in the demo, reads the fake forge's GitHub releases, so that the
# Mécano's releases route has a server and an upstream (spec 12 §7.1).
FORGE_VALUES=(--set global.caBundle.configMapName=smoke-ca --set addons.code.image.tag="$IMAGE_TAG"
  --set addons.releases.enabled=true --set addons.releases.image.tag="$IMAGE_TAG"
  --set-json 'addons.releases.sources=[{"name":"forge","kind":"github","url":"https://takecare-fake-forge.takecare-system.svc/api/v3","components":[{"match":"ghcr.io/agaetis-it/takecare-agents-demo-app","name":"takecare-demo/platform"}]}]'
  --set-json 'addons.releases.egress.proxy={"namespace":"takecare-system","podSelector":{"app.kubernetes.io/name":"takecare-fake-forge"},"port":443}')

# propose_token writes the propose add-on's token Secret, a placeholder.
propose_token() {
  kubectl -n "$NS" create secret generic smoke-propose-token --from-literal=token=smoke-placeholder \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

# corpus_ready SOURCE: a demo corpus connector is Ready with exactly its
# three tools, all read.
corpus_ready() {
  connector_ready "$1" || return 1
  [[ "$(kubectl -n "$NS" get takecareconnector "$1" -o jsonpath='{range .status.tools[*]}{.name}={.class}{"\n"}{end}' | sort | tr '\n' ' ')" == "$1_get=read $1_recent=read $1_search=read " ]]
}

# smoke_ca makes, once per cluster, a CA and the customer server's leaf
# signed by it (the gateway refuses a self-signed certificate used as the
# server's own), and publishes the CA as the chart's bundle.
smoke_ca() {
  if [[ ! -s "${CA_DIR}/customer.crt" ]]; then
    mkdir -p "$CA_DIR"
    (
      cd "$CA_DIR"
      openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
      openssl req -x509 -new -key ca.key -sha256 -days 2 -subj /CN=smoke-ca -out ca.crt
      openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out customer.key
      openssl req -new -key customer.key -sha256 -subj "/CN=${CUSTOMER_HOST}" -out customer.csr
      printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$CUSTOMER_HOST" >customer.ext
      openssl x509 -req -in customer.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 2 -sha256 -extfile customer.ext -out customer.crt
    ) >/dev/null 2>&1
  fi
  kubectl create namespace "$NS" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" create configmap smoke-ca --from-file=ca.crt="${CA_DIR}/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

# map_current: MapCurrent is True and names the served revision.
map_current() {
  [[ "$(kubectl -n "$NS" get takecareconnector map -o jsonpath='{.status.conditions[?(@.type=="MapCurrent")].status} {.status.conditions[?(@.type=="MapCurrent")].message}')" =~ ^True\ serving\ revision\ [0-9a-f]+ ]]
}

# map_ready: the map connector is Ready with its five tools, all read, none
# content (spec 08 §5, ADR 0014).
map_ready() {
  connector_ready map || return 1
  [[ "$(kubectl -n "$NS" get takecareconnector map -o jsonpath='{range .status.tools[*]}{.name}={.class}{.content}{"\n"}{end}' | sort | tr '\n' ' ')" == "blast_radius=read entry=read map_at=read neighbours=read path=read " ]]
}

# wait_condition KIND NAME TYPE STATUS waits up to two minutes for a
# condition, printing the conditions when it does not come.
wait_condition() {
  local kind="$1" name="$2" ctype="$3" want="$4"
  for _ in $(seq 60); do
    [[ "$(kubectl -n "$NS" get "$kind" "$name" -o jsonpath="{.status.conditions[?(@.type==\"$ctype\")].status}" 2>/dev/null)" == "$want" ]] && return 0
    sleep 2
  done
  kubectl -n "$NS" get "$kind" "$name" -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' >&2
  return 1
}

# wait_condition_long KIND NAME TYPE STATUS SECONDS: wait_condition with a
# longer bound, for what pulls an image first (the agent's pod).
wait_condition_long() {
  local kind="$1" name="$2" ctype="$3" want="$4" seconds="$5"
  for _ in $(seq $((seconds / 5))); do
    [[ "$(kubectl -n "$NS" get "$kind" "$name" -o jsonpath="{.status.conditions[?(@.type==\"$ctype\")].status}" 2>/dev/null)" == "$want" ]] && return 0
    sleep 5
  done
  kubectl -n "$NS" get "$kind" "$name" -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' >&2
  return 1
}

# mcp_call NAMESPACE POD URL TOOL [ARGS]: from the pod, opens an MCP session
# at URL and calls TOOL with the JSON object ARGS (none by default); prints
# the JSON-RPC answer. An allowed tool answers a "result" (an error result
# when arguments are missing); a tool the gateway refuses answers a
# JSON-RPC "error".
# The call is a POST, or METHOD when set in the environment; it carries
# the AUTH header line when set (the Doc's Bib token, bib_auth).
mcp_call() {
  local args="${5:-}"
  [[ -n "$args" ]] || args='{}'
  # shellcheck disable=SC2016 # the script expands in the pod, not here
  kubectl -n "$1" exec "$2" -- sh -c '
    url=$0 tool=$1 args=$2 method=$3 auth=$4 accept="Accept: application/json, text/event-stream" json="Content-Type: application/json"
    sid=$(curl -s -m 10 -D - -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"smoke\",\"version\":\"0\"}}}" "$url" |
      tr -d "\r" | sed -n "s/^[Mm]cp-[Ss]ession-[Ii]d: //p")
    curl -s -m 10 -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" -H "Mcp-Session-Id: $sid" \
      -d "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}" "$url"
    curl -s -m 20 -X "$method" -H "$json" -H "$accept" -H "$auth" -H "Mcp-Session-Id: $sid" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"$tool\",\"arguments\":$args}}" -w "\nHTTP %{http_code}" "$url"
  ' "$3" "$4" "$args" "${METHOD:-POST}" "${AUTH:-X-Smoke: none}"
}

# bib_auth: the header line carrying the Doc's Bib token, for the calls on
# the Doc's model and MCP routes (ADR 0030).
bib_auth() { printf 'Authorization: Bearer %s' "$BIB_TOKEN"; }

# mcp_allowed NAMESPACE POD URL TOOL [ARGS]: succeeds when the call gets a
# result, within 20 s: the gateway applies a new or changed policy a few
# seconds after it is written. A refusal of a tool off the allow-list waits
# the same way (mcp_unknown_tool); every refusal asserts its exact answer.
mcp_allowed() {
  local _ out
  for _ in $(seq 10); do
    out="$(mcp_call "$@")"
    grep -q '"result"' <<<"$out" && return 0
    sleep 2
  done
  mcp_diagnose "$3" "$out"
  return 1
}

# mcp_diagnose URL ANSWER: says, for a failed check only, what the gateway
# answered (its status and the first line of the body, bounded) and the
# route's allow-list as the cluster holds it, so that a re-render window
# shows. Never a header or a token.
mcp_diagnose() {
  local path="${1#*://*/}" status first
  status="$(grep -o '^HTTP [0-9]*$' <<<"$2" | tail -1)"
  first="$(grep -v '^HTTP [0-9]*$' <<<"$2" | grep -v '^$' | head -1 | cut -c1-200)"
  # /mcp/<namespace>/<kind>.<role>/<connector> is served by
  # role-<kind>-<n>-<role>-mcp-<m>-<connector>, n and m the names' lengths.
  local role connector name policy tools
  IFS=/ read -r _ _ role connector <<<"$path"
  name="${role#*.}"
  policy="$(kubectl -n "$NS" get agentgatewaypolicies -o jsonpath='{range .items[*]}{.metadata.name} generation={.metadata.generation} {.spec.backend.mcp.authorization.policy.matchExpressions[0]}{"\n"}{end}' 2>/dev/null |
    grep -F "role-${role%%.*}-${#name}-${name}-mcp-${#connector}-${connector} " || true)"
  tools="$(kubectl -n "$NS" get takecareconnector "$connector" -o jsonpath='{range .status.tools[*]}{.name} {end}' 2>/dev/null || true)"
  {
    echo "      last answer: ${status:-no status}: ${first:-empty body}"
    echo "      policy now: ${policy:-none found for ${role}/${connector}}"
    echo "      connector ${connector} status.tools ($(wc -w <<<"$tools" | tr -d ' ')): ${tools:-none}"
  } >>"${DIAG:-/dev/stderr}"
}

# mcp_unknown_tool NAMESPACE POD URL TOOL [ARGS]: succeeds when the gateway
# refuses the tool as off the route's allow-list (JSON-RPC -32602, "unknown
# resource": since agentgateway 1.7 a denied tool reads like a missing one),
# within 20 s: a policy just changed applies a few seconds after it is
# written, so the tool may still answer for a moment.
mcp_unknown_tool() {
  local _ out
  for _ in $(seq 10); do
    out="$(mcp_call "$@")"
    if grep -q '"code":-32602' <<<"$out" && grep -q '"message":"unknown resource"' <<<"$out" && ! grep -q '"result"' <<<"$out"; then
      return 0
    fi
    sleep 2
  done
  mcp_diagnose "$3" "$out"
  return 1
}

# mcp_forbidden NAMESPACE POD URL TOOL [ARGS]: succeeds when the gateway
# refuses the call with a 403 (a route-level authorization) and no result.
mcp_forbidden() {
  local out
  out="$(mcp_call "$@")"
  grep -q '^HTTP 403$' <<<"$out" && ! grep -q '"result"' <<<"$out" && return 0
  mcp_diagnose "$3" "$out"
  return 1
}

# mcp_table NAMESPACE POD URL TOOL: calls TOOL once per line of the
# standard input, each the JSON object of a call's arguments as written, in
# one session and one exec (the arguments travel on its input: the largest
# would not fit a command line). Prints one line per call, in order: "rule"
# for the 403 of the route's rule, "list" for the refusal of the tool list
# (HTTP 400, JSON-RPC -32602, "unknown resource"), "result", or "other"
# with the status.
mcp_table() {
  # shellcheck disable=SC2016 # the script expands in the pod, not here
  kubectl -n "$1" exec -i "$2" -- sh -c '
    url=$0 tool=$1 auth=$2 accept="Accept: application/json, text/event-stream" json="Content-Type: application/json"
    sid=$(curl -s -m 10 -D - -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"smoke\",\"version\":\"0\"}}}" "$url" </dev/null |
      tr -d "\r" | sed -n "s/^[Mm]cp-[Ss]ession-[Ii]d: //p")
    while IFS= read -r args; do
      out=$(printf "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"%s\",\"arguments\":%s}}" "$tool" "$args" |
        curl -s -m 20 -X POST -H "$json" -H "$accept" -H "$auth" -H "Mcp-Session-Id: $sid" --data-binary @- -w "\nHTTP %{http_code}" "$url")
      code=${out##*HTTP }
      case "$out" in
        *"\"result\""*) echo result ;;
        *"\"code\":-32602"*"\"message\":\"unknown resource\""* | *"\"message\":\"unknown resource\""*"\"code\":-32602"*) [ "$code" = 400 ] && echo list || echo "other $code" ;;
        *) [ "$code" = 403 ] && echo rule || echo "other $code" ;;
      esac
    done
  ' "$3" "$4" "${AUTH:-X-Smoke: none}"
}

# mcp_table_as FILE NAMESPACE POD URL TOOL: succeeds when each case of the
# table FILE ({name, args, want}) gets the answer of a closed route: the
# tool list's refusal where the rule lets the call through (want true), the
# rule's 403 elsewhere. Every case must have its answer, and both kinds
# must be there. Names the cases that got another.
mcp_table_as() {
  local file="$1" got want bad
  shift
  want="$(jq -r '.[] | (if .want then "list" else "rule" end) + "\t" + .name' "$file")"
  got="$(jq -r '.[].args' "$file" | mcp_table "$@")" || return 1
  if [[ "$(wc -l <<<"$got")" -ne "$(jq length "$file")" ]] || ! grep -q '^list' <<<"$want" || ! grep -q '^rule' <<<"$want"; then
    echo "      $(wc -l <<<"$got" | tr -d ' ') answers for $(jq length "$file") cases" >>"${DIAG:-/dev/stderr}"
    return 1
  fi
  bad="$(paste <(printf '%s\n' "$got") <(printf '%s\n' "$want") | awk -F'\t' '$1 != $2 {print "      " $3 ": want " $2 ", got " $1}')"
  [[ -z "$bad" ]] && return 0
  head -20 <<<"$bad" >>"${DIAG:-/dev/stderr}"
  return 1
}

# mcp_protection_unknown NAMESPACE POD URL TOOL [ARGS]: succeeds when the
# call reaches the propose server, which answers ProtectionUnknown (it
# could not read the default branch's protection), within 20 s.
mcp_protection_unknown() {
  local _ out
  for _ in $(seq 10); do
    out="$(mcp_call "$@")"
    grep -q '"result"' <<<"$out" && grep -q 'ProtectionUnknown' <<<"$out" && return 0
    sleep 2
  done
  mcp_diagnose "$3" "$out"
  return 1
}

# retry_allowed NAMESPACE POD URL TOOL [ARGS]: mcp_allowed once a policy
# change has reached the proxy (mcp_allowed retries already; this bounds the
# wait the same way as retry_forbidden).
retry_allowed() {
  local _
  for _ in $(seq 15); do
    mcp_allowed "$@" && return 0
    sleep 2
  done
  return 1
}

# retry_forbidden NAMESPACE POD URL TOOL [ARGS]: mcp_forbidden, retried
# while a policy change reaches the proxy.
retry_forbidden() {
  local _
  for _ in $(seq 15); do
    mcp_forbidden "$@" && return 0
    sleep 2
  done
  return 1
}

# survey_alerting NAME: creates a survey of the smoke Intendant by hand and
# prints its phase and its alerting layer's first not-seen reason once it is
# Completed (or the phase it stopped at). The operator makes it its
# Intendant's when it admits it, so it goes with the Intendant (spec 10 §4).
survey_alerting() {
  kubectl -n "$NS" create -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: { name: $1, namespace: ${NS} }
spec: { intendantRef: { kind: TakeCareIntendant, name: smoke-intendant } }
EOF
  local _
  for _ in $(seq 150); do
    [[ "$(kubectl -n "$NS" get takecaresurvey "$1" -o jsonpath='{.status.phase}')" == Completed ]] && break
    sleep 2
  done
  kubectl -n "$NS" get takecaresurvey "$1" -o jsonpath='{.status.phase} {.status.layers[?(@.name=="alerting")].notSeen[0].reason}'
}

# mcp_call_with HEADER NAMESPACE POD URL TOOL ARGS: one tools/call in its
# own session, with HEADER (a "Name: value" line) on every request; prints
# the answer's text and its HTTP status, like mcp_call (AUTH included).
mcp_call_with() {
  # shellcheck disable=SC2016 # the script expands in the pod, not here
  kubectl -n "$2" exec "$3" -- sh -c '
    url=$0 tool=$1 args=$2 hdr=$3 auth=$4 accept="Accept: application/json, text/event-stream" json="Content-Type: application/json"
    sid=$(curl -s -m 10 -D - -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" -H "$hdr" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"smoke\",\"version\":\"0\"}}}" "$url" |
      tr -d "\r" | sed -n "s/^[Mm]cp-[Ss]ession-[Ii]d: //p")
    curl -s -m 10 -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" -H "$hdr" -H "Mcp-Session-Id: $sid" \
      -d "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}" "$url"
    curl -s -m 20 -X POST -H "$json" -H "$accept" -H "$auth" -H "$hdr" -H "Mcp-Session-Id: $sid" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"$tool\",\"arguments\":$args}}" -w "\nHTTP %{http_code}" "$url"
  ' "$4" "$5" "$6" "$1" "${AUTH:-X-Smoke: none}"
}

# c1_setup creates those smoke-only objects (c1_cleanup deletes them).
c1_setup() {
  kubectl -n demo-apps apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata: { name: smoke-c1-wide, namespace: demo-apps }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: smoke-c1-secrets, namespace: demo-apps }
rules: [{ apiGroups: [""], resources: [secrets], verbs: [get, list] }]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: smoke-c1-wide, namespace: demo-apps }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: Role, name: smoke-c1-secrets }
subjects: [{ kind: ServiceAccount, name: smoke-c1-wide, namespace: demo-apps }]
---
apiVersion: v1
kind: Secret
metadata: { name: smoke-c1-probe, namespace: demo-apps }
stringData: { probe: not-a-real-secret }
EOF
  kubectl -n demo-apps run smoke-c1-pod --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 600 >/dev/null 2>&1 || true
}

# c1_cleanup deletes the smoke-only objects of the kubernetes server's lock
# checks: an account that may read Secrets in demo-apps, its dummy Secret,
# and the binding that lets the add-on's own account read them. Never in a
# chart; called after the checks and from the EXIT trap.
c1_cleanup() {
  kubectl -n demo-apps delete rolebinding smoke-c1-wide smoke-c1-addon --ignore-not-found --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n demo-apps delete role smoke-c1-secrets --ignore-not-found --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n demo-apps delete serviceaccount smoke-c1-wide --ignore-not-found --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n demo-apps delete secret smoke-c1-probe --ignore-not-found --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n demo-apps delete pod smoke-c1-pod --ignore-not-found --now --request-timeout=10s >/dev/null 2>&1 || true
}

# mcp_not_found NAMESPACE POD URL TOOL [ARGS]: succeeds when the gateway
# answers 404 (no route matches the path) and no result: an MCP route
# matches its exact path only (spec 05). mcp_not_found_with METHOD … sends
# the call with METHOD.
mcp_not_found() {
  local out
  out="$(mcp_call "$@")"
  grep -q '^HTTP 404$' <<<"$out" && ! grep -q '"result"' <<<"$out" && return 0
  mcp_diagnose "$3" "$out"
  return 1
}
mcp_not_found_with() {
  local METHOD="$1" # read by mcp_call, which mcp_not_found calls
  shift
  mcp_not_found "$@"
}

# mcp_forbidden_with METHOD NAMESPACE POD URL TOOL [ARGS]: mcp_forbidden,
# the call sent with METHOD instead of POST.
mcp_forbidden_with() {
  local METHOD="$1" # read by mcp_call, which mcp_forbidden calls
  shift
  mcp_forbidden "$@"
}

# mcp_stream_and_close NAMESPACE POD URL: succeeds when a session's
# standalone stream (GET) reaches the prometheus server, which has none and
# answers 405 (stateless since v0.17.0), and its close (DELETE) is accepted,
# as the operator's MCP client does them: a route-level rule must let both
# through, and would answer 403.
# The three requests present the AUTH header line, as the operator's client
# presents its token on each of them (a route with a -bib refuses any
# request without it).
mcp_stream_and_close() {
  local out
  # shellcheck disable=SC2016 # the script expands in the pod, not here
  out="$(kubectl -n "$1" exec "$2" -- sh -c '
    url=$0 auth=$1 accept="Accept: application/json, text/event-stream" json="Content-Type: application/json"
    sid=$(curl -s -m 10 -D - -o /dev/null -X POST -H "$json" -H "$accept" -H "$auth" \
      -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"smoke\",\"version\":\"0\"}}}" "$url" |
      tr -d "\r" | sed -n "s/^[Mm]cp-[Ss]ession-[Ii]d: //p")
    echo "GET $(curl -s -m 3 -o /dev/null -w "%{http_code}" -H "Accept: text/event-stream" -H "$auth" -H "Mcp-Session-Id: $sid" "$url")"
    echo "DELETE $(curl -s -m 10 -o /dev/null -w "%{http_code}" -X DELETE -H "$auth" -H "Mcp-Session-Id: $sid" "$url")"
  ' "$3" "${AUTH:-X-Smoke: none}")"
  grep -q '^GET 405$' <<<"$out" && grep -qE '^DELETE 20[02]$' <<<"$out" && return 0
  echo "      answers: $(tr '\n' ' ' <<<"$out")" >>"${DIAG:-/dev/stderr}"
  return 1
}

# mcp_refused NAMESPACE POD URL TOOL [ARGS]: succeeds when the call is
# answered with an error and no result: a refusal, not a broken network.
mcp_refused() {
  local out
  out="$(mcp_call "$@")"
  grep -q '"error"' <<<"$out" && ! grep -q '"result"' <<<"$out" && return 0
  mcp_diagnose "$3" "$out"
  return 1
}

# operator_metrics prints the operator's metrics. They are served over HTTPS
# behind authentication and authorization: a ServiceAccount allowed to get
# /metrics only, and a port-forward (the demo runs one replica, the leader).
operator_metrics() {
  kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata: { name: smoke-metrics, namespace: ${NS} }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: smoke-metrics-reader }
rules: [{ nonResourceURLs: [/metrics], verbs: [get] }]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: smoke-metrics-reader }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: smoke-metrics-reader }
subjects: [{ kind: ServiceAccount, name: smoke-metrics, namespace: ${NS} }]
EOF
  local token pf out=""
  token="$(kubectl -n "$NS" create token smoke-metrics --duration=10m)"
  kubectl -n "$NS" port-forward deploy/takecare-operator 18443:8443 >/dev/null 2>&1 &
  pf=$!
  for _ in $(seq 20); do
    out="$(curl -sk -m 5 -H "Authorization: Bearer ${token}" https://127.0.0.1:18443/metrics)" && [[ -n "$out" ]] && break
    sleep 1
  done
  # Reaped before the print: bash's own printf can fail with "Interrupted
  # system call" when the forward's end is signalled during its write, and
  # set -e then stops the script.
  kill "$pf" 2>/dev/null || true
  wait "$pf" 2>/dev/null || true
  printf '%s\n' "$out"
}

# platform_ready waits for the platform's Ready condition, printing the
# conditions when it does not come.
# operator_not_forbidden fails when the operator's log has a line saying
# the API server refused it something: its rights are part of the release
# (a list at the cluster scope under a namespaced Role, for one). The count
# and the first lines go to the diagnostics.
operator_not_forbidden() {
  local lines
  lines="$(kubectl -n "$NS" logs deploy/takecare-operator 2>/dev/null | grep -i forbidden || true)"
  [[ -z "$lines" ]] && return 0
  { echo "  $(wc -l <<<"$lines" | tr -d ' ') forbidden lines in the operator's log, the first:"; head -3 <<<"$lines" | cut -c1-300 | sed 's/^/  /'; } >>"$DIAG"
  return 1
}

platform_ready() {
  for _ in $(seq 60); do
    [[ "$(kubectl get takecareplatform main -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" == "True" ]] && return 0
    sleep 2
  done
  kubectl get takecareplatform main -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}' >&2
  return 1
}

upgrade() {
  checks=0 failed=0
  log "upgrade with a changed value (server-side apply under Helm 4), the CA bundle kept"
  # The install set the bundle for the demo's fake forge: it must stay on
  # the operator and, in the url phase, reach the gateway's backend.
  smoke_ca
  "$HELM" upgrade takecare-crds charts/takecare-crds -n "$NS" \
    --set image.tag="$IMAGE_TAG" --set demo.enabled=true --wait --timeout 5m
  "$HELM" upgrade takecare charts/takecare -n "$NS" \
    -f charts/takecare/values-demo.yaml \
    --set operator.image.tag="$IMAGE_TAG" --set addons.report.image.tag="$IMAGE_TAG" --set addons.demoCorpus.image.tag="$IMAGE_TAG" --set addons.map.image.tag="$IMAGE_TAG" --set addons.history.image.tag="$IMAGE_TAG" --set demo.app.image.tag="$IMAGE_TAG" "${PROPOSE_VALUES[@]}" "${FORGE_VALUES[@]}" --set operator.extraArgs[0]=--zap-log-level=debug --set ranger.caps.gateway.requestsPerMinute=600 --set-json 'ranger.caps.models=[{"name":"default","requestsPerMinute":2,"burst":1}]' --wait --timeout 10m
  check "helm upgrade of both charts succeeded without a field manager conflict" true
  check "operator rolled out with the new argument" \
    kubectl -n "$NS" rollout status deploy/takecare-operator --timeout=120s
  verify
}

# egress_closed NAMESPACE POD URL: the probe POD gets no connection to URL
# (curl exit 7, refused, or 28, timed out) on two tries in a row, within
# 30 tries a second apart.
# k3s' embedded policy controller (kube-router) programs a new pod's
# rules after the pod starts: under the smoke's pod churn a probe that is
# already Ready may still get out on its first tries, then is cut within
# about a second. Kubernetes allows this window ("Pod lifecycle" in the
# NetworkPolicy concepts). A policy that never applies still fails: the
# probe connects on every try. One closed try is not enough: a pod with no
# policy can time out once on a slow network, so the next try must be
# closed too, and an answer in between starts the count again. The last
# exit is written to stdout.
egress_closed() {
  local ns="$1" pod="$2" url="$3" rc closed=0 _
  for _ in $(seq 30); do
    rc=0
    kubectl -n "$ns" exec "$pod" -- curl -sSk -o /dev/null --connect-timeout 5 --max-time 10 "$url" >/dev/null 2>&1 || rc=$?
    if [[ "$rc" == 7 || "$rc" == 28 ]]; then
      closed=$((closed + 1))
      [[ "$closed" -ge 2 ]] && { echo "$rc"; return 0; }
    else
      closed=0
    fi
    sleep 1
  done
  # Never the exit of a single closed try: the callers read 7 or 28 as closed.
  [[ "$rc" == 7 || "$rc" == 28 ]] && rc="${rc}-once"
  echo "$rc"
  return 1
}

# engine_agent_egress AGENT: an engine agent pod opens no connection
# outside the cluster (takecare-engine-agents-egress: DNS, the gateway,
# the kagent controller and the collector only, ADR 0004, 0008), and
# still reaches the gateway. The probe is a pod with the agents' label
# (kagent 0.10.7: app=kagent), so the policy selects it while no
# Deployment or Service does. Outside, it must time out (curl exit 28: the
# policy drops the packet) or be refused (7) once its policy is in place
# (egress_closed); an answer on every try fails. The
# control, smoke-a2a in the same namespace, carries no agent label and
# must connect: without it a cluster with no way out would pass.
engine_agent_egress() {
  local agent="$1" outside=1.1.1.1 rc=0 got
  kubectl -n kagent exec smoke-a2a -- curl -sSk -o /dev/null --connect-timeout 5 --max-time 10 "https://${outside}/" >/dev/null 2>&1 || rc=$?
  [[ "$rc" == 0 ]] || { echo "  the control pod could not reach ${outside}:443 (curl exit ${rc}): the check cannot tell" >>"$DIAG"; return 1; }
  kubectl -n kagent delete pod smoke-agent-egress-probe --ignore-not-found --now >/dev/null 2>&1 || true
  # The probe goes on every path out, a failed start or wait included.
  if ! { kubectl -n kagent run smoke-agent-egress-probe --image="$SMOKE_CURL_IMAGE" --restart=Never \
      --labels=app=kagent,kagent=smoke-agent-egress-probe --command -- sleep 300 >/dev/null &&
    kubectl -n kagent wait pod/smoke-agent-egress-probe --for=condition=Ready --timeout=120s >/dev/null; }; then
    echo "  the agent-labelled probe pod did not become ready" >>"$DIAG"
    kubectl -n kagent delete pod smoke-agent-egress-probe --ignore-not-found --wait=false >/dev/null 2>&1 || true
    return 1
  fi
  rc="$(egress_closed kagent smoke-agent-egress-probe "https://${outside}/")" || true
  got="$(kubectl -n kagent exec smoke-agent-egress-probe -- curl -s -o /dev/null -m 10 -w '%{http_code}' \
    "http://agentgateway-proxy.${NS}.svc/api/a2a/kagent/${agent}/.well-known/agent-card.json" 2>/dev/null || true)"
  kubectl -n kagent delete pod smoke-agent-egress-probe --ignore-not-found --wait=false >/dev/null 2>&1 || true
  [[ "$rc" == 7 || "$rc" == 28 ]] || { echo "  an agent pod to ${outside}:443, 30 tries: last curl exit ${rc}, want 7 (refused) or 28 (timed out) twice in a row" >>"$DIAG"; return 1; }
  # The gateway answers; the route's Bib refuses a call without the
  # operator's token (lot B3): a 401 is the gateway's own answer.
  [[ "$got" == 401 ]] || { echo "  an agent pod to the gateway's A2A route: ${got:-no answer}, want 401 (reached, refused by the Bib)" >>"$DIAG"; return 1; }
}

# bib_code TOKEN URL: the HTTP status of one MCP initialize on URL from the
# smoke-a2a pod, with TOKEN as its bearer ("-" for none). The token is
# never printed.
bib_code() {
  local auth=(-H "X-Smoke: none") out rc=0
  [[ "$1" == - ]] || auth=(-H "Authorization: Bearer $1")
  out="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' "${auth[@]}" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' "$2" 2>/dev/null)" || rc=$?
  # curl prints a code even when it fails (000); no output at all means the
  # exec itself failed (the probe pod gone, the API unreachable): say so,
  # never as an HTTP answer.
  if [[ -z "$out" ]]; then
    echo "exec-failed(rc=${rc})"
  else
    echo "$out"
  fi
}

# a2a_wait_code WANT TOKEN URL: within 30 s, one GET of URL (an agent's
# card on its A2A route) from the smoke-a2a pod with TOKEN as its bearer
# ("-" for none) answers WANT; the last answer goes to the diagnosis
# otherwise. The token is never printed.
a2a_wait_code() {
  local auth=(-H "X-Smoke: none") _ got
  [[ "$2" == - ]] || auth=(-H "Authorization: Bearer $2")
  for _ in $(seq 15); do
    got="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' "${auth[@]}" "$3" 2>/dev/null || true)"
    [[ "$got" == "$1" ]] && return 0
    sleep 2
  done
  echo "      ${3##*/api/a2a/}: last answer ${got:-none}, want $1" >>"$DIAG"
  return 1
}

# bib_wait_code WANT TOKEN URL: bib_code until it answers WANT, within 30 s
# (a policy just written reaches the proxy a few seconds later); the last
# answer goes to the diagnosis otherwise.
bib_wait_code() {
  local _ got
  for _ in $(seq 15); do
    got="$(bib_code "$2" "$3")"
    [[ "$got" == "$1" ]] && return 0
    sleep 2
  done
  echo "      ${3##*/mcp/}: last answer ${got:-none}, want $1" >>"$DIAG"
  return 1
}

# bib_expired_check: the Doc's token minted for ten minutes when the Bib's
# checks began is refused once it expired past the gateway's leeway (60 s).
# Waits what is left of 690 s; a token never minted fails the check, so a
# smoke that skipped the minting never passes it silently (ADR 0030).
bib_expired_check() {
  local left
  if [[ -z "$BIB_EXPIRED" ]]; then
    echo "      the expired-token check did not run: no token was minted" >>"$DIAG"
    return 1
  fi
  left=$((BIB_MINTED + 690 - $(date +%s)))
  if ((left > 0)); then
    log "waiting ${left}s for the Doc's ten-minute token to expire past the leeway"
    sleep "$left"
  fi
  bib_wait_code 401 "$BIB_EXPIRED" "$1"
}

# runs_digest DIGEST CONTAINER SELECTOR: in the engine namespace, every
# container of that name in the running pods SELECTOR picks runs the image
# of that digest. A pod being deleted, which an upgrade leaves for a moment,
# is not compared; no pod left to compare, or an empty DIGEST, is a failure.
runs_digest() {
  local ids
  ids="$(kubectl -n kagent get pods -l "$3" -o go-template="{{range .items}}{{if and (not .metadata.deletionTimestamp) (eq .status.phase \"Running\")}}{{range .status.containerStatuses}}{{if eq .name \"$2\"}}{{.imageID}}{{\"\\n\"}}{{end}}{{end}}{{end}}{{end}}")" || return 1
  [[ "$1" == sha256:* && -n "$ids" ]] && ! grep -qvF "$1" <<<"$ids" && return 0
  echo "      running: ${ids:-no such container in a running pod}" >>"${DIAG:-/dev/stderr}"
  return 1
}

# bib_verify AGENT GATEWAY: the Bib of the smoke Doc (ADR 0030, spec 16
# §17.1 lot B1). Its agent's token, minted here with the admin kubeconfig
# for the gateway's audience, is the one later calls on the Doc's model and
# MCP routes present (BIB_TOKEN); a ten-minute one is kept for the expired
# check at the Doc's end.
bib_verify() {
  local agent="$1" gw="$2" route other api digest
  local mroute="${gw}/mcp/${NS}/doc.smoke-doc/kubernetes"
  check "the platform read the cluster's issuer and keys: BibReady=True" \
    wait_condition takecareplatform main BibReady True
  check "the Doc's Bib is in force: EngineReady's reason is Ready, not BibPending" \
    bash -c "for _ in \$(seq 60); do [[ \$(kubectl -n ${NS} get takecaredoc smoke-doc -o jsonpath='{.status.conditions[?(@.type==\"EngineReady\")].reason}') == Ready ]] && exit 0; sleep 2; done; exit 1"
  check "one -bib policy on each of the Doc's routes, its A2A route's among them" \
    bash -c "p=\$(kubectl -n ${NS} get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=doc.smoke-doc -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}' | grep -- '-bib\$' | sort); r=\$(kubectl -n ${NS} get httproutes -l takecare.agaetis.fr/role-instance=doc.smoke-doc -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}' | grep -E -- '-(model|mcp)-|-a2a\$' | sed 's/\$/-bib/' | sort); [[ -n \$p && \$p == \"\$r\" && \$p == *-a2a-bib* ]]"
  # The pin is the gateway's own data-plane image: the proxy runs its digest,
  # and so does every sidecar; every ReplicaSet of the agent carries the
  # sidecar, so no pod of it ever ran without its Bib (one roll).
  digest="${AGENTGATEWAY_IMAGE##*@}"
  check "the gateway's proxy and the Doc's sidecar run the pinned digest (${digest:0:19}…)" \
    bash -c "kubectl -n ${NS} get pods -l gateway.networking.k8s.io/gateway-name=agentgateway-proxy -o jsonpath='{.items[*].status.containerStatuses[*].imageID}' | grep -qF '${digest}' && kubectl -n kagent get pods -l kagent=${agent} -o jsonpath='{.items[*].status.containerStatuses[?(@.name==\"takecare-bib\")].imageID}' | grep -qF '${digest}'"
  # kagent's chart deploys its controller by tag, and the agents by
  # tag@digest: both run the digests of hack/versions.env. Its UI runs zero
  # replicas, so no pod shows its digest.
  check "kagent's controller runs the pinned digest (${KAGENT_CONTROLLER_DIGEST:0:19}…)" \
    runs_digest "$KAGENT_CONTROLLER_DIGEST" controller app.kubernetes.io/name=kagent,app.kubernetes.io/component=controller
  check "the Doc's agent runs kagent's pinned app digest (${KAGENT_APP_DIGEST:0:19}…)" \
    runs_digest "$KAGENT_APP_DIGEST" kagent "kagent=${agent}"
  check "every ReplicaSet of the Doc's agent carries the Bib sidecar: no pod ran without it" \
    bash -c "c=\$(kubectl -n kagent get replicasets -l kagent=${agent} -o jsonpath='{range .items[*]}{.spec.template.spec.containers[*].name}{\"\\n\"}{end}'); [[ -n \$c ]] && ! grep -v takecare-bib <<<\"\$c\""
  BIB_TOKEN="$(kubectl -n kagent create token "$agent" --audience takecare-gateway --duration=2h)"
  BIB_EXPIRED="$(kubectl -n kagent create token "$agent" --audience takecare-gateway --duration=10m)"
  BIB_MINTED="$(date +%s)"
  other="$(kubectl -n kagent create token default --audience takecare-gateway --duration=10m)"
  api="$(kubectl -n kagent create token "$agent" --duration=10m)"
  check "the Doc's own token for the gateway's audience is let through its MCP route (200)" \
    bib_wait_code 200 "$BIB_TOKEN" "$mroute"
  check "another account's token for the gateway's audience is refused (403)" \
    bib_wait_code 403 "$other" "$mroute"
  check "a call with no token is refused (401)" \
    bib_wait_code 401 - "$mroute"
  check "the Doc's token for the API server's audience is refused (401)" \
    bib_wait_code 401 "$api" "$mroute"
  # The Doc's A2A route admits the operator alone (spec 16 §17.1, lot B3):
  # its agent, another account and no token are refused at the gateway.
  local card="${gw}/api/a2a/kagent/${agent}/.well-known/agent-card.json" op
  op="$(op_token)"
  check "the operator's own token is let through the Doc's A2A route (200)" \
    a2a_wait_code 200 "$op" "$card"
  check "the Doc's agent token is refused on its own A2A route (403)" \
    a2a_wait_code 403 "$BIB_TOKEN" "$card"
  check "another account's token is refused on the Doc's A2A route (403)" \
    a2a_wait_code 403 "$other" "$card"
  check "a call with no token is refused on the Doc's A2A route (401)" \
    a2a_wait_code 401 - "$card"
  # A policy someone else attaches to the route with an Allow does not open
  # it: the Bib's Require must hold as well.
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: smoke-bib-allow, namespace: ${NS} }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: HTTPRoute, name: role-doc-9-smoke-doc-mcp-10-kubernetes }]
  traffic: { authorization: { action: Allow, policy: { matchExpressions: ["true"] } } }
EOF
  check "with an Allow co-attached to the route, another account's token is still refused (403)" \
    bib_still_refused "$other" "$mroute"
  kubectl -n "$NS" delete agentgatewaypolicy smoke-bib-allow --ignore-not-found >/dev/null
}

# bib_still_refused TOKEN URL: smoke-bib-allow was accepted and attached by
# the gateway, and TOKEN is refused (403) on five calls in a row over 10 s,
# so that the Allow had every chance to reach the proxy.
bib_still_refused() {
  local _ got
  for _ in $(seq 30); do
    [[ "$(kubectl -n "$NS" get agentgatewaypolicy smoke-bib-allow -o jsonpath='{.status.ancestors[*].conditions[?(@.type=="Accepted")].status} {.status.ancestors[*].conditions[?(@.type=="Attached")].status}' 2>/dev/null)" == 'True True' ]] && break
    sleep 2
  done
  for _ in $(seq 5); do
    got="$(bib_code "$1" "$2")"
    [[ "$got" == 403 ]] || { echo "      with the Allow: ${got:-no answer}, want 403" >>"$DIAG"; return 1; }
    sleep 2
  done
}

# role_token AGENT: a two-hour token of AGENT's account for the gateway's
# audience, minted with the admin kubeconfig; kagent creates the account
# with the agent, so the minting is retried for two minutes. Empty when it
# never came: every call presenting it then fails.
role_token() {
  local _ t=""
  for _ in $(seq 60); do
    t="$(kubectl -n kagent create token "$1" --audience takecare-gateway --duration=2h 2>/dev/null)" && break
    sleep 2
  done
  printf '%s' "$t"
}

# op_token: a two-hour token of the operator's own account for the
# gateway's audience: the subject the Intendant's and the Mécano's MCP
# routes, and the Coach's cluster ones, admit besides their agent (spec 16
# §17.1, lot B2; spec 19 §11).
op_token() {
  kubectl -n "$NS" create token takecare-operator --audience takecare-gateway --duration=2h
}

# role_bib_verify ROLE OWNER AGENT TOKEN MCPURL [OPTOKEN]: the Bib of a
# role other than the Doc (spec 16 §17.1, lot B2). The role's EngineReady
# reads Ready, one -bib policy stands on each of its model and MCP routes,
# every ReplicaSet of its agent carries the sidecar; on its MCP route
# MCPURL its agent's TOKEN is let through, another account's token is
# refused (403), no token and the agent's API-audience token too (401).
# With OPTOKEN, the operator's token is let through as well.
role_bib_verify() {
  local role="$1" owner="$2" agent="$3" token="$4" url="$5" op="${6:-}" other api
  role_bib_state "$role" "$owner" "$agent"
  other="$(kubectl -n kagent create token default --audience takecare-gateway --duration=10m)"
  api="$(kubectl -n kagent create token "$agent" --duration=10m)"
  check "the ${role}'s agent token is let through its MCP route (200)" \
    bib_wait_code 200 "$token" "$url"
  check "another account's token is refused on the ${role}'s MCP route (403)" \
    bib_wait_code 403 "$other" "$url"
  check "a call with no token is refused on the ${role}'s MCP route (401)" \
    bib_wait_code 401 - "$url"
  check "the ${role}'s agent token for the API server's audience is refused (401)" \
    bib_wait_code 401 "$api" "$url"
  if [[ -n "$op" ]]; then
    check "the operator's own token is let through the ${role}'s MCP route (200)" \
      bib_wait_code 200 "$op" "$url"
  fi
}

# role_bib_state ROLE OWNER AGENT: the role's EngineReady reads Ready, one
# -bib policy stands on each of its model and MCP routes, and every
# ReplicaSet of its agent carries the sidecar.
role_bib_state() {
  local role="$1" owner="$2" agent="$3"
  check "the ${role}'s Bib is in force: EngineReady's reason is Ready, not BibPending" \
    bash -c "for _ in \$(seq 150); do [[ \$(kubectl -n ${NS} get takecare${role} ${owner} -o jsonpath='{.status.conditions[?(@.type==\"EngineReady\")].reason}') == Ready ]] && exit 0; sleep 2; done; exit 1"
  check "one -bib policy on each of the ${role}'s routes, its A2A route's among them" \
    bash -c "p=\$(kubectl -n ${NS} get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=${role}.${owner} -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}' | grep -- '-bib\$' | sort); r=\$(kubectl -n ${NS} get httproutes -l takecare.agaetis.fr/role-instance=${role}.${owner} -o jsonpath='{range .items[*]}{.metadata.name}{\"\\n\"}{end}' | grep -E -- '-(model|mcp)-|-a2a\$' | sed 's/\$/-bib/' | sort); [[ -n \$p && \$p == \"\$r\" && \$p == *-a2a-bib* ]]"
  check "every ReplicaSet of the ${role}'s agent carries the Bib sidecar: no pod ran without it" \
    bash -c "c=\$(kubectl -n kagent get replicasets -l kagent=${agent} -o jsonpath='{range .items[*]}{.spec.template.spec.containers[*].name}{\"\\n\"}{end}'); [[ -n \$c ]] && ! grep -v takecare-bib <<<\"\$c\""
}

# bib_refused TOKEN URL: within 30 s a POST on URL with TOKEN is refused
# before any backend, 401 or 403, and never let through.
bib_refused() {
  local _ got
  for _ in $(seq 15); do
    got="$(bib_code "$1" "$2")"
    [[ "$got" == 401 || "$got" == 403 ]] && return 0
    sleep 2
  done
  echo "      ${2##*/roles/}: last answer ${got:-none}, want 401 or 403" >>"$DIAG"
  return 1
}

# survey_drift SURVEY REASON REF: the survey's inventory lists a Bib drift
# line REASON on REF (Kind/name).
survey_drift() {
  kubectl -n "$NS" get takecaresurvey "$1" -o json |
    jq -e --arg r "$2" --arg f "$3" '.status.inventory.bibDrifts > 0 and ([.status.inventory.bibDrift[]? | select(.reason == $r and .ref == $f)] | length > 0)' >/dev/null
}

# pod_burst TOKEN URL [BODY]: up to 60 quick calls with TOKEN on URL, in
# one loop inside the probe pod (one kubectl exec per call is slow enough
# for a minute's refill to keep up), stopping at the first refusal; prints
# the codes, one per line. With BODY, each call is a POST of BODY as MCP
# asks, and a refusal by a rate limit is printed 200/-32003: agentgateway
# v1.7.0 answers a rate-limited MCP request 200 with the JSON-RPC error
# -32003, never 429 (mcp/mod.rs, maybe_convert_mcp_error).
pod_burst() {
  # shellcheck disable=SC2016 # expanded by the pod's shell, not here
  local loop='i=0; while [ "$i" -lt 60 ]; do if [ -n "$3" ]; then c=$(curl -s -o /tmp/burst -m 10 -w "%{http_code}" -X POST -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -H "Authorization: Bearer $1" -d "$3" "$2"); grep -q "\"code\":-32003" /tmp/burst && c="$c/-32003"; else c=$(curl -s -o /dev/null -m 10 -w "%{http_code}" -H "Authorization: Bearer $1" "$2"); fi; echo "$c"; case "$c" in 429 | */-32003) break ;; esac; i=$((i + 1)); done'
  kubectl -n kagent exec smoke-a2a -- sh -c "$loop" sh "$1" "$2" "${3:-}" 2>/dev/null || true
}

# MCP_INIT: an MCP initialize request, the body of pod_burst's MCP calls.
MCP_INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'

# doc_chat_code CHAT: the code of one model call of the Doc's agent on its
# model route CHAT.
doc_chat_code() {
  kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
    -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$1" 2>/dev/null || true
}

# ranger_caps_split DROUTE: ranger-caps holds, on the A2A routes it names
# exactly (namespace, kind and name, the Doc's among them, no model or MCP
# route), the gateway's shared entry alone; on the others the shared entry,
# then the agent's, keyed; and the Doc's model route DROUTE has no cap of
# its own; and the Ranger lists per-agent-request-limit. The Doc's A2A
# route is routes.A2ARouteName of doc.smoke-doc.
ranger_caps_split() {
  local cond entries
  local want="600|30/jwt.iss + \" \" + jwt.sub"
  local prefix="proxy.route.namespace == \"${NS}\" && proxy.route.kind == \"HTTPRoute\" && proxy.route.name in ["
  cond="$(kubectl -n "$NS" get agentgatewaypolicy ranger-caps -o jsonpath='{.spec.traffic.rateLimit.conditional[0].condition}')"
  entries="$(kubectl -n "$NS" get agentgatewaypolicy ranger-caps -o jsonpath='{.spec.traffic.rateLimit.conditional[0].policy.local[*].requests}|{.spec.traffic.rateLimit.conditional[1].policy.local[1].requests}/{.spec.traffic.rateLimit.conditional[1].policy.local[1].key}')"
  [[ "$entries" == "$want" && "$cond" == "$prefix"* && "$cond" == *'"role-doc-9-smoke-doc-a2a"'* &&
    "$cond" != *-model-* && "$cond" != *-mcp-* ]] &&
    ! kubectl -n "$NS" get agentgatewaypolicy "ranger-cap-${1}" >/dev/null 2>&1 &&
    kubectl get takecareranger main -o jsonpath='{range .status.markers[?(@.policy=="ranger-caps")]}{.name} {end}' | grep -q per-agent-request-limit
}

# ranger_per_agent_checks GW AGENT DROUTE: the Expert's budget per agent
# (spec 09 §4). At Expert, the caps are the gateway's 600 a minute and
# perAgent at 30, with no model cap: the Doc's model route DROUTE has no
# ranger-cap-<route> of its own, so ranger-caps counts it like the MCP
# routes; the A2A routes count the shared entry alone (render.go,
# gatewayCaps). 60 quick calls of the operator on the Doc's A2A card: none
# 429, its budget per agent left off the A2A routes and the shared 600 far
# off. Then a burst of the Doc's agent on its MCP route meets its own
# bucket: a refusal (200 with the JSON-RPC error -32003) within 40 calls
# can only be the keyed entry's. Right after, the same caller on its model
# route is refused too (429): one bucket per caller across the routes
# ranger-caps counts. And the operator's next A2A call still passes. A
# changed limit starts fresh buckets. The level and the caps are restored
# (caps first), here and by the EXIT trap.
ranger_per_agent_checks() {
  local gw="$1" agent="$2" droute="$3" op codes=() n=0 code=none others=() mcpcodes=() gateway c _
  local card="${1}/api/a2a/kagent/${2}/.well-known/agent-card.json" chat="${1}/roles/${NS}/doc.smoke-doc/models/default/v1/chat/completions"
  local mcp="${1}/mcp/${NS}/doc.smoke-doc/kubernetes"
  RANGER_LEVEL_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.level}')"
  RANGER_CAPS_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.caps}')"
  gateway="$(jq -c '.gateway // {}' <<<"$RANGER_CAPS_SAVED")"
  # One request, so that the API sees Expert and perAgent together.
  kubectl patch takecareranger main --type=json \
    -p "[{\"op\":\"add\",\"path\":\"/spec/level\",\"value\":\"Expert\"},{\"op\":\"add\",\"path\":\"/spec/caps\",\"value\":{\"gateway\":${gateway},\"perAgent\":{\"requestsPerMinute\":30}}}]" >/dev/null
  for _ in $(seq 30); do
    ranger_caps_split "$droute" && break
    sleep 2
  done
  check "at Expert with no model cap, ranger-caps counts a budget per agent off the A2A routes it names, the Doc's model route has no cap of its own, and the Ranger lists per-agent-request-limit" \
    ranger_caps_split "$droute"
  # The proxy drops the route's cap a few seconds after its object: while
  # it stands (two a minute, burst one), the second of two quick calls is
  # refused.
  for _ in $(seq 15); do
    others=("$(doc_chat_code "$chat")" "$(doc_chat_code "$chat")")
    [[ "${others[0]}" != 429 && "${others[1]}" != 429 ]] && break
    sleep 3
  done
  # Up to three bursts of 60, five seconds apart, while the proxy takes the
  # new policy: the Doc's agent on its MCP route meets its own bucket.
  for _ in 1 2 3; do
    mcpcodes=() code=none
    while read -r c; do mcpcodes+=("$c") code="$c"; done < <(pod_burst "$BIB_TOKEN" "$mcp" "$MCP_INIT")
    [[ "$code" == 200/-32003 ]] && n=${#mcpcodes[@]} && break
    sleep 5
  done
  others=("$(doc_chat_code "$chat")")
  op="$(op_token)"
  while read -r c; do codes+=("$c"); done < <(pod_burst "$op" "$card")
  others+=("$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H "Authorization: Bearer ${op}" "$card" 2>/dev/null || true)")
  log "the Doc's agent under its 30 a minute on its MCP route: ${#mcpcodes[@]} calls, last ${code}; right after, on its model route: ${others[0]}; the operator on the Doc's A2A card: ${#codes[@]} calls, $(printf '%s\n' "${codes[@]}" | sort | uniq -c | tr -s ' \n' ' '), then ${others[1]}"
  if [[ "$n" == 0 ]]; then
    log "ranger-caps: $(kubectl -n "$NS" get agentgatewaypolicy ranger-caps -o jsonpath='{.metadata.generation} {.spec.traffic.rateLimit} {range .status.ancestors[*].conditions[*]}{.type}={.status}/{.observedGeneration} {end}' 2>&1)"
  fi
  check "one caller over its own budget is refused on its MCP route before the shared one is reached (the Doc's agent: 200 with the JSON-RPC error -32003 within 40 calls under the gateway's 600)" \
    bash -c "(( $n > 0 && $n <= 40 ))"
  check "the same caller's bucket holds on its model route too (the Doc's agent right after: 429)" \
    test "${others[0]}" = 429
  check "the budget per agent leaves the operator's A2A calls alone (60 quick calls on the Doc's A2A card, then one more: none 429)" \
    bash -c "(( ${#codes[@]} == 60 )) && ! printf '%s\n' ${codes[*]:-none} ${others[1]:-none} | grep -qvE '^[1-9][0-9][0-9]\$' && ! printf '%s\n' ${codes[*]:-none} ${others[1]:-none} | grep -qx 429"
  # Caps first: the API refuses perAgent below Expert.
  kubectl patch takecareranger main --type=json -p "[{\"op\":\"replace\",\"path\":\"/spec/caps\",\"value\":${RANGER_CAPS_SAVED}}]" >/dev/null
  kubectl patch takecareranger main --type=merge -p "{\"spec\":{\"level\":\"${RANGER_LEVEL_SAVED}\"}}" >/dev/null
  check "the Ranger's level and caps are restored exactly as they were" \
    test "$(kubectl get takecareranger main -o jsonpath='{.spec.level}|{.spec.caps}')" = "${RANGER_LEVEL_SAVED}|${RANGER_CAPS_SAVED}"
  RANGER_CAPS_SAVED="" RANGER_LEVEL_SAVED=""
  # The operator's own calls (runs, card probes) wait for the restored
  # policy.
  for _ in $(seq 30); do
    [[ "$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H "Authorization: Bearer ${op}" "$card" 2>/dev/null || true)" != 429 ]] && break
    sleep 2
  done
}

# verify: the ADR 0007 installation requirements, as they hold on the
# cluster, not as they render (test/chart covers the rendering).
verify() {
  local sa="system:serviceaccount:kagent:kagent-controller"
  log "RBAC of the kagent controller (rbac.namespaces=[kagent])"
  check_not "controller cannot read Secrets in ${NS}" kubectl auth can-i get secrets -n "$NS" --as="$sa"
  check_not "controller cannot read Secrets in kube-system" kubectl auth can-i get secrets -n kube-system --as="$sa"
  check_not "controller cannot exec in pods of ${NS}" kubectl auth can-i create pods/exec -n "$NS" --as="$sa"
  check_not "controller cannot mint ServiceAccount tokens in ${NS}" kubectl auth can-i create serviceaccounts/token -n "$NS" --as="$sa"
  check_not "controller cannot create pods in ${NS}" kubectl auth can-i create pods -n "$NS" --as="$sa"
  check "controller still reconciles in kagent (creates Deployments)" kubectl auth can-i create deployments -n kagent --as="$sa"
  check "kagent UI runs zero replicas" test "$(kubectl -n kagent get deploy kagent-ui -o jsonpath='{.spec.replicas}')" = "0"

  log "the platform controller (spec 01)"
  check "TakeCarePlatform main reaches Ready=True" platform_ready
  check "one model backend per model, in ${NS}, and no AgentgatewayModel" \
    bash -c "[[ \$(kubectl -n ${NS} get agentgatewaybackends model-default -o jsonpath='{.spec.ai.provider.openai.model}') != '' && -z \$(kubectl -n ${NS} get agentgatewaymodels -o name) ]]"
  check "the tracing policy targets the Gateway" \
    test "$(kubectl -n "$NS" get agentgatewaypolicies takecare-tracing -o jsonpath='{.spec.targetRefs[0].name}')" = "agentgateway-proxy"
  check_not "no generated object carries the provider key" \
    bash -c "{ kubectl -n ${NS} get agentgatewaybackends,agentgatewaypolicies -o yaml; kubectl -n kagent get modelconfigs -o yaml; } | grep -q smoke-placeholder"
  check "status.models[0].route names the model's backend" \
    test "$(kubectl get takecareplatform main -o jsonpath='{.status.models[0].route}')" = "model-default"
  log "the Ranger (spec 09): Practitioner in the demo, a generous request limit for the smoke"
  check "TakeCareRanger main reaches Ready=True: its Markers are accepted by the gateway" \
    bash -c "for _ in \$(seq 60); do [[ \$(kubectl get takecareranger main -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status}') == True ]] && exit 0; sleep 2; done; kubectl get takecareranger main -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{\"\\n\"}{end}' >&2; exit 1"
  local p
  for p in ranger-journal ranger-guards ranger-caps; do
    check "the gateway accepted ${p}" \
      test "$(kubectl -n "$NS" get agentgatewaypolicy "$p" -o jsonpath='{.status.ancestors[0].conditions[?(@.type=="Accepted")].status}')" = "True"
  done
  # The demo profile's stable production gaps (spec 01, AC 6); the gateway
  # scrape gap is transient there and NetworkPolicies are on.
  check "ProductionReady=False in the demo, listing content-capture-on and single-replica" \
    bash -c "g=\$(kubectl get takecareplatform main -o jsonpath='{.status.productionGaps[*].id}'); [[ \"\$(kubectl get takecareplatform main -o jsonpath='{.status.conditions[?(@.type==\"ProductionReady\")].status}')\" == False && \"\$g\" == *content-capture-on* && \"\$g\" == *single-replica* && \"\$g\" != *no-network-policies* ]]"
  # The chart's own Gateway takes routes from its namespace only (spec 01).
  check "the chart's Gateway raises no gateway-accepts-foreign-routes gap" \
    bash -c "[[ \"\$(kubectl get takecareplatform main -o jsonpath='{.status.productionGaps[*].id}')\" != *gateway-accepts-foreign-routes* ]]"

  log "the connectors (spec 05)"
  check "connector kubernetes reaches Ready=True with its tools classified" \
    connector_ready kubernetes
  check "connector prometheus reaches Ready=True" \
    connector_ready prometheus
  # In read-only mode the server advertises read tools only: every tool is
  # classed read and no destructive tool is offered at all.
  check "kubernetes tools are all classified read, resources_delete is not even offered" \
    bash -c "t=\$(kubectl -n ${NS} get takecareconnector kubernetes -o jsonpath='{range .status.tools[*]}{.name}={.class} {end}'); [[ \"\$t\" == *'pods_list=read'* && \"\$t\" != *'=act'* && \"\$t\" != *resources_delete* && \$(kubectl -n ${NS} get takecareconnector kubernetes -o jsonpath='{.status.toolCount}') -ge 9 ]]"
  check "the kubernetes add-on sees the demo's extra resources (DBProxy, ConfigMaps)" \
    test "$(kubectl -n "$NS" get takecareconnector kubernetes -o jsonpath='{.status.conditions[?(@.type=="ResourcesListable")].status}')" = "True"
  check "the read-only guard finds nothing forbidden on the add-on's ServiceAccount" \
    test "$(kubectl -n "$NS" get takecareconnector kubernetes -o jsonpath='{.status.conditions[?(@.type=="ReadOnlyGuard")].status}')" = "True"
  check_not "the add-on's ServiceAccount cannot read Secrets in the app namespace" \
    kubectl auth can-i get secrets -n demo-apps --as=system:serviceaccount:${NS}:takecare-addon-kubernetes
  log "the demo corpus connectors (spec 05): five read-only servers"
  for src in "${CORPUS_SOURCES[@]}"; do
    check "connector ${src} reaches Ready=True with its three read tools" corpus_ready "$src"
  done
  log "the demo's Map (spec 08): the map add-on over its ConfigMap"
  check "connector map reaches Ready=True with its five read tools, none content" map_ready
  check "connector map has MapCurrent=True with a revision, read from the server's /statusz" map_current
  log "the demo controller (spec 03): scenery, incident and reset under the demo Roles"
  kubectl -n "$NS" apply -f - >/dev/null <<'YAML'
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDemo
metadata:
  name: demo
spec:
  scenario: proxy-timeout
YAML
  check "TakeCareDemo reaches Ready=True with billing-api healthy" \
    wait_condition_long takecaredemo demo Ready True 180
  check "the healthy DBProxy keeps AWS's default idle timeout" \
    test -z "$(kubectl -n ack-system get dbproxies.rds.services.k8s.aws billing-db-proxy -o jsonpath='{.spec.idleClientTimeout}')"
  check "the controller writes the healthy corpus into the five ConfigMaps" \
    bash -c "for src in ${CORPUS_SOURCES[*]}; do [[ \$(kubectl -n ${NS} get configmap takecare-demo-corpus-\$src -o jsonpath='{.metadata.annotations.takecare\.agaetis\.fr/scenario}') == none && \$(kubectl -n ${NS} get configmap takecare-demo-corpus-\$src -o jsonpath='{.data.data\.json}' | wc -c) -gt 1000 ]] || exit 1; done"
  check "SceneryReady finds the rules Prometheus loaded equal to the chart's" \
    bash -c "for _ in \$(seq 24); do [[ \$(kubectl -n ${NS} get takecaredemo demo -o jsonpath='{.status.conditions[?(@.type==\"SceneryReady\")].message}') == *\"Prometheus loaded the chart's rules\"* ]] && exit 0; sleep 5; done; exit 1"
  kubectl -n "$NS" annotate takecaredemo demo takecare.agaetis.fr/incident="$(date +%s)" --overwrite >/dev/null
  check "the incident sets idleClientTimeout 600 and starts with the leaky pod" \
    bash -c "for _ in \$(seq 36); do [[ -n \$(kubectl -n ${NS} get takecaredemo demo -o jsonpath='{.status.expectedAlertWindow.from}') ]] && break; sleep 5; done; [[ \$(kubectl -n ack-system get dbproxies.rds.services.k8s.aws billing-db-proxy -o jsonpath='{.spec.idleClientTimeout}') == 600 && -n \$(kubectl -n ${NS} get takecaredemo demo -o jsonpath='{.status.incidentStartedAt}') ]]"
  kubectl -n "$NS" annotate takecaredemo demo takecare.agaetis.fr/reset="$(date +%s)" --overwrite >/dev/null
  check "the reset brings the demo back to phase Ready, healthy" \
    bash -c "for _ in \$(seq 36); do [[ \$(kubectl -n ${NS} get takecaredemo demo -o jsonpath='{.status.phase}') == Ready ]] && break; sleep 5; done; [[ \$(kubectl -n ${NS} get takecaredemo demo -o jsonpath='{.status.phase}') == Ready && -z \$(kubectl -n ack-system get dbproxies.rds.services.k8s.aws billing-db-proxy -o jsonpath='{.spec.idleClientTimeout}') ]]"
  kubectl -n "$NS" delete takecaredemo demo --timeout=60s >/dev/null
  check "deleting the TakeCareDemo removes billing-api and the DBProxy" \
    bash -c "! kubectl -n demo-apps get deployment billing-api >/dev/null 2>&1 && ! kubectl -n ack-system get dbproxies.rds.services.k8s.aws billing-db-proxy >/dev/null 2>&1"
  # The corpora went with their demo (ownerReferences): empty ones again, so
  # that the corpus servers stay ready for the upgrade's --wait.
  kubectl -n "$NS" wait --for=delete configmap/takecare-demo-corpus-incidents --timeout=60s >/dev/null 2>&1 || true
  empty_corpora
  log "the report connector (spec 05): log mode in the demo"
  check "connector report reaches Ready=True (log adapter)" \
    connector_ready report
  check "the report connector gets no gateway backend" \
    bash -c "! kubectl -n ${NS} get agentgatewaybackend mcp-report >/dev/null 2>&1"
  check "the demo platform reports the report-log-enabled gap" \
    bash -c "[[ \"\$(kubectl get takecareplatform main -o jsonpath='{.status.productionGaps[*].id}')\" == *report-log-enabled* ]]"
  # Only the operator may post: a pod carrying the operator's labels is
  # admitted by the NetworkPolicy (labels are the identity there), one
  # without them is not; and post_message shows up in the server's log.
  kubectl -n "$NS" delete pod smoke-post --ignore-not-found >/dev/null
  kubectl -n "$NS" run smoke-post --image="$SMOKE_CURL_IMAGE" --restart=Never \
    --labels="app.kubernetes.io/name=takecare,app.kubernetes.io/instance=takecare,app.kubernetes.io/component=operator" \
    --command -- sleep 300 >/dev/null
  kubectl -n "$NS" wait pod/smoke-post --for=condition=Ready --timeout=120s >/dev/null
  local post='{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"post_message","arguments":{"destination":"on-call","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"smoke diagnosis"}}],"text":"smoke"}}}'
  check "post_message from the operator's identity is accepted and logged" \
    bash -c "kubectl -n ${NS} exec smoke-post -- curl -s -m 10 -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '${post}' http://takecare-addon-report-log.${NS}.svc:8080/mcp | grep -q 'logged for destination on-call' && kubectl -n ${NS} logs deploy/takecare-addon-report-log --tail=20 | grep -q 'smoke diagnosis'"
  check_not "post_message with an unknown destination is refused by the server" \
    bash -c "kubectl -n ${NS} exec smoke-post -- curl -s -m 10 -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '${post//on-call/everyone}' http://takecare-addon-report-log.${NS}.svc:8080/mcp | grep -q 'logged for destination'"
  kubectl -n "$NS" delete pod smoke-post --now >/dev/null

  log "the Doc's trigger (spec 02 §1)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDoc
metadata: { name: smoke-doc, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [demo-apps], entities: [service/billing-api] }
  contentTools: [pods_log]
  connectors: { cluster: [kubernetes], metrics: [prometheus], map: [map], report: report }
  report: { practitioner: on-call }
EOF
  local token now alerts_url="http://takecare-alerts.${NS}.svc:8080/v1/alerts"
  token="$(kubectl -n "$NS" get secret takecare-alerting -o jsonpath='{.data.token}' | base64 -d)"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  local payload='{"version":"4","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"PodCrashLooping","namespace":"demo-apps","pod":"notifications-worker-5c7b9d8f4-q8zrt"},"annotations":{},"startsAt":"'"$now"'","fingerprint":"5m0ke00000000001"},{"status":"firing","labels":{"alertname":"PodNotReady","namespace":"demo-apps","pod":"notifications-worker-5c7b9d8f4-q8zrt"},"annotations":{},"startsAt":"'"$now"'","fingerprint":"5m0ke00000000002"}]}'
  kubectl -n "$NS" delete pod smoke-alert --ignore-not-found >/dev/null
  kubectl -n "$NS" run smoke-alert --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 300 >/dev/null
  kubectl -n "$NS" wait pod/smoke-alert --for=condition=Ready --timeout=120s >/dev/null
  check "the webhook refuses a call without the token (401)" \
    test "$(kubectl -n "$NS" exec smoke-alert -- curl -s -o /dev/null -w '%{http_code}' -X POST -d "$payload" "$alerts_url")" = "401"
  check "the webhook takes two alerts of one incident (202)" \
    test "$(kubectl -n "$NS" exec smoke-alert -- curl -s -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer ${token}" -d "$payload" "$alerts_url")" = "202"
  # The webhook answers on every replica; Queued is set by the leader,
  # which after an upgrade takes the lease up to the old one's expiry.
  # The record is Queued, or already further once the Doc's agent answers.
  check "one investigation for the incident, the second alert folded into it, admitted" \
    bash -c "for _ in \$(seq 30); do [[ -n \$(kubectl -n ${NS} get takecareinvestigations -l takecare.agaetis.fr/fingerprint=5m0ke00000000001 -o jsonpath='{.items[0].status.phase}' 2>/dev/null) ]] && break; sleep 2; done; n=\$(kubectl -n ${NS} get takecareinvestigations -l takecare.agaetis.fr/fingerprint=5m0ke00000000001 -o name | wc -l | tr -d ' '); m=\$(kubectl -n ${NS} get takecareinvestigations -l takecare.agaetis.fr/fingerprint=5m0ke00000000002 -o name | wc -l | tr -d ' '); a=\$(kubectl -n ${NS} get takecareinvestigations -l takecare.agaetis.fr/fingerprint=5m0ke00000000001 -o jsonpath='{.items[0].status.alerts[0].name} {.items[0].status.phase}'); [[ \$n == 1 && \$m == 0 && \$a =~ ^PodNotReady\ (Queued|Running|Failed|TimedOut)\$ ]]"
  kubectl -n "$NS" delete pod smoke-alert --now >/dev/null
  kubectl -n "$NS" delete takecareinvestigations -l takecare.agaetis.fr/fingerprint=5m0ke00000000001 >/dev/null

  log "the Doc's rendering (spec 02 §2, ADR 0008, 0009)"
  local agent=takecare-doc-smoke-doc gw="http://agentgateway-proxy.${NS}.svc"
  check "the Doc's Agent lists the read tools of its three connectors, every reference with toolNames" \
    bash -c "for _ in \$(seq 30); do kubectl -n kagent get agent ${agent} >/dev/null 2>&1 && break; sleep 2; done; t=\$(kubectl -n kagent get agent ${agent} -o jsonpath='{range .spec.declarative.tools[*]}{.mcpServer.name}={.mcpServer.toolNames}{\"\\n\"}{end}'); [[ \$(grep -c '=\\[\"' <<<\"\$t\") == 3 && \"\$t\" == *pods_list* && \"\$t\" == *execute_query* && \"\$t\" == *blast_radius* ]]"
  check "the Doc's gateway policy for the map connector lets its five read tools through (spec 08 §9)" \
    test "$(kubectl -n "$NS" get agentgatewaypolicy role-doc-9-smoke-doc-mcp-3-map -o jsonpath='{.spec.backend.mcp.authorization.policy.matchExpressions[0]}')" = 'mcp.tool.name in ["blast_radius", "entry", "map_at", "neighbours", "path"]'
  check "the Agent's content-capture switches follow the platform" \
    bash -c "want=\$(kubectl get takecareplatform main -o jsonpath='{.spec.observability.captureContent}'); for v in ADK_CAPTURE_MESSAGE_CONTENT_IN_SPANS TRACELOOP_TRACE_CONTENT; do [[ \$(kubectl -n kagent get agent ${agent} -o jsonpath=\"{.spec.declarative.deployment.env[?(@.name=='\$v')].value}\") == \"\${want:-false}\" ]] || exit 1; done"
  check "the Doc's own ModelConfig goes through its model route, by its Bib sidecar on loopback (spec 01, ADR 0030)" \
    test "$(kubectl -n kagent get modelconfig ${agent} -o jsonpath='{.spec.openAI.baseUrl}')" = "http://127.0.0.1:15080/roles/${NS}/doc.smoke-doc/models/default/v1"
  check "the Doc's model route leads to the model's backend" \
    test "$(kubectl -n "$NS" get httproute role-doc-9-smoke-doc-model-7-default -o jsonpath='{.spec.rules[0].backendRefs[0].name}')" = "model-default"
  check "EngineReady=True: the agent's card answers through the gateway's A2A route" \
    wait_condition_long takecaredoc smoke-doc EngineReady True 300
  check "the smoke Doc's scope.entities is covered through the Map's entry tool: no blind spot (spec 08 §7)" \
    bash -c "[[ \$(kubectl -n ${NS} get takecaredoc smoke-doc -o jsonpath='{.spec.scope.entities[0]}') == service/billing-api && -z \$(kubectl -n ${NS} get takecaredoc smoke-doc -o jsonpath='{.status.blindSpots}') ]]"
  kubectl -n kagent delete pod smoke-a2a --ignore-not-found >/dev/null
  # The probe lives until the Doc's end: the Bib's expired-token check
  # waits 690 s after the token is minted, on top of every check between
  # (deleted explicitly before the Doc is).
  kubectl -n kagent run smoke-a2a --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 3600 >/dev/null
  kubectl -n kagent wait pod/smoke-a2a --for=condition=Ready --timeout=120s >/dev/null
  local code=(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}')
  bib_verify "$agent" "$gw"
  # Below the agent's path the route is a prefix: on kagent 0.10.7 only the
  # card and the agent's own A2A endpoint live there (every other sub-path
  # is that endpoint). Pinned, so that a version serving more is noticed.
  # The route admits the operator alone: the call presents its token.
  local a2aop
  a2aop="$(op_token)"
  check "below the agent's path, an invented sub-path is the agent's A2A endpoint (JSON-RPC -32600)" \
    bash -c "kubectl -n kagent exec smoke-a2a -- curl -s -m 10 -H 'Authorization: Bearer ${a2aop}' '${gw}/api/a2a/kagent/${agent}/invented/sub/path' | grep -q '\"code\":-32600'"
  check "a sibling agent whose name starts the same is outside the route (404)" \
    test "$("${code[@]}" "${gw}/api/a2a/kagent/${agent}x/.well-known/agent-card.json")" = "404"
  check "through the gateway, the engine's API is out of reach: /api/agents has no route (404)" \
    test "$("${code[@]}" "${gw}/api/agents")" = "404"
  check "an engine agent pod cannot open TCP 443 outside the cluster and still reaches the gateway, while another pod can" \
    engine_agent_egress "$agent"
  # The Ranger's journal (spec 09 §7): a request through the gateway leaves
  # a line in the proxy's access log carrying the journal's mark (the proxy
  # logs requests without the journal too).
  local probe="ranger-journal-probe-$RANDOM"
  "${code[@]}" "${gw}/${probe}" >/dev/null
  check "the Ranger's journal logged a request through the gateway" \
    bash -c "for _ in \$(seq 15); do kubectl -n ${NS} logs -l gateway.networking.k8s.io/gateway-name=agentgateway-proxy --tail=-1 | grep ${probe} | grep -q 'takecare.journal=\"ranger\"' && exit 0; sleep 2; done; exit 1"
  # The Ranger's filtering and caps (spec 09 §9) on the smoke Doc's model
  # route, both answered by the gateway before any provider: a secret shape
  # is refused with the Ranger's message, and the per-model cap (2 a minute,
  # burst 1: the gateway lets three through) limits a run of quick calls.
  local chat="${gw}/roles/${NS}/doc.smoke-doc/models/default/v1/chat/completions" key_reply
  key_reply="$(kubectl -n kagent exec smoke-a2a -- curl -s -m 10 -w ' %{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
    -d '{"model":"default","messages":[{"role":"user","content":"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"}]}' "$chat")"
  log "a private key on the model route: ${key_reply##* }"
  check "a request carrying a private key is refused with the Ranger's message (403)" \
    bash -c "[[ '${key_reply##* }' == 403 && '${key_reply% *}' == *'rejected by the Ranger'* ]]"
  local limited=() last _
  for _ in 1 2 3 4 5; do
    last="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
      -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$chat")"
    limited+=("$last")
    [[ "$last" == 429 ]] && break
  done
  log "quick calls on the model route: ${limited[*]}"
  check "the per-model cap (2 a minute, burst 1) answers a run of quick calls with 429" \
    test "$last" = 429
  # The model path of 0.8, without the namespace, stays on the same route
  # until 1.0.0-rc.1, for an agent still on its previous render: its call
  # is answered by the route (its cap, or the model), never as a path no
  # route matches.
  local legacy
  legacy="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
    -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "${gw}/roles/doc.smoke-doc/models/default/v1/chat/completions" 2>/dev/null || true)"
  log "a call on the model path of 0.8: ${legacy:-none}"
  check "the model path of 0.8 still leads to the Doc's model route (not 404, not refused by its Bib)" \
    bash -c "[[ -n '${legacy}' && '${legacy}' != 000 && '${legacy}' != 404 && '${legacy}' != 401 && '${legacy}' != 403 ]]"
  # The gateway budget on a capped route (spec 09 §4): a route-level limit
  # replaces the gateway's in agentgateway, so the Ranger repeats the
  # gateway's budget in the route's cap. With the gateway at 30 a minute
  # (burst 30) and the model cap at 1000, quick calls on the Doc's model
  # route meet the gateway's entry. A changed limit starts a fresh bucket;
  # the restore waits on the data plane, and the EXIT trap restores too.
  local droute=role-doc-9-smoke-doc-model-7-default glimited=() g429=0 gcode
  RANGER_CAPS_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.caps}')"
  kubectl patch takecareranger main --type=merge \
    -p '{"spec":{"caps":{"gateway":{"requestsPerMinute":30,"burst":30},"models":[{"name":"default","requestsPerMinute":1000,"burst":1000}]}}}' >/dev/null
  for _ in $(seq 30); do
    [[ "$(kubectl -n "$NS" get agentgatewaypolicy "ranger-cap-${droute}" -o jsonpath='{.spec.traffic.rateLimit.local[1].requests}')" == 30 ]] && break
    sleep 2
  done
  check "the Ranger lists gateway-request-limit on the Doc's capped route" \
    bash -c "kubectl get takecareranger main -o jsonpath='{range .status.markers[?(@.policy==\"ranger-cap-${droute}\")]}{.name} {end}' | grep -q gateway-request-limit"
  for _ in $(seq 80); do
    gcode="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
      -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$chat")"
    glimited+=("$gcode")
    [[ "$gcode" == 429 ]] && g429=$((g429 + 1))
  done
  log "quick calls on the Doc's model route under the gateway's 30 a minute: ${g429} of ${#glimited[@]} answered 429"
  check "with a generous model cap, the gateway's request limit repeated on the route answers 429" \
    test "$g429" -gt 0
  # The gateway's shared entry on ranger-caps (30 a minute, burst 30, so a
  # bucket of 60 refilled by 30 each minute, which starts full): the
  # operator's bursts of 60 on the Doc's A2A card meet it within their
  # three, which shows the policy live;
  # right after, with the shared bucket spent, the Doc's agent on its MCP
  # route is refused as well: agentgateway v1.7.0 counts MCP calls, and
  # answers a refused one 200 with the JSON-RPC error -32003 (spec 09 §10).
  local gop gcodes=() gn=0 gmcp=() c
  gop="$(op_token)"
  for _ in 1 2 3; do
    gcodes=() gcode=none
    while read -r c; do gcodes+=("$c") gcode="$c"; done < <(pod_burst "$gop" "${gw}/api/a2a/kagent/${agent}/.well-known/agent-card.json")
    [[ "$gcode" == 429 ]] && gn=${#gcodes[@]} && break
    sleep 5
  done
  while read -r c; do gmcp+=("$c"); done < <(pod_burst "$BIB_TOKEN" "${gw}/mcp/${NS}/doc.smoke-doc/kubernetes" "$MCP_INIT")
  log "the operator under the gateway's 30 a minute on the Doc's A2A card: ${#gcodes[@]} calls, last ${gcode}; the Doc's agent right after, on its MCP route: ${#gmcp[@]} calls, $(printf '%s\n' "${gmcp[@]}" | sort | uniq -c | tr -s ' \n' ' ')"
  check "the gateway's shared request limit answers 429 on an A2A route (the operator, within three bursts of 60 under 30 a minute, burst 30)" \
    bash -c "(( $gn > 0 ))"
  check "the gateway's shared request limit counts MCP calls (the Doc's agent on its MCP route once it is spent: 200 with the JSON-RPC error -32003 within 40 calls, a minute's refill being 30)" \
    bash -c "(( ${#gmcp[@]} <= 40 )) && [[ '${gmcp[*]: -1}' == 200/-32003 ]]"
  # Replace the field: a merge patch would keep the keys the saved value
  # does not name (the burst set above).
  kubectl patch takecareranger main --type=json -p "[{\"op\":\"replace\",\"path\":\"/spec/caps\",\"value\":${RANGER_CAPS_SAVED}}]" >/dev/null
  check "the Ranger's caps are restored exactly as they were" \
    test "$(kubectl get takecareranger main -o jsonpath='{.spec.caps}')" = "$RANGER_CAPS_SAVED"
  RANGER_CAPS_SAVED=""
  # The operator's own calls (runs, card probes) wait for the restored
  # policy.
  for _ in $(seq 30); do
    gcode="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H "Authorization: Bearer ${gop}" "${gw}/api/a2a/kagent/${agent}/.well-known/agent-card.json" 2>/dev/null || true)"
    [[ "$gcode" != 429 ]] && break
    sleep 2
  done
  ranger_per_agent_checks "$gw" "$agent" "$droute"

  log "the Doc's runs (spec 02 §2): no model provider in the smoke, a run fails"
  local reports_before run_payload
  reports_before="$(kubectl -n "$NS" logs deploy/takecare-addon-report-log | grep -c 'logged for destination' || true)"
  run_payload='{"version":"4","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"HighErrorRate","namespace":"demo-apps","service":"billing-api"},"annotations":{"description":"smoke run"},"startsAt":"'"$(date -u +%Y-%m-%dT%H:%M:%SZ)"'","fingerprint":"5m0ke00000000003"}]}'
  kubectl -n "$NS" delete pod smoke-run --ignore-not-found >/dev/null
  kubectl -n "$NS" run smoke-run --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 300 >/dev/null
  kubectl -n "$NS" wait pod/smoke-run --for=condition=Ready --timeout=120s >/dev/null
  kubectl -n "$NS" exec smoke-run -- curl -s -o /dev/null -X POST -H "Authorization: Bearer ${token}" -d "$run_payload" "http://takecare-alerts.${NS}.svc:8080/v1/alerts"
  kubectl -n "$NS" delete pod smoke-run --now >/dev/null
  local run_sel="takecare.agaetis.fr/fingerprint=5m0ke00000000003"
  check "a run of the real agent ends Failed with the engine's reason (no provider key in the smoke)" \
    bash -c "for _ in \$(seq 60); do p=\$(kubectl -n ${NS} get takecareinvestigations -l ${run_sel} -o jsonpath='{.items[0].status.phase}'); [[ \$p == Failed || \$p == TimedOut || \$p == Completed ]] && break; sleep 3; done; [[ \$p == Failed && \$(kubectl -n ${NS} get takecareinvestigations -l ${run_sel} -o jsonpath='{.items[0].status.reason}') == EngineFailed:* ]]"
  check "the run recorded its task ID and its trace ID" \
    bash -c "[[ -n \$(kubectl -n ${NS} get takecareinvestigations -l ${run_sel} -o jsonpath='{.items[0].status.engine.taskID}') && \$(kubectl -n ${NS} get takecareinvestigations -l ${run_sel} -o jsonpath='{.items[0].status.traceID}') =~ ^[0-9a-f]{32}\$ ]]"
  check "the run's usage was accounted one scrape later (UsageAttributed set, with a reason when not measured)" \
    bash -c "for _ in \$(seq 30); do [[ -n \$(kubectl -n ${NS} get takecareinvestigations -l ${run_sel} -o jsonpath='{.items[0].status.conditions[?(@.type==\"UsageAttributed\")].status}') ]] && exit 0; sleep 3; done; exit 1"
  check "a failed run publishes nothing: the report server logged no new post" \
    test "$(kubectl -n "$NS" logs deploy/takecare-addon-report-log | grep -c 'logged for destination' || true)" = "$reports_before"
  local metrics
  metrics="$(operator_metrics)"
  # Only the run lines go to the check: the whole page passes the 128 KiB
  # a single argument may hold on Linux once every role's controller
  # reports its metrics.
  local run_metrics
  run_metrics="$(grep -E '^takecare_run(s_total|_cancels_total)' <<<"$metrics" || true)"
  log "the run metrics (of ${#metrics} bytes): $(tr '\n' ' ' <<<"$run_metrics")"
  check "takecare_runs_total counts the failed run, and no cancellation was requested" \
    bash -c "grep -Eq '^takecare_runs_total\{outcome=\"failed\",role=\"doc\"\} [1-9]' <<<\"\$1\" && ! grep -q '^takecare_run_cancels_total' <<<\"\$1\"" _ "$run_metrics"
  kubectl -n "$NS" delete takecareinvestigations -l "$run_sel" >/dev/null

  # AC 4: a tool the Doc may no longer call is refused by the gateway at
  # once, whatever the agent still lists. pods_log is reclassified act.
  # The chart's own overrides (the content marks) are put back after.
  local tools
  tools="$(kubectl -n "$NS" get takecareconnector kubernetes -o jsonpath='{.spec.tools}')"
  kubectl -n "$NS" patch takecareconnector kubernetes --type=merge -p '{"spec":{"tools":[{"name":"pods_log","class":"act"}]}}' >/dev/null
  for _ in $(seq 30); do
    [[ "$(kubectl -n "$NS" get agentgatewaypolicy role-doc-9-smoke-doc-mcp-10-kubernetes -o jsonpath='{.spec.backend.mcp.authorization.policy.matchExpressions[0]}')" != *pods_log* ]] && break
    sleep 2
  done
  local route="${gw}/mcp/${NS}/doc.smoke-doc/kubernetes" AUTH
  AUTH="$(bib_auth)"
  check "a forged call to pods_log through the Doc's route is refused" \
    mcp_unknown_tool kagent smoke-a2a "$route" pods_log
  check "a call to pods_list through the Doc's route is let through" \
    mcp_allowed kagent smoke-a2a "$route" pods_list
  kubectl -n "$NS" patch takecareconnector kubernetes --type=merge -p "{\"spec\":{\"tools\":${tools:-null}}}" >/dev/null
  # The kubernetes server's own locks (spec 05): its own account whatever
  # a caller sends, Secrets refused by the server itself, the tools our
  # RBAC never serves not offered. A smoke-only account may read Secrets in
  # demo-apps; its token, sent in either bearer header through the Doc's
  # route, must not reach them. The probes look for the dummy Secret's
  # name only, never a value.
  log "the kubernetes server's own locks (spec 05)"
  c1_setup
  local wide secrets='{"apiVersion":"v1","kind":"Secret","namespace":"demo-apps"}' hdr out
  wide="$(kubectl -n demo-apps create token smoke-c1-wide --duration=10m)"
  # The own account: smoke-c1-wide may list no Pods, the add-on's Role
  # always may; a Pod list with the wide token in kubernetes-authorization,
  # beside the Doc's Bib, must come back, so the token was ignored
  # (passthrough would answer forbidden). In Authorization the wide token
  # takes the Bib's place, and the gateway refuses it before the server
  # (401, ADR 0030). Secrets stay refused whatever the token.
  local pods='{"apiVersion":"v1","kind":"Pod","namespace":"demo-apps"}'
  out="$(AUTH="X-Smoke: none" mcp_call_with "Authorization: Bearer ${wide}" kagent smoke-a2a "$route" resources_list "$pods")"
  check "a wider token in Authorization takes the Bib's place: the gateway refuses it (401)" \
    bash -c "grep -q '^HTTP 401\$' <<<\"\$1\" && ! grep -q smoke-c1-pod <<<\"\$1\"" _ "$out"
  out="$(AUTH="X-Smoke: none" mcp_call_with "Authorization: Bearer ${wide}" kagent smoke-a2a "$route" resources_list "$secrets")"
  check "Secrets are out of reach with the wider token in Authorization (401)" \
    bash -c "grep -q '^HTTP 401\$' <<<\"\$1\" && ! grep -q smoke-c1-probe <<<\"\$1\"" _ "$out"
  hdr=kubernetes-authorization
  out="$(mcp_call_with "${hdr}: Bearer ${wide}" kagent smoke-a2a "$route" resources_list "$pods")"
  check "a wider token in ${hdr} is ignored: the server lists Pods with its own account" \
    bash -c "grep -q smoke-c1-pod <<<\"\$1\" && ! grep -q -i forbidden <<<\"\$1\"" _ "$out"
  out="$(mcp_call_with "${hdr}: Bearer ${wide}" kagent smoke-a2a "$route" resources_list "$secrets")"
  check "Secrets are refused whatever the token in ${hdr} (resource not allowed)" \
    bash -c "! grep -q smoke-c1-probe <<<\"\$1\" && grep -q 'resource not allowed' <<<\"\$1\"" _ "$out"
  kubectl -n demo-apps create rolebinding smoke-c1-addon --role=smoke-c1-secrets --serviceaccount="${NS}:takecare-addon-kubernetes" >/dev/null
  out="$(mcp_call_with "X-Smoke: none" kagent smoke-a2a "$route" resources_get '{"apiVersion":"v1","kind":"Secret","namespace":"demo-apps","name":"smoke-c1-probe"}')"
  check "with an RBAC grant on Secrets, the server still refuses them itself (resource not allowed)" \
    bash -c "! grep -q not-a-real-secret <<<\"\$1\" && grep -q 'resource not allowed' <<<\"\$1\"" _ "$out"
  c1_cleanup
  check "the smoke-only grant is gone: the add-on's account may not list Secrets" \
    test "$(kubectl auth can-i list secrets -n demo-apps --as="system:serviceaccount:${NS}:takecare-addon-kubernetes")" = no
  check "the connector no longer lists the tools our RBAC never serves" \
    bash -c "for _ in \$(seq 30); do t=\$(kubectl -n ${NS} get takecareconnector kubernetes -o jsonpath='{range .status.tools[*]}{.name} {end}'); [[ \$t == *pods_list* && \$t != *nodes_log* && \$t != *nodes_stats_summary* && \$t != *nodes_top* && \$t != *projects_list* ]] && exit 0; sleep 2; done; exit 1"
  out="$(mcp_call_with "X-Smoke: none" kagent smoke-a2a "$route" pods_top '{"namespace":"demo-apps"}')"
  log "pods_top through the Doc's route: $(head -c 120 <<<"$out" | tr '\n' ' ')"
  check "pods_top stays: our Role grants metrics.k8s.io pods, and it answers without a refusal" \
    bash -c "grep -q '^HTTP 200' <<<\"\$(tail -1 <<<\"\$1\")\" && ! grep -q -i forbidden <<<\"\$1\"" _ "$out"
  # Every role's routes carry a Bib (lot B2): the Intendant's and the
  # Mécano's MCP routes admit the operator's own token, which the calls
  # standing for the operator's (the survey's, the collector's) present;
  # the Kiné's present its agent's.
  local optoken
  optoken="$(op_token)"
  # The Intendant's routes (spec 10 §4, §8): the gateway lets get_rules
  # through with the survey's arguments only, by the route-level argument
  # rule (its own policy, which the operator's client check doubles), and
  # refuses a tool off the allow-list by the MCP authorization.
  log "the Intendant's routes (spec 10 §4)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareIntendant
metadata: { name: smoke-intendant, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [demo-apps] }
  connectors: { map: [map], cluster: [kubernetes], metrics: [prometheus] }
EOF
  check "the Intendant reaches Ready=True, its three routes rendered" \
    wait_condition_long takecareintendant smoke-intendant Ready True 120
  # The Ranger's per-model cap covers every role kind's model route
  # (spec 09 §4): the Intendant's route to the capped model gets its own
  # cap, and a run of quick calls is answered 429 by the gateway.
  local icap=ranger-cap-role-intendant-15-smoke-intendant-model-7-default
  check "the gateway accepted ${icap}, the per-model cap on the Intendant's model route" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get agentgatewaypolicy ${icap} -o jsonpath='{.status.ancestors[0].conditions[?(@.type==\"Accepted\")].status}' 2>/dev/null) == True ]] && exit 0; sleep 2; done; exit 1"
  # The model route admits the Intendant's agent alone once its Bib is in
  # force: the calls present its token (good before the -bib too).
  local iagent=takecare-intendant-smoke-intendant itoken
  itoken="$(role_token "$iagent")"
  local ichat="${gw}/roles/${NS}/intendant.smoke-intendant/models/default/v1/chat/completions" ilimited=() ilast
  for _ in 1 2 3 4 5; do
    ilast="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "Authorization: Bearer ${itoken}" \
      -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$ichat")"
    ilimited+=("$ilast")
    [[ "$ilast" == 429 ]] && break
  done
  log "quick calls on the Intendant's model route: ${ilimited[*]}"
  check "the per-model cap answers a run of quick calls on the Intendant's model route with 429" \
    test "$ilast" = 429
  local iroute="${gw}/mcp/${NS}/intendant.smoke-intendant"
  # The Intendant's agent (spec 10 §5): its own tools, never get_rules, and
  # its card through its A2A route once the engine runs it.
  check "the Intendant's agent is given the map's and the cluster's read tools, and no metrics tool" \
    bash -c "for _ in \$(seq 30); do kubectl -n kagent get agent ${iagent} >/dev/null 2>&1 && break; sleep 2; done; m=\$(agent_server ${iagent} map) && k=\$(agent_server ${iagent} kubernetes) && t=\$(kubectl -n kagent get agent ${iagent} -o jsonpath='{range .spec.declarative.tools[*]}{.mcpServer.name}={.mcpServer.toolNames}{\"\\n\"}{end}') && [[ \"\$t\" == *\"\$m\"=*map_at* && \"\$t\" == *\"\$k\"=*resources_list* && \"\$t\" != *get_rules* && \"\$t\" != *pods_log* ]]"
  check "EngineReady=True: the engine runs the Intendant's agent" \
    wait_condition_long takecareintendant smoke-intendant EngineReady True 300
  # Its A2A route admits the operator alone (lot B3).
  check "through the Intendant's A2A route, its agent's card answers the operator (200)" \
    a2a_wait_code 200 "$optoken" "${gw}/api/a2a/kagent/${iagent}/.well-known/agent-card.json"
  check "the Intendant's A2A route refuses its own agent's token (403)" \
    a2a_wait_code 403 "$itoken" "${gw}/api/a2a/kagent/${iagent}/.well-known/agent-card.json"
  # The Intendant's Bib (spec 16 §17.1, lot B2): its MCP routes admit its
  # agent and the operator, its model route its agent alone. Checked before
  # any call below presents the operator's token, as the operator itself
  # presents it only once the route's -bib is in force (ADR 0030).
  role_bib_verify intendant smoke-intendant "$iagent" "$itoken" "${iroute}/map" "$optoken"
  check "the operator's own token is refused on the Intendant's model route (403)" \
    bib_wait_code 403 "$optoken" "$ichat"
  AUTH="Authorization: Bearer ${optoken}"
  check "get_rules with the survey's arguments is let through" \
    mcp_allowed kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert","exclude_alerts":true}'
  check "get_rules naming rules that match the pattern is let through" \
    mcp_allowed kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert","exclude_alerts":true,"rule_name":["HighErrorRate"]}'
  check "the argument rule on the Intendant's metrics route is Accepted and Attached" \
    bash -c "for _ in \$(seq 30); do s=\$(kubectl -n ${NS} get agentgatewaypolicy role-intendant-15-smoke-intendant-mcp-10-prometheus-calls -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}' 2>/dev/null); [[ \$s == 'True True' ]] && exit 0; sleep 2; done; exit 1"
  local bad
  for bad in '{"type":"all","exclude_alerts":true}' '{"type":"alert"}' '{"type":"alert","exclude_alerts":true,"prometheus_url":"http://elsewhere"}' '{"type":"alert","exclude_alerts":true,"rule_name":["high-error"]}'; do
    check "get_rules with ${bad} is refused by the gateway's argument rule (403)" \
      mcp_forbidden kagent smoke-a2a "${iroute}/prometheus" get_rules "$bad"
  done
  check "the canary's tool, which no server has, is refused by the argument rule on the metrics route (403)" \
    mcp_forbidden kagent smoke-a2a "${iroute}/prometheus" takecare_canary '{"type":"alert","exclude_alerts":true,"takecare_canary":true}'
  # The table the operator's client check and the rule's CEL test read
  # (internal/mcp/testdata/rules-args.json), against the pinned gateway: a
  # value of the wrong type is an evaluation error, which must refuse.
  local rows row name args want
  rows="$(jq -c '.[]' internal/mcp/testdata/rules-args.json)"
  check "the table of get_rules' arguments holds rows" test -n "$rows"
  while IFS= read -r row; do
    name="$(jq -r .name <<<"$row")" args="$(jq -c .args <<<"$row")" want="$(jq -r .want <<<"$row")"
    if [[ "$want" == true ]]; then
      check "get_rules, ${name}: let through by the argument rule" \
        mcp_allowed kagent smoke-a2a "${iroute}/prometheus" get_rules "$args"
    else
      check "get_rules, ${name}: refused by the argument rule (403)" \
        mcp_forbidden kagent smoke-a2a "${iroute}/prometheus" get_rules "$args"
    fi
  done <<<"$rows"
  # The MCP route matches its exact path (spec 05): no path below it
  # reaches the server, the gateway answers 404 (no route), not the server
  # and not the rule. On the route itself the rule holds on methods other
  # than POST. {"type":"alert"} is a call the rule forbids (it requires
  # exclude_alerts true), valid for the tool's own schema: a refusal on the
  # route is the gateway's rule, not the server's.
  local sfx
  for sfx in /client-registration /register /sse /message /.well-known/oauth-protected-resource /.well-known/oauth-authorization-server /x7q2 //; do
    check "get_rules with {\"type\":\"alert\"} through ${sfx} below the route gets the gateway's 404 (no route)" \
      mcp_not_found kagent smoke-a2a "${iroute}/prometheus${sfx}" get_rules '{"type":"alert"}'
  done
  local m
  for m in PUT PATCH; do
    check "get_rules with {\"type\":\"alert\"} sent with ${m} on the route is refused by the argument rule (403)" \
      mcp_forbidden_with "$m" kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert"}'
    check "get_rules with {\"type\":\"alert\"} sent with ${m} on /client-registration below the route gets the gateway's 404 (no route)" \
      mcp_not_found_with "$m" kagent smoke-a2a "${iroute}/prometheus/client-registration" get_rules '{"type":"alert"}'
  done
  # The listener (spec 01): a route from another namespace does not attach
  # to our Gateway. The namespace is created and deleted around the check,
  # and in the EXIT trap.
  kubectl create namespace smoke-foreign >/dev/null
  kubectl -n smoke-foreign apply -f - >/dev/null <<EOF
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: smoke-foreign, namespace: smoke-foreign }
spec:
  parentRefs: [{ name: agentgateway-proxy, namespace: ${NS}, sectionName: http }]
  rules:
    - matches: [{ path: { type: PathPrefix, value: /smoke-foreign } }]
      backendRefs: [{ name: takecare-addon-kubernetes, namespace: ${NS}, port: 8080 }]
EOF
  check "a route from another namespace is refused by the listener (NotAllowedByListeners) and its path is 404" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n smoke-foreign get httproute smoke-foreign -o jsonpath='{.status.parents[0].conditions[?(@.type==\"Accepted\")].status} {.status.parents[0].conditions[?(@.type==\"Accepted\")].reason}') == 'False NotAllowedByListeners' ]] && break; sleep 2; done; [[ \$(kubectl -n smoke-foreign get httproute smoke-foreign -o jsonpath='{.status.parents[0].conditions[?(@.type==\"Accepted\")].reason}') == NotAllowedByListeners && \$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' ${gw}/smoke-foreign) == 404 ]]"
  # Wait until it is gone: the upgrade pass creates it again, and a
  # namespace still Terminating would fail that create.
  kubectl delete namespace smoke-foreign --wait=true --timeout=60s >/dev/null
  check "the argument rule lets a session's stream (GET) and close (DELETE) through" \
    mcp_stream_and_close kagent smoke-a2a "${iroute}/prometheus"
  check "get_alerts, off the Intendant's allow-list, is refused on its metrics route" \
    mcp_refused kagent smoke-a2a "${iroute}/prometheus" get_alerts '{}'
  check "map_at through the Intendant's map route is let through" \
    mcp_allowed kagent smoke-a2a "${iroute}/map" map_at '{}'
  check "pods_log, a content tool, is refused on the Intendant's cluster route" \
    mcp_refused kagent smoke-a2a "${iroute}/kubernetes" pods_log '{}'
  # A foreign JWT policy on the Intendant's model route (AC 8): a token of
  # another issuer carrying the agent's subject never passes, since the
  # Bib's Require holds the issuer too, and the next survey lists the
  # policy as ForeignJWT. The model route: the survey's own calls go to the
  # MCP routes, which keep the cluster's issuer.
  log "a foreign JWT policy on the Intendant's model route (spec 16 §17.1, AC 8)"
  local fdir fsub="system:serviceaccount:kagent:${iagent}" fiss=https://smoke-foreign-issuer.invalid
  fdir="$(mktemp -d)"
  go build -o "${fdir}/guide" ./test/bench/guide
  # The issuer writes its files into an existing directory.
  mkdir -p "${fdir}/issuer"
  "${fdir}/guide" issuer -dir "${fdir}/issuer" >/dev/null
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: smoke-foreign-jwt, namespace: ${NS} }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: HTTPRoute, name: role-intendant-15-smoke-intendant-model-7-default }]
  traffic:
    jwtAuthentication:
      mode: Strict
      providers:
        - issuer: ${fiss}
          audiences: [takecare-gateway]
          jwks: { inline: '$(jq -c . "${fdir}/issuer/jwks.json")' }
EOF
  local ftoken
  ftoken="$("${fdir}/guide" token -key "${fdir}/issuer/issuer.key" -issuer "$fiss" -subject "$fsub" -audience takecare-gateway)"
  rm -rf "$fdir"
  check "a foreign issuer's token carrying the Intendant agent's subject is refused on its model route" \
    bib_refused "$ftoken" "$ichat"
  local fsurvey
  fsurvey="$(survey_alerting smoke-bib-foreign)"
  log "the survey beside the foreign JWT policy: ${fsurvey}"
  check "the survey beside the foreign JWT policy lists it as ForeignJWT" \
    survey_drift smoke-bib-foreign ForeignJWT AgentgatewayPolicy/smoke-foreign-jwt
  check "the same survey reports the Intendant agent's Bib as Missing" \
    test "$(kubectl -n "$NS" get takecaresurvey smoke-bib-foreign -o jsonpath="{.status.inventory.items[?(@.name==\"${iagent}\")].bib}")" = Missing
  kubectl -n "$NS" delete agentgatewaypolicy smoke-foreign-jwt --ignore-not-found >/dev/null
  log "the Intendant's agent pod: $(kubectl -n kagent top pod --no-headers 2>/dev/null | awk -v a="$iagent" 'index($1, a) == 1 {print $1" "$2" "$3}' | head -1)"
  # The Coach's metrics route (spec 19 §11): the collector's alone, under
  # the argument rule of the Coach's scope, closed until a review proves
  # the rule. The gateway checks the rule before the tool list, so on the
  # closed route a call the rule lets through is refused by the list, and
  # any other by the rule's 403. The scope is the table's, whose namespaces
  # need not exist: a connector that answers nobody declares them, since the
  # rule holds those a cluster connector declares. Both are deleted before
  # the next section.
  log "the Coach's metrics route (spec 19 §11)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata: { name: smoke-places, namespace: ${NS} }
spec:
  types: [cluster]
  kubernetes: { namespaces: [shop, payments] }
  mcp: { url: http://smoke-places.${NS}.svc:8080/mcp }
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareCoach
metadata: { name: smoke-coach, namespace: ${NS} }
spec:
  scope: { namespaces: [shop, payments] }
  connectors: { cluster: [kubernetes, smoke-places], metrics: prometheus }
EOF
  local cagent=takecare-coach-smoke-coach ctoken croute="${gw}/mcp/${NS}/coach.smoke-coach/prometheus"
  # Its cluster route admits its agent and the operator, whose collector
  # reads the objects there.
  ctoken="$(role_token "$cagent")"
  role_bib_verify coach smoke-coach "$cagent" "$ctoken" "${gw}/mcp/${NS}/coach.smoke-coach/kubernetes" "$optoken"
  check "the argument rule on the Coach's metrics route is Accepted and Attached" \
    bash -c "for _ in \$(seq 30); do s=\$(kubectl -n ${NS} get agentgatewaypolicy role-coach-11-smoke-coach-mcp-10-prometheus-calls -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}' 2>/dev/null); [[ \$s == 'True True' ]] && exit 0; sleep 2; done; exit 1"
  check "ConnectorsReady says that the Coach's metrics route is not proven yet" \
    bash -c "for _ in \$(seq 30); do m=\$(kubectl -n ${NS} get takecarecoach smoke-coach -o jsonpath='{.status.conditions[?(@.type==\"ConnectorsReady\")].message}'); [[ \$m == *'metrics connector prometheus is not queried: '*'is not proven yet'* ]] && exit 0; sleep 2; done; exit 1"
  check "the Coach's agent is given its cluster connector and no metrics tool" \
    bash -c "t=\$(kubectl -n kagent get agent ${cagent} -o jsonpath='{range .spec.declarative.tools[*]}{.mcpServer.name}={.mcpServer.toolNames}{\"\\n\"}{end}') && [[ \$t == *resources_list* && \$t != *prometheus* && \$t != *execute_query* ]]"
  check "the operator's own token is let through the Coach's metrics route (200)" \
    bib_wait_code 200 "$optoken" "$croute"
  check "the Coach's own agent is refused on it (403)" \
    bib_wait_code 403 "$ctoken" "$croute"
  AUTH="Authorization: Bearer ${optoken}"
  check "every case of internal/mcp/testdata/query-args.json gets the rule's answer on the closed route" \
    mcp_table_as internal/mcp/testdata/query-args.json kagent smoke-a2a "$croute" execute_query
  check "get_rules, another tool, is refused by the Coach's rule (403)" \
    mcp_forbidden kagent smoke-a2a "$croute" get_rules '{"type":"alert","exclude_alerts":true}'
  check "the Coach's rule lets a session's stream (GET) and close (DELETE) through" \
    mcp_stream_and_close kagent smoke-a2a "$croute"
  kubectl -n "$NS" delete takecarecoach smoke-coach --wait=true --timeout=60s >/dev/null
  kubectl -n "$NS" delete takecareconnector smoke-places --wait=true --timeout=60s >/dev/null
  check "deleting the Coach removed its routes, its policies and its agent" \
    bash -c "for _ in \$(seq 30); do o=\$(kubectl -n ${NS} get httproutes,agentgatewaypolicies -l takecare.agaetis.fr/role-instance=coach.smoke-coach -o name) && a=\$(kubectl -n kagent get agents -o name) && [[ -z \$o && -n \$a && \$a != *${cagent}* ]] && exit 0; sleep 2; done; exit 1"
  # Two roles of different kinds and one name (spec 05): an MCP path holds
  # the role's kind, so a Doc named like the Intendant, on the same metrics
  # connector, has a route of its own, and each sees only its own
  # allow-list and rule. Its scope (ack-system) is outside the smoke Doc's.
  log "a Doc named like the Intendant: one MCP route each (spec 05)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDoc
metadata: { name: smoke-intendant, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [ack-system] }
  connectors: { cluster: [kubernetes], metrics: [prometheus], report: report }
  report: { practitioner: on-call }
EOF
  local twin=role-doc-15-smoke-intendant-mcp-10-prometheus twinagent=takecare-doc-smoke-intendant
  local twinroute="${gw}/mcp/${NS}/doc.smoke-intendant/prometheus"
  check "the Doc's and the Intendant's metrics routes match their own exact paths" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get httproute ${twin} -o jsonpath='{.spec.rules[0].matches[0].path.value}' 2>/dev/null) == /mcp/${NS}/doc.smoke-intendant/prometheus ]] && break; sleep 2; done; [[ \$(kubectl -n ${NS} get httproute ${twin} -o jsonpath='{.spec.rules[0].matches[0].path.value}') == /mcp/${NS}/doc.smoke-intendant/prometheus && \$(kubectl -n ${NS} get httproute role-intendant-15-smoke-intendant-mcp-10-prometheus -o jsonpath='{.spec.rules[0].matches[0].path.value}') == /mcp/${NS}/intendant.smoke-intendant/prometheus ]]"
  check "the allow-list on the Doc's metrics route is Accepted and Attached" \
    bash -c "for _ in \$(seq 30); do s=\$(kubectl -n ${NS} get agentgatewaypolicy ${twin} -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}' 2>/dev/null); [[ \$s == 'True True' ]] && exit 0; sleep 2; done; exit 1"
  # The twin is a Doc: its route takes its own agent's Bib once its agent
  # is Ready, so the call presents that agent's token (kagent creates the
  # account with the agent).
  local twintoken="" _
  for _ in $(seq 30); do
    twintoken="$(kubectl -n kagent create token "$twinagent" --audience takecare-gateway --duration=1h 2>/dev/null)" && break
    sleep 2
  done
  AUTH="Authorization: Bearer ${twintoken}"
  check "execute_query through the Doc's metrics route is let through" \
    mcp_allowed kagent smoke-a2a "$twinroute" execute_query '{"query":"up"}'
  AUTH="Authorization: Bearer ${optoken}"
  check "execute_query, off the Intendant's allow-list, is still refused on its metrics route" \
    mcp_unknown_tool kagent smoke-a2a "${iroute}/prometheus" execute_query '{"query":"up"}'
  check "the Intendant's argument rule still refuses get_rules with {\"type\":\"alert\"} (403)" \
    mcp_forbidden kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert"}'
  check "the Doc's metrics route has no argument rule" \
    bash -c "p=\$(kubectl -n ${NS} get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=doc.smoke-intendant -o name) && grep -qx 'agentgatewaypolicy[.a-z]*/${twin}' <<<\"\$p\" && ! grep -qx 'agentgatewaypolicy[.a-z]*/${twin}-calls' <<<\"\$p\""
  check "the path without the role's kind has no route (404)" \
    mcp_not_found kagent smoke-a2a "${gw}/mcp/${NS}/smoke-intendant/prometheus" execute_query '{"query":"up"}'
  check "each RemoteMCPServer's URL ends with its own role's path" \
    bash -c "for _ in \$(seq 30); do agent_server ${twinagent} prometheus >/dev/null 2>&1 && break; sleep 2; done; [[ \$(kubectl -n kagent get remotemcpserver \"\$(agent_server ${twinagent} prometheus)\" -o jsonpath='{.spec.url}') == */mcp/${NS}/doc.smoke-intendant/prometheus && \$(kubectl -n kagent get remotemcpserver \"\$(agent_server ${iagent} map)\" -o jsonpath='{.spec.url}') == */mcp/${NS}/intendant.smoke-intendant/map && \$(kubectl -n kagent get remotemcpserver \"\$(agent_server takecare-doc-smoke-doc kubernetes)\" -o jsonpath='{.spec.url}') == */mcp/${NS}/doc.smoke-doc/kubernetes ]]"
  kubectl -n "$NS" delete takecaredoc smoke-intendant --wait=true --timeout=60s >/dev/null
  check "deleting the Doc named like the Intendant removed its routes and left the Intendant's" \
    retry_twin_doc_gone doc.smoke-intendant "$twinagent" "$iagent"
  # The call rule's canary (spec 10 §8): a Gateway-level traffic policy
  # with strategy.inheritance Override drops the route's argument rule
  # while its status stays Accepted and Attached (agentgateway 1.6,
  # about/policies/target-merge). The survey's canary sees it, the survey
  # does not read the rules, and ConnectorsReady says so; removed, the next
  # survey's canary is refused again. The window is short: the policy also
  # lifts the per-route rules below it.
  log "the call rule's canary (spec 10 §8): a Gateway-level Override drops the argument rule"
  local canary='{"type":"alert","exclude_alerts":true,"takecare_canary":true}'
  local let_through="the gateway let through a call its argument rule on the metrics route refuses"
  local closed="the gateway's argument rule on the metrics route is not enforced; the route's tool list refused the canary"
  local proven="the gateway's argument rule on the metrics route is proven: the rules are read from the next survey"
  local calls=role-intendant-15-smoke-intendant-mcp-10-prometheus-calls
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: smoke-override, namespace: ${NS} }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: agentgateway-proxy }]
  strategy: { inheritance: Override }
  traffic: { authorization: { action: Require, policy: { matchExpressions: ["true"] } } }
EOF
  local seen_open=false
  if retry_allowed kagent smoke-a2a "${iroute}/prometheus" get_rules "$canary"; then seen_open=true; fi
  check "under a Gateway-level Override, the forged canary is let through" \
    test "$seen_open" = true
  # Read once the canary was seen let through: the Override has reached the
  # proxy, and the argument rule's status is what it says meanwhile.
  check "under the Override, the argument rule still reports Accepted and Attached" \
    bash -c "[[ ${seen_open} == true && \$(kubectl -n ${NS} get agentgatewaypolicy ${calls} -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}') == 'True True' ]]"
  local open_layer
  open_layer="$(survey_alerting smoke-canary-open)"
  log "the survey under the Override: ${open_layer}"
  check "the survey under the Override does not read the rules: its alerting layer says the canary was let through" \
    test "$open_layer" = "Completed ${let_through}"
  # Any survey under the Override sees it: one the Intendant starts itself
  # may complete after smoke-canary-open and be the one named, with the
  # let-through or the closed line; both name the rule (and the phrases'
  # apostrophes stay out of the bash -c script).
  check "ConnectorsReady names a survey whose canary was not refused" \
    bash -c "for _ in \$(seq 30); do m=\$(kubectl -n ${NS} get takecareintendant smoke-intendant -o jsonpath='{.status.conditions[?(@.type==\"ConnectorsReady\")].message}'); [[ \$m == *'survey smoke-'*'argument rule on the metrics route'* ]] && exit 0; sleep 2; done; exit 1"
  # The route closed (spec 10 §8): its tool list no longer admits get_rules,
  # which a Gateway-level Override cannot drop; the forged call with the
  # survey's own arguments is refused by name (400, -32602), and a survey
  # under the Override sees its canary refused by the tool list.
  check "the route closed: a forged get_rules with the survey's arguments is refused by the tool list (unknown resource)" \
    mcp_unknown_tool kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert","exclude_alerts":true}'
  check "the Intendant has a MetricsRouteClosed Warning event" \
    bash -c "kubectl -n ${NS} get events --field-selector reason=MetricsRouteClosed,type=Warning,involvedObject.name=smoke-intendant -o name | grep -q ."
  local shut_layer
  shut_layer="$(survey_alerting smoke-canary-shut)"
  log "the survey on the closed route under the Override: ${shut_layer}"
  check "on the closed route under the Override, the survey's canary is refused by the tool list" \
    test "$shut_layer" = "Completed ${closed}"
  # The Override also lifts the Bib's Require on every route below the
  # Gateway (ADR 0030, decision 6): the survey says so.
  check "the survey under the Override lists it as OverrideLock in its inventory" \
    survey_drift smoke-canary-shut OverrideLock AgentgatewayPolicy/smoke-override
  kubectl -n "$NS" delete agentgatewaypolicy smoke-override --ignore-not-found >/dev/null
  check "the Override removed, the forged canary is refused again (403)" \
    retry_forbidden kagent smoke-a2a "${iroute}/prometheus" get_rules "$canary"
  # Recovery takes two surveys: the first proves the rule on the closed
  # route and does not read, the route reopens, the second reads.
  local proof_layer read_layer
  proof_layer="$(survey_alerting smoke-canary-proof)"
  log "the survey after the Override: ${proof_layer}"
  check "the next survey's canary is refused by the rule on the closed route: it proves the rule and does not read" \
    test "$proof_layer" = "Completed ${proven}"
  check "proven, the route reopens: the forged get_rules with the survey's arguments is let through again" \
    retry_allowed kagent smoke-a2a "${iroute}/prometheus" get_rules '{"type":"alert","exclude_alerts":true}'
  read_layer="$(survey_alerting smoke-canary-read)"
  log "the survey after the proof: ${read_layer}"
  check "the survey after the proof reads the rules, and ConnectorsReady no longer names a canary" \
    bash -c "[[ '${read_layer}' == Completed* && '${read_layer}' != *'argument rule'* ]] && for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get takecareintendant smoke-intendant -o jsonpath='{.status.conditions[?(@.type==\"ConnectorsReady\")].message}') != *'argument rule on the metrics route'* ]] && exit 0; sleep 2; done; exit 1"
  check "the survey after the proof reports the Intendant agent's Bib in force, with its subject" \
    test "$(kubectl -n "$NS" get takecaresurvey smoke-canary-read -o jsonpath="{.status.inventory.items[?(@.name==\"${iagent}\")].bib} {.status.inventory.items[?(@.name==\"${iagent}\")].subject}")" = "InForce system:serviceaccount:kagent:${iagent}"
  check "a survey made by hand is owned by its Intendant once admitted" \
    test "$(kubectl -n "$NS" get takecaresurvey smoke-canary-read -o jsonpath='{.metadata.ownerReferences[?(@.controller==true)].name}')" = smoke-intendant
  kubectl -n "$NS" delete takecareintendant smoke-intendant --timeout=60s >/dev/null
  check "deleting the Intendant removed its surveys, the ones made by hand included" \
    bash -c "for _ in \$(seq 30); do [[ -z \$(kubectl -n ${NS} get takecaresurveys -o jsonpath='{range .items[?(@.spec.intendantRef.name==\"smoke-intendant\")]}{.metadata.name}{\" \"}{end}') ]] && exit 0; sleep 2; done; exit 1"
  check "deleting the Intendant removed its agent and model configuration in kagent, and its routes" \
    bash -c "[[ -z \$(kubectl -n kagent get agents,modelconfigs,remotemcpservers -l takecare.agaetis.fr/owner=smoke-intendant -o name) && -z \$(kubectl -n ${NS} get httproutes,agentgatewaypolicies -l takecare.agaetis.fr/role-instance=intendant.smoke-intendant -o name) ]]"
  # The Kiné's routes (spec 11 §9): its history route lets the lists and
  # the content tool it lists through, and refuses the rest at the gateway;
  # the Ranger's deny and per-model cap reach its model route (spec 09 §4).
  # Its agent runs in kagent: the Kiné reaches Ready (spec 11 §6).
  log "the Kiné's routes (spec 11 §9)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareKine
metadata: { name: smoke-kine, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [demo-apps] }
  contentTools: [investigation_get]
  connectors: { history: [history], report: report }
EOF
  check "the Kiné reaches ConnectorsReady=True with its history connector" \
    wait_condition_long takecarekine smoke-kine ConnectorsReady True 120
  check "the Kiné reaches Ready=True, its agent running in kagent" \
    wait_condition_long takecarekine smoke-kine Ready True 300
  check "every ModelConfig the operator renders, the Doc's and the Kiné's here, closes its model connection after each answer" \
    bash -c "kubectl -n kagent get modelconfigs -l takecare.agaetis.fr/owner -o json | jq -e '[.items[].metadata.name] as \$n | (\$n | index(\"takecare-doc-smoke-doc\") != null and index(\"takecare-kine-smoke-kine\") != null) and all(.items[]; .spec.defaultHeaders == {\"Connection\": \"close\"})' >/dev/null"
  check "the allow-list on the Kiné's history route is Accepted and Attached" \
    bash -c "for _ in \$(seq 30); do s=\$(kubectl -n ${NS} get agentgatewaypolicy role-kine-10-smoke-kine-mcp-7-history -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}' 2>/dev/null); [[ \$s == 'True True' ]] && exit 0; sleep 2; done; exit 1"
  local kcap=ranger-cap-role-kine-10-smoke-kine-model-7-default
  check "the gateway accepted ${kcap}, the per-model cap on the Kiné's model route" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get agentgatewaypolicy ${kcap} -o jsonpath='{.status.ancestors[0].conditions[?(@.type==\"Accepted\")].status}' 2>/dev/null) == True ]] && exit 0; sleep 2; done; exit 1"
  # Absence read from a listing that succeeded and holds the allow-list:
  # a failed kubectl call must not pass for an absent rule.
  check "the Kiné's history route has no argument rule" \
    bash -c "p=\$(kubectl -n ${NS} get agentgatewaypolicies -l takecare.agaetis.fr/role-instance=kine.smoke-kine -o name) && grep -qx 'agentgatewaypolicy[.a-z]*/role-kine-10-smoke-kine-mcp-7-history' <<<\"\$p\" && ! grep -qx 'agentgatewaypolicy[.a-z]*/role-kine-10-smoke-kine-mcp-7-history-calls' <<<\"\$p\""
  local kroute="${gw}/mcp/${NS}/kine.smoke-kine/history" kagent=takecare-kine-smoke-kine ktoken
  # The Kiné's routes admit its agent alone (lot B2): every call below
  # presents its token.
  ktoken="$(role_token "$kagent")"
  AUTH="Authorization: Bearer ${ktoken}"
  role_bib_verify kine smoke-kine "$kagent" "$ktoken" "$kroute"
  check "the operator's own token is refused on the Kiné's MCP route (403)" \
    bib_wait_code 403 "$optoken" "$kroute"
  check "investigations_list through the Kiné's history route is let through" \
    mcp_allowed kagent smoke-a2a "$kroute" investigations_list '{}'
  check "investigation_get, a content tool the Kiné lists, is let through" \
    mcp_allowed kagent smoke-a2a "$kroute" investigation_get '{"name":"smoke-none"}'
  check "review_get, a content tool the Kiné does not list, is refused by the gateway" \
    mcp_unknown_tool kagent smoke-a2a "$kroute" review_get '{"name":"smoke-none"}'
  check "a tool off the Kiné's allow-list is refused by the gateway" \
    mcp_unknown_tool kagent smoke-a2a "$kroute" smoke_invented '{}'
  # The deny: the Kiné's kind may call another model only. The Kiné's
  # model route has had no call yet: the first ones meet the deny, not the
  # cap.
  local kchat="${gw}/roles/${NS}/kine.smoke-kine/models/default/v1/chat/completions" kdeny=ranger-deny-role-kine-10-smoke-kine-model-7-default kcode kcodes=()
  RANGER_MODELS_SAVED="$(kubectl get takecareranger main -o jsonpath='{.spec.models}')"
  RANGER_MODELS_TOUCHED=1
  kubectl patch takecareranger main --type=merge -p '{"spec":{"models":[{"kind":"TakeCareKine","allowed":["smoke-other"]}]}}' >/dev/null
  check "the gateway accepted ${kdeny}, the Ranger's deny on the Kiné's model route" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get agentgatewaypolicy ${kdeny} -o jsonpath='{.status.ancestors[0].conditions[?(@.type==\"Accepted\")].status}' 2>/dev/null) == True ]] && exit 0; sleep 2; done; exit 1"
  for _ in 1 2 3; do
    kcode="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$AUTH" \
      -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$kchat")"
    kcodes+=("$kcode")
    [[ "$kcode" == 403 ]] && break
    sleep 3
  done
  log "calls on the Kiné's denied model route: ${kcodes[*]}"
  check "a call on the Kiné's denied model route is refused (403)" \
    test "$kcode" = 403
  kcode="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$(bib_auth)" \
    -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "${gw}/roles/${NS}/doc.smoke-doc/models/default/v1/chat/completions")" || true
  # A real gateway answer, not a failed call (empty or 000), and not the deny.
  check "the Doc's model route is not denied by the Kiné's entry (${kcode:-none})" \
    bash -c "[[ '${kcode}' =~ ^[1-5][0-9][0-9]\$ && '${kcode}' != 403 ]]"
  ranger_models_restore
  check "the Ranger's models are restored, and the Kiné's deny removed" \
    bash -c "[[ \$(kubectl get takecareranger main -o jsonpath='{.spec.models}') == '${RANGER_MODELS_SAVED}' ]] && for _ in \$(seq 30); do kubectl -n ${NS} get agentgatewaypolicy ${kdeny} >/dev/null 2>&1 || exit 0; sleep 2; done; exit 1"
  local klimited=() klast
  for _ in 1 2 3 4 5; do
    klast="$(kubectl -n kagent exec smoke-a2a -- curl -s -o /dev/null -m 10 -w '%{http_code}' -H 'Content-Type: application/json' -H "$AUTH" \
      -d '{"model":"default","messages":[{"role":"user","content":"ping"}]}' "$kchat")"
    klimited+=("$klast")
    [[ "$klast" == 429 ]] && break
  done
  log "quick calls on the Kiné's model route: ${klimited[*]}"
  check "the per-model cap answers a run of quick calls on the Kiné's model route with 429" \
    test "$klast" = 429
  kubectl -n "$NS" delete takecarekine smoke-kine --timeout=60s >/dev/null
  check "deleting the Kiné removed its agent, model configuration, tool servers and instructions in kagent, and its routes, policies and backend" \
    bash -c "[[ -z \$(kubectl -n kagent get agents,modelconfigs,remotemcpservers,configmaps -l takecare.agaetis.fr/owner=smoke-kine -o name) && -z \$(kubectl -n ${NS} get httproutes,agentgatewaypolicies,agentgatewaybackends -l takecare.agaetis.fr/role-instance=kine.smoke-kine -o name) ]]"
  # The Mécano's routes (spec 12 §6.4, §12) on the pinned gateway: its
  # propose route opens once the gateway enforces the argument rule, and
  # the rule refuses with a 403 an unlisted repository, a branch outside
  # takecare/mecano/, a key outside the five, the operator's canary and any
  # other tool; a listed repository on a good branch reaches the propose
  # server, which answers ProtectionUnknown. Its cluster route lets the
  # collector's lists through and refuses the rest at the route or the
  # server. Its code route reads the demo repository from the fake forge,
  # its releases route the fake forge's releases, each refusing the tools
  # it does not allow. Its scope is ack-system: the demo Mécano holds
  # demo-apps (ScopeOverlap).
  log "the Mécano's routes (spec 12 §6.4)"
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareMecano
metadata: { name: smoke-mecano, namespace: ${NS} }
spec:
  level: Practitioner
  scope: { namespaces: [ack-system] }
  schedule: none
  connectors: { cluster: [kubernetes], code: [code], propose: [code-propose], releases: [releases], report: report }
  maintenance: { repositories: [{ connector: code-propose, repository: smoke/listed }] }
EOF
  check "the code-propose connector is Ready, propose_change classed propose" \
    bash -c "for _ in \$(seq 60); do [[ \$(kubectl -n ${NS} get takecareconnector code-propose -o jsonpath='{.status.conditions[?(@.type==\"Ready\")].status} {.status.tools[?(@.name==\"propose_change\")].class}') == 'True propose' ]] && exit 0; sleep 2; done; exit 1"
  local mcalls=role-mecano-12-smoke-mecano-mcp-12-code-propose-calls
  check "the argument rule on the Mécano's propose route is Accepted and Attached" \
    bash -c "for _ in \$(seq 30); do s=\$(kubectl -n ${NS} get agentgatewaypolicy ${mcalls} -o jsonpath='{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status} {.status.ancestors[*].conditions[?(@.type==\"Attached\")].status}' 2>/dev/null); [[ \$s == 'True True' ]] && exit 0; sleep 2; done; exit 1"
  check "the propose route's allow-list admits propose_change once the rule is enforced" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl -n ${NS} get agentgatewaypolicy role-mecano-12-smoke-mecano-mcp-12-code-propose -o jsonpath='{.spec.backend.mcp.authorization.policy.matchExpressions[0]}' 2>/dev/null) == *propose_change* ]] && exit 0; sleep 2; done; exit 1"
  local mroute="${gw}/mcp/${NS}/mecano.smoke-mecano" file='[{"path":"deploy/smoke/app.yaml","content":"smoke"}]'
  local good="{\"repository\":\"smoke/listed\",\"branch\":\"takecare/mecano/smoke-1\",\"title\":\"smoke\",\"body\":\"smoke\",\"files\":${file}}"
  # The Mécano's MCP routes admit its agent and the operator (lot B2): the
  # collector's and the canary's calls below present the operator's token.
  local magent=takecare-mecano-smoke-mecano
  AUTH="Authorization: Bearer ${optoken}"
  role_bib_verify mecano smoke-mecano "$magent" "$(role_token "$magent")" "${mroute}/kubernetes" "$optoken"
  check "propose_change on an unlisted repository is refused by the argument rule (403)" \
    retry_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good/smoke\/listed/smoke\/other}"
  check "propose_change on a branch outside takecare/mecano/ is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good/takecare\/mecano\/smoke-1/main}"
  check "propose_change with a key outside the five is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good%\}},\"draft\":false}"
  # The repository's paths (deploy/**/*.yaml), read by the route itself:
  # the proof that the pinned gateway's route-level rule sees files[].path.
  check "propose_change on Makefile is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good/deploy\/smoke\/app.yaml/Makefile}"
  check "propose_change on a path outside the repository's paths is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good/deploy\/smoke\/app.yaml/apps\/smoke\/app.yaml}"
  check "propose_change with a file key beside path and content is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change "${good/\"content\":\"smoke\"/\"content\":\"smoke\",\"mode\":\"100755\"}"
  # The canary's arguments as internal/mcp/canary.go sends them
  # (proposeCanaryArgs): keep the two in step.
  check "the operator's propose canary is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" propose_change \
    '{"repository":"takecare-canary/unlisted","branch":"takecare/mecano/canary","title":"canary","body":"canary","files":[],"takecare_canary":true}'
  check "another tool on the propose route is refused by the argument rule (403)" \
    mcp_forbidden kagent smoke-a2a "${mroute}/code-propose" smoke_invented '{}'
  check "a listed repository on a good branch reaches the propose server, which answers ProtectionUnknown" \
    mcp_protection_unknown kagent smoke-a2a "${mroute}/code-propose" propose_change "$good"
  check "the collector's list of Deployments through the Mécano's cluster route is let through" \
    mcp_allowed kagent smoke-a2a "${mroute}/kubernetes" resources_list '{"apiVersion":"apps/v1","kind":"Deployment","namespace":"ack-system"}'
  local out
  out="$(mcp_call kagent smoke-a2a "${mroute}/kubernetes" resources_list '{"apiVersion":"v1","kind":"Node"}')"
  # A real read: a node of the cluster is named in the answer, and the
  # server refused nothing (no "resource not allowed", no isError result).
  local node
  node="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')"
  check "the collector's list of Nodes is let through and read (readNodes)" \
    bash -c "[[ -n \$2 ]] && grep -q '\"result\"' <<<\"\$1\" && grep -qF -- \"\$2\" <<<\"\$1\" && ! grep -q -i -e forbidden -e 'resource not allowed' <<<\"\$1\" && ! grep -q '\"isError\": *true' <<<\"\$1\"" _ "$out" "$node"
  out="$(mcp_call kagent smoke-a2a "${mroute}/kubernetes" resources_list '{"apiVersion":"v1","kind":"Secret","namespace":"ack-system"}')"
  check "Secrets through the Mécano's cluster route are refused by the server (resource not allowed)" \
    bash -c "grep -q 'resource not allowed' <<<\"\$1\"" _ "$out"
  check "pods_log, a content tool the Mécano does not list, is refused by the gateway" \
    mcp_unknown_tool kagent smoke-a2a "${mroute}/kubernetes" pods_log '{"namespace":"ack-system","name":"x"}'
  # The code route (spec 12 §5, §12): the index of the demo repository the
  # code server cloned from the fake forge over the smoke's CA.
  out=""
  for _ in $(seq 30); do
    out="$(mcp_call kagent smoke-a2a "${mroute}/code" manifests_index '{"repository":"platform"}')"
    grep -q 'autoscaling/v2beta2' <<<"$out" && break
    sleep 4
  done
  check "manifests_index through the Mécano's code route reads the demo repository from the fake forge" \
    bash -c "grep -q '\"result\"' <<<\"\$1\" && grep -q 'autoscaling/v2beta2' <<<\"\$1\" && grep -q 'apps/billing-api/hpa.yaml' <<<\"\$1\" && ! grep -q '\"isError\": *true' <<<\"\$1\"" _ "$out"
  check "file_get, a content tool the Mécano does not list, is refused by the gateway on its code route" \
    mcp_unknown_tool kagent smoke-a2a "${mroute}/code" file_get '{"repository":"platform","path":"apps/billing-api/hpa.yaml"}'
  # The releases route (spec 12 §7.1): the collector's, never the agent's.
  check "the collector's sources_list through the Mécano's releases route is let through" \
    mcp_allowed kagent smoke-a2a "${mroute}/releases" sources_list '{}'
  out=""
  for _ in $(seq 30); do
    out="$(mcp_call kagent smoke-a2a "${mroute}/releases" versions_list '{"source":"forge","name":"takecare-demo/platform"}')"
    grep -q '0\.6\.0' <<<"$out" && break
    sleep 4
  done
  check "versions_list through the releases route reads the fake forge's releases: 0.6.0 and 0.5.0, the draft skipped" \
    bash -c "grep -q '\"result\"' <<<\"\$1\" && grep -q '0\.6\.0' <<<\"\$1\" && grep -q '0\.5\.0' <<<\"\$1\" && ! grep -q '0\.7\.0' <<<\"\$1\"" _ "$out"
  check "a tool the releases route does not allow is refused by the gateway" \
    mcp_unknown_tool kagent smoke-a2a "${mroute}/releases" smoke_invented '{}'
  # Exact tool names: a substring match takes the cluster's resources_list
  # for sources_list. The cluster's tools must be listed, so an agent
  # missing or with no tools fails.
  check "the Mécano's agent is given no releases tool (spec 12 §7.1, AC 6)" \
    bash -c "kubectl -n kagent get agents.kagent.dev takecare-mecano-smoke-mecano -o json | jq -e '[.spec.declarative.tools[]?.mcpServer.toolNames[]?] | index(\"resources_list\") != null and (map(select(. == \"versions_list\" or . == \"sources_list\" or . == \"cycles_get\")) | length == 0)' >/dev/null"
  AUTH=""
  kubectl -n "$NS" delete takecaremecano smoke-mecano --timeout=60s >/dev/null
  check "deleting the Mécano removed its agent and model configuration in kagent, and its routes and policies" \
    bash -c "[[ -z \$(kubectl -n kagent get agents,modelconfigs,remotemcpservers,configmaps -l takecare.agaetis.fr/owner=smoke-mecano -o name) && -z \$(kubectl -n ${NS} get httproutes,agentgatewaypolicies,agentgatewaybackends -l takecare.agaetis.fr/role-instance=mecano.smoke-mecano -o name) ]]"
  check "the Doc's ten-minute token, past its expiry and the leeway, is refused (401; fails when never minted)" \
    bib_expired_check "${gw}/mcp/${NS}/doc.smoke-doc/kubernetes"
  BIB_EXPIRED=""
  kubectl -n kagent delete pod smoke-a2a --now >/dev/null
  kubectl -n "$NS" delete takecaredoc smoke-doc --timeout=60s >/dev/null
  check "deleting the Doc removed its agent, tool servers and instructions in kagent, and its routes" \
    bash -c "[[ -z \$(kubectl -n kagent get agents,modelconfigs,remotemcpservers,configmaps -l takecare.agaetis.fr/owner=smoke-doc -o name) && -z \$(kubectl -n ${NS} get httproutes,agentgatewaypolicies -l takecare.agaetis.fr/role-instance=doc.smoke-doc -o name) ]]"

  # The agent's image is the largest the smoke pulls: the host's room after it.
  log "host after the Doc's agent: disk $(df -h / | awk 'NR==2 {print $4" free of "$2}'), memory $(free -m 2>/dev/null | awk '/^Mem:/ {print $7" MiB available"}')"
  kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}:{range .status.conditions[?(@.status=="True")]} {.type}{end}{"\n"}{end}' || true

  log "a forbidden right on the add-on is caught, then cleared"
  kubectl -n demo-apps delete rolebinding/smoke-drift role/smoke-drift --ignore-not-found >/dev/null
  kubectl -n demo-apps create role smoke-drift --verb=get --resource=secrets --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n demo-apps create rolebinding smoke-drift --role=smoke-drift --serviceaccount=${NS}:takecare-addon-kubernetes --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # An annotation asks the controller for a discovery now; the spec is the
  # chart's and must stay untouched (server-side apply ownership).
  kubectl -n "$NS" annotate takecareconnector kubernetes takecare.agaetis.fr/discover="$(date +%s)" --overwrite >/dev/null
  check "ReadOnlyGuardViolated is reported" \
    wait_condition takecareconnector kubernetes ReadOnlyGuard False
  kubectl -n demo-apps delete rolebinding/smoke-drift role/smoke-drift >/dev/null
  kubectl -n "$NS" annotate takecareconnector kubernetes takecare.agaetis.fr/discover="$(date +%s)-cleared" --overwrite >/dev/null
  check "the guard clears once the right is removed" \
    wait_condition takecareconnector kubernetes ReadOnlyGuard True

  log "network: the controller is reachable through the gateway only"
  # A temporary route through the gateway to the controller's API, as the
  # operator will render for A2A (ADR 0009): the positive case that tells a
  # working NetworkPolicy from a broken network.
  kubectl apply -f - >/dev/null <<EOF
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayBackend
metadata: { name: smoke-kagent, namespace: ${NS} }
spec:
  static:
    host: kagent-controller.kagent.svc.cluster.local
    port: 8083
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: smoke-kagent, namespace: ${NS} }
spec:
  parentRefs: [{ name: agentgateway-proxy, sectionName: http }]
  rules:
    - matches: [{ path: { type: PathPrefix, value: /api/ } }]
      backendRefs: [{ group: agentgateway.dev, kind: AgentgatewayBackend, name: smoke-kagent }]
EOF
  # The gateway admits the engine namespace (where agents run): the
  # positive case runs from there, and tells a working NetworkPolicy from a
  # broken network.
  kubectl -n kagent delete pod smoke-curl --ignore-not-found >/dev/null
  kubectl -n kagent run smoke-curl --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 300 >/dev/null
  kubectl -n kagent wait pod/smoke-curl --for=condition=Ready --timeout=120s >/dev/null
  local curl=(kubectl -n kagent exec smoke-curl -- curl -s -o /dev/null -m 5 -w '%{http_code}')
  check "through the gateway, the controller answers (route works)" \
    test "$("${curl[@]}" "http://agentgateway-proxy.${NS}.svc/api/agents")" = "200"
  check_not "directly, a pod outside the gateway cannot reach the controller" \
    "${curl[@]}" "http://kagent-controller.kagent.svc.cluster.local:8083/api/agents"
  # The MCP servers admit the gateway and the operator only (spec 05, AC 1
  # and 4): a pod in the engine namespace, where agents run, is refused.
  local ecurl=(kubectl -n kagent exec smoke-curl -- curl -s -o /dev/null -m 5 -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pods_list","arguments":{}}}')
  check_not "from the engine namespace, tools/call on an MCP server directly is refused" \
    "${ecurl[@]}" "http://takecare-addon-kubernetes.${NS}.svc:8080/mcp"
  check_not "from the engine namespace, the prometheus server is unreachable too" \
    "${ecurl[@]}" "http://takecare-addon-prometheus.${NS}.svc:8080/mcp"
  check_not "from the engine namespace, the report server is unreachable (never an agent's)" \
    "${ecurl[@]}" "http://takecare-addon-report-log.${NS}.svc:8080/mcp"
  kubectl -n kagent delete pod smoke-curl --now >/dev/null
  # The gateway admits the operator and the engine namespace; the release
  # namespace itself and a third namespace are refused, and the demo
  # Prometheus still scrapes it.
  kubectl -n "$NS" delete pod smoke-curl --ignore-not-found >/dev/null
  kubectl -n "$NS" run smoke-curl --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 300 >/dev/null
  kubectl -n "$NS" wait pod/smoke-curl --for=condition=Ready --timeout=120s >/dev/null
  check_not "from a pod of the release namespace that is not the operator, the gateway is unreachable" \
    kubectl -n "$NS" exec smoke-curl -- curl -s -o /dev/null -m 5 "http://agentgateway-proxy.${NS}.svc/api/agents"
  kubectl -n "$NS" delete pod smoke-curl --now >/dev/null
  kubectl create namespace smoke-third --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n smoke-third run smoke-curl --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 300 >/dev/null
  kubectl -n smoke-third wait pod/smoke-curl --for=condition=Ready --timeout=120s >/dev/null
  check_not "from a third namespace, the gateway is unreachable" \
    kubectl -n smoke-third exec smoke-curl -- curl -s -o /dev/null -m 5 "http://agentgateway-proxy.${NS}.svc/api/agents"
  kubectl delete namespace smoke-third --wait=false >/dev/null
  check "the demo platform keeps no gateway-metrics-not-scraped gap (Prometheus admitted to the metrics port)" \
    bash -c "sleep 45; g=\$(kubectl get takecareplatform main -o jsonpath='{.status.productionGaps[*].id}'); [[ \"\$g\" != *gateway-metrics-not-scraped* ]]"
  kubectl -n "$NS" delete httproute/smoke-kagent agentgatewaybackend/smoke-kagent >/dev/null
  check "the operator's log has no forbidden line (its rights cover what it does)" operator_not_forbidden
  # The operator's Roles hold only verbs a call uses: a few removed ones are
  # refused, and two it needs are granted, so that an empty Role fails too.
  local op="system:serviceaccount:${NS}:takecare-operator"
  check_not "the operator cannot patch a TakeCareIntendant (it updates it, for the finalizer)" \
    kubectl auth can-i patch takecareintendants.takecare.agaetis.fr -n "$NS" --as="$op"
  check_not "the operator cannot update an Intendant's status (it patches it)" \
    kubectl auth can-i update takecareintendants.takecare.agaetis.fr --subresource=status -n "$NS" --as="$op"
  check_not "the operator cannot update a gateway backend (server-side apply only)" \
    kubectl auth can-i update agentgatewaybackends.agentgateway.dev -n "$NS" --as="$op"
  check_not "the operator cannot read ConfigMaps in the engine namespace (it writes and deletes its own)" \
    kubectl auth can-i get configmaps -n kagent --as="$op"
  check "the operator can create the surveys' proposal ConfigMaps" \
    kubectl auth can-i create configmaps -n "$NS" --as="$op"
  check "the operator can patch a survey's status" \
    kubectl auth can-i patch takecaresurveys.takecare.agaetis.fr --subresource=status -n "$NS" --as="$op"
  check "the operator can patch a survey (it sets a hand-made survey's owner)" \
    kubectl auth can-i patch takecaresurveys.takecare.agaetis.fr -n "$NS" --as="$op"
  # The owners' finalizers, which the OwnerReferencesPermissionEnforcement
  # admission plugin (OpenShift) asks for an owner reference that blocks
  # the owner's deletion: granted for the platform's and the Ranger's name
  # main and in the release namespace only. A refusal is the answer "no",
  # never an error.
  check "the operator can update the platform main's finalizers" \
    kubectl auth can-i update takecareplatforms.takecare.agaetis.fr/main --subresource=finalizers --as="$op"
  check "the operator can update the Ranger main's finalizers" \
    kubectl auth can-i update takecarerangers.takecare.agaetis.fr/main --subresource=finalizers --as="$op"
  check "the operator can update a connector's finalizers in ${NS}" \
    kubectl auth can-i update takecareconnectors.takecare.agaetis.fr --subresource=finalizers -n "$NS" --as="$op"
  check "the operator can update a survey's finalizers in ${NS}" \
    kubectl auth can-i update takecaresurveys.takecare.agaetis.fr --subresource=finalizers -n "$NS" --as="$op"
  check "the operator cannot update the finalizers of a platform named other" \
    test "$(kubectl auth can-i update takecareplatforms.takecare.agaetis.fr/other --subresource=finalizers --as="$op")" = no
  check "the operator cannot update a connector's finalizers in default" \
    test "$(kubectl auth can-i update takecareconnectors.takecare.agaetis.fr --subresource=finalizers -n default --as="$op")" = no
  check "the operator cannot update the platform main itself" \
    test "$(kubectl auth can-i update takecareplatforms.takecare.agaetis.fr/main --as="$op")" = no
  # The Pisteur lists the engine's SandboxAgents at each sweep, without a
  # watch, and nowhere else (spec 17 §8).
  check "the operator can list kagent SandboxAgents in kagent" \
    kubectl auth can-i list sandboxagents.kagent.dev -n kagent --as="$op"
  check "the operator cannot watch kagent SandboxAgents in kagent" \
    test "$(kubectl auth can-i watch sandboxagents.kagent.dev -n kagent --as="$op")" = no
  check "the operator cannot list kagent SandboxAgents in demo-apps" \
    test "$(kubectl auth can-i list sandboxagents.kagent.dev -n demo-apps --as="$op")" = no
  check "without the opt-in, the kubernetes add-on cannot list kagent SandboxAgents in demo-apps" \
    test "$(kubectl auth can-i list sandboxagents.kagent.dev -n demo-apps --as="system:serviceaccount:${NS}:takecare-addon-kubernetes")" = no
  # The Pisteur's K8S, MCP and supply-chain checks read the add-ons' pods
  # and the Roles and RoleBindings of TakeCare's two namespaces, nothing
  # cluster-wide (spec 17 §8).
  check "the operator can watch pods in ${NS}" \
    kubectl auth can-i watch pods -n "$NS" --as="$op"
  check "the operator can list Roles in ${NS}" \
    kubectl auth can-i list roles.rbac.authorization.k8s.io -n "$NS" --as="$op"
  check "the operator can watch RoleBindings in kagent" \
    kubectl auth can-i watch rolebindings.rbac.authorization.k8s.io -n kagent --as="$op"
  check "the operator cannot list RoleBindings in demo-apps" \
    test "$(kubectl auth can-i list rolebindings.rbac.authorization.k8s.io -n demo-apps --as="$op")" = no
  check "the operator cannot list ClusterRoleBindings" \
    test "$(kubectl auth can-i list clusterrolebindings.rbac.authorization.k8s.io --as="$op")" = no
  # The operator restarts the kubernetes add-on alone, by name; it reads
  # Secrets by name and cannot enumerate them (spec 02 §3). The gateway
  # controller writes what it deploys in ${NS} only (ADR 0038).
  local gw="system:serviceaccount:${NS}:takecare-agentgateway"
  check "the operator can patch the kubernetes add-on's Deployment" \
    kubectl auth can-i patch deployments.apps/takecare-addon-kubernetes -n "$NS" --as="$op"
  check "the operator can list Deployments in ${NS}" \
    kubectl auth can-i list deployments.apps -n "$NS" --as="$op"
  # The agents' rollouts (spec 16 §17.1): get by name, nothing more.
  check "the operator can get a Deployment in kagent" \
    kubectl auth can-i get deployments.apps -n kagent --as="$op"
  check "the operator cannot list Deployments in kagent" \
    test "$(kubectl auth can-i list deployments.apps -n kagent --as="$op")" = no
  check "the operator cannot watch Deployments in kagent" \
    test "$(kubectl auth can-i watch deployments.apps -n kagent --as="$op")" = no
  check "the operator cannot patch a Deployment in kagent" \
    test "$(kubectl auth can-i patch deployments.apps -n kagent --as="$op")" = no
  check "the operator cannot get a Deployment in demo-apps" \
    test "$(kubectl auth can-i get deployments.apps -n demo-apps --as="$op")" = no
  check "the operator can get the intake's token Secret by name" \
    kubectl auth can-i get secrets/takecare-alerting -n "$NS" --as="$op"
  check "the operator cannot patch every Deployment of ${NS}" \
    test "$(kubectl auth can-i patch deployments.apps -n "$NS" --as="$op")" = no
  check "the operator cannot patch the gateway's Deployment" \
    test "$(kubectl auth can-i patch deployments.apps/takecare-agentgateway -n "$NS" --as="$op")" = no
  check "the operator cannot patch its own Deployment" \
    test "$(kubectl auth can-i patch deployments.apps/takecare-operator -n "$NS" --as="$op")" = no
  check "the operator cannot list Secrets in ${NS}" \
    test "$(kubectl auth can-i list secrets -n "$NS" --as="$op")" = no
  check "the operator cannot watch Secrets in ${NS}" \
    test "$(kubectl auth can-i watch secrets -n "$NS" --as="$op")" = no
  check "the operator cannot get Secrets in kube-system" \
    test "$(kubectl auth can-i get secrets -n kube-system --as="$op")" = no
  check "the gateway controller can create Deployments in ${NS} (it provisions the proxy)" \
    kubectl auth can-i create deployments.apps -n "$NS" --as="$gw"
  check "the gateway controller can create Secrets in ${NS}" \
    kubectl auth can-i create secrets -n "$NS" --as="$gw"
  check "the gateway controller cannot create Deployments in default" \
    test "$(kubectl auth can-i create deployments.apps -n default --as="$gw")" = no
  check "the gateway controller cannot create Secrets in default" \
    test "$(kubectl auth can-i create secrets -n default --as="$gw")" = no
  check "the gateway controller cannot patch DaemonSets in kube-system" \
    test "$(kubectl auth can-i patch daemonsets.apps -n kube-system --as="$gw")" = no
  human_actions
  operator_admission
  assert_checks "$CHECKS_EXPECTED"
}

# refused_by POLICY COMMAND...: the command exits 1 and the API server
# names the admission policy that refused it; any other exit code, or a
# refusal by RBAC or by another check, fails.
refused_by() {
  local policy="$1" out rc
  shift
  out="$("$@" 2>&1)" && rc=0 || rc=$?
  [[ "$rc" -eq 1 ]] && grep -q "ValidatingAdmissionPolicy '${policy}'" <<<"$out" && return 0
  echo "exit ${rc}: ${out}" >>"$DIAG"
  return 1
}

# forbidden_by_rbac COMMAND...: the command exits 1, refused by RBAC
# (forbidden), not by an admission policy.
forbidden_by_rbac() {
  local out rc
  out="$("$@" 2>&1)" && rc=0 || rc=$?
  [[ "$rc" -eq 1 ]] && grep -q 'is forbidden: User' <<<"$out" && ! grep -q 'ValidatingAdmissionPolicy' <<<"$out" && return 0
  echo "exit ${rc}: ${out}" >>"$DIAG"
  return 1
}

# create_verdict NAME ACTOR AS: creates a verdict on an investigation,
# as AS, naming ACTOR.
create_verdict() {
  kubectl -n "$NS" create --as="$3" -f - <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareVerdict
metadata: { name: $1 }
spec:
  targetRef: { kind: TakeCareInvestigation, name: smoke-none }
  value: Wrong
  actor: "$2"
EOF
}

# create_paused_pisteur KEY UNTIL: asks the API server, as a cluster admin
# and without storing anything, for a Pisteur that carries the pause
# annotation. A server-side dry run goes through admission.
create_paused_pisteur() {
  kubectl create --dry-run=server -f - <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePisteur
metadata:
  name: main
  annotations: { $1: "$2" }
spec:
  scope: { namespaces: [${NS}] }
EOF
}

# human_actions: a person's actions (ADR 0023) with the chart's
# ClusterRoles and admission policies, as the API server admits them. A
# person bound to takecare-actions in the release namespace creates their
# verdict and pauses a role; a forged actor, a ServiceAccount, a spec
# change through takecare-pause, a pause in another form and a pause of
# the Ranger or of the Pisteur are refused, each by the policy named. Everything it creates
# goes at its end.
human_actions() {
  local person=smoke-person bot="system:serviceaccount:${NS}:smoke-bot" op="system:serviceaccount:${NS}:takecare-operator"
  local key=takecare.agaetis.fr/paused-until until
  until="$(date -u -d '+1 hour' +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -v+1H +%Y-%m-%dT%H:%M:%SZ)"
  log "a person's actions (ADR 0023)"
  kubectl -n "$NS" create rolebinding smoke-person-actions --clusterrole=takecare-actions --user="$person" \
    --serviceaccount="${NS}:smoke-bot" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareKine
metadata: { name: smoke-paused, namespace: ${NS} }
spec:
  scope: { namespaces: [demo-apps] }
  connectors: { history: [history] }
EOF
  check "takecare-actions aggregates takecare-verdict: the person may create a verdict" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl auth can-i create takecareverdicts.takecare.agaetis.fr -n ${NS} --as=${person}) == yes ]] && exit 0; sleep 2; done; exit 1"
  check "takecare-actions aggregates takecare-pause: the person may patch a Kiné" \
    bash -c "for _ in \$(seq 30); do [[ \$(kubectl auth can-i patch takecarekines.takecare.agaetis.fr -n ${NS} --as=${person}) == yes ]] && exit 0; sleep 2; done; exit 1"
  check "the person may neither update a verdict nor patch a Kiné's status" \
    bash -c "[[ \$(kubectl auth can-i update takecareverdicts.takecare.agaetis.fr -n ${NS} --as=${person}) == no && \$(kubectl auth can-i patch takecarekines.takecare.agaetis.fr --subresource=status -n ${NS} --as=${person}) == no ]]"
  check "the operator cannot create a verdict" \
    test "$(kubectl auth can-i create takecareverdicts.takecare.agaetis.fr -n "$NS" --as="$op")" = no
  check "the person creates their own verdict" \
    create_verdict smoke-verdict "$person" "$person"
  check "a verdict naming another actor is refused by takecare-verdict-actor" \
    refused_by takecare-verdict-actor create_verdict smoke-forged someone-else "$person"
  check "a ServiceAccount's verdict, in its own name, is refused by takecare-verdict-actor" \
    refused_by takecare-verdict-actor create_verdict smoke-bot "$bot" "$bot"
  check "the person pauses the Kiné" \
    kubectl -n "$NS" annotate takecarekine smoke-paused "${key}=${until}" --as="$person"
  check "the operator honours the pause: Paused=True" \
    wait_condition takecarekine smoke-paused Paused True
  check "a change of the Kiné's spec through takecare-pause is refused by takecare-pause-only" \
    refused_by takecare-pause-only kubectl -n "$NS" patch takecarekine smoke-paused --type=merge -p '{"spec":{"suspend":true}}' --as="$person"
  check "a pause with an offset is refused by takecare-pause-only" \
    refused_by takecare-pause-only kubectl -n "$NS" annotate takecarekine smoke-paused "${key}=2026-12-01T19:00:00+01:00" --overwrite --as="$person"
  check "the person resumes the Kiné" \
    kubectl -n "$NS" annotate takecarekine smoke-paused "${key}-" --as="$person"
  check "the person cannot pause the Ranger (RBAC)" \
    forbidden_by_rbac kubectl annotate takecareranger main "${key}=${until}" --as="$person"
  check "a cluster admin's pause of the Ranger is refused by takecare-ranger-never-paused" \
    refused_by takecare-ranger-never-paused kubectl annotate takecareranger main "${key}=${until}"
  check "a cluster admin's paused Pisteur is refused by takecare-pisteur-never-paused" \
    refused_by takecare-pisteur-never-paused create_paused_pisteur "$key" "$until"
  kubectl -n "$NS" delete takecareverdict smoke-verdict --ignore-not-found >/dev/null
  kubectl -n "$NS" delete takecarekine smoke-paused --ignore-not-found --wait=false >/dev/null
  kubectl -n "$NS" delete rolebinding smoke-person-actions --ignore-not-found >/dev/null
}

# as_operator COMMAND...: kubectl as the operator's ServiceAccount, its
# groups included, with a server-side dry run: the request goes through
# authorization and admission and stores nothing.
as_operator() {
  kubectl "$@" --dry-run=server --as="system:serviceaccount:${NS}:takecare-operator" \
    --as-group=system:serviceaccounts --as-group="system:serviceaccounts:${NS}"
}

# operator_admission: the policies on the operator's own writes (spec 02
# section 3) refuse what its Roles grant but it never writes, and admit
# what it writes; a cluster admin is not matched. The live checks above
# (proposals, agents Ready, the Pisteur's findings, the add-on restart)
# are its real writes under the same policies. Nothing is stored.
operator_admission() {
  local now
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  log "the operator's own writes (admission)"
  check "an unlabelled ConfigMap of the operator's is refused by takecare-operator-configmaps" \
    refused_by takecare-operator-configmaps as_operator -n "$NS" create configmap smoke-op-foreign
  check "an agent's instructions ConfigMap of the operator's is admitted" \
    create_instructions
  check "a change of the add-on's replicas by the operator is refused by takecare-operator-restart-only" \
    refused_by takecare-operator-restart-only as_operator -n "$NS" patch deployment takecare-addon-kubernetes --type=merge -p '{"spec":{"replicas":2}}'
  check "the operator's restart of the add-on is admitted" \
    as_operator -n "$NS" patch deployment takecare-addon-kubernetes --type=merge \
    -p "{\"spec\":{\"template\":{\"metadata\":{\"annotations\":{\"takecare.agaetis.fr/restarted-at\":\"${now}\"}}}}}"
  check "a BYO kagent Agent of the operator's is refused by takecare-operator-declarative-agents" \
    refused_by takecare-operator-declarative-agents create_byo_agent
  check "a declarative Agent of the operator's with an image registry is refused by takecare-operator-declarative-agents" \
    refused_by takecare-operator-declarative-agents create_registry_agent
  check "a ModelConfig of the operator's whose base URL is not the gateway is refused by takecare-operator-model-configs" \
    refused_by takecare-operator-model-configs create_direct_model
  check "a cluster admin's unlabelled ConfigMap is admitted" \
    kubectl -n "$NS" create configmap smoke-op-foreign --dry-run=server
}

# create_registry_agent: the operator asks for an Agent shaped as it renders
# one, a role's prefix and the rendering's hash included, with an image
# registry of its choice.
create_registry_agent() {
  as_operator -n kagent create -f - <<EOF
apiVersion: kagent.dev/v1alpha2
kind: Agent
metadata:
  name: takecare-doc-smoke-registry
  annotations: { takecare.agaetis.fr/render-hash: "0123456789abcdef" }
spec:
  type: Declarative
  description: smoke
  declarative:
    modelConfig: takecare-doc-smoke-registry
    systemMessageFrom: { type: ConfigMap, name: takecare-doc-smoke-registry-instructions, key: instructions.md }
    deployment: { imageRegistry: example.invalid }
EOF
}

# create_direct_model: the operator asks for a ModelConfig that reaches a
# provider directly.
create_direct_model() {
  as_operator -n kagent create -f - <<EOF
apiVersion: kagent.dev/v1alpha2
kind: ModelConfig
metadata: { name: smoke-direct }
spec:
  provider: OpenAI
  model: smoke
  apiKeySecret: takecare-engine-dummy-key
  apiKeySecretKey: apiKey
  openAI: { baseUrl: "https://api.example.invalid/v1" }
EOF
}

# create_instructions: the operator asks for an agent's instructions
# ConfigMap, labelled with its agent, in the engine namespace.
create_instructions() {
  as_operator -n kagent create -f - <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: smoke-op-instructions
  labels: { takecare.agaetis.fr/agent: smoke }
data: { instructions.md: smoke }
EOF
}

# create_byo_agent: the operator asks for a bring-your-own kagent Agent.
create_byo_agent() {
  as_operator -n kagent create -f - <<EOF
apiVersion: kagent.dev/v1alpha2
kind: Agent
metadata: { name: smoke-byo }
spec:
  type: BYO
  description: smoke
  byo: { deployment: { image: example.invalid/agent:1 } }
EOF
}

# customer_hash is the fake customer server's log form of a header value:
# the first four bytes of its SHA-256, never the value.
customer_hash() { printf '%s' "$1" | shasum -a 256 | cut -c1-8; }

# customer_call posts initialize through the gateway's temporary route to
# the customer connector's backend, from the engine namespace (where agents
# run), and prints the HTTP status.
customer_call() {
  kubectl -n kagent exec smoke-customer-curl -- curl -s -o /dev/null -m 10 -w '%{http_code}' -X POST \
    "http://agentgateway-proxy.${NS}.svc.cluster.local/smoke-customer" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"smoke","version":"1"}}}'
}

# customer_answers: an agent's call gets 200 within a minute (the gateway
# picks the new backend and route up asynchronously).
customer_answers() {
  for _ in $(seq 20); do
    [[ "$(customer_call)" == 200 ]] && return 0
    sleep 3
  done
  return 1
}

# customer_backend: the customer connector's backend carries the header's
# Secret and the CA bundle as references, and TLS to the URL's host.
customer_backend() {
  kubectl -n "$NS" get agentgatewaybackend mcp-customer -o json | jq -e --arg host "$CUSTOMER_HOST" '.spec.mcp.targets[0].static.policies |
    .auth.credentials == [{"secretRef": {"name": "customer-key", "key": "key"}, "location": {"header": {"name": "X-Api-Key"}}}] and
    .tls == {"sni": $host, "caCertificateRefs": [{"kind": "ConfigMap", "name": "smoke-ca", "key": "ca.crt"}]}'
}

# customer_saw: the fake customer server logged a call through the gateway
# (curl's User-Agent, which the gateway passes on; the operator's discovery
# is Go's) over SCHEME carrying the header value whose hash is HASH.
customer_saw() { kubectl -n smoke-customer logs deploy/fake-customer | grep -q "scheme=$1 path=/mcp header=$2 ua=curl/"; }

# url_http_refused: patching the customer connector to plain http fails
# with the CRD's https rule, and the stored url stays https.
url_http_refused() {
  local out
  if out="$(kubectl -n "$NS" patch takecareconnector customer --type=merge -p "{\"spec\":{\"mcp\":{\"url\":\"http://${CUSTOMER_HOST}/mcp\"}}}" 2>&1)"; then
    return 1
  fi
  [[ "$out" == *"needs an https:// url"* ]] &&
    [[ "$(kubectl -n "$NS" get takecareconnector customer -o jsonpath='{.spec.mcp.url}')" == https://* ]]
}

# url_cleanup removes what the url phase creates; on any exit too.
url_cleanup() {
  kubectl -n kagent delete pod smoke-customer-curl --ignore-not-found --wait=false --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n "$NS" delete httproute/smoke-customer takecareconnector/customer secret/customer-key --ignore-not-found --request-timeout=10s >/dev/null 2>&1 || true
  kubectl delete namespace smoke-customer --ignore-not-found --wait="${1:-false}" --request-timeout=120s >/dev/null 2>&1 || true
}

# url_connector: a customer's server by url (spec 05), over https with a
# required header. The operator trusts the chart's CA bundle; the gateway's
# backend carries the header's Secret and the bundle by reference, and the
# server sees the credential over TLS on an agent's call. Then the Secret is
# rotated and the time until the gateway sends the new value is measured.
url_connector() {
  checks=0 failed=0
  local cns=smoke-customer first second
  first="first-$(openssl rand -hex 8)" second="second-$(openssl rand -hex 8)"
  log "a customer's server by url (spec 05): its credential and TLS through the gateway"
  url_cleanup true # a previous run's leftovers, waited for
  smoke_ca
  kubectl create namespace "$cns" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$cns" create secret tls customer-tls --cert="${CA_DIR}/customer.crt" --key="${CA_DIR}/customer.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  for n in "$cns" "$NS"; do
    kubectl -n "$n" create secret generic customer-key --from-literal=key="$first" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  done
  # Bound to its connector (ADR 0037): the operator sends no other Secret.
  kubectl -n "$NS" label secret customer-key takecare.agaetis.fr/connector-credential=customer --overwrite >/dev/null
  kubectl apply -f - >/dev/null <<EOF
apiVersion: apps/v1
kind: Deployment
metadata: { name: fake-customer, namespace: ${cns} }
spec:
  selector: { matchLabels: { app: fake-customer } }
  template:
    metadata: { labels: { app: fake-customer } }
    spec:
      containers:
        - name: server
          image: ${FAKE_SLACK_IMAGE}
          args: [--customer-header=X-Api-Key, --listen=:8080, --customer-tls-listen=:8443]
          volumeMounts: [{ name: key, mountPath: /key }, { name: tls, mountPath: /tls }]
      volumes:
        - { name: key, secret: { secretName: customer-key } }
        - { name: tls, secret: { secretName: customer-tls } }
---
apiVersion: v1
kind: Service
metadata: { name: fake-customer, namespace: ${cns} }
spec:
  selector: { app: fake-customer }
  ports: [{ name: https, port: 443, targetPort: 8443 }]
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata: { name: customer, namespace: ${NS} }
spec:
  types: [knowledge]
  mcp:
    url: https://${CUSTOMER_HOST}/mcp
    headersFrom: [{ name: X-Api-Key, secretKeyRef: { name: customer-key, key: key } }]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: smoke-customer, namespace: ${NS} }
spec:
  parentRefs: [{ name: agentgateway-proxy, sectionName: http }]
  rules:
    - matches: [{ path: { type: Exact, value: /smoke-customer } }]
      backendRefs: [{ group: agentgateway.dev, kind: AgentgatewayBackend, name: mcp-customer }]
EOF
  kubectl -n "$cns" rollout status deploy/fake-customer --timeout=120s >/dev/null
  check "the customer connector is Ready: the operator reached it over https, trusting the chart's CA bundle" \
    connector_ready customer
  check "its backend names the header's Secret and the CA bundle, by reference" customer_backend
  check_not "the header's value is nowhere in the backend, the connector or its events" \
    bash -c "{ kubectl -n $NS get agentgatewaybackend mcp-customer -o json; kubectl -n $NS get takecareconnector customer -o json; kubectl -n $NS get events -o json; } | grep -q '$first'"
  kubectl -n kagent delete pod smoke-customer-curl --ignore-not-found >/dev/null
  kubectl -n kagent run smoke-customer-curl --image="$SMOKE_CURL_IMAGE" --restart=Never --command -- sleep 600 >/dev/null
  kubectl -n kagent wait pod/smoke-customer-curl --for=condition=Ready --timeout=120s >/dev/null
  check "an agent's call through the gateway is answered by the customer's server (200)" \
    customer_answers
  check "the server saw that call over https, with the header's value from the Secret" \
    customer_saw https "$(customer_hash "$first")"
  # Rotation: agentgateway's documentation does not say whether a changed
  # Secret is followed without a restart: measured here.
  local gw t0 waited=""
  gw="$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=agentgateway-proxy -o jsonpath='{.items[*].metadata.uid}')"
  for n in "$cns" "$NS"; do
    kubectl -n "$n" create secret generic customer-key --from-literal=key="$second" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  done
  t0="$(date +%s)"
  for _ in $(seq 60); do
    customer_call >/dev/null || true
    if customer_saw https "$(customer_hash "$second")"; then waited=$(($(date +%s) - t0)); break; fi
    sleep 3
  done
  log "the gateway sent the rotated value after ${waited:-more than 180}s"
  check "the gateway follows a rotated Secret within 180 s, without a restart" \
    test -n "$waited" -a "$gw" = "$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=agentgateway-proxy -o jsonpath='{.items[*].metadata.uid}')"
  # The same connector moved to plain http is refused by the API (ADR
  # 0037): a credential never crosses the network in clear text.
  check "the API refuses moving a connector with headersFrom to plain http" \
    url_http_refused
  url_cleanup
  assert_checks "$CHECKS_EXPECTED"
}

# cluster_chart installs the workload-cluster package (ADR 0016) beside
# the demo, with a CA and two client certificates made here (in a temporary
# directory, never kept), and reads its front through a port-forward: the
# guard's self-check, a call without a certificate, an unknown name, and
# the MCP server's tools behind the front.
cluster_chart() {
  checks=0 failed=0
  local cns=takecare-cluster host=takecare-cluster.takecare-cluster.svc dir
  dir="$(mktemp -d)"
  log "takecare-cluster with certificates from ${dir}"
  (
    cd "$dir"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 1 -subj /CN=smoke-ca -out ca.crt
    leaf() { # NAME SAN USAGE
      openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out "$1.key"
      openssl req -new -key "$1.key" -sha256 -subj "/CN=$1" -out "$1.csr"
      printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%s\n' "$2" "$3" >"$1.ext"
      openssl x509 -req -in "$1.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 1 -sha256 -extfile "$1.ext" -out "$1.crt"
    }
    leaf front "$host" serverAuth
    leaf admin admin.smoke.internal clientAuth
    leaf stranger stranger.smoke.internal clientAuth
  ) >/dev/null 2>&1
  kubectl create namespace "$cns" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$cns" create secret tls front-tls --cert="$dir/front.crt" --key="$dir/front.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$cns" create secret generic front-client-ca --from-file=ca.crt="$dir/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # k3s serves the API on 6443, the port the egress policy must admit.
  "$HELM" upgrade --install takecare-cluster charts/takecare-cluster -n "$cns" \
    --set cluster.name=smoke --set 'cluster.namespaces={demo-apps}' --set service.type=ClusterIP --set apiServer.port=6443 \
    --set tls.secretName=front-tls --set tls.clientCASecretName=front-client-ca --set 'tls.clientNames={admin.smoke.internal}' \
    --set front.image.registry="$IMAGE_REGISTRY" --set front.image.tag="$IMAGE_TAG" --wait --timeout 3m >/dev/null
  # One port-forward per check, waited for until the port accepts: a
  # handshake the front refuses on purpose can end kubectl's forward, and a
  # slow runner must not fail the first check.
  via_front() {
    local pf rc=97
    kubectl -n "$cns" port-forward svc/takecare-cluster 18443:8443 >/dev/null 2>&1 &
    pf=$!
    for _ in $(seq 40); do
      if (exec 3<>/dev/tcp/127.0.0.1/18443) 2>/dev/null; then
        "$@"
        rc=$?
        break
      fi
      sleep 0.25
    done
    kill "$pf" 2>/dev/null || true
    wait "$pf" 2>/dev/null || true
    return "$rc"
  }
  local tls=(curl -s -m 10 --cacert "$dir/ca.crt" --resolve "${host}:18443:127.0.0.1")
  local admin=("${tls[@]}" --cert "$dir/admin.crt" --key "$dir/admin.key")
  check "/guardz: the front's ServiceAccount holds nothing forbidden and reads demo-apps" \
    via_front bash -c "\"\$@\" https://${host}:18443/guardz | grep -q '\"violations\":\[\],\"missing\":\[\]' " _ "${admin[@]}"
  # curl's TLS failures (35, 56), not a connection refused (7): the front
  # was reached and refused the handshake.
  check "without a client certificate, the front refuses the handshake" \
    via_front bash -c "\"\$@\" -f https://${host}:18443/mcp; rc=\$?; [[ \$rc -eq 35 || \$rc -eq 56 ]]" _ "${tls[@]}"
  check "a client certificate with another name is 403" \
    via_front bash -c "test \"\$(\"\$@\" -o /dev/null -w '%{http_code}' https://${host}:18443/mcp)\" = 403" _ "${tls[@]}" --cert "$dir/stranger.crt" --key "$dir/stranger.key"
  # The front strips both bearer headers, and the server ignores them
  # anyway (spec 05): a wider token in kubernetes-authorization, which the
  # front let through before, does not read Secrets.
  c1_setup
  local wide
  wide="$(kubectl -n demo-apps create token smoke-c1-wide --duration=10m)"
  check "through the front, a wider token in kubernetes-authorization is ignored: Pods listed with the server's own account" \
    via_front bash -c "out=\$(\"\$@\" -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H \"kubernetes-authorization: Bearer ${wide}\" \
      -d '{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"resources_list\",\"arguments\":{\"apiVersion\":\"v1\",\"kind\":\"Pod\",\"namespace\":\"demo-apps\"}}}' https://${host}:18443/mcp); grep -q smoke-c1-pod <<<\"\$out\" && ! grep -q -i forbidden <<<\"\$out\"" _ "${admin[@]}"
  c1_cleanup
  check "tools/list through the front answers the read tools (pods_list)" \
    via_front bash -c "\"\$@\" -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
      -d '{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}' https://${host}:18443/mcp | grep -q '\"pods_list\"'" _ "${admin[@]}"
  rm -rf "$dir"
  assert_checks "$CHECKS_EXPECTED"
}

# The Rope (spec 16 §14, ADR 0026, ADR 0027): the chart's Rope Gateway
# turned on, in two parts.
#   - The gateway's own checks: behind it a stub (the fake Slack image in
#     its Rope mode, also serving the test issuer's JWKS over http) that
#     echoes what reaches it, and the Bib rendered with the operator's own
#     builder for a test issuer (test/ropeissuer). The chart lets the
#     Rope's proxy reach the operator only, so a smoke-only NetworkPolicy
#     adds the stub on 8080 as a backend.
#   - A Guide's real route (rope_guide): a TakeCareGuide and the approved
#     list main, rendered by the operator, its route to the operator's Rope
#     endpoint; its issuer serves its JWKS over https with a certificate of
#     a private CA, named by the list's caConfigMap (spec 16 §8), the same
#     kind of issuer as the Guide bench's (test/bench/guide).
# Every key, CA and token is made here at each run: nothing of it is in the
# repository. Each call runs from a pod, through the Rope Gateway's
# Service, over TLS with a certificate of the smoke's CA.
ROPE_HOST=rope.smoke.test
ROPE_DIR="${PWD}/bin/${CLUSTER}-rope"
ROPE_STUB=smoke-rope-stub
ROPE_IP=""
ROPE_GUIDE=smoke-guide
ROPE_GUIDE_ISSUER=smoke-rope-issuer
ROPE_GUIDE_ISSUER_HOST="${ROPE_GUIDE_ISSUER}.${NS}.svc.cluster.local"
ROPE_GUIDE_ISSUER_URL="https://${ROPE_GUIDE_ISSUER_HOST}:8443"
# An address outside the cluster that serves TCP 443 (Cloudflare's
# resolver): the Rope's proxy must not reach it, while another pod does.
ROPE_OUTSIDE=1.1.1.1

rope_cleanup() {
  kubectl -n "$NS" delete takecareguide "$ROPE_GUIDE" --ignore-not-found --wait=false --request-timeout=10s >/dev/null 2>&1 || true
  kubectl delete takecareapprovedlist main --ignore-not-found --wait=false --request-timeout=10s >/dev/null 2>&1 || true
  kubectl -n "$NS" delete pod/smoke-rope-curl pod/smoke-rope-egress-probe deploy/"$ROPE_STUB" service/"$ROPE_STUB" httproute/smoke-rope \
    agentgatewaypolicy/smoke-rope-bib agentgatewaypolicy/smoke-rope-open-gateway agentgatewaypolicy/smoke-rope-allow httproute/smoke-rope-allow networkpolicy/smoke-rope-stub configmap/smoke-rope-jwks deploy/"$ROPE_GUIDE_ISSUER" service/"$ROPE_GUIDE_ISSUER" secret/"$ROPE_GUIDE_ISSUER"-tls \
    configmap/"$ROPE_GUIDE_ISSUER"-jwks configmap/"$ROPE_GUIDE_ISSUER"-ca --ignore-not-found --wait=false --request-timeout=10s >/dev/null 2>&1 || true
  rm -rf "$ROPE_DIR"
}

# rope_call TOKEN PATH [CURL ARGS...] prints the status code of one POST
# through the Rope Gateway, with the case's token (none for "-").
rope_call() {
  local token="$1" path="$2" auth=()
  shift 2
  [[ "$token" == - ]] || auth=(-H "Authorization: Bearer $(cat "${ROPE_DIR}/${token}.jwt")")
  kubectl -n "$NS" exec smoke-rope-curl -- curl -sS -o /dev/null -w '%{http_code}' --max-time 10 \
    --resolve "${ROPE_HOST}:443:${ROPE_IP}" --cacert /ca/ca.crt -X POST ${auth[@]+"${auth[@]}"} "$@" "https://${ROPE_HOST}${path}"
}

# rope_is CODE TOKEN [PATH]: one call answers CODE.
rope_is() { [[ "$(rope_call "$2" "${3:-/rope/smoke/}")" == "$1" ]]; }

# rope_becomes CODE TOKEN [PATH]: within 90 s a call answers CODE (the
# gateway follows a changed policy, and fetches the keys, asynchronously).
rope_becomes() {
  local _ got=""
  for _ in $(seq 45); do
    got="$(rope_call "$2" "${3:-/rope/smoke/}" 2>/dev/null || true)"
    [[ "$got" == "$1" ]] && return 0
    sleep 2
  done
  echo "the last call answered ${got:-nothing}, want $1" >>"$DIAG"
  return 1
}

# rope_seen_forged: a caller header the client forges is replaced by the
# token's, and the token itself never reaches the backend.
rope_seen_forged() {
  local seen
  seen="$(kubectl -n "$NS" exec smoke-rope-curl -- curl -sS --max-time 10 --resolve "${ROPE_HOST}:443:${ROPE_IP}" --cacert /ca/ca.crt -X POST \
    -H "Authorization: Bearer $(cat "${ROPE_DIR}/shop.jwt")" -H "x-takecare-caller-subject: forged" -H "x-takecare-caller-issuer: https://forged.test" \
    "https://${ROPE_HOST}/rope/smoke/")" || return 1
  echo "the backend saw ${seen}" >>"$DIAG"
  [[ "$seen" == "{\"issuer\":\"${ROPE_ISSUER}\",\"subject\":\"${ROPE_SHOP}\",\"token\":false}" ]]
}

# rope_limited: one caller over its limit gets 429 within ten calls.
rope_limited() {
  local _
  for _ in $(seq 10); do
    [[ "$(rope_call shop /rope/smoke/)" == 429 ]] && return 0
  done
  return 1
}

# rope_internal_path is a path of a route on the internal Gateway.
# The paths are captured first: under pipefail, a grep that stops at its
# first match can fail the pipeline on the writer's SIGPIPE.
rope_internal_path() {
  local paths
  paths="$(kubectl -n "$NS" get httproutes -o jsonpath='{.items[?(@.spec.parentRefs[0].name=="agentgateway-proxy")].spec.rules[0].matches[0].path.value}')" || return 1
  tr ' ' '\n' <<<"$paths" | sed -n '\#^/#{p;q;}'
}

# rope_marker NAME: the Ranger lists the Marker on the Rope Gateway.
rope_marker() {
  local _ markers=""
  for _ in $(seq 30); do
    markers="$(kubectl get takecareranger main -o jsonpath='{range .status.markers[*]}{.name} {.target}{"\n"}{end}' 2>/dev/null || true)"
    grep -qx "$1 Gateway/takecare-rope" <<<"$markers" && return 0
    sleep 2
  done
  echo "the Ranger's Markers: $(tr '\n' ';' <<<"$markers")" >>"$DIAG"
  return 1
}

# rope_journal: the Rope Gateway's access log names the caller. It waits
# for the journal's Marker, then calls again on each attempt: a call made
# before the gateway followed the journal policy is not in the journal.
# The caller is pay, whose Bib limit (2 a minute, burst 1) serves one call
# every 30 s: within the 60 s of the loop one call passes, whether or not
# a refused one is journaled. The log is captured, then searched (no
# "| grep -q" under pipefail); on a failure, its last lines go to the
# diagnosis, masked.
rope_journal() {
  local _ lines=""
  rope_marker journal || return 1
  for _ in $(seq 30); do
    rope_call pay /rope/smoke/ >/dev/null 2>&1 || true
    lines="$(kubectl -n "$NS" logs -l gateway.networking.k8s.io/gateway-name=takecare-rope --tail=500 2>/dev/null || true)"
    awk -v who="$ROPE_PAY" 'index($0, "takecare.journal") && index($0, "takecare.caller_identity") && index($0, who) { found = 1 } END { exit !found }' <<<"$lines" && return 0
    sleep 2
  done
  { echo "  the Rope Gateway's last log lines:"; tail -5 <<<"$lines" | dump_lines | sed 's/^/  /'; } >>"$DIAG"
  return 1
}

# rope_log_no_claims: no line of the Rope Gateway's log carries the email or
# the group of pay's token (since v1.8.0 agentgateway logs them by default;
# the chart sets both, templates/rope/gateway.yaml). It fails when the log
# holds no line of pay's: rope_journal, just before, made its calls.
rope_log_no_claims() {
  local lines
  lines="$(kubectl -n "$NS" logs -l gateway.networking.k8s.io/gateway-name=takecare-rope --tail=-1)" || return 1
  [[ "$lines" == *"$ROPE_PAY"* && -n "$ROPE_PAY_EMAIL" && -n "$ROPE_PAY_GROUP" ]] || { echo "  no line of ${ROPE_PAY} in the Rope Gateway's log" >>"$DIAG"; return 1; }
  [[ "$lines" != *"$ROPE_PAY_EMAIL"* && "$lines" != *"$ROPE_PAY_GROUP"* ]]
}

# rope_upgrade ARGS...: turns the Rope on or off on the installed release.
# Its checks need the operator's new flag and nothing else Helm installs
# (the Rope's proxy is agentgateway's, which Helm does not wait for), so it
# waits for the hooks and the operator's rollout, not for every workload:
# an unrelated pod that is slow to come back (Grafana, on a loaded runner)
# no longer fails the step. On a failure, what is not Ready is printed,
# Grafana's pod in full, to tell a flake from a fault.
rope_upgrade() {
  if "$HELM" upgrade takecare charts/takecare -n "$NS" --reuse-values "$@" --wait=hookOnly --timeout 10m &&
    kubectl -n "$NS" rollout status deploy/takecare-operator --timeout=300s; then
    return 0
  fi
  echo "the Rope's upgrade ($*) failed; what is not Ready:"
  kubectl -n "$GRAFANA_NS" get pods -o jsonpath='{range .items[*]}{.metadata.name}:{range .status.conditions[*]} {.type}={.status}{end}{"\n"}{end}' || true
  kubectl -n "$GRAFANA_NS" get events --sort-by=.lastTimestamp -o jsonpath='{range .items[*]}{.lastTimestamp} {.involvedObject.name} {.reason}: {.message}{"\n"}{end}' | tail -20 | mask_secrets || true
  not_ready_dump
  return 1
}

# guide_token NAME SUBJECT [-expired]: a token of the Guide's issuer for
# SUBJECT, into ROPE_DIR/NAME.jwt, valid five minutes (guide token):
# made just before the calls that send it.
guide_token() {
  local name="$1" sub="$2"
  shift 2
  "${ROPE_DIR}/guide" token -key "${ROPE_DIR}/issuer/issuer.key" -issuer "$ROPE_GUIDE_ISSUER_URL" -subject "$sub" "$@" >"${ROPE_DIR}/${name}.jwt"
}

# rope_guide_rope STATUS [REASON]: within 180 s the Guide's RopeReady has
# STATUS, and REASON when given, at the Guide's generation.
rope_guide_rope() {
  local _ got="" want="$1 ${2:-}" gen observed st reason
  for _ in $(seq 90); do
    got="$(kubectl -n "$NS" get takecareguide "$ROPE_GUIDE" -o jsonpath='{.metadata.generation} {.status.observedGeneration} {.status.conditions[?(@.type=="RopeReady")].status} {.status.conditions[?(@.type=="RopeReady")].reason}' 2>/dev/null || true)"
    read -r gen observed st reason <<<"$got"
    [[ -n "$gen" && "$gen" == "$observed" && "$st ${2:+$reason}" == "$want" ]] && return 0
    sleep 2
  done
  echo "  the Guide's RopeReady: ${got:-none}, want ${want}; $(kubectl -n "$NS" get takecareguide "$ROPE_GUIDE" -o jsonpath='{.status.conditions[?(@.type=="RopeReady")].message}' 2>/dev/null | cut -c1-400)" >>"$DIAG"
  return 1
}

# rope_guide_card: within 90 s a listed caller's valid token reaches the
# operator's Rope endpoint through the Guide's route: the operator's own
# agent card of the Guide (200), which names its issuer's discovery URL,
# served only after the operator's caller check (spec 16 §5.3). A stub,
# the gateway's 503 or a 401 is not it.
rope_guide_card() {
  local _ out="" http=""
  for _ in $(seq 45); do
    out="$(kubectl -n "$NS" exec smoke-rope-curl -- curl -sS -w '\n%{http_code}' --max-time 10 --resolve "${ROPE_HOST}:443:${ROPE_IP}" --cacert /ca/ca.crt \
      -H "Authorization: Bearer $(cat "${ROPE_DIR}/g-shop.jwt")" "https://${ROPE_HOST}/rope/${ROPE_GUIDE}/.well-known/agent-card.json" 2>/dev/null || true)"
    http="$(tail -1 <<<"$out")"
    [[ "$http" == 200 ]] && break
    sleep 2
  done
  sed '$d' <<<"$out" | jq -e --arg n "Guide ${ROPE_GUIDE}" --arg u "${ROPE_GUIDE_ISSUER_URL}/.well-known/openid-configuration" \
    '.name == $n and (tostring | contains($u))' >/dev/null 2>&1 && [[ "$http" == 200 ]] && return 0
  echo "  the Guide's card through the Rope Gateway: ${http:-no answer}, $(sed '$d' <<<"$out" | head -c 300)" >>"$DIAG"
  return 1
}

# rope_port_closed: a pod that is not the Rope's proxy cannot reach the
# operator's Rope port (its NetworkPolicy): no connection is made, curl
# exit 7 (k3s' policy controller rejects the packet) or 28 (a controller
# that drops it). An answer of any status fails. The check before this one
# reached the same port through the Rope Gateway, so a refusal here is the
# policy's, not a port nobody listens on.
rope_port_closed() {
  local rc=0
  kubectl -n "$NS" exec smoke-rope-curl -- curl -sS -o /dev/null --connect-timeout 5 --max-time 8 -X POST \
    "http://takecare-operator-rope.${NS}.svc.cluster.local:8444/rope/${ROPE_GUIDE}/" >/dev/null 2>&1 || rc=$?
  [[ "$rc" == 7 || "$rc" == 28 ]] || { echo "  the operator's Rope port from another pod: curl exit ${rc}, want 7 (refused) or 28 (timed out)" >>"$DIAG"; return 1; }
}

# rope_alerts_open: the same pod still reaches the operator's alert
# webhook, which answers 401 without its token: the policy on the
# operator's pods closed nothing but the Rope port.
rope_alerts_open() {
  local got
  got="$(kubectl -n "$NS" exec smoke-rope-curl -- curl -sS -o /dev/null -w '%{http_code}' --max-time 10 -X POST \
    "http://takecare-alerts.${NS}.svc.cluster.local:8080/v1/alerts")" || return 1
  [[ "$got" == 401 ]] || { echo "  the alert webhook from another pod answered ${got}, want 401" >>"$DIAG"; return 1; }
}

# rope_no_outside: the Rope's proxy opens no connection outside the
# cluster (its NetworkPolicy has no rule for it: agentgateway's controller
# fetches the issuers' keys). The probe is a pod with the proxy's label
# only, so the chart's takecare-rope-egress selects it while the
# Gateway's Service and the smoke's own smoke-rope-stub, which also
# select on its name, do not. It must time out (curl exit 28: the policy
# drops the packet) or be refused (7) once its policy is in place
# (egress_closed); an answer on every try fails. The control,
# smoke-rope-curl, has no policy and must connect: without it a cluster
# with no way out would pass.
# A closed probe proves the chart's policy only when that policy is the
# one closing it: hack/rope-egress-policy.sh first requires
# takecare-rope-egress in the namespace, an egress policy on exactly the
# proxy's label, and no other policy closing the egress of such a pod.
rope_no_outside() {
  local rc=0 why
  why="$(kubectl -n "$NS" get networkpolicy -o json | hack/rope-egress-policy.sh takecare-rope-egress gateway.networking.k8s.io/gateway-name=takecare-rope 2>&1)" ||
    { echo "  the probe would not prove the chart's policy: ${why}" >>"$DIAG"; return 1; }
  kubectl -n "$NS" exec smoke-rope-curl -- curl -sSk -o /dev/null --connect-timeout 5 --max-time 10 "https://${ROPE_OUTSIDE}/" >/dev/null 2>&1 || rc=$?
  [[ "$rc" == 0 ]] || { echo "  the control pod could not reach ${ROPE_OUTSIDE}:443 (curl exit ${rc}): the check cannot tell" >>"$DIAG"; return 1; }
  kubectl -n "$NS" run smoke-rope-egress-probe --image="$SMOKE_CURL_IMAGE" --restart=Never \
    --labels=gateway.networking.k8s.io/gateway-name=takecare-rope --command -- sleep 300 >/dev/null || return 1
  kubectl -n "$NS" wait pod/smoke-rope-egress-probe --for=condition=Ready --timeout=120s >/dev/null || return 1
  rc="$(egress_closed "$NS" smoke-rope-egress-probe "https://${ROPE_OUTSIDE}/")" || true
  kubectl -n "$NS" delete pod/smoke-rope-egress-probe --wait=false >/dev/null 2>&1 || true
  [[ "$rc" == 7 || "$rc" == 28 ]] || { echo "  the Rope's proxy to ${ROPE_OUTSIDE}:443, 30 tries: last curl exit ${rc}, want 7 (refused) or 28 (timed out) twice in a row" >>"$DIAG"; return 1; }
}

# rope_open_gateway (ADR 0030, decision 10): a third party's policy on the
# Rope Gateway, traffic.authorization Allow "true", must not widen the
# Bib. agentgateway v1.7.0 merges every authorization rule that applies to
# a route, the Gateway's included: a Deny denies, every Require must hold,
# then any Allow admits (RuleSets::validate, http/authorization.rs). The
# Bib's Require still holds, so a stranger stays 403 and both listed
# callers pass. A Bib rendered as an Allow would let the stranger through.
# The control route proves it on the pinned gateway at each run: its own
# policy is the Bib's former form, an Allow naming shop only, so it refuses
# the stranger (403) until the Gateway's Allow "true" reaches the proxy,
# then admits it (200). The Bib's route is read only after that, so its 403
# cannot come from a policy not yet programmed.
rope_open_gateway() {
  kubectl apply -f - >/dev/null <<YAML
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: smoke-rope-allow, namespace: ${NS} }
spec:
  parentRefs: [{ name: takecare-rope, sectionName: https }]
  rules:
    - matches: [{ path: { type: PathPrefix, value: /rope/smoke-allow/ } }]
      backendRefs: [{ name: ${ROPE_STUB}, port: 8080 }]
---
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: smoke-rope-allow, namespace: ${NS} }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: HTTPRoute, name: smoke-rope-allow }]
  traffic: { authorization: { action: Allow, policy: { matchExpressions: ['jwt.sub == "${ROPE_SHOP}"'] } } }
YAML
  check "the control route, its rule an Allow naming one caller, refuses a stranger (403)" rope_becomes 403 stranger /rope/smoke-allow/
  kubectl apply -f - >/dev/null <<YAML
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: smoke-rope-open-gateway, namespace: ${NS} }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: takecare-rope }]
  traffic: { authorization: { action: Allow, policy: { matchExpressions: ["true"] } } }
YAML
  check "with an Allow \"true\" on the Rope Gateway, the control route's Allow is widened: the stranger passes (200)" rope_becomes 200 stranger /rope/smoke-allow/
  check "while the Bib's route still refuses the stranger (403): its Require holds" rope_is 403 stranger
  # Within 90 s: an earlier check spent shop's bucket (2 a minute).
  check "and a listed caller, shop, still passes it (200)" rope_becomes 200 shop
  check "and the other listed caller, pay, too (200)" rope_becomes 200 pay
  kubectl -n "$NS" delete agentgatewaypolicy/smoke-rope-open-gateway agentgatewaypolicy/smoke-rope-allow httproute/smoke-rope-allow \
    --ignore-not-found --request-timeout=30s >/dev/null
}

# rope_gone: with the Rope off, its Gateway and the Ranger's policies on it
# are gone.
rope_gone() {
  local _
  for _ in $(seq 60); do
    [[ -z "$(kubectl -n "$NS" get gateway/takecare-rope agentgatewaypolicy/ranger-rope-journal agentgatewaypolicy/ranger-rope-limit --ignore-not-found -o name)" ]] && return 0
    sleep 2
  done
  return 1
}

# rope_guide replaces the stub and its route with a Guide's real route
# (spec 16 §11): the approved list main names an https issuer behind a
# private CA, made here, with caConfigMap; the Guide serves one of its two
# callers. Its RopeReady is first False for the CA's missing ConfigMap,
# while the gateway refuses the issuer's tokens, then True once the
# ConfigMap is there, and a valid token reaches the operator.
rope_guide() {
  log "the Rope: a Guide's real route, its issuer behind a private CA (caConfigMap)"
  kubectl -n "$NS" delete httproute/smoke-rope agentgatewaypolicy/smoke-rope-bib deploy/"$ROPE_STUB" service/"$ROPE_STUB" configmap/smoke-rope-jwks \
    --ignore-not-found --request-timeout=30s >/dev/null
  mkdir -p "${ROPE_DIR}/issuer"
  go build -o "${ROPE_DIR}/guide" ./test/bench/guide
  "${ROPE_DIR}/guide" issuer -dir "${ROPE_DIR}/issuer"
  (
    cd "${ROPE_DIR}/issuer"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 2 -subj /CN=smoke-rope-issuer-ca -out ca.crt
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out tls.key
    openssl req -new -key tls.key -sha256 -subj "/CN=${ROPE_GUIDE_ISSUER_HOST}" -out tls.csr
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$ROPE_GUIDE_ISSUER_HOST" >tls.ext
    openssl x509 -req -in tls.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 2 -sha256 -extfile tls.ext -out tls.crt
  ) >/dev/null 2>&1
  kubectl -n "$NS" create secret tls "${ROPE_GUIDE_ISSUER}-tls" --cert="${ROPE_DIR}/issuer/tls.crt" --key="${ROPE_DIR}/issuer/tls.key" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NS" create configmap "${ROPE_GUIDE_ISSUER}-jwks" --from-file=jwks.json="${ROPE_DIR}/issuer/jwks.json" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: { name: ${ROPE_GUIDE_ISSUER}, namespace: ${NS} }
spec:
  selector: { matchLabels: { app: ${ROPE_GUIDE_ISSUER} } }
  template:
    metadata: { labels: { app: ${ROPE_GUIDE_ISSUER} } }
    spec:
      containers:
        - name: issuer
          image: ${FAKE_SLACK_IMAGE}
          args: [--rope-jwks-file=/jwks/jwks.json, --listen=:8443, --rope-tls-cert=/tls/tls.crt, --rope-tls-key=/tls/tls.key]
          volumeMounts: [{ name: jwks, mountPath: /jwks }, { name: tls, mountPath: /tls }]
      volumes:
        - { name: jwks, configMap: { name: ${ROPE_GUIDE_ISSUER}-jwks } }
        - { name: tls, secret: { secretName: ${ROPE_GUIDE_ISSUER}-tls } }
---
apiVersion: v1
kind: Service
metadata: { name: ${ROPE_GUIDE_ISSUER}, namespace: ${NS} }
spec:
  selector: { app: ${ROPE_GUIDE_ISSUER} }
  ports: [{ name: https, port: 8443, targetPort: 8443 }]
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareApprovedList
metadata: { name: main }
spec:
  issuers:
    - name: smoke
      issuer: ${ROPE_GUIDE_ISSUER_URL}
      jwksURL: ${ROPE_GUIDE_ISSUER_URL}/jwks.json
      discoveryURL: ${ROPE_GUIDE_ISSUER_URL}/.well-known/openid-configuration
      audience: takecare-rope
      caConfigMap: ${ROPE_GUIDE_ISSUER}-ca
  callers:
    - { name: smoke-shop, kind: Assistant, issuer: smoke, subject: ${ROPE_SHOP} }
    - { name: smoke-pay, kind: Assistant, issuer: smoke, subject: ${ROPE_PAY} }
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareGuide
metadata: { name: ${ROPE_GUIDE}, namespace: ${NS} }
spec:
  scope: { namespaces: [demo-apps] }
  connectors: [{ name: runbooks }]
  rope:
    callers: [smoke-shop]
    callerLimit: { requestsPerMinute: 60, burst: 20 }
YAML
  kubectl -n "$NS" rollout status "deploy/${ROPE_GUIDE_ISSUER}" --timeout=120s >/dev/null
  guide_token g-shop "$ROPE_SHOP"
  check "without its issuer's CA ConfigMap, the Guide's RopeReady is False (IssuerCAMissing)" rope_guide_rope False IssuerCAMissing
  check "meanwhile the gateway refuses a listed caller's valid token of that issuer (401)" rope_becomes 401 g-shop "/rope/${ROPE_GUIDE}/"
  kubectl -n "$NS" create configmap "${ROPE_GUIDE_ISSUER}-ca" --from-file=ca.crt="${ROPE_DIR}/issuer/ca.crt" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  check "with the CA's ConfigMap, the Guide's RopeReady is True" rope_guide_rope True
  guide_token g-shop "$ROPE_SHOP"
  guide_token g-pay "$ROPE_PAY"
  guide_token g-stranger smoke-stranger
  guide_token g-expired "$ROPE_SHOP" -expired
  check "a listed caller's valid token reaches the operator through the Guide's route (its card, 200)" rope_guide_card
  check "a pod that is not the Rope's proxy cannot reach the operator's Rope port" rope_port_closed
  check "while the operator's alert webhook still answers it (401 without its token)" rope_alerts_open
  check "the Guide's route, no token: 401" rope_is 401 - "/rope/${ROPE_GUIDE}/"
  check "the Guide's route, an expired token: 401" rope_is 401 g-expired "/rope/${ROPE_GUIDE}/"
  check "the Guide's route, a valid token of a subject not in the approved list: 403" rope_is 403 g-stranger "/rope/${ROPE_GUIDE}/"
  check "the Guide's route, a listed caller this Guide does not serve: 403" rope_is 403 g-pay "/rope/${ROPE_GUIDE}/"
  # The Guide's own Bib (spec 16 §17.1, lot B2): its agent's sidecar and
  # one -bib policy per model and MCP route, in force. The calls with its
  # token run in the unit tests: the probe pod is gone by now.
  role_bib_state guide "$ROPE_GUIDE" "takecare-guide-${ROPE_GUIDE}"
  # The Guide first, while the operator still knows the Rope: its
  # finalizer removes its route, its policy and its issuer's backend.
  kubectl -n "$NS" delete takecareguide "$ROPE_GUIDE" --ignore-not-found --timeout=120s >/dev/null || true
}

rope_gateway() {
  checks=0 failed=0
  log "the Rope (spec 16): its Gateway, the Bib of a test issuer, a stub behind it"
  rope_cleanup
  smoke_ca
  mkdir -p "$ROPE_DIR"
  (
    cd "$ROPE_DIR"
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -out rope.key
    openssl req -new -key rope.key -sha256 -subj "/CN=${ROPE_HOST}" -out rope.csr
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$ROPE_HOST" >rope.ext
    openssl x509 -req -in rope.csr -CA "${CA_DIR}/ca.crt" -CAkey "${CA_DIR}/ca.key" -CAcreateserial -days 2 -sha256 -extfile rope.ext -out rope.crt
  ) >/dev/null 2>&1
  kubectl -n "$NS" create secret tls smoke-rope-tls --cert="${ROPE_DIR}/rope.crt" --key="${ROPE_DIR}/rope.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  go run ./test/ropeissuer -out "$ROPE_DIR" -jwks-url "http://${ROPE_STUB}.${NS}.svc.cluster.local:8080/jwks.json" -namespace "$NS" -route smoke-rope
  # shellcheck disable=SC1091
  source "${ROPE_DIR}/subjects.env"
  kubectl -n "$NS" create configmap smoke-rope-jwks --from-file=jwks.json="${ROPE_DIR}/jwks.json" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # agentgateway's controller fetches both issuers' keys, the stub's on
  # 8080 and the Guide's issuer's on 8443, and hands them to the proxy
  # (v1.8.1, controller/pkg/agentgateway/jwks): the chart puts no egress
  # policy on the controller, and the proxy's has no rule for the keys.
  # The smoke-only NetworkPolicy smoke-rope-stub below opens the proxy's
  # egress to the stub, the smoke route's backend, and nothing else. It
  # selects the proxy by its name label too (agentgateway v1.7.0 sets
  # app.kubernetes.io/name on the proxy's pods), so it does not select
  # rope_no_outside's probe, which carries the gateway-name label only:
  # the probe's egress is closed by the chart's policy or by nothing.
  rope_upgrade --set rope.enabled=true --set rope.host="$ROPE_HOST" --set rope.tls.secretName=smoke-rope-tls --set rope.service.type=ClusterIP
  kubectl apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: { name: ${ROPE_STUB}, namespace: ${NS} }
spec:
  selector: { matchLabels: { app: ${ROPE_STUB} } }
  template:
    metadata: { labels: { app: ${ROPE_STUB} } }
    spec:
      containers:
        - name: stub
          image: ${FAKE_SLACK_IMAGE}
          args: [--rope-jwks-file=/jwks/jwks.json, --listen=:8080]
          volumeMounts: [{ name: jwks, mountPath: /jwks }]
      volumes: [{ name: jwks, configMap: { name: smoke-rope-jwks } }]
---
apiVersion: v1
kind: Service
metadata: { name: ${ROPE_STUB}, namespace: ${NS} }
spec:
  selector: { app: ${ROPE_STUB} }
  ports: [{ name: http, port: 8080, targetPort: 8080 }]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: smoke-rope, namespace: ${NS} }
spec:
  parentRefs: [{ name: takecare-rope, sectionName: https }]
  rules:
    - matches: [{ path: { type: PathPrefix, value: /rope/smoke/ } }]
      backendRefs: [{ name: ${ROPE_STUB}, port: 8080 }]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: smoke-rope-stub, namespace: ${NS} }
spec:
  podSelector: { matchLabels: { gateway.networking.k8s.io/gateway-name: takecare-rope, app.kubernetes.io/name: takecare-rope } }
  policyTypes: [Egress]
  egress:
    - to: [{ podSelector: { matchLabels: { app: ${ROPE_STUB} } } }]
      ports: [{ protocol: TCP, port: 8080 }]
---
apiVersion: v1
kind: Pod
metadata: { name: smoke-rope-curl, namespace: ${NS} }
spec:
  containers:
    - name: curl
      image: ${SMOKE_CURL_IMAGE}
      command: [sleep, "1800"]
      volumeMounts: [{ name: ca, mountPath: /ca }]
  volumes: [{ name: ca, configMap: { name: smoke-ca } }]
YAML
  kubectl apply -f "${ROPE_DIR}/bib.yaml" >/dev/null
  kubectl -n "$NS" rollout status "deploy/${ROPE_STUB}" --timeout=120s >/dev/null
  kubectl -n "$NS" wait pod/smoke-rope-curl --for=condition=Ready --timeout=120s >/dev/null
  check "the Rope Gateway is Programmed, with its certificate" \
    kubectl -n "$NS" wait gateway/takecare-rope --for=condition=Programmed --timeout=180s
  check "its Service is the ClusterIP the values ask for, through agentgateway's parameters" \
    test "$(kubectl -n "$NS" get service takecare-rope -o jsonpath='{.spec.type}')" = ClusterIP
  ROPE_IP="$(kubectl -n "$NS" get service takecare-rope -o jsonpath='{.spec.clusterIP}')"
  check "a listed caller's valid token passes (200)" rope_becomes 200 shop
  check "a forged caller header is replaced by the token's, and the token never reaches the backend" rope_seen_forged
  check "no token: 401" rope_is 401 -
  check "a token for another audience: 401" rope_is 401 wrong-aud
  check "an expired token: 401" rope_is 401 expired
  check "a token of an issuer not listed: 401" rope_is 401 unknown-issuer
  check "a valid token of a subject not listed: 403" rope_is 403 stranger
  check "a listed caller's token living past its issuer's lifetime: 403" rope_is 403 long-lived
  check "a listed caller's token without iat: 403" rope_is 403 no-iat
  check "an internal Gateway's route is not served through the Rope Gateway (404)" \
    rope_is 404 shop "$(rope_internal_path)"
  check "a caller over its limit gets 429" rope_limited
  check "while another caller of the same route is still served (200)" rope_is 200 pay
  check "the Ranger's journal is on the Rope Gateway" rope_marker journal
  check "the Ranger's request limit is on it too (Practitioner)" rope_marker request-limit
  check "the Rope Gateway's journal names the caller" rope_journal
  check "its log carries neither the email nor the group of the caller's token" rope_log_no_claims
  check "the Rope's proxy cannot open TCP 443 outside the cluster, while another pod can" rope_no_outside
  rope_open_gateway
  kubectl apply -f "${ROPE_DIR}/bib-removed.yaml" >/dev/null
  check "a caller removed from the list is refused at its next call (403)" rope_becomes 403 pay
  rope_guide
  rope_cleanup
  rope_upgrade --set rope.enabled=false
  kubectl -n "$NS" delete secret smoke-rope-tls --ignore-not-found >/dev/null
  check "rope off: its Gateway and the Ranger's policies on it are gone" rope_gone
  assert_checks "$CHECKS_EXPECTED"
}

status() {
  "$HELM" list -n "$NS"
  kubectl get pods -n "$NS" -o wide
  kubectl get pods -n kagent -o wide
  kubectl get pods -n "$GRAFANA_NS" -o wide || true
  kubectl get gateway,takecareplatform -A
  kubectl get networkpolicy -n kagent
  # Why pods were evicted or stay Pending: the nodes' pressure conditions,
  # what they hold, the eviction events, and the host's disk.
  kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}:{range .status.conditions[*]} {.type}={.status}{end}{"\n"}{end}' || true
  kubectl describe nodes | grep -A8 -E '^(Allocated resources|Conditions):' || true
  kubectl get events -A --field-selector reason=Evicted -o jsonpath='{range .items[*]}{.involvedObject.namespace}/{.involvedObject.name}: {.message}{"\n"}{end}' | sort | uniq -c | sort -rn | head -20 || true
  kubectl get events -A --field-selector reason=FailedScheduling -o jsonpath='{range .items[*]}{.involvedObject.name}: {.message}{"\n"}{end}' | tail -5 || true
  df -h / /var/lib/docker 2>/dev/null || df -h /
  docker system df 2>/dev/null || true
  free -m 2>/dev/null || true
  not_ready_dump
}

# mask_secrets hides credentials a log line may carry: the user and
# password of any URL (kagent's controller logs its configuration,
# database URL included, at start), a bearer token, and the value of a
# password, token or secret field, as name=value, name: value or a JSON
# key ("name":"value"); names ending in _key, -key, _secret or -secret
# count, ordinary words do not. Known limit: a URL password holding an
# unencoded "/" is not matched by the URL pattern.
mask_secrets() {
  sed -E -e 's#([A-Za-z][A-Za-z0-9+.-]*://)[^@/[:space:]]+@#\1***@#g' \
    -e 's#(bearer[[:space:]]+)[^[:space:]",}]+#\1***#gI' \
    -e 's#((password|passwd|token|apikey|secret|[A-Za-z0-9]+[_-](secret|key))"?[[:space:]]*[=:][[:space:]]*"?)[^[:space:]&,"}]+#\1***#gI'
}

# dump_lines is how the dump prints a log: masked first, then cut, so that
# a cut never splits a credential out of the mask's reach.
dump_lines() { mask_secrets | cut -c1-400; }

# mask_test checks the dump's pipe on sample lines: no credential
# survives, a line longer than the cut included, and a line without one is
# left as it is.
mask_test() {
  local in out pad
  pad="$(printf '%380s' '' | tr ' ' x)"
  in="config {Url:postgres://user:s3cr3t@db:5432/postgres}
proxy https://bob:hunter2@proxy.example:8080
PASSWORD=s3cr3t other=1
password: s3cr3t
api_key=abc123 token=xyz789
{\"password\":\"s3cr3t\",\"token\": \"xyz789\",\"client_secret\":\"cs123\"}
Authorization: Bearer eyJhbGciOi.payload.sig
{\"authorization\":\"Bearer eyJhbGciOi.payload.sig\"}
api-key: abc123 access_key=abc123 AWS_SECRET_ACCESS_KEY=abc123
${pad}postgres://user:s3cr3t@db:5432/postgres
plain line http://host/path with a key and a secret word"
  out="$(dump_lines <<<"$in")"
  if grep -qE 's3cr3t|hunter2|bob:|user:|abc123|xyz789|cs123|eyJhbGciOi' <<<"$out"; then
    echo "mask_test: a credential survived:"
    grep -E 's3cr3t|hunter2|bob:|user:|abc123|xyz789|cs123|eyJhbGciOi' <<<"$out" | cut -c1-120
    return 1
  fi
  grep -qx 'plain line http://host/path with a key and a secret word' <<<"$out" || { echo "mask_test: a line without a credential changed"; return 1; }
  echo "mask_test: ok"
}

# not_ready_dump says why a pod is not Ready, for every pod of the release
# and engine namespaces with a container not Ready: its containers' state
# and last termination (reason, exit code, times), its events, and its
# containers' previous and current logs, 60 lines each, masked.
not_ready_dump() {
  local ns pod
  for ns in "$NS" kagent "$GRAFANA_NS"; do
    for pod in $(kubectl get pods -n "$ns" --no-headers 2>/dev/null | awk '{split($2, r, "/"); if (r[1] != r[2] && $3 != "Completed") print $1}'); do
      echo "=== ${ns}/${pod} not Ready"
      # Grafana's pod in full: its probes, limits and restarts. Its
      # environment shows Secret references, never their values.
      if [[ "$ns" == "$GRAFANA_NS" ]]; then
        kubectl describe pod -n "$ns" "$pod" 2>&1 | dump_lines || true
      fi
      kubectl get pod -n "$ns" "$pod" -o jsonpath='{range .status.containerStatuses[*]}{.name}: ready={.ready} restarts={.restartCount} state={.state} last={.lastState}{"\n"}{end}' 2>/dev/null | mask_secrets || true
      kubectl get events -n "$ns" --field-selector "involvedObject.name=${pod}" -o jsonpath='{range .items[*]}{.lastTimestamp} {.reason}: {.message}{"\n"}{end}' 2>/dev/null | tail -15 | mask_secrets || true
      local c
      for c in $(kubectl get pod -n "$ns" "$pod" -o jsonpath='{.spec.containers[*].name}' 2>/dev/null); do
        echo "--- ${c}, previous logs"
        kubectl logs -n "$ns" "$pod" -c "$c" --previous --tail=60 2>&1 | dump_lines || true
        echo "--- ${c}, current logs"
        kubectl logs -n "$ns" "$pod" -c "$c" --tail=60 2>&1 | dump_lines || true
      done
    done
  done
  # A Deployment whose pod was never created (quota, admission, an image
  # never pulled) shows only in its namespace's events.
  echo "=== ${GRAFANA_NS} events"
  kubectl get events -n "$GRAFANA_NS" --sort-by=.lastTimestamp -o jsonpath='{range .items[*]}{.lastTimestamp} {.involvedObject.kind}/{.involvedObject.name} {.reason}: {.message}{"\n"}{end}' 2>&1 | tail -30 | dump_lines || true
}

down() {
  k3d cluster delete "$CLUSTER"
  rm -f "$KUBECONFIG"
}

# The checks each phase runs. The chart-smoke workflow splits them over two
# parallel jobs: job-a (install, then the check list) and job-b (install,
# the fixtures, the upgrade, the check list again, the customer connector
# and the front). Together they run every check of all.
CHECKS_INSTALL=373 CHECKS_UPGRADE=373 CHECKS_URL=7 CHECKS_CLUSTER=5 CHECKS_ROPE=39
CHECKS_JOB_A=$CHECKS_INSTALL
CHECKS_JOB_B=$((CHECKS_UPGRADE + CHECKS_URL + CHECKS_CLUSTER + CHECKS_ROPE))
CHECKS_ALL=$((CHECKS_INSTALL + CHECKS_UPGRADE + CHECKS_URL + CHECKS_CLUSTER + CHECKS_ROPE))
split_total() { # JOB COUNT
  echo "checks: ${2} in ${1}, $((CHECKS_JOB_A + CHECKS_JOB_B)) in job-a and job-b together, ${CHECKS_ALL} in all"
  [[ $((CHECKS_JOB_A + CHECKS_JOB_B)) -eq "$CHECKS_ALL" ]]
}

case "${1:-all}" in
  up) up ;;
  install) CHECKS_EXPECTED=$CHECKS_INSTALL install ;;
  fixtures) install_charts; upgrade_fixtures ;;
  upgrade) CHECKS_EXPECTED=$CHECKS_UPGRADE upgrade ;;
  status) status ;;
  mask-test) mask_test ;;
  down) down ;;
  cluster) CHECKS_EXPECTED=$CHECKS_CLUSTER cluster_chart ;;
  url) CHECKS_EXPECTED=$CHECKS_URL url_connector ;;
  rope) CHECKS_EXPECTED=$CHECKS_ROPE rope_gateway ;;
  job-a) mask_test; up; CHECKS_EXPECTED=$CHECKS_INSTALL install; split_total job-a "$CHECKS_JOB_A" ;;
  job-b) mask_test; up; install_charts; upgrade_fixtures; CHECKS_EXPECTED=$CHECKS_UPGRADE upgrade; CHECKS_EXPECTED=$CHECKS_URL url_connector; CHECKS_EXPECTED=$CHECKS_CLUSTER cluster_chart; CHECKS_EXPECTED=$CHECKS_ROPE rope_gateway; split_total job-b "$CHECKS_JOB_B" ;;
  all) mask_test; up; CHECKS_EXPECTED=$CHECKS_INSTALL install; CHECKS_EXPECTED=$CHECKS_UPGRADE upgrade; CHECKS_EXPECTED=$CHECKS_URL url_connector; CHECKS_EXPECTED=$CHECKS_CLUSTER cluster_chart; CHECKS_EXPECTED=$CHECKS_ROPE rope_gateway ;;
  *) echo "usage: $0 [up|install|fixtures|upgrade|url|cluster|rope|job-a|job-b|status|mask-test|down|all]"; exit 2 ;;
esac
