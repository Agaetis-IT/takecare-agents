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
# Docker or the network replaced by a stub. The phases' PATH is one folder:
# the stubs, and links to the text tools they need. The real PATH is never
# behind it, so nothing real is found, even once that folder is gone, except
# by an absolute path, "command -p" or a login shell, which these scripts must
# not use. A command that is neither a stub nor a linked tool is recorded, and its phase
# is refused by the command's name: no number is taken from it. The phases
# are stopped before anything is removed, when the script is killed too.
#
# The number read is the one the script prints itself on its last line, which
# a phase that stops half way never prints. The loops over a file of the
# repository (the rows of rules-args.json) read the real file.
#
# What this cannot see: a check that runs or not depending on what the
# cluster answers. The real runs keep their exact totals for that. A check
# inside a "for i in $(seq N)" is refused, not unseen: seq gives one turn here,
# so that a right total does not match; loop over a written list instead. A
# command this machine lacks is not refused when xargs starts it or the
# script's top level calls it, and "command -v" is never recorded.
# Usage: hack/check-count.sh [TREE]   (default: this repository; TREE is the
# root of a git work tree, its uncommitted files are counted too)
# CHECK_COUNT_TIMEOUT is each phase's limit in seconds (default 120).
# shellcheck disable=SC2016 # single quotes: text of the scripts read, and perl
set -euo pipefail

# The tools the phases run for real: text and files, and the shell itself.
tools=(awk base64 bash cat cut date find grep head jq mkdir rm sed shasum sort tail tr uniq wc xargs)
for c in git tar perl mktemp "${tools[@]}"; do
  [[ "$(type -P "$c")" == /* ]] || { echo "check-count: $c is needed, and is not in PATH" >&2; exit 1; }
done
# Without jq the table's rows are lost, and the count is short of them.
[[ "$(jq -n '1 + 1' 2>/dev/null)" == 2 ]] || { echo "check-count: jq is needed, and does not work" >&2; exit 1; }

tree="${1:-$(git rev-parse --show-toplevel)}"
limit="${CHECK_COUNT_TIMEOUT:-120}"
tmp=""
# The phases end before their folder is removed; a second signal waits.
# shellcheck disable=SC2329 # called by the EXIT trap
stop() {
  local running
  trap '' HUP INT TERM
  running="$(jobs -pr)"
  # shellcheck disable=SC2086 # one word per process
  [[ -z "$running" ]] || kill $running 2>/dev/null || true
  wait
  rm -rf "$tmp"
}
trap stop EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
tmp="$(mktemp -d "${TMPDIR:-/tmp}/check-count.XXXXXX")"
mkdir "$tmp/tree" "$tmp/stubs" "$tmp/home" "$tmp/scratch" "$tmp/runs"

# The copy: every file git does not ignore, a deleted one left out.
(cd "$tree" && git ls-files -z -co --exclude-standard | perl -0 -ne 'chomp; print "$_\0" if -e || -l' |
  tar --null -T - -cf -) | tar -xf - -C "$tmp/tree"

for c in kubectl k3d docker make curl helm go openssl caffeinate sleep df free; do
  printf '#!/bin/sh\necho stub\n' >"$tmp/stubs/$c"
done
printf '#!/bin/sh\necho "%s"\n' "$tmp/tree" >"$tmp/stubs/git"
# macOS' mktemp does not follow TMPDIR when it is given no template.
printf '#!/bin/sh\ncase "$*" in "" | -d) set -- "$@" "%s/tmp.XXXXXX" ;; esac\nexec "%s" "$@"\n' \
  "$tmp/scratch" "$(type -P mktemp)" >"$tmp/stubs/mktemp"
printf '#!/bin/sh\necho "${0##*/}" >>"$CHECK_COUNT_UNKNOWN"\nexit 127\n' >"$tmp/unknown"
chmod +x "$tmp"/stubs/* "$tmp/unknown"
for c in "${tools[@]}"; do ln -s "$(type -P "$c")" "$tmp/stubs/$c"; done
# Every other command of the real PATH records its name instead of running;
# one this machine does not have goes to command_not_found_handle, which
# macOS' bash 3.2 does not call and CI's bash does.
perl -e 'my ($to, $unknown) = @ARGV;
  for my $dir (grep { m{^/} } split /:/, $ENV{PATH}) {
    opendir my $d, $dir or next;
    for (readdir $d) { symlink $unknown, "$to/$_" if !-l "$to/$_" && !-e _ && -f "$dir/$_" && -x _ }
  }' "$tmp/stubs" "$tmp/unknown"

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
command_not_found_handle() { echo "$1" >>"$CHECK_COUNT_UNKNOWN"; return 127; }
export -f command_not_found_handle
SH

# Runs a command in a process group of its own, killed whole at the limit, at
# the end and when this process is stopped; it returns once the group is gone
# (macOS has not always had timeout). The signals are held around the fork, so
# that none arrives between the start of the group and its handlers.
bounded='use POSIX qw(:signal_h);
  my ($t, $stopped) = splice @ARGV, 0, 2;
  my $held = POSIX::SigSet->new(SIGHUP, SIGINT, SIGTERM);
  sigprocmask(SIG_BLOCK, $held);
  defined(my $p = fork) or exit 1;
  if (!$p) { setpgrp; sigprocmask(SIG_UNBLOCK, $held); exec @ARGV; exit 127 }
  my $end = sub { kill "KILL", -$p; for (1 .. 500) { kill(0, -$p) or last; select undef, undef, undef, 0.01 } };
  my $cut = sub { kill "KILL", $p, -$p; waitpid $p, 0; $end->() };
  $SIG{HUP} = $SIG{INT} = $SIG{TERM} = sub { $cut->(); exit 143 };
  $SIG{ALRM} = sub { $cut->(); open my $f, ">", $stopped; exit 124 };
  sigprocmask(SIG_UNBLOCK, $held);
  alarm $t; waitpid $p, 0; my $rc = $?; $end->(); exit($rc >> 8)'

failed=0
fail() { echo "check-count: $*" >&2; failed=1; }

# start SCRIPT PHASE VARIABLE COMMAND: counts one phase, in the background.
# The script's text stops before its final case, which COMMAND replaces.
start() {
  local run="$tmp/runs/${1##*/}.$2" cut
  printf '%s %s %s\n' "$1" "$2" "$3" >>"$tmp/list"
  printf '%s\n' "$4" >>"$tmp/commands"
  cut="$(grep -n '^case "\${1:-' "$tmp/tree/$1" | cut -d: -f1)"
  [[ "$cut" =~ ^[0-9]+$ ]] || { echo "no single final case in $1" >"$run.out"; return 0; }
  {
    head -n "$((cut - 1))" "$tmp/tree/$1" | sed 's#/dev/tcp/#/dev/null/#g'
    cat "$tmp/overrides.sh"
    printf '%s\n' "$4"
  } >"$run.sh"
  # exec: the job is the perl itself, which stop signals.
  (cd "$tmp/tree" && exec perl -e "$bounded" "$limit" "$run.stopped" env -u BASH_ENV PATH="$tmp/stubs" \
    HOME="$tmp/home" TMPDIR="$tmp/scratch" CHECK_COUNT_UNKNOWN="$run.unknown" \
    KUBECONFIG="$tmp/no-such-kubeconfig" HELM="$tmp/stubs/helm" RUN_CAFFEINATED=external \
    bash "$run.sh" >"$run.out" 2>&1 </dev/null) &
}

