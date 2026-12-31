#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/merge-pr.sh against a stub gh that records its calls: it
# merges only at the reviewed head with every check passed or skipped,
# refuses otherwise without touching the pull request, and prints the
# squash commit.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
expect() { # NAME WANT GOT
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s\nwant:\n%s\ngot:\n%s\n' "$1" "$2" "$3"; failed=1; fi
}

head_sha="$(printf 'a%.0s' {1..40})"
other_sha="$(printf 'b%.0s' {1..40})"
squash_sha="$(printf 'c%.0s' {1..40})"

mkdir -p "$tmp/bin"
cat >"$tmp/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$GH_LOG"
case "$1 $2" in
  "repo view") echo o/r ;;
  "pr view")
    if [[ "$*" == *mergeCommit* ]]; then
      [[ -f "$GH_MERGED" ]] && echo "$GH_SQUASH"
    elif [[ "$*" == *body* ]]; then
      jq -n --arg b "${GH_BODY-No issue: a test}" --arg a "${GH_AUTHOR:-someone}" '{body: $b, author: {login: $a}}'
    else
      printf '%s\t%s\t%s\t%s\n' "$GH_HEAD" "${GH_STATE:-OPEN}" "${GH_DRAFT:-true}" "${GH_TITLE:-feat(cli): a title}"
    fi ;;
  "pr checks") [[ -z "$GH_CHECKS" ]] || printf '%s\n' $GH_CHECKS; exit "${GH_CHECKS_RC:-0}" ;;
  "api --paginate") # two pages of commits, the head on the second
    [[ "$3" == repos/[ox]/[ry]/pulls/7/commits\?per_page=100 ]] || exit 2
    jq -n --arg h "${GH_LAST:-$GH_HEAD}" --arg m "${GH_MESSAGE-feat: a commit}" --arg f "${GH_FIRST:-test: another}" \
      '[{sha: ("d" * 40), commit: {message: $f}}], [{sha: $h, commit: {message: $m}}]' ;;
  "pr ready") ;;
  "pr merge") touch "$GH_MERGED" ;;
  "api graphql")
    # The issue is "STATE|STATUS" (STATUS "off": not on the board): GH_ISSUE,
    # then GH_AFTER once merged; a move puts it in In Progress, unless
    # GH_MOVE_RC says it fails. Issue #4 is always GH_ISSUE4 when that is
    # set. GH_OTHER is the status of a card on another project, listed first.
    now="${GH_ISSUE:-OPEN|Todo}"
    [[ ! -f "$GH_MERGED" ]] || now="${GH_AFTER:-$now}"
    [[ ! -f "$GH_MERGED.moved" ]] || now="OPEN|In Progress"
    [[ -z "${GH_ISSUE4:-}" || "$*" != *number=4* ]] || now="$GH_ISSUE4"
    case "$*" in
      *mutation*) [[ "${GH_MOVE_RC:-0}" == 0 ]] || exit 1; touch "$GH_MERGED.moved" ;;
      *projectV2\(*) [[ -z "${GH_NO_BOARD:-}" ]] || exit 1
        echo '{"data":{"organization":{"projectV2":{"id":"P","field":{"id":"F","options":[{"id":"T","name":"Todo"},{"id":"IP","name":"In Progress"}]}}}}}' ;;
      *) [[ "$now" != missing ]] || { echo '{"data":{"repository":{"issue":null}}}'; exit 1; }
        jq -n --arg s "${now%|*}" --arg b "${now#*|}" --arg o "${GH_OTHER:-}" '{data: {repository: {issue: {state: $s,
          projectItems: {nodes: ([{id: "X", project: {id: "OTHER"}, fieldValueByName: {name: $o}} | select($o != "")]
            + [{id: "I", project: {id: "P"}, fieldValueByName: {name: $b}} | select($b != "off")])}}}}}' ;;
    esac ;;
  *) echo "stub gh: unexpected $*" >&2; exit 2 ;;
esac
EOF
cat >"$tmp/bin/sleep" <<'EOF'
#!/usr/bin/env bash
echo "sleep $*" >>"$GH_LOG"
EOF
chmod +x "$tmp/bin/gh" "$tmp/bin/sleep"

