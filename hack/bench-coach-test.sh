#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/bench-coach.sh, the Coach bench, with stubs of kubectl, the
# scenario player, hack/demo.sh and hack/dump.sh
# (hack/testdata/bench-coach/): no cluster, no model, no wait. Covered: a
# good series passes its bar and writes a report without a text of the
# agent's; a pass that is not ok, and it alone, has the agent's words in a
# file beside the report, bounded, also when the series stops early; each
# scenario's scenery, Coach and expected checks; a pass whose findings are
# not the scenery's, one the player fails and one that did not complete are
# not ok; a Coach that gets no review of its own stops the bench; the cost
# cap is checked after every run, the first and the last included, and says
# when it is exceeded; a window too far away is not waited for; a demo that is not Ready or that has a Coach stops it before
# any change; the demo is put back, and its Intendants once the Coach's
# agent is gone, which a read that failed does not say; a second signal does
# not cut that; an Intendant suspended already is named.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
fixtures="${PWD}/hack/testdata/bench-coach"
script="${PWD}/hack/bench-coach.sh"
failed=0
checked=0
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# play NAME N [VAR=value...]: runs the bench in a scratch repository; sets
# rc, out (stdout and stderr), calls (the stubs' log) and dir.
play() {
  local n="$2" id
  dir="${tmp}/${1// /-}"
  shift 2
  mkdir -p "$dir/repo/hack" "$dir/repo/bin" "$dir/repo/test/scenarios" "$dir/stub" "$dir/state"
  cp "$script" "$dir/repo/hack/bench-coach.sh"
  cp "$fixtures/kubectl" "$dir/stub/"
  cp "$fixtures/player" "$dir/player"
  printf '%s\n' 'power_guard() { :; }' >"$dir/repo/hack/run-window.sh"
  # shellcheck disable=SC2016 # the stubs' scripts, expanded when they run
  printf '%s\n' '#!/usr/bin/env bash' 'echo "dump $*" >>"${STUB_DIR}/calls"' 'echo /tmp/dump-stub' >"$dir/repo/hack/dump.sh"
  # shellcheck disable=SC2016
  printf '%s\n' '#!/usr/bin/env bash' 'echo "demo $*" >>"${STUB_DIR}/calls"' \
    '[[ -z "${STUB_SIGNAL:-}" || "$*" != "scenario proxy-timeout" ]] || kill "-${STUB_SIGNAL}" "$PPID"' >"$dir/repo/hack/demo.sh"
  chmod +x "$dir/repo/hack/dump.sh" "$dir/repo/hack/demo.sh"
  for id in peak-ceiling peak-ready peak-mute-metrics; do
    printf 'id: %s\nversion: 1\n' "$id" >"$dir/repo/test/scenarios/${id}.yaml"
  done
  : >"$dir/repo/bin/takecare-demo.kubeconfig"
  : >"$dir/state/calls"
  git -C "$dir/repo" init -q
  git -C "$dir/repo" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false \
    commit -q --allow-empty --no-verify -m fixture
  rc=0
  out="$(cd "$dir/repo" && env PATH="$dir/stub:$PATH" STUB_DIR="$dir/state" COACH_SCORER="$dir/player" BENCH_DIR="$dir/reports" \
    BENCH_POLL_SECONDS=0 BENCH_NO_WAIT=1 BENCH_SETTLE_SECONDS=20 BENCH_SCENARIO="" BENCH_MIN="" BENCH_MAX_COST="" "$@" \
    hack/bench-coach.sh "$n" </dev/null 2>&1)" || rc=$?
  calls="$(cat "$dir/state/calls")"
}

