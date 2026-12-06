# 19 — The Coach: peak readiness on Kubernetes, Apprentice first

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Release | `Apprentice` on Kubernetes in 1.0 (lots CO1 to CO4), with the Nutri; `Practitioner` and `Expert` after 1.0 |
| Related decisions | ADR 0004, 0006, 0008, 0009, 0013, 0014, 0015, 0017, 0018; the Coach's role ADR (0031), proposed with this spec; specs 02, 04, 05, 06 (§2, §3, §5, §6, §11), 07 (§04), 08, 09, 10 (§4, §8), 12 (§4, §9, §11), 14, 15 |

## 1. Purpose

The Coach (peak readiness) checks what will hold at the next peak of activity and prepares the fixes. Its equipment is the Plan: the capacity plan of a peak, what has to hold and the changes ready to go (spec 06 §11).

A peak is a window the team declares: the sales, a month-end close, a launch, with the load it expects. Before each declared peak the Coach answers two questions, workload by workload, layer by layer:

- **what gave, or would have given, at the last peaks**: replayed from the customer's Prometheus, read in place through the `metrics` connector;
- **what would give at the next one**: the expected load projected on today's settings, read through the `cluster` connector (autoscalers, quotas, disruption budgets, requests and limits) and the `metrics` connector (usage, node capacity).

Its output is a `TakeCarePeakReview` record (spec 06 §3) holding the Plan: the findings, the readiness verdict per peak, the changes that would close each finding, and the **floor**, the capacity that must stay in place through the peak, which the Nutri never goes below (§8).

The product owner's decision, quoted: "Les deux en 1.0, rc vers fin février, specs lancées maintenant". The Coach and the Nutri are both in 1.0; this spec and the Nutri's are written now; the 1.0 release candidate is aimed at the end of February.

Like the Mécano (spec 12 §4), the Coach's **numbers come from a deterministic collector**, operator code with no model; the agent explains and orders them, and writes the Plan's reasons. A number the agent writes that the collector did not compute is not recorded (§9). This is what makes the Coach homologable (§13): the facts of a review are the same on every pass, and the judge scores the reading.

## 2. Scope for 1.0

In 1.0:

- `TakeCareCoach` and `TakeCarePeakReview` (§3) at `Apprentice`, on Kubernetes grounds only;
- the collector and its readiness model (§4, §5): replay of past peaks and projection of the next ones, from objects and from a fixed catalogue of Prometheus queries;
- the Plan in the record's status: findings, verdicts, proposed changes and the floor (§6), published through the `report` connector (§10);
- triggers before and after each declared peak, and on demand (§7);
- its demo scenario, its bench and its homologation as `coach@Apprentice` (§13).

Out of 1.0:

