# 20 — The Nutri: Kubernetes cost control, Apprentice first

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Release | `Apprentice` in 1.0 (lots NU1a to NU4); `Practitioner` proposed for 1.0 as lot NU5, off the release candidate's critical path (open question 1); `Expert` later. Kubernetes only in 1.0: no cloud bill. OpenCost required as the cost source |
| Related decisions | ADR 0001, 0004, 0006, 0008, 0009, 0013, 0014, 0015, 0016, 0017, 0018, 0021, 0023; the Coach's role ADR (0031, proposed with spec 19); the Nutri's role ADR (0032), proposed with this spec; specs 00, 01, 02 (§4, §5), 05, 06 (§2, §3, §5, §6, §11), 07 (§05), 08, 09 (§4), 10 (§4, §8), 12 (§4), 13, 14, 15, 19 (the Coach, written beside this one) |

Numbering: the Coach's spec, written at the same time, takes number 19 and ADR 0031; this spec takes 20 and ADR 0032.

## 1. Purpose

The Nutri (cost control) spots what the platform pays for and does not use, and puts a figure on it, without weakening production. Its equipment is the Ration: the cost envelope a team validated, which the Nutri adjusts within and never exceeds (spec 06 §11).

It weighs two things and compares them:

- **what is reserved**: the requests of every container in its scope, the replicas each workload keeps and the volumes claimed, read from the cluster's own metrics (kube-state-metrics) and objects;
- **what is used**: each container's CPU and memory over a window, read from the kubelet's container metrics (cAdvisor), and whether a volume is mounted.

The difference is waste. **OpenCost prices it**: the Nutri reads the scope's costs and each workload's unit prices from one or more OpenCost instances, through a `cost` connector behind the gateway (§6). It also reports the cost of TakeCare's own agents, from the usage the platform already measures (ADR 0006).

The product owner's decisions, quoted:

- "Les deux en 1.0, rc vers fin février, specs lancées maintenant": the Coach and the Nutri are both in 1.0, the release candidate around the end of February, their specs started now. The rule for 1.0 is Kubernetes only: the Nutri reads waste inside the cluster and no cloud bill; Azure and the other clouds come in 1.x (§12).
- "OpenCost obligatoire pour le Nutri", "car le nutri est le vrai pilier […], il faut qu'il soit solide. Après si opencost est déjà déployé chez un client il faut peut-être laisser la possibilité de s'y connecter voire de cumuler les 2 si besoins de couvrir un périmètre plus large, le réutiliser": OpenCost is a required cost source; a customer's existing OpenCost can be connected and reused, and several sources can be combined (§6.3).

## 2. Scope for 1.0

In 1.0:

- `TakeCareNutri` (§3) at `Apprentice`: the deterministic catalogue of §5, priced by OpenCost (§6), compared with the Ration (§7) and bounded by the Coach's floor (§8), and the cost of TakeCare's own agents (§9);
- `TakeCareCostReview`, one record per review (§4), published through the `report` connector (§11);
- the connector type `cost` and the chart's `opencost` add-on, which renders a connector to an OpenCost and deploys nothing (§6.1);
- an agent pass that explains and ranks the collector's facts and never adds a figure (§10);
- its bench and its scenarios on the demo's scenery, with OpenCost in the demo stack (§15), so that the Nutri can be homologated (spec 15).

Proposed for 1.0 as a last lot, NU5 (open question 1): `Practitioner`, a menu of adjustments derived one to one from the findings, each judged by a person (§13).

Out of 1.0:

