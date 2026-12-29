#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Lists where the issues, the milestones and the organization's roadmap
# board (project 11) disagree. It only reads:
#
#   hack/check-roadmap.sh [-R OWNER/REPO]
#
# A drift is an open issue that is Done; a closed one on the board that is
# not Done; an open issue in Todo that a merged pull request names in
# "Closes #N" or "Refs #N" (Dependabot's quote upstream and are left out);
# an open issue off the board, or on it with no status; an open issue with no
# milestone, or in a closed one; an open milestone whose version has its
# final release. Exit 0: no drift; 1: drifts, one per line; 2: the check
# could not read everything (no issue, no board, a page missing), which
# proves nothing. Run it again if the repository changed meanwhile. The
# board needs gh's project scope (gh auth refresh -s project).
set -euo pipefail

die() { echo "check-roadmap: $*" >&2; exit 2; }

# Merged pull requests that name an issue without starting it, one per line:
# ISSUE PR REASON. Each one that applies is printed.
exceptions='
505 563 the pull request mentions the later amendment and delivers none of it
513 516 the pull request mentions the later matrix and delivers none of it
'

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo=""
while (($#)); do
  case "$1" in
    -R | --repo) (($# >= 2)) || die "$1 needs a value"; repo="$2"; shift 2 ;;
    -h | --help) sed -n '5,18p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "usage: hack/check-roadmap.sh [-R OWNER/REPO]" ;;
  esac
done
if [[ -z "$repo" ]]; then
  repo="$(gh repo view --json nameWithOwner --jq .nameWithOwner)" || die "gh repo view failed: pass -R OWNER/REPO"
fi
[[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "not a repository: $repo"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# read_all CONNECTION ARGS FIELDS: every page of one of the repository's
# connections into $tmp/CONNECTION, as one array. It fails unless it holds as
# many nodes as GitHub counts, at least one.
read_all() {
  # shellcheck disable=SC2016 # GraphQL variables, not the shell's
  gh api graphql --paginate -f owner="${repo%%/*}" -f name="${repo#*/}" -f query='
    query($owner: String!, $name: String!, $endCursor: String) {
      repository(owner: $owner, name: $name) {
        '"$1"'(first: 100, after: $endCursor'"$2"') {
          totalCount pageInfo { hasNextPage endCursor } nodes { '"$3"' }
        }
      }
    }' >"$tmp/$1.pages" || return 1
  jq -es --arg c "$1" '[.[].data.repository[$c]] as $pages | [$pages[].nodes[]]
    | select(length > 0 and length == $pages[-1].totalCount and all(. != null)
        and $pages[-1].pageInfo.hasNextPage == false)' "$tmp/$1.pages" >"$tmp/$1"
}

read_board() {
  # shellcheck disable=SC2016 # GraphQL variables, not the shell's
  gh api graphql -f owner="${repo%%/*}" -F project=11 -f query='
    query($owner: String!, $project: Int!) {
      organization(login: $owner) {
        projectV2(number: $project) {
          id items { totalCount }
          field(name: "Status") { ... on ProjectV2SingleSelectField { options { name } } }
        }
      }
    }' >"$tmp/board.page" || return 1
  # A renamed status would silence the check.
  jq -e '.data.organization.projectV2
    | select(.items.totalCount > 0 and (["Todo", "Done"] - [.field.options[].name] == []))' "$tmp/board.page" >"$tmp/board"
}

# The reads, together; each one's own status counts.
pids=() names=()
start() { "${@:2}" & pids+=("$!"); names+=("$1"); }
start "the board" read_board
start "the issues" read_all issues "" 'number state milestone { title state }
  projectItems(first: 20) { totalCount nodes {
    project { id } fieldValueByName(name: "Status") { ... on ProjectV2ItemFieldSingleSelectValue { name } } } }'
start "the merged pull requests" read_all pullRequests ", states: MERGED" 'number body author { login }'
start "the milestones" read_all milestones "" 'title state'
start "the releases" read_all releases "" 'tagName isDraft isPrerelease'
unread=""
for i in "${!pids[@]}"; do wait "${pids[$i]}" || unread+="${unread:+, }${names[$i]}"; done
[[ -z "$unread" ]] || die "nothing read, or not all of it: $unread"
jq -e 'all(.projectItems | .totalCount == (.nodes | length))' "$tmp/issues" >/dev/null || die "an issue has more board items than were read"

# One line per finding: "drift", "except" or "note", a tab, the text. Titles
# are not printed but a milestone's, without its control characters.
findings="$(jq -nr -L "$here" --arg exceptions "$exceptions" --slurpfile board "$tmp/board" \
  --slurpfile issues "$tmp/issues" --slurpfile prs "$tmp/pullRequests" \
  --slurpfile milestones "$tmp/milestones" --slurpfile releases "$tmp/releases" '
  include "issue-refs";
  ([$exceptions | split("\n")[] | capture("^(?<key>[0-9]+ [0-9]+) (?<value>.+)$")] | from_entries) as $except
  | (reduce ($prs[0][] | select(.author.login != "dependabot")) as $pr ({};
      reduce ($pr.body | closes[], refs[]) as $n (.; .["\($n)"] += [$pr.number]))) as $named
  | [$releases[0][] | select((.isDraft or .isPrerelease) | not).tagName] as $finals
  | [$issues[0][] | . as $i | [.projectItems.nodes[] | select(.project.id == $board[0].id)][0] as $item
      | {number, state, milestone, on: ($item != null), status: ($item.fieldValueByName.name // "no status")}] as $all
  | ($all | sort_by(.number)[] | "issue #\(.number)" as $it
      | if .state == "CLOSED" then
          (select(.on and .status != "Done") | "drift\t\($it) is closed but \(.status) on the board")
        else
          (select(.status == "Done") | "drift\t\($it) is open but Done on the board"),
          (select(.on | not) | "drift\t\($it) is open and not on the board"),
          (select(.on and .status == "no status") | "drift\t\($it) is open and has no status on the board"),
          (select(.milestone.state == "CLOSED")
            | "drift\t\($it) is open but its milestone \(.milestone.title | gsub("[[:cntrl:]]"; " ")) is closed"),
          (select(.milestone == null) | "drift\t\($it) is open and has no milestone"),
          (select(.status == "Todo") | .number as $n | $named["\($n)"] // [] | sort[]
            | . as $pr | $except["\($n) \($pr)"] as $why
            | if $why then "except\t\($it) is in Todo, named by merged pull request #\($pr): \($why)"
              else "drift\t\($it) is in Todo but merged pull request #\($pr) names it" end)
        end),
    ($milestones[0][] | select(.state == "OPEN") | (.title | gsub("[[:cntrl:]]"; " ")) as $title
      | ("v" + (.title | sub("-.*$"; ""))) as $tag | select(any($finals[]; . == $tag))
      | "drift\tmilestone \($title) is open but its final release exists"),
    ([$all[] | select(.state == "CLOSED" and (.on | not)).number] | sort | select(length > 0)
      | "note\tclosed issues never put on the board, not a drift: \(map("#\(.)") | join(" "))"),
    "note\tread \($all | length) issues, \($prs[0] | length) merged pull requests, \($milestones[0] | length) milestones, \($releases[0] | length) releases"
  ')" || die "the comparison failed"
[[ "$findings" == *$'note\tread '* ]] || die "the comparison printed nothing"

echo "${findings//$'\t'/: }"
drifts="$(command grep -c $'^drift\t' <<<"$findings" || true)"
if ((drifts > 0)); then
  echo "check-roadmap: $drifts drift(s)"
  exit 1
fi
echo "check-roadmap: no drift"