# run NAME [ENV=VALUE…] -- ARGS…: runs the script with the stub, prints its
# exit status, then the gh calls that change the pull request.
run() {
  local envs=()
  while [[ "$1" != -- ]]; do envs+=("$1"); shift; done
  shift
  : >"$tmp/log"
  rm -f "$tmp/merged" "$tmp/merged.moved"
  local rc=0
  env GH_LOG="$tmp/log" GH_MERGED="$tmp/merged" GH_SQUASH="$squash_sha" GH_HEAD="$head_sha" \
    GH_CHECKS="SUCCESS SKIPPED NEUTRAL" PATH="$tmp/bin:$PATH" ${envs[@]+"${envs[@]}"} \
    hack/merge-pr.sh "$@" >"$tmp/out" 2>&1 || rc=$?
  echo "exit $rc"
  command grep -E '^pr (ready|merge)' "$tmp/log" || true
}

expect "merges a green draft at the reviewed head" "$(
  printf '%s\n' 'exit 0' 'pr ready 7 -R o/r' \
    "pr merge 7 -R o/r --squash --admin --subject feat(cli): a title (#7) --match-head-commit $head_sha"
)" "$(run -- 7 "$head_sha")"
expect "prints the squash commit" "merged: PR #7 squash $squash_sha" "$(tail -n 1 "$tmp/out")"

expect "a ready pull request is not marked ready again, -R and --body-file pass through" "$(
  printf '%s\n' 'exit 0' \
    "pr merge 7 -R x/y --squash --admin --subject feat(cli): a title (#7) --match-head-commit $head_sha --body-file hack/merge-pr.sh"
)" "$(run GH_DRAFT=false -- -R x/y --body-file hack/merge-pr.sh 7 "$head_sha")"

expect "refuses another head" "exit 1" "$(run -- 7 "$other_sha")"
expect "refuses a failed check" "exit 1" "$(run GH_CHECKS="SUCCESS FAILURE" GH_CHECKS_RC=1 -- 7 "$head_sha")"
expect "refuses a pending check" "exit 1" "$(run GH_CHECKS="SUCCESS PENDING" GH_CHECKS_RC=8 -- 7 "$head_sha")"
expect "refuses a cancelled check" "exit 1" "$(run GH_CHECKS="CANCELLED" -- 7 "$head_sha")"
expect "refuses no check at all" "exit 1" "$(run GH_CHECKS="" -- 7 "$head_sha")"
expect "refuses when gh pr checks errs" "exit 1" "$(run GH_CHECKS_RC=4 -- 7 "$head_sha")"
expect "refuses a merged pull request" "exit 1" "$(run GH_STATE=MERGED -- 7 "$head_sha")"
expect "refuses a short sha" "exit 1" "$(run -- 7 aaaaaaa)"
expect "refuses a pull request that is not a number" "exit 1" "$(run -- '7;x' "$head_sha")"
expect "refuses a missing argument" "exit 1" "$(run -- 7)"
expect "dry run changes nothing" "exit 0" "$(run -- --dry-run 7 "$head_sha")"
expect "dry run prints the merge" "1" "$(command grep -c '^dry run: gh pr merge 7 -R o/r --squash --admin' "$tmp/out")"
expect "dry run goes on for a merged pull request" "exit 0" "$(run GH_STATE=MERGED GH_DRAFT=false -- --dry-run 7 "$head_sha")"
expect "dry run still refuses another head" "exit 1" "$(run -- --dry-run 7 "$other_sha")"

