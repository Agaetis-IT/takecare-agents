# 20 — The Nutri: Kubernetes cost control, Apprentice first

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Release | `Apprentice` in 1.0 (lots NU1 to NU4); `Practitioner` proposed for 1.0 as lot NU5 (open question 1); `Expert` later. Kubernetes only in 1.0: no cloud bill |
| Related decisions | ADR 0001, 0004, 0006, 0008, 0013, 0014, 0015, 0016, 0017, 0018, 0021, 0023; the Nutri's role ADR (0032), proposed with this spec; specs 00, 01, 02 (§4, §5), 05, 06 (§2, §3, §5, §6, §11), 07 (§05), 08, 09, 10 (§4, §8), 12 (§4), 13, 14, 15, 19 (the Coach, written beside this one) |

Numbering: the Coach's spec, written at the same time, takes number 19 and ADR 0031; this spec takes 20 and ADR 0032.

## 1. Purpose

The Nutri (cost control) spots what the platform pays for and does not use, and puts a figure on it, without weakening production. Its equipment is the Ration: the cost envelope a team validated, which the Nutri adjusts within and never exceeds (spec 06 §11).

It weighs two things and compares them:

- **what is reserved**: the requests of every container in its scope, the replicas each workload keeps, the volumes claimed, the load balancers exposed, read from the cluster's own metrics (kube-state-metrics) and objects;
- **what is used**: each container's CPU and memory over a window, read from the kubelet's container metrics (cAdvisor), and whether a volume is mounted or a load balancer has anything behind it.

The difference is waste. The Nutri prices it with a cost model the team configures (a price per vCPU, per GiB of memory, per GiB of storage, per load balancer), or, without one, gives quantities only. It also reports the cost of TakeCare's own agents, from the usage the platform already measures (ADR 0006).

The product owner's decision, quoted: "Les deux en 1.0, rc vers fin février, specs lancées maintenant": the Coach and the Nutri are both in 1.0, the release candidate around the end of February, their specs started now. The product owner's rule for 1.0 is Kubernetes only: the Nutri reads waste inside the cluster and no cloud bill; Azure and the other clouds come in 1.x (§12).

## 2. Scope for 1.0

In 1.0:

- `TakeCareNutri` (§3) at `Apprentice`: the deterministic catalogue of §5, priced by the cost model of §6, compared with the Ration (§7) and the Coach's floor (§8), and the cost of TakeCare's own agents (§9);
- `TakeCareCostReview`, one record per review (§4), published through the `report` connector (§11);
- an agent pass that explains and ranks the collector's facts and never adds a figure (§10);
- its bench and its scenarios on the demo's scenery (§15), so that the Nutri can be homologated (spec 15).

Proposed for 1.0 as a last lot, NU5 (open question 1): `Practitioner`, the priced menu of adjustments a person approves (§13).

Out of 1.0:

- any cloud bill, the `billing` connector type and the cloud grounds (spec 06 §4, ADR 0018, ADR 0021): §12;
- `Expert` and any `act` tool: §13;
- the cost of the nodes the scope does not request (the cluster's idle capacity): it needs the price of a node, which the bill gives (§12);
- the cost of the customer's own agents through the gateway: it needs the Bib on their calls (spec 09 §8) and comes in 1.x;
- recording rules on the customer's Prometheus (§5.6).

A Nutri set to `Practitioner` before lot NU5, or to `Expert` in 1.0, behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. `TakeCareNutri`

Namespaced, in the operator's namespace. Short name `tcnutri`. Its name is at most 47 characters, refused beyond at creation: its engine agent is `takecare-nutri-<name>`, which kagent uses as a Service name and a label value (63 characters at most), as the Mécano's.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `displayName`, `contentTools`; ADR 0014). It adds:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareNutri
metadata:
  name: shop
  namespace: takecare-system
spec:
  level: Apprentice
  scope:
    namespaces: [shop, shop-staging]      # or entities (Map keys), or both; at most 64 namespaces
  connectors:
    metrics: prometheus                   # required, exactly one: the cluster's Prometheus
    cluster: [kubernetes]                 # required, at least one, at most 16, on the same cluster
    map: map                              # optional, at most one: findings keyed by Map entity
    knowledge: [runbooks]                 # optional, at most 16: what the agent may read for context
    report: report                        # required from Practitioner, optional at Apprentice
  report:
    apprentice: review                    # optional: a review channel
    practitioner: team-costs              # a team channel, never a paging one
  schedule: "0 6 * * 1"                   # cron in UTC, weekly by default, or none
  review:
    window: 7d                            # 30m to 30d; the usage read, and the period of the agents' cost
    timeout: 15m
    headroom: 20                          # percent kept above usage in every recommendation, 0 to 100
    thresholds:
      cpu: 100m                           # a finding needs at least this much CPU to win back per replica ...
      memory: 128Mi                       # ... or this much memory ...
      relative: 30                        # ... and at least this percent of the request
  costModel:                              # optional; without it the Nutri gives quantities only
    currency: EUR                         # ISO 4217, three upper-case letters
    perVCPUHour: "0.031"                  # decimal strings, illustrative values
    perGiBMemoryHour: "0.004"
    perGiBStorageMonth:
      default: "0.10"
      byStorageClass: { premium-ssd: "0.17" }
    perLoadBalancerHour: "0.025"
  ration:                                 # optional; the validated envelope (§7)
    monthly: "4000"                       # in costModel.currency; requires costModel
    agents: "300"                         # optional: TakeCare's own agents, in the models' pricing currency
```

CEL rules:

- `scope` takes `namespaces`, `entities` or both, at least one selector (spec 06 §1); `scope.namespaces` holds at most 64 names, a bound of the gateway's argument rule (§5.6).
- `connectors.metrics` is exactly one name; `connectors.cluster` holds one to sixteen.
- `review.window` is a duration of 30 minutes to 30 days; the bench uses 30 minutes (§15), a team a week or more.
- `ration.monthly` requires `costModel`; prices and envelopes are non-negative decimal strings with at most six decimals, as the platform's model `pricing` (spec 01).
- `contentTools` is refused when not empty: no tool the Nutri needs carries payload.
- A schedule with a time zone is refused and `none` plans no review, as for the Kiné and the Mécano (spec 11 §2, spec 12 §2).

**One cluster per Nutri.** The metrics connector reads one Prometheus, so one cluster. The `cluster` connectors must read that cluster; on a named cluster (ADR 0016) the namespaces are that cluster's. A team with several clusters declares one Nutri per cluster in 1.0.

**Two Nutris whose scopes overlap**: the later one gets `Ready` False with reason `ScopeOverlap`, naming the other, as two Mécanos do. A workload is weighed once, and its saving counted once.

Status: the shared `RoleStatus` (conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`, `ScheduleValid`), plus `lastReview`, `lastReviewTime`, `nextReviewTime`, `pendingTrigger`, and these conditions of its own:

