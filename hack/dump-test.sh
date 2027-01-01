#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks the records of hack/dump.sh with a stub of kubectl that knows an
# investigation, a survey and a peak review: no cluster. Covered: the three
# are in records.json, the peak review with what its collector found; no
# file of the dump holds a text of an agent's or an alert's; the engine's
# task of each run is asked for.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
failed=0
checked=0
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# is NAME GOT WANT
is() {
  checked=$((checked + 1))
  if [[ "$2" == "$3" ]]; then echo "PASS  $1"; else printf 'FAIL  %s: got %s, want %s\n' "$1" "$2" "$3"; failed=1; fi
}

mkdir -p "$tmp/repo/hack" "$tmp/stub"
cp hack/dump.sh "$tmp/repo/hack/"
printf '%s\n' '#!/usr/bin/env bash' 'echo "[]"' >"$tmp/repo/hack/guardrail-counts.sh"
cat >"$tmp/records.json" <<'EOF'
{"items": [
  {"kind": "TakeCarePeakReview", "metadata": {"name": "review", "creationTimestamp": "2026-12-29T10:02:00Z"},
   "spec": {"coachRef": {"kind": "TakeCareCoach", "name": "coach"}, "trigger": "OnDemand", "peaks": ["next"], "silent": true},
   "status": {"phase": "Completed", "engine": {"agent": "takecare-coach-coach", "taskID": "task-3"}, "usage": {"modelCalls": 1},
     "counts": {"verdict": "NotReady", "findings": 1, "gives": 1}, "metricsRoute": {"connector": "prometheus", "verdict": "Proven"},
     "verdicts": [{"peak": "next", "verdict": "NotReady", "summary": "WORDS"}],
     "findings": [{"id": "H-MAX/next/demo-apps/Deployment/checkout-api", "severity": "Gives", "text": "WORDS"}],
     "plan": {"changes": [{"id": "c-1", "kind": "RaiseHPAMax", "closes": ["H-MAX/next/demo-apps/Deployment/checkout-api"], "from": "3", "to": "8", "text": "WORDS"}]},
     "blindSpots": [{"reason": "NoMap"}]}},
  {"kind": "TakeCareInvestigation", "metadata": {"name": "investigation", "creationTimestamp": "2026-12-29T10:00:00Z"},
   "spec": {"alert": {"name": "HighErrorRate", "summary": "WORDS"}},
   "status": {"phase": "Completed", "diagnosis": "WORDS", "engine": {"agent": "takecare-doc-doc", "taskID": "task-1"}}},
  {"kind": "TakeCareSurvey", "metadata": {"name": "survey", "creationTimestamp": "2026-12-29T10:01:00Z"},
   "spec": {"trigger": "OnDemand"}, "status": {"phase": "Completed", "proposals": [{"text": "WORDS"}]}}]}
EOF
# Only the kinds asked for are given, as the API server does.
cat >"$tmp/stub/kubectl" <<'EOF'
#!/usr/bin/env bash
case "$*" in
  *"get takecareinvestigations"*)
    jq --arg asked "$4" '.items |= map(select((.kind | ascii_downcase) + "s" | IN($asked | split(",")[])))' "${STUB_RECORDS}" ;;
  *"-o json"*) echo '{"items": []}' ;;
  *"config current-context"*) echo k3d-stub ;;
  *) ;;
esac
EOF
# curl answers no task: what matters is which was asked for.
printf '%s\n' '#!/usr/bin/env bash' 'echo "{}"' | tee "$tmp/stub/curl" "$tmp/stub/nc" "$tmp/stub/docker" >/dev/null
chmod +x "$tmp"/stub/* "$tmp"/repo/hack/*.sh
git -C "$tmp/repo" init -q
git -C "$tmp/repo" -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false \
  commit -q --allow-empty --no-verify -m fixture

rc=0
(cd "$tmp/repo" && env PATH="$tmp/stub:$PATH" STUB_RECORDS="$tmp/records.json" DUMP_DIR="$tmp/dump" RUN_STARTED_AT="" \
  hack/dump.sh "a test") >"$tmp/out" 2>&1 || rc=$?
is "the dump ends well" "$rc" 0
[[ "$rc" == 0 ]] || cat "$tmp/out"
records() { jq -c "$1" "$tmp/dump/records.json" 2>&1 || true; }
is "the three records are there, the oldest first" "$(records 'map(.kind)')" '["TakeCareInvestigation","TakeCareSurvey","TakeCarePeakReview"]'
is "the peak review's run status" "$(records '.[2] | [.name, .trigger, .coachRef.name, .peaks, .silent, .status.phase, .status.usage.modelCalls]')" \
  '["review","OnDemand","coach",["next"],true,"Completed",1]'
is "what its collector found" "$(records '.[2].facts | [.counts.verdict, .metricsRoute, .verdicts, .findings, (.changes | map(.id)), (.blindSpots | map(.reason))]')" \
  '["NotReady","Proven",[{"peak":"next","verdict":"NotReady"}],[{"id":"H-MAX/next/demo-apps/Deployment/checkout-api","severity":"Gives"}],["c-1"],["NoMap"]]'
is "the other records have no such facts" "$(records 'map(has("facts"))')" '[false,false,true]'
is "no file holds a text of an agent's or an alert's" "$(grep -rl WORDS "$tmp/dump" || true)" ""
is "the engine's task of each run is asked for" "$(jq -c 'map(.task)' "$tmp/dump/tasks.json")" '["task-1","task-3"]'

((checked == 7)) || { echo "FAIL  ${checked} checks ran, want 7"; failed=1; }
exit "$failed"