# The issues the body names: refused before any change.
refuses() { # NAME BODY TEXT
  expect "refuses $1" "exit 1" "$(run GH_BODY="$2" -- 7 "$head_sha")"
  expect "says why: $1" 1 "$(command grep -cF -- "$3" "$tmp/out")"
}
refuses "an empty body" "" "the body has none of"
refuses "the template's empty Closes" 'Closes #<!-- issue number, if any -->' "the body has none of"
refuses "the untouched template" "$(<.github/pull_request_template.md)" "the body has none of"
refuses "a commented or quoted Closes" $'<!-- Closes #1 -->\n`Closes #2`\n```\nCloses #3\n```' "the body has none of"
refuses "No issue without a reason" "No issue: <!-- why -->" "the body has none of"
refuses "Refs without what remains" "Refs #5" "Refs #5 needs a line"
refuses "Refs with another issue's remainder" $'Refs #5\nRemaining on #55: the docs' "Refs #5 needs a line"
refuses "an empty remainder" $'Refs #5\r\nRemaining on #5: \r\n' "nothing remains on #5"
refuses "a remainder of none" $'Refs #5\nRemaining on #5: None.' "nothing remains on #5"
refuses "a remainder of nothing" $'Refs #5\nRemaining on #5: *nothing*' "nothing remains on #5"
refuses "words that end as a keyword" "prefix #5, auto-close #5, xref #5, cross-ref #5" "the body has none of"
refuses "one bad issue among several" $'Closes #4\nRefs #5, #6\nRemaining on #5: the docs' "Refs #6 needs a line"
refuses "a second issue without its keyword" "Closes #4, #5" "write Closes #5"
expect "refuses an issue that does not exist" "exit 1" "$(run GH_BODY="Closes #4" GH_ISSUE=missing -- 7 "$head_sha")"
expect "refuses when the board cannot be read" "exit 1" "$(run GH_BODY="Closes #4" GH_NO_BOARD=1 -- 7 "$head_sha")"

# The squash commit's message may not close an issue the body does not.
refs=$'Refs #5\nRemaining on #5: the docs'
stray() { # NAME TEXT [ENV…] -- ARGS…
  local name="$1" text="$2"
  shift 2
  expect "refuses $name" "exit 1" "$(run "$@")"
  expect "says which: $name" 1 "$(command grep -cF -- "$text" "$tmp/out")"
}
printf 'feat: a\n\nFixes #5\n' >"$tmp/stray"
printf 'Closes #4\n' >"$tmp/clean"
stray "a commit that closes a referred issue" "commit ${head_sha:0:12} closes #5, which" \
  GH_BODY="$refs" GH_MESSAGE=$'feat: a\n\nCloses #5' -- 7 "$head_sha"
stray "a commit that closes one issue too many" "commit ${head_sha:0:12} closes #6, which" \
  GH_BODY="Closes #4" GH_MESSAGE=$'feat: a\n\ncloses #4, fixes #6' -- 7 "$head_sha"
stray "a body file that closes a referred issue" "--body-file closes #5, which" \
  GH_BODY="$refs" -- --body-file "$tmp/stray" 7 "$head_sha"
stray "a commit of the first page that closes a referred issue" "commit dddddddddddd closes #5, which" \
  GH_BODY="$refs" GH_FIRST="fix #5" -- 7 "$head_sha"
stray "a commit of Dependabot's that closes an issue of ours" "commit ${head_sha:0:12} closes #6, which" \
  GH_AUTHOR=app/dependabot GH_BODY="closes #4" GH_MESSAGE="fixes #6" -- 7 "$head_sha"
stray "a body file that is a pipe" "/dev/stdin is not a regular file" \
  GH_BODY="Closes #4" -- --body-file /dev/stdin 7 "$head_sha" < <(printf 'Closes #4\n')
stray "a title that closes a referred issue" "the title closes #5, which" \
  GH_BODY="$refs" GH_TITLE="fix: resolve #5" -- 7 "$head_sha"
stray "a stray keyword in a dry run" "closes #5, which" GH_BODY="$refs" GH_MESSAGE="fix #5" -- --dry-run 7 "$head_sha"
stray "commits that were not all read" "were not all read" GH_LAST="$other_sha" -- 7 "$head_sha"
expect "a commit may close what the body closes" "exit 0" \
  "$(run GH_BODY="Closes #4" GH_MESSAGE="fix: a, closes #4" GH_AFTER="CLOSED|Done" -- 7 "$head_sha" | head -n 1)"
expect "a body file replaces the commits' messages" "exit 0" \
  "$(run GH_BODY="Closes #4" GH_MESSAGE="fixes #6" GH_AFTER="CLOSED|Done" -- --body-file "$tmp/clean" 7 "$head_sha" | head -n 1)"

