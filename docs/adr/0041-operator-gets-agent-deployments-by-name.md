# ADR 0041 — The operator gets its agents' Deployments by name

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-15 |
| Amends | ADR 0030 decision 7 (no new Kubernetes right) |

## Context

ADR 0030 decision 8 applies a role agent's Bib policies once the agent is Ready at the render that carries the sidecar, and decision 7 states that the Bib needs no new Kubernetes right: "It reads no pods. The generated RBAC and the read-only guard are unchanged."

kagent v0.10.6 sets an `Agent`'s `Ready` when its `Deployment` has an available replica (`go/core/internal/controller/reconciler/reconciler.go`, the agent's status). Its `Deployment` rolls with `maxUnavailable: 0` and `maxSurge: 1` (`go/core/internal/controller/translator/agent/manifest_builder.go`). During a roll, the available replica is the previous pod, without the sidecar, while the new one starts. Upgrading from 0.8 showed it: the operator saw the agents Ready at the new render and applied their Bib, the gateway then refused the previous pods' model and tool calls for about two minutes, and runs sent in that window failed without a model call.

The `Agent` does not tell a finished rollout from a running one. The agent's `Deployment` does: kagent names it after the `Agent`, in the engine namespace (`manifest_builder.go`, `objectMeta`), and its status gives the test `kubectl rollout status` applies (`k8s.io/kubectl/pkg/polymorphichelpers/rollout_status.go`, `DeploymentStatusViewer`; Kubernetes docs, "Deployments", "Complete Deployment"). Its pod template names its containers, so it shows whether the new pods carry the sidecar.

The operator's Role in the engine namespace grants no read of `Deployment`s.

## Decision

1. The operator gets `get` on `apps/deployments` in the engine namespace, and nothing more on them: no `list`, no `watch`, no write, and no read of pods or ReplicaSets.
2. It reads one `Deployment` at a time, by the name of the agent's `Agent`, live from the API server, never through the operator's cache: a cached read would start an informer, which needs `list` and `watch`.
3. The engine's verdict on an agent's current render (`AgentCurrent`) holds the agent current only when, besides ADR 0030 decision 8's conditions, its `Deployment`'s rollout is finished as `kubectl rollout status` checks it (its generation observed, every replica updated, no old replica left, every updated one available, at least one replica), and its pod template holds every container of the `Agent`'s `extraContainers`, the Bib sidecar. Every role's Bib policies and every run's send wait for that verdict.
4. A `Deployment` that does not exist keeps the agent not current. A refused read (an operator whose RBAC was rendered without this right) keeps it not current too, and the role's `EngineReady` says `BibPending` with a message naming the missing right; it is never an error that leaves the condition at its last value.
5. The chart smoke checks the right and its bounds: `get` in the engine namespace; no `list`, `watch` or `patch` there; no `get` in another namespace.

## Consequences

- Once a role's Bib is in force, no run reaches a pod without the sidecar: the policies need a live read that shows a finished rollout of a template with the sidecar.
- The generated RBAC gains one rule, in the engine namespace only. The read-only guard is unchanged: `get` is a read, on a resource the guard does not forbid.
- An operator whose RBAC is rendered by other means than the chart must grant this right. Without it, every role's Bib stays pending and no run is sent; the roles' `EngineReady` says why.
- A residual window stays: the sidecar check does not cover the model configuration's lag. kagent may finish rolling a render that has the sidecar but still the previous `ModelConfig` (the base URL of the gateway itself) before it applies the new one, seconds later; a model call from that pod then gets 401. It is unlikely at an upgrade, where the first pull of the sidecar's image is slower than those seconds, and its closing is left to a later lot.
- Specs that change: spec 16 §17.1 (the as-built note of the fix, and its gated items, which named no RBAC change) and spec 02 (a run's wait for its agent holds a queue slot). ADR 0030 stays as accepted; this ADR amends its decision 7.

## Rejected alternatives

- **Trust the `Agent`'s `Ready`**, as ADR 0030 decision 8 did: it is True while the previous pod serves, which is the fault this ADR fixes.
- **Read the agent's pods** (`get` or `list` on pods): a wider right, on objects that carry more than a rollout's state, against ADR 0030 decision 7's "reads no pods"; the `Deployment`'s status already counts the old and new replicas.
- **`list` and `watch` on `Deployment`s, through the cache**, so that a finished rollout wakes the role: more rights, and a cache of every `Deployment` of the engine namespace, kagent's own included. A role whose Bib is pending looks again every 10 seconds instead.
- **Wait a fixed time after `Ready`**: no duration covers a slow image pull, and a longer one delays every render for nothing.
- **Probe the agent through the gateway with its own token**: the operator holds no agent's token, and a probe that passes on one pod says nothing about the other.