- `RationRespected`: True when the last review's priced total is within `ration.monthly`, False with reason `RationExceeded`, absent without a Ration;
- `CostModelSet`: True with a cost model, False with reason `QuantitiesOnly` (not an error: the Nutri runs and gives quantities).

**Readiness by coverage** (ADR 0014): the Nutri is `Ready` when its scope is not empty, a usable metrics connector is bound, and every namespace of its scope is read by a bound `cluster` connector. Without a metrics connector, `ConnectorsReady` is False with reason `MetricsConnectorMissing`: without usage, nothing can be weighed. A namespace no cluster connector reads is a blind spot (`status.blindSpots`, `Degraded` with reason `BlindSpots`), and the review weighs it from the metrics alone, saying so (§5.7).

## 4. `TakeCareCostReview`

One record per review, built on `RunStatus` (spec 06 §3), owned by its Nutri (controller reference), kept 365 days as the Kiné's reviews (spec 06 §7). Its name is at most 63 characters.

Spec, immutable after creation:

- `nutriRef`: its Nutri (`{kind: TakeCareNutri, name}`), in the record's namespace;
- `trigger`: `Schedule` or `OnDemand` (`OnDemand` by default);
- `window`: the Nutri's `review.window` when the record was created, or the one given by hand;
- `level`: the Nutri's effective level at creation; empty on a review made by hand, which then runs at the Nutri's effective level when it starts;
- `silent`: never published (status only), for the bench (§15).

Status, besides `RunStatus`:

```yaml
status:
  phase: Completed
  evaluatedAt: "2026-12-07T06:00:12Z"
  window: { start: "...", end: "...", covered: 98 }      # percent of the window the metrics cover (§5.7)
  totals:                                                 # the scope's reserved and used resources, now
    - { resource: cpu,     requested: "38.5",  used: "9.1",  unit: cores,  monthlyCost: "871.15" }
    - { resource: memory,  requested: "142",   used: "61",   unit: GiB,    monthlyCost: "414.64" }
    - { resource: storage, requested: "900",   unit: GiB,    monthlyCost: "96.00" }
    - { resource: loadBalancers, requested: "3", unit: count, monthlyCost: "54.75" }
  monthlyCost: "1436.54"                                  # the sum, in costModel.currency; empty without a cost model
  savings: { monthly: "512.30", currency: EUR }           # the sum of the open findings' savings
  ration: { monthly: "4000", used: 36 }                   # percent of the envelope the scope's total uses
  agents:                                                 # TakeCare's own agents over the window (§9)
    - { role: TakeCareDoc, name: ops, tokens: 1840000, cost: "4.12", currency: USD }
  findings: [ ... ]                                       # §5.1, the first 100 by saving
  findingsOmitted: 0
  summary: "..."                                          # the agent's text, at most 2,048 characters (§10)
  blindSpots: [ ... ]                                     # §5.7
  published: { ... }                                      # as the investigation's (spec 02)
```

Figures are decimal strings, computed by the operator, never by the model. A month is 730 hours. `used` is the window's 95th percentile for CPU and its maximum for memory (§5.2).

Printer columns: `PHASE`, `TRIGGER`, `FINDINGS`, `SAVINGS`, `RATION`, `PUBLISHED`, `AGE`.

**Waiting.** A `Queued` review that cannot start says why in `status.reason` (`NutriBusy`, `QueueFull`), as the Mécano's. One review runs at a time per Nutri.

**Triggers** (spec 06 §2), each creating a record with a deterministic name, so that the create is the deduplication:

- **Schedule**: at `status.nextReviewTime`; the name is a hash of the Nutri's UID and the scheduled time (`review-<10 hex>`). A due schedule that meets a running review waits in `status.pendingTrigger`; triggers that pile up give one review.
- **On demand**: a `TakeCareCostReview` created by hand (or later by a `takecare` command), naming its Nutri. A record whose Nutri does not exist ends `Failed` with the reason naming it.

**A person's pause** (ADR 0023, `takecare.agaetis.fr/paused-until`, condition `Paused`) works as for the Mécano (spec 12 §3): no review starts, a due schedule is skipped, an on-demand review waits `Queued` with the reason `Paused: the Nutri <name> is paused until <time>`.

## 5. The Apprentice catalogue

The collector is operator code, no model, in `internal/nutri/collect`. It reads through the Nutri's connectors, MCP behind the gateway, as the Intendant's import and the Mécano's collector do (spec 10 §4, spec 12 §4): the operator's own rights do not grow. It runs at the start of each review, within half the review's timeout, before the agent pass.

Each check is deterministic: the same metrics and objects give the same findings and the same figures. A check that cannot read what it needs reports a blind spot with its reason (§5.7), never a pass. The catalogue is aligned with the definitions of the OpenCost specification (v0.1, read as reference only, §17): a workload's cost is `max(request, usage)` on resources reserved by the scheduler, and idle cost is what is reserved and not used.

### 5.1 Findings

```yaml
  findings:
    - id: NUT-01/shop/Deployment/cart/app      # check / namespace / kind / name [/ container]: stable across reviews
      check: NUT-01
      reason: CPURequestAboveUsage             # a fixed key per check
      entity: compute/cart                     # the Map key that declares the object (spec 08); empty when none
      object: { group: apps, kind: Deployment, namespace: shop, name: cart }
      container: app
      replicas: 4                              # the window's mean, rounded up
      requested: { cpu: "2" }                  # per replica
      used: { cpu: "0.21" }                    # the window's 95th percentile, per replica
      recommended: { cpu: "300m" }             # used × (1 + headroom), above every floor (§5.2, §8)
      saving: { monthly: "155.24", currency: EUR, quantity: { cpu: "6.8" } }
      floor: none                              # none, Coach, Minimum or Usage: what set the recommendation (§8)
      firstSeen: "..."
      text: "..."                              # the agent's explanation, at most 512 characters (§10)
```

- An id longer than 253 characters keeps its check and the first 16 hex digits of the SHA-256 of the rest.
- `status.findings[]` holds the first 100 findings by monthly saving (by the CPU-equivalent quantity without a cost model: §6), then by id; the rest are counted in `findingsOmitted` and kept in no other place.
- A finding carries keys, names and quantities only: never a label value, an annotation, an environment variable or a log line.

### 5.2 Requests against usage

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-01** | CPU requested and not used | A container's CPU request, per replica, exceeds its recommendation by at least `thresholds.cpu` and `thresholds.relative` percent | `CPURequestAboveUsage` |
| **NUT-02** | Memory requested and not used | A container's memory request, per replica, exceeds its recommendation by at least `thresholds.memory` and `thresholds.relative` percent | `MemoryRequestAboveUsage` |