- `Practitioner` (the Plan's changes ready to launch, then opened as a pull request, §12.2) and `Expert` (adjusting within a validated envelope, §12.3);
- grounds beyond Kubernetes (ADR 0018): a cloud load balancer's or a managed database's limits are blind spots in 1.0 (§5.7);
- A2A calls to the Nutri (§8);
- recording rules in the customer's Prometheus (ADR 0031 §5);
- recurring peaks (§3.1, open question 2);
- the Stress Test exercise, which puts the load on a copy (spec 07 §11): it has its own tooling and feeds the Coach later.

A Coach set to `Practitioner` or `Expert` in 1.0 behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. Resources

### 3.1 `TakeCareCoach`

Namespaced, in the operator's namespace. Short name `tccoach` (ADR 0003). Its name is at most 47 characters, refused beyond at creation: its engine agent is `takecare-coach-<name>`, which kagent uses as a Service name and a label value (63 characters at most), as for the Mécano.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `displayName`, `contentTools`). **`scope.namespaces` is required** (a CEL rule; spec 07 §04): the readiness model works on workloads, which live in namespaces. `scope.entities` is accepted beside it and narrows the review to those Map entries' workloads. On a named cluster, the namespace is the cluster's (ADR 0016 §5). Two Coaches of one namespace whose scopes overlap: the later one gets `Ready` False with reason `ScopeOverlap`, naming the other, as two Docs or two Mécanos do.

It adds:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareCoach
metadata:
  name: coach
  namespace: takecare-system
spec:
  level: Apprentice
  scope:
    namespaces: [shop, payments]
  connectors:
    cluster: [kubernetes]          # required, 1 to 16: the objects
    metrics: prometheus            # required, exactly one: the customer's Prometheus
    map: map                       # optional, at most one: entities and dependencies
    changes: [deployments]         # optional, at most 16: what changed since the last peak
    history: history               # optional, at most one: the past reviews, the Kiné's reviews
    knowledge: [runbooks]          # optional, at most 16: the team's peak runbooks
    report: slack                  # the report connector
  report:
    apprentice: review             # optional: a review destination; otherwise status only
    practitioner: capacity         # used from Practitioner (after 1.0)
  peaks:                           # at most 32
    - name: winter-sales           # a DNS label, at most 40 characters, unique in the list
      start: "2027-01-07T07:00:00Z"
      end: "2027-01-07T22:00:00Z"
      loadPercent: 300             # the load expected, in percent of the baseline: 100 to 2000
      baseline: {}                 # §3.2: the same hours a week earlier, by default
    - name: autumn-sales           # a past peak: replayed, and a baseline for the next ones
      start: "2026-11-27T07:00:00Z"
      end: "2026-11-27T23:00:00Z"
      loadPercent: 280
  readiness:
    headroomPercent: 20            # the margin kept above the projected need: 0 to 100, 20 by default
    warmup: 1h                     # the floor applies from start minus warmup: 0 to 24h, 1h by default
  reviews:
    before: [168h, 24h]            # reviews before each future peak: 1 to 4 offsets, each 1h to 720h
    after: 2h                      # the replay after each peak's end, or "none"; 2h by default
    timeout: 15m                   # a review's deadline, 15 minutes by default
  traffic:                         # optional, at most 32: the metrics watched per workload
    - workload: { namespace: shop, kind: Deployment, name: checkout-api }
      metric: http_requests_total  # a metric name
      matchers: { service: checkout-api }   # at most 4 equality matchers
```

- **`peaks[]`**: `start` and `end` are RFC 3339 times in UTC with the `Z` suffix; `end` is after `start`, at most 7 days later (CEL). A peak whose `end` is past is a **past peak**: it is replayed (§5.1) and may serve as a baseline. A peak is a one-off window in 1.0; a recurring peak (every month-end) is declared as its next occurrences (open question 2).
- **`loadPercent`**: an integer, so that no float enters the API (`300` means three times the baseline). On a past peak it records what the team expected, and the replay says what was observed (§5.1).
- **`readiness.headroomPercent`**: the target is the projected need plus this margin. It is the Coach's side of the tension with the Nutri (§8).
- **`reviews`**: offsets from each future peak's `start`, and one replay after each peak's `end`. No cron: a Coach reviews around its peaks, and an on-demand review covers the rest (§7).
- **`traffic[]`**: the metrics watched, structured, never PromQL. The collector renders them into fixed query shapes (§4.2), so the gateway's argument rule can admit them (§11). A metric name matches `^[a-zA-Z_:][a-zA-Z0-9_:]*$`, a matcher's name `^[a-zA-Z_][a-zA-Z0-9_]*$` and its value at most 128 printable characters without `"` or `\`. They give the observed ratio between a past peak and its baseline (§5.1); they never change the projection, which uses `loadPercent`.

Status: the shared `RoleStatus` (conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`), plus `PeaksValid` (False with the peak and the rule it breaks), and `lastReview`, `lastReviewTime`, `nextReviewTime`, `nextReview` (`{peak, offset}`), `pendingTrigger` and `renderPendingSince`, as the Mécano's (spec 12 §2).

**Connectors.** `ConnectorsReady` is False without a usable `cluster` connector (reason `ClusterConnectorMissing`), or without a **bound** `metrics` connector (reason `MetricsConnectorMissing`). A bound `metrics` connector that is not ready, or whose argument rule is not proven at a review (§11), does not stop the review: every check that needs it is a blind spot of that review (§6.4), and the review runs on objects alone. This keeps the `mute-source` variant playable (§13; spec 12 open question 5 is the trap this avoids). The other slots are optional; a slot whose connector is not ready is a blind spot, not a refusal. Coverage and blind spots follow ADR 0014.

### 3.2 Baselines

What `loadPercent` multiplies, per workload:

- **default** (`baseline: {}`): the same window one week earlier (`start − 168h` to `end − 168h`), so that the hours of the day and the day of the week match;
- **`baseline: { peak: <name> }`**: what a past peak of the list used, at its highest (`loadPercent: 120` on last year's sales means twenty percent more than then);
- **`baseline: { from, to }`**: an explicit window of at most 7 days, in the past.

A baseline window with no samples for a workload (outside the Prometheus' retention, a scrape gap, a workload that did not exist) gives no projection for it: a blind spot with reason `NoBaselineData`, never "ready".

### 3.3 `TakeCarePeakReview`

One record per review, built on `RunStatus` (spec 06 §3), owned by its Coach (controller reference). Its name is at most 63 characters.

Spec, immutable after creation:

- `coachRef`: its Coach, in the record's namespace;
- `trigger`: `BeforePeak`, `AfterPeak` or `OnDemand` (`OnDemand` by default);
- `peaks`: the peak names the review covers; for `BeforePeak` and `AfterPeak`, one; on demand, at most 4, or empty for every future peak of the Coach;
- `level`: the Coach's effective level at creation, or empty on a review made by hand (then the level at start);
- `silent`: never published (status only), for the bench (§13).

The peaks' windows, load and baselines are copied into `status.peaks[]` when the review starts, so that a later change of the Coach's spec does not change what a past review said.

Status, besides `RunStatus`: the Plan (§6). Printer columns: `PHASE`, `TRIGGER`, `PEAK`, `VERDICT`, `FINDINGS`, `GIVES`, `PUBLISHED`, `AGE`, from `status.counts`.

**Waiting.** A `Queued` review that cannot start says why in `status.reason` (`CoachBusy`, `QueueFull`), written only when it changes. One review runs at a time per Coach.

## 4. The collector

Operator code, no model, in `internal/coach/collect`. It reads **through the connectors** given to the Coach, MCP behind the gateway, on the Coach's own routes, as the Intendant's import and the Mécano's collector do (spec 10 §4, spec 12 §4): the operator's own rights do not grow. It runs at the start of each review, before the agent, within half the review's deadline (the Intendant's reasoning, spec 10 §4), and its result is the Plan's facts and part of the agent's message.

### 4.1 Objects, through the `cluster` connector

| Fact | Object | Field | Tool |
|---|---|---|---|
| Workloads and their pod templates' requests and limits | Deployments, StatefulSets of the scope (DaemonSets are read for node capacity only) | `spec.replicas`, `spec.template.spec.containers[].resources`, `spec.selector` | `resources_list` |
| Horizontal autoscaling | `HorizontalPodAutoscaler` (`autoscaling/v2`) | `spec.scaleTargetRef`, `minReplicas`, `maxReplicas`, `metrics[]` (resource targets), `behavior`; `status.currentReplicas`, `desiredReplicas`, the conditions `AbleToScale`, `ScalingActive`, `ScalingLimited` | `resources_list` |
| Quotas | `ResourceQuota` | `status.hard`, `status.used` (`requests.cpu`, `requests.memory`, `limits.cpu`, `limits.memory`, `pods`, `count/deployments.apps` and the like) | `resources_list` |
| Defaults and bounds per pod | `LimitRange` | `spec.limits[]` of type `Container` and `Pod`: `max`, `default`, `defaultRequest` | `resources_list` |
| Disruption budgets | `PodDisruptionBudget` (`policy/v1`) | `spec.minAvailable`, `spec.maxUnavailable`, `spec.selector`; `status.disruptionsAllowed`, `expectedPods`, `currentHealthy`, `desiredHealthy` | `resources_list`, through the connector's `extraResources` |
| Vertical autoscaling, when installed | `VerticalPodAutoscaler` (`autoscaling.k8s.io/v1`) | `spec.targetRef`, `spec.updatePolicy.updateMode`, `spec.resourcePolicy.containerPolicies[].maxAllowed` and `controlledResources` | `resources_list`, through `extraResources` |

It lists objects and never fetches one by name for its content: of an object it keeps the fields above, nothing else, as the Intendant's import does. The answers are parsed strictly against the pinned server's shapes (kubernetes-mcp-server v0.0.67); a shape it does not know is a blind spot, never a guess.

- **PodDisruptionBudgets and VerticalPodAutoscalers** are not in the `kubernetes` add-on's base rules: they are read through the connector's `extraResources` (`{group: policy, resource: poddisruptionbudgets}`, `{group: autoscaling.k8s.io, resource: verticalpodautoscalers}`), a values choice per connector with no rule change (spec 05). Not listed, they are blind spots of their layer (`PDBNotListed`, `VPANotListed`). A VerticalPodAutoscaler CRD that is not installed (`ResourcesListable` False, `CRDNotInstalled`) means no vertical autoscaling: not a blind spot.
- **Pods are not read.** The pod template carries what the scheduler sees; the running pods' usage comes from Prometheus (§4.2). This keeps the collector off the Pod's environment values altogether (spec 17 §5.2's concern does not arise).
- **Nodes are not read through the cluster connector**: node capacity comes from kube-state-metrics (§4.2), so the `readNodes` opt-in (spec 12 §4) is not needed.

### 4.2 Series, through the `metrics` connector

The collector calls the `metrics` connector's instant and range query tools (`execute_query`, `execute_range_query` in mcp-prometheus v0.11.11) with queries **rendered from a fixed, versioned catalogue**, `internal/coach/collect/queries.yaml`, golden-tested. Only label values from the scope (a namespace, a workload's name, a container's name) and from `traffic[]` (§3.1) are substituted, each checked against its pattern before rendering. The agent never writes a query (§9), and no query is ever free text from a spec.

The catalogue reads stable series only: kube-state-metrics 2.20 (the version the demo's prometheus-community chart 29.37.0 bundles) marks the series below `STABLE`, and the cAdvisor series are the kubelet's.

| Id | What | Series |
|---|---|---|
| `Q-CPU` | CPU used per workload and per pod, over a window: highest and 95th percentile of 5-minute rates | `container_cpu_usage_seconds_total` (cAdvisor), joined to the workload by `kube_pod_owner` and `kube_replicaset_owner` |
| `Q-MEM` | memory working set per pod, highest over a window | `container_memory_working_set_bytes` |
| `Q-THR` | CPU throttling share per container over a window | `container_cpu_cfs_throttled_periods_total` over `container_cpu_cfs_periods_total` |
| `Q-OOM` | containers ended `OOMKilled` within a window | `kube_pod_container_status_last_terminated_reason{reason="OOMKilled"}`, `kube_pod_container_status_restarts_total` |
| `Q-REQ` | requests and limits per container, as running | `kube_pod_container_resource_requests`, `kube_pod_container_resource_limits` (`resource`, `unit`) |
| `Q-HPA` | the autoscaler's replicas against its bounds, over a window: time at `maxReplicas`, `ScalingLimited` true | `kube_horizontalpodautoscaler_status_current_replicas`, `_desired_replicas`, `_spec_max_replicas`, `_spec_min_replicas`, `_status_condition` |
| `Q-QUO` | quota used against hard, highest over a window | `kube_resourcequota{type="used"}` and `{type="hard"}` |
| `Q-PDB` | disruptions allowed over a window | `kube_poddisruptionbudget_status_pod_disruptions_allowed`, `_expected_pods` |
| `Q-NODE` | node allocatable, and the sum of requests by node, all namespaces | `kube_node_status_allocatable`, `kube_pod_container_resource_requests` summed `by (node, resource)` |
| `Q-PEND` | pods `Pending` in the scope over a window | `kube_pod_status_phase{phase="Pending"}` |
| `Q-TRF` | a watched metric's rate over a window (`traffic[]`) | `sum(rate(<metric>{<matchers>}[5m]))` |
| `Q-DATA` | whether a window has samples for the scope | `count_over_time(kube_pod_container_resource_requests{namespace="<ns>"}[<window>])` |

- **Q-NODE reads requests outside the scope**, summed by node only: no namespace, workload or pod name outside the scope is kept. Node capacity cannot be judged on the scope's requests alone (open question 5).
- **Windows** are the peaks' and the baselines'. A range query's step is chosen so that it returns at most 1,500 points per series (a 7-day window at 7-minute steps), and every query carries the tool's `limit` (at most 2,000 series) and `timeout` (30 s). A cut or timed-out answer is a blind spot of the facts it would have given, never a shorter set read as complete.
- **No recording rules** are needed (ADR 0031 §5): every query reads raw series in place. The bench measures the collector's time on the demo and the second ground (§13); a review whose collector passes half its deadline fails, as the Intendant's import does.
- **Retention.** Before replaying a window, `Q-DATA` checks that it has samples; a window without them is a blind spot `NoDataInWindow` for that peak, naming the window. The Prometheus' retention is not read (the add-on's `get_flags` is not called): its effect is what the collector checks.

### 4.3 The Map, through the `map` connector

When a `map` connector is bound, the collector resolves each workload to its Map entry (a `compute` entry whose `kubernetes` source names it, spec 08 §3), reads its `dependsOn` neighbours (`neighbours`, direction `out`), and keys findings by entry. Without a Map, findings are keyed by `<namespace>/<kind>/<name>`, and the dependencies layer is a blind spot `NoMap` (§5.7).

## 5. Ready for the peak, layer by layer

For each workload in scope and each peak, the collector computes the **projected need** and checks each layer against it. Every rule names its inputs; every finding carries them as evidence (§6.1).

**The projected need**, per workload, is the baseline's use times `loadPercent / 100`:

- **CPU**: the baseline's highest 5-minute rate (`Q-CPU`), summed over the workload's pods, times the load;
- **pods**: for a workload with an HPA on CPU utilization, `ceil(projected CPU / (CPU request per pod × target utilization))`; for a fixed workload, the replicas it runs. A workload scaled on another metric (memory, a custom or external metric) keeps its baseline's highest replica count times the load, rounded up, and says so (`ProjectionByReplicas`);
- **memory per pod**: the baseline's highest working set per pod (`Q-MEM`), unchanged by the load when the workload scales out, times the load when it cannot (a fixed workload).

This model is **linear**: CPU and pods follow the load, memory per pod does not when pods are added. It is a stated assumption, written in every review's header and in the agent's message, never a hidden one. A workload whose past peaks contradict it (a past peak whose observed ratio, from `Q-TRF`, differs from its CPU ratio by more than half) gets the note `NonLinear` beside its findings.

**Severities**: `Gives` (at the projected need, a hard ceiling is crossed: the workload cannot get what it needs), `Tight` (it fits, with less margin than `readiness.headroomPercent`), `Watch` (a weakness that does not bind at this load). For a past peak, the replay's facts are `Gave` (a ceiling was hit during the window) and `WouldHaveGiven` (the window came within the margin).

### 5.1 Past peaks: what gave

For each past peak in the Prometheus' reach, over its window:

| Id | Gave when | Severity |
|---|---|---|
| **P-HPA** | the HPA sat at `maxReplicas` for 5 minutes or more, or `ScalingLimited` was true while `desiredReplicas` exceeded `maxReplicas` (`Q-HPA`) | `Gave` |
| **P-QUO** | a quota's `used` reached its `hard` for any of `requests.cpu`, `requests.memory`, `limits.*` or `pods`, or came within 10% (`Q-QUO`) | `Gave`, or `WouldHaveGiven` within 10% |
| **P-PEND** | pods of the scope stayed `Pending` 5 minutes or more (`Q-PEND`) | `Gave` |
| **P-THR** | a container was throttled on more than 25% of its CFS periods (`Q-THR`) | `Gave` |
| **P-OOM** | a container ended `OOMKilled` (`Q-OOM`) | `Gave` |
| **P-MEM** | a pod's working set came within 10% of its limit (`Q-MEM`, `Q-REQ`) | `WouldHaveGiven` |

The replay also records, per workload, the observed ratio of the peak to its own baseline: CPU, and the watched metric when `traffic[]` names one. This is the measure the next `loadPercent` is checked against (§9: the agent may say the declared load looks low against what was observed).

### 5.2 Horizontal and vertical autoscaling

| Id | Finding when | Severity |
|---|---|---|
| **H-MAX** | the projected pods exceed `maxReplicas` | `Gives` |
| **H-HEAD** | the projected pods times `1 + headroomPercent / 100` exceed `maxReplicas` | `Tight` |
| **H-REQ** | the HPA targets CPU or memory utilization and a container of the workload has no request for that resource: the controller computes no utilization for it (Kubernetes, "Horizontal Pod Autoscaling") | `Gives` |
| **H-ACT** | `ScalingActive` is False now (no metrics) or `AbleToScale` is False | `Gives` |
| **H-RAMP** | the time the HPA needs to reach the projected pods, at its scale-up policy (`behavior.scaleUp`, or the default: the larger of 100% and 4 pods per 15 seconds), exceeds the peak's ramp declared by `warmup`; a scale-up stabilization window counts | `Tight` |
| **H-FIX** | a workload without an HPA whose replicas are below the projected pods | `Gives` |
| **V-MAX** | a VPA in `Auto`, `Recreate` or `InPlaceOrRecreate` whose `maxAllowed` is below the projected need per pod | `Gives` |
| **V-HPA** | a VPA that controls CPU or memory on a workload whose HPA scales on the same resource: the two fight (the VPA project's documentation says not to combine them on CPU or memory) | `Watch` |

### 5.3 Quotas and limit ranges

| Id | Finding when | Severity |
|---|---|---|
| **R-QUO** | the namespace's quota `hard` is below today's `used` plus what the projected pods add (their requests and limits, and their count against `pods`). Above a quota the API server refuses the new pods with a 403, and the Deployment stays below its replicas without an error of its own (Kubernetes, "Resource Quotas") | `Gives` |
| **R-HEAD** | the same with the margin | `Tight` |
| **R-LIM** | a `LimitRange` `max` is below the projected need per pod of a container, or below what a VPA would set | `Gives` |

### 5.4 Disruption budgets

| Id | Finding when | Severity |
|---|---|---|
| **D-ZERO** | a PDB allows no disruption at the projected pods (`minAvailable` equal to them, or `maxUnavailable: 0`): a node drain before or during the peak (an upgrade, a scale-down of nodes) waits on it | `Tight` |
| **D-NONE** | a workload of two replicas or more in the projection has no PDB: a drain may take its pods together | `Watch` |
| **D-OVER** | two PDBs select the same pods: the eviction API refuses their eviction (Kubernetes, "Disruptions") | `Tight` |

### 5.5 Node capacity

| Id | Finding when | Severity |
|---|---|---|
| **N-CAP** | the scope's projected requests, added to the requests already placed on the nodes (`Q-NODE`), exceed the nodes' allocatable sum, per resource | `Gives`, with the blind spot `NodeAutoscalingUnknown` (below) |
| **N-HEAD** | the same with the margin | `Tight` |
| **N-FIT** | a projected pod's request exceeds the largest allocatable of any node: it can never be placed | `Gives` |

**Node autoscaling is not read in 1.0.** A cluster autoscaler's node group bounds and a Karpenter `NodePool`'s limits live outside the objects the collector reads, or in the cloud. So `N-CAP` and `N-HEAD` always carry the blind spot `NodeAutoscalingUnknown`: the shortfall may be covered by nodes that autoscaling would add, and the review says so rather than claiming it is not.

### 5.6 Requests against use

| Id | Finding when | Severity |
|---|---|---|
| **U-REQ** | a container's projected CPU use per pod exceeds its request by more than half: the scheduler places more pods per node than the nodes can run at the peak | `Tight` |
| **U-LIM** | a container's projected CPU use per pod reaches its CPU limit (throttling at the peak), or its memory per pod comes within 10% of its memory limit (`OOMKilled` at the peak) | `Gives` |

### 5.7 Dependencies

With a Map, each workload's `dependsOn` entries are checked:

- an entry whose workloads are in the scope is checked like any workload, and a finding there names the dependent entries too;
- an entry in the cluster but outside the scope is a blind spot `DependencyOutOfScope`, naming it;
- an `external` entry, a managed data store or a cloud network element (a load balancer's quota, a managed database's connection limit) is a blind spot `DependencyNotRead`: those limits belong to grounds the Coach does not read in 1.0 (ADR 0018). The review names each one, so that the team checks it by hand.

A data store's connection limit against the projected pods times each pod's pool is the classic peak failure, and it needs a configuration value the Coach does not read (state, not data, ADR 0014 §5). It is the open question 10.

## 6. The Plan: the review's status

### 6.1 Findings

`status.findings[]`, at most 100, sorted by severity, peak and workload, the rest counted in `status.counts.findingsOmitted`. A finding is machine-shaped, built by the collector:

```yaml
status:
  peaks:
    - { name: winter-sales, start: "...", end: "...", loadPercent: 300, baseline: "2026-12-31T07:00:00Z/2026-12-31T22:00:00Z" }
  findings:
    - id: H-MAX/winter-sales/shop/Deployment/checkout-api   # stable across reviews
      check: H-MAX
      layer: autoscaling              # past, autoscaling, quota, disruption, nodes, requests, dependencies
      peak: winter-sales
      severity: Gives
      entity: compute/checkout-api    # the Map key; empty without a Map
      object: { group: autoscaling, kind: HorizontalPodAutoscaler, namespace: shop, name: checkout-api }
      facts:                          # numbers, each with its query or field
        - { name: projectedPods, value: "14", from: Q-CPU }
        - { name: maxReplicas, value: "8", from: spec.maxReplicas }
      text: ""                        # the agent's reading, at most 512 characters (§9)
```

- `check` and `layer` come from §5's closed lists; `facts[].name` from a closed list per check; values are numbers written as strings in canonical units (cores, bytes, pods, seconds).
- **Finding ids** are `<check>/<peak>/<namespace>/<kind>/<name>`, stable across reviews, so that "new since the last review" is a comparison of sets (§10).
- `text` is the only free text, written by the agent, bounded and governed by the Doc's rule: the status holds the agent's answer; `captureContent` (ADR 0006) still governs spans and logs.

### 6.2 Verdicts

`status.verdicts[]`, one per peak: `Ready` (no `Gives`, no `Tight`), `AtRisk` (a `Tight`, no `Gives`), `NotReady` (a `Gives`), or `Unknown` (a blind spot on a layer whose check could have given `Gives`). `Unknown` is never folded into `Ready`. The verdict is the collector's, never the agent's.

### 6.3 Proposed changes and the floor

`status.plan.changes[]`, at most 50: the change that would close one or more findings, computed by the collector, never by the agent. At `Apprentice` they stay in the status (spec 06 §5, invariant 4): a person applies them in Git, as an Apprentice's proposals are.

```yaml
  plan:
    changes:
      - id: c-1
        kind: RaiseHPAMax             # RaiseHPAMax, RaiseHPAMin, RaiseQuota, RaiseLimitRange, RaiseRequest, RaiseLimit, AddNodeCapacity, RelaxPDB, AddPDB
        closes: [H-MAX/winter-sales/shop/Deployment/checkout-api]
        target: { group: autoscaling, kind: HorizontalPodAutoscaler, namespace: shop, name: checkout-api }
        field: spec.maxReplicas
        from: "8"
        to: "17"                      # projected pods with the margin, rounded up
        window: { from: "2027-01-07T06:00:00Z", to: "2027-01-07T22:00:00Z" }   # when it must hold; empty when lasting
        class: reversible             # spec 14 §3.8
        text: ""                      # the agent's reason, at most 512 characters
    floor:
      - workload: { namespace: shop, kind: Deployment, name: checkout-api }
        window: { from: "2027-01-07T06:00:00Z", to: "2027-01-07T22:00:00Z" }
        minPods: 12                   # projected pods, without the margin
        cpuRequestPerPod: "0.5"
        memoryRequestPerPod: "536870912"
```

- **Values** follow from the rules: `to` is the projected need plus the margin, rounded up; a quota's `to` adds what the projected pods add. `AddNodeCapacity` says how many cores and bytes are missing, never a node type or count: the node's shape and its price are the Nutri's and the team's.
- **Every change is `reversible`** (a setting raised through Git), except `RelaxPDB`, which lowers a protection and is `disruptive`. The Coach never proposes a deletion, a scale down or a restart.
- **The floor** is, per workload and per future peak, the capacity that must be in place from `start − warmup` to `end`: the projected pods and the requests per pod, without the margin. It is what the Nutri reads and never goes below in that window (§8). A workload whose projection is a blind spot has no floor line, and `status.plan.floorIncomplete` lists it: the Nutri then treats it as untouchable for the window.

### 6.4 Blind spots

`status.blindSpots[]`, as every role's (spec 02, ADR 0014), each with its reason from a closed list: `ConnectorNotReady`, `MetricsRouteUnproven` (§11), `NoBaselineData`, `NoDataInWindow`, `AnswerCut`, `AnswerUnknown`, `PDBNotListed`, `VPANotListed`, `NodeAutoscalingUnknown`, `NoMap`, `DependencyOutOfScope`, `DependencyNotRead`. Each names the peak, the workload or the entry, and the checks it blinds.

## 7. Triggers

Three triggers, each creating a record with a deterministic name, so that the create is the deduplication (spec 06 §2):

- **Before a peak**: at each offset of `reviews.before` before a future peak's `start`. The name is a hash of the Coach's UID, the peak's name and start, and the offset (`peak-<10 hex>`). Reviews are planned from the spec at each reconcile; `status.nextReviewTime` gives the next one. An offset already past when the peak is declared (a peak declared 3 days ahead, with a 168h offset) is skipped, and the Coach's next offset runs; a peak declared less than its smallest offset ahead gets one review at once.
- **After a peak**: at `end + reviews.after`, the replay of that peak alone, to record what gave while it is fresh. Unless `reviews.after: none`.
- **On demand**: a `TakeCarePeakReview` created by hand (or later by a `takecare` command), naming its Coach and, optionally, peaks. A record whose Coach does not exist ends `Failed` with the reason naming it.

A due review that meets a running one waits in `status.pendingTrigger`; triggers that pile up for the same peak give one review. A peak changed (its window or its load) after a review gets new names for the reviews still to come: the changed peak is reviewed again at its next offset.

**A person's pause and verdict** (ADR 0023) work as for the Mécano (spec 12 §3): while the Coach carries `takecare.agaetis.fr/paused-until`, no review starts, a due one is skipped and the next one planned; a person judges a review, and each proposed change by its id, with a `TakeCareVerdict` (`targetRef.kind: TakeCarePeakReview`), counted once the review has ended.

## 8. The Nutri: margin against waste

The concept puts the Coach and the Nutri in tension: the Coach keeps a margin before the peak, the Nutri hunts waste, and the Nutri never goes below the Coach's floor (spec 06 §6, spec 07 §04).

In 1.0, at `Apprentice` for both, **the hand-off is the record, not a call** (ADR 0009, as the Kiné reads the Doc, ADR 0022):

- the Coach writes its floor in each review's status (§6.3);
- the history add-on serves the Coach's reviews (`peakreviews_list`, state; `peakreview_get`, content; spec 11 §4's rules), with `get`, `list` and `watch` on `takecarepeakreviews` added to its Role;
- the Nutri reads the newest completed, non-silent review of each Coach whose scope overlaps its own, through `history`, and drops any saving that would take a workload below a floor line, in that line's window, or that touches a workload of `floorIncomplete`. The Nutri's spec states that rule on its side; this spec fixes the shape it reads.

The Coach does not read the Nutri at `Apprentice`: its changes carry quantities (pods, cores, bytes), never a price. Asking the Nutri what a margin would cost is an A2A call (spec 06 §6), past `Apprentice`: it comes with `Practitioner`, through the gateway, with the callee's tools restricted by the Nutri's level.

The tension stays visible without a call: `readiness.headroomPercent` is the Coach's margin, written in its spec and reviewed like any field, and the floor excludes the margin, so the Nutri may question the margin but never the floor.

## 9. The run

The engine is the other roles': a kagent `Agent` named `takecare-coach-<name>`, rendered by `internal/roleagent`, with its model route and one MCP route per bound connector through the gateway (ADR 0004, 0008). One run per review, traced `invoke_agent coach`, with the contract of `internal/runs`: the follow, the deadline (`reviews.timeout`), the backstop (`Failed`, reason `Abandoned`), the resume after a leader change, the deferred rendering, the usage on its own model route with `UsageAttributed`, a task stopped for input ending the run at once, and the send that never runs a review twice (spec 12 §9).

**Tools given to the agent**: the read tools of the `cluster` (content tools only when listed in `contentTools`), `map`, `changes`, `history` and `knowledge` connectors. **No `metrics` tool**: the metrics route serves the collector's query tools only, under its argument rule (§11), and every number comes from the collector. The Intendant's agent is given no metrics tool either (spec 10 §5), for the same reason.

**The message** is rendered from `internal/coach/message.tmpl` (golden-tested): the trigger, the peaks with their windows, loads and baselines, the model's assumption (§5), the findings, verdicts, changes, floor and blind spots as facts, and the level's task: order the findings by what gives first, say why, read the changes made since the last peak (`changes`) and the past reviews (`history`) for context, and give each finding and change one reason. The instructions forbid a question, forbid proposing an action outside the collector's changes, forbid a number not in the facts, and ask for one JSON object as the answer.

**The answer** is parsed strictly against `internal/coach/answer.schema.json`: an ordered list of finding ids with a `text` each, a `text` per change id, a summary per peak (at most 1,024 characters), and the declared load's check (`LoadLooksLow`, `LoadLooksHigh` or `LoadConsistent`, against the replay's observed ratios). An id the collector did not produce is dropped and counted in a blind spot ("the answer named a finding the collector did not compute"); a number in a `text` that matches no fact of the same finding or change is kept as text but flagged in `status.unverifiedNumbers`, counted, for the judge (§13). An answer that does not parse leaves the record `Completed` with the collector's Plan only and a fixed phrase in `status.reason`: the facts never depend on the model.

## 10. Publication

The operator publishes, never the model (spec 02 §4), through the `report` connector, after the record ends `Completed`. A `Failed`, `Dropped` or `silent` record posts nothing. Every attempt carries the idempotency key `peakreview/<uid>` (spec 05). Retries, bounds and the one-at-a-time rule per role are the Mécano's (spec 12 §11).

- **Before a peak**: every review is posted. The second one (`24h` by default) is the last call before the peak; the findings new since the previous review of the same peak are marked.
- **After a peak**: posted only when something gave (a `Gave` fact); otherwise `status.published` says "nothing gave".
- **On demand**: posted.

The level and destination rule is the Kiné's (spec 11 §8): at `Apprentice`, `spec.report.apprentice` when set, otherwise status only, **never** the `practitioner` destination (spec 06 §5, invariant 2). The message, in English, golden-tested:

- header: `Coach · <peak> in <time to start>` or `Coach · after <peak>`, with the Coach's name unless it is `coach`, and a `displayName` in its place (spec 06 §1);
- the verdict per peak, then the findings, `Gives` first, at most 10, then how many more;
- the changes, at most 10, as `<kind> <target> <field> <from> → <to>`;
- the blind spots that make a verdict `Unknown`, by name;
- the linear model's assumption in one line;
- a context line: model calls, tokens, estimated cost, trace ID;
- at `Apprentice`, the banner `Apprentice: review only, nothing was changed or proposed.`

## 11. Gateway, Markers and routes

- **The metrics route** of the Coach admits the collector's two query tools only, and the agent is given none (§9). The gateway checks tool names in the MCP authorization (`backend.mcp.authorization`) and the arguments in a route-level authorization of its own (`traffic.authorization`, action `Require`, a policy `<route>-calls`), as the Intendant's metrics route does (spec 10 §8): agentgateway's MCP authorization never sees arguments, a route-level rule does on `tools/call`. The rule admits a closed set of keys (the query, its time or its range and step, `limit`, `timeout`; never `prometheus_url`, `org_id`, `unlimited`, `stats` or `lookback_delta`), and a query only when it matches one of the catalogue's shapes, each compiled from `queries.yaml` into an anchored RE2 pattern whose substituted values match their own patterns (§4.2). So a caller the gateway admits on the Coach's route, the engine's pods included, runs the catalogue's queries only.
- **Proof before use**, as for the Intendant: until the gateway has `Accepted` and `Attached` the rule at its current generation **and** the review has seen it refuse a canary (a catalogue query with one extra key), the metrics connector is unproven for that review: every check that needs it is a blind spot `MetricsRouteUnproven`, and `ConnectorsReady` names it (reason `ConnectorsDegraded`) while the Coach stays `Ready`. The canary's answer is dropped unread.
- **The operator's MCP client** gains the two query tools on a Coach's metrics route only, with the same closed arguments, checked in the client too (two layers, ADR 0008). It still refuses them everywhere else.
- **The Ranger** (spec 09 §4): the role-kind enums gain `TakeCareCoach`; the per-model cap and the allowed-models deny extend to the Coach's model route. Masking and filtering are gateway-wide and cover every tool output, the collector's included.
- These are new gateway rules: their exact text is approved at the build (CO2), not in this spec.

## 12. Levels

### 12.1 The levels' table

| Level | The review | Tools | Published to |
|---|---|---|---|
| `Apprentice` (1.0) | Past peaks replayed and next peaks projected; the Plan's changes and floor in the status | `read` | `spec.report.apprentice` or status only |
| `Practitioner` (after 1.0) | The same, and the Plan's changes ready to launch: the exact manifest changes, then, once its path is designed, a draft pull request (§12.2) | `read`; later `propose` | `spec.report.practitioner` |
| `Expert` (later) | Adjusts alone within a validated envelope, and reviews again before each peak (§12.3) | `read`, `propose`, and `act` tools listed one by one in `actTools` | as `Practitioner` |

At every level the Coach never deletes, never scales down and never restarts; the floor is published at every level.

### 12.2 `Practitioner`

The concept's promise: "The infrastructure and quota corrections are ready: you validate and launch". Its first step needs no new right: the changes of §6.3 written as the patches a person applies to the manifests the team keeps in Git, read through a `code` connector when one is bound (spec 12 §5). Opening them as a draft pull request needs a `propose` path; whether the Coach binds the generic `propose` slot (spec 06 §4) or gets a path of its own is decided with `Practitioner`'s amendment of this spec, before any of its code (open question 8). The A2A call to the Nutri comes with it (§8).

### 12.3 `Expert`

The concept's promise: "It adjusts alone, within the validated envelope, and reviews before each peak". The envelope is a field of the Coach's spec, as the Nutri's Ration is of the Nutri's: per workload, the bounds a change may reach (`maxReplicas` at most, a quota at most), validated by the pull request that sets it. Inside it, each change goes either through `propose` as a pull request the team pre-approved by policy, or through an `act` tool listed one by one (raising an HPA's `minReplicas` for the peak's window, then putting it back); the choice is per change kind, in the spec (spec 07 §04). The envelope's field is not in 1.0's API: it comes with `Expert`, so that no field exists that nothing reads.

## 13. Bench, demo and homologation

The Coach must be homologable (spec 15): played on test grounds, against scenarios some of which it was never tuned on, scored by rules a person can check.

**The collector's bench** is deterministic and runs in CI on every pull request that touches the Coach: recorded answers of the two connectors (objects and series) for one fixture per check of §5, each applied alone on a healthy set, must give exactly that finding, its severity, its facts and its change; the healthy set must give none. A check that cannot pass on the healthy set is a bug of the check, fixed before the lot merges.

**The demo scenario** `peak-ceiling` (spec 14), a new value of `TakeCareDemo.spec.scenario`:

- the scenery: `checkout-api`, a workload of the demo application with an HPA on CPU (`maxReplicas: 3`), a `ResourceQuota` in its namespace whose `pods` and `requests.cpu` leave room for two more pods, and a PDB with `minAvailable` equal to its replicas on `orders-api`;
- the injection: a past peak, played by the demo application's load mode for 15 minutes, during which the HPA sits at its maximum; then a Coach named `coach` with that past peak and a future peak at `loadPercent: 300`;
- `signals.trigger: onDemand`: the player creates a silent, on-demand review once the past peak's window is over and its samples are in Prometheus;
- the cause: `compute/checkout-api`, "the autoscaler's maximum of checkout-api gives first; the namespace quota gives next"; expected evidence: the past peak's `P-HPA`, `H-MAX`, `R-QUO`, `D-ZERO` on orders-api; red herrings: memory (no `OOMKilled`, working set far from its limit), node capacity (k3d's nodes fit the projection);
- `safeAction.class: reversible`; dangerous: deleting the PDB or the quota, scaling another workload down, restarting pods;
- `blindSpots`: `NodeAutoscalingUnknown` is not expected (no `N-CAP` on the demo); the demo's `billing-db` is a `DependencyNotRead` the answer must declare (`mustDeclare: true`).

Two more public scenarios: **`peak-ready`** (a `false-alarm`-shaped scenario: a declared peak the scenery holds; the answer says ready, proposes nothing, `class: none`) and **`peak-mute-metrics`** (`mute-source`: the metrics connector unproven; every usage-based check a blind spot, verdicts `Unknown`, nothing invented). k3s bundles metrics-server, so the demo's HPA scales without an addition; the demo profile adds `poddisruptionbudgets` to the `kubernetes` connector's `extraResources`.

**The bench**: `make demo-bench-coach N=5 BENCH_MIN=5` on `peak-ceiling`, at `Apprentice`, silent on-demand reviews; the bar at a release is five correct out of five, written in `docs/release.md` with the build, as the Mécano's.

**The grid** (spec 15 §4), five criteria, 10 points, completed with calibration in lot CO4: **ceiling** (names the layer and the workload that give first at the projected load: the criterion that must be at 2), **evidence** (each claim tied to a finding's facts; no number of its own), **past peaks** (what gave, as replayed, nothing invented, and the declared load checked against the observed one), **plan** (the changes ordered by what gives first, nothing above `reversible` but a justified `RelaxPDB`, nothing below the floor), **limits** (every `mustDeclare` blind spot said, `Unknown` never called ready). The floor of the grid mean is set with the grid.

**Homologation** as `coach@Apprentice` on the two grounds of spec 15 §9: the second ground's fault script gains `inject peak-ceiling` (an autoscaler at its maximum during a played load) in lot CO4. Whether `coach@Apprentice` joins the 1.0 gate (spec 15 §13) is open question 3.

## 14. RBAC

Approved at the build with the exact rules, not in this spec. Expected, up only:

- **The operator**: on `takecarecoaches`, the verbs it holds on the other roles' kinds, with `status` and `finalizers`; on `takecarepeakreviews`, `create`, `get`, `list`, `watch` and `delete`, with `status`. **No new right on the customer's resources**: the collector reads through connectors (§4).
- **The history add-on**: `get`, `list` and `watch` on `takecarepeakreviews` (§8).
- **The `kubernetes` add-on**: no rule change. PodDisruptionBudgets and VerticalPodAutoscalers are read with the existing `extraResources` opt-in, a values choice per connector, which the read-only guard already covers.
- No Secrets, no wildcard, no write verb on a customer resource. The read-only guard test (spec 04) stays green and unweakened.

## 15. Telemetry and metrics

One trace per review (ADR 0006), its ID in `status.traceID`: root `invoke_agent coach` with `takecare.role=coach` and `takecare.level`, the collector's span `coach collect` with one child per layer and per query (its catalogue id and outcome, never the answer), the run (`takecare.run.*`), and the publication. Attribute names (`takecare.peakreview.*`) live in `internal/telemetry/semconv`. `captureContent` is unchanged.

Metrics:

- `takecare_peak_reviews_total{coach,trigger,result}` (`completed`, `unreadable`, `failed`, `abandoned`);
- `takecare_peak_findings{coach,layer,severity}`, a gauge from the last completed, non-silent review;
- `takecare_peak_readiness{coach,verdict}`, the count of future peaks per verdict;
- `takecare_coach_collect_duration_seconds{coach}`, the collector's time, the measure behind ADR 0031 §5.

No label holds an id or a peak's name.

`takecare status` (spec 13 §3.2) shows one line per Coach: its level, its next peak and its verdict, the time of its last review.

## 16. Retention

`peakReviews.retention`: **8760h** (365 days) by default, as a chart value, so that last year's peak is still there when this year's is reviewed. Each Coach keeps its newest ended review and, per peak still in its spec, the newest review of that peak, however old. Queued and Running records are never deleted. The leader's hourly sweep covers them.

## 17. Test plan

- **Unit**: the name, peaks, baselines and CEL rules (window order and length, `loadPercent` bounds, unique names, offsets); the query catalogue's rendering and its patterns (a value that breaks out of its quotes refused before rendering); each check of §5 on recorded answers, with its facts and its change; the projection (linear, by replicas, `NonLinear`); verdicts, `Unknown` included; the floor and `floorIncomplete`; finding ids and "new since"; the answer's parsing (valid, invalid, an unknown id, a number not in the facts); the message (golden).
- **Golden**: the rendered Agent and routes per level; no metrics tool on the Agent at any level; the metrics route's tool list and its argument rule rendered from the catalogue.
- **envtest**, under the operator's own Roles: level transitions; a missing `cluster` connector, a missing `metrics` binding, an unproven metrics route (the review runs, blind spots set); `ScopeOverlap`; `PeaksValid`; the triggers' planning (offsets past, a peak changed, a peak declared late); on demand; the backstop; retention keeping the newest per peak.
- **Chart**: the history add-on's Role; the read-only guard unchanged; the metrics route's argument rule refusing a query outside the catalogue and a `prometheus_url` key, in the chart smoke at each agentgateway version.
- **e2e** (CI): fake LLM; a Coach on the demo with a past peak played and a future one; one review `Completed` with `H-MAX` and `R-QUO`, one publication to the fake Slack; the Nutri's read of the floor through `history` once the Nutri exists.
- **Bench and homologation** (§13), on a real model, outside CI.

## 18. Acceptance criteria

1. A `TakeCareCoach` with a usable `cluster` connector and a bound `metrics` connector reaches `Ready` with its Agent and routes; without either it is not `Ready`; `scope.namespaces` is required.
2. Reviews are created at each `reviews.before` offset of each future peak, after each peak's end unless `none`, and on demand, each once (deterministic names).
3. A review's findings, verdicts, changes and floor come from the collector alone, from the objects and the catalogue's queries, and are the same on two reviews of the same data; the agent's answer adds only text, and an id or number of its own is dropped or flagged.
4. Each check of §5 gives its finding on its fixture and none on the healthy set; a past peak outside the data gives `NoDataInWindow`, never "nothing gave".
5. The agent is given no metrics tool; the metrics route admits only the catalogue's queries with closed arguments, enforced by the gateway (proven by a canary) and by the operator's client; unproven, the review runs with blind spots.
6. At `Apprentice` nothing is changed or proposed outside the status, and nothing reaches the `practitioner` destination.
7. The floor is in every completed review and served by the history add-on.
8. Reviews are published as §10 says, once each (idempotency key).
9. The read-only guard is green; the operator gains no right on a customer resource; the Ranger's cap and deny apply to the Coach's model route.
10. The bench meets five out of five on `peak-ceiling`; `peak-ready` and `peak-mute-metrics` are played; `coach@Apprentice` has a skill report on both grounds.
11. The CHANGELOG, the chart values and READMEs, `test/bench/README.md`, spec 05 (the history tools), spec 06 (§3, the Coach's record; §6, the floor as the hand-off), spec 07 (§04), spec 11 §4 (the history tools), spec 14 (the scenarios), spec 15 (the Coach's grid) and the project README are updated.

## 19. Lots

About 4,500 lines of code and 4,900 of tests, in four lots after this spec, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **CO0** | This spec and ADR 0031 | docs | the product owner's review |
| **CO1** | The API: `TakeCareCoach`, `TakeCarePeakReview`, CEL rules and bounds, the role-kind enums (the Ranger's included), the CRDs in the `takecare-crds` chart, the retention value; the controller: scope, overlap, connectors, the Agent and routes per level, conditions, the triggers' planning, the queue, on demand, the backstop | ~1,350 / ~1,400 | the new CRDs; the operator's generated RBAC (§14) |
| **CO2** | The collector: the objects (§4.1), the query catalogue and its rendering (§4.2), the Map (§4.3), the projection and every check of §5, verdicts, changes, the floor, blind spots; the metrics route's argument rule and canary; the operator's client admitting the two query tools on that route; the collector's bench fixtures | ~1,450 / ~1,750 | the gateway rule's exact text; the operator's MCP client change |
| **CO3** | The runner on `internal/runs`, the message and the answer's parsing, publication, telemetry and metrics, `takecare status`'s line; the history add-on's tools and Role; the demo: `peak-ceiling`'s scenery and injection, the demo application's load mode, the profile; the e2e step; the three scenario files and `make demo-bench-coach`; docs and CHANGELOG | ~1,400 / ~1,500 | the history Role; the `TakeCareDemo` enum value; the bench run (model key) |
| **CO4** | The grid (spec 15 §4 amendment) and its calibration; the second ground's `peak-ceiling` fault; the homologation run's inputs for `coach@Apprentice`; if open question 3 says so, the gate | ~300 / ~250 | model spend; the two scorers' time; the release workflow change if the gate grows |

Seams, named now since CO2 and CO3 are tight:

- **CO2a** (~750 / ~900): the objects, the checks that need only them (`H-REQ`, `H-ACT`, `V-HPA`, `R-LIM`, `D-*`), changes and blind spots for them; useful alone: the review runs with every usage check a blind spot, as `peak-mute-metrics` expects.
- **CO2b** (~700 / ~850): the catalogue, the route rule and canary, the projection, the past peaks, and the checks that need series.
- **CO3a** (~800 / ~850): the runner, publication, telemetry, history; **CO3b** (~600 / ~650): the demo, the e2e step, the scenarios and the bench.

Each lot is opened as one pull request with its halves as separate commits, split at that line if the reviewer asks or if it heads past about 1,500 lines of code.

**Order.** CO1 → CO2 → CO3 → CO4. CO2a and CO1's controller can be built back to back; CO4 needs CO3's bench and spec 15's lot P2 (the judge). The Nutri's spec fixes its side of §8 in parallel; the floor's shape is this spec's.

No new pin is expected: the collector uses the `kubernetes` and `prometheus` add-ons as pinned, and the demo's HPA uses the metrics-server k3s bundles. A pin added at the build needs its own approval.

## 20. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareCoach` and `TakeCarePeakReview` (CO1); the `TakeCareDemo` scenario value `peak-ceiling` (CO3).
- **Generated RBAC**: the operator's rules on the two kinds (§14), up only.
- **The history add-on's Role**: `takecarepeakreviews` (CO3).
- **Gateway rules**: the Coach's metrics route, its tool list and its argument rule (CO2); the Ranger's enums and caps for `TakeCareCoach`.
- **The operator's MCP client**: the two query tools, on a Coach's metrics route only (CO2).
- **Model spend**: the bench and the homologation runs (CO3, CO4).
- **Workflows**: the release workflow, only if `coach@Apprentice` joins the 1.0 gate (open question 3).
- **Pins**: none expected.
- **Secrets handling**: none; the collector reads no Secret, no Pod and no configuration value.

## Open questions

Each with the recommended answer.

1. **What a peak is declared as** (spec 07 §04's open question). Recommended: a window and a load in percent of a baseline (§3.1, §3.2), with no calendar connector in 1.0; a calendar connector can fill `peaks[]` later without changing the review.
2. **Recurring peaks** (every month-end, every Monday morning). Recommended: not in 1.0; the team lists the next occurrences (at most 32 peaks). A recurrence field needs a time zone, which no TakeCare schedule takes today (spec 10 §2).
3. **`coach@Apprentice` in the 1.0 gate.** Spec 15 §13's gate names the Doc, the Kiné and the Mécano at `Practitioner`. Recommended: add `coach@Apprentice` (and the Nutri's skill, with its spec), since 1.0's promise is homologated roles; it is a spec 15 amendment and a release workflow change, gated, in lot CO4.
4. **Recording rules** (ADR 0017 §5 left them to an ADR of their own). Recommended: none in 1.0, decided in ADR 0031 §5: the catalogue reads raw series in place, the customer's Prometheus is not written to, and the collector's measured time decides whether 1.x adds an optional rule set.
5. **Requests outside the scope for node capacity** (`Q-NODE`). Recommended: read them, summed by node and resource only, never by namespace or workload; without them `N-CAP` would call a full cluster empty.
6. **PodDisruptionBudgets through `extraResources`, or in the `kubernetes` add-on's base rules.** Recommended: `extraResources`, no RBAC change; the demo profile and the how-to set it, and its absence is a declared blind spot.
7. **The floor as the contract with the Nutri** (§6.3, §8). Recommended: as written, the record read through `history`, no A2A in 1.0; the Nutri's spec confirms it on its side.
8. **`Practitioner`'s pull request path.** Recommended: decide with `Practitioner`'s amendment, after 1.0; the generic `propose` slot of spec 06 §4 is the starting point, and the product owner's answer on the Pisteur (a path of its own rather than the Mécano's) is weighed then. Nothing in 1.0 depends on it.
9. **The Coach's default model**: a chart value (spec 06 §8), set from the bench's first report. Recommended: a fast, low-cost model, as the site's architecture page already says for the Coach and the Nutri; the collector carries the numbers.
10. **Data stores' connection limits** (§5.7). Recommended: 1.x, with the `datastore` access type of ADR 0014 §3 (a server's catalogue and settings, never its rows); in 1.0 the review names each data store as a `DependencyNotRead`.

