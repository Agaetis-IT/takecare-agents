#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks that one named NetworkPolicy, and no other, closes the egress of
# the pods carrying one label:
#
#   kubectl -n NS get networkpolicy -o json | hack/rope-egress-policy.sh NAME KEY=VALUE
#
# stdin is the namespace's NetworkPolicies, as one JSON list. It passes
# when:
#
#   - a NetworkPolicy NAME is there, with policyTypes [Egress] and a
#     podSelector that is exactly the label KEY=VALUE;
#   - none of its egress rules is open to every destination (no "to") or
#     names an address range (ipBlock): pods and namespaces only, so
#     nothing outside the cluster;
#   - no other policy of the list closes the egress of a pod carrying that
#     label only. A selector with matchExpressions is counted as selecting
#     it: the check does not evaluate them, and must not pass on a guess.
#
# The chart smoke runs it before its outside probe of the Rope's proxy
# (hack/chart-smoke.sh, rope_no_outside): a probe that times out proves the
# chart closes the proxy's egress only when the chart's policy is the one
# that selects the probe. Without this, a policy of the smoke's own with the
# same selector closed the probe's egress, and the probe passed with the
# chart's policy missing. test/chart runs it on the rendered chart, and on
# that rendering with the policy removed or loosened.
#
# Exit 0 when it holds; 1 with one line per fault on stderr; 2 on a usage
# or input error. An empty or unreadable list is an error, never a pass.
set -euo pipefail

usage() {
  echo "usage: $0 NAME KEY=VALUE <networkpolicies.json" >&2
  exit 2
}

[[ $# -eq 2 && -n "$1" && "$2" == ?*=?* ]] || usage
name="$1" key="${2%%=*}" value="${2#*=}"

# One line per fault; the last line is always "checked N", so a jq that
# printed nothing cannot pass for a list without fault.
if ! out="$(jq -rs --arg name "$name" --arg key "$key" --arg value "$value" '
  def closes_egress:
    (((.spec.policyTypes // []) | index("Egress")) != null) or (.spec.egress != null);
  def selects_label_only:
    (.spec.podSelector // {}) as $s
    | ((($s.matchExpressions // []) | length) > 0)
      or (($s.matchLabels // {}) | to_entries | all(.key == $key and .value == $value));
  if length != 1 then error("want one JSON document, got \(length)") else .[0] end
  | if (.items | type) != "array" then error("not a list: no items") else . end
  | .items as $items
  | [$items[] | select(.kind == "NetworkPolicy" and .metadata.name == $name)] as $mine
  | (
      if ($mine | length) != 1 then
        ["no NetworkPolicy \($name) in the list (\($mine | length) found)"]
      else
        $mine[0] as $p
        | [
            (if ($p.spec.policyTypes // []) != ["Egress"] then
              "\($name): policyTypes \($p.spec.policyTypes // [] | tojson), want [\"Egress\"]" else empty end),
            (if ($p.spec.podSelector // {}) != {matchLabels: {($key): $value}} then
              "\($name): podSelector \($p.spec.podSelector // {} | tojson), want exactly the label \($key)=\($value)" else empty end),
            (($p.spec.egress // []) | to_entries[]
              | if ((.value.to // []) | length) == 0 then
                  "\($name): egress rule \(.key) has no \"to\": it opens every destination"
                elif any(.value.to[]; has("ipBlock")) then
                  "\($name): egress rule \(.key) names an address range (ipBlock)"
                else empty end)
          ]
      end
    ) as $faults
  | [$items[]
      | select(.kind == "NetworkPolicy" and .metadata.name != $name and closes_egress and selects_label_only)
      | "\(.metadata.name) also closes the egress of a pod labelled \($key)=\($value): the probe could not tell \($name) from it"
    ] as $others
  | ($faults + $others)[], "checked \($items | length)"
')"; then
  echo "$0: the NetworkPolicy list on stdin could not be read" >&2
  exit 2
fi

last="$(tail -n 1 <<<"$out")"
[[ "$last" =~ ^checked\ [0-9]+$ ]] || { echo "$0: the check did not run to its end" >&2; exit 2; }
faults="$(sed '$d' <<<"$out")"
[[ -z "$faults" ]] && exit 0
echo "$faults" >&2
exit 1
