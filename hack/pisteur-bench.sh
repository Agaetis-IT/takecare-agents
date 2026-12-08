#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The Pisteur's bench (spec 17 §13), on k3d, with no model: the Pisteur
# calls none, and the model's address the bench gives the platform names a
# Service that does not exist. Two healthy profiles, each swept twice with
# addons.kubernetes.readRBAC off, then on, must give no finding and exactly
# the blind spots of test/pisteur/healthy.yaml; on the demo profile, each
# fixture of test/pisteur/fixtures, applied alone, must give exactly its
# finding. The comparisons are the Go tests of test/pisteur (the
# pisteurbench tag); this script only brings the platform up.
#
# Never touches the user's kube context: the cluster is the demo's, with
# its kubeconfig under bin/ (hack/demo.sh). It needs a fresh cluster: make
# pisteur-bench-down first when one is left. Both profiles run even when
# the first fails, and the run fails if either did.
# Usage: hack/pisteur-bench.sh [run|demo|default|status|down]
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
BENCH_NS=pisteur-bench
OUT="${PWD}/bin/pisteur-bench"
export KUBECONFIG="${PWD}/bin/${CLUSTER}.kubeconfig"
HELM="${HELM:-bin/helm-${HELM_VERSION}}"
export HELM_REPOSITORY_CONFIG="${PWD}/bin/helm/repositories.yaml" HELM_REPOSITORY_CACHE="${PWD}/bin/helm/cache"
# Placeholders: no provider is ever called, and .env is not read.
export DEMO_IMAGES=build DEMO_NO_DOTENV=1 DEMO_VALUES=test/pisteur/values-demo.yaml
export TAKECARE_MODEL_API_KEY=pisteur-bench-placeholder
unset TAKECARE_SLACK_BOT_TOKEN

log() { printf '\033[1;34m==>\033[0m %s %s\n' "$(date +%H:%M:%S)" "$*"; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }

# ground creates the cluster and the bench's namespace: the chart renders
# the kubernetes add-on's Role into it, so it exists before the install.
ground() {
  ! k3d cluster list "$CLUSTER" >/dev/null 2>&1 || die "the k3d cluster ${CLUSTER} exists: make pisteur-bench-down first (the bench needs a fresh one)"
  hack/demo.sh cluster
  # The Docker Hub images, pulled once on the host (hack/preload-images.sh).
  hack/preload-images.sh pull
  hack/preload-images.sh import "$CLUSTER"
  kubectl create namespace "$BENCH_NS" >/dev/null
  mkdir -p "$OUT"
}

# fake_image builds the bench's own MCP server (test/fakeslack, Addon; the
# MCP-04 fixture's lying server) and imports it; prints its reference.
fake_image() {
  local tag ref build=(docker build)
  tag="$(fakes_tag)" || die "cannot compute the fake's tag"
  ref="${IMAGE_REGISTRY}/takecare-agents-fake-slack:${tag}"
  # In CI the layers come from the Actions cache, in the e2e's scope.
  if [[ -n "${ACTIONS_RUNTIME_TOKEN:-}" ]]; then
    build=(docker buildx build --load --cache-from "type=gha,scope=fake-slack" --cache-to "type=gha,mode=max,scope=fake-slack")
  fi
  "${build[@]}" --build-arg GO_BUILD_IMAGE="$GO_BUILD_IMAGE" --build-arg RUNTIME_IMAGE="$RUNTIME_IMAGE" \
    --build-arg GO_LICENSES_VERSION="$GO_LICENSES_VERSION" --build-arg COMPONENT=fake-slack \
    --label org.agaetis.takecare.local=true --label "org.agaetis.takecare.hash=${tag#local-}" -t "$ref" . >/dev/null \
    || die "building ${ref} failed"
  # Direct mode, as hack/preload-images.sh import explains.
  k3d image import --mode direct -c "$CLUSTER" "$ref" >/dev/null || die "k3d image import failed (${ref})"
  echo "$ref"
}

# guarded PID: waits for an install, stopped with its pod's events when an
# image cannot be pulled instead of the ten minutes of --wait.
guarded() {
  local pid="$1" watch_pid rc=0 watch_rc=0
  hack/preload-images.sh watch "$pid" &
  watch_pid=$!
  wait "$pid" || rc=$?
  wait "$watch_pid" || watch_rc=$?
  [[ "$rc" -eq 0 && "$watch_rc" -eq 0 ]] || die "the platform did not come up (install exit ${rc}, pull watch exit ${watch_rc})"
}

# bench PROFILE SETTING TESTS: the Go tests named, on the cluster as it is.
bench() {
  log "pisteur bench: ${3} on the ${1} profile, readRBAC ${2}"
  PISTEUR_BENCH_PROFILE="$1" PISTEUR_BENCH_READ_RBAC="$2" PISTEUR_BENCH_REGISTRY="$IMAGE_REGISTRY" \
    PISTEUR_BENCH_IMAGE_TAG="$(demo_tag)" PISTEUR_BENCH_FAKE_IMAGE="${FAKE_IMAGE:-none}" PISTEUR_BENCH_OUT="$OUT" \
    go test -count=1 -v -timeout 60m -tags pisteurbench -run "$3" ./test/pisteur/
}