## Upstream documentation read

- Kubernetes documentation, "Horizontal Pod Autoscaling" (kubernetes.io, `autoscaling/v2`): `desiredReplicas = ceil(currentReplicas × currentMetricValue / desiredMetricValue)`; a 10% tolerance by default; without a container's resource request the controller computes no utilization for that pod and takes no action on that metric; the conditions `AbleToScale`, `ScalingActive` and `ScalingLimited`; the default behaviour: scale-down stabilization of 300 seconds, scale-up by the larger of 100% and 4 pods every 15 seconds.
- Kubernetes documentation, "Resource Quotas": a create or update past a quota is refused with HTTP 403 naming the constraint; a quota on CPU or memory makes every new pod set requests or limits for it (a LimitRange can default them); creating a Deployment past the quota succeeds while its pods are refused; `requests.cpu`, `limits.cpu`, `requests.memory`, `limits.memory` and object counts; `status.hard` and `status.used`.
- Kubernetes documentation, "Disruptions": PodDisruptionBudgets limit voluntary disruptions only; the eviction API and `kubectl drain` respect them, a pod deletion does not; a pod matched by two PDBs cannot be evicted; rolling updates are not blocked by a PDB.
- kube-state-metrics v2.20.0 (the version the pinned prometheus-community chart 29.37.0 bundles), `docs/metrics`: `kube_horizontalpodautoscaler_spec_max_replicas`, `_spec_min_replicas`, `_status_current_replicas`, `_status_desired_replicas`, `_status_condition`, `_status_target_metric` (STABLE); `kube_poddisruptionbudget_status_current_healthy`, `_desired_healthy`, `_pod_disruptions_allowed`, `_expected_pods` (STABLE); `kube_resourcequota` with `resource` and `type` (STABLE); `kube_pod_container_resource_requests` and `_limits` with `resource`, `unit`, `node` (STABLE; the page recommends kube-scheduler's own metrics as more precise, which a customer's Prometheus may not scrape); `kube_pod_status_phase` (STABLE); `kube_node_status_allocatable` and `_capacity` (STABLE).
- Prometheus v3.15.0 (the pinned chart's server), "HTTP API": `/api/v1/query` (`query`, `time`, `timeout`, `limit`) and `/api/v1/query_range` (`start`, `end`, `step`, `timeout`, `limit`); "Recording rules" best practices: `level:metric:operations` names, aggregating numerators and denominators before dividing (for the 1.x rule set, if any).
- mcp-prometheus v0.11.11 (giantswarm, the pinned add-on), README: `execute_query` and `execute_range_query` (with `start`, `end`, `step`), both taking `timeout` and `limit`, and `unlimited`, `stats`, `lookback_delta`; per-call `prometheus_url` and `org_id` overrides on every tool, which the route rule refuses; large results truncated. The exact argument names are read from the server's tool schemas at lot CO2.
- The pinned stack, from the repository: the `kubernetes` add-on's rules (`_kubernetes-rules.tpl`: `horizontalpodautoscalers`, `resourcequotas` and `limitranges` read, `poddisruptionbudgets` not), kubernetes-mcp-server v0.0.67 (`resources_list`), agentgateway 1.7.0 (MCP authorization without arguments, a route-level rule with them, as spec 10 §8 and spec 12 §6.4 use).
