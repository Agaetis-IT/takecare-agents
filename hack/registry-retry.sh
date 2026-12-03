#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Runs one registry call of the release (a helm push, a digest read) at most
# three times, for the registry's read-after-write races: the v0.6.1 release
# lost a chart push to ghcr answering "not found" for a manifest it had just
# accepted, when helm (oras-go) read it back by digest to tag it.
#
#   hack/registry-retry.sh [--same-file FILE] LABEL COMMAND [ARG...]
#
# Each failure is printed on stderr with its output, then the call waits
# RETRY_PAUSES seconds (two pauses, "10 30" by default) and runs again. The
# successful attempt's stdout and stderr are passed through as they are; after
# the third failure the script exits 1. With --same-file, FILE's sha256 is
# recorded before the first attempt and checked before each retry: a retry
# only ever sends the very package the first attempt sent. Nothing is deleted
# or untagged here: whether a version may be pushed at all is decided once,
# before any push, by the release's "refuse to replace a published version".
set -euo pipefail

usage() { echo "usage: $0 [--same-file FILE] LABEL COMMAND [ARG...]" >&2; exit 2; }
sum() { shasum -a 256 "$1" | cut -d' ' -f1; }

file=""
if [[ "${1:-}" == "--same-file" ]]; then
  [[ $# -ge 2 ]] || usage
  file="$2"
  shift 2
fi
[[ $# -ge 2 ]] || usage
label="$1"
shift

read -r -a pauses <<<"${RETRY_PAUSES:-10 30}"
if [[ "${#pauses[@]}" -ne 2 ]]; then
  echo "RETRY_PAUSES must hold two pauses in seconds, got '${RETRY_PAUSES:-}'" >&2
  exit 2
fi
for p in "${pauses[@]}"; do
  [[ "$p" =~ ^[0-9]+$ ]] || { echo "RETRY_PAUSES must hold whole seconds, got '${p}'" >&2; exit 2; }
done

want=""
if [[ -n "$file" ]]; then
  [[ -f "$file" ]] || { echo "${label}: ${file} does not exist" >&2; exit 1; }
  want="$(sum "$file")"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
attempts=$((${#pauses[@]} + 1))
for ((n = 1; n <= attempts; n++)); do
  if [[ -n "$want" && "$(sum "$file")" != "$want" ]]; then
    echo "${label}: ${file} changed since the first attempt: not sending another package" >&2
    exit 1
  fi
  if "$@" >"$tmp/out" 2>"$tmp/err"; then
    cat "$tmp/out"
    cat "$tmp/err" >&2
    exit 0
  else
    rc=$?
  fi
  {
    echo "${label}: attempt ${n}/${attempts} failed (exit ${rc}):"
    cat "$tmp/out" "$tmp/err"
  } >&2
  if ((n < attempts)); then
    echo "${label}: retrying in ${pauses[n - 1]}s" >&2
    sleep "${pauses[n - 1]}"
  fi
done
echo "${label}: failed ${attempts} times, giving up" >&2
exit 1
