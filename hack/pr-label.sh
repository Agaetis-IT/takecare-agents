#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Labels a pull request from its Conventional Commits title, so that the
# release's generated notes sort it (.github/release.yml):
#
#   hack/pr-label.sh labels TITLE   prints the labels a title gives
#   hack/pr-label.sh apply          labels the pull request PR of REPO from
#                                   TITLE (environment), with gh and
#                                   GH_TOKEN: adds the labels it gives,
#                                   removes those of LABELS it no longer
#                                   gives (a title edited)
#
# feat gives feat, fix gives fix, docs gives docs, ci and build give
# ci-build, build(deps) gives dependencies (Dependabot's label); a ! before
# the colon adds breaking. Any other type (test, refactor, perf, chore,
# spike) gives no label: the notes put it under "Other changes". A title
# that is not Conventional Commits gives no label and is not an error: the
# title check is the review's.
#
# The pr-labels workflow runs this file as the pull request's base commit
# has it, never the pull request's (.github/workflows/pr-labels.yaml).
set -euo pipefail

# The labels this script manages, and may remove.
managed=(breaking feat fix docs ci-build dependencies)

labels() {
  local title="$1" type scope bang re='^([a-z]+)(\(([a-z0-9-]+)\))?(!)?: [^[:space:]]'
  if ! [[ "$title" =~ $re ]]; then
    echo "pr-label: '${title}' is not a Conventional Commits title: no label" >&2
    return 0
  fi
  type="${BASH_REMATCH[1]}"
  scope="${BASH_REMATCH[3]}"
  bang="${BASH_REMATCH[4]}"
  [[ -z "$bang" ]] || echo breaking
  case "$type" in
    feat | fix | docs) echo "$type" ;;
    build) if [[ "$scope" == deps ]]; then echo dependencies; else echo ci-build; fi ;;
    ci) echo ci-build ;;
  esac
}

apply() {
  local want have label
  : "${PR:?PR, the pull request number, is required}" "${REPO:?REPO, owner/name, is required}"
  [[ "$PR" =~ ^[1-9][0-9]*$ ]] || { echo "pr-label: PR '${PR}' is not a number" >&2; return 1; }
  want="$(labels "${TITLE:-}")"
  have="$(gh api "repos/${REPO}/issues/${PR}/labels" --paginate --jq '.[].name')"
  for label in "${managed[@]}"; do
    if grep -qx -- "$label" <<<"$want"; then
      if ! grep -qx -- "$label" <<<"$have"; then
        gh api -X POST "repos/${REPO}/issues/${PR}/labels" -f "labels[]=${label}" >/dev/null
        echo "pr-label: #${PR}: added ${label}"
      fi
    elif grep -qx -- "$label" <<<"$have" && [[ "$label" != dependencies ]]; then
      # Dependabot's own label stays: it may come from Dependabot, not the title.
      gh api -X DELETE "repos/${REPO}/issues/${PR}/labels/${label}" >/dev/null
      echo "pr-label: #${PR}: removed ${label}"
    fi
  done
  echo "pr-label: #${PR}: labels from the title: ${want:-none}" | tr '\n' ' '
  echo
}

case "${1:-}" in
  labels) labels "${2-}" ;;
  apply) apply ;;
  *)
    echo "usage: $0 labels TITLE | apply, with PR, REPO, TITLE and GH_TOKEN in the environment" >&2
    exit 2
    ;;
esac
