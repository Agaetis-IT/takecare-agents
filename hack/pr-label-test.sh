#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/pr-label.sh: the labels of a table of titles, and what
# apply adds and removes, against a stub gh that records its calls.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
expect() { # NAME WANT GOT
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s\nwant:\n%s\ngot:\n%s\n' "$1" "$2" "$3"; failed=1; fi
}

while IFS='|' read -r title want; do
  got="$(hack/pr-label.sh labels "$title" 2>/dev/null | paste -sd, -)"
  expect "'${title}' gives '${want}'" "$want" "$got"
done <<'EOF'
feat(doc): the Doc's confidence level|feat
fix(ci): show helm push errors|fix
docs(platform): ADR 0023|docs
ci: skip heavy jobs on docs-only pushes|ci-build
build: pin the linter|ci-build
build(deps): bump golang.org/x/net from 0.30.0 to 0.31.0|dependencies
feat(api)!: rename the level field|breaking,feat
refactor(engine)!: drop the v1 client|breaking
test(doc): cover the timeout|
chore: regenerate the CRDs|
Feat: capitalised type|
feat(doc) missing colon|
feat:no space|
Update README.md|
|
EOF

# apply, against a stub gh: the pull request has fix and docs; a title
# edited to feat! adds breaking and feat, removes fix and docs, and keeps
# an unmanaged label.
mkdir -p "$tmp/bin"
cat >"$tmp/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$GH_LOG"
if [[ "$1 $2" == "api repos/o/r/issues/7/labels" ]]; then printf 'fix\ndocs\nsecurity\n'; fi
EOF
chmod +x "$tmp/bin/gh"
GH_LOG="$tmp/log" PATH="$tmp/bin:$PATH" PR=7 REPO=o/r TITLE='feat(api)!: rename' hack/pr-label.sh apply >/dev/null
expect "apply adds and removes only what changed" "$(
  printf '%s\n' \
    'api repos/o/r/issues/7/labels --paginate --jq .[].name' \
    'api -X POST repos/o/r/issues/7/labels -f labels[]=breaking' \
    'api -X POST repos/o/r/issues/7/labels -f labels[]=feat' \
    'api -X DELETE repos/o/r/issues/7/labels/fix' \
    'api -X DELETE repos/o/r/issues/7/labels/docs'
)" "$(cat "$tmp/log")"

: >"$tmp/log"
GH_LOG="$tmp/log" PATH="$tmp/bin:$PATH" PR=7 REPO=o/r TITLE='fix: same' hack/pr-label.sh apply >/dev/null
expect "apply leaves a label already there" "$(
  printf '%s\n' \
    'api repos/o/r/issues/7/labels --paginate --jq .[].name' \
    'api -X DELETE repos/o/r/issues/7/labels/docs'
)" "$(cat "$tmp/log")"

: >"$tmp/log"
if GH_LOG="$tmp/log" PATH="$tmp/bin:$PATH" PR='7;x' REPO=o/r TITLE='fix: same' hack/pr-label.sh apply >/dev/null 2>&1; then
  echo "FAIL  a pull request number that is not a number fails"
  failed=1
else
  expect "a pull request number that is not a number fails, calling nothing" "" "$(cat "$tmp/log")"
fi
exit "$failed"
