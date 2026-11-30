#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks the "what's new" files (docs/whats-new/README.md):
#
#   hack/whats-new-check.sh              every file, then the release pull
#                                        request's rule (make lint)
#   hack/whats-new-check.sh --version V  V's files, or its final version's
#                                        for a prerelease (the release
#                                        workflow, on the tag)
#   hack/whats-new-check.sh --release-rule BASE_CHANGELOG HEAD_CHANGELOG
#                                        the rule alone, on two files
#
# A version before FIRST (0.6.0) has no file and needs none. The release
# pull request's rule: when the newest released section (## [x.y.z]) of
# CHANGELOG.md differs from the base's, that version's final needs both
# files. The base: in CI on a pull request, the first parent of the merge
# commit the checkout gives, fetched at depth 1; elsewhere in CI, no rule;
# locally, the merge base of HEAD with WHATS_NEW_BASE (default
# origin/main). A base that cannot be read fails.
#
# Environment (for the tests): WHATS_NEW_EN (default docs/whats-new),
# WHATS_NEW_FR (default site/src/whats-new), CHANGELOG (default
# CHANGELOG.md).
set -euo pipefail

first=0.6.0
en_heads=$'## Highlights\n## Roles and levels\n## What comes next'
fr_heads=$'## Points forts\n## Rôles et niveaux\n## La suite'
en_labels=(Done Now Next Later)
fr_labels=(Livré Maintenant Bientôt 'Plus tard')
months='January|February|March|April|May|June|July|August|September|October|November|December|janvier|février|mars|avril|mai|juin|juillet|août|septembre|octobre|novembre|décembre'
dates="[0-9]{4}-[0-9]{2}-[0-9]{2}|[0-9]{1,2} (${months})|(${months}) [0-9]{1,2}"
decision='(^|[^[:alnum:]_-])([Dd]ecided|[Aa]greed|go|[Dd]écidé|[Dd]écidée|[Dd]écidés)([^[:alnum:]_-]|$)'
# A percentage, x2, 2x or 3×.
gain='(^|[^[:alnum:].])([0-9]+([.,][0-9]+)? ?%|[0-9]+([.,][0-9]+)? ?(x|×)([^[:alnum:]]|$)|(x|×) ?[0-9]+([^[:alnum:]._]|$))'

en_dir="${WHATS_NEW_EN:-docs/whats-new}"
fr_dir="${WHATS_NEW_FR:-site/src/whats-new}"

