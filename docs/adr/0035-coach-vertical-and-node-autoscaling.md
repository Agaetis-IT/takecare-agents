# ADR 0035 — The Coach models vertical autoscaling in 1.0, and reads node autoscaling's bounds, pods per node and pod addresses where the cluster shows them

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-10 |
| Amends | ADR 0031 (decision 4, the model's statement; decision 7, the floor contract's **Lapses** bullet; its Consequences on vertical and node autoscaling); ADR 0032 (decision 7, its copy of the same bullet) |
| Relates to | ADR 0008, ADR 0014, ADR 0018; specs 05, 12 (§4), 19 (§1, §2, §4, §5, §5.5, §5.8, §6, §8, §13, §14, §19, §20), 20 (§8); issue #498 |

## Context

ADR 0031 left vertical autoscaling out of the Coach's 1.0 model (decision 4) and deferred it with the watched traffic metrics and the ramp check (its Consequences). Node autoscaling was not read either: every node capacity shortfall carried the blind spot `NodeAutoscalingUnknown`. Reviewing spec 19, the product owner decided "Modéliser le VPA dès la 1.0" (model the VPA from 1.0), and remarked that the Coach did not say how it handles memory, and had no notion of a cluster autoscaler to tell whether there are enough nodes and enough addresses.

Facts that bound the decision (spec 19's "Upstream documentation read" cites each page):

- A `VerticalPodAutoscaler` (`autoscaling.k8s.io/v1`, VPA 1.8.1) changes a container's requests, and in proportion its limits, either only when a pod is created (`Initial`), or also during the pod's life by eviction (`Recreate`, the default; `Auto`, deprecated and the same today) or by in-place resize (`InPlaceOrRecreate`, `InPlace`). `Off` only recommends. Its policy bounds the recommendation per container (`minAllowed`, `maxAllowed`) and names the resources it controls. In-place resize is stable in Kubernetes 1.35.
- Upstream says a VPA should not be used with an HPA on the same resource metric, documents a VPA on memory beside an HPA on CPU, warns that evicted pods may not be recreated and that a recommendation may exceed a node or a quota, and calls several VPAs on one pod undefined behaviour.
- A VPA is a namespaced kind: the `kubernetes` add-on reads it through `extraResources`, as PodDisruptionBudgets, with no rule change. kube-state-metrics removed its VPA series in 2.9.
- Karpenter's `NodePool` (`karpenter.sh/v1`) is cluster-scoped; its `spec.limits` and `status.resources` give its room; its own series of them are `ALPHA`. The cluster autoscaler exposes its core and memory bounds, its current size and its node counts as metrics; its status ConfigMap sits in `kube-system`.
- kube-state-metrics 2.20 gives each node's allocatable pods and its pod range (`kube_node_info`'s `pod_cidr`, `STABLE`), and each pod's node and host network (`kube_pod_info`, `STABLE`). Pod addresses taken from the cloud's subnets are not in the cluster (ADR 0018).
- The floor contract is written byte for byte in ADR 0031 decision 7, ADR 0032 decision 7, spec 19 §8 and spec 20 §8. Its `ProjectionByReplicas` reason lists the HPAs whose CPU formula does not hold.

## Decision

