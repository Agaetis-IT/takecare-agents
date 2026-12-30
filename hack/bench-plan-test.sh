#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/bench-plan.sh, what the bench workflow asks before any job
# can read the model key, in a scratch repository that holds the real bench
# scripts, a chart at 1.2.3-rc.1 and a stub of docker: no registry, no key.
# Covered: each refusal (series, n, max_cost, a script without the cap, a
# tag whose charts or images do not follow), which prints no plan at all;
# the caps' sum, accepted at the cent; caps and time limits doubled above
# five runs; the Coach, planned only when named; a branch builds its images
# and a tag pulls its own; and the workflow's own default series, whose sum
# its max_cost description gives.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
root="$PWD"
failed=0
checked=0
tmp="$(mktemp -d)"
# The status survives the cleanup: a test that died midway never passes.
# shellcheck disable=SC2329 # invoked by the EXIT trap
cleanup() {
  local st=$?
  rm -rf "$tmp"
  exit "$st"
}
trap cleanup EXIT

repo="$tmp/repo"
mkdir -p "$repo/hack" "$repo/charts/takecare" "$tmp/stub"
cp hack/bench-*.sh "$repo/hack/"
printf 'name: takecare\nversion: 1.2.3-rc.1\n' >"$repo/charts/takecare/Chart.yaml"
# docker manifest inspect REF: STUB_ABSENT is an image not published.
# shellcheck disable=SC2016 # the stub's script, expanded when it runs
printf '%s\n' '#!/usr/bin/env bash' 'echo "$*" >>"$STUB_CALLS"' '[[ "$*" != *"${STUB_ABSENT:-no image}"* ]]' >"$tmp/stub/docker"
chmod +x "$tmp/stub/docker"
git -C "$repo" init -q
git -C "$repo" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false \
  commit -q --allow-empty --no-verify -m fixture

