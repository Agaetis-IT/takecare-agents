#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Runs `k3d image import --mode direct` with a time limit, and once more when
# it fails or hangs: the only way the scripts of hack/ import an image.
#
# Direct mode loads the images into each node, with no tools node and no
# tarball on a shared volume: in k3d's default tools-node mode, the nodes
# once could not open that tarball right after the cluster was created, and
# k3d still exited 0. But direct mode can hang for ever (k3d v5.9.0): k3d may
# take a node's `ctr image import` for finished before it has started
# (https://github.com/k3d-io/k3d/issues/1756), nothing reads that node's copy
# of the images any more, and the copy to every node waits for it. A chart
# smoke printed "Failed to copy read stream", then nothing for 43 minutes,
# until its job's limit. An import may run twice: the nodes keep what they
# already hold.
#
#   hack/k3d-import.sh -c CLUSTER IMAGE...
#
# K3D_IMPORT_TIMEOUT is the limit of one attempt, in seconds. Measured in 25
# CI jobs of 2027-01-01, each figure with the steps around the import, so
# above its own time:
#   the 5 third-party images           26 imports, median 86 s, slowest 100 s
#   the chart smoke's 10 images        16 imports, median 33 s, slowest 38 s
#   the demo's 8 images                 9 imports, median 6 s, slowest 8 s
# 300 s is three times the slowest; a slower machine can raise it.
# K3D_IMPORT_GRACE is how long a stopped import has to end before SIGKILL.
#
# macOS has no `timeout` command, and its bash is 3.2: the import runs as a
# job with its own process group, which is stopped as a whole. Exits with the
# second attempt's code, 124 when that one hung.
set -euo pipefail

limit="${K3D_IMPORT_TIMEOUT:-300}"
grace="${K3D_IMPORT_GRACE:-5}"

say() { printf 'k3d-import: %s\n' "$*" >&2; }

(($# > 0)) || { say "usage: $0 -c CLUSTER IMAGE..."; exit 2; }
for n in "$limit" "$grace"; do
  [[ "$n" =~ ^[1-9][0-9]*$ ]] || { say "K3D_IMPORT_TIMEOUT and K3D_IMPORT_GRACE must be whole seconds above 0, got '${n}'"; exit 2; }
done

pid=""
# stop_group ends what is left of the attempt's process group: SIGTERM, then
# SIGKILL after the grace. It fails when something outlives both.
stop_group() {
  local signal end
  [[ -n "$pid" ]] || return 0
  for signal in TERM KILL; do
    kill -s "$signal" -- "-$pid" 2>/dev/null || return 0
    end=$((SECONDS + grace))
    while kill -0 -- "-$pid" 2>/dev/null; do
      ((SECONDS <= end)) || break
      sleep 0.1
    done
  done
  ! kill -0 -- "-$pid" 2>/dev/null
}
# The group does not get the terminal's Ctrl-C: pass every stop on to it.
# On SIGINT, end by SIGINT: a calling bash that got the Ctrl-C too stops only
# if its child died of it, and goes on after a plain exit 130. SIGHUP and
# SIGTERM need no such care: they end the calling bash whatever its child does.
trap 'stop_group || true' EXIT
trap 'exit 129' HUP
trap 'stop_group || true; trap - INT EXIT; kill -INT $$' INT
trap 'exit 143' TERM

command=(k3d image import --mode direct "$@")
for attempt in 1 2; do
  start=$SECONDS
  # Job control gives the job its own process group; off again at once, so
  # that bash does not report the job.
  set -m
  "${command[@]}" </dev/null &
  pid=$!
  set +m
  hung=""
  while kill -0 "$pid" 2>/dev/null; do
    # SECONDS counts clock ticks, the first maybe milliseconds after the
    # start: only one more than the limit means that it has passed in full.
    if ((SECONDS - start > limit)); then
      hung=1
      break
    fi
    sleep 0.2
  done
  spent=$((SECONDS - start))
  if [[ -n "$hung" ]]; then
    stop_group || { say "attempt ${attempt} of 2 hung and cannot be stopped (process group ${pid}): ${command[*]}"; exit 124; }
    rc=124 what="hung, stopped after ${spent} s (limit ${limit} s)"
    wait "$pid" 2>/dev/null || true
  else
    rc=0
    wait "$pid" 2>/dev/null || rc=$?
    what="failed after ${spent} s (exit ${rc})"
  fi
  if ((rc == 0)); then
    pid=""
    ((attempt == 1)) || say "attempt 2 of 2 succeeded after ${spent} s"
    exit 0
  fi
  stop_group || true
  pid=""
  say "attempt ${attempt} of 2 ${what}: ${command[*]}"
  ((attempt == 2)) || say "running it once more"
done
say "giving up; K3D_IMPORT_TIMEOUT sets the limit, in seconds"
exit "$rc"
