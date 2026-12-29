#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Counts the checks of hack/chart-smoke.sh and hack/e2e.sh without a
# cluster, and fails when a total written in them is not the number
# counted, so that it is corrected before the push rather than after a
# whole cluster run.
#
# Each phase runs for real, in a temporary copy of the tree, with check and
# check_not only counting, and with every command that reaches a cluster,
# Docker or the network replaced by a stub: as a function, and first in
# PATH. The number read is the one the script prints itself on its last
# line, which a phase that stops half way never prints. The loops over a
# file of the repository (the rows of rules-args.json) read the real file.
#
# What this cannot see: a check that runs or not depending on what the
# cluster answers. The real runs keep their exact totals for that.
# Usage: hack/check-count.sh [TREE]   (default: this repository; TREE is the
# root of a git work tree, its uncommitted files are counted too)
# CHECK_COUNT_TIMEOUT is each phase's limit in seconds (default 120).
# shellcheck disable=SC2016 # single quotes: text of the scripts read, and perl
set -euo pipefail

tree="${1:-$(git rev-parse --show-toplevel)}"
limit="${CHECK_COUNT_TIMEOUT:-120}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/tree" "$tmp/stubs" "$tmp/home" "$tmp/scratch" "$tmp/runs"

# The copy: every file git does not ignore, a deleted one left out.
(cd "$tree" && git ls-files -z -co --exclude-standard | perl -0 -ne 'chomp; print "$_\0" if -e || -l' |
  tar --null -T - -cf -) | tar -xf - -C "$tmp/tree"

for c in kubectl k3d docker make curl helm go openssl caffeinate sleep; do
  printf '#!/bin/sh\necho stub\n' >"$tmp/stubs/$c"
done
printf '#!/bin/sh\necho "%s"\n' "$tmp/tree" >"$tmp/stubs/git"
chmod +x "$tmp"/stubs/*

# The hack scripts the two scripts run (demo.sh, dump.sh…) are stubs in the
# copy; those they source stay.
for f in "$tmp"/tree/hack/*.sh; do
  name="hack/${f##*/}"
  case "$name" in hack/chart-smoke.sh | hack/e2e.sh) continue ;; esac
  grep -qxF "source $name" "$tmp/tree/hack/chart-smoke.sh" "$tmp/tree/hack/e2e.sh" || cp "$tmp/stubs/docker" "$f"
done

cat >"$tmp/overrides.sh" <<'SH'
set +euo pipefail
trap - EXIT
check() { checks=$((checks + 1)); }
if declare -F check_not >/dev/null; then check_not() { checks=$((checks + 1)); }; fi
seq() { echo 1; }
sleep() { :; }
kill() { :; }
kubectl() { echo stub; }
curl() { echo stub; }
SH

# Runs a command in a process group of its own, killed whole at the limit
# and at the end (macOS has not always had timeout).
bounded='my $t = shift; my $p = fork; if (!$p) { setpgrp; exec @ARGV; exit 127 }
  $SIG{ALRM} = $SIG{INT} = $SIG{TERM} = sub { kill "KILL", $p; kill "KILL", -$p; exit 124 };
  alarm $t; waitpid $p, 0; my $rc = $?; kill "KILL", -$p; exit($rc >> 8)'

failed=0
fail() { echo "check-count: $*" >&2; failed=1; }

# start SCRIPT PHASE VARIABLE COMMAND: counts one phase, in the background.
# The script's text stops before its final case, which COMMAND replaces.
start() {
  local run="$tmp/runs/${1##*/}.$2" cut
  printf '%s %s %s\n' "$1" "$2" "$3" >>"$tmp/list"
  cut="$(grep -n '^case "\${1:-' "$tmp/tree/$1" | cut -d: -f1)"
  [[ "$cut" =~ ^[0-9]+$ ]] || { echo "no single final case in $1" >"$run.out"; return 0; }
  {
    head -n "$((cut - 1))" "$tmp/tree/$1" | sed 's#/dev/tcp/#/dev/null/#g'
    cat "$tmp/overrides.sh"
    printf '%s\n' "$4"
  } >"$run.sh"
  (cd "$tmp/tree" && perl -e "$bounded" "$limit" env PATH="$tmp/stubs:$PATH" HOME="$tmp/home" TMPDIR="$tmp/scratch" \
    KUBECONFIG="$tmp/no-such-kubeconfig" HELM="$tmp/stubs/helm" RUN_CAFFEINATED=external \
    bash "$run.sh" >"$run.out" 2>&1 </dev/null) || [[ $? -ne 124 ]] || : >"$run.stopped" &
}

# The smoke's phases are the lines of its final case that give a total, so
# that a phase added there is counted; the e2e is one phase.
smoke=hack/chart-smoke.sh
while read -r phase command; do
  variable="${command#*\$}"
  start "$smoke" "$phase" "${variable%% *}" "$command"
done < <(sed -nE 's/^  ([a-z-]+)\) (CHECKS_EXPECTED=\$CHECKS_[A-Z_]+ [a-z_]+) ;;$/\1 \2/p' "$tmp/tree/$smoke")
start hack/e2e.sh run CHECKS_EXPECTED run
wait

while read -r total; do
  grep -q "^$smoke [a-z-]* $total\$" "$tmp/list" || fail "$smoke: $total is declared, but no phase of the final case was counted for it"
done < <(grep -E '^CHECKS_' "$tmp/tree/$smoke" | grep -oE 'CHECKS_[A-Z_]+=[0-9]+' | cut -d= -f1)
grep -q "^$smoke " "$tmp/list" || fail "$smoke: no phase found in its final case"

while read -r script phase variable; do
  out="$tmp/runs/${script##*/}.$phase.out"
  # Whatever it printed: a phase cut at its limit has no number.
  if [[ -e "${out%.out}.stopped" ]]; then
    fail "$script, phase $phase: stopped at its limit of ${limit}s, nothing was counted"
    continue
  fi
  line="$(grep -E '^checks: [0-9]+ run(, all passed| \(expected [0-9]+\), 0 failed)$' "$out" || true)"
  if [[ ! "$line" =~ ^checks:\ ([0-9]+)\ run(,\ all\ passed|\ \(expected\ ([0-9]+)\),\ 0\ failed)$ ]]; then
    fail "$script, phase $phase: it did not reach its end, nothing was counted; its last lines:"
    tail -5 "$out" >&2
    continue
  fi
  counted="${BASH_REMATCH[1]}" declared="${BASH_REMATCH[3]:-${BASH_REMATCH[1]}}"
  if [[ "$counted" -eq 0 ]]; then
    fail "$script, phase $phase: no check counted"
  elif [[ "$counted" -ne "$declared" ]]; then
    fail "$script, phase $phase: $variable declares $declared checks, $counted counted"
  else
    echo "check-count: $script, phase $phase: $counted checks, as declared"
  fi
done <"$tmp/list"
exit "$failed"