# before A B: true when version A sorts before B.
before() {
  [[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" == "$1" ]]
}

# check_file FILE LANG VERSION prints the file's problems; returns 1 if any,
# and prints the number of highlights on stdout otherwise.
check_file() {
  local f="$1" lang="$2" v="$3" bad=0 heads labels body hl label line
  if [[ "$lang" == en ]]; then heads="$en_heads"; labels=("${en_labels[@]}"); else heads="$fr_heads"; labels=("${fr_labels[@]}"); fi
  if [[ "$(sed -n 1p "$f")" != --- ]]; then
    echo "whats-new: ${f}: starts with a front matter (---, version, date, ---)" >&2
    return 1
  fi
  local end
  end="$(awk 'NR > 1 && $0 == "---" { print NR; exit }' "$f")"
  if [[ -z "$end" ]]; then
    echo "whats-new: ${f}: the front matter is not closed by ---" >&2
    return 1
  fi
  if [[ "$(sed -n "2,$((end - 1))p" "$f" | sed -nE 's/^version: *//p')" != "$v" ]]; then
    echo "whats-new: ${f}: the front matter's version must be ${v}" >&2
    bad=1
  fi
  if ! sed -n "2,$((end - 1))p" "$f" | grep -Eq '^date: *[0-9]{4}-[0-9]{2}-[0-9]{2} *$'; then
    echo "whats-new: ${f}: the front matter needs date: YYYY-MM-DD" >&2
    bad=1
  fi
  body="$(tail -n +"$((end + 1))" "$f")"
  if [[ "$(grep -E '^#' <<<"$body" || true)" != "$heads" ]]; then
    printf 'whats-new: %s: the headings must be, in this order:\n%s\n' "$f" "$heads" >&2
    bad=1
  fi
  hl="$(awk -v h="$(head -n 1 <<<"$heads")" '$0 == h { on = 1; next } /^#/ { on = 0 } on && /^- / { n++ } END { print n + 0 }' <<<"$body")"
  if ((hl < 1 || hl > 3)); then
    echo "whats-new: ${f}: one to three highlights, not ${hl}" >&2
    bad=1
  fi
  for label in "${labels[@]}"; do
    if ! awk -v h="$(tail -n 1 <<<"$heads")" '$0 == h { on = 1; next } /^#/ { on = 0 } on { print }' <<<"$body" |
      grep -Fq -- "- **${label}**"; then
      echo "whats-new: ${f}: '$(tail -n 1 <<<"$heads")' needs an item '- **${label}**'" >&2
      bad=1
    fi
  done
  # One sentence per line: a date is refused only in a sentence that also
  # says a decision was made.
  if awk '{ gsub(/[.!?][[:space:]]+/, "&\n"); print }' <<<"$body" | grep -E "$dates" | grep -Eq "$decision"; then
    echo "whats-new: ${f}: no date on a decision" >&2
    bad=1
  fi
  while IFS= read -r line; do
    echo "whats-new: ${f}: a gain without its measure (link it under test/bench/): ${line}" >&2
    bad=1
  done < <(grep -E "$gain" <<<"$body" | grep -v 'test/bench/' || true)
  ((bad == 0)) || return 1
  echo "$hl"
}

# check_pair VERSION checks both files of a final version.
check_pair() {
  local v="$1" en="${en_dir}/${1}.md" fr="${fr_dir}/${1}.fr.md" n_en n_fr bad=0
  for f in "$en" "$fr"; do
    if [[ ! -f "$f" ]]; then
      echo "whats-new: ${f} is missing: version ${v} needs both files (docs/whats-new/README.md)" >&2
      bad=1
    fi
  done
  ((bad == 0)) || return 1
  n_en="$(check_file "$en" en "$v")" || bad=1
  n_fr="$(check_file "$fr" fr "$v")" || bad=1
  ((bad == 0)) || return 1
  if [[ "$n_en" != "$n_fr" ]]; then
    echo "whats-new: ${en} has ${n_en} highlights, ${fr} ${n_fr}: the same in both languages" >&2
    return 1
  fi
  echo "whats-new: ${v}: OK (${n_en} highlights)"
}

# check_all checks every file of both directories.
check_all() {
  local f base v bad=0 versions=""
  for f in "$en_dir"/* "$fr_dir"/*; do
    [[ -e "$f" ]] || continue
    base="${f##*/}"
    if [[ "$f" == "$en_dir/README.md" ]]; then continue; fi
    if [[ "$f" == "$en_dir"/* && "$base" =~ ^([0-9]+\.[0-9]+\.[0-9]+)\.md$ ]] ||
      [[ "$f" == "$fr_dir"/* && "$base" =~ ^([0-9]+\.[0-9]+\.[0-9]+)\.fr\.md$ ]]; then
      versions+="${BASH_REMATCH[1]}"$'\n'
    else
      echo "whats-new: ${f}: not a what's new file (<x.y.z>.md in ${en_dir}, <x.y.z>.fr.md in ${fr_dir}, final versions only)" >&2
      bad=1
    fi
  done
  while IFS= read -r v; do
    [[ -n "$v" ]] || continue
    check_pair "$v" || bad=1
  done < <(sort -uV <<<"$versions")
  return "$bad"
}

# newest FILE prints the newest released version of a CHANGELOG.
newest() {
  grep -m 1 -oE '^## \[[0-9][^]]*\]' "$1" | sed -E 's/^## \[(.*)\]$/\1/' || true
}

# release_rule BASE HEAD: the files of a release pull request's version.
release_rule() {
  local was now final
  was="$(newest "$1")"
  now="$(newest "$2")"
  if [[ -z "$now" || "$now" == "$was" ]]; then
    echo "whats-new: not a release pull request (newest section ${now:-none}): no file needed"
    return 0
  fi
  final="${now%%-*}"
  if before "$final" "$first"; then
    echo "whats-new: ${now} is before ${first}: no file needed"
    return 0
  fi
  echo "whats-new: a release pull request for ${now}: its final ${final} needs its files"
  check_pair "$final"
}

# base_changelog FILE writes the base's CHANGELOG.md into FILE; returns 2
# when there is no pull request to check.
base_changelog() {
  local parent base
  if [[ -n "${GITHUB_ACTIONS:-}" ]]; then
    if [[ "${GITHUB_EVENT_NAME:-}" != pull_request ]]; then
      echo "whats-new: ${GITHUB_EVENT_NAME:-no event}, not a pull request: no release rule" >&2
      return 2
    fi
    if [[ "$(git cat-file -p HEAD | grep -c '^parent ')" -ne 2 ]]; then
      echo "whats-new: HEAD is not the merge commit of a pull request" >&2
      return 1
    fi
    parent="$(git cat-file -p HEAD | sed -n 's/^parent //p' | head -n 1)"
    git fetch --quiet --no-tags --depth=1 origin "$parent"
    git show "${parent}:CHANGELOG.md" >"$1"
    return 0
  fi
  base="${WHATS_NEW_BASE:-origin/main}"
  if ! git rev-parse --verify --quiet "${base}^{commit}" >/dev/null; then
    echo "whats-new: no ${base} to compare with: fetch it, or set WHATS_NEW_BASE" >&2
    return 1
  fi
  git show "$(git merge-base "$base" HEAD):CHANGELOG.md" >"$1"
}

case "${1:-}" in
  --version)
    v="${2:?usage: $0 --version VERSION}"
    final="${v%%-*}"
    if before "$final" "$first"; then
      echo "whats-new: ${v} is before ${first}: no file needed"
      exit 0
    fi
    check_pair "$final"
    ;;
  --release-rule)
    release_rule "${2:?usage: $0 --release-rule BASE_CHANGELOG HEAD_CHANGELOG}" "${3:?usage: $0 --release-rule BASE_CHANGELOG HEAD_CHANGELOG}"
    ;;
  "")
    cd "$(git rev-parse --show-toplevel)"
    bad=0
    check_all || bad=1
    tmp="$(mktemp)"
    trap 'rm -f "$tmp"' EXIT
    rc=0
    base_changelog "$tmp" || rc=$?
    if ((rc == 1)); then
      bad=1
    elif ((rc == 0)); then
      release_rule "$tmp" "${CHANGELOG:-CHANGELOG.md}" || bad=1
    fi
    exit "$bad"
    ;;
  *)
    echo "usage: $0 [--version VERSION | --release-rule BASE_CHANGELOG HEAD_CHANGELOG]" >&2
    exit 2
    ;;
esac
