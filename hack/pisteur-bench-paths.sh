#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# pisteur-bench-paths.sh BASE [HEAD] says whether the Pisteur's bench runs
# on a pull request, for the changes from BASE to HEAD (default HEAD): it
# prints bench=true when they touch the Pisteur itself, its catalogue, its
# fixtures, what it reads through (the kubernetes add-on's templates, the
# MCP client's gate), the engine's templates (GW-01's healthy pass rests
# on them), the pins or the job itself, and bench=false
# otherwise, a line for $GITHUB_OUTPUT.
#
# The list is narrow on purpose: an early signal for who changes the
# Pisteur, not a gate. The bench's result depends on the whole product
# (both charts, the operator, every add-on), and no list of paths covers
# that: the whole run at each release candidate does (spec 17 §13,
# docs/release.md). A change this list misses is therefore benched at the
# next release candidate, not on its pull request.
#
# It fails, instead of saying there is nothing to run, when it cannot tell:
# no base, a diff that fails, or no changed file at all. Renames count as a
# deletion and an addition (--no-renames), so that a file moved out of the
# watched paths still asks for a run.
set -euo pipefail

base="${1:-}"
head="${2:-HEAD}"
if [[ -z "$base" ]]; then
  echo "pisteur-bench-paths: no diff base given" >&2
  exit 2
fi

# The list is read on its own, so that a failed diff stops here.
changed="$(git diff --no-renames --name-only "$base" "$head")"
if [[ -z "$changed" ]]; then
  echo "pisteur-bench-paths: no file changed from ${base} to ${head}: cannot tell" >&2
  exit 1
fi

inputs='^(internal/pisteur|internal/controller/pisteur|test/pisteur)/'
inputs+='|^(api/v1alpha1/takecarepisteur_types\.go|internal/mcp/pisteur\.go|test/fakeslack/addon\.go)$'
inputs+='|^charts/takecare/templates/addons/(kubernetes\.yaml|_[^/]*)$'
inputs+='|^charts/takecare/templates/engine/'
inputs+='|^(hack/versions\.env|hack/pisteur-bench\.sh|hack/pisteur-bench-paths\.sh|\.github/workflows/pisteur-bench\.yaml)$'
if grep -qE "$inputs" <<<"$changed"; then
  echo "pisteur-bench-paths: the Pisteur, its catalogue, a fixture, the kubernetes add-on or a pin changed: run" >&2
  echo bench=true
else
  echo "pisteur-bench-paths: the Pisteur itself did not change: nothing to run (the release candidate's run covers the rest)" >&2
  echo bench=false
fi
