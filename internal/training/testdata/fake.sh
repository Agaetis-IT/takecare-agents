#!/bin/sh
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# A fake docker, k3d, helm and cosign for the training tests, by the name
# it is called with. It logs each call and its environment in FAKE_DIR, and
# answers from files there.
set -eu
tool="$(basename "$0")"
d="${FAKE_DIR:?}"
echo "${tool} $*" >>"${d}/calls"
env >>"${d}/env"
# fail TOOL-SUBCOMMAND: the test makes this call fail.
[ ! -f "${d}/fail-${tool}-${1:-}" ] || { echo "${tool} failed on purpose" >&2; exit 1; }

case "${tool} ${1:-} ${2:-}" in
  "docker info "*) cat "${d}/docker-mem" 2>/dev/null || echo 8589934592 ;;
  "docker ps "*) cat "${d}/nodes" 2>/dev/null || true ;;
  "k3d version "*) echo "k3d version $(cat "${d}/k3d-version" 2>/dev/null || echo v5.9.0)"; echo "k3s version v1.36.5-k3s1 (default)" ;;
  "k3d cluster create")
    token=""
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--runtime-label" ]; then token="${a#*=}"; token="${token%%@*}"; fi
      prev="$a"
    done
    printf 'k3d-%s-server-0\tserver\t%s\nk3d-%s-agent-0\tagent\t%s\nk3d-%s-serverlb\tloadbalancer\t\n' "$3" "$token" "$3" "$token" "$3" >"${d}/nodes"
    ;;
  "k3d cluster delete") rm -f "${d}/nodes" ;;
  "k3d kubeconfig write")
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--output" ]; then echo "apiVersion: v1" >"$a"; fi
      prev="$a"
    done
    ;;
  "helm version "*) cat "${d}/helm-version" 2>/dev/null || echo "v4.3.1+g0123abc" ;;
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
      sleep 30 >/dev/null 2>&1 </dev/null &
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
