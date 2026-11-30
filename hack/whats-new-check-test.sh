#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/whats-new-check.sh on files written in a temporary directory:
# a good pair passes; a missing file, a missing French file, four
# highlights, a count that differs between the languages, a wrong
# version, a missing label, a dated decision and an unmeasured gain fail;
# a measured gain passes; the release rule asks for the files of a
# release pull request's final, not of a pull request that cuts nothing
# or a version before 0.6.0.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0

# en VERSION [HIGHLIGHTS...]: an English file with these highlights.
en() {
  local v="$1"
  shift
  printf -- '---\nversion: %s\ndate: 2026-12-10\n---\n\n## Highlights\n\n' "$v"
  printf -- '- %s\n' "$@"
  printf -- '\n## Roles and levels\n\n- The Mécano reaches Apprentice.\n\n## What comes next\n\n'
  printf -- '- **Done**: the Mécano.\n- **Now**: the Psy.\n- **Next**: the Coach.\n- **Later**: the Nutri.\n'
}
fr() {
  local v="$1"
  shift
  printf -- '---\nversion: %s\ndate: 2026-12-10\n---\n\n## Points forts\n\n' "$v"
  printf -- '- %s\n' "$@"
  printf -- '\n## Rôles et niveaux\n\n- Le Mécano passe Apprenti.\n\n## La suite\n\n'
  printf -- '- **Livré** : le Mécano.\n- **Maintenant** : le Psy.\n- **Bientôt** : le Coach.\n- **Plus tard** : le Nutri.\n'
}

# case_dir NAME: a fresh pair of directories for one case.
case_dir() {
  rm -rf "${tmp:?}/$1"
  mkdir -p "$tmp/$1/en" "$tmp/$1/fr"
  echo "$tmp/$1"
}
run() { # DIR ARGS...: the check on DIR's files.
  local d="$1"
  shift
  WHATS_NEW_EN="$d/en" WHATS_NEW_FR="$d/fr" hack/whats-new-check.sh "$@" >"$tmp/out" 2>&1
}
passes() { # NAME DIR ARGS...
  local name="$1"
  shift
  if run "$@"; then echo "PASS  ${name}"; else echo "FAIL  ${name}"; cat "$tmp/out"; failed=1; fi
}
fails() { # NAME WANT DIR ARGS...: fails, saying WANT.
  local name="$1" want="$2"
  shift 2
  if run "$@"; then
    echo "FAIL  ${name}: passed"
    failed=1
  elif ! grep -Fq -- "$want" "$tmp/out"; then
    echo "FAIL  ${name}: no '${want}' in:"
    cat "$tmp/out"
    failed=1
  else
    echo "PASS  ${name}"
  fi
}

d="$(case_dir good)"
en 0.6.0 "One." "Two." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." "Deux." >"$d/fr/0.6.0.fr.md"
passes "a good pair" "$d" --version 0.6.0
passes "a release candidate reads its final's files" "$d" --version 0.6.0-rc.1
passes "a version before 0.6.0 needs no file" "$d" --version 0.5.1
fails "a later version needs its files" "0.7.0.md is missing" "$d" --version 0.7.0

d="$(case_dir no-fr)"
en 0.6.0 "One." >"$d/en/0.6.0.md"
fails "a missing French file" "0.6.0.fr.md is missing" "$d" --version 0.6.0

d="$(case_dir four)"
en 0.6.0 "One." "Two." "Three." "Four." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." "Deux." "Trois." "Quatre." >"$d/fr/0.6.0.fr.md"
fails "four highlights" "one to three highlights, not 4" "$d" --version 0.6.0

d="$(case_dir none)"
en 0.6.0 >"$d/en/0.6.0.md"
sed -i.bak '/^- $/d' "$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "no highlight" "one to three highlights, not 0" "$d" --version 0.6.0

d="$(case_dir mismatch)"
en 0.6.0 "One." "Two." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "a count that differs" "the same in both languages" "$d" --version 0.6.0

d="$(case_dir version)"
en 0.6.1 "One." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "a wrong version" "the front matter's version must be 0.6.0" "$d" --version 0.6.0

