#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Squash-merges a reviewed pull request at the exact commit that was
# reviewed, once every check is green:
#
#   hack/merge-pr.sh [-R OWNER/REPO] [--body-file FILE] [--dry-run] PR SHA
#
# SHA is the full head commit (40 hex) the approving review read. The
# script refuses unless the pull request's head is SHA and every check is
# SUCCESS, SKIPPED or NEUTRAL (no check at all is a refusal), then marks a
# draft ready, merges with
#
#   gh pr merge PR --squash --admin --subject "<title> (#PR)" --match-head-commit SHA
#
# and prints the squash commit. --admin bypasses the review requirement
# only: use the script only after an approving review. --body-file sets the
# squash commit's body (for example its "Closes #N" lines). --dry-run runs
# every check, works on a merged pull request too, and prints the commands
# instead of running them. The repository defaults to gh's
# (gh repo view). Every failed step stops the script with an error.
set -euo pipefail

die() { echo "merge-pr: $*" >&2; exit 1; }

repo="" body_file="" dry_run=false
args=()
while (($#)); do
  case "$1" in
    -R | --repo) (($# >= 2)) || die "$1 needs a value"; repo="$2"; shift 2 ;;
    --body-file) (($# >= 2)) || die "$1 needs a value"; body_file="$2"; shift 2 ;;
    --dry-run) dry_run=true; shift ;;
    -h | --help) sed -n '5,22p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) args+=("$1"); shift ;;
  esac
done
((${#args[@]} == 2)) || die "usage: hack/merge-pr.sh [-R OWNER/REPO] [--body-file FILE] [--dry-run] PR SHA"
pr="${args[0]}" sha="${args[1]}"
[[ "$pr" =~ ^[1-9][0-9]*$ ]] || die "PR is not a pull request number: $pr"
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "SHA is not a full commit sha (40 lower-case hex): $sha"
[[ -z "$body_file" || -r "$body_file" ]] || die "cannot read the body file $body_file"

if [[ -z "$repo" ]]; then
  repo="$(gh repo view --json nameWithOwner --jq .nameWithOwner)" || die "gh repo view failed: pass -R OWNER/REPO"
fi
[[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "not a repository: $repo"

# The pull request: its head, title, state and draft flag, in one read.
view="$(gh pr view "$pr" -R "$repo" --json headRefOid,title,state,isDraft \
  --jq '[.headRefOid, .state, (.isDraft | tostring), .title] | join("\t")')" ||
  die "gh pr view $pr failed"
IFS=$'\t' read -r head state draft title <<<"$view"
[[ -n "$title" ]] || die "pull request $pr has no title"
[[ "$head" == "$sha" ]] || die "pull request $pr is at $head, not at the reviewed $sha"
if [[ "$state" != OPEN ]]; then
  $dry_run || die "pull request $pr is $state, not OPEN"
  echo "merge-pr: pull request $pr is $state (dry run: the checks go on)"
fi

# The guard: every check passed or was skipped. gh pr checks exits 1 when a
# check failed and 8 when one is pending; any other non-zero status is an
# error of gh itself. The states are read, not the status.
rc=0
states="$(gh pr checks "$pr" -R "$repo" --json state --jq '.[].state')" || rc=$?
case "$rc" in 0 | 1 | 8) ;; *) die "gh pr checks $pr failed (exit $rc)" ;; esac
[[ -n "$states" ]] || die "pull request $pr has no check: refusing"
echo "merge-pr: checks of $pr at $sha:"
sort <<<"$states" | uniq -c
rc=0
command grep -qvE '^(SUCCESS|SKIPPED|NEUTRAL)$' <<<"$states" || rc=$?
case "$rc" in
  1) ;;
  0) die "a check of $pr is not SUCCESS, SKIPPED or NEUTRAL: refusing" ;;
  *) die "the check guard failed (grep exit $rc)" ;;
esac

subject="$title (#$pr)"
merge=(gh pr merge "$pr" -R "$repo" --squash --admin --subject "$subject" --match-head-commit "$sha")
[[ -z "$body_file" ]] || merge+=(--body-file "$body_file")

if $dry_run; then
  [[ "$draft" != true ]] || echo "dry run: gh pr ready $pr -R $repo"
  printf 'dry run:'
  printf ' %q' "${merge[@]}"
  printf '\n'
  exit 0
fi

if [[ "$draft" == true ]]; then
  gh pr ready "$pr" -R "$repo" || die "gh pr ready $pr failed"
fi
"${merge[@]}" || die "gh pr merge $pr failed"

# The squash commit, once GitHub records it.
merged=""
for _ in 1 2 3 4 5; do
  merged="$(gh pr view "$pr" -R "$repo" --json state,mergeCommit \
    --jq 'select(.state == "MERGED") | .mergeCommit.oid // empty')" || die "gh pr view $pr failed after the merge"
  [[ -z "$merged" ]] || break
  sleep 2
done
[[ "$merged" =~ ^[0-9a-f]{40}$ ]] || die "pull request $pr shows no merge commit after the merge"
echo "merged: PR #$pr squash $merged"
