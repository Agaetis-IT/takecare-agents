#!/bin/sh
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# A fake docker, k3d, helm and cosign for the training tests, by the name
# it is called with. It logs each call, its environment and the kubeconfig
# it was given in the directory fake beside itself, and answers from files
# there: the training gives it no variable of the test's own.
set -eu
tool="$(basename "$0")"
d="$(dirname "$0")/fake"
echo "${tool} $*" >>"${d}/calls"
{ echo "== ${tool} $*"; env; } >>"${d}/env"
if [ -n "${KUBECONFIG:-}" ]; then
  { echo "== ${tool} $*"; ls -ld "$(dirname "$KUBECONFIG")" "$KUBECONFIG"; cat "$KUBECONFIG"; } >>"${d}/kubeconfigs"
fi
# docker gets its endpoint first.
if [ "${tool} ${1:-}" = "docker --host" ]; then shift 2; fi
# fail TOOL-SUBCOMMAND: the test makes this call fail.
[ ! -f "${d}/fail-${tool}-${1:-}" ] || { printf '%s failed on purpose\ntakecare: a \033[2Jsecond line\rand a third\n' "${tool}" >&2; exit 1; }

case "${tool} ${1:-} ${2:-}" in
  "docker info "*) cat "${d}/docker-mem" 2>/dev/null || echo 8589934592 ;;
  "docker context inspect")
    if [ -f "${d}/context" ]; then cat "${d}/context"; exit 0; fi
    echo '[{"Name":"default","Endpoints":{"docker":{"Host":"unix:///var/run/docker.sock"}}}]'
    ;;
  "docker ps "*) cat "${d}/nodes" 2>/dev/null || true ;;
  "k3d version "*) echo "k3d version $(cat "${d}/k3d-version" 2>/dev/null || echo v5.9.0)"; echo "k3s version v1.36.5-k3s1 (default)" ;;
  "k3d cluster create")
    # create-fails: k3d fails and removes what it made.
    if [ -f "${d}/create-fails" ]; then echo "no space left" >&2; exit 1; fi
    token="" lb="" prev=""
    for a in "$@"; do
      if [ "$prev" = "--runtime-label" ]; then
        v="${a#*=}"
        case "$v" in *@loadbalancer) lb="${v%%@*}" ;; *) token="${v%%@*}" ;; esac
      fi
      prev="$a"
    done
    {
      printf 'k3d-%s-server-0\trunning\tserver\t%s\t\tk3d\n' "$3" "$token"
      printf 'k3d-%s-agent-0\trunning\tagent\t%s\t\tk3d\n' "$3" "$token"
      printf 'k3d-%s-serverlb\trunning\tloadbalancer\t%s\t80/tcp, 127.0.0.1:%s->6443/tcp\tk3d\n' "$3" "$lb" "$(cat "${d}/port")"
      # create-more: containers someone else adds meanwhile.
      cat "${d}/create-more" 2>/dev/null || true
    } >"${d}/nodes"
    # create-nodes: someone else's containers under that name instead.
    if [ -f "${d}/create-nodes" ]; then cp "${d}/create-nodes" "${d}/nodes"; fi
    ;;
  "k3d cluster start")
    awk -F '\t' -v port="$(cat "${d}/port")" 'BEGIN { OFS = FS } { $2 = "running"; if ($3 == "loadbalancer") $5 = "127.0.0.1:" port "->6443/tcp"; print }' "${d}/nodes" >"${d}/nodes.new"
    mv "${d}/nodes.new" "${d}/nodes"
    ;;
  "k3d cluster delete")
    rm -f "${d}/nodes"
    # on-delete: what someone else does meanwhile.
    if [ -f "${d}/on-delete" ]; then sh "${d}/on-delete"; fi
    # As k3d v5.9.0: the cluster's entries leave the default kubeconfig,
    # which is written back with another current context.
    kube="${KUBECONFIG:-${HOME:-/nonexistent}/.kube/config}"
    if [ -f "$kube" ]; then
      left="$(grep -v "k3d-$3" "$kube" || true)"
      printf '%s\ncurrent-context: ""\n' "$left" >"$kube"
    fi
    ;;
  "k3d kubeconfig write")
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--output" ]; then cat "${d}/kubeconfig" >"$a"; fi
      prev="$a"
    done
    ;;
  "helm version "*) cat "${d}/helm-version" 2>/dev/null || echo "v4.3.3+g0123abc" ;;
  "helm pull "*)
    chart="$(basename "$2")"
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--untardir" ]; then mkdir -p "${a}/${chart}" && touch "${a}/${chart}/values-demo.yaml"; fi
      prev="$a"
    done
    echo "Pulled: ghcr.io/agaetis-it/charts/${chart}:x"
    echo "Digest: $(cat "${d}/digest-${chart}")" >&2
    ;;
  "helm status "*)
    if [ ! -f "${d}/release-$2" ]; then echo "release: not found" >&2; exit 1; fi
    status="$(cat "${d}/release-$2")"
    echo '{"name":"'"$2"'","info":{"status":"'"${status:-deployed}"'"}}'
    ;;
  "helm upgrade --install")
    # helm-hang: the install hangs, its release pending, as a real one
    # waiting for its pods; on an interrupt it records the release failed
    # and ends, as helm does. Killed, it leaves the release pending.
    if [ -f "${d}/helm-hang" ]; then
      echo pending-install >"${d}/release-$3"
      trap 'echo failed >"${d}/release-$3"; touch "${d}/helm-interrupted"; kill "$pid" 2>/dev/null; exit 1' INT
      sleep 30 >/dev/null 2>&1 &
      pid=$!
      touch "${d}/helm-started"
      wait "$pid" || true
      exit 0
    fi
    echo deployed >"${d}/release-$3"
    ;;
  "cosign version "*) echo "  ______   ______        _______."; echo "GitVersion:    $(cat "${d}/cosign-version" 2>/dev/null || echo v3.1.6)" ;;
  "cosign verify "*)
    for ref; do :; done
    if [ -f "${d}/cosign-empty" ]; then echo "[]"; exit 0; fi
    if [ -f "${d}/cosign-payload" ]; then sed "s|@DIGEST@|${ref#*@}|g" "${d}/cosign-payload"; exit 0; fi
    if grep -qxF "${ref%@*}" "${d}/cosign-bad" 2>/dev/null; then echo "no matching signatures" >&2; exit 1; fi
    echo '[{"critical":{"image":{"docker-manifest-digest":"'"${ref#*@}"'"}}}]'
    ;;
  *) echo "fake: unexpected call: ${tool} $*" >&2; exit 3 ;;
esac
