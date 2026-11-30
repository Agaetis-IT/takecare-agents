# shellcheck shell=bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# mecano-agent.sh, sourced by the e2e and the Mécano bench: waits for the
# demo Mécano's agent to run a new rendering before a maintenance is sent
# to it. Run from the repository's root, KUBECONFIG set.

# mecano_agent_rolled DEPLOYMENT GENERATION with|without waits for the
# Mécano's agent to be rendered with or without propose_change, for kagent
# to have reconciled that rendering (the Agent's observedGeneration), and
# for its Deployment to change from GENERATION and roll out, then for its
# old pods to be gone. A maintenance sent meanwhile would reach the old
# agent, or lose its task with it: kagent calls an Agent Ready while the
# old pod is still available, and the rollout ends while the old pod is
# still terminating and can still be routed to.
#
# Each wait is bounded: MECANO_AGENT_TRIES polls (default 90), one every
# MECANO_AGENT_POLL seconds (default 2), and the rollout 300 s. On a
# timeout it prints why on stderr and returns 1: the caller decides.
mecano_agent_rolled() {
  local deploy="$1" gen="$2" want=true ns=kagent
  local tries="${MECANO_AGENT_TRIES:-90}" poll="${MECANO_AGENT_POLL:-2}"
  local agent="${deploy#deployment/}" rendered=false
  [[ "$3" == without ]] && want=false
  for _ in $(seq "$tries"); do
    if kubectl -n "$ns" get agents.kagent.dev "$agent" -o json 2>/dev/null | jq -e --argjson want "$want" '
      ([.spec.declarative.tools[]?.mcpServer.toolNames[]?] | index("propose_change") != null) == $want
      and .status.observedGeneration == .metadata.generation' >/dev/null &&
      (($(kubectl -n "$ns" get "$deploy" -o jsonpath='{.metadata.generation}' 2>/dev/null || echo 0) > gen)); then
      rendered=true
      break
    fi
    sleep "$poll"
  done
  $rendered || { echo "the Mécano's agent was not rendered ${3} propose_change, or its Deployment did not change" >&2; return 1; }
  kubectl -n "$ns" rollout status "$deploy" --timeout=300s >/dev/null ||
    { echo "the Mécano's agent did not roll out" >&2; return 1; }
  for _ in $(seq "$tries"); do
    kubectl -n "$ns" get pods -o json | jq -e --arg p "${agent}-" '
      [.items[] | select(.metadata.name | startswith($p))]
      | length == 1 and (.[0].metadata.deletionTimestamp == null)' >/dev/null && return 0
    sleep "$poll"
  done
  echo "the Mécano's agent kept an old pod" >&2
  return 1
}
