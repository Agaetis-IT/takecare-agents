#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks that `hack/demo.sh scenario` waits for the operator to handle its
# reset: the phase Ready it reads at first is the former scenario's. A copy
# of the script runs with kubectl stubbed, no cluster is touched.
# The stub's body is single-quoted on purpose: it expands when it runs.
# shellcheck disable=SC2016
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/repo/hack" "$work/repo/test/scenarios" "$work/stubs"
cp "$root/hack/demo.sh" "$root/hack/versions.env" "$root/hack/local-tags.sh" "$work/repo/hack/"
touch "$work/repo/test/scenarios/peak-ceiling.yaml"
command git -C "$work/repo" init -q

# The demo: Ready since an earlier reset, then, two reads after the new
# one, still resetting, then Ready. It answers the fields the script asks.
printf '%s\n' '#!/usr/bin/env bash' 'args="$*"' \
  'if [[ "$args" == *"annotate takecaredemo"* ]]; then a="${args#*reset=}"; echo "${a%% *}" >"$W/asked"; exit; fi' \
  '[[ "$args" == *" get takecaredemo "* ]] || exit 0' \
  'echo . >>"$W/reads"; n="$(wc -l <"$W/reads")" reset=1 phase=Ready' \
  '((n > 1)) && { reset="$(cat "$W/asked")" phase=Resetting; }' \
  '((n > 2)) && phase=Ready' \
  'args="${args//\{.status.lastHandled.reset\}/$reset}"; echo "${args##*jsonpath=}" | sed "s/{.status.phase}/$phase/"' >"$work/stubs/kubectl"
printf '%s\n' '#!/bin/sh' 'exit 0' >"$work/stubs/sleep"
chmod +x "$work/stubs/kubectl" "$work/stubs/sleep"

rc=0
out="$(cd "$work/repo" && PATH="$work/stubs:$PATH" W="$work" DEMO_NO_DOTENV=1 hack/demo.sh scenario peak-ceiling 2>&1)" || rc=$?
reads="$(wc -l <"$work/reads" | tr -d ' ')"
if [[ "$rc" != 0 || "$out" != *"the demo is Ready"* || "$reads" != 3 ]]; then
  printf 'FAIL  a new scenario waits for its own reset: exit %s after %s reads of the demo, want 0 after 3\n%s\n' "$rc" "$reads" "$out"
  exit 1
fi
echo "PASS  a new scenario waits for its own reset, not for the former scenario's Ready"
