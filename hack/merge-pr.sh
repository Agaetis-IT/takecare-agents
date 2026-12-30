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
# squash commit's body (for example its "Closes #N" lines) from a regular
# file, as it is read twice. --dry-run runs every check, works on a merged
# pull request too, and prints the commands instead of running them. The
# repository defaults to gh's (gh repo view). Every failed step stops the
# script with an error.
#
# The pull request's body names its issues (Dependabot's own is exempt):
# "Closes #N"; or "Refs #N" with a line "Remaining on #N: <what is left>";
# or "No issue: <reason>". The squash commit's own message (the title, then
# --body-file, else the messages of the pull request's commits) may close no
# other issue. After the merge, an issue still open moves from Todo to In
# Progress on the roadmap board, and a closed one must be Done there within
# about a minute. When that part fails, the merge stands: the script has
# printed the squash commit, warns, and exits 3. The board needs gh's
# project scope (gh auth refresh -s project).
set -euo pipefail

die() { echo "merge-pr: $*" >&2; exit 1; }

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT=11 # the organization's roadmap project

repo="" body_file="" dry_run=false
args=()
while (($#)); do
  case "$1" in
    -R | --repo) (($# >= 2)) || die "$1 needs a value"; repo="$2"; shift 2 ;;
    --body-file) (($# >= 2)) || die "$1 needs a value"; body_file="$2"; shift 2 ;;
    --dry-run) dry_run=true; shift ;;
    -h | --help) sed -n '5,33p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) args+=("$1"); shift ;;
  esac
done
((${#args[@]} == 2)) || die "usage: hack/merge-pr.sh [-R OWNER/REPO] [--body-file FILE] [--dry-run] PR SHA"
pr="${args[0]}" sha="${args[1]}"
[[ "$pr" =~ ^[1-9][0-9]*$ ]] || die "PR is not a pull request number: $pr"
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "SHA is not a full commit sha (40 lower-case hex): $sha"
# A pipe would be empty for gh, once the check below has read it.
[[ -z "$body_file" || ( -f "$body_file" && -r "$body_file" ) ]] || die "the body file $body_file is not a regular file that can be read"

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

# The issues the body names, read as data by jq: only numbers and fixed
# sentences come out. Dependabot's bodies quote upstream's own "closes #N".
about="$(gh pr view "$pr" -R "$repo" --json author,body)" || die "gh pr view $pr failed to read the body"
closes="" refs=""
if [[ "$(jq -r '.author.login' <<<"$about")" == app/dependabot ]]; then
  echo "merge-pr: pull request $pr is Dependabot's: no issue asked for"
else
  problems="$(jq -r -L "$here" 'include "issue-refs"; .body | problems' <<<"$about")" || die "cannot parse the body of $pr"
  [[ -z "$problems" ]] || die "refusing the body of pull request $pr:"$'\n'"$problems"
  closes="$(jq -r -L "$here" 'include "issue-refs"; .body | closes[]' <<<"$about")" || die "cannot parse the body of $pr"
  refs="$(jq -r -L "$here" 'include "issue-refs"; .body | refs[]' <<<"$about")" || die "cannot parse the body of $pr"
fi

# The squash commit's message closes issues too: its subject is the title, its
# body --body-file, else the commits' messages (the repository's setting is
# COMMIT_MESSAGES). GitHub lists 250 commits at most, so the head must be read.
if [[ -n "$body_file" ]]; then
  messages="$(jq -Rsc '[{from: "--body-file", text: .}]' <"$body_file")" || die "cannot read the body file $body_file"
else
  messages="$(gh api --paginate "repos/$repo/pulls/$pr/commits?per_page=100")" || die "cannot read the commits of $pr"
  messages="$(jq -ces --arg sha "$sha" '[.[][]] | select(length < 250 and any(.[]; .sha == $sha))
    | map({from: "commit \(.sha[:12])", text: .commit.message})' <<<"$messages")" ||
    die "the commits of $pr were not all read"
fi
stray="$(jq -r -L "$here" --arg title "$title" --arg closes "$closes" 'include "issue-refs";
  [$closes | scan("[0-9]+") | tonumber] as $body
  | ({from: "the title", text: $title}, .[]) | .from as $from | (.text | message_closes) - $body
  | .[] | "\($from) closes #\(.), which the description does not close"' <<<"$messages")" || die "cannot parse the commit messages of $pr"
[[ -z "$stray" ]] || die "refusing the squash commit's message of pull request $pr:"$'\n'"$stray"$'\n'"write Closes #N in the description, or pass a --body-file without that keyword"

# read_board sets the project's id, its Status field's and In Progress's.
project_id="" status_field="" in_progress=""
read_board() {
  local out
  # shellcheck disable=SC2016 # GraphQL variables, not the shell's
  out="$(gh api graphql -f owner="${repo%%/*}" -F project="$PROJECT" -f query='
    query($owner: String!, $project: Int!) {
      organization(login: $owner) {
        projectV2(number: $project) {
          id field(name: "Status") { ... on ProjectV2SingleSelectField { id options { id name } } }
        }
      }
    }')" || return 1
  out="$(jq -er '.data.organization.projectV2
    | [.id, .field.id, (.field.options[] | select(.name == "In Progress").id)]
    | select(length == 3 and all(type == "string")) | @tsv' <<<"$out")" || return 1
  IFS=$'\t' read -r project_id status_field in_progress <<<"$out"
}

# read_issue N sets the issue's state, and its status and item on the board
# ("none" when it has none).
issue_state="" issue_status="" issue_item=""
read_issue() {
  local out
  # shellcheck disable=SC2016 # GraphQL variables, not the shell's
  out="$(gh api graphql -f owner="${repo%%/*}" -f name="${repo#*/}" -F number="$1" -f query='
    query($owner: String!, $name: String!, $number: Int!) {
      repository(owner: $owner, name: $name) {
        issue(number: $number) {
          state
          projectItems(first: 100) {
            nodes {
              id project { id }
              fieldValueByName(name: "Status") { ... on ProjectV2ItemFieldSingleSelectValue { name } }
            }
          }
        }
      }
    }')" || return 1
  out="$(jq -er --arg p "$project_id" '.data.repository.issue | select(. != null)
    | ([.projectItems.nodes[] | select(.project.id == $p)][0]) as $item
    | [.state, ($item.fieldValueByName.name // "none"), ($item.id // "none")] | @tsv' <<<"$out")" || return 1
  IFS=$'\t' read -r issue_state issue_status issue_item <<<"$out"
}

if [[ -n "$closes$refs" ]]; then
  read_board || die "cannot read project $PROJECT of ${repo%%/*} (gh auth refresh -s project gives gh the scope)"
  for n in $closes $refs; do
    read_issue "$n" || die "cannot read issue #$n: is it an issue of $repo?"
    echo "merge-pr: issue #$n is $issue_state, $issue_status on the board"
  done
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
  for n in $closes; do echo "dry run: would wait for issue #$n to be CLOSED, and Done on the board"; done
  for n in $refs; do
    read_issue "$n" || die "cannot read issue #$n"
    case "$issue_state $issue_status" in
      "OPEN Todo") echo "dry run: would move issue #$n from Todo to In Progress on the board" ;;
      CLOSED*) echo "dry run: would wait for issue #$n, closed, to be Done on the board" ;;
      *) echo "dry run: would leave issue #$n $issue_status on the board" ;;
    esac
  done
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

# The issues, once the merge is on record: from here on nothing dies, a
# failure is a warning and exit 3. GitHub closes an issue and moves its card
# shortly after the merge: one bound of 15 waits of 4 s covers them all.
waits=15
# settle N closes|refs returns 0 once the issue and its card are as they
# should be, asking for the move itself for an open issue in Todo.
settle() {
  local seen="unread" moved=false
  while :; do
    if read_issue "$1"; then
      seen="$issue_state, $issue_status on the board"
      case "$2 $issue_state $issue_status" in
        *" CLOSED Done" | "refs OPEN In Progress" | "refs OPEN In review") echo "merge-pr: issue #$1 is $seen"; return 0 ;;
        "refs OPEN Todo")
          # shellcheck disable=SC2016 # GraphQL variables, not the shell's
          if gh api graphql -f project="$project_id" -f item="$issue_item" -f field="$status_field" -f option="$in_progress" -f query='
            mutation($project: ID!, $item: ID!, $field: ID!, $option: String!) {
              updateProjectV2ItemFieldValue(input: {
                projectId: $project, itemId: $item, fieldId: $field, value: { singleSelectOptionId: $option }
              }) { projectV2Item { id } }
            }' >/dev/null; then
            # Read again at once: another issue may have used up the waits.
            $moved || { moved=true; continue; }
          else
            echo "merge-pr: moving issue #$1 failed" >&2
          fi ;;
      esac
    fi
    ((waits > 0)) || break
    waits=$((waits - 1))
    sleep 4
  done
  echo "merge-pr: WARNING: issue #$1 is $seen: put it right by hand" >&2
  return 1
}

untracked=0
for n in $closes; do settle "$n" closes || untracked=1; done
for n in $refs; do settle "$n" refs || untracked=1; done
if ((untracked)); then
  echo "merge-pr: WARNING: pull request $pr IS merged ($merged), but its issues are not all up to date" >&2
  exit 3
fi
