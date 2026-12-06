#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Scans the charts rendered by make chart-template for misconfigurations
# with Trivy (spec 04), and fails:
#   - on a rendered file Trivy did not scan, or a scan that ran no check;
#   - on any finding not triaged in TRIAGE;
#   - on a triage entry no finding matches any more (fixed: remove it);
#   - on a triage entry without its reason.
# Trivy runs with the checks bundle embedded in the pinned binary only, no
# version check and no telemetry: nothing is downloaded at scan time.
#
# A finding is identified by its check and the rendered object it is about,
# Kind/namespace/name (Kind/name for a cluster-scoped object), read from the
# rendered file at the finding's line. TRIAGE holds one line per item:
#   <check ID> <Kind/namespace/name> <later|accepted>: <reason>
# "later" is fixed by a later pull request; "accepted" stays by design.
#
# Usage: chart-scan.sh TRIVY CHART_OUT TRIAGE CACHE_DIR
set -euo pipefail

trivy="$1" out="$2" triage="$3" cache="$4"
data="$(cd "$(dirname "$0")" && pwd)/chart-scan"

shopt -s nullglob
files=("$out"/*.yaml)
shopt -u nullglob
[[ ${#files[@]} -gt 0 ]] || { echo "chart-scan: no rendered chart in $out (run make chart-template)"; exit 1; }
[[ -f "$triage" ]] || { echo "chart-scan: no triage file $triage"; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# --exit-code 0: the findings are judged below, against the triage. With
# --skip-check-update and an empty cache, Trivy logs an ERROR "Falling back
# to embedded checks": that is the embedded bundle this scan wants.
"$trivy" config --skip-check-update --skip-version-check --disable-telemetry \
  --cache-dir "$cache" --ignorefile "" --config-data "$data" \
  --exit-code 0 --format json --output "$work/report.json" "$out"

failed=0

# Every rendered file was scanned, and ran checks.
for f in "${files[@]}"; do
  name="$(basename "$f")"
  ran="$(jq --arg t "$name" '[.Results[]? | select(.Target == $t)
    | (.MisconfSummary.Successes // 0) + (.MisconfSummary.Failures // 0)] | add // 0' "$work/report.json")"
  if [[ "$ran" -eq 0 ]]; then
    echo "chart-scan: $name was not scanned, or ran no check: failing"
    failed=1
  fi
done

# The findings: file, line (0 when Trivy gives none), check, severity, message.
jq -r '.Results[]? | .Target as $t | .Misconfigurations[]? | select(.Status == "FAIL")
  | [$t, (.CauseMetadata.StartLine // 0 | tostring), .ID, .Severity, .Message] | @tsv' \
  "$work/report.json" >"$work/findings.tsv"

# Where each rendered object starts, and what it is.
for f in "${files[@]}"; do
  awk -v file="$(basename "$f")" '
    function flush() { if (kind != "" && name != "") print file "\t" start "\t" kind "/" (ns != "" ? ns "/" : "") name }
    function value(s) { sub(/^[^:]*:[ \t]*/, "", s); gsub(/"/, "", s); return s }
    /^---/ { flush(); start = NR; kind = ""; name = ""; ns = ""; meta = 0; next }
    /^kind:/ { kind = value($0); next }
    /^metadata:/ { meta = 1; next }
    /^[^ #]/ { meta = 0 }
    meta && /^  name:/ && name == "" { name = value($0) }
    meta && /^  namespace:/ { ns = value($0) }
    END { flush() }
  ' "$f"
done >"$work/objects.tsv"

# Each finding gets the object around its line; a finding without a line
# gets the object its message names, or "?" (which no triage entry matches).
awk -F'\t' '
  NR == FNR { n[$1]++; s[$1, n[$1]] = $2; o[$1, n[$1]] = $3; next }
  {
    obj = "-"
    if ($2 > 0) for (i = 1; i <= n[$1]; i++) if (s[$1, i] <= $2) obj = o[$1, i]
    print $3 "\t" obj "\t" $4 "\t" $1 "\t" $5
  }
' "$work/objects.tsv" "$work/findings.tsv" >"$work/located.tsv"

while IFS=$'\t' read -r id obj sev file msg; do
  if [[ "$obj" == "-" ]]; then
    if [[ "$msg" =~ ^([A-Za-z]+)\ \'([a-z0-9.-]+)\'\ in\ \'([a-z0-9-]+)\'\ namespace ]]; then
      obj="${BASH_REMATCH[1]}/${BASH_REMATCH[3]}/${BASH_REMATCH[2]}"
    elif [[ "$msg" =~ ^(deployment|statefulset|daemonset|job|cronjob|pod)\ ([a-z0-9.-]+)\ in\ ([a-z0-9-]+)\ namespace ]]; then
      kind="${BASH_REMATCH[1]}"
      case "$kind" in
        deployment) kind=Deployment ;; statefulset) kind=StatefulSet ;; daemonset) kind=DaemonSet ;;
        job) kind=Job ;; cronjob) kind=CronJob ;; pod) kind=Pod ;;
      esac
      obj="$kind/${BASH_REMATCH[3]}/${BASH_REMATCH[2]}"
    else
      obj="?"
    fi
  fi
  printf '%s\t%s\t%s\t%s\t%s\n' "$id" "$obj" "$sev" "$file" "$msg"
done <"$work/located.tsv" >"$work/items.tsv"

cut -f1,2 "$work/items.tsv" | sort -u >"$work/found.keys"

# The triage: comments and blank lines skipped; ID, object, then the reason.
grep -vE '^[[:space:]]*(#|$)' "$triage" >"$work/triage.lines" || true
while read -r id obj reason; do
  if [[ ! "$reason" =~ ^(later|accepted):\ [^[:space:]] ]]; then
    echo "chart-scan: triage entry \"$id $obj\" has no \"later: <reason>\" or \"accepted: <reason>\""
    failed=1
  fi
  printf '%s\t%s\n' "$id" "$obj"
done <"$work/triage.lines" | sort >"$work/triage.keys"
dups="$(uniq -d "$work/triage.keys")"
if [[ -n "$dups" ]]; then
  echo "chart-scan: triage entries listed twice:"
  while read -r line; do echo "  $line"; done <<<"$dups"
  failed=1
fi
sort -u -o "$work/triage.keys" "$work/triage.keys"

comm -23 "$work/found.keys" "$work/triage.keys" >"$work/untriaged.keys"
comm -13 "$work/found.keys" "$work/triage.keys" >"$work/stale.keys"

total="$(wc -l <"$work/items.tsv" | tr -d ' ')"
items="$(wc -l <"$work/found.keys" | tr -d ' ')"
echo "chart-scan: ${#files[@]} rendered files scanned, $total findings on $items items (check and object)"
cut -f3 "$work/items.tsv" | sort | uniq -c | sed 's/^/  /'

if [[ -s "$work/untriaged.keys" ]]; then
  echo "chart-scan: findings not triaged in $triage (fix them, or add a line each):"
  while IFS=$'\t' read -r id obj; do
    awk -F'\t' -v id="$id" -v obj="$obj" '$1 == id && $2 == obj { print "  " id " " obj "  [" $3 "] " $5 " (" $4 ")"; exit }' "$work/items.tsv"
  done <"$work/untriaged.keys"
  failed=1
fi
if [[ -s "$work/stale.keys" ]]; then
  echo "chart-scan: triage entries no finding matches any more (remove them from $triage):"
  sed 's/^/  /; s/\t/ /' "$work/stale.keys"
  failed=1
fi

if [[ "$failed" -ne 0 ]]; then
  exit 1
fi
echo "chart-scan: every finding is triaged in $triage"
