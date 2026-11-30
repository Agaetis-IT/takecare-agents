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
#
# Keys are P-256 on a named curve, made with `openssl ecparam -genkey`:
# LibreSSL (macOS /usr/bin/openssl) writes `req -newkey ec` keys with
# explicit curve parameters, which Go's crypto/x509, and so kubectl,
# refuses ("x509: invalid ECDSA parameters"). A key left by such a run is
# made again, and a key that is still not on the named curve stops here.
# Certificates are signed with SHA-256 explicitly: LibreSSL's `x509 -req`
# signs ECDSA with SHA-1 by default, which Go refuses ("x509: cannot verify
# signature: insecure algorithm"). A certificate left by such a run is made
# again, and one still not on SHA-256 stops here.
# Usage: hack/demo-forge.sh DIR NAMESPACE [CONFIGMAP]
set -euo pipefail

DIR="${1:?usage: $0 DIR NAMESPACE [CONFIGMAP]}"
NS="${2:?usage: $0 DIR NAMESPACE [CONFIGMAP]}"
CONFIGMAP="${3:-}"
HOST="takecare-fake-forge.${NS}.svc"
# The fake forge's token keys (internal/fakeforge Repositories).
KEYS=(github-platform gitlab-platform github-sandbox)

# named KEY: KEY is an EC private key on the named curve P-256.
named() {
  local text
  text="$(openssl pkey -in "$1" -noout -text 2>/dev/null)" || return 1
  [[ "$text" == *"ASN1 OID: prime256v1"* && "$text" != *"Field Type"* ]]
}

# sha256 CERT: CERT is signed with ECDSA and SHA-256.
sha256() {
  local text
  text="$(openssl x509 -in "$1" -noout -text 2>/dev/null)" || return 1
  [[ "$text" == *"Signature Algorithm: ecdsa-with-SHA256"* ]]
}

mkdir -p "${DIR}/tokens"
(
  cd "$DIR"
  if [[ ! -s ca.crt || ! -s ca.key ]] || ! named ca.key || ! sha256 ca.crt; then
    openssl ecparam -name prime256v1 -genkey -noout -out ca.key
    openssl req -x509 -new -key ca.key -days 30 -sha256 -subj /CN=takecare-demo-ca -out ca.crt
  fi
  if [[ ! -s forge.crt || ! -s forge.key ]] || ! named forge.key || ! sha256 forge.crt || ! openssl x509 -in forge.crt -noout -checkend 86400 >/dev/null ||
    ! openssl verify -CAfile ca.crt forge.crt >/dev/null; then
    openssl ecparam -name prime256v1 -genkey -noout -out forge.key
    openssl req -new -key forge.key -subj "/CN=${HOST}" -out forge.csr
    printf 'subjectAltName=DNS:%s,DNS:%s.cluster.local\nextendedKeyUsage=serverAuth\n' "$HOST" "$HOST" >forge.ext
    openssl x509 -req -in forge.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 7 -sha256 -extfile forge.ext -out forge.crt
  fi
  for k in "${KEYS[@]}"; do
    [[ -s "tokens/${k}" ]] || openssl rand -hex 16 >"tokens/${k}"
  done
) >/dev/null 2>&1 || { echo "demo-forge: openssl failed to make the fake forge's CA, certificate or tokens in ${DIR}" >&2; exit 1; }
for key in ca.key forge.key; do
  named "${DIR}/${key}" || {
    echo "demo-forge: ${DIR}/${key} is not a P-256 key on a named curve, which kubectl requires ($(openssl version 2>&1)); remove ${DIR} and run again" >&2
    exit 1
  }
done
for crt in ca.crt forge.crt; do
  sha256 "${DIR}/${crt}" || {
    echo "demo-forge: ${DIR}/${crt} is not signed with ecdsa-with-SHA256, which Go requires ($(openssl version 2>&1)); remove ${DIR} and run again" >&2
    exit 1
  }
done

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