# The smoke's phases are the lines of its final case that give a total, so
# that a phase added there is counted; the e2e is one phase.
smoke=hack/chart-smoke.sh
while read -r phase command; do
  variable="${command#*\$}"
  start "$smoke" "$phase" "${variable%% *}" "$command"
done < <(sed -nE 's/^  ([A-Za-z0-9_-]+)\) (CHECKS_EXPECTED=\$CHECKS_[A-Za-z0-9_]+ [A-Za-z0-9_]+) ;;$/\1 \2/p' "$tmp/tree/$smoke")
start hack/e2e.sh run CHECKS_EXPECTED run
wait

while read -r total; do
  grep -q "^$smoke [^ ]* $total\$" "$tmp/list" || fail "$smoke: $total is declared, but no phase of the final case was counted for it"
done < <(grep -E '^CHECKS_' "$tmp/tree/$smoke" | grep -oE 'CHECKS_[A-Za-z0-9_]+=[0-9]+' | cut -d= -f1)
# A phase the pattern above does not read is named, never skipped.
while read -r command; do
  grep -qxF -- "$command" "$tmp/commands" || fail "$smoke: the final case runs \"$command\", which was not counted: write it as a phase of its own, NAME) $command ;;"
done < <(sed -n '/^case "\${1:-/,$p' "$tmp/tree/$smoke" | grep -oE 'CHECKS_EXPECTED=[^ ;]+ +[^ ;]+')
grep -q "^$smoke " "$tmp/list" || fail "$smoke: no phase found in its final case"

while read -r script phase variable; do
  out="$tmp/runs/${script##*/}.$phase.out"
  # Whatever it printed: a phase cut at its limit has no number.
  if [[ -e "${out%.out}.stopped" ]]; then
    fail "$script, phase $phase: stopped at its limit of ${limit}s, nothing was counted"
    continue
  fi
  # Its number may be wrong, and must not be written as a total.
  if [[ -s "${out%.out}.unknown" ]]; then
    fail "$script, phase $phase: nothing was counted, it calls what is neither a stub nor a linked tool of hack/check-count.sh: $(sort -u "${out%.out}.unknown" | tr '\n' ' ')"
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