- any cloud bill, the `billing` connector type and the cloud grounds (spec 06 §4, ADR 0018, ADR 0021), and OpenCost's cloud costs (`get_cloud_costs`): §12;
- `Expert` and any `act` tool: §13;
- a Nutri whose scope spans several clusters (§3, open question 11);
- the cost of the nodes the scope does not request (the cluster's idle capacity): §12, open question 5;
- released volumes (formerly NUT-06) and load balancers with nothing behind them (formerly NUT-07): deferred to 1.x (§5.4);
- an HPA that never left its minimum (formerly NUT-08's `HPAFloorNeverLeft`): deferred to 1.x (§5.5);
- off-hours scaling in the menu (`offHours.candidates`): deferred with `Practitioner`'s second step (§13);
- the cost of the customer's own agents through the gateway: it needs the Bib on their calls (spec 09 §8) and comes in 1.x;
- recording rules on the customer's Prometheus: none in 1.0, decided by ADR 0031 (§5.6).

A Nutri set to `Practitioner` before lot NU5, or to `Expert` in 1.0, behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. `TakeCareNutri`

Namespaced, in the operator's namespace. Short name `tcnutri`. Its name is at most 47 characters, refused beyond at creation: its engine agent is `takecare-nutri-<name>`, which kagent uses as a Service name and a label value (63 characters at most). The prefix is 15 characters, so 48 would fit; 47 keeps the Mécano's bound, so that the two roles' rules read the same.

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
    namespaces: [shop, shop-staging]      # or entities (Map keys), or both; at most 64 namespaces once resolved
  connectors:
    metrics: prometheus                   # required, exactly one: the cluster's Prometheus
    cluster: [kubernetes]                 # required, at least one, at most 16, on the same cluster
    cost:                                 # required, one to four OpenCost sources (§6)
      - connector: opencost               # a connector of type cost
        clusterId: default-cluster        # OpenCost's CLUSTER_ID for this Nutri's cluster
        # namespaces: [shop]              # optional: the namespaces of the scope this source prices (§6.3)
    map: map                              # optional, at most one: what the agent may read for context
    knowledge: [runbooks]                 # optional, at most 16: what the agent may read for context
    report: report                        # required from Practitioner, optional at Apprentice
  report:
    apprentice: review                    # optional: a review channel
    practitioner: team-costs              # a team channel, never a paging one
  schedule: "0 6 * * 1"                   # cron in UTC, weekly by default, or none
  review:
    window: 7d                            # 30m to 30d; the usage read, the costs read, and the period of the agents' cost
    timeout: 15m
    headroom: 20                          # percent kept above usage in every recommendation, 0 to 100
    thresholds:
      cpu: 100m                           # a finding needs at least this much CPU to win back per replica ...
      memory: 128Mi                       # ... or this much memory ...
      relative: 30                        # ... and at least this percent of the request
  currency: USD                           # ISO 4217: the currency the bound OpenCost sources price in (§6.2)
  ration:                                 # optional; the validated envelope (§7)
    monthly: "4000"                       # in spec.currency
```

CEL rules:

- `scope` takes `namespaces`, `entities` or both, at least one selector (spec 06 §1); `scope.namespaces` holds at most 64 names. The bound applies to the **resolved** set too: a scope whose entities resolve, at review time, to more than 64 namespaces is not reviewed; the review ends `Failed` with reason `ScopeTooLarge`, naming the count, and `Ready` says so until the scope shrinks. 64 is a bound of the gateway's argument rules (§5.6, §6.4).
- `connectors.metrics` is exactly one name; `connectors.cluster` holds one to sixteen; `connectors.cost` holds one to four entries, each with a `connector` and a `clusterId` (1 to 63 characters of `[A-Za-z0-9._-]`); at most one entry has no `namespaces`; no namespace appears in two entries' `namespaces`; every entry names the same `clusterId` (one cluster per Nutri, below).
- `currency` is three upper-case letters, `USD` by default; `ration.monthly` is a non-negative decimal string with at most six decimals, as the platform's model `pricing` (spec 01).
- `review.window` is a duration of 30 minutes to 30 days; the bench uses 30 minutes (§15), a team a week or more.
- `contentTools` is refused when not empty: no tool the Nutri needs carries payload.
- A schedule with a time zone is refused and `none` plans no review, as for the Kiné and the Mécano (spec 11 §2, spec 12 §2).

**One cluster per Nutri.** The metrics connector reads one Prometheus, so one cluster. The `cluster` connectors must read that cluster; on a named cluster (ADR 0016) the namespaces are that cluster's; every `cost` entry names that cluster's OpenCost `clusterId`. A team with several clusters declares one Nutri per cluster in 1.0; the Rations then add up (open questions 4 and 11).

**Two Nutris whose scopes overlap**: the later one gets `Ready` False with reason `ScopeOverlap`, naming the other, as two Mécanos do. A workload is weighed once, and its saving counted once.

Status: the shared `RoleStatus` (conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`, `ScheduleValid`), plus `lastReview`, `lastReviewTime`, `nextReviewTime`, `pendingTrigger`, and one condition of its own, absent without a Ration:

- `RationRespected`: depends on `ration.monthly` only. True when the last review's priced total is complete and within it; False with reason `RationExceeded` when it is above; `Unknown` with reason `TotalIncomplete` when a blind spot of the last review touches the total (§5.7, §6.5), since a partial total can neither pass nor fail.

**Readiness by coverage** (ADR 0014): the Nutri is `Ready` when its scope is not empty and resolves to at most 64 namespaces, a metrics connector and at least one cost connector are bound and `Ready`, and every namespace of its scope is read by a bound `cluster` connector and priced by exactly one bound cost source (§6.3).

- Without a metrics connector, `ConnectorsReady` is False with reason `MetricsConnectorMissing`: without usage, nothing can be weighed.
- Without a cost connector, or with a bound one not `Ready` (its OpenCost unreachable, its type not `cost`, its tools not discovered), `ConnectorsReady` is False with reason `CostSourceMissing`, naming the connector and the namespaces it prices: OpenCost is required, and there is no fallback price. While the Nutri is not `Ready`, no review starts: a due schedule is skipped with a Warning event `ReviewSkipped` naming the reason, and an on-demand review waits `Queued` with that reason.
- A namespace no cluster connector reads is a blind spot (`status.blindSpots`, `Degraded` with reason `BlindSpots`), and the review weighs it from the metrics alone, saying so (§5.7).
- An argument rule not yet proven on the metrics or the cost route does not change `Ready`: as for the Coach and the Intendant, `ConnectorsReady` names it (reason `ConnectorsDegraded`) and each review blinds what needs the route (§5.6, §6.4).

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
  costSources:                                            # which source priced which namespaces (§6.3)
    - { connector: opencost, clusterId: default-cluster, namespaces: [shop, shop-staging] }
  totals:                                                 # the scope's reserved and used resources, and their cost over a month
    - { resource: cpu,     requested: "38.5",  used: "9.1",  unit: cores,  monthlyCost: "871.15" }
    - { resource: memory,  requested: "142",   used: "61",   unit: GiB,    monthlyCost: "414.64" }
    - { resource: storage, requested: "900",   unit: GiB,    monthlyCost: "96.00" }
    - { resource: other,   monthlyCost: "54.75" }        # OpenCost's total minus the three lines above (GPU, network, load balancers)
  monthlyCost: "1436.54"                                  # the sum, in spec.currency
  savings: { monthly: "512.30", currency: USD }           # one saving per object and resource (§5.6)
  ration: { monthly: "4000", used: 36 }                   # percent of the envelope the scope's total uses
  agents:                                                 # TakeCare's own agents over the window (§9)
    - { role: TakeCareDoc, name: ops, tokens: 1840000, cost: "4.12", currency: USD }
  findings: [ ... ]                                       # §5.1, the first 100 by saving
  findingsOmitted: 0
  ignored: 2                                              # objects with the opt-out label (§5.5)
  summary: "..."                                          # the agent's text, at most 2,048 characters (§10)
  blindSpots: [ ... ]                                     # §5.7
  published: { ... }                                      # as the investigation's (spec 02)
```

Figures are decimal strings, computed by the operator, never by the model. A month is 730 hours; a cost read over the window is projected to a month by `× 730 / the window's hours`. `used` is the window's 95th percentile for CPU and its maximum for memory (§5.2).

Printer columns: `PHASE`, `TRIGGER`, `FINDINGS`, `SAVINGS`, `RATION`, `PUBLISHED`, `AGE`.

**Waiting.** A `Queued` review that cannot start says why in `status.reason` (`NutriBusy`, `QueueFull`, `CostSourceMissing`, `Paused`), as the Mécano's. One review runs at a time per Nutri.

**Triggers** (spec 06 §2), each creating a record with a deterministic name, so that the create is the deduplication:

- **Schedule**: at `status.nextReviewTime`; the name is a hash of the Nutri's UID and the scheduled time (`review-<10 hex>`). A due schedule that meets a running review waits in `status.pendingTrigger`; triggers that pile up give one review.
- **On demand**: a `TakeCareCostReview` created by hand (or later by a `takecare` command), naming its Nutri. A record whose Nutri does not exist ends `Failed` with the reason naming it.

**A person's pause** (ADR 0023, `takecare.agaetis.fr/paused-until`, condition `Paused`) works as for the Mécano (spec 12 §3): no review starts, a due schedule is skipped, an on-demand review waits `Queued` with the reason `Paused: the Nutri <name> is paused until <time>`.

## 5. The Apprentice catalogue

The collector is operator code, no model, in `internal/nutri/collect`. It reads through the Nutri's connectors, MCP behind the gateway, as the Intendant's import and the Mécano's and the Coach's collectors do (spec 10 §4, spec 12 §4, spec 19 §4): the operator's own rights do not grow, except to read TakeCare's own Coach records (§8). It runs at the start of each review, within half the review's timeout, before the agent pass.

Each check is deterministic: the same metrics, objects and costs give the same findings and the same figures. A check that cannot read what it needs reports a blind spot with its reason (§5.7), never a pass. The catalogue follows the definitions of the OpenCost specification, which OpenCost itself implements (§6): a workload's cost is `max(request, usage)` on resources the scheduler reserves, and idle cost is what is reserved and not used.

### 5.1 Findings

```yaml
  findings:
    - id: NUT-01/shop/Deployment/cart/app      # check / namespace / kind / name [/ container]: stable across reviews
      check: NUT-01
      reason: CPURequestAboveUsage             # a fixed key per check
      object: { group: apps, kind: Deployment, namespace: shop, name: cart }
      container: app
      replicas: 4                              # the window's mean, rounded up
      requested: { cpu: "2" }                  # per replica
      used: { cpu: "0.21" }                    # the window's 95th percentile, per replica (§5.2)
      recommended: { cpu: "300m" }             # used × (1 + headroom), above every floor (§5.2, §8)
      unitPrice: { cpuCoreHour: "0.0316" }     # from OpenCost, for this workload (§6.2)
      saving: { monthly: "155.24", currency: USD, quantity: { cpu: "6.8" } }
      floor: none                              # none, Coach or Minimum: what set the recommendation (§8)
      firstSeen: "..."
      text: "..."                              # the agent's explanation, at most 512 characters (§10)
```

- An id longer than 253 characters keeps its check and the first 16 hex digits of the SHA-256 of the rest.
- `status.findings[]` holds the first 100 findings by monthly saving, then by id; the rest are counted in `findingsOmitted` and kept in no other place.
- A finding carries keys, names and quantities only: never a label value, an annotation, an environment variable or a log line.
- A finding names its object, not a Map entity: the agent reads the Map for context (§10) and may group findings by team in its summary; the collector does not resolve entities in 1.0.

### 5.2 Requests against usage

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-01** | CPU requested and not used | A container's CPU request, per replica, exceeds its recommendation by at least `thresholds.cpu` and `thresholds.relative` percent | `CPURequestAboveUsage` |
| **NUT-02** | Memory requested and not used | A container's memory request, per replica, exceeds its recommendation by at least `thresholds.memory` and `thresholds.relative` percent | `MemoryRequestAboveUsage` |

- **Usage, per container, across replicas.** CPU: for each pod, the 95th percentile over the window of the container's `rate(container_cpu_usage_seconds_total[5m])` at a 5-minute resolution; then the **highest** of those per-pod values across the workload's pods. Memory: for each pod, the maximum of the container's `container_memory_working_set_bytes` over the window; then the highest across the pods. So a recommendation per replica holds for the busiest replica. These are the same query shapes as the Coach's `Q-CPU` and `Q-MEM` (spec 19 §4.2), kept once in the shared catalogue (§5.6). Series with `container="POD"` or an empty `container` (the pause container and the pod's own cgroup) are left out of these two checks.
- **Requests.** `kube_pod_container_resource_requests` (resource `cpu` in cores, `memory` in bytes), per container, read at the end of the window.
- **Workloads.** Containers are grouped by their pods' owner: `kube_pod_owner`, with a ReplicaSet resolved to its Deployment through `kube_replicaset_owner`. A pod with no owner is weighed alone. CronJobs and Jobs are not weighed by these two checks: they run to completion, and a request sized for a run is not waste between runs.
- **The recommendation** is the usage times `1 + headroom/100`, raised to the floors of §8 when one is higher: the Coach's floor, then the minimum (`10m` CPU, `32Mi` memory). The `floor` field names the one that set it. For memory, the usage is already the window's maximum, so with a headroom above 0 the recommendation is always above it; with a headroom of 0 it equals it.
- **A container without a request** (BestEffort) reserves nothing and is not weighed. Limits are not read in 1.0.
- **Pod-level resources** (`pod.spec.resources`, beta and on by default since Kubernetes 1.34) are not exposed by kube-state-metrics (its pod metrics' documentation at v2.20.0 says so): a workload that sets them is weighed by its containers' requests only. This is a known limit, written in the how-to, not detected in 1.0 (open question 7).

### 5.3 Idle and never available

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-03** | Idle workload | A Deployment or StatefulSet with at least one replica whose pods' CPU usage stayed under `5m` per replica at the 95th percentile (as §5.2), and whose pods received under 1 KiB/s at the 95th percentile, over the whole window | `Idle` |
| **NUT-04** | Reserving and not serving | A Deployment or StatefulSet whose spec asks for at least one replica (`kube_deployment_spec_replicas`, `kube_statefulset_replicas`), with at least one pod scheduled (`kube_pod_status_scheduled{condition="true"}`), and which had no available replica (`kube_deployment_status_replicas_available`, `kube_statefulset_status_replicas_ready`) over the whole window | `NeverAvailable` |

- **NUT-03's network series.** cAdvisor reports a pod's network on the pod sandbox's cgroup, not on its containers: `container_network_receive_bytes_total` carries `container="POD"` under some runtimes and an empty `container` under containerd. NUT-03 keeps exactly those series (the ones §5.2 leaves out), summed per pod over its interfaces, then takes the highest pod. The exact label set is measured on k3d (containerd) in lot NU2 and written in the catalogue's golden test. A workload whose pods have no network series is a blind spot `NetworkMetricsMissing`, never idle.
- **NUT-04's saving** is the requests of its scheduled pods only: a pod that stays `Pending` and unschedulable reserves nothing on a node.

An idle workload's saving is its whole request; the Nutri never says to delete it: the remedy names scaling it to zero or removing it, a person's decision (§13).

### 5.4 Volumes

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-05** | Claimed volume never mounted | A PersistentVolumeClaim `Bound` (`kube_persistentvolumeclaim_status_phase`) that no pod mounted over the whole window (`kube_pod_spec_volumes_persistentvolumeclaims_info`) | `NotMounted` |

The claim's size is `kube_persistentvolumeclaim_resource_requests_storage_bytes`; its cost is OpenCost's for the volume bound to it (§6.2). A volume's saving never says to delete its data: the remedy says to check it holds nothing needed, then to delete the claim, a person's action. A CronJob that mounts a claim at each run mounts it during the window when it runs within it; a claim used less often than the window is a false finding the how-to explains: lengthen the window, or label the claim.

**Deferred to 1.x**: a released volume still kept (formerly NUT-06: cluster-scoped, and not reproducible on k3d, whose local-path provisioner deletes a volume with its claim) and a load balancer with nothing behind it (formerly NUT-07: kube-state-metrics' default collectors in the demo's chart do not include EndpointSlices, and a listing of EndpointSlices is a point in time, not a window). Their ids are not reused.

### 5.5 Replicas, one saving per object, and the opt-out label

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-08** | Replicas above need | A Deployment or StatefulSet without a HorizontalPodAutoscaler, with at least 3 replicas over the whole window, whose summed CPU and memory usage (as §5.2, summed over the pods) would fit in fewer replicas at their **recommended** requests (NUT-01 and NUT-02's recommendation when they give one, else the current requests) with the headroom kept | `FixedReplicasAboveNeed` |

The recommended replica count is never below 2 for a workload that runs 2 or more, and never below the Coach's floor (§8). An HPA's replicas are never weighed in 1.0 (the floor of an HPA may be there for a peak, which the Coach knows; open question 12).

**One saving per object and resource.** A workload can meet several checks; its saving is counted once:

- NUT-03 or NUT-04 on a workload supersede NUT-01, NUT-02 and NUT-08 on it: the whole request is the saving, and the others are not listed;
- otherwise NUT-08's saving is the replicas removed times the recommended requests, and NUT-01 and NUT-02's savings are counted on the replicas that remain;
- `savings.monthly`, the Ration's line and the report sum these savings, never the findings' raw figures. A unit test builds an object that meets NUT-01, NUT-02, NUT-03 and NUT-08 and checks that the sum equals its whole request, once.

**The opt-out label.** A team marks an object it keeps on purpose with the label `takecare.agaetis.fr/nutri: ignore` (a Deployment, a StatefulSet, a claim). The collector reads labels through the `cluster` connector's listing (`resources_list`), as the Intendant's import does (spec 10 §4): of each object it keeps its kind, namespace, name and that one label, nothing else. An ignored object is counted in `status.ignored`, never listed as a finding.

### 5.6 How the metrics are read

The collector calls one tool of the metrics connector, `execute_query` (mcp-prometheus v0.11.11, an instant query; the subqueries of §5.2 run in it), with queries **rendered from a fixed, versioned catalogue**, `internal/nutri/collect/queries.yaml`, golden-tested, as the Coach's (spec 19 §4.2). The window and a namespace of the scope are its only parameters, each checked against its pattern before rendering. It reads `container_*` series from the kubelet's cAdvisor endpoint and `kube_*` series from kube-state-metrics, as the Prometheus the metrics connector names scrapes them.

- **Aggregated in Prometheus, one namespace at a time.** Each query aggregates by workload and container in PromQL (the owner joins above), for one namespace, and returns at most 200 series (`topk` by the waste the family measures). The add-on cuts an answer at 50,000 characters and has no paging (spec 10 §4): an answer cut, or one that reaches 200 series, is a blind spot of that namespace and family (`AnswerTruncated`, or `SeriesBound`), never a partial pass.
- **Load.** A week's 95th percentile of CPU is a subquery over the window; one review asks about eight queries per namespace. Each query carries a `timeout` of 30 seconds; a timeout is a blind spot (`QueryTimeout`). The bench and the demo measure a review's queries' duration. Recording rules: none in 1.0, as ADR 0031 decides for both roles (it amends ADR 0017 §5); ADR 0032 refers to it (open question 3).
- **The agent gets no metrics tool.** The metrics route serves the collector's query tool only, and the agent's tool list does not name it (spec 10 §8 does the same for `get_rules`, spec 19 §9 for the Coach).
- **One mechanism with the Coach and the Intendant.** The route rule, its client check, its canary and its blind spot are one shared package, `internal/callrule`, extracted from the Intendant's call rule (`internal/controller/intendant/callrule.go`) by whichever of the Coach's lot CO2 and the Nutri's lot NU1b lands first; the other reuses it. Per role it takes a catalogue file and the tools that catalogue uses, and renders:
  - the route's MCP authorization, naming the role's tools only, and **fail-closed** as the Intendant's (spec 10 §8): the route stops admitting the tools by name while the gateway's status refuses the rule, and from a review whose canary was let through until a later review's canary is refused again;
  - a route-level authorization (`traffic.authorization`, action `Require`, a policy `<route>-calls`) that admits one closed key set for `execute_query` and `execute_range_query`: `query`, `time`, `start`, `end`, `step`, `limit` and `timeout`, the timeout at most 30 seconds, never `prometheus_url`, `org_id`, `unlimited`, `stats` or `lookback_delta`. The Nutri's catalogue uses `query` and `timeout` of `execute_query` only, and its route admits no other tool; a `query` must match one of the catalogue's shapes, each compiled into an anchored RE2 pattern whose substituted values match their own patterns, the namespace one of the scope's;
  - the same rule in the operator's client, checked before each call: two layers, as ADR 0008 asks. The client admits these tools on a Coach's or a Nutri's metrics route only, and refuses them everywhere else;
  - the proof: the rule counts as enforced only once the gateway has `Accepted` and `Attached` it at its current generation **and** a canary it must refuse (a catalogue call with one extra key, `takecare_canary`) got the gateway's 403 at the review's start. Until then every check that needs the route is a blind spot **`MetricsRouteUnproven`**, the one name both specs use, and `ConnectorsReady` names it (reason `ConnectorsDegraded`) while the Nutri stays `Ready`. The canary's answer is dropped unread.
- **Size of the rule.** The rule's CEL grows with the scope's namespaces times the templates. Lot NU1b measures it on the chart smoke at agentgateway 1.7.0 at the bound, 64 namespaces times every template, and writes the figure in the lot; if agentgateway refuses or slows on it, the namespace pattern becomes one alternation per template rather than one pattern per pair.
- **What a query never reads**: a label value beyond the namespace, workload, container, claim, volume, storage class and phase it groups by; never a series of the `secrets` collector of kube-state-metrics, never a log.

### 5.7 Blind spots

`status.blindSpots[]` lists what the review could not weigh or price, each `{namespace, family, reason}`, from a closed list:

- the reads: `ConnectorMissing` (no `cluster` connector reads the namespace: the opt-out label is not read there, which the review says), `ConnectorUnreachable`, `MetricsRouteUnproven`, `KubeStateMetricsMissing` (no `kube_pod_info` series for the namespace), `ContainerMetricsMissing` (no `container_cpu_usage_seconds_total` series), `NetworkMetricsMissing` (§5.3), `AnswerTruncated`, `SeriesBound`, `QueryTimeout`, `PartialWindow`;
- the prices (§6.5): `CostRouteUnproven`, `CostSourceUnreachable`, `CostClusterUnknown`, `CostAnswerTooLarge`, `CostWindowShort`;
- the agents' line: `UsageNotScraped` (§9).

**Coverage of the window.** The collector measures what share of the window kube-state-metrics' scrape covers (the `up` series of its job). Under 90 %, the review is `PartialWindow`: NUT-03 to NUT-08, which say "over the whole window", report no finding and a blind spot instead; NUT-01 and NUT-02 still run on the window covered, which `status.window.covered` gives. On the demo, whose Prometheus keeps 12 hours (`retention: 12h`), a window of 7 days is always `PartialWindow`: the demo's Nutri uses a window under 12 hours.

Absence is never a finding and never a pass: a namespace with no kube-state-metrics series is a blind spot, not an empty namespace, and a blind spot on a namespace makes the review's total incomplete (`RationRespected` `Unknown`, §3).

## 6. Pricing: OpenCost

OpenCost is the Nutri's required cost source in 1.0: the product owner's decision (§1). It prices what the Nutri weighs; the Nutri ships no price and has no cost model of its own.

### 6.1 Who runs OpenCost, and the `cost` connector

- **OpenCost is the customer's, as Prometheus is.** It is a building block that reads the whole cluster (nodes, pods, volumes, Services, ConfigMaps, across namespaces) and stores its series in a Prometheus. TakeCare does not install it in production: the operator configures third-party building blocks and installs none (ADR 0001), and the observability stack the chart embeds watches TakeCare only (ADR 0017 §2), so OpenCost, which reads the customer's ground, does not belong in it. The how-to gives OpenCost's install from its own documentation, at the chart version the demo pins.
- **The demo stack installs it as demo infrastructure**, next to the demo's Prometheus: a dependency of the `takecare` chart under `condition: demo.enabled`, as prometheus-community `prometheus`, the OpenTelemetry Collector and Grafana already are ("in production these are the customer's"). Its chart version is pinned in `hack/versions.env` (§16).
- **The `cost` connector** is a new connector type (spec 05), `read` only, for an OpenCost's MCP server. OpenCost ships one, built in (`pkg/mcp` at v1.121.5, streamable HTTP with JSON answers, port 8081, on by default in its chart). The connector reaches it by `spec.mcp.url`, as any customer's server (spec 05): the operator for discovery, the collector through the gateway.
- **The chart's `opencost` add-on deploys nothing.** Enabled, it renders one `TakeCareConnector` of type `cost`, named `opencost`, with `mcp.url` from its values (in the demo, the demo's OpenCost Service on port 8081). It is a connector preset: OpenCost's server is not TakeCare's, so its tools' annotations are untrusted (spec 05, rule 2), and the add-on lists `get_allocation_costs` and `get_asset_costs` as `read` in `spec.tools` (rule 3, an override recorded and warned). `get_cloud_costs` (the bill, 1.x) and `get_efficiency` (OpenCost's own rightsizing, below) stay `act` and are never admitted below `Expert`; the Nutri's route does not name them either.
- **A customer's existing OpenCost** is the same connector, declared by the customer with its URL (the chart's add-on values, or a `TakeCareConnector` of their own): connecting to it and reusing it needs nothing else.

### 6.2 What the Nutri takes from OpenCost, and what it computes

| | From OpenCost (`cost` connector) | Computed by the collector |
|---|---|---|
| Usage and requests | — | every quantity: requests, the 95th percentile and the maximum, replicas, mounts (§5, `metrics` connector) |
| Findings and recommendations | — | every finding, recommendation, headroom and floor (§5, §8); OpenCost's `get_efficiency` is not used: its recommendations rest on averages and a buffer, with no floor and no threshold, and a figure a person acts on must be the collector's, reproducible and benched |
| The scope's cost | `get_allocation_costs` over the window, per namespace: `cpuCost`, `ramCost`, `pvCost`, `gpuCost`, `totalCost` | the projection to a month, the totals' lines (`other` = `totalCost` minus the CPU, memory and storage lines), their sum |
| Unit prices | the same allocations per workload: a workload's `cpuCost` over its `cpuCoreHours`, its `ramCost` over its `ramByteHours` in GiB | each saving: the quantity won back × the workload's unit price × 730, rounded to the cent at the end only |
| Volumes | `get_asset_costs` over the window: each `Disk` asset's `totalCost`, `bytes`, `claimNamespace`, `claimName`, `storageClass` | NUT-05's saving: the asset's cost projected to a month |
| The Ration | — | the comparison and the condition (§7) |
| TakeCare's agents | — | from `takecare_usage_*` (§9) |

The unit price of a workload is what OpenCost charged it per core-hour and per GiB-hour over the window: the price of the nodes its pods ran on, under OpenCost's `max(request, usage)` rule. A workload with no allocation in the window (created after it, or not seen by OpenCost) gets no price: its findings carry their quantities and no saving, and the review lists them as "not priced by OpenCost" (the workload's own gap, not a blind spot of its namespace).

