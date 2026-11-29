#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The fake forge's run-time material (spec 12 §16): a CA (kept when DIR
# already holds one), the fake forge's certificate signed by it, and one
# random placeholder token per repository of the fake forge, all made here
# and never committed. It writes the Secrets takecare-fake-forge-tls and
# takecare-fake-forge-tokens in NAMESPACE, and, when CONFIGMAP is given,
# the CA as the ConfigMap the chart's global.caBundle names.
# Usage: hack/demo-forge.sh DIR NAMESPACE [CONFIGMAP]
set -euo pipefail

DIR="${1:?usage: $0 DIR NAMESPACE [CONFIGMAP]}"
NS="${2:?usage: $0 DIR NAMESPACE [CONFIGMAP]}"
CONFIGMAP="${3:-}"
HOST="takecare-fake-forge.${NS}.svc"
# The fake forge's token keys (internal/fakeforge Repositories).
KEYS=(github-platform gitlab-platform github-sandbox)

mkdir -p "${DIR}/tokens"
(
  cd "$DIR"
  if [[ ! -s ca.crt || ! -s ca.key ]]; then
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj /CN=takecare-demo-ca -keyout ca.key -out ca.crt
  fi
  if [[ ! -s forge.crt ]] || ! openssl x509 -in forge.crt -noout -checkend 86400 >/dev/null || ! openssl verify -CAfile ca.crt forge.crt >/dev/null; then
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=${HOST}" -keyout forge.key -out forge.csr
    printf 'subjectAltName=DNS:%s,DNS:%s.cluster.local\nextendedKeyUsage=serverAuth\n' "$HOST" "$HOST" >forge.ext
    openssl x509 -req -in forge.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 7 -extfile forge.ext -out forge.crt
  fi
  for k in "${KEYS[@]}"; do
    [[ -s "tokens/${k}" ]] || openssl rand -hex 16 >"tokens/${k}"
  done
) >/dev/null 2>&1 || { echo "demo-forge: openssl failed to make the fake forge's CA, certificate or tokens in ${DIR}" >&2; exit 1; }

kubectl get namespace "$NS" >/dev/null 2>&1 || kubectl create namespace "$NS" >/dev/null
kubectl -n "$NS" create secret tls takecare-fake-forge-tls --cert="${DIR}/forge.crt" --key="${DIR}/forge.key" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
args=()
for k in "${KEYS[@]}"; do
  args+=("--from-file=${k}=${DIR}/tokens/${k}")
done
kubectl -n "$NS" create secret generic takecare-fake-forge-tokens "${args[@]}" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
if [[ -n "$CONFIGMAP" ]]; then
  kubectl -n "$NS" create configmap "$CONFIGMAP" --from-file=ca.crt="${DIR}/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
fi
