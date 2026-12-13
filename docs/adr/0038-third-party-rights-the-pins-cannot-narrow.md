# ADR 0038 — The third-party charts' rights are frozen, and those the pinned versions cannot narrow are accepted as stated here

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-13 |
| Relates to | ADR 0001, ADR 0002, ADR 0007, ADR 0017, ADR 0037; specs 02 (§3), 04, 05 |

## Context

The `takecare` chart installs third-party building blocks as subcharts (ADR 0002): agentgateway (chart v1.7.0) and kagent (chart 0.10.6) in both profiles, and in the demo profile Prometheus with kube-state-metrics, Grafana and the OpenTelemetry collector (ADR 0017). Each renders its own Roles, ClusterRoles and bindings. Spec 04's read-only guard covers the connectors' RBAC, and a golden test covers the operator's own; until now nothing reviewed what the subcharts grant, and a pin bump could widen it unseen.

What they render at the pins, in the release namespace `takecare-system` (the chart refuses any other) and the engine namespace `kagent`:

- **agentgateway's controller** (ServiceAccount `takecare-agentgateway`) holds a read ClusterRole bound cluster-wide: `get`, `list`, `watch` on Secrets, ConfigMaps, pods, services, namespaces and nodes, plus the Gateway API and agentgateway kinds, in every namespace. It also holds a `-deployer` ClusterRole, which creates, updates, patches and deletes Deployments, DaemonSets, Services, ConfigMaps, Secrets, ServiceAccounts, HorizontalPodAutoscalers and PodDisruptionBudgets for the proxies it provisions; by default it is bound with a ClusterRoleBinding, so the controller can write those kinds in every namespace. The chart's `rbac.gatewayNamespaces` (v1.7.0) replaces that ClusterRoleBinding with one RoleBinding per listed namespace; its documentation states that cluster-wide reads and writes to cluster-scoped resources are unaffected, and that an empty list keeps the cluster-wide write access. Both of TakeCare's Gateways (the platform's and the Rope's) live in the release namespace.
- **kagent's controller** (ServiceAccount `kagent-controller`) holds, in the `kagent` namespace only (`rbac.namespaces`, ADR 0007), a writer Role with create, update, patch and delete on every core resource and on `apps`, `batch` and Gateway API kinds, and a getter Role that reads every core resource there, Secrets and `pods/exec` included. The 0.10.6 chart has no setting to list the resources.
- **In the demo profile only**, kube-state-metrics lists and watches Secrets cluster-wide (their metadata is what it exports), the Prometheus server reads pods, services, endpoints and nodes cluster-wide, and Grafana reads ConfigMaps and Secrets in its own namespace.

`discoveryNamespaceSelectors` (agentgateway) narrows the namespaces the controller takes configuration from, not its RBAC; the gateway reaches backends in the engine namespace and the add-ons'. Restricting it needs every route proved on a cluster first.

## Decision

1. **The third-party rights are frozen.** `test/chart` renders both profiles and compares every Role, ClusterRole, RoleBinding and ClusterRoleBinding a subchart renders, normalised, with a golden file (`test/chart/testdata/third-party-rbac-{prod,demo}.golden.yaml`). A pin bump or a values change that changes one fails until the golden file is regenerated and reviewed like code; the review checks it against this ADR.
2. **agentgateway writes in the release namespace only.** The chart sets `agentgateway.rbac.gatewayNamespaces: [takecare-system]`: the controller's `-deployer` ClusterRole is bound by a RoleBinding there, never by a ClusterRoleBinding. A test asserts it next to the golden file.
3. **No third-party subject writes Secrets cluster-wide**, and namespaced Secret writes stay in the release namespace (the gateway's proxy) and the engine namespace (kagent, bounded by ADR 0007). A test asserts it.
4. **Accepted, because the pinned versions cannot narrow them**:
   - agentgateway's cluster-wide reads, Secrets included. Its controller resolves Secrets that backends and policies reference; upstream has no setting for the read scope at v1.7.0.
   - kagent's wildcard writer and getter Roles in the engine namespace. They stay bounded to that namespace, where the operator writes only the objects it renders.
   - in the demo profile, kube-state-metrics' cluster-wide Secret list and watch, and the Prometheus server's cluster-wide reads. The demo runs on a throwaway k3d cluster; the prod profile renders neither.
5. **Re-examined at each bump** of agentgateway or kagent: when upstream adds a setting that narrows one of decision 4's rights, the chart takes it, and the golden file shows the change.

## Consequences

- A widening of a third-party right is visible in review: the golden diff names the role and the rule.
- **Upgrade**: the upgrade replaces agentgateway's ClusterRoleBinding `agentgateway-write-role-takecare-system` with a RoleBinding of the same name in the release namespace. A Gateway another team created in another namespace with TakeCare's agentgateway GatewayClass is no longer provisioned; that was never a supported use, and the changelog's upgrade note says it.
- Whoever can read agentgateway's ServiceAccount token can still read every Secret of the cluster: that token is as sensitive as a cluster-wide Secret reader, and the right to run pods or read tokens in the release namespace must be granted accordingly.
- Specs: spec 02 §3 (the operator's rights and this ADR), spec 04 (the third golden test of the read-only guard section).

## Rejected alternatives

- **Patching or post-rendering the subcharts' RBAC.** It would diverge from the pinned upstream, break on each bump, and could break the controllers in ways only a cluster shows; ADR 0001 keeps the operator thin and ADR 0002 installs the building blocks as published.
- **Restricting agentgateway's discovery (`discoveryNamespaceSelectors`) in the same change.** It narrows configuration, not rights, and needs every route proved on a cluster first.
- **Leaving the third-party RBAC unfrozen and reviewing it at each bump by hand.** Nothing would fail when it widens.