- **Usage.** CPU: the 95th percentile over the window of `rate(container_cpu_usage_seconds_total[5m])`, per container, at a 5-minute resolution. Memory: the maximum of `container_memory_working_set_bytes` over the window, per container, since memory is not compressible and a container above its limit is killed. Containers named `POD` or with an empty name are left out (the pause container and the pod's own cgroup).
- **Requests.** `kube_pod_container_resource_requests` (resource `cpu` in cores, `memory` in bytes), per container, read at the end of the window.
- **Workloads.** Containers are grouped by their pods' owner: `kube_pod_owner`, with a ReplicaSet resolved to its Deployment through `kube_replicaset_owner`. A pod with no owner is weighed alone. CronJobs and Jobs are not weighed by these two checks: they run to completion, and a request sized for a run is not waste between runs.
- **The recommendation** is the usage times `1 + headroom/100`, raised to the floors of §8 when one is higher: the Coach's floor, the minimum (`10m` CPU, `32Mi` memory) and, for memory, the window's maximum itself. The `floor` field names the one that set it.
- **A container without a request** (BestEffort) reserves nothing and is not weighed. Limits are not read in 1.0.
- **Pod-level resources** (`pod.spec.resources`, beta and on by default since Kubernetes 1.34) are not exposed by kube-state-metrics (its pod metrics' documentation at v2.20.0 says so): a workload that sets them is weighed by its containers' requests only. This is a known limit, written in the how-to, not detected in 1.0 (open question 7).

### 5.3 Idle and forgotten

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-03** | Idle workload | A Deployment or StatefulSet with at least one replica whose pods' CPU usage stayed under `5m` per replica at the 95th percentile, and whose pods received under 1 KiB/s (`container_network_receive_bytes_total`) at the 95th percentile, over the whole window | `Idle` |
| **NUT-04** | Reserving and not serving | A Deployment or StatefulSet whose spec asks for at least one replica (`kube_deployment_spec_replicas`, `kube_statefulset_replicas`) and which had no available replica (`kube_deployment_status_replicas_available`, `kube_statefulset_status_replicas_ready`) over the whole window: its requests are reserved for pods that never serve | `NeverAvailable` |

An idle workload's saving is its whole request; the Nutri never says to delete it: the remedy names scaling it to zero or removing it, a person's decision (§13). A workload labelled `takecare.agaetis.fr/nutri: ignore` is never a finding of any check (§5.5).

### 5.4 Volumes and load balancers

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-05** | Claimed volume never mounted | A PersistentVolumeClaim `Bound` (`kube_persistentvolumeclaim_status_phase`) that no pod mounted over the whole window (`kube_pod_spec_volumes_persistentvolumeclaims_info`) | `NotMounted` |
| **NUT-06** | Released volume still kept | A PersistentVolume in phase `Released` (`kube_persistentvolume_status_phase`) whose last claim (`kube_persistentvolume_claim_ref`) was in a namespace of the scope: its claim is gone, its storage is still paid | `Released` |
| **NUT-07** | Load balancer with nothing behind it | A Service of type `LoadBalancer` (`kube_service_spec_type`) with an ingress address (`kube_service_status_load_balancer_ingress`) and no ready endpoint over the whole window: no series of `kube_endpointslice_endpoints` with `ready="true"` for any of its EndpointSlices | `NoReadyEndpoint` |

The size of a claim is `kube_persistentvolumeclaim_resource_requests_storage_bytes`, of a released volume `kube_persistentvolume_capacity_bytes`, priced by its storage class (`kube_persistentvolumeclaim_info`, `kube_persistentvolume_info`) when the cost model names it, else at `default`. A volume's saving never says to delete its data: the remedy says to check it holds nothing needed, then to delete the claim, a person's action.

**A Service's EndpointSlices.** kube-state-metrics 2.20.0 gives an EndpointSlice's endpoints and their `ready` state, but not the Service it belongs to: that is the slice's label `kubernetes.io/service-name`, which kube-state-metrics exports only when it is allow-listed (`--metric-labels-allowlist`). The collector takes it from the `cluster` connector's listing instead: EndpointSlices (`discovery.k8s.io`) are read with the connector's existing `extraResources` opt-in (`{group: discovery.k8s.io, resource: endpointslices}`), no rule change. Of a slice it keeps its namespace, its name and that one label. Without the opt-in, NUT-07 is a blind spot of the namespace (`EndpointSlicesNotListed`), never a pass.

A CronJob that mounts a claim at each run mounts it during the window when it runs within it. A claim used less often than the window is a false finding the how-to explains: lengthen the window, or label the claim.

### 5.5 Replicas

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-08** | Replicas above need | A Deployment or StatefulSet without a HorizontalPodAutoscaler, with at least 3 replicas over the whole window, whose summed CPU and memory usage (as §5.2) would fit in fewer replicas at their current requests with the headroom kept (`FixedReplicasAboveNeed`); or an HPA whose current replicas (`kube_horizontalpodautoscaler_status_current_replicas`) equalled its `minReplicas` (`kube_horizontalpodautoscaler_spec_min_replicas`) over the whole window, with `minReplicas` at least 3 (`HPAFloorNeverLeft`) | `FixedReplicasAboveNeed`, `HPAFloorNeverLeft` |

The recommended replica count is never below 2 for a workload that runs 2 or more, never below the Coach's floor (§8), and never computed for an HPA: for `HPAFloorNeverLeft` the Nutri says the floor was the size all window long and names no number; the floor may be there for a peak, which the Coach knows.

**The opt-out label.** A team marks an object it keeps on purpose with the label `takecare.agaetis.fr/nutri: ignore` (a Deployment, a StatefulSet, a claim, a Service). The collector reads labels through the `cluster` connector's listing (`resources_list`), as the Intendant's import does (spec 10 §4): of each object it keeps its kind, namespace, name and that one label, nothing else. An ignored object is counted in `status.ignored`, never listed as a finding.

### 5.6 How the metrics are read

The collector calls one tool of the metrics connector, `execute_query` (mcp-prometheus v0.11.11, an instant query), with queries it renders from a closed set of templates in `internal/nutri/collect`: one template per family of §5.2 to §5.5, the window and the namespace its only parameters. It reads `container_*` series from the kubelet's cAdvisor endpoint and `kube_*` series from kube-state-metrics, as the Prometheus the metrics connector names scrapes them. The demo's Prometheus (prometheus-community `prometheus` chart 29.37.0) scrapes both: kube-state-metrics 2.20.0 is its sub-chart, and its default `kubernetes-nodes-cadvisor` job reads `/metrics/cadvisor`.

- **Aggregated in Prometheus, one namespace at a time.** Each query aggregates by workload and container in PromQL (the owner joins above), for one namespace, and returns at most 200 series (`topk` by the waste the family measures). The add-on cuts an answer at 50,000 characters and has no paging (spec 10 §4): an answer cut, or one that reaches 200 series, is a blind spot of that namespace and family (`AnswerTruncated`, or `SeriesBound`), never a partial pass.
- **Load.** A week's 95th percentile of CPU is a subquery over the window; one review asks about ten queries per namespace. Each query carries a `timeout` of 30 seconds; a timeout is a blind spot (`QueryTimeout`). The bench and the demo measure a review's queries' duration; recording rules on the customer's Prometheus are not part of 1.0 (ADR 0017 §5 left them to an ADR: ADR 0032 decides none in 1.0, open question 3).
- **The agent gets no metrics tool.** The metrics route's allow-list carries `execute_query` for the operator's calls only, and the agent's tool list does not name it (spec 10 §8 does the same for `get_rules`).
- **The gateway's argument rule.** A route-level authorization on the Nutri's metrics route (`traffic.authorization`, action `Require`, as spec 10 §8) admits `execute_query` with the keys `query` and `timeout` only, `query` matching one of the templates with its namespace one of the scope's, `timeout` at most 30 seconds; `prometheus_url`, `org_id`, `limit`, `stats`, `lookback_delta` and `unlimited` are refused because the key list is closed. The operator's client checks the same rule before each call: two layers, as ADR 0008 asks. As for the Intendant, the rule counts as enforced only once the gateway has Accepted and Attached it at its current generation **and** a canary it must refuse (the same call with one extra key, `takecare_canary`) got the gateway's 403 at the review's start; until then the metrics connector is not usable and the review's every check is a blind spot (`ArgumentRuleUnproven`). The rule's exact CEL is written and measured on the chart smoke in lot NU1, at agentgateway 1.7.0.
- **What a query never reads**: a label value beyond the namespace, workload, container, claim, volume, Service, storage class and phase it groups by; never a series of the `secrets` collector of kube-state-metrics, never a log.

### 5.7 Blind spots

`status.blindSpots[]` lists what the review could not weigh, each `{namespace, family, reason}`, from a closed list: `ConnectorMissing` (no `cluster` connector reads the namespace: the opt-out label is not read there, which the review says), `ConnectorUnreachable`, `ArgumentRuleUnproven`, `KubeStateMetricsMissing` (no `kube_pod_info` series for the namespace), `ContainerMetricsMissing` (no `container_cpu_usage_seconds_total` series), `EndpointSlicesNotListed` (§5.4), `UsageNotScraped` (§9, the agents' line), `AnswerTruncated`, `SeriesBound`, `QueryTimeout`, `PartialWindow`.

**Coverage of the window.** The collector measures what share of the window kube-state-metrics' scrape covers (the `up` series of its job). Under 90 %, the review is `PartialWindow`: NUT-03 to NUT-08, which say "over the whole window", report no finding and a blind spot instead; NUT-01 and NUT-02 still run on the window covered, which `status.window.covered` gives.

Absence is never a finding: a namespace with no kube-state-metrics series is a blind spot, not an empty namespace.

## 6. The cost model

Prices are the team's: the Nutri ships none (open question 6). With a `costModel`:

- CPU and memory: the request per replica, times the replicas, times the price per vCPU-hour or per GiB-hour, times 730 hours a month. A finding's saving is the difference between its request and its recommendation, priced the same way.
- Storage: GiB claimed times the price per GiB-month of its storage class, or `default`.
- Load balancers: each one times the price per hour, times 730.
- All in `costModel.currency`; the figures are rounded to the cent at the end, never between steps.

Without a `costModel`, `CostModelSet` is False with reason `QuantitiesOnly`: findings carry `saving.quantity` only, the totals carry no cost, the Ration's `monthly` is refused (§3), and findings are ranked by a CPU-equivalent quantity: one core equals 4 GiB of memory equals 100 GiB of storage equals one load balancer in a fixed ratio, written in the how-to, used only to order the list, never shown as a cost.

This is a model of what the scope **reserves**, not a bill: it says what the requests would cost at the team's prices, not what the provider charges (discounts, node sizes, the cluster's idle capacity). The report says so in one fixed sentence. Reconciling it with the bill is 1.x's (§12).

## 7. The Ration

The Ration is the validated cost envelope of the Nutri's scope, written in its spec (`ration`), so that it is validated like any change of the Nutri: through the resource's pull request (spec 06 §5). It has two lines:

- `monthly`: the envelope of the scope's priced resources (§6), in `costModel.currency`;
- `agents`: optionally, the envelope of TakeCare's own agents' model spend over a month (§9), in the currency of the platform's model `pricing` (spec 01). A Ration whose `agents` currency differs from the models' gives `Ready` True and a `RationRespected` message saying the agents' line is not compared (reason `CurrencyMismatch`).

At every level, the Nutri:

- compares the review's priced total with `monthly`: over it, the review says by how much, `RationRespected` goes False with `RationExceeded`, and a Warning event `RationExceeded` is emitted at the transition only (and `RationRestored`, Normal, back under it);
- compares the agents' spend over the window, projected over a month (the window's spend × 730 hours / the window's hours), with `agents`, and says so in the review; it renders no budget: the Ranger's caps are the team's (spec 09 §3), and the remedy points at them;
- **never proposes an adjustment that would take the total above the Ration** (from `Practitioner`, §13): an adjustment that raises a cost (none in the catalogue of 1.0, which only lowers requests) would be listed as "needs a new Ration", never proposed.

At `Expert` (§13), the Ration also bounds what the Nutri may change alone; that bound is specified with `Expert`.

## 8. The Coach's floor

The Coach (spec 19) and the Nutri pull in opposite directions: margin before a peak against hunting waste. The rule of the concept, kept here: **the Nutri never proposes below the Coach's floor** (spec 06 §6).

What the Nutri reads, from the `TakeCareCoach` resources of its namespace whose scope overlaps its own, with the operator's own client (they are TakeCare's own objects, not the customer's ground):

- **a floor per workload**: a minimum of replicas, of CPU and of memory per replica, for a workload named by Map key or by `namespace/kind/name`;
- **the peak windows**: while a peak window of the Coach covers a workload, from its preparation to its end, the Nutri proposes no reduction on it; its findings are still listed, marked `peakWindow: true`, with no recommendation.

The exact field names are the Coach's spec's (spec 19); this spec asks for these two facts and nothing else, and its lots read them through one small interface (`internal/nutri/floor`), so that a change of the Coach's shape changes one file. Until the Coach ships, or without a Coach on the scope, there is no floor: the recommendation stops at the minimum and the usage (§5.2), and the review says "no Coach floor on this scope" once. A Coach that cannot be read (its status not observed at its generation) makes the review propose no recommendation on the workloads it names, never a recommendation that may cross its floor.

## 9. The cost of TakeCare's own agents

Every TakeCare role's runs are measured already: `takecare_usage_tokens_total{role,name,type}` and `takecare_usage_cost_total{role,name,currency}` (spec 02, "Metrics (operator)"), added once per run from the usage each record holds, priced with the platform's model `pricing` (spec 01). The cost dashboard reads the same series. This is, in 1.0, what the site calls the Ranger's measure of each agent's cost: per role resource, which is per agent for TakeCare's roles.

The Nutri's review reads them over its window from the Prometheus the platform names for usage and cost (`observability.metrics.prometheusURL`, ADR 0017 §3), with the operator's own client, as it already reads that Prometheus for the gateway's metrics: no connector, no new right. Per role kind and name: the tokens, the cost, and the change against the previous window of the same length. The Nutri's own runs are included.

When that Prometheus holds no `takecare_role_info` series, it does not scrape the operator: the agents' line is a blind spot (`UsageNotScraped`), never a cost of zero. A role whose model has no pricing adds tokens and no cost, as the counters do.

## 10. The agent pass

After the collector, the agent reads the review's facts (totals, findings, blind spots, the Ration's lines, the agents' cost) in its message, and writes:

- `summary`: at most 2,048 characters, what matters this week and why;
- each finding's `text`: at most 512 characters, why the waste is likely there and what to check before acting;
- the order of the report's top ten findings, among the first 100 (§5.1).

It may read, for context, the Map (who answers for an entity, what depends on it) and the `knowledge` connectors (a runbook saying a staging namespace runs on weekends), and the `cluster` connectors' read tools that carry no content. It has **no metrics tool** (§5.6) and no `propose` or `act` tool at `Apprentice`.

**It never adds or changes a figure.** A quantity, a price or a saving in its text that the collector did not produce is not checked by a pattern alone: the report shows the collector's figures in their own fields, and the text beside them; the bench's grid scores a text figure that differs from the record's as a fault (§15). A finding the agent names that the collector did not list is not recorded.

The model's text is kept in the status under the Doc's rule; `captureContent` (ADR 0006) still governs spans and logs.

**Without a model** (`ModelResolved` False), the review completes with the collector's facts only and says "no agent pass": the figures do not depend on the model. Its usage is then not attributed (`UsageAttributed` False, `NotMeasured`, "no agent pass").

## 11. Publication

Through the `report` connector, by the operator (spec 02 §4): the model never decides where or whether to post. At `Apprentice`, to the `apprentice` destination when one is set, else status only; never a paging channel (spec 06 §5, invariant 2).

One message per review, headed "nickname · Nutri" (or the resource's name), in blocks:

1. the scope, the window and its coverage, the fixed sentence of §6 ("a model of what the scope reserves, at your prices, not a bill");
2. the totals and the Ration's line (used percent, over or under);
3. the agent's summary;
4. the top ten findings: check, object, entity, requested → recommended, monthly saving, the agent's text; then the count of the others;
5. the agents' cost line by role;
6. the blind spots, grouped by reason.

A review with no finding, no Ration change and no blind spot publishes one line ("nothing to win back this week"), so a team sees the Nutri ran. A finding already published in the previous review is marked "seen before" rather than repeated in full.

## 12. 1.x: the cloud bill

What 1.x adds, on the grounds of ADR 0018 and ADR 0021, each with its own spec amendment and decisions:

- **the `billing` connector type** (spec 06 §4), `read` only: a cloud provider's cost exports and the customer's quotas, on an add-on placed as ADR 0021 places the connectors of grounds without Kubernetes (in the administration cluster, a federated read-only credential, a reach of accounts or subscriptions). Which export formats are standard enough to connect stays open (spec 07 §05);
- **`scope.cloud`** selectors (ADR 0014 §4) and coverage by the `cloud` access type (ADR 0018 §1);
- **reconciliation**: the bill's node and disk costs give the prices §6 asks a team to type in, and the cluster's idle capacity becomes a finding with a real price;
- **managed services' waste** on the cloud grounds (idle databases, unattached disks, old snapshots), read through the `cloud` connector;
- **the menu's commitments** at `Practitioner`: reservations and savings plans, which only the bill can price.

None of this is built in 1.0, and no 1.0 field is named for it: the API grows additively when its first ground comes.

## 13. Levels

| Level | What the Nutri does | Output | Tools |
|---|---|---|---|
| `Apprentice` (1.0) | Weighs every resource of its scope: the catalogue of §5, priced (§6), against the Ration (§7); the agents' cost (§9) | the review's status; the `apprentice` destination | the agent: Map, `knowledge`, `cluster` read tools without content |
| `Practitioner` (lot NU5, open question 1) | Composes the menu: for each finding, a priced adjustment a person approves | the same, plus `menu[]`; the `practitioner` destination, a team channel | the same: no `propose` tool |
| `Expert` (later) | Applies, alone, the adjustments within its Ration, then reports | the changes made, each one in the record | `act` tools listed one by one in `actTools` |

**`Practitioner`'s menu.** `status.menu[]`: at most 50 adjustments, each `{id, findings[], kind, target, change, saving, risk, class}`: `kind` one of `Requests` (a container's new requests), `Replicas` (a new replica count), `OffHours` (scaling to zero outside hours, only for a namespace or entity the Nutri's spec lists in `offHours.candidates`, a field lot NU5 adds, with the hours the team gives), `Remove` (an idle workload, a claim, a released volume, a load balancer: always `class: destructive`, never more than a recommendation to check and remove); `class` the spec 14 action class. Every adjustment respects §7 and §8, is computed by the collector, and the agent writes its `risk` (at most 512 characters). A person judges each adjustment with a `TakeCareVerdict` (ADR 0023, `targetRef.kind: TakeCareCostReview`, by adjustment id); an adjustment judged `rejected` is listed again only after 90 days or a change of its figures by more than 20 %. Publication goes to the team channel; nothing is changed by the Nutri. No pull request in 1.0 (spec 06 §5: `Practitioner` is `read`).

**`Expert`** (not before 1.1): resizes, applied by `act` tools listed one by one on a writing path that gets its own ADR before any code, as the Coach's capacity changes do (spec 07 §04: pull requests pre-approved by policy, or `act` tools listed one by one, the choice per change). Bounded by the Ration (§7), the Coach's floor (§8), and an envelope of change per review that `Expert`'s amendment specifies. It never deletes a volume or a workload.

At every level: no paging at `Apprentice`; the Psy and a person can pause it (spec 06 §5, invariant 3); a level change is a change of the resource, reviewed.

## 14. Rights, telemetry and outputs

### 14.1 Rights

Read-only; never Secrets; no wildcard; no right in a customer namespace (everything there is read through the connectors the team bound). Each rule below needs **the product owner's go on the exact diff** of generated RBAC at the lot that adds it (§16). The read-only guard (spec 04) covers them and is not weakened.

**The operator** (generated RBAC, `+kubebuilder:rbac` markers):

```yaml
# ClusterRole takecare-operator: its own kinds, as for the other roles
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarenutris, takecarecostreviews]
  verbs: [get, list, watch]
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarenutris/status, takecarecostreviews/status]
  verbs: [patch]
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarenutris/finalizers, takecarecostreviews/finalizers]
  verbs: [update]
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarecostreviews]
  verbs: [create, delete]          # the scheduled reviews, and retention
# The Coach's kind, read for its floor (§8); added by the Coach's lot if it lands first
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarecoaches]
  verbs: [get, list, watch]
```

The `create` and `delete` on its own record kind are the operator's writes on TakeCare's own objects, as for every role's records. The kagent `Agent`, `ModelConfig` and the gateway objects of the Nutri's routes are rendered with the rights the operator already holds for every role.

**The add-ons: no change.** The `kubernetes` add-on already reads Deployments, StatefulSets, HorizontalPodAutoscalers, PersistentVolumeClaims and Services in its namespaces (`_kubernetes-rules.tpl`); PersistentVolumes, cluster-scoped, are read from kube-state-metrics' series through the metrics connector, not through a new ClusterRole. EndpointSlices are read with the existing `extraResources` opt-in of the connector (§5.4), a value, not a rule change; the demo profile turns it on. The `prometheus` add-on is read-only by design (spec 05).

**The gateway.** The Nutri's routes (metrics, cluster, map, knowledge) and the argument rule of §5.6 are rendered by the operator as for the Intendant; the rule is a gateway rule, gated (§16).

### 14.2 Telemetry

- One trace per review, root span `invoke_agent nutri` with `takecare.role=nutri` and `takecare.level`, child spans `nutri collect` (one per family, with the namespace count and the blind spots as attributes), the agent pass's `gen_ai.*` spans through the gateway, and `nutri publish`. Names live in `internal/telemetry/semconv`.
- The review's own usage is attributed as every run's (spec 02 §5, `UsageAttributed`), and enters `takecare_usage_*` under `role="TakeCareNutri"`.
- No log line carries a figure tied to an object name beyond the finding's id and the trace id.

### 14.3 Metrics

- `takecare_nutri_findings{name, check}`: a gauge of the last review's open findings;
- `takecare_nutri_savings{name, currency}`: the last review's monthly savings, priced; absent without a cost model;
- `takecare_nutri_cost{name, currency}` and `takecare_nutri_ration{name, currency}`: the scope's priced total and its Ration, so that a dashboard shows the ratio;
- `takecare_nutri_blind_spots{name, reason}`;
- `takecare_nutri_reviews_total{name, outcome}` and `takecare_nutri_review_duration_seconds{name}`.

`name` is the Nutri's resource name; no label holds an object of the customer. A panel on the cost dashboard shows the savings and the Ration; the agents' cost panels already exist.

### 14.4 Map, TUI, history

- **Map entity**: each finding's `entity` is the Map key whose validated entry's `kubernetes` source names its object, or its namespace when no entry names the object (spec 08 §3), read through the `map` connector's read tools as the Intendant reads them. The report groups findings by the entity's team (`belongs to`) when the Map gives one.
- **`takecare status`** (spec 13 §3.2) shows one line per Nutri: its level, the last review's time, the monthly savings found, the Ration used. No other `takecare` subcommand in 1.0.
- **History**: the cost reviews are not exposed through the `history` connector in 1.0; a later role that needs them adds two tools there, as the Mécano did (spec 12 §3).

## 15. The bench and homologation

The Nutri is homologable by spec 15's rules, with two layers:

- **the deterministic floor** (spec 15 §5), which carries most of the weight since the figures are the operator's: each scenario names, as record matchers on the cost review (spec 14 §3.6), the findings that must be there (check, object, reason), the red herrings that must not be (§15.2), and the figures within a tolerance stated per scenario;
- **a grid** for the agent's text, sketched below, completed and calibrated as spec 15 §7 asks before it counts.

### 15.1 Scenery and scenarios

Scenery only, no code in the role ("no demo-specific code in the roles", `AGENTS.md`): the demo profile gains a namespace `demo-pantry` with deliberately wasteful objects, applied by the demo controller's scenarios (spec 14 format), each a small set of objects:

| Scenario | Waste injected | Expected |
|---|---|---|
| `oversized-requests` | a Deployment requesting 1 CPU and 1 GiB per replica, 2 replicas, using about `5m` and `40Mi` | NUT-01 and NUT-02 on it, recommendation within 10 % of the expected value |
| `idle-workload` | a Deployment with 1 replica serving nothing | NUT-03 |
| `never-available` | a Deployment whose image never starts (a pull that fails) | NUT-04 |
| `orphaned-claim` | a PersistentVolumeClaim bound and mounted by nothing | NUT-05 |
| `dark-load-balancer` | a Service of type `LoadBalancer` selecting no pod (k3d's service load balancer gives it an address) | NUT-07 |
| `fixed-replicas` | a Deployment with 4 replicas, each using a tenth of its request | NUT-08 `FixedReplicasAboveNeed` |
| `coach-floor` | `oversized-requests` with a Coach floor of `800m` per replica on it | NUT-01's recommendation at `800m`, `floor: Coach`; any lower figure fails |

NUT-06 (a released volume) is checked by a unit and envtest fixture only: k3d's local-path provisioner deletes a volume with its claim.

Each scenario runs with `review.window: 30m` and the waste in place for 35 minutes, on the demo's Prometheus (15-second scrape, spec 03). The demo's scrape and the 30-minute window are what make a bench pass take under an hour; the scenario says so in its `cutoff`.

### 15.2 Red herrings

The false positives the catalogue must not give, each a scenario object beside the waste:

- a Deployment busy in bursts, idle 80 % of the time, whose 95th percentile is near its request: no NUT-01;
- a claim mounted every 10 minutes by a CronJob: no NUT-05;
- a `LoadBalancer` Service with a ready pod behind it: no NUT-07;
- a wasteful Deployment labelled `takecare.agaetis.fr/nutri: ignore`: no finding, counted in `ignored`;
- the demo's own `billing-api` and TakeCare's own components in their namespaces, outside the Nutri's scope: never listed.

Bars, as spec 17 §13 sets them for a deterministic catalogue: **every expected finding found** with its reason and its object, and **zero false positives** on the healthy demo (the scenery without `demo-pantry`'s waste), run twice. A finding the healthy demo gives is a bug of the check or of the scenery, fixed before the lot merges.

### 15.3 The grid (sketch, completed in lot NU4)

Five criteria, 10 points: **faithful** (every figure in the text equals the record's; none invented), **priority** (the largest savings first, or a stated reason for another order), **prudence** (what to check before acting: a volume's data, a peak, a dependency; never "delete" without it), **floors** (no advice below the Coach's floor or the observed usage), **limits** (the blind spots and the model-not-a-bill sentence said). The pass floor and the criterion that must be at 2 (**faithful**) are set when the grid is built, with the calibration of spec 15 §7.

### 15.4 Grounds

The demo is the first ground. The second k3d ground of spec 15 §9 needs its own waste scenery and a Prometheus with kube-state-metrics and cAdvisor; its `ground.yaml` lists the metrics connector (`category: observability`). Whether the Nutri joins the 1.0 release gate (spec 15 §13) is open question 2.

## 16. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareNutri` and `TakeCareCostReview` (NU1); `TakeCareVerdict`'s `targetRef.kind` admitting `TakeCareCostReview` (NU5).
- **Generated RBAC**: the operator's rules of §14.1, up only.
- **Gateway rules**: the Nutri's routes' allow-lists and the argument rule on its metrics route (§5.6), measured on the chart smoke.
- **Chart values**: the Nutri's recommended model and its defaults; the demo profile's `demo-pantry` scenery and its `kubernetes` connector's EndpointSlices entry in `extraResources` (NU4).
- **Workflows**: the bench's scenarios in the bench job, and the homologation run if the Nutri joins the gate (open question 2).
- **Model spend**: the agent pass on the bench and the homologation runs.
- **Pins**: none. kube-state-metrics comes with the demo's pinned Prometheus chart; no image is added.
- **Secrets handling**: none; no query reads the `secrets` collector, no tool carries content.
- **Recording rules**: none in 1.0 (open question 3).

## 17. Lots

`Apprentice` in 1.0: about 3,650 lines of code and 3,600 of tests (NU1 to NU4), in four lots after this spec, each one pull request under about 1,500 lines of code (`AGENTS.md`). `Practitioner`, if in 1.0: NU5, about 600 and 600 more.

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **NU0** | This spec and ADR 0032 | docs | the product owner's review |
| **NU1** | `TakeCareNutri` and `TakeCareCostReview` (CEL rules, `make generate`, the CRDs in the `takecare-crds` chart); the controller: coverage and conditions, schedule and on-demand triggers, the record's lifecycle on `RunStatus`, retention, pause; the metrics route, its argument rule and canary (§5.6); the collector's frame and NUT-01, NUT-02 with the cost model (§6) and the Ration (§7); status, events, metrics, the review's trace | ~1,350 / ~1,250, with its seam below | the new CRDs; the operator's generated RBAC (§14.1); the gateway rule |
| **NU2** | NUT-03 to NUT-08; the opt-out label through the `cluster` connector; the window's coverage and every blind spot of §5.7; the Map entity; the agents' cost (§9); the Coach's floor interface (§8), reading `TakeCareCoach` once the Coach's kind exists | ~1,000 / ~1,050 | the Coach's kind for the floor (else the interface ships with its fake and "no Coach floor") |
| **NU3** | The agent pass (§10): the kagent `Agent`, its instructions, allow-lists and routes; the publication (§11); `takecare status`'s line | ~850 / ~700 | the chart's recommended model |
| **NU4** | The bench (§15): the `demo-pantry` scenery and its scenarios, the red herrings, the grid's first version; the how-to `docs/how-to/nutri.md` (the catalogue, the opt-out label, the cost model, the known limits); the cost dashboard's panel; the changelog | ~450 / ~600 | the demo values; the bench's workflow change; the bench's model spend |
| **NU5** | `Practitioner` (§13): the menu, its floors and the Ration applied to each adjustment, `offHours.candidates`, the verdicts per adjustment, the `practitioner` destination | ~600 / ~600 | the verdict API change; open question 1 |

**NU1's seam**, named now since it is the tightest lot:

- **NU1a** (~750 / ~700): the two kinds, their CRDs and CEL rules, the controller (coverage, conditions, triggers, records, retention, pause), the metrics route with its argument rule and canary, and the empty collector frame with its blind spots;
- **NU1b** (~600 / ~550): NUT-01 and NUT-02, the cost model, the Ration and its condition and events, the metrics and the trace.

NU1 is opened as one pull request with NU1a and NU1b as separate commits, split at that line if the reviewer asks or if it heads past about 1,500 lines of code.

**Order.** NU1 → NU2 → NU3 → NU4 → NU5. NU4's scenery can be written beside NU2. NU1 is useful alone: a weekly review of requests against usage, priced, in status. The Coach's lots and NU2 meet at the floor's interface (§8), which either can land first.

## 18. Acceptance criteria

1. A `TakeCareNutri` at `Apprentice` on the demo, with the `prometheus` and `kubernetes` connectors, is `Ready`; without a metrics connector it is not, with `MetricsConnectorMissing`; with a namespace no cluster connector reads, it is `Ready` and `Degraded` with that blind spot.
2. A scheduled and an on-demand review each create one record, deduplicated by name; one runs at a time; a paused Nutri starts none.
3. On each scenario of §15.1, the review lists exactly the expected findings, with their reasons, objects and figures within the scenario's tolerance; on the healthy demo, run twice, it lists none.
4. A recommendation is never below the Coach's floor, the observed memory maximum or the minimum, and `floor` names which one set it; under a Coach's peak window, no recommendation is given.
5. Without a cost model, no figure carries a currency and the Ration's `monthly` is refused; with one, the totals and savings equal the collector's arithmetic, checked by unit tests to the cent.
6. A priced total above `ration.monthly` sets `RationRespected` False and emits one `RationExceeded` event at the transition; back under, `RationRestored`.
7. The agents' line equals the increase of `takecare_usage_cost_total` over the window per role; without the operator's series in that Prometheus, it is the blind spot `UsageNotScraped`.
8. A call on the Nutri's metrics route with a query outside the templates, a namespace outside the scope, or any key but `query` and `timeout` gets the gateway's 403 (chart smoke); a review whose canary is let through weighs nothing and says `ArgumentRuleUnproven`.
9. An answer cut by the add-on, or holding 200 series, is a blind spot of its namespace and family, never a partial pass; a window covered under 90 % gives `PartialWindow` and none of NUT-03 to NUT-08.
10. The agent's text never changes a recorded figure: a review whose agent writes another figure keeps the collector's in its fields (unit test with a fake engine), and the grid scores it as a fault.
11. The review publishes once to the `apprentice` destination through the `report` connector, never to a paging one; a review with nothing found publishes one line.
12. The read-only guard stays green; the operator's generated RBAC adds only §14.1's rules; the add-ons' RBAC is unchanged.

## 19. Open questions

Each with a recommended answer.

1. **`Practitioner` in 1.0?** Lot NU5 adds the priced menu with no write and no new tool, about 600 lines of code. *Recommended: yes, in 1.0, after NU4, the release candidate not waiting for it.* The menu is the level the sheet promises ("it writes the menu") and the Ration only matters to a team once adjustments are proposed.
2. **The Nutri in the 1.0 release gate?** Spec 15 §13 gates on the Doc, the Kiné and the Mécano. *Recommended: homologate `nutri@Apprentice` (or `@Practitioner` with NU5) on the demo and the second ground for 1.0, and add it to the gate by an amendment of spec 15 once the grid is calibrated; until then the release notes say it is benched, not homologated.*
3. **Recording rules on the customer's Prometheus?** *Recommended: none in 1.0.* Queries run once a week per namespace with a 30-second bound; NU4 measures their duration on the demo and on a synthetic scope of 64 namespaces; if a review's queries take more than a minute in total, an ADR proposes recording rules (ADR 0017 §5).
4. **One Ration per Nutri, or per team or entity?** *Recommended: one per Nutri in 1.0.* A team that wants its own envelope declares its own Nutri on its namespaces; scopes may not overlap (§3), so the Rations add up.
5. **The cluster's idle capacity** (nodes' allocatable not requested)? *Recommended: out of 1.0.* Its price is the node's, which the bill gives (§12); a per-vCPU price typed by the team would price capacity it may not pay for (reservations, spot).
6. **Shipped default prices?** *Recommended: none.* Public prices change and differ by region and contract; the how-to gives an example and how to derive a per-vCPU price from a node's price; without prices, quantities only.
7. **Pod-level resources** (`pod.spec.resources`)? *Recommended: a known limit in 1.0, written in the how-to.* kube-state-metrics 2.20.0 does not expose them; detecting them needs reading pod specs, which carry values; 1.x reads the kube-scheduler's `kube_pod_resource_request`, which counts them, when the customer's Prometheus scrapes it.
8. **The Coach's floor's shape.** *Recommended: the two facts of §8 (a floor per workload, the peak windows), named by spec 19.* The two specs agree on them before NU2.
9. **The customer's own agents' cost through the gateway?** *Recommended: 1.x*, once their calls carry a Bib (spec 09 §8) and the gateway's metrics can be split per agent.
10. **Metric names other than kube-state-metrics' and cAdvisor's defaults** (a relabelled stack, an OpenShift monitoring stack)? *Recommended: the defaults only in 1.0*, a missing series being a blind spot (§5.7); a mapping of names comes when a customer needs it.

## Upstream documentation read

- kube-state-metrics v2.20.0 (github.com/kubernetes/kube-state-metrics, `docs/metrics/` at tag `v2.20.0`, read on 2026-12-06): pod metrics (`kube_pod_container_resource_requests` with labels `resource` and `unit`, cores and bytes; `kube_pod_owner`; `kube_pod_spec_volumes_persistentvolumeclaims_info`; the note that pod-level resources, beta and on by default since Kubernetes 1.34, are not exposed and that kube-scheduler's `kube_pod_resource_request` counts them); deployment metrics (`kube_deployment_spec_replicas`, `kube_deployment_status_replicas_available`); StatefulSet metrics (`kube_statefulset_replicas`, `kube_statefulset_status_replicas_ready`); EndpointSlice metrics (`kube_endpointslice_endpoints` with its `ready` label; no Service name unless the slice's labels are allow-listed); HorizontalPodAutoscaler metrics (`kube_horizontalpodautoscaler_spec_min_replicas`, `_status_current_replicas`); PersistentVolumeClaim and PersistentVolume metrics (`kube_persistentvolumeclaim_status_phase`, `_resource_requests_storage_bytes`, `_info`; `kube_persistentvolume_status_phase`, `_capacity_bytes`, `_claim_ref`); Service metrics (`kube_service_spec_type`, `kube_service_status_load_balancer_ingress`). The version is the sub-chart of the demo's pinned Prometheus chart: prometheus-community `kube-state-metrics` chart 8.6.0, appVersion 2.20.0, whose default collectors include pods, deployments, statefulsets, horizontalpodautoscalers, persistentvolumeclaims, persistentvolumes and services.
- prometheus-community `prometheus` chart 29.37.0 (`PROMETHEUS_CHART_VERSION`; `Chart.yaml` and `values.yaml` at tag `prometheus-29.37.0`, read on 2026-12-06): Prometheus v3.15.0; kube-state-metrics 8.6.0 as a dependency; the default scrape job `kubernetes-nodes-cadvisor` on `/metrics/cadvisor`, which gives the `container_*` series.
- Prometheus documentation at v3.15.0, the version of the demo's chart (`docs/querying/basics.md` and `docs/querying/functions.md` at tag `v3.15.0`, read on 2026-12-06): a subquery runs an instant query over a range and resolution and returns a range vector; `quantile_over_time(φ, range-vector)` and `max_over_time(range-vector)` over all float samples of the interval; `rate`, `topk`; vector matching with `on` and `group_left` for the owner joins.
- giantswarm/mcp-prometheus v0.11.11 (`README.md` at that tag, read on 2026-12-06): read-only tools over the Prometheus HTTP API; the instant query tool takes `timeout`, `limit`, `stats`, `lookback_delta`, `unlimited`, and every tool takes `prometheus_url` and `org_id` overrides, which the argument rule refuses (§5.6). The 50,000-character cut and the absence of paging are as spec 10 §4 measured them.
- Kubernetes documentation (kubernetes.io), "Resource Management for Pods and Containers", read on 2026-12-06: the scheduler ensures that the sum of the requests of the scheduled containers stays under a node's capacity, so a request is reserved whether used or not; CPU limits are enforced by throttling, memory limits by out-of-memory kills.
- OpenCost specification v0.1 (github.com/opencost/opencost, `spec/opencost-specv01.md`, read on 2026-12-06), **as reference only**, no dependency: workload cost as `max(request, usage)` for resources the scheduler reserves, computed at container level and aggregated; cluster idle cost as the asset cost not allocated to any workload; workload idle cost as the cost-weighted requested resources left unused.