d="$(case_dir label)"
en 0.6.0 "One." | sed '/\*\*Later\*\*/d' >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "a missing label" "needs an item '- **Later**'" "$d" --version 0.6.0

d="$(case_dir heading)"
en 0.6.0 "One." | sed 's/^## Roles and levels$/## Roles/' >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "a wrong heading" "the headings must be" "$d" --version 0.6.0

d="$(case_dir decision)"
en 0.6.0 "Decided on 2026-11-30, the Mécano ships." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "a dated decision" "no date on a decision" "$d" --version 0.6.0

d="$(case_dir decision-fr)"
en 0.6.0 "One." >"$d/en/0.6.0.md"
fr 0.6.0 "Décidé le 30 novembre, le Mécano arrive." >"$d/fr/0.6.0.fr.md"
fails "a dated decision in French" "no date on a decision" "$d" --version 0.6.0

d="$(case_dir gain)"
en 0.6.0 "Diagnoses are 40% faster." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
fails "an unmeasured gain" "a gain without its measure" "$d" --version 0.6.0

d="$(case_dir gain-x)"
en 0.6.0 "One." >"$d/en/0.6.0.md"
fr 0.6.0 "Des diagnostics x2 plus rapides." >"$d/fr/0.6.0.fr.md"
fails "an unmeasured x2" "a gain without its measure" "$d" --version 0.6.0

d="$(case_dir measured)"
en 0.6.0 "Diagnoses take 30% fewer tokens ([bench](../../test/bench/doc-0.6.0.json))." >"$d/en/0.6.0.md"
fr 0.6.0 "Un diagnostic coûte 30 % de jetons en moins ([bench](../../test/bench/doc-0.6.0.json))." >"$d/fr/0.6.0.fr.md"
passes "a measured gain" "$d" --version 0.6.0

d="$(case_dir stray)"
en 0.6.0 "One." >"$d/en/0.6.0.md"
fr 0.6.0 "Un." >"$d/fr/0.6.0.fr.md"
en 0.6.0-rc.1 "One." >"$d/en/0.6.0-rc.1.md"
printf '# What is new\n' >"$d/en/README.md"
fails "a release candidate's file in every-file mode" "not a what's new file" "$d"

# The release rule, on two CHANGELOG.md files.
cl() { printf '# Changelog\n\n## [Unreleased]\n\n%s\n' "$1"; }
cl $'## [0.5.0] - 2026-11-26\n\n- Five.' >"$tmp/base.md"
cl $'## [0.6.0] - 2026-12-10\n\n- Six.\n\n## [0.5.0] - 2026-11-26' >"$tmp/release.md"
cl $'## [0.6.0-rc.1] - 2026-12-08\n\n- Six.\n\n## [0.5.0] - 2026-11-26' >"$tmp/rc.md"
cl $'## [0.5.1] - 2026-11-28\n\n- Five, fixed.\n\n## [0.5.0] - 2026-11-26' >"$tmp/patch.md"
passes "a pull request that cuts nothing needs no file" "$(case_dir empty)" --release-rule "$tmp/base.md" "$tmp/base.md"
fails "a release pull request needs its files" "0.6.0.md is missing" "$(case_dir empty)" --release-rule "$tmp/base.md" "$tmp/release.md"
fails "a release candidate's pull request needs its final's files" "0.6.0.md is missing" "$(case_dir empty)" --release-rule "$tmp/base.md" "$tmp/rc.md"
passes "a release pull request with its files" "$tmp/good" --release-rule "$tmp/base.md" "$tmp/release.md"
passes "a release before 0.6.0 needs no file" "$(case_dir empty)" --release-rule "$tmp/base.md" "$tmp/patch.md"

# The repository's own files, every-file mode without the release rule.
if WHATS_NEW_BASE=HEAD hack/whats-new-check.sh >"$tmp/out" 2>&1; then
  echo "PASS  the repository's files"
else
  echo "FAIL  the repository's files"
  cat "$tmp/out"
  failed=1
fi
exit "$failed"