# read_rbac_on turns the add-on's opt-in on, every other value kept, and
# waits for the add-on's ClusterRole to be bound.
read_rbac_on() {
  log "addons.kubernetes.readRBAC on"
  "$HELM" upgrade takecare charts/takecare -n "$NS" --reuse-values --set addons.kubernetes.readRBAC=true --wait --timeout 10m >/dev/null
  kubectl get clusterrolebinding takecare-addon-kubernetes-rbac >/dev/null
  kubectl -n "$NS" rollout status deployment/takecare-addon-kubernetes --timeout=180s >/dev/null
}

# demo: the demo profile, healthy with readRBAC off then on, then the
# fixtures and the capture of the kubernetes server's answers.
demo() {
  ground
  FAKE_IMAGE="$(fake_image)"
  hack/demo.sh up &
  guarded $!
  kubectl apply -f test/pisteur/base.yaml -f test/pisteur/pisteur-demo.yaml >/dev/null
  local rc=0
  bench demo off 'TestHealthy$' || rc=1
  read_rbac_on
  bench demo on 'TestHealthy$' || rc=1
  bench demo on 'TestFixtures$' || rc=1
  bench demo on 'TestCapture$' || rc=1
  return "$rc"
}

# default: the chart's defaults with test/pisteur/values-default.yaml, the
# images of this tree, and one Doc; healthy with readRBAC off then on.
default() {
  ground
  local tag
  tag="$(demo_tag)" || die "cannot compute the images' tag"
  # Built by the demo profile's run when it came first; built here otherwise.
  if ! docker image inspect "${IMAGE_REGISTRY}/takecare-agents-operator:${tag}" >/dev/null 2>&1; then
    log "building the images (${tag})"
    make docker-build VERSION="$tag" LOCAL_LABELS="--label org.agaetis.takecare.local=true --label org.agaetis.takecare.hash=${tag#local-}" >/dev/null \
      || die "make docker-build failed (${tag})"
  fi
  k3d image import --mode direct -c "$CLUSTER" "${IMAGE_REGISTRY}/takecare-agents-operator:${tag}" >/dev/null || die "k3d image import failed (${tag})"
  make helm chart-deps >/dev/null
  log "installing takecare-crds and takecare (the chart's defaults, test/pisteur/values-default.yaml)"
  "$HELM" upgrade --install takecare-crds charts/takecare-crds -n "$NS" --create-namespace --set "image.tag=${tag}" --wait --timeout 5m >/dev/null
  printf '%s' "$TAKECARE_MODEL_API_KEY" | kubectl -n "$NS" create secret generic takecare-model \
    --from-file=apiKey=/dev/stdin --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  "$HELM" upgrade --install takecare charts/takecare -n "$NS" -f test/pisteur/values-default.yaml \
    --set "operator.image.tag=${tag}" --set "kagent.database.postgres.bundled.image.tag=${KAGENT_POSTGRES_TAG}" \
    --wait --timeout 10m >/dev/null &
  guarded $!
  kubectl apply -f test/pisteur/base.yaml -f test/pisteur/pisteur-default.yaml >/dev/null
  local rc=0
  bench default off 'TestHealthy$' || rc=1
  read_rbac_on
  bench default on 'TestHealthy$' || rc=1
  return "$rc"
}

# status prints what a failed run needs, for CI.
status() {
  kubectl get pods -A --field-selector=status.phase!=Running,status.phase!=Succeeded || true
  kubectl get takecare -A || true
  kubectl get takecarepisteur main -o yaml || true
  kubectl -n "$NS" get takecareconnectors -o wide || true
  kubectl -n "$NS" logs deployment/takecare-operator --tail=300 || true
  kubectl -n "$NS" logs deployment/takecare-addon-kubernetes --tail=50 || true
  ls -l "$OUT" 2>/dev/null || true
}

down() { hack/demo.sh down; }

run() {
  local rc=0
  # A process each, so that a setup that dies fails its profile only, and
  # still stops at its first failed step (a function called on the left of
  # || would run on, bash turning set -e off there).
  "$0" demo || { rc=1; log "FAIL  the demo profile"; status; }
  down
  "$0" default || { rc=1; log "FAIL  the default profile"; status; }
  if [[ "$rc" -eq 0 ]]; then
    log "PASS  the Pisteur's bench: both profiles healthy, every fixture found"
  fi
  return "$rc"
}

case "${1:-run}" in
  run) run ;;
  demo) demo ;;
  default) default ;;
  status) status ;;
  down) down ;;
  *) echo "usage: $0 [run|demo|default|status|down]" >&2; exit 1 ;;
esac