five="doc intendant kine mecano guide"
# plan [VAR=value...]: runs the script; sets rc, out (stdout, for
# $GITHUB_OUTPUT), err and summary.
plan() {
  rc=0
  : >"$tmp/summary"
  : >"$tmp/docker-calls"
  out="$(cd "$repo" && env PATH="$tmp/stub:$PATH" STUB_CALLS="$tmp/docker-calls" GITHUB_STEP_SUMMARY="$tmp/summary" \
    SERIES="$five" N=5 MAX_COST=4 REF_TYPE=branch REF_NAME=main "$@" hack/bench-plan.sh 2>"$tmp/err")" || rc=$?
  err="$(cat "$tmp/err")"
  summary="$(cat "$tmp/summary")"
}
result() {
  checked=$((checked + 1))
  if [[ -z "$2" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: %s\n--- stdout\n%s\n--- stderr\n%s\n' "$1" "$2" "$out" "$err"; failed=1; fi
}
# refused NAME WANT_IN_STDERR: exit 1 for that reason, and no plan printed.
refused() {
  local why=""
  [[ "$rc" == 1 ]] || why="exit ${rc}, want 1"
  grep -qF -- "$2" <<<"$err" || why="${why:+$why; }stderr lacks: $2"
  [[ -z "$out" ]] || why="${why:+$why; }a plan was printed"
  result "$1" "$why"
}
# planned NAME WANT_SERIES WANT_IMAGES WANT_IN_SUMMARY: exit 0 and the plan,
# each series as id:cap:minutes.
planned() {
  local why="" got
  [[ "$rc" == 0 ]] || why="exit ${rc}, want 0"
  got="$(sed -n 's/^series=//p' <<<"$out" | jq -r 'map("\(.id):\(.cap):\(.minutes)") | join(" ")')" || true
  [[ "$got" == "$2" ]] || why="${why:+$why; }series ${got}, want $2"
  [[ "$(sed -n 's/^images=//p' <<<"$out")" == "$3" ]] || why="${why:+$why; }images, want $3"
  [[ "$(wc -l <<<"$out" | tr -d ' ')" == 2 ]] || why="${why:+$why; }not two lines"
  grep -qF -- "$4" <<<"$summary" || why="${why:+$why; }the summary lacks: $4"
  result "$1" "$why"
}

all="doc:1.2:90 intendant:0.4:60 kine:0.4:45 mecano:0.4:45 guide:1.2:75"
plan
planned "the five series from a branch: their caps, images built" "$all" build "| in all | 3.6 (accepted: 4) | |"
plan MAX_COST=3.60
planned "max_cost equal to the caps' sum is accepted" "$all" build "| in all | 3.6 (accepted: 3.60) | |"
plan MAX_COST=3.59
refused "max_cost a cent under the caps' sum" "capped at 3.6 USD in all, over the 3.59 USD given"
plan SERIES=kine N=1 MAX_COST=0.4
planned "one series, one run: its whole cap" "kine:0.4:45" build "| kine | 0.4 | 45 |"
plan N=6 MAX_COST=7.2
planned "above five runs, caps and time limits double" \
  "doc:2.4:180 intendant:0.8:120 kine:0.8:90 mecano:0.8:90 guide:2.4:150" build "| in all | 7.2 (accepted: 7.2) | |"
plan N=10 MAX_COST=7.19
refused "ten runs under the doubled sum" "capped at 7.2 USD in all"
plan SERIES=coach MAX_COST=1
planned "the Coach, played when named" "coach:1:130" build "| coach | 1 | 130 |"
plan SERIES="$five coach" MAX_COST=4.60
planned "the Coach beside the five series adds its cap" "$all coach:1:130" build "| in all | 4.6 (accepted: 4.60) | |"
plan SERIES="$five coach"
refused "the Coach beside the five series, over their sum" "capped at 4.6 USD in all, over the 4 USD given"

for n in "" 0 11 05 -1 5.0 "5; id"; do
  plan N="$n"
  refused "n '${n}'" "n must be an integer from 1 to 10"
done
for cost in "" 0,40 -4 4USD .5 1e3; do
  plan MAX_COST="$cost"
  refused "max_cost '${cost}'" "max_cost must be an amount in USD"
done
plan MAX_COST=0
refused "max_cost 0" "over the 0 USD given"

plan SERIES=""
refused "no series" "series must be a space-separated list"
plan SERIES="  "
refused "series of spaces" "no series named"
# shellcheck disable=SC2016 # a literal that must never be expanded
plan SERIES='kine $(id)'
refused "a series that is not a name" "series must be a space-separated list"
plan SERIES="kine nutri"
refused "a series it does not know" "unknown series 'nutri'"
plan SERIES="kine doc kine"
refused "a series named twice" "series 'kine' named twice"

# A script of an older ref, without the cap.
sed '/^MAX_COST=/d' "$root/hack/bench-intendant.sh" >"$repo/hack/bench-intendant.sh"
plan
refused "a series whose script does not read the cap" "hack/bench-intendant.sh does not read BENCH_MAX_COST"
plan SERIES=kine
planned "the other series are not refused for it" "kine:0.4:45" build "| kine |"
cp "$root/hack/bench-intendant.sh" "$repo/hack/"

plan REF_TYPE=tag REF_NAME=v1.2.3-rc.1
planned "a tag pulls the images it published" "$all" pull "Benches asked on \`v1.2.3-rc.1\`"
why=""
[[ "$(wc -l <"$tmp/docker-calls" | tr -d ' ')" == 8 ]] || why="$(cat "$tmp/docker-calls")"
if grep -qv '^manifest inspect ghcr.io/agaetis-it/takecare-agents-.*:1\.2\.3-rc\.1$' "$tmp/docker-calls"; then why="$(cat "$tmp/docker-calls")"; fi
result "each of the demo's eight images is looked up at the tag's version" "$why"
plan REF_TYPE=tag REF_NAME=v1.2.3-rc.1 STUB_ABSENT=mcp-code
refused "a tag with an image not published" "the image takecare-agents-mcp-code:1.2.3-rc.1 cannot be read"
plan REF_TYPE=tag REF_NAME=v1.2.3
refused "a tag its charts do not name" "the charts of v1.2.3 do not name 1.2.3"
plan REF_TYPE=tag REF_NAME=v1.2.3-rc.1 STUB_ABSENT=mcp-code IMAGES_CHECK=0
planned "IMAGES_CHECK=0 skips the registry" "$all" pull "images: pull"

# The workflow's own default, and the sum its max_cost description gives.
workflow=.github/workflows/bench.yaml
plan SERIES="$(sed -n 's/^        default: \([a-z].*\)$/\1/p' "$workflow")" MAX_COST="$(sed -n 's/.*series are capped at \([0-9.]*\) in all.*/\1/p' "$workflow")"
planned "the workflow's default series fit the sum its max_cost description gives" "$all" build "| in all | 3.6 (accepted: 3.60) | |"

# Every case ran: a case lost on the way is a failure, not a pass.
((checked == 36)) || { echo "FAIL  ${checked} checks ran, want 36"; failed=1; }
exit "$failed"