# check NAME WANT_RC WANT_IN_OUTPUT [WANT_IN_CALLS]
check() {
  checked=$((checked + 1))
  local why=""
  [[ "$rc" == "$2" ]] || why="exit ${rc}, want $2"
  grep -qF -- "$3" <<<"$out" || why="${why:+$why; }the output lacks: $3"
  [[ -z "${4:-}" ]] || grep -qF -- "$4" <<<"$calls" || why="${why:+$why; }the calls lack: $4"
  if [[ -z "$why" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: %s\n%s\n--- calls\n%s\n' "$1" "$why" "$out" "$calls"; failed=1; fi
}
# is NAME GOT WANT
is() {
  checked=$((checked + 1))
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: got %s, want %s\n' "$1" "$2" "$3"; failed=1; fi
}
report() { jq -c "$1" "$dir"/reports/coach-report-*.json 2>&1 || true; }
# words: the files of the agent's words, one a line.
words() { find "$dir/reports" -name 'coach-words-*' 2>/dev/null; }
# changes: what the bench changed on the demo, in order.
changes() { grep -E '^(demo |apply |kubectl .*delete )' <<<"$calls" | sed -E 's/^kubectl -n takecare-system //; s/ --.*//' | paste -sd ';' -; }

play "a good series" 2 BENCH_MIN=2
check "a good series passes BENCH_MIN=2" 0 "OK: 2/2 · played 2"
is "the report: the scenario, the counts and the cost of both runs of each pass" \
  "$(report '[.bench, .scenario, .n, .ok, .played, .totalCost, .median.durationSeconds, .runs[0].checks, .runs[0].declared.published]')" \
  '["coach","peak-ceiling@1",2,2,2,0.04,40,["D-ZERO","H-MAX","P-HPA","R-QUO"],true]'
is "no text of the agent's is in the report" "$(grep -c 'a text of the agent' "$dir"/reports/coach-report-*.json || true)" 0
is "no file of words when every pass is ok, and none asked for" "$(words | wc -l | tr -d ' ') $(grep -c '^player words' <<<"$calls" || true)" "0 0"
is "one incident, a new Coach at each pass, then the demo put back" "$(changes)" \
  "demo scenario peak-ceiling;demo incident;delete takecarecoach coach;apply TakeCareCoach;apply TakeCarePeakReview;delete takecarecoach coach;apply TakeCareCoach;apply TakeCarePeakReview;delete takecarecoach coach;delete takecareconnector bench-metrics-mute;demo scenario proxy-timeout"
# steps: the Intendants' patches, and what must be around them.
steps() { grep -E 'patch takecareintendant|get agents.kagent.dev|^demo ' <<<"$calls" | sed -E 's/^kubectl -n [a-z-]+ //; s/ --type=merge -p / /; s/get agents.*/agent?/' | paste -sd ';' -; }
is "the Intendants are suspended before the first change, given their former value once the Coach's agent is gone; one suspended already is left" "$(steps)" \
  'patch takecareintendant intendant {"spec":{"suspend":true}};patch takecareintendant second {"spec":{"suspend":true}};demo scenario peak-ceiling;demo incident;demo scenario proxy-timeout;agent?;agent?;patch takecareintendant intendant {"spec":{"suspend":null}};patch takecareintendant second {"spec":{"suspend":false}}'
is "an Intendant suspended already is named at the start" "$(grep -c 'the Intendant asleep is suspended already and stays so' <<<"$out" || true)" 1
is "the agent's name is the operator's" "$(sed -n 's/^const CoachAgentPrefix = "\(.*\)"$/\1coach/p' api/v1alpha1/takecarecoach_types.go)" takecare-coach-coach
is "the Coach's peaks: the one played, the coming one at 300 %, both on the quiet window" \
  "$(sed -n 's/^  peaks: //p' "$dir/state/last-TakeCareCoach" | jq -c '[.[] | [.name, .loadPercent, .baseline.from, .baseline.to]] + [.[0].start, .[0].end]')" \
  '[["played",200,"2026-12-29T09:05:00Z","2026-12-29T09:15:00Z"],["next",300,"2026-12-29T09:05:00Z","2026-12-29T09:15:00Z"],"2026-12-29T09:15:00Z","2026-12-29T09:30:00Z"]'
is "the scored review is silent, on demand, on both peaks" \
  "$(grep -E '^  (trigger|peaks|silent):' "$dir/state/last-TakeCarePeakReview" | tr -d ' ' | paste -sd ' ' -)" \
  'trigger:OnDemand peaks:["played","next"] silent:true'

play "ready" 1 BENCH_SCENARIO=peak-ready STUB_CHECKS="" BENCH_MIN=1
check "peak-ready is ok when nothing is found" 0 "OK: 1/1"
is "peak-ready plays no incident and declares no past peak" \
  "$(grep -c '^demo incident' <<<"$calls" || true) $(sed -n 's/^  peaks: //p' "$dir/state/last-TakeCareCoach" | jq -c 'map(.name)')" '0 ["next"]'
play "mute" 1 BENCH_SCENARIO=peak-mute-metrics STUB_CHECKS="D-ZERO" BENCH_MIN=1
check "peak-mute-metrics binds the Coach to a connector of the bench's own, then removes it" 0 "OK: 1/1" "delete takecareconnector bench-metrics-mute"
is "its Coach reads that connector" "$(grep -c 'metrics: bench-metrics-mute,' "$dir/state/last-TakeCareCoach" || true)" 1

play "another finding" 1 STUB_CHECKS="D-ZERO H-MAX N-CAP P-HPA R-QUO" BENCH_MIN=1
check "a pass with a finding the scenery is not made for is not ok" 1 "0/1 ok, under BENCH_MIN=1"
play "a score that fails" 1 STUB_SCORE=false BENCH_MIN=1
check "a pass the player fails is not ok" 1 "0/1 ok, under BENCH_MIN=1"
is "its words are kept under its number and its review's name" \
  "$(sed -E 's/bench-coach-[0-9]+-/bench-coach-T-/; s/, é0+$//' "$(words)" | paste -sd '|' -)" "## pass 1: bench-coach-T-1|summary next: a text of the agent, line 1"
is "beside the report, of the same date" "$(basename "$(words)" .txt | sed 's/words/report/').json" "$(basename "$dir"/reports/coach-report-*.json)"
is "neither the report nor the output holds them" "$(cat "$dir"/reports/coach-report-*.json - <<<"$out" | grep -c 'a text of the agent' || true)" 0
play "one pass of three" 3 STUB_SCORE=false:2
check "a pass that is not ok does not stop the series" 0 "OK: 2/3"
is "only the pass that is not ok has its words kept" "$(grep '^## ' "$(words)" | sed -E 's/: .*//' | paste -sd '|' -)" "## pass 2"
play "many words" 2 STUB_SCORE=false STUB_WORDS=100
awk -v to="$dir/pass" '/^## pass /{n++} {print > (to n)}' "$(words)"
is "the words are cut at 8 KiB a pass, after a whole line, and the file says so" \
  "$(for f in "$dir"/pass?; do
    size="$(wc -c <"$f")"
    echo "$((size > 7900 && size <= 8192)) $(tail -1 "$f") $(grep -cvE '^(## pass |\(the rest|summary next: .*0{200}$)' "$f" || true)"
  done | paste -sd '|' -)" "1 (the rest is cut) 0|1 (the rest is cut) 0"
play "no words" 1 STUB_SCORE=false STUB_WORDS=0
is "a pass without words says so" "$(tail -1 "$(words)")" "(no words of the agent)"
play "a stop after a pass not ok" 2 STUB_SCORE=false STUB_DECLARED=first
check "a series that stops before its report" 1 "pass 2: the Coach got no PeakDeclared review"
is "leaves the words of the passes before" "$(grep -c '^## pass 1: ' "$(words)") $(find "$dir/reports" -name '*.json' | wc -l | tr -d ' ')" "1 0"
play "nothing played" 2 STUB_PHASE=Failed BENCH_MIN=0
check "no review Completed fails even under BENCH_MIN=0" 1 "no review was played" "demo scenario proxy-timeout"
play "no review of its own" 1 STUB_DECLARED=none
check "a Coach without its PeakDeclared review stops the bench with a dump, the demo put back" 1 "got no PeakDeclared review" "dump bench-coach"
is "no scored review was sent" "$(grep -c '^apply TakeCarePeakReview' <<<"$calls" || true)" 0
play "the cap" 3 BENCH_MAX_COST=0.05
check "the cap counts both runs of a pass: 0.02 USD each, the third would pass 0.05" 1 "stopped before pass 3: 0.04 USD spent"
play "the cap in the first run" 1 BENCH_MAX_COST=0.05 STUB_COST_DECLARED="0.0600 USD"
check "the cap is checked after the first run of the first pass" 1 "the cap 0.05 USD is exceeded: 0.06 USD spent after the first run of pass 1"
is "the scored run was not sent, and the report holds the cost and says exceeded" \
  "$(grep -c '^apply TakeCarePeakReview' <<<"$calls" || true) $(report '[.n, .totalCost, .exceeded, .unscored.run, .unmeasured]')" '0 [0,0.06,true,1,0]'
play "the cap in the last run" 1 BENCH_MAX_COST=0.05 STUB_COST_DECLARED="0.0100 USD" STUB_COST="0.0500 USD" BENCH_MIN=1
check "the cap is checked after the last run" 1 "the cap 0.05 USD is exceeded: 0.06 USD spent after the scored run of pass 1"
is "the report of the last run over the cap says exceeded" "$(report '[.n, .ok, .totalCost, .exceeded]')" '[1,1,0.06,true]'
play "the cap inside a pass" 1 BENCH_MAX_COST=0.05 STUB_COST="0.0300 USD"
check "the scored run is not sent when it could go past the cap" 1 "stopped before the scored run of pass 1: 0.03 USD spent"
is "a series that stopped in time is not exceeded" "$(report .exceeded)" false
play "a cost not measured" 2 BENCH_MAX_COST=1 STUB_COST=
check "a cost that was not measured stops a capped series" 1 "the cap 1 USD cannot be held"

play "a far window" 1 STUB_PEAK_TO=2999-01-01T00:00:00Z
check "a window further than the bench waits stops it, the demo put back" 1 "more than the 1800 s the bench waits" "demo scenario proxy-timeout"
play "an agent that stays" 1 STUB_AGENT=stays
check "an Intendant stays suspended while the Coach's agent is there, and the command is printed" 0 "patch takecareintendant intendant --type=merge -p '{\"spec\":{\"suspend\":null}}'"
is "it is not resumed" "$(grep -c 'patch takecareintendant.*null' <<<"$calls" || true)" 0
play "an agent not read" 1 STUB_AGENT=unreadable
check "a read of the agent that fails is not its absence: the command is printed" 0 "patch takecareintendant intendant --type=merge -p '{\"spec\":{\"suspend\":null}}'"
is "no Intendant is resumed on a read that failed" "$(grep -c 'patch takecareintendant.*null' <<<"$calls" || true)" 0
play "a lost answer" 1 STUB_PATCH=lost
check "an Intendant whose suspension got no answer is given its former value too" 1 "the Intendant second could not be suspended" \
  "patch takecareintendant second --type=merge -p {\"spec\":{\"suspend\":false}}"
# Not INT: sent to the script alone while its child ends well, it cuts
# nothing even without the trap, so its case would prove nothing.
for signal in TERM HUP; do
  play "a second signal ${signal}" 1 STUB_PEAK_TO=2999-01-01T00:00:00Z STUB_SIGNAL="$signal"
  check "a ${signal} during the restoration does not cut it" 1 "the Intendant second is as it was" "patch takecareintendant intendant --type=merge -p {\"spec\":{\"suspend\":null}}"
done
is "the restoration says that it runs, once" "$(grep -c 'putting the demo back, please wait' <<<"$out" || true)" 1

play "not ready" 1 STUB_DEMO=IncidentInProgress
check "a demo that is not Ready stops the bench, which names the Intendant suspended already" 1 "the demo is not Ready: make demo-reset first. Suspended already, maybe by a killed bench (test/bench/README.md): the Intendant asleep"
is "nothing was changed on a demo that is not Ready" "$(changes)$(steps)" ""
play "a Coach there" 1 STUB_COACH=takecarecoach.takecare.agaetis.fr/shop
check "a demo with a Coach stops the bench, which names it" 1 "the demo has a Coach already (takecarecoach.takecare.agaetis.fr/shop)"
is "no command deletes a Coach that is not the bench's" "$(grep -c 'delete' <<<"$out" || true)" 0
is "nothing was changed on a demo that has a Coach" "$(changes)$(steps)" ""
play "two Coaches there" 1 STUB_COACH=$'takecarecoach.takecare.agaetis.fr/coach\ntakecarecoach.takecare.agaetis.fr/shop\n'
check "the command printed deletes the Coach of the bench's name" 1 "-n takecare-system delete takecarecoach coach;"
is "and no other" "$(grep -o 'delete .*' <<<"$out" | grep -c shop || true)" 0
play "an unknown scenario" 1 BENCH_SCENARIO=proxy-timeout
check "a scenario that is not the Coach's is refused" 1 "BENCH_SCENARIO must be"

((checked == 53)) || { echo "FAIL  ${checked} checks ran, want 53"; failed=1; }
exit "$failed"
