#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/demo-forge.sh, the fake forge's run-time material, with each
# openssl this machine has (the PATH's, and macOS /usr/bin/openssl, which
# is LibreSSL): kubectl is stubbed except `create secret tls`, which runs
# the real kubectl client-side (--dry-run=client) so that Go parses the
# key and the certificate as it does at demo-up. Covered: a fresh
# directory; a directory left with keys on explicit curve parameters
# (what LibreSSL's `req -newkey ec` wrote) and certificates signed with
# SHA-1 (LibreSSL's default digest for ECDSA, which Go refuses), made
# again; and an openssl that only writes explicit parameters, refused
# with a clear message. Both certificates must be signed with
# ecdsa-with-SHA256.
# No cluster is touched.
# The stubs' bodies are single-quoted on purpose: they expand when a stub runs.
# shellcheck disable=SC2016
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
script="${root}/hack/demo-forge.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failed=0 checked=0

real_kubectl="$(command -v kubectl || true)"
[[ -n "$real_kubectl" ]] || { echo "FAIL  no kubectl on the PATH: the key cannot be parsed as demo-up does" >&2; exit 1; }

# The openssl binaries to try, one per distinct version.
ossl=() seen=""
for o in "$(command -v openssl || true)" /usr/bin/openssl; do
  [[ -n "$o" && -x "$o" ]] || continue
  v="$("$o" version)"
  [[ "$seen" != *"|${v}|"* ]] || continue
  seen+="|${v}|"
  ossl+=("$o")
done
((${#ossl[@]} > 0)) || { echo "FAIL  no openssl found" >&2; exit 1; }

# stubs DIR OPENSSL [explicit]: an openssl that runs OPENSSL (adding
# -param_enc explicit to ecparam when asked) and a kubectl that renders
# the TLS Secret with the real kubectl and accepts everything else.
stubs() {
  mkdir -p "$1"
  printf '#!/usr/bin/env bash\nif [[ "%s" == explicit && "$1" == ecparam ]]; then exec "%s" "$@" -param_enc explicit; fi\nexec "%s" "$@"\n' \
    "${3:-}" "$2" "$2" >"$1/openssl"
  printf '#!/usr/bin/env bash\ncase " $* " in\n*" create secret tls "*) exec "%s" "$@" ;;\n*" apply -f - "*) cat >>"$KUBECTL_LOG" ;;\nesac\nexit 0\n' \
    "$real_kubectl" >"$1/kubectl"
  chmod +x "$1/openssl" "$1/kubectl"
}

# run NAME DIR STUBS: runs the script; sets rc and out.
run() {
  rc=0
  : >"${work}/applied"
  out="$(PATH="$3:${PATH}" KUBECONFIG="${work}/no-cluster" KUBECTL_LOG="${work}/applied" "$script" "$2" takecare-demo takecare-ca 2>&1)" || rc=$?
}

# ok NAME DIR: the run passed, the TLS Secret was rendered by the real
# kubectl, both keys are on the named curve and both certificates are
# signed with ECDSA and SHA-256.
ok() {
  checked=$((checked + 1))
  local t
  if [[ "$rc" != 0 ]]; then
    printf 'FAIL  %s: exit %s\n%s\n' "$1" "$rc" "$out"; failed=1; return
  fi
  if ! grep -q 'name: takecare-fake-forge-tls' "${work}/applied" || ! grep -q 'type: kubernetes.io/tls' "${work}/applied"; then
    printf 'FAIL  %s: the TLS Secret was not rendered\n' "$1"; failed=1; return
  fi
  for k in ca.key forge.key; do
    t="$(openssl pkey -in "$2/$k" -noout -text 2>&1)"
    if [[ "$t" != *"ASN1 OID: prime256v1"* || "$t" == *"Field Type"* ]]; then
      printf 'FAIL  %s: %s is not on the named curve\n' "$1" "$k"; failed=1; return
    fi
  done
  for c in ca.crt forge.crt; do
    t="$(openssl x509 -in "$2/$c" -noout -text 2>&1)"
    if [[ "$t" != *"Signature Algorithm: ecdsa-with-SHA256"* ]]; then
      printf 'FAIL  %s: %s is not signed with ecdsa-with-SHA256:\n%s\n' "$1" "$c" "$(grep -m1 'Signature Algorithm' <<<"$t")"; failed=1; return
    fi
  done
  echo "PASS  $1"
}

for o in "${ossl[@]}"; do
  v="$("$o" version)"
  s="${work}/stubs-$RANDOM"
  stubs "$s" "$o"

  d="${work}/fresh-$RANDOM"
  run fresh "$d" "$s"
  ok "${v}: a fresh directory" "$d"

  # A directory a LibreSSL run left: keys on explicit parameters,
  # certificates signed with SHA-1.
  d="${work}/stale-$RANDOM"
  mkdir -p "$d"
  "$o" ecparam -name prime256v1 -genkey -noout -param_enc explicit -out "$d/ca.key"
  "$o" req -x509 -new -key "$d/ca.key" -days 30 -sha1 -subj /CN=old-ca -out "$d/ca.crt" 2>/dev/null
  "$o" ecparam -name prime256v1 -genkey -noout -param_enc explicit -out "$d/forge.key"
  "$o" req -new -key "$d/forge.key" -subj /CN=old -out "$d/forge.csr" 2>/dev/null
  "$o" x509 -req -in "$d/forge.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 7 -sha1 -out "$d/forge.crt" 2>/dev/null
  run stale "$d" "$s"
  ok "${v}: keys on explicit parameters are made again" "$d"

  # A directory a LibreSSL run left after the named-curve fix: named
  # keys, certificates signed with SHA-1.
  d="${work}/sha1-$RANDOM"
  mkdir -p "$d"
  "$o" ecparam -name prime256v1 -genkey -noout -out "$d/ca.key"
  "$o" req -x509 -new -key "$d/ca.key" -days 30 -sha1 -subj /CN=old-ca -out "$d/ca.crt" 2>/dev/null
  "$o" ecparam -name prime256v1 -genkey -noout -out "$d/forge.key"
  "$o" req -new -key "$d/forge.key" -subj /CN=old -out "$d/forge.csr" 2>/dev/null
  "$o" x509 -req -in "$d/forge.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 7 -sha1 -out "$d/forge.crt" 2>/dev/null
  run sha1 "$d" "$s"
  ok "${v}: certificates signed with SHA-1 are made again" "$d"

  # An openssl that writes only explicit parameters: a clear refusal.
  checked=$((checked + 1))
  e="${work}/explicit-$RANDOM"
  stubs "$e" "$o" explicit
  d="${work}/refused-$RANDOM"
  run refused "$d" "$e"
  if [[ "$rc" == 0 ]]; then
    printf 'FAIL  %s: explicit parameters were accepted\n' "${v}: refusal"; failed=1
  elif [[ "$out" != *"is not a P-256 key on a named curve"* ]]; then
    printf 'FAIL  %s: no clear message in\n%s\n' "${v}: refusal" "$out"; failed=1
  elif [[ -s "${work}/applied" ]]; then
    printf 'FAIL  %s: something was applied after the refusal\n' "${v}: refusal"; failed=1
  else
    echo "PASS  ${v}: an openssl writing explicit parameters is refused"
  fi
done

((checked > 0)) || { echo "FAIL  nothing was checked" >&2; exit 1; }
exit "$failed"