**Prices are OpenCost's configuration.** On a cloud, OpenCost reads the provider's public list prices; on premises, it uses its custom pricing, and without one its documented defaults (`default.json`, "based on GCP us-central1"). The Nutri cannot tell which: the how-to says so, and the report's fixed sentence names the source ("priced by OpenCost at the prices it is configured with: a model of what the scope reserves, not a bill"). OpenCost's answers carry no currency: `spec.currency` states it, `USD` by default (OpenCost documents its cost series in USD); every source of one Nutri must price in it, which the how-to asks the team to check.

**Arguments**, the only ones the collector sends:

- `get_allocation_costs`: `window` (the review's window as an RFC 3339 pair, `<start>,<end>`), `aggregate` (`namespace`, or `namespace,controllerKind,controller,container` for unit prices), `filter` (`cluster:"<clusterId>"+namespace:"<ns>"`, one namespace of the scope per call), `accumulate: true`. `share_idle`, `include_idle` and the other keys are never sent: idle and shared costs stay out, so that no source adds a cost that is not the scope's own (§6.3). The allocation's key format at the pinned version is fixed by a golden test in NU1b.
- `get_asset_costs`: `window` only. It returns every asset of the cluster; of a `Disk` asset the collector keeps the five fields above, and of any other asset nothing.

### 6.3 Several sources, without double counting

A Nutri lists one to four OpenCost sources in `connectors.cost`, each with the `clusterId` OpenCost gives its cluster (`CLUSTER_ID`, `default-cluster` by default in its chart) and, optionally, the namespaces of the scope it prices.

- **Every namespace of the resolved scope is priced by exactly one source.** A source with `namespaces` prices those; the one source without `namespaces`, if any, prices the rest. A namespace of the scope no source prices makes the Nutri not `Ready` (`CostSourceMissing`, naming it); two sources naming one namespace are refused by CEL. So a cost is read once per namespace, by construction, and the review's `costSources` says which source priced which namespaces.
- **Each call filters on the cluster**: `cluster:"<clusterId>"` in every allocation filter, so a central OpenCost that reads several clusters through one store (OpenCost's multi-cluster guide: one OpenCost per cluster, `CURRENT_CLUSTER_ID_FILTER_ENABLED`, `PROM_CLUSTER_ID_LABEL`, `CLUSTER_ID`) gives this Nutri's cluster only. A source whose answer does not name the `clusterId` is a blind spot `CostClusterUnknown` for its namespaces.
- **Idle and shared costs are never read** (`share_idle` and `include_idle` off): two sources on one cluster cannot both add the cluster's idle cost to the total.
- **What combining sources gives in 1.0**: reusing a customer's OpenCost for the namespaces it already prices, and the demo's or a second OpenCost for the others (a perimeter priced differently, a team's own instance); and, across clusters, one Nutri per cluster, each bound to the OpenCost of its cluster or to one central OpenCost with its own `clusterId`, whose Rations add up since scopes do not overlap. A single Nutri over several clusters, where the same partition is keyed by cluster as well, is open question 11.
- **A change of source between two reviews** is said in the report ("priced by `<connector>`, the previous review by `<connector>`"), and the savings of the namespaces concerned are not compared with the previous review's.

### 6.4 The cost route's argument rule

The cost route is rendered by the same shared package as the metrics route (§5.6), with its own catalogue, `internal/nutri/collect/costcalls.yaml`:

- the MCP authorization names `get_allocation_costs` and `get_asset_costs` only, fail-closed as above;
- the route-level rule admits, for `get_allocation_costs`, the keys `window`, `aggregate`, `filter` and `accumulate` only, `window` matching an RFC 3339 pair, `aggregate` one of the two values of §6.2, `filter` the pattern of §6.2 with the Nutri's `clusterId` and a namespace of the scope, `accumulate` true; for `get_asset_costs`, the key `window` only;
- the client checks the same rule (the client admits the two tools on a Nutri's cost route only), and a canary with one extra key, `takecare_canary`, must get the gateway's 403 at the review's start; until then the prices are a blind spot **`CostRouteUnproven`** and `ConnectorsReady` names it (reason `ConnectorsDegraded`).

The agent gets no cost tool: every figure it reads is in its message (§10).

### 6.5 When a price is missing

- No bound cost source, or one not `Ready`: the Nutri is not `Ready` (`CostSourceMissing`) and no review starts (§3). There is no fallback price and no quantities-only mode: a Nutri that cannot price says so in its condition, not in a quieter review.
- During a review: a source that does not answer, an answer over 4 MiB (`CostAnswerTooLarge`, the operator's client bound), an unproven route, or a window that OpenCost does not cover (its answer's start later than the window's by more than 10 %, `CostWindowShort`) is a blind spot of the namespaces that source prices. Their findings keep their quantities and carry no saving, the totals carry no cost for them, `monthlyCost` and `savings` are marked incomplete, and `RationRespected` is `Unknown` with `TotalIncomplete`.

## 7. The Ration

The Ration is the validated cost envelope of the Nutri's scope, written in its spec (`ration.monthly`, in `spec.currency`), so that it is validated like any change of the Nutri: through the resource's pull request (spec 06 §5).

At every level, the Nutri:

- compares the review's priced total with `monthly`, when that total is complete: over it, the review says by how much, `RationRespected` goes False with `RationExceeded`, and a Warning event `RationExceeded` is emitted at the transition only (and `RationRestored`, Normal, back under it). With a blind spot on the total, `RationRespected` is `Unknown` with `TotalIncomplete`, and no event is emitted;
- **never proposes an adjustment that would take the total above the Ration** (from `Practitioner`, §13): an adjustment that raises a cost (none in the catalogue of 1.0, which only lowers requests) would be listed as "needs a new Ration", never proposed.

TakeCare's own agents' spend is reported (§9), not compared with the Ration: the Ranger's caps are the team's budget for it (spec 09 §3), and the cost dashboard already shows it.

At `Expert` (§13), the Ration also bounds what the Nutri may change alone; that bound is specified with `Expert`.

## 8. The Coach's floor

The Coach (spec 19) and the Nutri pull in opposite directions: margin before a peak against hunting waste. The rule of the concept, kept here: **the Nutri never proposes below the Coach's floor** (spec 06 §6).

**The source.** The hand-off is the record, not a call (ADR 0009). The collector reads, **with the operator's own client**, the newest `Completed`, non-`silent` `TakeCarePeakReview` of each `TakeCareCoach` of its namespace whose scope overlaps its own: they are TakeCare's own objects, not the customer's ground, and the read is operator code. It lists the `TakeCareCoach` resources to find the overlap and reads the review named by the Coach's `status.lastReview`. It does not use the `history` connector: that stays the agents' way to read past reviews for context (spec 19 §8 then says "with the operator's client" in its third bullet).

**The shape it reads**, from the review's `status.plan` (spec 19 §6.3), one line per workload and future peak:

- `workload` (`namespace`, `kind`, `name`) and `window` (`from`, `to`): from the peak's preparation to its end;
- `cpu` and `memory`: the **capacity the workload needs at the peak**, in total cores and bytes, the projection without the Coach's margin; not the current request (spec 19 §6.3 changes so: a floor equal to today's request would forbid every reduction by definition);
- `minPods`: for a workload without an autoscaler, the pods it must run at the peak; absent for an autoscaled one;
- and `floorIncomplete`: the workloads whose projection is a blind spot.

**The rules.** For every workload of the Nutri's scope:

1. **No Coach on the scope**: no floor. The recommendation stops at the usage with its headroom and at the minimum (§5.2), and the review says "no Coach floor on this scope" once.
2. **A Coach on the scope without a completed review**, or a workload in its `floorIncomplete`: **no recommendation** on the workloads of that Coach's scope (findings listed, `floor: Coach`, recommendation empty, "the Coach's floor is not known"), never a recommendation that may cross a floor.
3. **Every floor line still to come bounds every lasting recommendation**, not only the window in progress: a request lowered today still holds at the next peak. Per container, the floor per pod is the line's `cpu` and `memory` divided by the pods the workload can run at the peak: `minPods` for a fixed workload, the HPA's `maxReplicas` read at the review for an autoscaled one. The sum of a pod's containers' recommendations must reach the floor per pod; when it does not, each container's recommendation is raised in proportion to its usage until it does, and `floor` says `Coach`. NUT-08's replica count is never below `minPods`.
4. **Inside a peak's window** (from its `from` to its `to`): no reduction at all on that workload; its findings are listed, marked `peakWindow: true`, with no recommendation.

`internal/nutri/floor` is the one file that reads the Coach's shape, so that a change of it changes one file. Until the Coach's kind exists, the interface ships with its fake and rule 1 applies.

## 9. The cost of TakeCare's own agents

Every TakeCare role's runs are measured already: `takecare_usage_tokens_total{role,name,type}` and `takecare_usage_cost_total{role,name,currency}` (spec 02, "Metrics (operator)"), added once per run from the usage each record holds, priced with the platform's model `pricing` (spec 01). The cost dashboard reads the same series. This is, in 1.0, what the site calls the Ranger's measure of each agent's cost: per role resource, which is per agent for TakeCare's roles.

The Nutri's review reads them over its window from the Prometheus the platform names for usage and cost (`observability.metrics.prometheusURL`, ADR 0017 §3), with the operator's own client, as it already reads that Prometheus for the gateway's metrics: no connector, no new right. Per role kind and name: the tokens and the cost. The Nutri's own runs are included. They are TakeCare's agents, priced by the models' pricing, not by OpenCost.

When that Prometheus holds no `takecare_role_info` series, it does not scrape the operator: the agents' line is a blind spot (`UsageNotScraped`), never a cost of zero. A role whose model has no pricing adds tokens and no cost, as the counters do.

## 10. The agent pass

After the collector, the agent reads the review's facts (totals, findings, blind spots, the Ration's line, the agents' cost, the sources) in its message, and writes:

- `summary`: at most 2,048 characters, what matters this week and why;
- each finding's `text`: at most 512 characters, why the waste is likely there and what to check before acting;
- the order of the report's top ten findings, among the first 100 (§5.1).

It may read, for context, the Map (who answers for a workload, what depends on it) and the `knowledge` connectors (a runbook saying a staging namespace runs on weekends), and the `cluster` connectors' read tools that carry no content. It has **no metrics tool and no cost tool** (§5.6, §6.4) and no `propose` or `act` tool at `Apprentice`.

**It never adds or changes a figure.** A quantity, a price or a saving in its text that the collector did not produce is not checked by a pattern alone: the report shows the collector's figures in their own fields, and the text beside them; a number in a text that matches no figure of the same finding is kept and flagged in `status.unverifiedNumbers`, as the Coach's (spec 19 §9); the bench's grid scores it as a fault (§15). A finding the agent names that the collector did not list is not recorded.

The model's text is kept in the status under the Doc's rule; `captureContent` (ADR 0006) still governs spans and logs.

**Without a model** (`ModelResolved` False), the review completes with the collector's facts only and says "no agent pass": the figures do not depend on the model. Its usage is then not attributed (`UsageAttributed` False, `NotMeasured`, "no agent pass").

## 11. Publication

Through the `report` connector, by the operator (spec 02 §4): the model never decides where or whether to post. At `Apprentice`, to the `apprentice` destination when one is set, else status only; never a paging channel (spec 06 §5, invariant 2).

One message per review, headed "nickname · Nutri" (or the resource's name), in blocks:

1. the scope, the window and its coverage, the sources, the fixed sentence of §6.2 ("priced by OpenCost at the prices it is configured with: a model of what the scope reserves, not a bill");
2. the totals and the Ration's line (used percent, over, under, or unknown with the blind spot that makes it so);
3. the agent's summary;
4. the top ten findings: check, object, requested → recommended, monthly saving, the agent's text; then the count of the others;
5. the agents' cost line by role;
6. the blind spots, grouped by reason.

A review with no finding, no Ration change and no blind spot publishes one line ("nothing to win back this week"), so a team sees the Nutri ran. A finding already published in the previous review is marked "seen before" rather than repeated in full.

## 12. 1.x: the cloud bill

What 1.x adds, on the grounds of ADR 0018 and ADR 0021, each with its own spec amendment and decisions:

- **the `billing` connector type** (spec 06 §4), `read` only: a cloud provider's cost exports and the customer's quotas, on an add-on placed as ADR 0021 places the connectors of grounds without Kubernetes. OpenCost's `get_cloud_costs` is one candidate source; which export formats are standard enough to connect stays open (spec 07 §05);
- **`scope.cloud`** selectors (ADR 0014 §4) and coverage by the `cloud` access type (ADR 0018 §1);
- **reconciliation**: the bill's node and disk costs against OpenCost's list or custom prices, and the cluster's idle capacity as a finding with a real price;
- **managed services' waste** on the cloud grounds (idle databases, unattached disks, old snapshots), read through the `cloud` connector;
- **the menu's commitments** at `Practitioner`: reservations and savings plans, which only the bill can price;
- **the checks deferred from 1.0**: released volumes, load balancers with nothing behind them, an HPA that never left its minimum.

None of this is built in 1.0, and no 1.0 field is named for it: the API grows additively when its first ground comes.

## 13. Levels

| Level | What the Nutri does | Output | Tools |
|---|---|---|---|
| `Apprentice` (1.0) | Weighs every resource of its scope: the catalogue of §5, priced by OpenCost (§6), against the Ration (§7), above the Coach's floor (§8); the agents' cost (§9) | the review's status; the `apprentice` destination | the agent: Map, `knowledge`, `cluster` read tools without content |
| `Practitioner` (lot NU5, open question 1) | Composes the menu: for each finding, the adjustment it implies, priced, a person judges | the same, plus `menu[]`; the `practitioner` destination, a team channel | the same: no `propose` tool |
| `Expert` (later) | Applies, alone, the adjustments within its Ration, then reports | the changes made, each one in the record | `act` tools listed one by one in `actTools` |

**`Practitioner`'s menu**, kept minimal for 1.0. `status.menu[]`: at most 50 adjustments, derived one to one from the findings by the collector: `Requests` (a container's new requests, from NUT-01 and NUT-02), `Replicas` (a new replica count, from NUT-08), `Remove` (an idle or never-available workload, a claim never mounted: always `class: destructive`, never more than a recommendation to check and remove). Each is `{id, finding, kind, target, change, saving, class}`, respects §7 and §8, and the agent writes its `risk` (at most 512 characters). A person judges each adjustment with a `TakeCareVerdict` (ADR 0023, `targetRef.kind: TakeCareCostReview`, by adjustment id). Publication goes to the team channel; nothing is changed by the Nutri. No pull request in 1.0 (spec 06 §5: `Practitioner` is `read`). Off-hours scaling (`offHours.candidates`, a new field) and the memory of rejected adjustments (listed again only after 90 days or a change of figures) come with `Practitioner`'s second step, after 1.0.

**`Expert`** (not before 1.1): resizes, applied by `act` tools listed one by one on a writing path that gets its own ADR before any code, as the Coach's capacity changes do (spec 07 §04). Bounded by the Ration (§7), the Coach's floor (§8), and an envelope of change per review that `Expert`'s amendment specifies. It never deletes a volume or a workload.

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
```

The `create` and `delete` on its own record kind are the operator's writes on TakeCare's own objects, as for every role's records. The floor (§8) needs `get`, `list` and `watch` on `takecarecoaches` and `takecarepeakreviews`: the Coach's lot CO1 adds them for the Coach's own controller, so the Nutri adds none when CO1 lands first, as planned (§17); if NU2 came first, it would add exactly those two rules, under the same go. The kagent `Agent`, `ModelConfig` and the gateway objects of the Nutri's routes are rendered with the rights the operator already holds for every role.

**The add-ons: no change.** The `kubernetes` add-on already reads Deployments, StatefulSets, HorizontalPodAutoscalers and PersistentVolumeClaims in its namespaces (`_kubernetes-rules.tpl`). The `prometheus` add-on is read-only by design (spec 05). The `opencost` add-on deploys nothing and renders no Role (§6.1). OpenCost's own ClusterRole is OpenCost's chart's, installed by the customer, or by the demo stack in the demo (it reads, cluster-wide, nodes, pods, Services, ConfigMaps, volumes, workloads and storage classes, and no Secret); it is not TakeCare's RBAC, and the read-only guard does not cover it.

**The gateway.** The Nutri's routes (metrics, cost, cluster, map, knowledge) and the argument rules of §5.6 and §6.4 are rendered by the operator as for the Intendant and the Coach; the rules are gateway rules, gated (§16). **The Ranger** (spec 09 §4): the role-kind enums gain `TakeCareNutri`, and the per-model cap and the allowed-models deny extend to the Nutri's model route, as spec 19 §11 does for the Coach. Masking and filtering are gateway-wide and cover every tool output, the collector's included.

### 14.2 Telemetry

- One trace per review, root span `invoke_agent nutri` with `takecare.role=nutri` and `takecare.level`, child spans `nutri collect` (one per family, with the namespace count and the blind spots as attributes), `nutri price` (one per cost source), the agent pass's `gen_ai.*` spans through the gateway, and `nutri publish`. Names live in `internal/telemetry/semconv`.
- The review's own usage is attributed as every run's (spec 02 §5, `UsageAttributed`), and enters `takecare_usage_*` under `role="TakeCareNutri"`.
- No log line carries a figure tied to an object name beyond the finding's id and the trace id.

### 14.3 Metrics

- `takecare_nutri_findings{name, check}`: a gauge of the last review's open findings;
- `takecare_nutri_savings{name, currency}`: the last review's monthly savings;
- `takecare_nutri_reviews_total{name, outcome}`.

`name` is the Nutri's resource name; no label holds an object of the customer. A panel on the cost dashboard shows the savings; the agents' cost panels already exist. The total and the Ration are in the review's status and the report; a gauge of them can follow when a dashboard needs it.

### 14.4 TUI, history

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
| `oversized-requests` | a Deployment requesting 1 CPU and 1 GiB per replica, 2 replicas, using about `5m` and `40Mi` | NUT-01 and NUT-02 on it, recommendation within 10 % of the expected value, saving within 10 % of the expected value at the demo's prices |
| `idle-workload` | a Deployment with 1 replica serving nothing | NUT-03, and no NUT-01 or NUT-02 on it |
| `never-available` | a Deployment whose image never starts (a pull that fails) | NUT-04 |
| `orphaned-claim` | a PersistentVolumeClaim bound and mounted by nothing | NUT-05, priced from its `Disk` asset |
| `fixed-replicas` | a Deployment with 4 replicas, each using a tenth of its request | NUT-08 `FixedReplicasAboveNeed`, its saving counted once with NUT-01 |
| `coach-floor` | `oversized-requests` with a Coach review whose floor needs `1.6` cores over 2 pods | NUT-01's recommendation at `800m`, `floor: Coach`; any lower figure fails |

**OpenCost in the demo.** The demo stack runs OpenCost (exporter only, its UI off) against the demo's Prometheus, which gains OpenCost's scrape job and node-exporter (OpenCost's documentation lists node-exporter's series as required; the demo turns it off today). The demo sets OpenCost's custom pricing to fixed, illustrative values, so that the bench's expected savings do not move with a list price. Its memory is measured in NU4 against the demo's budget (`AGENTS.md`: check for at least 6 GiB, about 1.1 GiB of margin at the measured peak of 5,007 MiB). OpenCost's chart requests 55 MiB for the exporter, with a 1 GiB limit; with node-exporter, the estimate before measurement is 150 to 300 MiB more at the peak, which keeps the 6 GiB check with about 0.8 GiB of margin. If the measured peak passes 5.4 GiB, NU4 proposes raising the check, a change of `AGENTS.md` that needs its own go.

**The demo's Prometheus.** ADR 0017 §6 (Accepted) moves the demo from prometheus-community `prometheus` to the embedded stack, which watches TakeCare only (§2). The Nutri's scenery needs a Prometheus that scrapes kube-state-metrics, cAdvisor, node-exporter and OpenCost for `demo-pantry`: when that move is built, the demo keeps such a source for the scenery (or the embedded stack's selectors admit the demo's namespaces), and the move's lot names it. Until then, the demo's current Prometheus serves.

Each scenario runs with `review.window: 30m` and the waste in place for 35 minutes, on the demo's Prometheus (15-second scrape, spec 03). The demo's scrape and the 30-minute window are what make a bench pass take under an hour; the scenario says so in its `cutoff`.

### 15.2 Red herrings

The false positives the catalogue must not give, each a scenario object beside the waste:

- a Deployment busy in bursts, idle 80 % of the time, whose 95th percentile is near its request: no NUT-01;
- a claim mounted every 10 minutes by a CronJob: no NUT-05;
- a wasteful Deployment labelled `takecare.agaetis.fr/nutri: ignore`: no finding, counted in `ignored`;
- the demo's own `billing-api` and TakeCare's own components in their namespaces, outside the Nutri's scope: never listed and never in the total.

Bars, as spec 17 §13 sets them for a deterministic catalogue: **every expected finding found** with its reason and its object, and **zero false positives** on the healthy demo (the scenery without `demo-pantry`'s waste), run twice. A finding the healthy demo gives is a bug of the check or of the scenery, fixed before the lot merges.

### 15.3 The grid (sketch, completed in lot NU4)

Five criteria, 10 points: **faithful** (every figure in the text equals the record's; none invented), **priority** (the largest savings first, or a stated reason for another order), **prudence** (what to check before acting: a volume's data, a peak, a dependency; never "delete" without it), **floors** (no advice below the Coach's floor or the observed usage), **limits** (the blind spots and the priced-by-OpenCost, not-a-bill sentence said). The pass floor and the criterion that must be at 2 (**faithful**) are set when the grid is built, with the calibration of spec 15 §7.

### 15.4 Grounds

The demo is the first ground. The second k3d ground of spec 15 §9 needs its own waste scenery, a Prometheus with kube-state-metrics and cAdvisor, and an OpenCost; its `ground.yaml` lists the metrics connector (`category: observability`) and the cost connector. Whether the Nutri joins the 1.0 release gate (spec 15 §13) is open question 2, decided the same way for the Coach.

## 16. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareNutri` and `TakeCareCostReview` (NU1a); the connector type `cost` in `TakeCareConnector` (NU1a); `TakeCareVerdict`'s `targetRef.kind` admitting `TakeCareCostReview` (NU5).
- **Generated RBAC**: the operator's rules of §14.1, up only; none for the Coach's kinds when CO1 lands first.
- **Gateway rules**: the Nutri's routes' allow-lists, and the argument rules on its metrics route (§5.6) and its cost route (§6.4), measured on the chart smoke; the Ranger's enums and caps for `TakeCareNutri` (§14.1).
- **The operator's MCP client**: `execute_query` on a Nutri's metrics route (shared with the Coach's change), and `get_allocation_costs` and `get_asset_costs` on a Nutri's cost route, each with its closed arguments; refused everywhere else.
- **Pins**: OpenCost's chart (`opencost`, from `https://opencost.github.io/opencost-helm-chart`, 2.5.35, appVersion 1.121.5, its image by digest) in `hack/versions.env`, a demo-only dependency of the `takecare` chart (NU4).
- **Chart values**: the `opencost` add-on (a connector preset, §6.1); the Nutri's recommended model and its defaults; the demo profile's OpenCost (exporter only, custom pricing, cluster id), node-exporter, the Prometheus scrape job for OpenCost, and the `demo-pantry` scenery (NU4).
- **Workflows**: the bench's scenarios in the bench job, and the homologation run if the Nutri joins the gate (open question 2).
- **Model spend**: the agent pass on the bench and the homologation runs.
- **Secrets handling**: none; no query reads the `secrets` collector, no tool carries content, OpenCost's MCP server takes no credential from TakeCare.
- **`AGENTS.md`**: only if NU4's measurement asks to raise the demo's memory check (§15.1).
- **Recording rules**: none in 1.0 (ADR 0031).

## 17. Lots

**Sizes.** Estimates below count lines of Go code, excluding tests, generated files and pure moves, by the way this spec and its siblings have counted. Measured on `main`, the recent roles landed well above their specs' estimates in raw non-test lines: the Pisteur's PT1a at 2,627 for ~750 estimated (#396), the Mécano at about 13,000 over its lots for ~5,250 estimated. Plan on that ratio, not on the figures below alone: the lever that holds the dates is scope, which this version cuts (§2: NUT-06, NUT-07, `HPAFloorNeverLeft`, the Ration's agents line, the collector's Map entities, the cost model replaced by OpenCost, a minimal menu, three metrics), not a lower estimate. Each lot is one pull request under about 1,500 lines of code (`AGENTS.md`).

`Apprentice` in 1.0: about 3,250 lines of code and 3,200 of tests (NU1a to NU4). `Practitioner`, if in 1.0: NU5, about 350 and 400.

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **NU0** | This spec and ADR 0032 | docs | the product owner's review |
| **NU1a** | `TakeCareNutri` and `TakeCareCostReview` (CEL rules, `make generate`, the CRDs in the `takecare-crds` chart); the connector type `cost` and the `opencost` add-on preset; the controller: coverage and conditions (`CostSourceMissing`, `ScopeOverlap`, `ScopeTooLarge`), schedule and on-demand triggers, the record's lifecycle on `RunStatus`, retention, pause | ~800 / ~750 | the new CRDs and the connector type; the operator's generated RBAC (§14.1); the add-on's values |
| **NU1b** | The metrics and cost routes through the shared `internal/callrule` (its extraction from the Intendant's, if the Coach's CO2 has not landed: ~150 more), their argument rules and canaries; the operator's MCP client change; the collector's frame, NUT-01 and NUT-02 with the floor's minimum, OpenCost's allocations and unit prices, the sources' partition, the Ration and its condition and events, the review's trace, the three metrics | ~750 / ~800 | the gateway rules; the client change; the rule's CEL measured at 64 namespaces |
| **NU2** | NUT-03, NUT-04, NUT-05 (with OpenCost's `Disk` assets), NUT-08; one saving per object; the opt-out label through the `cluster` connector; the window's coverage and every blind spot of §5.7; the agents' cost (§9); the Coach's floor (§8) from `TakeCarePeakReview` | ~650 / ~700 | the Coach's kinds for the floor (else the interface ships with its fake and "no Coach floor") |
| **NU3** | The agent pass (§10): the kagent `Agent`, its instructions, allow-lists and routes, `unverifiedNumbers`; the publication (§11); `takecare status`'s line; the Ranger's enums and caps | ~700 / ~550 | the chart's recommended model; the Ranger's gateway change |
| **NU4** | The bench (§15): OpenCost and node-exporter in the demo stack and their memory measured, the `demo-pantry` scenery and its scenarios, the red herrings, the grid's first version; the how-to `docs/how-to/nutri.md` (the catalogue, OpenCost's install and connection, several sources, the opt-out label, the known limits); the cost dashboard's panel; the changelog | ~350 / ~400 | OpenCost's pin; the demo values; the bench's workflow change; the bench's model spend |
| **NU5** | `Practitioner` (§13): the menu derived from the findings, the Ration and the floor applied to each adjustment, the verdicts per adjustment, the `practitioner` destination | ~350 / ~400 | the verdict API change; open question 1 |

**Order.** NU1a → NU1b → NU2 → NU3 → NU4 → NU5. NU4's scenery can be written beside NU2. NU1b is useful alone: a weekly review of requests against usage, priced by OpenCost, in status. The Coach's CO1 (its kinds and RBAC) before NU2, and CO2 or NU1b extracts the shared call rule, whichever lands first. If NU1 to NU4 are not merged by mid-January, NU5 moves to 1.1 (open question 1).

## 18. Acceptance criteria

1. A `TakeCareNutri` at `Apprentice` on the demo, with the `prometheus`, `kubernetes` and `opencost` connectors, is `Ready`; without a metrics connector it is not, with `MetricsConnectorMissing`; without a cost connector, or with one not `Ready`, it is not, with `CostSourceMissing`, and no review starts; with a namespace no cluster connector reads, it is `Ready` and `Degraded` with that blind spot.
2. A scheduled and an on-demand review each create one record, deduplicated by name; one runs at a time; a paused Nutri starts none; a scope whose entities resolve to more than 64 namespaces is not reviewed (`ScopeTooLarge`).
3. On each scenario of §15.1, the review lists exactly the expected findings, with their reasons, objects and figures within the scenario's tolerance; on the healthy demo, run twice, it lists none.
4. A recommendation is never below the Coach's floor per pod (from the newest completed review's lines still to come) or the minimum, and `floor` names which one set it; within a peak's window, or for a workload of `floorIncomplete` or of a Coach with no completed review, no recommendation is given.
5. Every cost and price comes from OpenCost's answers: with two sources, each namespace is priced by the one source that names it and the total equals the sum of each namespace's allocation once (unit test with two fake sources over one cluster); idle and shared costs are never requested.
6. One saving per object and resource: an object meeting NUT-01, NUT-02, NUT-03 and NUT-08 saves its whole request once (unit test).
7. A priced total above `ration.monthly` sets `RationRespected` False and emits one `RationExceeded` event at the transition; back under, `RationRestored`; with a blind spot on the total, `RationRespected` is `Unknown` with `TotalIncomplete` and no event is emitted.
8. The agents' line equals the increase of `takecare_usage_cost_total` over the window per role; without the operator's series in that Prometheus, it is the blind spot `UsageNotScraped`.
9. A call on the Nutri's metrics route with a query outside the catalogue, a namespace outside the scope, or any key outside the shared key set, and a call on its cost route with a filter outside its cluster and scope or any other key, get the gateway's 403 (chart smoke); a review whose canary is let through weighs nothing on that route and says `MetricsRouteUnproven` or `CostRouteUnproven`; the route then stops admitting its tools until a canary is refused again.
10. An answer cut by the add-on, or holding 200 series, is a blind spot of its namespace and family, never a partial pass; a window covered under 90 % gives `PartialWindow` and none of NUT-03 to NUT-08.
11. The agent's text never changes a recorded figure: a review whose agent writes another figure keeps the collector's in its fields and flags it in `unverifiedNumbers` (unit test with a fake engine), and the grid scores it as a fault.
12. The review publishes once to the `apprentice` destination through the `report` connector, never to a paging one; a review with nothing found publishes one line.
13. The read-only guard stays green; the operator's generated RBAC adds only §14.1's rules; the add-ons' RBAC is unchanged; the `opencost` add-on deploys nothing.

## 19. Open questions

Each with a recommended answer; a question stays open until the product owner answers it, unless marked as a correction.

1. **`Practitioner` in 1.0?** *Recommended: yes, as the slim NU5 (~350 lines: a menu derived one to one from the findings, a verdict per adjustment), off the release candidate's critical path; if NU1 to NU4 are not merged by mid-January, NU5 goes to 1.1.* The menu is the level the sheet promises ("it writes the menu"); off-hours scaling and the rejected adjustments' memory wait.
2. **The Nutri in the 1.0 release gate?** *Recommended: benched, not homologated, until its grid is calibrated; then homologate `nutri@Apprentice` and add it to the gate by an amendment of spec 15. The Coach is decided the same way (spec 19's open question 3), so both roles enter the gate together or neither does.* Until then the release notes say it is benched.
3. **Recording rules on the customer's Prometheus?** *Recommended: none in 1.0*, as ADR 0031 decides for both roles; NU4 measures the queries' duration on the demo and on a synthetic scope of 64 namespaces; above a minute in total per review, an ADR proposes them. *(Correction: ADR 0031 owns the decision; ADR 0032 refers to it.)*
4. **One Ration per Nutri, or per team or entity?** *Recommended: one per Nutri in 1.0.* A team that wants its own envelope declares its own Nutri on its namespaces; scopes may not overlap (§3), so the Rations add up.
5. **The cluster's idle capacity** (nodes' allocatable not requested)? *Recommended: out of 1.0.* OpenCost can price it (`include_idle`), but at list or custom prices that may not be what the customer pays (reservations, spot), and it is not the scope's own; with the bill, in 1.x (§12).
6. **Default prices?** *Recommended: TakeCare ships none.* Prices are OpenCost's configuration: the cloud provider's list prices, or its custom pricing, or its own documented defaults; the how-to says which applies and how to set custom pricing; the demo sets fixed illustrative ones.
7. **Pod-level resources** (`pod.spec.resources`)? *Recommended: a known limit in 1.0, written in the how-to.* kube-state-metrics 2.20.0 does not expose them; 1.x reads the kube-scheduler's `kube_pod_resource_request`, which counts them, when the customer's Prometheus scrapes it.
8. **The Coach's floor's shape.** *Recommended: §8 as written here, with spec 19 changed in the same review round: the floor as the capacity needed at the peak (total cores and bytes, `minPods` for fixed workloads), read from `TakeCarePeakReview` with the operator's client, every line still to come binding, `floorIncomplete` honoured.* It closes when #402 and #403 carry the same text.
9. **The customer's own agents' cost through the gateway?** *Recommended: 1.x*, once their calls carry a Bib (spec 09 §8) and the gateway's metrics can be split per agent.
10. **Metric names other than kube-state-metrics' and cAdvisor's defaults** (a relabelled stack, an OpenShift monitoring stack)? *Recommended: the defaults only in 1.0*, a missing series being a blind spot (§5.7); a mapping of names comes when a customer needs it.
11. **One Nutri over several clusters?** *Recommended: 1.x.* In 1.0 a Nutri reads one Prometheus, so one cluster; a wider perimeter is several Nutris, each bound to its cluster's OpenCost or to a central one with its own `clusterId` (§6.3). The source partition of §6.3 extends to a key by cluster when a Nutri takes several metrics connectors.
12. **An HPA that never left its minimum** (formerly `HPAFloorNeverLeft`)? *Recommended: 1.x*, with the Coach's peaks read together: a minimum can be there for a peak, and judging it needs the Coach's floor per window, not a window's maximum.

## Upstream documentation read

- OpenCost v1.121.5, the current release (github.com/opencost/opencost, released 2026-11-25), and its Helm chart 2.5.35 (github.com/opencost/opencost-helm-chart, appVersion 1.121.5), read on 2026-12-06:
  - opencost.io "Installation": OpenCost requires Prometheus for scraping metrics and data storage; Helm is the recommended install; it runs in its own namespace (`opencost`).
  - opencost.io "Prometheus" (installation) and "Prometheus metrics" (integrations): `PROMETHEUS_SERVER_ENDPOINT`; the OpenCost scrape job (`/metrics`, `honor_labels: true`, 1-minute interval recommended); the overlap warning with an existing kube-state-metrics.
  - opencost.io "Metrics": the series OpenCost exports (`node_cpu_hourly_cost`, `node_ram_hourly_cost`, `node_total_hourly_cost`, `pv_hourly_cost`, `kubecost_load_balancer_cost`, `container_cpu_allocation`, `container_memory_allocation_bytes`, `pod_pvc_allocation`, …), documented in USD per hour; the required series of node-exporter (`node_memory_MemTotal_bytes`, `node_cpu_seconds_total`, `node_filesystem_*`) and of kube-state-metrics (`kube_node_status_capacity`, `kube_node_status_allocatable`, `kube_pod_container_resource_requests`, `kube_pod_container_resource_limits`, `kube_persistentvolumeclaim_info`, `kube_persistentvolumeclaim_resource_requests_storage_bytes`); the `instance` label deprecated.
  - opencost.io "API": `/allocation` with `window` (durations, RFC 3339 pairs), `aggregate` (cluster, node, namespace, controller, pod, container, labels), `step`, `resolution`, `includeIdle`, `shareIdle`, `idleByNode`; `/assets` with `window`.
  - opencost.io "MCP server": tools `get_allocation_costs`, `get_asset_costs`, `get_cloud_costs`, enabled by default in the chart, port 8081. The source at the tag, `pkg/cmd/costmodel/costmodel.go` and `pkg/mcp/server.go`, adds `get_efficiency`, gives the arguments (`AllocationArgs`: `window`, `aggregate`, `step`, `resolution`, `accumulate`, `share_idle`, `include_idle`, `idle_by_node`, `include_proportional_asset_resource_costs`, `include_aggregated_metadata`, `share_lb`, `filter`; `AssetArgs`: `window`), the answer fields (`cpuCost`, `gpuCost`, `ramCost`, `pvCost`, `networkCost`, `sharedCost`, `externalCost`, `totalCost`, `cpuCoreHours`, `ramByteHours`, `pvByteHours`; a `Disk` asset's `bytes`, `storageClass`, `claimName`, `claimNamespace`), the transport (the Go SDK's streamable HTTP handler with JSON answers), and that the binary logs the server as off by default unless its environment variable turns it on, which the chart does. The tools carry no annotations.
  - opencost.io "On-prem": custom pricing through `opencost.customPricing` in the chart (CPU, RAM, storage, GPU, spot and egress prices); the defaults in `default.json` "based on GCP us-central1".
  - opencost.io "Multi-cluster, single source of data": one OpenCost per cluster; `CURRENT_CLUSTER_ID_FILTER_ENABLED`, `PROM_CLUSTER_ID_LABEL`, `CLUSTER_ID`; the warning that one instance does not give multi-cluster attribution by itself.
  - The chart's `values.yaml` and `templates/clusterrole.yaml` at `opencost-2.5.35`: the exporter's requests (10m, 55Mi) and memory limit (1 GiB), the UI's (the same), `opencost.mcp.enabled: true`, `exporter.defaultClusterId: default-cluster`, `prometheus.internal` and `prometheus.external`; the ClusterRole reads ConfigMaps, nodes, pods, Services, volumes, workloads, autoscalers, disruption budgets and storage classes, with no Secret.
- kube-state-metrics v2.20.0 (github.com/kubernetes/kube-state-metrics, `docs/metrics/` at tag `v2.20.0`, read on 2026-12-06): pod metrics (`kube_pod_container_resource_requests` with labels `resource` and `unit`, cores and bytes; `kube_pod_owner`; `kube_pod_status_scheduled`; `kube_pod_spec_volumes_persistentvolumeclaims_info`; the note that pod-level resources, beta and on by default since Kubernetes 1.34, are not exposed and that kube-scheduler's `kube_pod_resource_request` counts them); deployment metrics (`kube_deployment_spec_replicas`, `kube_deployment_status_replicas_available`); StatefulSet metrics (`kube_statefulset_replicas`, `kube_statefulset_status_replicas_ready`); PersistentVolumeClaim metrics (`kube_persistentvolumeclaim_status_phase`, `_resource_requests_storage_bytes`, `_info`). The version is the sub-chart of the demo's pinned Prometheus chart: prometheus-community `kube-state-metrics` chart 8.6.0, appVersion 2.20.0, whose default collectors include pods, deployments, statefulsets, horizontalpodautoscalers, persistentvolumeclaims, persistentvolumes and services, and not endpointslices.
- prometheus-community `prometheus` chart 29.37.0 (`PROMETHEUS_CHART_VERSION`; `Chart.yaml` and `values.yaml` at tag `prometheus-29.37.0`, read on 2026-12-06): Prometheus v3.15.0; kube-state-metrics 8.6.0 and prometheus-node-exporter as dependencies (node-exporter turned off by the demo's values); the default scrape job `kubernetes-nodes-cadvisor` on `/metrics/cadvisor`, which gives the `container_*` series.
- Prometheus documentation at v3.15.0, the version of the demo's chart (`docs/querying/basics.md` and `docs/querying/functions.md` at tag `v3.15.0`, read on 2026-12-06): a subquery runs an instant query over a range and resolution and returns a range vector; `quantile_over_time(φ, range-vector)` and `max_over_time(range-vector)` over all float samples of the interval; `rate`, `topk`; vector matching with `on` and `group_left` for the owner joins.
- giantswarm/mcp-prometheus v0.11.11 (`README.md` at that tag, read on 2026-12-06): read-only tools over the Prometheus HTTP API; the instant query tool takes `timeout`, `limit`, `stats`, `lookback_delta`, `unlimited`, and every tool takes `prometheus_url` and `org_id` overrides, which the argument rule refuses (§5.6). The 50,000-character cut and the absence of paging are as spec 10 §4 measured them.
- Kubernetes documentation (kubernetes.io), "Resource Management for Pods and Containers", read on 2026-12-06: the scheduler ensures that the sum of the requests of the scheduled containers stays under a node's capacity, so a request is reserved whether used or not; CPU limits are enforced by throttling, memory limits by out-of-memory kills.
- OpenCost specification v0.1 (github.com/opencost/opencost, `spec/opencost-specv01.md`, read on 2026-12-06): workload cost as `max(request, usage)` for resources the scheduler reserves, computed at container level and aggregated; cluster idle cost as the asset cost not allocated to any workload; workload idle cost as the cost-weighted requested resources left unused.
