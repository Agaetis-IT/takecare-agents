#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/check-roadmap.sh against a stub gh that serves recorded pages:
# each drift is found, exceptions are printed, and a scan that read nothing,
# or not everything, fails. The stub refuses anything but a query.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0

mkdir -p "$tmp/bin"
cat >"$tmp/bin/gh" <<'EOF'
#!/usr/bin/env bash
[[ "$1 $2" == "api graphql" && "$*" != *mutation* ]] || { echo "stub gh: unexpected $*" >&2; exit 2; }
case "$*" in
  *projectV2\(*) cat "$GH_DATA/board" ;;
  *issues\(*) cat "$GH_DATA/issues" ;;
  *pullRequests\(*) cat "$GH_DATA/pullRequests" ;;
  *milestones\(*) cat "$GH_DATA/milestones" ;;
  *releases\(*) cat "$GH_DATA/releases" ;;
  *) exit 2 ;;
esac
EOF
chmod +x "$tmp/bin/gh"

page() { # CONNECTION NODES [TOTAL] [HAS_NEXT]
  jq -n --arg c "$1" --argjson n "$2" --argjson t "${3:-null}" --argjson more "${4:-false}" \
    '{data: {repository: {($c): {totalCount: ($t // ($n | length)), pageInfo: {hasNextPage: $more}, nodes: $n}}}}' >"$tmp/$1"
}
# OTHER is the status of a card on another project, listed first.
issue() { # NUMBER STATE STATUS|none|off [MILESTONE] [MILESTONE_STATE] [CARDS]
  jq -nc --argjson n "$1" --arg s "$2" --arg b "$3" --arg m "${4-0.2.0}" --arg ms "${5:-OPEN}" --argjson t "${6:-null}" --arg o "${OTHER:-}" '{
    number: $n, state: $s, milestone: (if $m == "" then null else {title: $m, state: $ms} end),
    projectItems: ([{project: {id: "OTHER"}, fieldValueByName: {name: $o}} | select($o != "")]
        + (if $b == "off" then [] else
        [{project: {id: "P"}, fieldValueByName: (if $b == "none" then null else {name: $b} end)}] end)
      | {totalCount: ($t // length), nodes: .})}'
}
issues() { page issues "$(printf '%s\n' "$@" | jq -sc .)"; }
board() { jq -n --argjson n "$1" --arg todo "${2:-Todo}" '{data: {organization: {projectV2: {id: "P", items: {totalCount: $n},
  field: {options: [{name: $todo}, {name: "In Progress"}, {name: "Done"}]}}}}}' >"$tmp/board"; }
pull() { page pullRequests "$(jq -nc --argjson n "$1" --arg b "$2" --arg a "${3:-someone}" '[{number: $n, body: $b, author: {login: $a}}]')"; }

# A repository without drift, which each case changes.
clean() {
  board 3
  issues "$(issue 1 OPEN Todo)" "$(issue 2 CLOSED Done 0.1.0 CLOSED)" "$(issue 3 OPEN "In Progress")"
  pull 9 $'Closes #2\nRefs #3'
  page milestones '[{"title":"0.1.0","state":"CLOSED"},{"title":"0.2.0","state":"OPEN"},{"title":"after 1.0","state":"OPEN"}]'
  page releases '[{"tagName":"v0.1.0","isDraft":false,"isPrerelease":false},{"tagName":"v0.2.0-rc.1","isDraft":false,"isPrerelease":true}]'
}

check() { # NAME EXIT TEXT: the exit status, and a line of the output holding TEXT
  local rc=0
  GH_DATA="$tmp" PATH="$tmp/bin:$PATH" hack/check-roadmap.sh -R o/r >"$tmp/out" 2>&1 || rc=$?
  if [[ "$rc" == "$2" ]] && command grep -qF -- "$3" "$tmp/out"; then echo "PASS  $1"; else
    printf 'FAIL  %s: exit %s, want %s and "%s"\n' "$1" "$rc" "$2" "$3"; cat "$tmp/out"; failed=1; fi
  clean
}

clean
check "no drift" 0 "check-roadmap: no drift"
issues "$(issue 1 OPEN Done)"; check "open but Done" 1 "drift: issue #1 is open but Done"
issues "$(issue 1 CLOSED Todo)"; check "closed but not Done" 1 "drift: issue #1 is closed but Todo"
issues "$(issue 1 OPEN off)"; check "open and off the board" 1 "drift: issue #1 is open and not on the board"
issues "$(OTHER=Done issue 1 OPEN Todo)"; check "a card on another project is not read" 0 "no drift"
issues "$(OTHER=Todo issue 1 OPEN off)"; check "a card on another project only" 1 "drift: issue #1 is open and not on the board"
issues "$(issue 1 OPEN Todo "")"; check "open without a milestone" 1 "drift: issue #1 is open and has no milestone"
issues "$(issue 1 OPEN none)"; check "open with no status" 1 "drift: issue #1 is open and has no status on the board"
issues "$(issue 1 OPEN "In Progress" 0.1.0 CLOSED)"; check "open in a closed milestone" 1 "drift: issue #1 is open but its milestone 0.1.0 is closed"
issues "$(issue 1 CLOSED off "")"; check "closed and never on the board is noted" 0 "not a drift: #1"
pull 9 'Refs #1'; check "Todo with a merged Refs" 1 "drift: issue #1 is in Todo but merged pull request #9"
pull 9 'Closes #1'; check "Todo with a merged Closes" 1 "drift: issue #1 is in Todo but merged pull request #9"
pull 9 'closes #1' dependabot; check "Dependabot's quotes are left out" 0 "no drift"
issues "$(issue 505 OPEN Todo)"; pull 563 'Refs #505'; check "an exception is printed" 0 "except: issue #505"
issues "$(issue 505 OPEN Todo)"; pull 564 'Refs #505'; check "an exception covers its pull request only" 1 "drift: issue #505"
page releases '[{"tagName":"v0.2.0","isDraft":false,"isPrerelease":false}]'
check "open milestone of a released version" 1 "drift: milestone 0.2.0 is open"
page releases '[{"tagName":"v0.2.0","isDraft":true,"isPrerelease":false}]'
check "a draft is no final release" 0 "no drift"

for c in issues pullRequests milestones releases; do
  page "$c" '[]'; check "reads no $c" 2 "nothing read, or not all of it"
done
board 0; check "an empty board" 2 "nothing read, or not all of it: the board"
echo '{"data":{"organization":{"projectV2":null}}}' >"$tmp/board"; check "no board" 2 "not all of it: the board"
board 3 Backlog; check "a renamed status" 2 "not all of it: the board"
page issues "[$(issue 1 OPEN Todo)]" 2; check "an issue missing" 2 "not all of it: the issues"
page issues "[$(issue 1 OPEN Todo)]" 1 true; check "a page missing" 2 "not all of it: the issues"
issues "$(issue 1 OPEN Todo 0.2.0 OPEN 2)"; check "a card missing" 2 "an issue has more board items than were read"
rm "$tmp/releases"; check "a failed read" 2 "not all of it: the releases"

exit "$failed"
