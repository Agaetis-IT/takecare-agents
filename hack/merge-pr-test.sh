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
    else
      printf '%s\t%s\t%s\t%s\n' "$GH_HEAD" "${GH_STATE:-OPEN}" "${GH_DRAFT:-true}" 'feat(cli): a title'
    fi ;;
  "pr checks") [[ -z "$GH_CHECKS" ]] || printf '%s\n' $GH_CHECKS; exit "${GH_CHECKS_RC:-0}" ;;
  "pr ready") ;;
  "pr merge") touch "$GH_MERGED" ;;
  *) echo "stub gh: unexpected $*" >&2; exit 2 ;;
esac
EOF
chmod +x "$tmp/bin/gh"

# run NAME [ENV=VALUE…] -- ARGS…: runs the script with the stub, prints its
# exit status, then the gh calls that change the pull request.
run() {
  local envs=()
  while [[ "$1" != -- ]]; do envs+=("$1"); shift; done
  shift
  : >"$tmp/log"
  rm -f "$tmp/merged"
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

exit "$failed"
