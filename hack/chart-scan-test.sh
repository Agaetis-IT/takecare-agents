#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/chart-scan.sh against a stub Trivy that writes a fixed report
# (no network, no Trivy): every finding triaged passes; a finding not
# triaged, a stale entry, an entry without its reason, a duplicate entry, a
# rendered file not scanned, and a failed Trivy all fail. A finding is
# matched to the object around its line, or to the object its message
# names when Trivy gives no line.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0

mkdir -p "$tmp/out"
cat >"$tmp/out/chart.yaml" <<'EOF'
---
# Source: chart/templates/role.yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: reader
  namespace: apps
  labels:
    name: not-this-one
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
# Source: chart/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: "server"
  namespace: apps
spec:
  template:
    spec:
      containers:
        - name: server
          image: example.org/server:1.0.0
---
# Source: chart/templates/clusterrole.yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: watcher
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["list"]
EOF

# Findings: on line 12 (the Role), line 24 (the Deployment), line 33 (the
# ClusterRole), and one without a line whose message names the Deployment.
cat >"$tmp/report.json" <<'EOF'
{"Results": [{"Target": "chart.yaml", "Class": "config", "Type": "kubernetes",
  "MisconfSummary": {"Successes": 10, "Failures": 4},
  "Misconfigurations": [
    {"ID": "KSV-0113", "Severity": "MEDIUM", "Status": "FAIL", "Message": "Role 'reader' reads secrets", "CauseMetadata": {"StartLine": 12}},
    {"ID": "KSV-0011", "Severity": "LOW", "Status": "FAIL", "Message": "Container 'server' should set limits", "CauseMetadata": {"StartLine": 24}},
    {"ID": "KSV-0048", "Severity": "MEDIUM", "Status": "FAIL", "Message": "ClusterRole 'watcher' lists pods", "CauseMetadata": {"StartLine": 33}},
    {"ID": "KSV-0117", "Severity": "MEDIUM", "Status": "FAIL", "Message": "deployment server in apps namespace should not set a port below 1024", "CauseMetadata": {}},
    {"ID": "KSV-0001", "Severity": "MEDIUM", "Status": "PASS", "Message": "", "CauseMetadata": {"StartLine": 24}}
  ]}]}
EOF

# The stub writes the report given in REPORT to --output, or fails.
cat >"$tmp/trivy" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ -n "${TRIVY_FAIL:-}" ]] && { echo "trivy: failed" >&2; exit 2; }
while [[ $# -gt 0 ]]; do
  if [[ "$1" == --output ]]; then cp "$REPORT" "$2"; fi
  shift
done
EOF
chmod +x "$tmp/trivy"

triaged='KSV-0113 Role/apps/reader          accepted: reads one Secret
KSV-0011 Deployment/apps/server     later: set a CPU limit
KSV-0048 ClusterRole/watcher        accepted: lists pods
KSV-0117 Deployment/apps/server     accepted: port 443'

scan() { # TRIAGE [REPORT]: runs chart-scan.sh, output in $tmp/log
  printf '# a comment\n\n%s\n' "$1" >"$tmp/triage.txt"
  REPORT="${2:-$tmp/report.json}" hack/chart-scan.sh "$tmp/trivy" "$tmp/out" "$tmp/triage.txt" "$tmp/cache" >"$tmp/log" 2>&1
}
passes() { # NAME TRIAGE [REPORT]
  if scan "${@:2}"; then echo "PASS  $1"; else echo "FAIL  $1"; cat "$tmp/log"; failed=1; fi
}
fails() { # NAME EXPECTED TRIAGE [REPORT]: fails, and says EXPECTED
  if scan "${@:3}"; then
    echo "FAIL  $1 (passed)"; cat "$tmp/log"; failed=1
  elif ! grep -qF -- "$2" "$tmp/log"; then
    echo "FAIL  $1 (no \"$2\")"; cat "$tmp/log"; failed=1
  else
    echo "PASS  $1"
  fi
}

passes "every finding triaged passes" "$triaged"
fails "a finding not triaged fails" "KSV-0048 ClusterRole/watcher" "$(grep -v KSV-0048 <<<"$triaged")"
fails "a finding without a line is matched by the object its message names" \
  "KSV-0117 Deployment/apps/server" "$(grep -v KSV-0117 <<<"$triaged")"
fails "the same check on another object does not match" "KSV-0113 Role/apps/reader" \
  "${triaged//Role\/apps\/reader/Role\/other\/reader}"
fails "a stale entry fails" "no finding matches" "$triaged
KSV-0014 Deployment/apps/server     later: gone"
fails "an entry without its reason fails" 'has no "later: <reason>"' \
  "${triaged//accepted: lists pods/lists pods}"
fails "an entry listed twice fails" "listed twice" "$triaged
KSV-0048 ClusterRole/watcher        accepted: again"
sed 's/"chart.yaml"/"other.yaml"/' "$tmp/report.json" >"$tmp/other.json"
fails "a rendered file not scanned fails" "chart.yaml was not scanned" "$triaged" "$tmp/other.json"
sed 's/"Successes": 10, "Failures": 4/"Successes": 0, "Failures": 0/' "$tmp/report.json" >"$tmp/none.json"
fails "a scan that ran no check fails" "ran no check" "$triaged" "$tmp/none.json"
if TRIVY_FAIL=1 scan "$triaged"; then
  echo "FAIL  a failed Trivy fails (passed)"; failed=1
else
  echo "PASS  a failed Trivy fails"
fi
rm "$tmp/out/chart.yaml"
fails "no rendered chart fails" "no rendered chart" "$triaged"

if [[ "$failed" -ne 0 ]]; then
  echo "chart-scan-test: failures above"
  exit 1
fi
echo "chart-scan-test: all checks passed"
