#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# bench-plan.sh checks what a run of the bench workflow was asked and prints
# its plan, before any job can read the model key: two lines for
# $GITHUB_OUTPUT, series=<the matrix, a JSON list> and images=<pull|build>;
# the plan as a Markdown table goes to $GITHUB_STEP_SUMMARY (stderr without
# it). It spends nothing and holds no secret.
#
# It refuses, with exit 1:
#   - a series it does not know, named twice, or none;
#   - N outside 1 to 10;
#   - MAX_COST, the amount in USD the person who starts the run accepts for
#     the whole of it, missing or under the sum of the series' caps. The
#     series run on their own runners and cannot share a counter: the total
#     holds because the caps are given out before anything starts;
#   - a series whose script does not read BENCH_MAX_COST at this ref: its
#     cap would be ignored in silence;
#   - a tag whose charts do not name its version, or one of whose images is
#     not published (IMAGES_CHECK=0 skips the registry, for the test).
#
# A series' cap holds for N up to 5, and doubles above: about twice the
# dearest series of the committed reports (test/bench); the Coach has none
# yet, its cap is a guess.
#
# Environment: SERIES (space-separated), N, MAX_COST, REF_TYPE and REF_NAME
# (github.ref_type, github.ref_name).
# Usage: hack/bench-plan.sh
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

die() { printf 'bench-plan: %s\n' "$*" >&2; exit 1; }

# row ID: its cap in USD for N up to 5, the minutes its job may take, and
# its script.
row() {
  case "$1" in
    doc) echo "1.20 90 hack/bench-scenarios.sh" ;;
    intendant) echo "0.40 60 hack/bench-intendant.sh" ;;
    kine) echo "0.40 45 hack/bench-kine.sh" ;;
    mecano) echo "0.40 45 hack/bench-mecano.sh" ;;
    guide) echo "1.20 75 hack/bench-guide.sh" ;;
    coach) echo "1.00 130 hack/bench-coach.sh" ;;
    *) return 1 ;;
  esac
}

[[ "${N:-}" =~ ^([1-9]|10)$ ]] || die "n must be an integer from 1 to 10"
[[ "${MAX_COST:-}" =~ ^[0-9]+(\.[0-9]+)?$ ]] || die "max_cost must be an amount in USD, for example 4"
[[ "${SERIES:-}" =~ ^[a-z\ ]+$ ]] || die "series must be a space-separated list of doc, intendant, kine, mecano, guide, coach"
read -r -a ids <<<"$SERIES"
((${#ids[@]} > 0)) || die "no series named"

times=$(((N + 4) / 5))
plan='[]'
for id in "${ids[@]}"; do
  found="$(row "$id")" || die "unknown series '${id}': doc, intendant, kine, mecano, guide, coach"
  read -r cap minutes script <<<"$found"
  jq -e --arg id "$id" 'all(.[]; .id != $id)' <<<"$plan" >/dev/null || die "series '${id}' named twice"
  # shellcheck disable=SC2016 # the script's own text, not an expansion
  grep -qF 'MAX_COST="${BENCH_MAX_COST:-}"' "$script" || die "${script} does not read BENCH_MAX_COST: its cap would not hold"
  plan="$(jq -c --arg id "$id" --argjson cap "$cap" --argjson times "$times" --argjson minutes "$minutes" \
    '. + [{id: $id, cap: ($cap * $times * 100 | round / 100), minutes: ($minutes * $times)}]' <<<"$plan")"
done
total="$(jq 'map(.cap) | add * 100 | round / 100' <<<"$plan")"
jq -en --argjson t "$total" --arg m "$MAX_COST" '$t <= ($m | tonumber)' >/dev/null ||
  die "these series are capped at ${total} USD in all, over the ${MAX_COST} USD given: name fewer series, or give at least ${total}"

# A tag plays what it published; anything else is built from its tree.
images=build
if [[ "${REF_TYPE:-}" == tag ]]; then
  images=pull
  version="${REF_NAME#v}"
  grep -qxF "version: ${version}" charts/takecare/Chart.yaml || die "the charts of ${REF_NAME} do not name ${version}"
  if [[ "${IMAGES_CHECK:-1}" != 0 ]]; then
    for image in operator mcp-report-slack mcp-corpus mcp-map mcp-front mcp-history mcp-code demo-app; do
      docker manifest inspect "ghcr.io/agaetis-it/takecare-agents-${image}:${version}" >/dev/null ||
        die "the image takecare-agents-${image}:${version} cannot be read: is the release workflow of ${REF_NAME} done?"
    done
  fi
fi

{
  echo "Benches asked on \`${REF_NAME:-this tree}\` ($(git rev-parse HEAD)), N=${N}, images: ${images}."
  echo
  echo "| series | cap (USD) | time limit (min) |"
  echo "| --- | --- | --- |"
  jq -r '.[] | "| \(.id) | \(.cap) | \(.minutes) |"' <<<"$plan"
  echo "| in all | ${total} (accepted: ${MAX_COST}) | |"
} >>"${GITHUB_STEP_SUMMARY:-/dev/stderr}"

echo "series=${plan}"
echo "images=${images}"
