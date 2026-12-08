#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# pisteur-bench-paths.sh BASE [HEAD] says whether the Pisteur's bench must
# run for the changes from BASE to HEAD (default HEAD): it prints
# bench=true when they touch the Pisteur, its catalogue, its fixtures, what
# it reads through (the kubernetes add-on's templates, the MCP client's
# gate), the pins or the job itself, and bench=false otherwise, a line for
# $GITHUB_OUTPUT. The pisteur-bench workflow runs it on every pull request,
# so that its job always reports and can be a required check (spec 17 §13).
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
inputs+='|^(hack/versions\.env|hack/pisteur-bench\.sh|hack/pisteur-bench-paths\.sh|\.github/workflows/pisteur-bench\.yaml)$'
if grep -qE "$inputs" <<<"$changed"; then
  echo "pisteur-bench-paths: the Pisteur, its catalogue, a fixture, the kubernetes add-on or a pin changed: run" >&2
  echo bench=true
else
  echo "pisteur-bench-paths: nothing the Pisteur's bench reads changed: nothing to run" >&2
  echo bench=false
fi