1. **Vertical autoscaling is modelled in 1.0.** The Coach reads `VerticalPodAutoscaler` objects through the cluster connector's `extraResources`; not listed, the `vertical` layer is a blind spot (`VPANotListed`). Per update mode it takes, for each resource a VPA moves, a **peak request**: the larger of today's recommendation `target` and the container's projected need, raised to `minAllowed` and capped at `maxAllowed` and at the container's `LimitRange` `max`. Pods created during the peak carry it in every mode but `Off`; running pods carry it in `Recreate`, `Auto`, `InPlaceOrRecreate` and `InPlace`. The capacity checks (`R-QUO`, `N-CAP`, `N-FIT`, `R-LIM`) count it, and `U-LIM` reads the limit it implies (spec 19 §5.8).
2. **Three vertical checks and one change kind.** `V-MAX`: a moved resource's projected need above the VPA's bound (`Tight`), with the change `RaiseVPAMax` (`reversible`). `V-HPA`: a VPA and an HPA of the same workload on the same resource (`Tight`); the workload is projected by replicas. `V-MULTI`: two VPAs on one workload (`Tight`). The vertical recommender's lag is not modelled.
3. **The floor contract names one more case.** An HPA with a CPU target on a workload whose CPU request a VPA moves has no fixed denominator for its formula: the workload is projected by replicas and listed in `floorIncomplete` as `ProjectionByReplicas`, and a multi-metric HPA with a CPU `Utilization` target loses its CPU floor in that case. The **Lapses** bullet of ADR 0031 decision 7 and ADR 0032 decision 7 is replaced by the bullet spec 19 §8 and spec 20 §8 now carry, byte for byte. The reason already exists, so the Nutri's reader does not change. A fixed workload whose CPU request a VPA moves keeps its line, with `minPods` its replicas.
4. **Node autoscaling's bounds are read where the cluster shows them.** Karpenter's NodePools on a new opt-in of the `kubernetes` add-on, `readNodePools`, a ClusterRole with `get`, `list`, `watch` on `nodepools` of `karpenter.sh`, off by default; the cluster autoscaler through its metrics, under the Coach's metrics route rule, never its status ConfigMap. Their room is summed and is an upper bound: a need beyond it gives (`N-CAP`, without `NodeAutoscalingUnknown`); a need within it is a reliance the review names (`N-AUTO`, `Watch`). With neither read, or with no bound set, `NodeAutoscalingUnknown` stays.
5. **Pods per node and pod addresses are checked.** `N-CAP` covers pods: the pods placed per node against each node's allocatable pods, reduced, for pods off the host's network, to the addresses of its pod range. A node with no pod range gives `PodIPsNotRead`: the cloud's subnets and network plugin limits are another ground (ADR 0018).
6. **Two blind spots leave the verdict as it is.** `VPANotListed` and `PodIPsNotRead` name what the cluster does not show and are said in every review and post, without turning a verdict `Unknown`, as `DependencyNotRead` does (spec 19 open question 13).
7. **Memory is stated.** The model's statement says what is checked and what is not: memory per container follows the load on a fixed workload and stays as measured when an HPA adds pods; memory that grows with the load inside a pod, the vertical autoscaler's lag, pods' and nodes' start time and the cloud's capacity, quotas and addresses are not modelled. It replaces ADR 0031 decision 4's list of what is not modelled.

## Consequences

- Spec 19 is amended (§1, §2, §4, §5, §5.5, §5.8, §6, §8, §11, §13, §14, §17, §19, §20, open questions 13 to 18); spec 20 §8's **Lapses** bullet follows, byte for byte. No other spec changes in this amendment; spec 14 gets `VPANotListed` in the Coach's scenario files with their lot (CO3).
- About 700 lines of code and 870 of tests more for the Coach (spec 19 §19); lot CO2 becomes two pull requests, CO2a and CO2b.
- A change of the `kubernetes` add-on's rendered RBAC, up only: the `readNodePools` ClusterRole (lot CO2a), needing the product owner's go on its exact rule. New shapes in the Coach's metrics route rule (`Q-NPODS`, `Q-NCIDR`, `Q-CAS`), approved with the rule at lot CO2b. No new right for the operator, no new pin.
- The Coach's catalogue reads one family of series outside kube-state-metrics and the kubelet, the cluster autoscaler's, documented without a stability level; their names are golden-tested at 1.36.
- The demo does not change: no VPA, Karpenter or cluster autoscaler is installed, and the new checks are proven by the collector's bench on recorded answers.
- Deferred past 1.0, unchanged: the watched traffic metrics, the scale-up ramp check (an HPA's and a node autoscaler's), the change kinds that lower a protection or raise a lower bound, and the Coach's line in `takecare status`.
- Whether the Nutri recommends on a request a VPA rewrites is left to an amendment of spec 20 (spec 19 open question 18).

## Rejected alternatives

- **Vertical autoscaling deferred to `Practitioner`'s amendment** (ADR 0031's choice): the product owner decided otherwise; a VPA that raises requests at the peak can pass a quota, a node or a limit range that the Coach would have called ready.
- **Today's VPA target as the peak request**: it is the recommendation before the load; the capacity checks would under-count what the VPA asks for at the peak.
- **A floor line on a workload whose CPU request a VPA moves beside a CPU HPA**: the HPA's formula has no fixed denominator there, so the line would carry a number the model cannot stand behind.
- **Karpenter's NodePool series**: no right needed, but `ALPHA`, against the catalogue's rule of stable series.
- **The cluster autoscaler's status ConfigMap**: reading it means reading every ConfigMap of `kube-system`, which spec 05 keeps off by default, and its content is a report for people.
- **`N-AUTO` at `Tight`**: most autoscaled clusters would be `AtRisk` before every peak, for a reliance that is the normal way to meet one.
- **`VPANotListed` and `PodIPsNotRead` turning a verdict `Unknown`**: every review of a cluster that runs no VPA, or whose pods take cloud addresses, would stay `Unknown` for good.