expect "a word that ends as a keyword closes nothing" "exit 0" \
  "$(run GH_BODY="$refs" GH_MESSAGE="prefix #6, auto-close #7" -- 7 "$head_sha" | head -n 1)"

canary="Closes #4 \$(touch $tmp/pwned) \`touch $tmp/pwned\`"
run GH_DRAFT=false GH_BODY="$canary" GH_AFTER="CLOSED|Done" -- 7 "$head_sha" >/dev/null
expect "the body is neither run nor sent" "no 0" "$([[ -e "$tmp/pwned" ]] && echo yes || echo no) $(command grep -c pwned "$tmp/log")"

# After the merge: the exit status, how many moves were asked for, how many
# times the script waited, and whether it printed the squash commit.
tracks() { # NAME WANT ENV…
  local name="$1" want="$2" rc
  shift 2
  rc="$(run "$@" -- 7 "$head_sha" | head -n 1)"
  expect "$name" "$want" "$rc, $(command grep -c mutation "$tmp/log") move, $(command grep -c '^sleep' "$tmp/log") waits, merged $(command grep -c "^merged: PR #7 squash $squash_sha" "$tmp/out")"
}
tracks "moves a referred issue from Todo" "exit 0, 1 move, 0 waits, merged 1" GH_BODY="$refs"
expect "with the project's own ids" 1 "$(command grep -c -- '-f project=P -f item=I -f field=F -f option=IP' "$tmp/log")"
tracks "a card on another project is not ours" "exit 0, 1 move, 0 waits, merged 1" GH_BODY="$refs" GH_OTHER="In Progress"
expect "and is not the one moved" 1 "$(command grep -c -- '-f item=I ' "$tmp/log")"
for status in Done Blocked off; do
  tracks "an open issue that is $status is not written" "exit 3, 0 move, 15 waits, merged 1" GH_BODY="$refs" GH_ISSUE="OPEN|$status"
done
tracks "a move is read again when another issue used up the waits" "exit 3, 1 move, 15 waits, merged 1" \
  GH_BODY=$'Closes #4\n'"$refs" GH_ISSUE4="OPEN|In Progress"
expect "and only the other issue is warned about" "WARNING: issue #4" "$(command grep -o 'WARNING: issue #[0-9]*' "$tmp/out")"
tracks "leaves a referred issue in review" "exit 0, 0 move, 0 waits, merged 1" GH_BODY="$refs" GH_ISSUE="OPEN|In review"
tracks "a closed issue is Done" "exit 0, 0 move, 0 waits, merged 1" GH_BODY="Closes #4" GH_AFTER="CLOSED|Done"
tracks "Dependabot is exempt" "exit 0, 0 move, 0 waits, merged 1" GH_BODY="closes #4" GH_AUTHOR=app/dependabot
tracks "an issue that stays open: merged, exit 3" "exit 3, 0 move, 15 waits, merged 1" GH_BODY="Closes #4"
tracks "a closed issue not Done: merged, exit 3" "exit 3, 0 move, 15 waits, merged 1" GH_BODY="Closes #4" GH_AFTER="CLOSED|Todo"
tracks "a move that fails: merged, exit 3" "exit 3, 16 move, 15 waits, merged 1" GH_BODY="$refs" GH_MOVE_RC=1
tracks "an unreadable issue after the merge: merged, exit 3" "exit 3, 0 move, 15 waits, merged 1" GH_BODY="$refs" GH_AFTER=missing
expect "the squash commit comes before the warnings" "merged: PR #7 squash $squash_sha" "$(command grep -E '^merged|WARNING' "$tmp/out" | head -n 1)"

expect "dry run writes nothing" "exit 0" "$(run GH_BODY="$refs, closes #4" -- --dry-run 7 "$head_sha")"
expect "dry run prints the issues' part" $'dry run: would wait for issue #4 to be CLOSED, and Done on the board\ndry run: would move issue #5 from Todo to In Progress on the board' \
  "$(command grep '^dry run: would' "$tmp/out")"
expect "dry run asks for no move" 0 "$(command grep -c mutation "$tmp/log")"

exit "$failed"
