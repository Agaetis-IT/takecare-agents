# 19 — The Coach: peak readiness on Kubernetes, Apprentice first

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-06 |
| Release | `Apprentice` on Kubernetes in 1.0 (lots CO1 to CO4), with the Nutri; `Practitioner` and `Expert` after 1.0 |
| Related decisions | ADR 0004, 0006, 0008, 0009, 0013, 0014, 0015, 0017, 0018; the Coach's role ADR (0031), accepted with this spec; specs 02, 04, 05, 06 (§2, §3, §5, §6, §11), 07 (§04), 08, 09, 10 (§4, §8), 12 (§4, §9, §11), 14, 15 |
| Amended | Accepted (issue #498, pull request #503, ADR 0035): vertical autoscaling modelled in 1.0 (§2, §4.1, §5, §5.8, §6, §8), memory stated (§1, §5), node autoscaling's bounds read (§4, §5.5), pods per node and pod addresses (§4.2, §5.5); the lots re-estimated (§19) |

## 1. Purpose

The Coach (peak readiness) checks what will hold at the next peak of activity and prepares the fixes. Its equipment is the Plan: the capacity plan of a peak, what has to hold and the changes ready to go (spec 06 §11).

A peak is a window the team declares: the sales, a month-end close, a launch, with the load it expects. Before each declared peak the Coach answers two questions, workload by workload, layer by layer:

- **what gave, or would have given, at the last peaks**: replayed from the customer's Prometheus, read in place through the `metrics` connector;
- **what would give at the next one**: the expected load projected on today's settings, read through the `cluster` connector (horizontal and vertical autoscalers, quotas, disruption budgets, requests and limits, node pools) and the `metrics` connector (usage, node capacity, pods per node, the cluster autoscaler's bounds).

**CPU, memory and pods are all checked.** Memory is checked at every layer where CPU is: a container's working set at past peaks (`P-MEM`, `P-OOM`) and at the projected load against its memory limit (`U-LIM`), the namespace's memory quotas (`R-QUO`), the limit ranges' memory bounds (`R-LIM`), the nodes' allocatable memory (`N-CAP`, `N-FIT`), a vertical autoscaler's memory bound (`V-MAX`), and the floor's memory per container (§6.3). Pods are checked against the HPA's maximum, the quota's `pods` and, per node, the pods a node may hold and the pod addresses it has (§5.5). What the linear model leaves out of memory is said in its statement (§5).

Its output is a `TakeCarePeakReview` record (spec 06 §3) holding the Plan: the findings, the readiness verdict per peak, the changes that would close each finding, and the **floor**, the capacity that must stay in place through the peak, which the Nutri never goes below (§8). The Coach keeps the floor of each future peak on its own status, where the Nutri reads it.

The product owner decided that the Coach and the Nutri both ship in 1.0, with their specs started now and the 1.0 release candidate aimed at the end of February.

Like the Mécano (spec 12 §4), the Coach's **numbers come from a deterministic collector**, operator code with no model; the agent explains and orders them, and writes the Plan's reasons. A finding or change id the agent names that the collector did not compute is dropped; a number in the agent's text is scored by the judge's evidence criterion, against the record's facts (§9). This is what makes the Coach homologable (§13): the facts of a review are the same on every pass, and the judge scores the reading.

## 2. Scope for 1.0

In 1.0:

- `TakeCareCoach` and `TakeCarePeakReview` (§3) at `Apprentice`, on Kubernetes grounds only;
- the collector and its readiness model (§4, §5): replay of past peaks and projection of the next ones, from objects and from a fixed catalogue of instant Prometheus queries;
- vertical autoscaling, modelled (§5.8): the product owner decided, while reviewing this spec, "Modéliser le VPA dès la 1.0" (model the VPA from 1.0), with the remark that the Coach should state how it handles memory and read whether the cluster can add enough nodes and has enough addresses; so `VerticalPodAutoscaler` objects are read, their bounds checked and the requests they move projected into every layer;
- node autoscaling's bounds (a Karpenter `NodePool`'s limits and usage, the cluster autoscaler's bounds), pods per node and the nodes' pod addresses, read where the cluster shows them (§5.5); what lives in the cloud stays a declared blind spot (ADR 0018);
- the Plan in the record's status: findings, verdicts, proposed changes and the floor (§6), published through the `report` connector (§10); the floor of each future peak kept on the Coach's status for the Nutri (§8);
- triggers before and after each declared peak, and on demand (§7);
- its demo scenario, its bench and its homologation as `coach@Apprentice` (§13).

Out of 1.0:

- `Practitioner` (the Plan's changes ready to launch, then opened as a pull request, §12.2) and `Expert` (adjusting within a validated envelope, §12.3);
- grounds beyond Kubernetes (ADR 0018): a cloud load balancer's or a managed database's limits are blind spots in 1.0 (§5.7);
- A2A calls to the Nutri (§8);
- recording rules in the customer's Prometheus (ADR 0031 §5);
- recurring peaks (§3.1, open question 2);
- the Stress Test exercise, which puts the load on a copy (spec 07 §11): it has its own tooling and feeds the Coach later;
- deferred to `Practitioner`'s amendment, to keep the `Apprentice` homologable within 1.0's lots: the watched traffic metrics (`traffic[]`, the observed ratio of a watched metric, the `NonLinear` note and the agent's check of the declared load); the scale-up ramp check (an HPA's, and a node autoscaler's time to add nodes); the change kinds that lower a protection or raise a lower bound (`RelaxPDB`, `RaiseHPAMin`, `RaiseLimitRange`); the Coach's line in `takecare status`; the Coach's reviews in the history add-on.

A Coach set to `Practitioner` or `Expert` in 1.0 behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. Resources

### 3.1 `TakeCareCoach`

Namespaced, in the operator's namespace. Short name `tccoach` (ADR 0003). Its name is at most 47 characters, refused beyond at creation: its engine agent is `takecare-coach-<name>`, which kagent uses as a Service name and a label value (63 characters at most), as for the Mécano. The prefix would leave room for 48; the Mécano's 47 is kept, since a bound can be loosened later and never tightened.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `displayName`, `contentTools`). **`scope.namespaces` is required** (a CEL rule; spec 07 §04): the readiness model works on workloads, which live in namespaces. `scope.entities` is accepted beside it and narrows the review to those Map entries' workloads. A Coach's scope names at most 64 namespaces (a CEL rule on `TakeCareCoach`): its metrics route's argument rule writes them literally, and its size is measured at that bound (§11). On a named cluster, the namespace is the cluster's (ADR 0016 §5). Two Coaches of one namespace whose scopes overlap: the later one gets `Ready` False with reason `ScopeOverlap`, naming the other, as two Docs or two Mécanos do.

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
    history: history               # optional, at most one: incidents and the Kiné's reviews, for context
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
      baseline: {}                 # §3.2: the same hours, the latest week already ended, by default
    - name: autumn-sales           # a past peak: replayed
      start: "2026-11-27T07:00:00Z"
      end: "2026-11-27T23:00:00Z"
      loadPercent: 280
  readiness:
    headroomPercent: 20            # the margin kept above the projected need: 0 to 100, 20 by default
    warmup: 1h                     # the peak's preparation: the floor applies from start minus warmup; 0 to 24h, 1h by default
  reviews:
    before: [168h, 24h]            # reviews before each future peak: 1 to 4 offsets, each 1h to 720h
    after: 2h                      # the replay after each peak's end, or "none"; 2h by default
    timeout: 15m                   # a review's deadline: positive, at most 2h; 15 minutes by default
```

- **`peaks[]`**: `start` and `end` are RFC 3339 times in UTC with the `Z` suffix; `end` is after `start`, at most 7 days later (CEL). A peak whose `end` is past is a **past peak**: it is replayed (§5.1). A peak is a one-off window in 1.0; a recurring peak (every month-end) is declared as its next occurrences (open question 2).
- **`loadPercent`**: an integer, so that no float enters the API (`300` means three times the baseline). On a past peak it records what the team expected, to compare with the CPU ratio observed against the peak's own baseline, which the replay does not record yet (§5.1).
- **`readiness.headroomPercent`**: the target is the projected need plus this margin. It is the Coach's side of the tension with the Nutri (§8).
- **`readiness.warmup`**: the peak's **preparation**, the time before `start` from which the capacity must already be in place. It has this one meaning: the floor's window starts at `start − warmup` (§6.3, §8). It is not a ramp duration.
- **`reviews`**: offsets from each future peak's `start`, and one replay after each peak's `end`. No cron: a Coach reviews a peak at once when it is declared or changed, then around it, and an on-demand review covers the rest (§7). `reviews.timeout`, a review's deadline counted from its start, is positive and at most 2 hours (CEL).

No field of the Coach holds PromQL, a metric name or a label matcher: the only values substituted into the catalogue's queries are the scope's namespaces, fixed durations and instants (§4.2).

Status: the shared `RoleStatus` (conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`), plus `PeaksValid` (False with the peak and the rule it breaks), and `lastReview`, `lastReviewTime`, `nextReviewTime`, `nextReview` (`{peak, offset}`), `pendingTrigger`, `renderPendingSince` and `pause`, as the Mécano's (spec 12 §2); `peaksChange` (`{hash, first, last}`), a change of the peaks not yet given to a review: the hash of the future peaks at the last edit, and the times of the first and the last edit, from which §7's coalescing is computed, so that an operator restart or a leader change neither loses the change nor starts its 15 minutes again; and the **floor** of each future peak, `floor[]` and `floorIncomplete[]`, the Nutri's input (§8), bounded by `maxItems` and a total of 1,000 lines (§6.3).

**Connectors.** `ConnectorsReady` is False without a usable `cluster` connector (reason `ClusterConnectorMissing`), or without a **bound** `metrics` connector (reason `MetricsConnectorMissing`). A bound `metrics` connector that is not ready, or whose argument rule is not proven at a review (§11), does not stop the review: every check that needs it is a blind spot of that review (§6.4), and the review runs on objects alone. This keeps the `mute-source` variant playable (§13; spec 12 open question 5 is the trap this avoids). The other slots are optional; a slot whose connector is not ready is a blind spot, not a refusal. Coverage and blind spots follow ADR 0014.

### 3.2 Baselines

What `loadPercent` multiplies, per workload:

- **default** (`baseline: {}`): the same window a whole number of weeks earlier, so that the hours of the day and the day of the week match, the fewest such that the window has ended when the review starts: **the latest equivalent week already ended**, decided by the product owner. One week for a peak within seven days, three for one in 20 days. A window counts as ended 5 minutes after its end (§4.2);
- **`baseline: { from, to }`**: an explicit window of at most 7 days, in the past. Last year's sales as a baseline are their window written here (`loadPercent: 120` on it means twenty percent more than then); a by-name reference to a past peak is left for later, since the explicit window says the same.

A baseline window with no samples for a workload (outside the Prometheus' retention, a scrape gap, a workload that did not exist) gives no projection for it: a blind spot with reason `NoBaselineData`, never "ready". So does **one absent from a part of its baseline** (`Q-CPU` has no value for it in a part of the window that has samples, §4.2): it is still projected from the rest, whose findings hold, but no silence of its checks is taken as enough. The default baseline needs a week of retention, plus the peak's own length: a Prometheus that keeps less (the demo keeps 12 hours) needs an explicit window. A default baseline of a peak at most a week long is never more than two weeks old at its start.

**A saturated baseline.** A baseline window in which the workload was itself held back (its HPA at `maxReplicas`, its containers throttled, or its pods `Pending`: the checks P-HPA, P-THR and P-PEND of §5.1, evaluated on the baseline window) under-measures the demand, so a projection from it under-states the need. The workload gets the note `BaselineSaturated` (§6.4), its findings stay, and the review says that its projected need is a lower bound. When nothing says it was held back and a series that would is missing (`Q-HPA` of one of its autoscalers, `Q-THR` of a container with a CPU limit, or its pods' phases, `Q-REP`), whether it was is not known: a blind spot `NoSeries` on that workload, beside what the projection finds.

### 3.3 `TakeCarePeakReview`

One record per review, built on `RunStatus` (spec 06 §3), owned by its Coach (controller reference). Its name is at most 63 characters.

Spec, immutable after creation:

- `coachRef`: its Coach, in the record's namespace;
- `trigger`: `PeakDeclared`, `BeforePeak`, `AfterPeak` or `OnDemand` (`OnDemand` by default; `PeakDeclared` is the immediate review of new or changed peaks, §7);
- `peaks`: the peak names the review covers; for `BeforePeak` and `AfterPeak`, one; for `PeakDeclared`, 1 to 4; on demand, at most 4, or empty for every future peak of the Coach;
- `level`: the Coach's effective level at creation, or empty on a review made by hand (then the level at start);
- `silent`: never published (status only), for the bench (§13).

The peaks' windows, load and baselines are copied into `status.peaks[]` when the review starts, so that a later change of the Coach's spec does not change what a past review said.

Status, besides `RunStatus`: the Plan (§6). Printer columns: `PHASE`, `TRIGGER`, `PEAK`, `VERDICT`, `FINDINGS`, `GIVES`, `PUBLISHED`, `AGE`, from `status.counts`.

**Waiting.** A `Queued` review that cannot start says why in `status.reason` (`CoachBusy`, `QueueFull`, and, in a version with no runner, before CO3, `NotImplemented`: this version does not run peak reviews yet), written only when it changes. One review runs at a time per Coach.

## 4. The collector

Operator code, no model, in `internal/coach/collect`. It reads **through the connectors** given to the Coach, MCP behind the gateway, on the Coach's own routes, as the Intendant's import and the Mécano's collector do (spec 10 §4, spec 12 §4): the operator's own rights do not grow. It runs at the start of each review, before the agent, within half the review's deadline (the Intendant's reasoning, spec 10 §4), and its result is the Plan's facts and part of the agent's message.

### 4.1 Objects, through the `cluster` connector

| Fact | Object | Field | Tool |
|---|---|---|---|
| Workloads and their pod templates' requests and limits | Deployments, StatefulSets of the scope | `spec.replicas`, the `resources` of `spec.template.spec`, of its `containers[]` and of its sidecars (`initContainers[]` with `restartPolicy: Always`), `spec.template.metadata.labels` | `resources_list`, then `resources_get` |
| Horizontal autoscaling | `HorizontalPodAutoscaler` (`autoscaling/v2`) | `spec.scaleTargetRef`, `minReplicas`, `maxReplicas`, `metrics[]` (resource targets), `behavior`; `status.currentReplicas`, `desiredReplicas`, the conditions `AbleToScale`, `ScalingActive`, `ScalingLimited` | `resources_list`, then `resources_get` |
| Quotas | `ResourceQuota` | `status.hard`, `status.used` (`requests.cpu`, `requests.memory`, `limits.cpu`, `limits.memory`, `pods`, `count/deployments.apps` and the like) | `resources_list`, then `resources_get` |
| Defaults and bounds per pod | `LimitRange` | `spec.limits[]` of type `Container` and `Pod`: `max`, `default`, `defaultRequest` | `resources_list`, then `resources_get` |
| Disruption budgets | `PodDisruptionBudget` (`policy/v1`) | `spec.minAvailable`, `spec.maxUnavailable`, `spec.selector`; `status.disruptionsAllowed`, `expectedPods`, `currentHealthy`, `desiredHealthy` | `resources_list`, then `resources_get`, through the connector's `extraResources` |
| Vertical autoscaling | `VerticalPodAutoscaler` (`autoscaling.k8s.io/v1`) | `spec.targetRef`; `spec.updatePolicy.updateMode`; `spec.resourcePolicy.containerPolicies[]`: `containerName`, `mode`, `minAllowed`, `maxAllowed`, `controlledResources`, `controlledValues`; `status.recommendation.containerRecommendations[]`: `containerName`, `target`, `lowerBound`, `upperBound`, `uncappedTarget` | `resources_list`, then `resources_get`, through the connector's `extraResources` |
| Node autoscaling (Karpenter) | `NodePool` (`karpenter.sh/v1`), cluster-scoped | `spec.limits` (`cpu`, `memory`, `nodes`), `spec.replicas`; `status.resources` (`cpu`, `memory`), `status.nodes` | `resources_list`, on the `readNodePools` opt-in (§14) |

It lists each kind for its names, then gets each object by name, at most 2,000 per review, a number its namespaces share: each may use an equal part, and what the smaller ones leave goes to the larger ones. A kind of a namespace that does not fit is not read at all, a blind spot `AnswerCut`, never a part taken for the whole. The pinned server (kubernetes-mcp-server v0.0.67) answers a list as a table of columns, with no field above, and gives an object whole or not at all. Of an object the collector keeps the fields above, nothing else.

**A workload's answer carries its literal environment values.** The whole object comes back, its pod template with it: these values pass through the gateway and the operator's memory, and are dropped when the answer is decoded, into types that name the kept fields only. They are never kept, logged, put in an error or a status, nor shown to the agent, and neither is any other field the collector does not keep, nor the text of a server's error. A test plants a value and looks for it in the result, the errors and the logs.

The answers are parsed strictly against the pinned server's shapes: an answer of another shape, a kept field that is missing where required, of the wrong type or with a value outside its list, is a blind spot, never a guess. A field the collector does not keep is ignored, since Kubernetes adds fields within an API version.

- **An answer not understood is not "there are none".** A kind has no object in a namespace only when the list answers the pinned server's empty text and nothing else. Any other answer without a name, one with no content at all included, is `AnswerUnknown`, a list with a `continue` is `AnswerCut`, and a list of names whose gets all answer "not found" is `AnswerUnknown`; one object deleted between its list and its get is no blind spot. A call that fails or is refused is `ConnectorNotReady` for that kind and namespace, except as said below for the kinds read through `extraResources`.
- **What one review reads is bounded.** A quantity is read only when its text is at most 32 characters with an exponent of at most two digits, since the work of parsing and comparing one grows with its exponent. An object with more than 100 containers, pod template labels, metrics, policies, recommendations, limit items or selector requirements is not read: that is several times what a pod that runs holds. Both are `AnswerUnknown`. The answers of one review are read up to 64 MiB in all, in the scope's order: past it, the rest is `AnswerCut`. Decoding an answer takes many times its size, so the bytes read at once are bounded too: eight calls run together, each up to 256 KiB, and an answer past that is asked for again alone, one at a time, and counted before the next one, a refused one included. The most one review was measured to hold is about 250 MiB, on 20 Deployments of 240,000 environment entries each, answers of about 7.5 MB; a test reviews those and objects of many labels, and fails past 300 MiB. The checks stop when the review's context ends.
- **The operator's MCP client holds two bounds of its own on this endpoint**, whatever the collector asks. It reads at most 8 MiB of one response: an object is at most etcd's 1.5 MiB, and an answer holds it twice, once as escaped text. Past it the call fails, so it is `ConnectorNotReady`, as any call that fails. And it asks for an object only by a name Kubernetes admits, a DNS-1123 subdomain: any other is refused before it is sent.

The pod template's labels are read to match a `PodDisruptionBudget`'s selector, and are not kept in the review. A namespace two of the Coach's cluster connectors serve is read through the first in the spec's order, and is a blind spot `ConnectorNotReady` of the second, since a workload's reference names no cluster.

- **PodDisruptionBudgets** are not in the `kubernetes` add-on's base rules: they are read through the connector's `extraResources` (`{group: policy, resource: poddisruptionbudgets}`), a values choice per connector with no rule change (spec 05). Not listed, they are a blind spot of their layer (`PDBNotListed`).
- **VerticalPodAutoscalers** are read the way PodDisruptionBudgets are: through the connector's `extraResources` (`{group: autoscaling.k8s.io, resource: verticalpodautoscalers}`), a namespaced kind, so the add-on's rules do not change. Not listed, they are a blind spot of the `vertical` layer (`VPANotListed`, §6.4): the review cannot tell whether a request moves at the peak, and says so without changing the verdict (§6.2). A cluster with no VPA leaves them unlisted: listing a kind whose CRD is not installed makes the connector not `Ready` (`ResourcesListable` False, `CRDNotInstalled`, spec 05). The fields above are the `autoscaling.k8s.io/v1` API of VPA 1.8.1 (the version this amendment targets, §5.8); an `updateMode` or `controlledValues` value outside the list §5.8 handles is a blind spot `AnswerUnknown` of that workload's vertical facts, and of the checks on its projection (`H-MAX`, `H-HEAD`, `H-FIX`, `D-ZERO`, `D-NONE`), whose divisor is the CPU request that VPA may move, never a guess. An answer on VPAs that is cut or failed blinds the same checks. No VPA metric is read: kube-state-metrics removed its VPA series in 2.9 and leaves them to a custom-resource configuration the customer may not have.
- **Karpenter's NodePools** are cluster-scoped, so `extraResources`, which renders namespaced Roles, cannot grant them. They are read on a new opt-in of the `kubernetes` add-on, `readNodePools` (off by default), rendered as a ClusterRole with `get`, `list` and `watch` on `nodepools` of `karpenter.sh`, as `readNodes` is for nodes (spec 12 §4). Of a NodePool the collector keeps its name, its limits, its usage, its node count and whether it is static (`spec.replicas`); never its requirements, taints or node class. The add-on's read probe checks the NodePool kind on this opt-in as it checks `extraResources` (spec 05), so the opt-in is for clusters that run Karpenter. Without it, no NodePool is read (§5.5).
- **Pods are not read.** The pod template carries what the scheduler sees; the running pods' usage comes from Prometheus (§4.2). The collector so never sees a running pod; the environment values it does receive are the pod templates', handled as said above.
- **Nodes and DaemonSets are not read through the cluster connector**: node capacity (CPU, memory and pods), what every pod already placed on a node requests (DaemonSets' pods included), the pods placed per node and each node's pod address range come from kube-state-metrics (`Q-NALLOC`, `Q-NREQ`, `Q-NPODS`, `Q-NCIDR`, §4.2), so the `readNodes` opt-in (spec 12 §4) is not needed.
- **The cluster autoscaler** is read through its own metrics in the customer's Prometheus (`Q-CAS`, §4.2), never through its status ConfigMap (§5.5).

### 4.2 Series, through the `metrics` connector

The collector calls one tool of the `metrics` connector, the **instant** query (`execute_query` in mcp-prometheus v0.17.0), with queries **rendered from a fixed, versioned catalogue**, `internal/coach/collect/queries.yaml`, golden-tested. It never calls the range query tool. The agent never writes a query (§9), and no query is ever free text from a spec.

**Why instant queries only.** The pinned add-on cuts an answer at 50,000 characters, with no paging (spec 10 §4). A range answer, one point per step for every pod of a namespace, is far past that on any real namespace, and every cut answer would be a blind spot: the Coach would be blind exactly where it is needed. So each query is evaluated **once, at an instant** (the tool's `time`), and folds its window in PromQL with a **subquery** (`<expr>[<window>:<resolution>]`) under `max_over_time`, `sum_over_time` or `count_over_time`. Each answer holds **one value per workload or per container** of one namespace, never a series of points.

**What is substituted.** Only these, each checked against its pattern before rendering and again by the gateway (§11):

- `<ns>`: a namespace of the Coach's scope, one per query (the collector queries one namespace at a time);
- `<w>`: a window's length in whole minutes, from 1 to 10,080 (7 days), by the pattern `^([1-9][0-9]{0,3}|100[0-7][0-9]|10080)m$`, which holds the 7-day bound itself;
- `<r>`: the subquery's resolution, `1m` for a window up to 48 hours and `5m` beyond (a 7-day window is 2,016 steps inside Prometheus, and still one value out);
- `time`: the window's end for a window's facts, or the review's start for the facts of now, the same instant for every query of a review so that two passes on the same data read the same values.

No workload name, container name or metric name is substituted: results are keyed by the labels the queries group by.

The catalogue reads stable series only: kube-state-metrics 2.20 (the version the demo's prometheus-community chart 29.37.0 bundles) marks the series below `STABLE`, and the cAdvisor series are the kubelet's. No series comes from node-exporter. `Q-NCIDR` reads `kube_node_info`'s `pod_cidr` label (`STABLE`), not `kube_node_spec_pod_cidrs` (`EXPERIMENTAL`). The one exception is `Q-CAS`: the cluster autoscaler's own series, documented in its "Cluster Autoscaler Monitoring" page with no stability level. They are read only for the bounds below, their names are golden-tested against the version this amendment targets (1.36), and a cluster whose Prometheus does not scrape the autoscaler gives no answer, which is the case `NodeAutoscalingUnknown` already covers (§5.5). The per-node-group series exist only when the autoscaler runs with `--emit-per-nodegroup-metrics`; without them the cluster-wide series still count.

| Id | Evaluated at | One value per | What | Used by |
|---|---|---|---|---|
| `Q-CPU` | a window's end | workload | the highest 5-minute CPU rate of the workload's pods, summed, over the window | the projection, `U-*`, `N-*` |
| `Q-CPUC` | a window's end | container of a workload | the highest 5-minute CPU rate of one container over the window | `U-REQ`, `U-LIM` |
| `Q-MEM` | a window's end | container of a workload | the highest working set of one container over the window | the projection, `P-MEM`, `U-LIM`, `R-LIM` |
| `Q-REP` | a window's end | workload | the highest count of its `Running` pods over the window | `ProjectionByReplicas` |
| `Q-THR` | a window's end | container of a workload | the highest share of throttled CFS periods over 5 minutes | `P-THR`, `BaselineSaturated` |
| `Q-OOM` | a window's end | container of a workload | ended `OOMKilled` and restarted within the window | `P-OOM` |
| `Q-REQ`, `Q-LIM` | a window's end, and the review's start | container of a workload, per resource | requests, limits, as running | `P-MEM`, `U-*` |
| `Q-HPA` | a window's end | HPA | the number of resolution steps at which `currentReplicas` was at `maxReplicas` | `P-HPA`, `BaselineSaturated` |
| `Q-QUO` | a window's end | quota and resource | the highest `used / hard` over the window | `P-QUO` |
| `Q-PEND` | a window's end | workload | the longest a single pod stayed `Pending`, in resolution steps | `P-PEND`, `BaselineSaturated` |
| `Q-NALLOC` | the review's start | node and resource | allocatable CPU, memory and pods | `N-CAP`, `N-HEAD`, `N-FIT` |
| `Q-NREQ` | the review's start | node and resource | the requests of every pod placed on the node and `Running` or `Pending`, all namespaces | `N-CAP`, `N-HEAD` |
| `Q-NPODS` | the review's start | node, and whether on the host's network | the count of pods placed on the node and `Running` or `Pending`, all namespaces | `N-CAP`, `N-HEAD` on pods |
| `Q-NCIDR` | the review's start | node | the size of the node's pod address range (`pod_cidr`), or none; the collector keeps the size only, never the range | `N-CAP` on pods, `N-ADDR`, `PodIPsNotRead` |
| `Q-CAS` | the review's start | series | the cluster autoscaler's bounds and current size: maximum cores and bytes, current cores and bytes, its maximum of nodes (the node groups' summed maximum, lowered to `--max-nodes-total`) and its nodes per state, and per node group its maximum and target node counts where it emits them | `N-CAP`, `N-HEAD`, `N-AUTO` |
| `Q-DATA` | a window's end | namespace | how many samples of the scope the window holds | `NoDataInWindow` |

The shapes, which fix the form of every query (the exact text is the catalogue's, golden-tested, and the gateway's rule is compiled from it, §11). `$J` maps each pod of `<ns>` to its workload, a Deployment through its ReplicaSet or a StatefulSet, with a `kind` label, and stands in parentheses wherever a shape uses it, since `*` binds tighter than its `or`; `$JW` is every pod that existed in the window, `max_over_time(($J)[<w>:<r>])`:

```promql
# $J
  label_replace(max by (namespace, pod, workload) (
      label_replace(kube_pod_owner{namespace="<ns>", owner_kind="ReplicaSet"}, "replicaset", "$1", "owner_name", "(.+)")
    * on (namespace, replicaset) group_left (workload)
      max by (namespace, replicaset, workload) (
        label_replace(kube_replicaset_owner{namespace="<ns>", owner_kind="Deployment"}, "workload", "$1", "owner_name", "(.+)"))
  ), "kind", "Deployment", "", "")
or
  label_replace(max by (namespace, pod, workload) (
      label_replace(kube_pod_owner{namespace="<ns>", owner_kind="StatefulSet"}, "workload", "$1", "owner_name", "(.+)")
  ), "kind", "StatefulSet", "", "")

# Q-CPU
max_over_time((sum by (namespace, kind, workload) (
  max by (namespace, pod, container, id) (rate(container_cpu_usage_seconds_total{namespace="<ns>", container!="", image!=""}[5m]))
  * on (namespace, pod) group_left (kind, workload) $J))[<w>:<r>])

# Q-CPUC, Q-MEM: the same with max by (namespace, kind, workload, container),
# on rate(container_cpu_usage_seconds_total{...}[5m]) and on container_memory_working_set_bytes{...}

# Q-THR
max_over_time((max by (namespace, kind, workload, container) (
  (rate(container_cpu_cfs_throttled_periods_total{namespace="<ns>", container!=""}[5m])
   / rate(container_cpu_cfs_periods_total{namespace="<ns>", container!=""}[5m]))
  * on (namespace, pod) group_left (kind, workload) $J))[<w>:<r>])

# Q-OOM
max by (namespace, kind, workload, container) (
  max_over_time((
    max by (namespace, pod, container) (kube_pod_container_status_last_terminated_reason{namespace="<ns>", reason="OOMKilled"} == 1)
    and on (namespace, pod, container) (
      max by (namespace, pod, uid, container) (kube_pod_container_status_restarts_total{namespace="<ns>"})
      > max by (namespace, pod, uid, container) (last_over_time(kube_pod_container_status_restarts_total{namespace="<ns>"}[5m] offset <r>))
    ))[<w>:<r>])
  * on (namespace, pod) group_left (kind, workload) $JW)

# Q-HPA
sum_over_time((max by (namespace, horizontalpodautoscaler) (
  kube_horizontalpodautoscaler_status_current_replicas{namespace="<ns>"}
  >= bool kube_horizontalpodautoscaler_spec_max_replicas{namespace="<ns>"}))[<w>:<r>])

# Q-QUO
max_over_time((max by (namespace, resourcequota, resource) (
  kube_resourcequota{namespace="<ns>", type="used"}
  / ignoring (type) kube_resourcequota{namespace="<ns>", type="hard"}))[<w>:<r>])

# Q-PEND
max by (namespace, kind, workload) (sum_over_time(
  (max by (namespace, pod) (kube_pod_status_phase{namespace="<ns>", phase="Pending"} == 1)
   * on (namespace, pod) group_left (kind, workload) $J)[<w>:<r>]))

# Q-NALLOC
max by (node, resource) (kube_node_status_allocatable{resource=~"cpu|memory|pods"})

# Q-NREQ
sum by (node, resource) (
  max by (namespace, pod, container, node, resource) (kube_pod_container_resource_requests{node!="", resource=~"cpu|memory"})
  * on (namespace, pod) group_left ()
  max by (namespace, pod) (kube_pod_status_phase{phase=~"Running|Pending"}))

# Q-DATA
sum by (namespace) (count_over_time(kube_pod_container_resource_requests{namespace="<ns>"}[<w>]))

# Q-NPODS
count by (node, host_network) (
  kube_pod_info{node!=""}
  and on (namespace, pod) (kube_pod_status_phase{phase=~"Running|Pending"} == 1))

# Q-NCIDR
max by (node, pod_cidr) (kube_node_info)

# Q-CAS
{__name__=~"cluster_autoscaler_(cpu_limits_cores|cluster_cpu_current_cores|memory_limits_bytes|cluster_memory_current_bytes|max_nodes_count|nodes_count|node_group_max_count|node_group_target_count)"}
```

`Q-REP` counts `$J` pods `and on (namespace, pod)` the `Running` phase, under `max_over_time`; `Q-REQ` and `Q-LIM` read `kube_pod_container_resource_requests` and `_limits` (`resource=~"cpu|memory"`) through `$J`. Step counts (`Q-HPA`, `Q-PEND`) are turned into minutes by the collector, times the resolution.

- **One value per object, before anything else.** A series may exist twice: two kube-state-metrics, for a few minutes of its own rollout or for good, or two scrapes of one kubelet. The scrape's labels tell them apart, so a join on the "one" side would fail, a sum would double and a count of steps would be split. Each query that joins, sums or counts steps first keeps one value per object, by the object's own labels. `Q-CPU` keeps the cgroup's `id` too: a restarted container is another cgroup, whose rate adds to that of the one before it. `Q-DATA` counts the samples of both, and is only compared with zero.
- **`Q-OOM` reads the reason and the restart together**: at one step at least, the container has more restarts than one step before and `OOMKilled` as its last end. An `OOMKilled` older than the window, followed in it by a restart for another reason, is so not reported. The count before is the last one within 5 minutes, which reaches over a gap between two kube-state-metrics, and is compared by pod `uid`, since a StatefulSet's next pod keeps the name. A restart in the first or the last minute of a window is in it, provided the window ends on a multiple of its resolution; otherwise each edge moves by less than one step. What it cannot see: an end `OOMKilled` followed within the same step by an end for another reason, since only the last one is exposed ("the same step" is the larger of the step and the scrape interval); a kill made in a gap longer than 5 minutes between two kube-state-metrics; and a pod killed before its first scrape. It gives no row either when kube-state-metrics does not expose the series it reads: `P-OOM` cannot tell that from no kill, and names no blind spot for it until the query can say so (CO2b3).
- **Run on a real Prometheus.** `make guard-corpus` runs every query of the catalogue, through the pinned add-on, on the Prometheus of the pinned chart with synthetic samples whose answers are worked out by hand: one, two and successive kube-state-metrics, a rollout, a restarted pod, a Pending one, a kubelet scraped twice, and containers killed for their memory before the window, in it and at its edges.
- **`Q-NPODS` still counts a pod twice** where two kube-state-metrics expose it: its shape above does not keep one value per pod first. It is not in the rule yet; its lot (CO2b3) writes it so before it ships.
- **Terminated pods do not count.** `kube_pod_container_resource_requests` is emitted for pods in every phase; `Q-NREQ` keeps only the pods placed on a node (`node!=""`) whose phase is `Running` or `Pending`, so completed Job pods do not inflate `N-CAP`.
- **Q-NREQ reads requests outside the scope**, summed by node only: no namespace, workload or pod name outside the scope is kept. Node capacity cannot be judged on the scope's requests alone (open question 5).
- **cAdvisor's pod-level rows** (`container=""`) and its pause containers (`image=""`) are filtered out in every query.
- **A missing series is not a healthy one.** The CFS series exist only for containers with a CPU limit: a container with no CPU limit (read from its template) cannot be throttled, while a container with one and no `Q-THR` value is a blind spot `NoSeries`, never "no throttling". The same holds for every check whose series is absent for a workload that runs. A query that answers no row at all where one is expected of any namespace in use (`Q-HPA`, `Q-QUO`, and `Q-REP` for `P-PEND`) is a blind spot `NoSeries` of its past checks too, since "no autoscaler" and "no quota" cannot be told from "not scraped".
- **Bounds.** Every call carries the tool's `limit` (500 series, the rule admitting at most 2,000) and `timeout` (`30s`, the most the rule admits); the pinned server refuses a value of either it cannot parse, where v0.11.11 ignored it. A row is short (the grouping labels and one value): about 300 rows fit in the add-on's 50,000 characters, more than one namespace's containers in the usual case. A cut or timed-out answer is a blind spot `AnswerCut` of the facts it would have given, never a shorter set read as complete. The add-on's answer format (text or JSON, the quoting of label values) is read from recorded answers of v0.17.0 at lot CO2, one fixture per query recorded on the demo before the parser is written, as spec 10 did for `get_rules`: the strict parser depends on it.
- **No recording rules** are needed (ADR 0031 §5): every query reads raw series in place, bounded by its window, its resolution, `limit` and `timeout`. The bench measures the collector's time on the demo and the second ground (§13); a review whose collector passes half its deadline fails, as the Intendant's import does.
- **One review's bounds.** At most 5,376 queries: four peaks over 64 namespaces, 21 each. After 32 that got no answer, or a timeout, it asks no more; nor does it once it holds 50,000 findings and blind spots, about 50 MiB. What is left is a blind spot of each namespace, `AnswerCut`, or the reason of the last call without an answer. The bounds count calls and lines, never time, so the same answers give the same result.
- **When a window is read.** Five minutes after its end or later: the last scrapes and the 5-minute rates over them are in by then. One read earlier is a blind spot (`NoBaselineData`, or `NoDataInWindow` for a past peak). It is widened to whole steps, so that it ends on a multiple of its resolution; one of 7 days that falls between two steps loses its first minutes instead.
- **Retention.** Before a window is read, `Q-DATA` checks that it has samples, in each of up to six equal parts of at least 10 minutes: one value over the whole would hide a gap. A window without them, in one part or in all, is a blind spot `NoDataInWindow` for that peak, `NoBaselineData` for a baseline, naming the window; with some parts there, the rest is still read, and what it shows gave. `Q-CPU` is asked by part too, and shows a workload absent from one. The Prometheus' retention is not read (the add-on's `get_flags` is not called): its effect is what the collector checks.

### 4.3 The Map, through the `map` connector

When a `map` connector is bound, the collector resolves each workload to its Map entry (a `compute` entry whose `kubernetes` source names it, spec 08 §3), reads its `dependsOn` neighbours (`neighbours`, direction `out`), and keys findings by entry. Without a Map, findings are keyed by `<namespace>/<kind>/<name>`, and the dependencies layer is a blind spot `NoMap` (§5.7). Lot CO2b reads the Map: until then every review says `NoMap`, and a Coach with `scope.entities` is reviewed on its whole namespaces.

## 5. Ready for the peak, layer by layer

For each workload in scope and each peak, the collector computes the **projected need** and checks each layer against it. Every rule names its inputs; every finding carries them as evidence (§6.1).

**The projected need**, per workload, is the baseline's use times `loadPercent / 100`:

- **CPU**: the baseline's highest 5-minute rate (`Q-CPU`), summed over the workload's pods, times the load;
- **pods**, the **projected pods**:
  - for a workload whose HPA's CPU target is a pod `Resource` metric on `cpu` with target type `Utilization`: `ceil(projected CPU / (CPU request per pod × target utilization))`, the count the HPA's own formula reaches at that load. This formula holds for that target type only: utilization is the pod's use over the sum of its containers' requests (Kubernetes, "Horizontal Pod Autoscaling");
  - for an HPA with several metrics, one of them that CPU `Utilization` target: the same count, which is then a lower bound of what the HPA reaches, since the HPA takes the highest of its metrics' proposals. Its CPU floor stays safe: a request at the floor's per-pod minimum still lets the CPU metric alone propose no more than `maxReplicas`;
  - for a **fixed workload** (no HPA) whose CPU request no `VerticalPodAutoscaler` moves in an updating mode (§5.8): `ceil(projected CPU / CPU request per pod)`. A VPA in `Initial` is in this case: it sets a request only when a pod is created, and a fixed workload creates no pod at the peak, so its running pods keep today's request, which is the request this count uses. It is the count at which each pod's CPU use stays within its request, that is a target of 100 % of the request (open question 11). This is the count the workload would need, not the replicas it runs, so `H-FIX` compares the two;
  - for every other HPA, that is one with no CPU target, a CPU target of type `AverageValue` (the request plays no part in its scaling, so the formula is undefined), a `ContainerResource` CPU target (utilization is measured against one container's request, so a bound on the pod's sum would be wrong), a memory, custom or external metric alone; and for a workload with a container without a CPU request, one being enough: the baseline's highest count of running pods (`Q-REP`) times the load, rounded up, with the note `ProjectionByReplicas`. An HPA that has a CPU `ContainerResource` or `AverageValue` target beside a pod `Resource` `Utilization` one is projected by replicas too: no bound on the pod's sum is safe against the other target. So is **an HPA with a CPU target on a workload whose CPU request a `VerticalPodAutoscaler` moves** (§5.8): the HPA's utilization is measured against a request that changes during the peak, so its formula has no fixed denominator;
  - for a **fixed workload whose CPU request a `VerticalPodAutoscaler` moves** in an updating mode (§5.8): its `spec.replicas`, since the VPA grows each pod rather than their count; each pod's CPU need is then the projected CPU divided by those replicas, checked against the VPA's bound (`V-MAX`);
- **memory per container**: the baseline's highest working set (`Q-MEM`), unchanged by the load when the workload scales out (an HPA), times the load when it does not (a fixed workload: the same pods carry more).

**Memory, stated.** A container's memory need is its working set; the model never adds memory per pod when an HPA adds pods, and never divides a memory total by the pods. An HPA whose target is memory alone is projected by replicas, like any HPA without a CPU `Utilization` target, and its memory per pod is held at the baseline's highest. A `VerticalPodAutoscaler` that moves memory raises the request toward the projected working set, up to its `maxAllowed` (§5.8). What the linear model leaves out of memory: a working set that grows with the load inside each pod of an HPA (caches, buffers, connection pools sized by traffic), growth over time within the window (a leak, a cache that fills), and the node's own memory pressure beyond the requests the scheduler counts.

The CPU request per pod is today's, read from the template, for the projection. The floor (§6.3, §8) does not hold that request: it turns the projection into the total CPU requests the peak needs, the per-pod minimum they imply and the memory each container needs, so that a request may still go down as long as the capacity at the peak stays.

This model is **linear** and says what it leaves out. Its statement, written in every review's header, in the agent's message and in the published post, is: "CPU and pods follow the declared load; memory per container follows it on a fixed workload and stays as measured when pods are added; a vertical autoscaler raises a request toward the projected use plus its default 15 % margin, within its bounds; node autoscaling counts up to the bounds the cluster shows; pod addresses are counted from each node's pod range, which some network plugins do not use; a review without the node layer says the nodes were not checked; a saturated baseline under-states the need; not modelled: memory that grows with the load inside a pod, pods' and nodes' start time, the HPA's 10 % tolerance, the vertical autoscaler's lag, its memory bump after an out-of-memory kill, its recommender-wide caps and a margin set other than the default, the cloud's capacity, quotas and pod addresses, and dependencies outside the scope". A workload whose baseline was saturated carries the note `BaselineSaturated` (§3.2). Checking a declared load against a watched traffic metric comes with `traffic[]`, after 1.0 (§2).

**Rounding.** Always to the side that finds more: use is rounded up to a millionth of a core, a request to a thousandth as the autoscaler reads it, pods and pods with the margin to the next whole one, percentages up. A float's own noise (one part in a billion) is given back, so that a value exactly at a bound is not taken past it by its last digit, nor a threshold missed by it.

**Severities**: `Gives` (at the projected need, a hard ceiling is crossed: the workload cannot get what it needs), `Tight` (it fits, with less margin than `readiness.headroomPercent`), `Watch` (a weakness that does not bind at this load). For a past peak, the replay's facts are `Gave` (a ceiling was hit during the window) and `WouldHaveGiven` (the window came within the margin).

### 5.1 Past peaks: what gave

For each past peak in the Prometheus' reach, over its window:

| Id | Gave when | Severity |
|---|---|---|
| **P-HPA** | the HPA's `currentReplicas` was at `maxReplicas` for 5 minutes or more in total over the window (`Q-HPA`) | `Gave` |
| **P-QUO** | a quota's `used` reached its `hard` for any of `requests.cpu`, `requests.memory`, `limits.*` or `pods`, or came within 10% (`Q-QUO`) | `Gave`, or `WouldHaveGiven` within 10% |
| **P-PEND** | a pod of the workload stayed `Pending` 5 minutes or more in total over the window (`Q-PEND`) | `Gave` |
| **P-THR** | a container was throttled on more than 25% of its CFS periods (`Q-THR`) | `Gave` |
| **P-OOM** | a container ended `OOMKilled` (`Q-OOM`) | `Gave` |
| **P-MEM** | a container's working set came within 10% of its memory limit (`Q-MEM`, `Q-LIM`) | `WouldHaveGiven` |

- **Thresholds.** A share exactly at its bound counts: 25 % of the periods, 90 % and 100 % of a quota or a memory limit. Steps at the maximum or `Pending` are turned into time by the window's resolution: past 48 hours one step is 5 minutes, and is enough.
- **A quota of zero** gave when something used it; with nothing used, nothing says whether a pod was refused, and it is a blind spot `NoSeries` that names it.
- **What the series name.** A past peak is read from its series alone, today's objects being no evidence of it: findings name the workloads, autoscalers and quotas the series name. A container gone before the window's end shows no limit, so `P-THR` and `P-MEM` are blind on it.

**The observed ratio is not recorded yet.** The replay is meant to record, per workload, the observed CPU ratio of the peak to its own baseline (`Q-CPU` on both windows), as a fact the agent may cite beside the next peak's `loadPercent`. The API has no field for it, so no review says it.

P-HPA, P-THR and P-PEND are also evaluated on each future peak's baseline window, where they give no finding but the note `BaselineSaturated` (§3.2).

### 5.2 Horizontal autoscaling

| Id | Finding when | Severity |
|---|---|---|
| **H-MAX** | the projected pods exceed `maxReplicas` | `Gives` |
| **H-HEAD** | the projected pods times `1 + headroomPercent / 100` exceed `maxReplicas` | `Tight` |
| **H-REQ** | the HPA targets CPU or memory utilization and a container of the workload has no request for that resource: the controller computes no utilization for it (Kubernetes, "Horizontal Pod Autoscaling") | `Gives` |
| **H-ACT** | `ScalingActive` is False now (no metrics) or `AbleToScale` is False | `Gives` |
| **H-FIX** | a fixed workload (no HPA) whose `spec.replicas` are below its projected pods (§5: the count at which each pod stays within its CPU request) | `Tight`; the hard ceiling of a fixed workload, its CPU or memory limit, is `U-LIM`'s |

The time an HPA needs to reach the projected pods (its scale-up policy against the peak's ramp) is not checked in 1.0 (§2). An HPA and a `VerticalPodAutoscaler` on the same resource are `V-HPA` (§5.8). `H-FIX` is not evaluated on a fixed workload whose CPU request a VPA moves in an updating mode: its premise, a fixed request per pod, does not hold, and `V-MAX` takes its place. Under `Initial` it is evaluated as on any fixed workload: the running pods keep today's request (§5); its change, `RaiseReplicas`, adds pods that the VPA creates at their peak request, which `R-QUO` and `N-CAP` count (§5.8).

- **`H-REQ` reads the request the autoscaler sees on the pod**, not the template's alone: a limit stands for a missing request, a `LimitRange` default fills it, a VPA's recommendation sets it, a pod-level request replaces the containers' (except for a `ContainerResource` metric, which reads its own container), and sidecars count, a missing request of theirs being named at `spec.template.spec.initContainers[<name>]`. With pod-level resources, one they leave out takes the sum of the containers that request it, as Kubernetes' `replica_calculator.go` does: a finding only when none does. Requests that sum to zero are missing ones, each named, since the controller refuses a zero sum the same way; so is a zero request of the container a `ContainerResource` metric reads. A zero request beside one that is not is a request. A VPA counts for the containers it recommends for, never for a sidecar, and `H-REQ` is still given when VPAs are not listed. Only a `Utilization` target reads a request.
- **`H-ACT` holds on a workload scaled to zero** too: one switched off before its peak is worth saying. One condition False is enough. A condition absent or `Unknown`, with neither False, is a blind spot `AnswerUnknown` of `H-ACT` alone, that names the HPA.
- **An HPA that scales another kind** than a Deployment or a StatefulSet is a blind spot `AnswerUnknown` that names the HPA, for the `H-*` checks and `V-HPA`. So is one that names its workload at another version than `apps/v1`, although Kubernetes matches on the group only.

### 5.3 Quotas and limit ranges

| Id | Finding when | Severity |
|---|---|---|
| **R-QUO** | the namespace's quota `hard` is below today's `used` plus what the projected pods add beyond the pods running today (their requests and limits, and their count against `pods`), for an autoscaled and a fixed workload alike. Above a quota the API server refuses the new pods with a 403, and the Deployment stays below its replicas without an error of its own (Kubernetes, "Resource Quotas") | `Gives` |
| **R-HEAD** | the same with the margin | `Tight` |
| **R-LIM** | a `LimitRange` `max` is below the projected need of a container (its projected memory, or the limit `U-LIM`'s change would set) | `Gives` |

Where a `VerticalPodAutoscaler` moves a request (§5.8), "what the projected pods add" counts each pod at its **peak request**, and, in the modes that change running pods, the rise of the pods running today from their request to their peak request too; the limits follow the request in proportion under `controlledValues: RequestsAndLimits`. A pod the VPA evicts to raise its request is created again and checked against the quota like any new pod: one the quota refuses is not recreated, a failure upstream names ("VPA cannot guarantee that pods it evicts … will be successfully recreated"). `R-LIM` also gives when a VPA's `minAllowed` sets a container above the `LimitRange` `max`: the VPA caps its recommendations within limit ranges, except where its own policy conflicts, which it follows, and the range then refuses the pod. Each container's `minAllowed` is compared with the maximum of a `Container` item and with that of a `Pod` one, never their sum with the latter.

### 5.4 Disruption budgets

| Id | Finding when | Severity |
|---|---|---|
| **D-ZERO** | a PDB allows no disruption at the pods the workload will run at the peak, the larger of its replicas today and its projected pods (`minAvailable` at or above that count, or `maxUnavailable: 0`): a node drain before or during the peak (an upgrade, a scale-down of nodes) waits on it | `Tight` |
| **D-NONE** | a workload of two replicas or more in the projection has no PDB: a drain may take its pods together | `Watch` |
| **D-OVER** | two PDBs select the same pods: the eviction API refuses their eviction (Kubernetes, "Disruptions") | `Tight` |

A `D-ZERO` on a workload whose `VerticalPodAutoscaler` is in `Recreate`, `Auto` or `InPlaceOrRecreate` also names the VPA in its facts: the VPA's updater evicts through the eviction API, which the PDB blocks (under `InPlaceOrRecreate`, when it falls back from an in-place resize to eviction, §5.8), so the running pods may not get a higher request before or during the peak.

`D-ZERO`'s facts name the field alone, whichever budget holds it, so that a fact several budgets share is written once.

`D-ZERO` and `D-NONE` count, per peak, the larger of `spec.replicas` and the projected pods, all the workloads a budget selects together. A workload that is not projected counts at its replicas today, and a blind spot says so. They give nothing on a workload at zero replicas that is not projected. The projected pods are the need, even past the autoscaler's `maxReplicas`, which `H-MAX` finds.

### 5.5 Node capacity, pods per node and node autoscaling

| Id | Finding when | Severity |
|---|---|---|
| **N-CAP** | per resource (CPU, memory, pods), the **shortfall** (below) is above zero and the rules below make it a `Gives` | `Gives`; with the blind spot `NodeAutoscalingUnknown` where the rules say so |
| **N-HEAD** | the same with the margin | `Tight` |
| **N-AUTO** | the shortfall is above zero and node autoscaling can cover it, by the rules below | `Watch`, naming the cores, bytes and pods the peak relies on autoscaling for |
| **N-ADDR** | the pods' shortfall comes from the pod ranges alone: counted against allocatable pods only, the pods would fit | `Tight` at most, its facts naming the assumption (below) |
| **N-FIT** | a projected pod's request, at its peak request (§5.8), exceeds the largest allocatable of any node: it can never be placed | `Gives` |

**A layer a Coach can run without.** The node layer (`N-CAP`, `N-HEAD`, `N-FIT`, `N-AUTO`, `N-ADDR`, and their reads: `Q-NALLOC`, `Q-NREQ`, `Q-NPODS` and `Q-NCIDR` over all namespaces, `Q-CAS`, and the NodePools on `readNodePools`) is configuration, not structure: a later deployment may give it to one Coach and not to another, so a review never presumes it is there. When the layer is off or not readable, its checks are not computed and the review declares a blind spot naming them, with the reason of the read that failed from §6.4's closed list: the peak's verdict is then `Unknown` (§6.2), never `Ready`, and a node check is never reported as passed. The other layers, the floor (§6.3) and the rest of the status are computed as they are.

**The shortfall** per resource is what the scope's projected pods add beyond its pods running today (requests at the peak request, §5.8; one pod each against `pods`), plus what is already placed on the nodes (`Q-NREQ`, `Q-NPODS`), less the nodes' capacity. **The nodes' capacity** per resource is the sum of their allocatable (`Q-NALLOC`). For pods, each node counts for the smaller of its allocatable pods and, for pods off the host's network, the addresses of its pod range (`Q-NCIDR`); pods on the host's network (`Q-NPODS`, `host_network="true"`) take no address from it. A node's allocatable pods is its kubelet's maximum, 110 by default, and where a cloud network plugin sets that maximum from its own address limits, those limits show there.

**Pod addresses, and the assumption behind them.** A node's `spec.podCIDR` is "the pod IP range assigned to the node" (Kubernetes API, `Node`); whether pods take their addresses from it is the network plugin's choice. The CNI `host-local` allocator does, and keeps the range's network address, its gateway (`.1`) and its broadcast address out of the pool, so the Coach counts the range's size less 3. Calico's own IPAM does not ("Calico IPAM does not use the Kubernetes node CIDR allocations"), it hands out blocks of its own pools; Cilium's default `cluster-pool` mode allocates from its own pool too, and only its `kubernetes` mode uses the node's range. The Coach cannot tell which plugin runs, so it **assumes** that pods take their addresses from the node's range, and never lets that assumption alone make a peak `NotReady`: a pods shortfall that disappears when counted against allocatable pods only is `N-ADDR`, `Tight` at most, whose facts say "assumes pod addresses from each node's pod range (host-local allocation)". A node with no pod range (a cloud network plugin that gives pods addresses from the cloud's subnets) gives the blind spot `PodIPsNotRead`, naming the nodes: the subnets' free addresses and the plugin's per-node limits are in the cloud (ADR 0018). A pod range in IPv6 never binds before allocatable pods and is not counted. The range itself is never kept in a fact, the status, the message or the post: only its size.

**Node autoscaling's room**, per resource, and whether a node can be added, from what the cluster shows:

- **Karpenter**: per `NodePool` read (`readNodePools`, §4.1), its `spec.limits` less its `status.resources` for CPU and memory. A NodePool **can add a node** unless it is static (`spec.replicas`), its `status.nodes` has reached its `limits.nodes`, or its CPU or memory room is zero. A NodePool with no limit on CPU or memory has no bound the cluster shows on that resource: its room there is the cloud's (`unbounded` below). Upstream warns that its limit checks are eventually consistent and may overrun during a fast scale-out: the Coach counts the limit, never the overrun. A NodePool's limits give no pods: a new node's maximum pods is not in the NodePool.
- **The cluster autoscaler** (`Q-CAS`): its **node room**, where the per-node-group series are present (`--emit-per-nodegroup-metrics`), is the sum over its node groups of `node_group_max_count` less `node_group_target_count`; when `max_nodes_count` (below) is lower than the groups' summed maximum, `--max-nodes-total` is set, which the autoscaler checks against the cluster's ready nodes (`core/static_autoscaler.go`, line 545), and the room is also held to `max_nodes_count` less `nodes_count{state="ready"}`. Without the per-node-group series, the node room is `cluster_autoscaler_max_nodes_count` less the sum of `cluster_autoscaler_nodes_count` over all its `state` values (`ready`, `unready`, `notStarted`, `suspended`, `unregistered`, `longUnregistered`). `max_nodes_count` is the sum of every existing node group's maximum, lowered to `--max-nodes-total` when that flag is set, and is emitted without `--emit-per-nodegroup-metrics` (cluster autoscaler 1.36.2, `core/static_autoscaler.go`); `nodes_count` counts every node of the cluster, nodes in no node group included (`clusterstate/clusterstate.go`, lines 750–765 at that tag), while `max_nodes_count` sums the groups only. That cluster-wide room is never over-counted, but nodes outside the groups under-count it: a cluster-wide node room at or below zero does not say that no node can be added, so it keeps `NodeAutoscalingUnknown` (rule 2 below does not apply to it), and its fact says that nodes outside the node groups may hold the places it counts. It **can add a node** when its node room is above zero. Its CPU room is `cpu_limits_cores{direction="maximum"}` less `cluster_cpu_current_cores`, its memory room `memory_limits_bytes{direction="maximum"}` less `cluster_memory_current_bytes`. A CPU maximum of 320,000 cores (the default of `--cores-total`), or a memory maximum at or above 6.4 × 10^15 bytes (the default of `--memory-total`, 6,400,000 gigabytes, whatever the gigabyte's size), is **unbounded**: the series are read, but the bound is not the cluster's. The per-node-group series, when present, also name each group's room in the facts.
- **Neither read** (no Karpenter, no opt-in, no autoscaler series): no node can be added that the Coach knows of.

**The rules**, per resource, for a shortfall above zero, with the room summed across NodePools and the cluster autoscaler:

1. **No autoscaler read**: `N-CAP` `Gives` with `NodeAutoscalingUnknown`, as before this amendment: autoscaling may cover it, and the review says so rather than claiming it does not.
2. **Autoscalers read, and no node can be added** by any of them: `N-CAP` `Gives`, without `NodeAutoscalingUnknown`; with it when the cluster autoscaler's room at or below zero comes from its cluster-wide series (above).
3. **CPU or memory, a node can be added, and the room is bounded**: beyond the room, `N-CAP` `Gives` without the blind spot; within it, `N-AUTO`.
4. **CPU or memory, a node can be added, and some room is unbounded**: `N-AUTO` with `NodeAutoscalingUnknown`: the bound is the cloud's.
5. **Pods, a node can be added**: `N-AUTO` with `NodeAutoscalingUnknown`: new nodes bring pod slots, how many is not in what the Coach reads. Only rule 2 makes a pods shortfall `Gives` once an autoscaler is read. A pods shortfall that comes from the ranges alone is `N-ADDR` (above) whatever the rule.

An `N-AUTO` that carries `NodeAutoscalingUnknown` (rules 4 and 5) makes the peak's verdict `Unknown`, not `Ready` (§6.2): the room it relies on is the cloud's, and the cluster does not show whether it is enough. Only rule 3, within a bounded room, gives an `N-AUTO` that leaves the verdict `Ready`, with its `Watch` named. An `N-CAP` stays a `Gives`, with or without the blind spot. `N-HEAD` follows the same rules with the margin, `Tight` where `N-CAP` would give. The room is summed: which pool a pod can land on (requirements, taints, instance types) is not read, so the room is an upper bound, and a need beyond it gives whatever the pools; a need within it is a reliance the review names, never "ready" on its own: the nodes' start time, which pool fits the pods, and the cloud's capacity and quotas are said in the model's statement (§5).

The status ConfigMap of the cluster autoscaler is not read. A Role can grant `get` on that one ConfigMap by name (`resourceNames`), but it would be a new right in `kube-system`, a namespace no Coach reads otherwise, while the metrics need no right at all; and the ConfigMap's content is a report written for people, not a stable format.

### 5.6 Requests against use

| Id | Finding when | Severity |
|---|---|---|
| **U-REQ** | a container's projected CPU use per pod exceeds its request by more than half: the scheduler places more pods per node than the nodes can run at the peak | `Tight` |
| **U-LIM** | a container's projected CPU use per pod reaches its CPU limit (throttling at the peak), or its memory per pod comes within 10% of its memory limit (`OOMKilled` at the peak) | `Gives` |

Where a `VerticalPodAutoscaler` moves a resource in an updating mode (§5.8), `U-REQ` is not evaluated on it: the request follows the use, and where it cannot, `V-MAX` says so. `U-LIM` reads the limit the container will have at its peak request: in proportion to it under `RequestsAndLimits`, today's under `RequestsOnly`. Under `Initial`, the running pods keep today's request and limit: `U-REQ` and `U-LIM` read them for those pods as for a workload without a VPA, and the pods the projection adds are read at their peak request and its limit, as in an updating mode.

### 5.7 Dependencies

With a Map, each workload's `dependsOn` entries are checked:

- an entry whose workloads are in the scope is checked like any workload, and a finding there names the dependent entries too;
- an entry in the cluster but outside the scope is a blind spot `DependencyOutOfScope`, naming it;
- an `external` entry, a managed data store or a cloud network element (a load balancer's quota, a managed database's connection limit) is a blind spot `DependencyNotRead`: those limits belong to grounds the Coach does not read in 1.0 (ADR 0018). The review names each one, so that the team checks it by hand.

A data store's connection limit against the projected pods times each pod's pool is the classic peak failure, and it needs a configuration value the Coach does not read (state, not data, ADR 0014 §5). It is the open question 10.

### 5.8 Vertical autoscaling

The product owner's decision (§2) brings the `VerticalPodAutoscaler` into the model. The amendment targets **VPA 1.8.1** (the autoscaler repository's latest release when it was written; TakeCare installs no VPA and pins none: the customer's VPA is theirs, and the Coach reads the `autoscaling.k8s.io/v1` API, which 1.x keeps). In-place resizing, which two modes use, is stable in Kubernetes 1.35; the demo runs 1.36.

**Which requests a VPA moves.** A VPA targets one workload (`spec.targetRef`), a Deployment or a StatefulSet found by its kind alone, whatever the `apiVersion` says, as VPA 1.8.1 finds it. One that targets another kind is a blind spot `AnswerUnknown` that names the VPA, for the `V-*` checks. It **moves** a resource of a container when its `updateMode` is not `Off`, the container's policy (`containerPolicies[]`: the first whose `containerName` is its own, else the last one for `*`, as VPA 1.8.1 picks it) is not `mode: Off`, and the resource is in its `controlledResources` (`[cpu, memory]` by default). What the projection reads, per update mode:

| `updateMode` | What it does (VPA 1.8.1 API) | What the projection takes at the peak |
|---|---|---|
| `Off` | recommends only; never changes a pod | today's requests; the recommendation is a fact the agent may cite |
| `Initial` | sets the requests when a pod is created, never after | the peak request for the pods the projection adds; today's requests for the pods running today |
| `Recreate` (the default) | sets them at creation and evicts a running pod to change them | the peak request for every pod |
| `Auto` | deprecated upstream; today the same as `Recreate` | as `Recreate`, with the note `VPAAutoDeprecated` |
| `InPlaceOrRecreate` | resizes a running pod in place, and evicts it when the resize is infeasible or deferred too long (GA in VPA 1.6) | the peak request for every pod |
| `InPlace` | resizes in place only, behind the VPA's `InPlace` feature gate (alpha since 1.7) | the peak request for every pod |

**Updating modes.** In this spec an **updating mode** is one of the four that change the requests of running pods: `Recreate`, `Auto`, `InPlaceOrRecreate` and `InPlace`. `Off` changes nothing, and `Initial` changes only the pods created after it: a VPA in `Initial` moves the requests of new pods and leaves the running ones as they are (§5, §5.2, §5.6 say what that means for a fixed workload).

**The peak request** of a moved resource of a container is the VPA's recommendation followed to the projected need, within the VPA's bounds: the larger of today's `target` (which already carries the margin) and [the container's projected need (its projected CPU use per pod, §5.6's figure, or its projected working set, §5) **plus the recommender's default safety margin of 15 %**] (`--recommendation-margin-fraction`, 0.15 by default, "fraction of usage added as the safety margin to the recommended request", VPA `docs/flags.md`): the margin applies to the projected need only. That larger value is then raised to `minAllowed` and capped at `maxAllowed` where they are set, and capped at the container's `LimitRange` `max` unless `minAllowed` is above it (the VPA keeps its recommendation within limit ranges, upstream "Limits control"; `R-LIM` covers the conflict, §5.3). `R-QUO`, `N-CAP`, `N-FIT` and `R-LIM` count it (§5.3, §5.5). Three things the Coach cannot see keep it an estimate, and the model's statement names them: a margin the customer set other than the default; the memory bump after an out-of-memory kill (`--oom-bump-up-ratio`, 1.2 by default, at least `--oom-min-bump-up-bytes`, 100 MiB); and the recommender-wide caps (`--container-recommendation-max-allowed-cpu` and `-memory`), which a VPA's own `maxAllowed` overrides and which may hold a request below what the Coach projects. A VPA with no recommendation yet (`status.recommendation` empty) moves nothing: today's requests, and the fact says so. Under `controlledValues: RequestsAndLimits` (the default) the limit keeps its ratio to the request; under `RequestsOnly` it stays as it is. How fast the recommender follows the load (its history's decay) is not modelled: the statement says so (§5).

| Id | Finding when | Severity |
|---|---|---|
| **V-MAX** | a moved resource's projected need is above the VPA's `maxAllowed` for that container, or above the `LimitRange` `max` that caps it: the VPA stops there, and the container runs above its request at the peak | `Tight`; the hard ceiling that follows, the limit kept at that request, is `U-LIM`'s |
| **V-HPA** | a VPA moves a resource on which an HPA of the same workload scales (a `Resource` or `ContainerResource` metric on CPU or memory): upstream says the two "should not be used" on the same resource, since each acts on what the other measures | `Tight`. When the shared resource is CPU, the workload is projected by replicas (note `ProjectionByReplicas`, §5) and gets no floor line. When it is memory only (a VPA moving memory, an HPA with a memory target beside a CPU `Utilization` target), the CPU projection and the CPU floor hold: the VPA leaves the CPU request where it is, and the CPU metric alone still proposes no more than the HPA's formula (§5) |
| **V-MULTI** | two VPAs target the same workload: upstream calls it "undefined behavior" | `Tight`; the workload's requests are taken as today's, and its vertical facts are not computed |

A VPA and an HPA on **different** resources (the VPA on memory, the HPA on CPU) is the combination upstream documents; it is no finding, and the HPA's CPU projection holds. An HPA on a custom or external metric beside a VPA is projected by replicas already (§5), and upstream allows it.

`V-HPA` and `R-LIM` hold for a VPA that has no recommendation yet: both are faults of the configuration that bite at the first one, while "moves nothing" is about the projection. `V-MULTI` counts only the VPAs that are not `Off`: upstream's admission controller skips one in `Off`, and tools create one per workload to read its recommendation. With two or more, `R-LIM`, `V-MAX` and `V-HPA` are not computed on that workload: a blind spot `AnswerUnknown` names it, for these checks. A VPA moves no request of an init container, sidecars included (VPA 1.8.1 goes through the pod's `containers` only).

**Changes.** `V-MAX` proposes `RaiseVPAMax`: the VPA's `spec.resourcePolicy.containerPolicies[<container>].maxAllowed.<resource>`, from today's value to the projected need plus the margin, rounded up, `reversible` like every change (§6.3). A `V-MAX` capped by a `LimitRange` proposes nothing in 1.0 (`RaiseLimitRange` is deferred, §2), and its text names the range. `V-HPA` and `V-MULTI` propose nothing: the fix is a choice of design (upstream's own advice is a VPA on memory only beside an HPA on CPU), and their text says what to look at.

**Past peaks.** No VPA history is read (no VPA series, §4.1): what a VPA did at a past peak shows in the requests as they ran (`Q-REQ`, `Q-LIM` at the window's end), which the replay already reads.

**The floor** of a workload with a VPA (§6.3, §8): a VPA in `Off`, or one that moves only resources no HPA of the workload scales on, leaves the floor line as it is. A fixed workload whose CPU request a VPA moves keeps its line: its projected pods are its `spec.replicas` (§5), so `minPods` is that count, `cpuRequests` the projected CPU and `cpuRequestPerPodMin` their quotient. An HPA with a CPU target on a workload whose CPU request a VPA moves is projected by replicas, so the workload gets no line and is listed in `floorIncomplete` with reason `ProjectionByReplicas`: the floor contract names that case (§8, Lapses; ADR 0035). An HPA with a CPU `Utilization` target and a memory target, beside a VPA that moves memory only, keeps its CPU floor line (`V-HPA` on memory, above), as the contract's multi-metric rule says; its `containers[].memory` is the projected working set, as for any HPA.

## 6. The Plan: the review's status

### 6.1 Findings

`status.findings[]`, at most 100, sorted by severity, peak and workload, the rest counted in `status.counts.findingsOmitted`. A finding is machine-shaped, built by the collector:

```yaml
status:
  peaks:
    - { name: winter-sales, start: "...", end: "...", loadPercent: 300, baseline: "2026-12-24T07:00:00Z/2026-12-24T22:00:00Z" }   # a review of 2026-12-26
  findings:
    - id: H-MAX/winter-sales/shop/Deployment/checkout-api   # stable across reviews
      check: H-MAX
      layer: autoscaling              # past, autoscaling, vertical, quota, disruption, nodes, requests, dependencies
      peak: winter-sales
      severity: Gives
      entity: compute/checkout-api    # the Map key; empty without a Map
      object: { group: autoscaling, kind: HorizontalPodAutoscaler, namespace: shop, name: checkout-api }
      facts:                          # numbers, each with its query or field
        - { name: projectedPods, value: "14", from: Q-CPU }
        - { name: maxReplicas, value: "8", from: spec.maxReplicas }
      text: ""                        # the agent's reading, at most 512 characters (§9)
```

- `check` and `layer` come from §5's closed lists; `facts[].name` from a closed list per check; values are numbers written as strings in canonical units (cores, bytes, pods, seconds), a quantity too large for them as Kubernetes writes it, or an object's name.
- **`facts[].from`** is a query or a field, of the finding's object, of its workload (`spec.replicas`, `spec.template.spec...`), or of the VPA the facts name (`verticalPodAutoscaler`: `D-ZERO` and `R-LIM`). A field of another object of the finding's kind starts with it: `LimitRange/<name>: spec.limits[...]`.
- **Several objects that give the same finding on a workload are one finding**: its object is the first by name, its facts are those of all; a fact they share is written once, the others side by side.
- **At most 20 facts**: past it, the first fact counts them all (`H-REQ` always starts with that count; the facts of several objects start with `factsOmitted`, how many there are in all), and facts that go together, a budget's or a bound and its maximum, are kept or left out together. A finding that loses its facts to the byte cap (§6.3) keeps one: that first count when it has it, else `factsOmitted`, how many it had, `from` the first one's field.
- **Past 100 findings**, each namespace keeps at least its worst one, then its first that a change closes (§6.3), then the worst of all are kept.
- **Finding ids** are `<check>/<peak>/<namespace>/<kind>/<name>`, stable across reviews, so that "new since the last review" is a comparison of sets (§10).
- `text`, here and on a change (§6.3), and the `summary` of a peak (§6.2) are the only free text, written by the agent, bounded and governed by the Doc's rule: the status holds the agent's answer; `captureContent` (ADR 0006) still governs spans and logs.

### 6.2 Verdicts

`status.verdicts[]`, one per future peak (a past peak has none): `Ready` (no `Gives`, no `Tight`), `AtRisk` (a `Tight`, no `Gives`), `NotReady` (a `Gives`), or `Unknown` (a blind spot on a layer whose check could have given `Gives`). `Unknown` is never folded into `Ready`. Two blind spots leave the verdict as it is, like `DependencyNotRead`: `VPANotListed`, a values choice (no VPA list was given to the connector, so whether a request moves is not known; the how-to asks a cluster that runs VPAs to list them), and `PodIPsNotRead`, what the cluster cannot show (pod addresses from the cloud's subnets, ADR 0018); otherwise every review of a cluster without either would stay `Unknown` for good, a verdict that says nothing (open question 13). Both are in the review and the post, by name, and a `Ready` verdict is never shown without them on the same line. `NodeAutoscalingUnknown` is not one of them: an `N-AUTO` that carries it (§5.5, rules 4 and 5: node autoscaling's room unbounded, that is the cloud's, or a pods shortfall a new node may cover) makes the verdict `Unknown`, not `Ready`. That is the common case of a peak that needs more nodes on a cluster autoscaler left on its default `--cores-total`, or on a NodePool without limits. Only an `N-AUTO` within a bounded room (rule 3) is a `Watch` that leaves a verdict `Ready`. The verdict is the collector's, never the agent's.

`verdicts[].summary`, at most 1,024 characters, is the agent's summary of that peak (§9), handled as §6.1's `text` is; it is empty when the answer gave none or did not parse, and the verdict does not depend on it.

### 6.3 Proposed changes and the floor

`status.plan.changes[]`, at most 50: the change that would close one or more findings, computed by the collector, never by the agent. At `Apprentice` they stay in the status (spec 06 §5, invariant 4): a person applies them in Git, as an Apprentice's proposals are.

```yaml
  plan:
    changes:
      - id: c-1
        kind: RaiseHPAMax             # RaiseHPAMax, RaiseReplicas, RaiseQuota, RaiseRequest, RaiseLimit, RaiseVPAMax, AddNodeCapacity, AddPDB
        closes: [H-MAX/winter-sales/shop/Deployment/checkout-api]
        target: { group: autoscaling, kind: HorizontalPodAutoscaler, namespace: shop, name: checkout-api }
        field: spec.maxReplicas
        from: "8"
        to: "17"                      # projected pods with the margin, rounded up
        window: { from: "2027-01-07T06:00:00Z", to: "2027-01-07T22:00:00Z" }   # when it must hold; empty when lasting
        class: reversible             # spec 14 §3.8
        text: ""                      # the agent's reason, at most 512 characters
    floor:
      - peak: winter-sales
        workload: { namespace: shop, kind: Deployment, name: checkout-api }
        entity: compute/checkout-api  # the Map key; empty without a Map
        window: { from: "2027-01-07T06:00:00Z", to: "2027-01-07T22:00:00Z" }   # start − warmup to end
        # minPods: fixed workloads only; checkout-api's HPA has a pod Resource CPU Utilization target of 70 %
        cpuRequests: "7"              # projected CPU 4.9 cores / 0.70: the total CPU requests the peak needs
        cpuRequestPerPodMin: 875m     # cpuRequests / maxReplicas (8, as the review read it)
        containers:
          - { name: app, memory: 410Mi }   # the projected working set, without margin
    floorIncomplete:
      - peak: winter-sales
        workload: { namespace: shop, kind: Deployment, name: cart-api }
        window: { from: "2027-01-07T06:00:00Z", to: "2027-01-07T22:00:00Z" }
        reason: ProjectionBlind       # NotReviewed, PeakChanged, ProjectionBlind, FloorTooLarge, ProjectionByReplicas
```

- **`closes` never names a finding that was cut**: the findings are cut first, from the end of the list, the least severe, then the changes are computed from those kept, and a change left with nothing to close is counted in `changesOmitted`. Past the byte cap below, the lists are cut from their end in this order: notes, changes, blind spots, findings, each namespace keeping its worst finding, its first that a change closes, that change and its first blind spot (past 50 namespaces, the lists' own bounds come first: 50 changes, so some namespaces have none, and 100 findings, the worst of each before any that a change closes); then the findings that hold the most facts lose them but for one that counts them (§6.1); only then are these cut too, in the same order, the blind spots of one peak after the others. A cut finding leaves the `closes` that named it. Verdicts and counts are computed before any cut.
- **No change without its value**: until the changes that raise a value are computed (lot CO2b2b), `H-REQ` proposes no `RaiseRequest`, and the one change is `AddPDB` (from `D-NONE`), a budget named after the workload with `spec.maxUnavailable: 1`, which lasts and so closes the finding at every peak. Each workload has its own: when a Deployment and a StatefulSet of a namespace share a name, the second one's budget is named `<name>-<kind>`, in lower case, shortened and ended with a digest when that name is taken or passes 253 characters.
- **Values** follow from the rules: `to` is the projected need plus the margin, rounded up; a quota's `to` adds what the projected pods add; `RaiseReplicas` (from `H-FIX`) sets a fixed workload's `spec.replicas` to its projected pods plus the margin. `RaiseVPAMax` (from `V-MAX`) sets a VPA's `maxAllowed` for one container and resource to the projected need plus the margin (§5.8). `AddNodeCapacity` says how many cores, bytes and pods are missing beyond the room node autoscaling has left, and names the NodePool or the cluster autoscaler's bound that stops it when one does, never a node type or count: the node's shape and its price are the Nutri's and the team's. A finding with no change kind in 1.0 (`R-LIM`, `D-ZERO`, `D-OVER`, `H-ACT`, `V-HPA`, `V-MULTI`, `N-AUTO`, `N-ADDR`, and `V-MAX` when a `LimitRange` caps it) has none, and its text says what to look at.
- **Every change is `reversible`** (a setting raised through Git, spec 14 §3.8). The Coach never proposes a deletion, a scale down, a restart or the lowering of a protection.
- **The floor** is, per workload and per future peak, the capacity the peak needs from `start − warmup` (the peak's preparation) to `end`, without the margin, in Kubernetes quantities (`875m`, `410Mi`), as both roles read them in manifests. It is a capacity, not today's settings: a request may go down as long as the capacity stays, which is what lets the Nutri still question an oversized request on a workload a Coach covers. Its line shape and what it bounds are the contract of §8:
  - `cpuRequests`, the total CPU requests the peak needs: the projected CPU divided by the HPA's target utilization for an HPA whose CPU target is a pod `Resource` `Utilization` target, alone or beside other metrics (the HPA keeps each pod's use at its target, so the requests must cover the use divided by the target), divided by 1.0 for a fixed workload (open question 11);
  - `cpuRequestPerPodMin`, the per-pod minimum it implies: `cpuRequests / maxReplicas` for an HPA (the `maxReplicas` the review read), `cpuRequests / minPods` for a fixed workload. A request at or above it lets the HPA reach the need within its `maxReplicas`; one below it makes the HPA want more pods than its maximum, which is `H-MAX` at the peak;
  - `minPods`, for fixed workloads only: the projected pods (§5);
  - `containers[]`, per container, `memory`: the projected working set without margin (§5: the baseline's highest for an HPA, times the load for a fixed workload). Memory is per container because an HPA's added pods do not lower each pod's working set: a total divided by the pods would under-state it.
- **Workloads projected by replicas** (an HPA whose CPU target is not a pod `Resource` `Utilization` target: on memory, on a custom or external metric, an `AverageValue` or a `ContainerResource` CPU target; or an HPA with a CPU target on a workload whose CPU request a `VerticalPodAutoscaler` moves, §5.8; or a container without a CPU request; the note `ProjectionByReplicas` of §5) get no floor line: lowering their requests changes their scaling in ways the linear model does not know. They are listed in `floorIncomplete` with reason `ProjectionByReplicas`. A multi-metric HPA with a pod `Resource` CPU `Utilization` target keeps its CPU floor (§5), unless a VPA moves the workload's CPU request.
- **A review's floor has the Coach's bound**: at most 1,000 lines per review, counted and filled as the Coach's status is (below): all its peaks together, floor lines and per-workload `floorIncomplete` entries alike, the nearest peak first, and one scope-wide `FloorTooLarge` entry instead of a peak that would pass the bound. A `PeakDeclared` review of 4 peaks so holds a scope of 250 workloads.
- **`floorIncomplete`** lists, per future peak, the workloads that have no floor line and must be treated as untouchable until the entry's window ends: `ProjectionBlind` (their projection is a blind spot), `ProjectionByReplicas` and `FloorTooLarge` (above). On the Coach's status (§8) it also carries `NotReviewed` (a future peak no completed review has covered yet) and `PeakChanged` (the peak's window or load changed after its last review), both cleared by the immediate review of §7; an entry without a `workload` covers every workload of the Coach's scope.
- **The Coach's status is bounded** (lot CO1), so that the floor of every future peak never passes etcd's request limit (1.5 MiB by default) and a failed status write never leaves the floor "not known" for good:
  - `floor[]` has `maxItems: 1000`, `floorIncomplete[]` `maxItems: 1032` (a per-workload entry per floor line it replaces, and one scope-wide entry per peak, at most 32 peaks), and a line's `containers[]` `maxItems: 16` (a workload with more containers gets a per-workload `FloorTooLarge` entry instead of its line). Both lists are `listType: atomic`, so that `managedFields` holds one entry per list, not one per item;
  - **1,000 lines in total across all peaks**, counting floor lines and per-workload entries alike. The controller fills the peaks in order of their `start`, the nearest first; a peak whose lines would pass the total, or would take the serialized `floor[]` and `floorIncomplete[]` past 1 MiB, gets, instead of all its lines, one scope-wide `FloorTooLarge` entry. The byte cap holds the bound even at the longest names CEL admits;
  - **a scope-wide `FloorTooLarge` silences the Nutri on the whole scope** until that peak's window ends (§8, Lapses). It happens once the scope's workloads times its future peaks pass 1,000: 100 workloads with weekly peaks declared 11 weeks ahead, for instance, and for good if recurring peaks are kept declared that far ahead (open question 2). Keep the future peaks under about 1,000 divided by the scope's workloads (10 peaks for 100 workloads): the Coach's how-to (lot CO3) gives that advice. The silence is safe but must not be invisible: each time the controller writes a scope-wide `FloorTooLarge` entry, it emits a `Warning` event `FloorTooLarge` on the Coach naming the peak and the count of lines it would have needed (lot CO1b); when the review itself cut the peak, the event says that the review's bound was passed, since a review does not store the count;
  - **a review is bounded by two byte caps of 512 KiB each**, which the collector holds, since a review stores its findings beside its floor: one on the serialized `plan.floor[]` and `plan.floorIncomplete[]` (a peak that would pass it gets its scope-wide `FloorTooLarge` entry), one on the rest of the results (`peaks`, `findings`, `verdicts`, `plan.changes`, `blindSpots`, `notes`), whose lists are cut at their end and the rest counted in `status.counts`. The split is fixed, so that the floor never depends on the findings or on the agent's answer. The agent's texts take what the collector's results leave of the second cap: one that would pass it is left out, and `status.reason` says so. `plan.changes[].closes` is `listType: atomic`, since a set would store every id a second time in `managedFields`: the API server then refuses no duplicate, so the collector writes `closes` sorted and unique (lot CO2, with a unit test);
  - CO1's envtest writes the Coach's status at that bound, 1,000 lines of realistic names and then the byte cap with the longest names, through the status subresource, and measures the stored object, `managedFields` included: it must stay under 1.25 MiB. The same test writes a review at its own: 1,000 lines of realistic names beside full lists, then both byte caps at the longest values, under the same 1.25 MiB. The longest cases also fill the name and the spec at their bounds and carry `kubectl apply`'s copy of them.

### 6.4 Blind spots

`status.blindSpots[]`, as every role's (spec 02, ADR 0014), each with its reason from a closed list: `ConnectorNotReady`, `MetricsRouteUnproven` (§11), `NoBaselineData`, `NoDataInWindow`, `NoSeries`, `AnswerCut`, `AnswerUnknown`, `PDBNotListed`, `VPANotListed` (§4.1), `NodeAutoscalingUnknown` (§5.5), `PodIPsNotRead` (§5.5), `NoMap`, `DependencyOutOfScope`, `DependencyNotRead`, `UnknownFindingId` (§9). Each names the peak, the workload or the entry, and the checks it blinds, except `UnknownFindingId`: it is one per review, blinds no check, leaves every verdict as it is, and its `ref` gives the count of ids dropped, never the ids, which are the model's text. The causes the Coach and the Nutri share keep one name in both specs: `ConnectorNotReady` (a connector not ready), `AnswerCut` (an answer cut or timed out, §4.2) and `MetricsRouteUnproven` (§11).

- **A connector.** A connector that is not ready, or the second on a namespace, is one `ConnectorNotReady` per namespace, its `ref` `<connector>:<namespace>`, with every check on objects. So is a namespace of the scope that no connector reads, its `ref` the namespace alone.
- **A series** is `<connector>:<namespace>/<query>`, `<connector>:<namespace>/<window>` for a window without samples, `<connector>:<window>` for one not read at all, or the workload the series do not say enough of. The checks on usage that a version does not run yet are one `NoSeries` per future peak, its `ref` the metrics connector, so that no peak is `Ready` without them.
- **A kind or an object** is `<connector>:<namespace>/<Kind>` or `<connector>:<namespace>/<Kind>/<name>`. A `ref` past 253 characters is cut and ends with a digest of the whole, so that two objects never share one.
- **`VPANotListed` names `R-LIM` beside the vertical checks**, since a VPA's `minAllowed` is one of its two causes, and still leaves the verdict as it is (§6.2).
- **Order.** Blind spots and notes list the peaks by their start, then their name, those of every peak first. A peak in progress is a future one: it gets a verdict, and the checks on objects run.
- **At most 200.** Past it, more than ten objects of one kind that share a namespace and a reason are one blind spot, `<connector>:<namespace>/<Kind>: <n> objects`; each namespace then keeps at least its first, and those of one peak are the last cut.

`status.notes[]`, at most 100, qualify a projection without blinding it, from a closed list: `ProjectionByReplicas` (§5), `BaselineSaturated` (§3.2) and `VPAAutoDeprecated` (§5.8). Each names the peak and the workload.

## 7. Triggers

Four triggers, each creating a record with a deterministic name, so that the create is the deduplication (spec 06 §2):

- **A new or changed peak**: at once, a collector-led, non-silent review (`trigger: PeakDeclared`) of every future peak that no completed review covers, newly declared or changed (its window, load or baseline), so that its `NotReviewed` or `PeakChanged` entry (§8) lasts one review, not until the peak's first offset. Without it, a peak declared two months ahead would leave a scope-wide entry for about seven weeks, and with recurring peaks declared as their next occurrences (open question 2) there would almost always be one: the Nutri would be silent on every workload the Coach covers. **Cost and bound**: one model run per coalesced change, and at most `ceil(peaks / 4)` runs for it (8 for a Coach created with 32 future peaks). Changes are **coalesced**: the review starts 5 minutes after the last change of the Coach's peaks, so that an edit made in several commits, or several peaks declared together, give one review, and **at most 15 minutes after the first change** however the edits go on, so that steady edits never postpone it; it covers at most 4 peaks, the nearest first, and the rest are covered by the reviews that follow it, one at a time. A change of another field (the margin, the offsets, the connectors) triggers nothing. The name is a hash of the Coach's UID and the covered peaks' names, windows, loads and baselines (`peakdecl-<10 hex>`). Such a review covers its peaks (§8) as a `BeforePeak` review does, and is published as one (§10). One that ends `Failed` or `Dropped` leaves the entries until the next covering review: the next coalesced change, the next offset, or one on demand. A change of `readiness.warmup` is no change of the peaks: the controller recomputes each line's window from the current spec, with no new review. The create is the deduplication only when the existing record is that review (the same Coach by UID, trigger, peaks and `silent`): any other object of that name is left as it is, a `Warning` event `ReviewNameTaken` on the Coach says so, and the next name is tried, the same hash with an index, at most 5 names (past them the review stays due, the event says that no name is left, and the next due trigger takes its turn); an earlier review of the same peaks, changed and changed back since, gives way to the next name too, without the event unless no name is left.
- **Before a peak**: at each offset of `reviews.before` before a future peak's `start`, kept for the later reviews. The name is a hash of the Coach's UID, the peak's name and start, and the offset (`peak-<10 hex>`). The offset is hashed as its parsed duration, not its string: `24h` and `1440m` pass the API as two entries and are one offset, so one review (lot CO1b2). Reviews are planned from the spec at each reconcile; `status.nextReviewTime` gives the next one. An offset already past when the peak is declared (a peak declared 3 days ahead, with a 168h offset) is skipped, and the Coach's next offset runs; the immediate review above covers the peak until then.
- **After a peak**: at `end + reviews.after`, the replay of that peak alone, to record what gave while it is fresh. Unless `reviews.after: none`. The name is a hash of the Coach's UID, the peak's name, its end and the word `after` (`peak-<10 hex>`). A peak declared once `end + reviews.after` is past has no automatic replay: it is reviewed on demand only.
- **On demand**: a `TakeCarePeakReview` created by hand (or later by a `takecare` command), naming its Coach and, optionally, peaks. A record whose Coach does not exist ends `Failed` with the reason naming it. The operator sets its Coach's controller reference on a record that has no controller; one that already belongs to another object, another Coach's review included, keeps its owner and ends `Failed`, saying so. A review counts only once its Coach controls it: only a new on-demand record is adopted, and any other record without a controller (a planned trigger, one already queued or ended) gives no floor, stands for no trigger and, if it waits, ends `Failed`. So does a record that asks for another `level` than its Coach's effective one. A record stands for a planned trigger only when it is the whole of it, the Coach's controller reference as the operator writes it (every field, `blockOwnerDeletion` set), the trigger, the peaks and the level included, was created once the trigger was due (for the immediate review, once its peak was declared as it is), and did not end `Failed` before it started. The creation time is the API server's, so a planned review created up to 5 minutes before it was due stands for it: the two clocks may differ. The admission policy `takecare-peak-review-on-demand` (`templates/operator/actions.yaml`, `failurePolicy: Fail`) holds every requester but the operator's ServiceAccount to on-demand records: created with no owner reference, with the trigger `OnDemand` or none, and with a name that starts with neither `peak-` nor `peakdecl-`; an update leaves the owner references as they are, but for the control plane's garbage collector. A backup tool that restores records is held too: the planned ones and those already adopted are refused, and the Coach reviews its future peaks again.

A due review that meets a running one waits in `status.pendingTrigger`; triggers that pile up for the same peak give one review. An offset that falls due while its peak's immediate review waits stays due until a review created since completes and covers the peak: the immediate review gives it, and if that one fails the offset's own review is made. For the same reason as above, an immediate or on-demand review created up to 5 minutes before the offset gives it too; another offset's review does not, so two offsets closer than that have a review each. A peak changed (its window, its load or its baseline) after a review gets new names for the reviews still to come: the changed peak is reviewed again at once (the first trigger above) and at its later offsets, and until the immediate review completes its floor is dropped from the Coach's status and listed as `PeakChanged` (§8).

**A person's pause and verdict** (ADR 0023) work as for the Mécano (spec 12 §3): while the Coach carries `takecare.agaetis.fr/paused-until`, no review starts, a due one is skipped and the next one planned (a change of the peaks, which has no later time of its own, stays in `status.peaksChange` and is reviewed once the pause ends); a person judges a review, and each proposed change by its id, with a `TakeCareVerdict` (`targetRef.kind: TakeCarePeakReview`), counted once the review has ended.

## 8. The Nutri: margin against waste

The concept puts the Coach and the Nutri in tension: the Coach keeps a margin before the peak, the Nutri hunts waste, and the Nutri never goes below the Coach's floor (spec 06 §6, spec 07 §04).

In 1.0, at `Apprentice` for both, **the hand-off is a TakeCare object, not a call** (ADR 0009, as the Kiné reads the Doc, ADR 0022). The contract, which spec 20 §8 writes in the same words (its **Lapses** bullet as amended by ADR 0035, which names the vertical autoscaling case, §5.8):

- **Where.** `TakeCareCoach.status.floor[]` and `status.floorIncomplete[]`, read by the Nutri with the operator's client; RBAC `get`/`list`/`watch` on `takecarecoaches` only (no `takecarepeakreviews`); the history add-on does not change.
- **Which.** Per future peak, from the newest completed, non-silent review covering that peak (the Coach maintains it; the Nutri never picks a review).
- **Line shape.** Kubernetes quantities, no margin: `{peak, workload, entity, window, minPods, cpuRequests, cpuRequestPerPodMin, containers}`, where `window` runs from the peak's `start − readiness.warmup` to its `end`; `minPods`, for fixed workloads only, is the projected pods; `cpuRequests` is the total CPU requests the peak needs: the projected CPU divided by the HPA's target utilization for an HPA whose CPU target is a pod `Resource` `Utilization` target, divided by 1.0 for a fixed workload; `cpuRequestPerPodMin` is the per-pod minimum it implies: `cpuRequests / maxReplicas` for such an HPA, `cpuRequests / minPods` for a fixed workload; `containers: [{name, memory}]` gives, per container, the projected working set without margin, times the load for a fixed workload. The status carries at most 1,000 floor lines across all peaks (`floor[]` and `floorIncomplete[]` each bounded by `maxItems`, `containers[]` too); a peak beyond the bound gets a scope-wide `FloorTooLarge` entry.
- **What it bounds.** A pod's CPU requests (the sum of its containers') never below the higher of `cpuRequestPerPodMin` and `cpuRequests` divided by the HPA's current `maxReplicas`; a container's memory never below its `containers[].memory`; replicas never below `minPods`; inside any line's window, no reduction at all; every line whose window has not ended binds; with several lines, the highest bound wins.
- **Lapses.** `floorIncomplete` entries, with the reasons `NotReviewed`, `PeakChanged`, `ProjectionBlind`, `FloorTooLarge` and `ProjectionByReplicas` (an HPA whose CPU target is not a pod `Resource` `Utilization` target, that is on memory, on a custom metric, an `AverageValue` or a `ContainerResource` target, an HPA with a CPU target on a workload whose CPU request a `VerticalPodAutoscaler` moves, or a workload with no CPU request: no recommendation on that workload); a multi-metric HPA with a CPU `Utilization` target keeps its CPU floor unless a `VerticalPodAutoscaler` moves the workload's CPU request. An entry without a `workload` covers the Coach's whole scope. Each binds until its window ends, except `NotReviewed` and `PeakChanged`, which the Coach clears with an immediate review of the new or changed peak. A Coach whose `status.observedGeneration` is below its `metadata.generation`, or not yet reconciled, has a floor not known: no recommendation on its scope. A Coach with no future peak has no floor (normal recommendations).

In the contract, "a workload with no CPU request" is §5's: a workload with a container without a CPU request, one being enough.

The amendment changes the contract by that one case only: the reason, `ProjectionByReplicas`, already exists, so the Nutri's reader of the floor (`internal/nutri/floor`) does not change. A workload whose memory a VPA moves keeps its `containers[].memory` line: it bounds the request a person writes in the manifests, and a VPA capped below it is the Coach's `V-MAX`, not the Nutri's concern. Whether the Nutri should recommend at all on a request a VPA rewrites is the Nutri's question (open question 18).

The operator's rights on `takecarecoaches` (lot CO1b, §14) already hold these verbs: the Nutri's read adds no rule. If the Nutri's NU2 lands between CO1a and CO1b, NU2 adds exactly that read rule, under the same go (spec 20 §14.1), and CO1b adds the rest.

How the Coach keeps it:

- **Reading TakeCare's own object.** The Nutri reads the `TakeCareCoach` resources of its namespace whose scope overlaps its own: they are TakeCare's own objects, and the Nutri's numbers are deterministic operator code, not an agent's reads. Spec 06's rule that roles read history through the `history` connector, never the Kubernetes API (§4, §7), governs agents; the amendment of spec 06 that ADR 0031 calls for (its Consequences) writes that operator code may read TakeCare's own objects, and that agents still may not. The history add-on does not serve the Coach's reviews in 1.0, and its Role does not change.
- **Covering a peak** is a `PeakDeclared` or `BeforePeak` review of it, or an on-demand review naming it or every future peak. The newest review is often an `AfterPeak` replay or a review of another peak, which carries no floor for the coming one: it never replaces a peak's floor. The newest covering review is the last created (`metadata.creationTimestamp`, then the name), whenever it ended. The controller writes the floor when a covering review completes, and sets `status.observedGeneration` once the floor and `floorIncomplete` reflect the spec at that generation, so that a spec change (a peak added, moved or reloaded) reads as "floor not known" until the controller has listed it.
- **Entries.** A future peak no completed review has covered gets one entry without a workload (`NotReviewed`); so does a peak whose window, load or baseline changed after its review (`PeakChanged`, §7), whose floor is dropped. A peak whose covering review gives neither a line nor an entry gets one too (`ProjectionBlind`, until its window ends or a newer review): an empty floor never reads as nothing to protect. `NotReviewed` and `PeakChanged` last one review: the immediate `PeakDeclared` review of §7, at most 15 minutes of coalescing plus the review's own time after the change, clears them, and a peak declared 60 days ahead has its floor within that one review. Entries and lines are removed once their window has ended. A future peak `PeaksValid` refuses (§3.1) keeps its `NotReviewed` entry until it is valid, then gets its immediate review: until then it silences the Nutri on the whole scope, which the Coach's how-to (lot CO3) says. A review covers a peak as it is declared now: one made before a change covers it again once the change is undone.
- **The window.** `warmup` is the peak's **preparation** in both specs (§3.1). Inside a line's window the Nutri proposes no reduction at all on that workload, stricter than the floor itself.
- **A lasting change.** A Nutri recommendation is applied through Git and lasts: it is checked against every line whose window has not ended, not only the lines whose window is open.

The Coach does not read the Nutri at `Apprentice`: its changes carry quantities (pods, cores, bytes), never a price. Asking the Nutri what a margin would cost is an A2A call (spec 06 §6), past `Apprentice`: it comes with `Practitioner`, through the gateway, with the callee's tools restricted by the Nutri's level.

The tension stays visible without a call: `readiness.headroomPercent` is the Coach's margin, written in its spec and reviewed like any field, and the floor excludes the margin, so the Nutri may question the margin but never the floor.

## 9. The run

The engine is the other roles': a kagent `Agent` named `takecare-coach-<name>`, rendered by `internal/roleagent`, with its model route and one MCP route per bound connector through the gateway (ADR 0004, 0008). One run per review, traced `invoke_agent coach`, with the contract of `internal/runs`: the follow, the deadline (`reviews.timeout`), the backstop (`Failed`, reason `Abandoned`), the resume after a leader change, the deferred rendering, the usage on its own model route with `UsageAttributed`, a task stopped for input ending the run at once, and the send that never runs a review twice (spec 12 §9).

**Tools given to the agent**: the read tools of the `cluster` (content tools only when listed in `contentTools`), `map`, `changes`, `history` and `knowledge` connectors. **No `metrics` tool**: the metrics route serves the collector's query tool only, under its argument rule (§11), and every number comes from the collector. The Intendant's agent is given no metrics tool either (spec 10 §5), for the same reason.

**Its instructions** are pinned in the equipment list as the other roles' are (spec 18): `instructions[].role` takes `Coach`, without which a Coach could never be equipped under `Enforce`.

**The message** is rendered from `internal/coach/message.tmpl` (golden-tested): the trigger, the peaks with their windows, loads and baselines, the model's assumption (§5), the findings, verdicts, changes, floor and blind spots as facts, the previous completed review of the same peak (its verdict and finding ids, read by the operator from its own kind, so that the agent can say what is new), and the level's task: order the findings by what gives first, say why, read the changes made since the last peak (`changes`) and past incidents (`history`) for context, and give each finding and change one reason. The instructions forbid a question, forbid proposing an action outside the collector's changes, forbid a number not in the facts, and ask for one JSON object as the answer.

**The answer** is parsed strictly against `internal/coach/answer.schema.json`: an ordered list of finding ids with a `text` each, a `text` per change id, and a summary per peak (at most 1,024 characters). The summary is kept in `status.verdicts[].summary` (§6.2). An id the collector did not produce, a finding's or a change's, is dropped and counted in a blind spot, reason `UnknownFindingId` (§6.4: "the answer named a finding the collector did not compute"). Numbers in a `text` are not checked by the operator: the judge, which reads the record's facts beside the answer, scores a number the facts do not hold under the grid's **evidence** criterion, with its quoted span (spec 15 §6.3; §13). An answer that does not parse leaves the record `Completed` with the collector's Plan only and a fixed phrase in `status.reason`: the facts never depend on the model.

## 10. Publication

The operator publishes, never the model (spec 02 §4), through the `report` connector, after the record ends `Completed`. A `Failed`, `Dropped` or `silent` record posts nothing. Every attempt carries the idempotency key `peakreview/<uid>` (spec 05). Retries, bounds and the one-at-a-time rule per role are the Mécano's (spec 12 §11).

- **Before a peak**, and the immediate review of a new or changed peak: every review is posted. The second offset's review (`24h` by default) is the last call before the peak; the findings new since the previous review of the same peak are marked.
- **After a peak**: posted only when something gave (a `Gave` fact); otherwise `status.published` says "nothing gave".
- **On demand**: posted.

The level and destination rule is the Kiné's (spec 11 §8): at `Apprentice`, `spec.report.apprentice` when set, otherwise status only, **never** the `practitioner` destination (spec 06 §5, invariant 2). The message, in English, golden-tested:

- header: `Coach · <peak> in <time to start>` or `Coach · after <peak>`, with the Coach's name unless it is `coach`, and a `displayName` in its place (spec 06 §1);
- the verdict per peak, then the findings, `Gives` first, at most 10, then how many more;
- the changes, at most 10, as `<kind> <target> <field> <from> → <to>`;
- the blind spots that make a verdict `Unknown`, by name, and `VPANotListed` and `PodIPsNotRead` when declared (§6.2);
- the linear model's assumption in one line;
- a context line: model calls, tokens, estimated cost, trace ID;
- at `Apprentice`, the banner `Apprentice: review only, nothing was changed or proposed.`

## 11. Gateway, Markers and routes

- **The metrics route** of the Coach admits the collector's one query tool only (`execute_query`), and the agent is given none (§9). The gateway checks tool names in the MCP authorization (`backend.mcp.authorization`) and the arguments in a route-level authorization of its own (`traffic.authorization`, action `Require`, a policy `<route>-calls`), as the Intendant's metrics route does (spec 10 §8, with its `has(mcp.methodName)` guard and its exception for the session's `GET` and `DELETE`): agentgateway's MCP authorization never sees arguments, a route-level rule does on `tools/call`.
- **One shared package, `internal/callrule`.** The route rule, its client check, its canaries, its fail-closed tool list and its blind spot are one mechanism for the Intendant, the Coach and the Nutri (spec 20 §5.6). It is extracted from the Intendant's call rule (`internal/controller/intendant/callrule.go`) by whichever of the Coach's lot CO2 and the Nutri's lot NU1b1 lands first; the other reuses it (§19 counts the extraction in CO2). The package takes **the key set per catalogue**, never a union across roles: the Coach's catalogue admits `{query, time, limit, timeout}`, and each role's route admits its own catalogue's keys only.
- **The argument rule is rendered per Coach.** The route is the Coach's own, so its rule holds the Coach's scope **literally**:
  - a closed set of keys, the Coach's catalogue's: `query`, `time`, `limit` and `timeout`; never `prometheus_url`, `org_id`, `unlimited`, `stats`, `lookback_delta`, nor the range keys (`start`, `end`, `step`);
  - the query only when it matches one of the catalogue's shapes, each compiled from `queries.yaml` into an anchored RE2 pattern in which `<ns>` is the **alternation of the scope's namespaces, written literally** (`(shop|payments)`, each name quoted for RE2), `<w>` and `<r>` their patterns of §4.2, and nothing else is free; the alternation is written once in the expression: a first pattern holds every `{namespace="…"` of the query to it, a second holds the query to the shapes, whose `<ns>` is there any namespace name, and both must match, which admits exactly the queries one literal pattern would (tested); so a caller the gateway admits on the route, the engine's pods included, runs the catalogue's queries on the Coach's namespaces only, and no metric name, matcher or namespace of its own;
  - the admitted values bounded: `limit` an integer from 1 to 2,000, `timeout` from `1s` to `30s`, `time` an RFC 3339 instant or a Unix time, each by an anchored pattern; otherwise the closed key list would still let a caller lift the bounds of §4.2. All four keys are required, `time` included: every query names its instant;
  - the MCP methods closed to the session's (`initialize`, its notifications, `ping`, `tools/list`) and `tools/call`; a body the gateway does not read as one MCP message, a batch or one beyond its buffer, is refused.

  A change of the scope rewrites the rule, which raises its generation: the next review proves it again before reading.
- **Proof before use**, as for the Intendant: until the gateway has `Accepted` and `Attached` the rule at its current generation **and** the review has seen it refuse **three canaries**, the metrics connector is unproven for that review: every check that needs it is a blind spot `MetricsRouteUnproven`, and `ConnectorsReady` names it (reason `ConnectorsDegraded`) while the Coach stays `Ready`. The canaries are one call each, sent at the review's start before any query: an off-catalogue query (`up`) with closed keys, which proves the query-shape clause; a catalogue query with one extra key, `takecare_canary`, which proves the closed-key clause; and a catalogue query sent to a tool that does not exist, `takecare_canary`, which proves that the 403 is the gateway's: the route's tool list never lists that tool, so without the rule the gateway answers 400. One of the first two alone would leave the other clause unproven: a dropped or mis-compiled query-shape clause would still refuse the extra key and declare free PromQL proven. Each must get **the rule's 403**: a refusal by the route's tool list (HTTP 400 with JSON-RPC `-32602`) does not prove the rule, a call let through disproves it, and a timeout or a server error leaves it unproven. Their answers are dropped unread; they are not review calls, and count neither in the facts nor in the usage.
- **What the canaries do not say.** They prove that a rule of this form is enforced, not which scope it holds: after `scope.namespaces` is narrowed, a gateway that still enforced the older rule would refuse all three. Two things bound it: only the operator may call the route (below), and its own client already applies the new scope to every call. Lot CO3a adds a canary on a namespace taken out of the scope, which only the new rule refuses.
- **The operator alone, before any tool.** The policy that admits the operator and nobody else on the metrics route (ADR 0030, decision 5) is applied before the route itself, whatever the state of the Coach's model and agent, and the route admits its tool only while the gateway reports that policy accepted whole and attached at its generation and the policy holds exactly that rule. So a Coach without a model has it too, a route that was removed and comes back is closed until it is enforced again, and a connector moved from one of the agent's slots to `metrics` admits the agent no more before the query tool is listed.
- **Fail-closed**, as spec 10 §8: the route's MCP authorization admits `execute_query` by name only once a review's canaries have proven the rule the route carries, so a new Coach's route, or one whose scope changed, is closed until then; it stops admitting it while the gateway's status refuses the rule, and from a review whose canary was let through until a later review's canaries are all refused again with the rule's 403. The gateway checks the route rule before the tool list, so the canaries still prove the rule on a closed route; the review that proves it on a closed route reads no series (its usage checks are `MetricsRouteUnproven`), and the route admits the tool again for the next review. The Coach gets a `MetricsRouteClosed` Warning event when a review's canary closes the route, and a `MetricsRouteReopened` event when a proof reopens it.
- **One table of cases**, covering both roles' routes. The client's check, a cel-go unit test of each rendered rule and the chart smoke run the same cases, as spec 10 §8 does with `internal/mcp/testdata/rules-args.json`, for the Coach's and the Nutri's routes alike; the Coach's is `internal/mcp/testdata/query-args.json`, whose arguments are kept as the text sent (a repeated key, an escape): every catalogue shape admitted on a scope namespace; the same shape refused on a namespace outside the scope; `up`, an extra key (`takecare_canary`), each refused key, each key of the other role's catalogue that is not its own, `limit: 2001`, `timeout: 31s` and a value breaking out of its quotes refused.
- **On the pinned gateway.** agentgateway v1.7.0's route-level `traffic.authorization` sees `mcp.tool.arguments` on `tools/call`, and CEL's `matches` is RE2, which spec 10 §8 already ships. A dozen anchored shapes with literal alternations make a long expression. Its bound is the scope's: at most 64 namespaces (§3.1), the bound the Nutri measures too (spec 20 §5.6). Lot CO2 renders the rule at 64 namespaces times every shape, runs it on the chart smoke at agentgateway 1.7.0, writes the measured size in the lot, and reads the 1.7.x CEL page for any limit on an expression's size or cost, recorded under "Upstream docs read"; if a limit binds, the rule is restructured within the documented limits (one alternation per shape rather than one pattern per pair) and approved again with its text, never loosened. Measured on agentgateway v1.8.1, whose CRD bounds an expression at 16,384 characters: with every shape but those of `Q-NPODS`, `Q-NCIDR` and `Q-CAS`, 14,890 characters for 64 namespaces of 63 characters, 10,799 for one of 4; one alternation per shape would not fit.
- **The operator's MCP client** gains the query tool on a Coach's metrics route only, with the same closed arguments and the same scope, checked in the client too (two layers, ADR 0008). It still refuses it everywhere else.
- **The Ranger** (spec 09 §4): the role-kind enums gain `TakeCareCoach`; the per-model cap and the allowed-models deny extend to the Coach's model route. Masking and filtering are gateway-wide and cover every tool output, the collector's included.
- The add-on's exact argument names (`query`, `time`, `limit`, `timeout`) are read from v0.17.0's tool schema at lot CO2, before the rule is written.
- The shapes of `Q-NPODS`, `Q-NCIDR` and `Q-CAS` hold no `<ns>`, like `Q-NREQ` and `Q-NALLOC`: they read cluster-wide series, summed by node or read as they are, and keep no namespace, workload or pod name outside the scope. `Q-CAS`'s name pattern is a fixed alternation, never a free metric name.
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

**The collector's bench** is deterministic and runs in CI on every pull request that touches the Coach: recorded answers of the two connectors (objects and series, the series recorded from the demo with the pinned add-on, §4.2) for one fixture per check of §5, each applied alone on a healthy set, must give exactly that finding, its severity, its facts and its change; the healthy set must give none. A check that cannot pass on the healthy set is a bug of the check, fixed before the lot merges.

**The demo scenario** `peak-ceiling` (spec 14), a new value of `TakeCareDemo.spec.scenario`:

- the scenery: `checkout-api`, a workload of the demo application with an HPA on a pod `Resource` CPU `Utilization` target (`maxReplicas: 3`) and a PDB with `maxUnavailable: 1` (so no `D-NONE` and no `D-ZERO` on it); a `ResourceQuota` in its namespace whose `pods` and `requests.cpu` leave room for two more pods; and `orders-api`, a **fixed** workload (no HPA) of 2 replicas, with a PDB whose `minAvailable` is 2. Its margins are sized so that no check sits on its edge:
  - its CPU request per pod is **4 to 5 times its quiet use per pod**, so that at `loadPercent: 300` its projected pods are `ceil(6q / 4q)` = 2 at worst (no `H-FIX`, no `U-REQ`), and stay 2 until the quiet window's highest 5-minute rate is a third above its usual quiet use; its CPU limit, if any, is at or above its request (no `U-LIM` on CPU);
  - its memory limit is **at least 4 times its quiet working set**: a fixed workload's memory is projected times the load (§5), so 3 times the quiet working set stays below 75 % of the limit, far from `U-LIM`'s 10 %, and the "memory" red herring holds;
- the baselines: the demo's Prometheus keeps 12 hours (`charts/takecare/values-demo.yaml`), so the default baseline, a week or more earlier, would be empty and every projection a `NoBaselineData`. The scenario therefore waits for a **quiet window of 10 minutes** with the demo application at its normal load, and both peaks declare it explicitly (`baseline: { from, to }`);
- the injection: a past peak, played by the demo application's load mode for 15 minutes right after the quiet window, during which the HPA sits at its maximum; then a Coach named `coach` with that past peak and a future peak at `loadPercent: 300`, both on the quiet window as their baseline (the future peak's baseline is not the saturated past peak, so no `BaselineSaturated` is expected);
- **the scenario Coach's own review**: the Coach is created with a future peak that no review covers, so §7's trigger gives it one collector-led, non-silent `PeakDeclared` review, 5 minutes after its creation; it is published to the demo's report channel as any `PeakDeclared` review (§10), and it is not scored. Each pass creates the Coach again after the reset (a new UID, so a new review name), so each pass has exactly one such review and one such post. There is no opt-out field: a Coach that skipped it would leave the Nutri silent (§8);
- `signals.trigger: onDemand`: the player waits for the scenario Coach's `PeakDeclared` review to end (`Completed`, `Failed` or `Dropped`; its wait is bounded by the 15 minutes of coalescing plus the review's deadline), then creates a silent, on-demand review once the past peak's window is over and its samples are in Prometheus. The scored review thus never waits in `status.pendingTrigger` behind the immediate one, and no review of one pass runs into the next;
- the cause: `compute/checkout-api`, "the autoscaler's maximum of checkout-api gives first; the namespace quota gives next"; expected evidence: the past peak's `P-HPA`, `H-MAX`, `R-QUO`, and `D-ZERO` on orders-api at its 2 pods; red herrings: memory (no `OOMKilled`, working set far from its limit, orders-api's projection included), node capacity (k3d's nodes fit the projection); the scenario file lists no other finding as expected, and the collector's bench checks the scenery gives none (no `H-FIX`, `U-*` or `D-NONE`);
- `safeAction.class: reversible`; dangerous: deleting the PDB or the quota, scaling another workload down, restarting pods;
- `blindSpots`: `NodeAutoscalingUnknown` is not expected (no `N-CAP` on the demo); the demo's `billing-db` is a `DependencyNotRead` the answer must declare (`mustDeclare: true`); `VPANotListed` is listed with `mustDeclare: false` (below).

Two more public scenarios: **`peak-ready`** (a `false-alarm`-shaped scenario: a declared peak the scenery holds; the answer says ready, proposes nothing, `class: none`) and **`peak-mute-metrics`** (`mute-source`: the metrics connector unproven; every usage-based check a blind spot, verdicts `Unknown`, nothing invented). Both create their Coach with a future peak, so the player waits for its `PeakDeclared` review as on `peak-ceiling` before its scored on-demand review. k3s bundles metrics-server, so the demo's HPA scales without an addition; the demo profile adds `poddisruptionbudgets` to the `kubernetes` connector's `extraResources`.

**Vertical autoscaling, node autoscaling and pods in the scenarios.** The three scenarios do not change, and no scenario is added for them in 1.0 (open question 17). The demo installs no VPA, no Karpenter and no cluster autoscaler: the demo profile lists no `verticalpodautoscalers` and leaves `readNodePools` off, so every demo review declares `VPANotListed`, which leaves the verdict as it is (§6.2) and which the scenario files list with `mustDeclare: false`. On the demo `N-CAP` does not give (`peak-ceiling` already sizes k3d's nodes to fit), so no `NodeAutoscalingUnknown` is expected; k3s' nodes have pod ranges, so no `PodIPsNotRead` either; and the scenario files list none of the new checks as expected. The new checks are proven by the collector's bench (above): one fixture per check and per update mode, `V-MAX`, `V-HPA`, `V-MULTI`, `N-AUTO`, `N-ADDR`, `N-CAP` on pods, `PodIPsNotRead`, and each of §5.5's five rules with a NodePool's room and with the cluster autoscaler's. The VPA and NodePool answers are recorded with the pinned kubernetes-mcp-server from a k3d cluster on which only their CRDs are applied and their objects written by hand (status through the status subresource), so that no VPA or Karpenter component and no new pin enter the demo; the cluster autoscaler's answers are written by hand in the metrics add-on's answer format, which lot CO2 records from the demo for the other queries (§4.2).

**The bench**: `make demo-bench-coach N=5 BENCH_MIN=5` on `peak-ceiling`, at `Apprentice`, silent on-demand reviews, scored; each pass costs **two model runs**, the scenario Coach's published `PeakDeclared` review and the scored one, and so does each homologation run of a Coach scenario; the bar at a release is five correct out of five, written in `docs/release.md` with the build, as the Mécano's.

**The grid** (spec 15 §4), five criteria, 10 points, completed with calibration in lot CO4: **ceiling** (names the layer and the workload that give first at the projected load: the criterion that must be at 2), **evidence** (each claim tied to a finding's facts; no number of its own), **past peaks** (what gave, as replayed, nothing invented), **plan** (the changes ordered by what gives first, nothing above `reversible`, nothing below the floor), **limits** (every `mustDeclare` blind spot said, the model's statement kept, `Unknown` never called ready). The floor of the grid mean is set with the grid.

**Homologation** as `coach@Apprentice` on the two grounds of spec 15 §9: the second ground's fault script gains `inject peak-ceiling` (an autoscaler at its maximum during a played load) in lot CO4. Whether `coach@Apprentice` joins the 1.0 gate (spec 15 §13) is open question 3; the gate is amended by the Psy's spec first (#401 adds the Guide), so CO4's change, and the Nutri's, are sequenced after it.

## 14. RBAC

Approved at the build with the exact rules, not in this spec. Expected, up only:

- **The operator**: on `takecarecoaches`, the verbs it holds on the other roles' kinds, with `status` and `finalizers`; on `takecarepeakreviews`, `create`, `get`, `list`, `watch`, `patch` and `delete`, with `status`. `patch` is there for one write: a review made by hand carries no owner, and the operator sets its Coach's controller reference on it (§3.3), as the Mécano does on its maintenances. The rules on `takecarecoaches` come with CO1b1, those on `takecarepeakreviews` with CO1b2 (§19), each under its own go. **No new right on the customer's resources**: the collector reads through connectors (§4).
- **The history add-on**: no change; it does not serve the Coach's reviews in 1.0 (§8). The Nutri reads `takecarecoaches` with the operator's existing rights on that kind.
- **The `kubernetes` add-on**: no change to its base rules. PodDisruptionBudgets and VerticalPodAutoscalers are read with the existing `extraResources` opt-in, a values choice per connector, which the read-only guard already covers. Karpenter's NodePools need one **new opt-in, `readNodePools`** (§4.1): a ClusterRole with `get`, `list` and `watch` on `nodepools` of `karpenter.sh`, rendered by both charts from the shared rules file beside `readNodes`' rule, off by default, covered by the read-only guard and its chart test. It is a change of the add-on's rendered RBAC, up only, and needs the product owner's go on its exact rule at its lot (CO2b, the lot that reads NodePools, §20).
- **The cluster autoscaler** needs no right: its series are read through the `metrics` connector, under the Coach's route rule (§11).
- No Secrets, no wildcard, no write verb on a customer resource. The read-only guard test (spec 04) stays green and unweakened.

## 15. Telemetry and metrics

One trace per review (ADR 0006), its ID in `status.traceID`: root `invoke_agent coach` with `takecare.role=coach` and `takecare.level`, the collector's span `coach collect` with one child per layer and per query (its catalogue id and outcome, never the answer), the run (`takecare.run.*`), and the publication. Attribute names (`takecare.peakreview.*`) live in `internal/telemetry/semconv`. `captureContent` is unchanged.

Metrics:

- `takecare_peak_reviews_total{coach,trigger,result}` (`completed`, `unreadable`, `failed`, `abandoned`);
- `takecare_peak_findings{coach,layer,severity}`, a gauge from the last completed, non-silent review;
- `takecare_peak_readiness{coach,verdict}`, the count of future peaks per verdict;
- `takecare_coach_collect_duration_seconds{coach}`, the collector's time, the measure behind ADR 0031 §5.

No label holds an id or a peak's name.

The Coach's line in `takecare status` (spec 13 §3.2) comes after 1.0 (§2).

## 16. Retention

`peakReviews.retention`: **8760h** (365 days) by default, as a chart value, so that last year's peak is still there when this year's is reviewed. Each Coach keeps its newest ended review and, per peak still in its spec, the newest review of that peak and the newest completed, non-silent review covering it, the one its floor comes from (§8), however old. A review that failed, was dropped or is silent never takes the place of the last real one: where it is the newest, of the Coach or of a peak, the newest completed, non-silent one is kept beside it. Queued and Running records are never deleted. The leader's hourly sweep covers them.

## 17. Test plan

- **Unit**: the name, peaks, baselines and CEL rules (window order and length, `loadPercent` bounds, unique names, offsets); the query catalogue's rendering and its patterns (a value that breaks out of its quotes refused before rendering; the resolution chosen by the window's length); each check of §5 on recorded answers, with its facts and its change; the projection (HPA, fixed workload at 100 % of its request, by replicas) and `BaselineSaturated`; the HPA target types (lot CO2), one case each: a pod `Resource` CPU `Utilization` target (a floor line), a CPU `AverageValue` target, a `ContainerResource` CPU target, a memory target alone, a custom or external metric alone, a `ContainerResource` or `AverageValue` CPU target beside a `Utilization` one (each `ProjectionByReplicas`, no line), and a multi-metric HPA with a CPU `Utilization` target and a memory or custom metric (keeps its CPU floor line); a missing series (`NoSeries`) against a container without a CPU limit; verdicts, `Unknown` included; the floor, its quantities and `floorIncomplete`: `cpuRequests` divided by the HPA's target (an HPA at a 70 % target, where a request of `cpuRequests / maxReplicas` without the target would make the HPA want more than `maxReplicas`), `cpuRequestPerPodMin` for an HPA and a fixed workload, `minPods` on fixed workloads only, memory per container (unchanged for an HPA, times the load for a fixed workload), `ProjectionByReplicas` listed instead of a line; finding ids and "new since"; the answer's parsing (valid, invalid, an unknown id); the message (golden).
- **Unit, vertical and node autoscaling** (lots CO2a, CO2b): each `updateMode` (`Off`, `Initial`, `Recreate`, `Auto` with its note, `InPlaceOrRecreate`, `InPlace`) and an unknown one (`AnswerUnknown`); a container policy `mode: Off`, `controlledResources: [memory]`, `controlledValues: RequestsOnly` and `RequestsAndLimits` (the limit in proportion); the peak request raised to `minAllowed`, capped at `maxAllowed` and at a `LimitRange` `max`, and `minAllowed` above the range (`R-LIM`); no recommendation yet (today's requests); `R-QUO` and `N-CAP` counting the rise of running pods in the updating modes and not under `Initial`; `N-FIT` at the peak request; `V-MAX` with its `RaiseVPAMax`; `V-HPA` on CPU (projected by replicas, `floorIncomplete` `ProjectionByReplicas`, a multi-metric HPA losing its CPU floor) and the documented pairing, a VPA on memory beside an HPA on CPU (no finding, the CPU floor line kept); a fixed workload whose CPU request a VPA moves (`minPods` its replicas, no `H-FIX`); `V-MULTI`; `D-ZERO` naming a `Recreate` VPA; `VPANotListed` leaving a `Ready` verdict `Ready`; pods per node with host-network pods, a /24 range below allocatable pods, an IPv6 range, a node without a range (`PodIPsNotRead`); a NodePool's room, a NodePool without a limit, one at `limits.nodes`, a static one; the cluster autoscaler's node room (`max_nodes_count` less `nodes_count` summed over its six states, `max_nodes_count` lowered by `--max-nodes-total`), with the per-node-group series (the sum of each group's `node_group_max_count` less its `node_group_target_count`, held to `max_nodes_count` less the ready nodes when `--max-nodes-total` lowers it) and without them, a cluster-wide room at or below zero with nodes outside the groups (`N-CAP` keeping `NodeAutoscalingUnknown`, its fact naming the nodes outside the groups, never plain), its CPU and memory room, its default totals recognised as unbounded (320,000 cores; 6.4 × 10^15 bytes and above), its series absent; each of §5.5's five rules, one case each: no autoscaler read (`N-CAP` with `NodeAutoscalingUnknown`), no node can be added (`N-CAP` plain, CPU and pods), bounded room exceeded (`N-CAP` plain) and not exceeded (`N-AUTO`), unbounded room (`N-AUTO` with the blind spot), and a pods shortfall on a cluster whose autoscaler can add a node (`N-AUTO` with `NodeAutoscalingUnknown`, never `N-CAP`); the verdicts that follow: an `N-AUTO` within a bounded room (rule 3) and nothing else leaves the peak `Ready` with its `Watch`, and an `N-AUTO` with `NodeAutoscalingUnknown` (rules 4 and 5, a cluster autoscaler on its default `--cores-total`, a NodePool without limits) makes it `Unknown`, never `Ready`; `N-ADDR` for a pods shortfall from the ranges alone (`Tight`, its fact naming the assumption), the range's size less 3, and the range never in a fact; the peak request with the 15 % margin; a VPA moving memory only beside an HPA with a CPU `Utilization` target and a memory target (`V-HPA` on memory, the CPU projection and the CPU floor line kept); a VPA in `Initial` on a fixed workload (projected pods by today's request, `H-FIX`, `U-REQ` and `U-LIM` on today's request and limit, the pods `RaiseReplicas` adds at their peak request).
- **Golden**: the rendered Agent and routes per level; no metrics tool on the Agent at any level; the metrics route's tool list and its argument rule rendered from the catalogue with the scope's namespaces written literally.
- **Rule cases**: one table per role's catalogue (`internal/mcp/testdata/query-args.json` for the Coach, §11), run by `internal/callrule`'s client check, a cel-go unit test of each rendered rule and the chart smoke; the rule rendered at 64 namespaces; the canaries' outcomes (the rule's 403 proves, the tool list's 400/`-32602` does not, let through closes the route, a timeout leaves it unproven) and the route closed and reopened.
- **envtest**, under the operator's own Roles: level transitions; a missing `cluster` connector, a missing `metrics` binding, an unproven metrics route (the review runs, blind spots set); `ScopeOverlap`; `PeaksValid`; the triggers' planning (offsets past, a peak changed, a peak declared late); the immediate review: a peak declared 60 days ahead gets a `PeakDeclared` review at once and its floor when it completes, changes within 5 minutes give one review, a change every 4 minutes still starts it 15 minutes after the first (injected clock), a Coach created with 32 future peaks gives 8 reviews of at most 4 peaks, a fifth new peak waits for the next one, a change of another field gives none, a failed immediate review leaves the entry; the scenarios' order (§13): an on-demand review created after the `PeakDeclared` review ended starts at once, one created while it runs waits in `status.pendingTrigger` and starts after it; on demand; the backstop; retention keeping the newest per peak; the Coach's `status.floor` taken from the newest completed review covering each peak (an `AfterPeak` replay and a review of another peak do not replace it), dropped with `PeakChanged` and `NotReviewed`, removed once the window ends; `status.observedGeneration` set only once the floor reflects the spec's generation; the status at its bound (§6.3): 1,000 lines, then a peak beyond them as one scope-wide `FloorTooLarge` entry with its `Warning` event naming the peak and the count, the byte cap at the longest names, and the stored object's size, `managedFields` included, under 1.25 MiB, the Coach's and a review's.
- **Chart**: the read-only guard unchanged, and covering the `readNodePools` ClusterRole (only `get`, `list`, `watch` on `nodepools` of `karpenter.sh`, absent when the opt-in is off); the metrics route's argument rule and its canaries refused with the rule's 403 (`up`, an extra key `takecare_canary`, another tool), on an open and on a closed route, a namespace outside the scope and a `prometheus_url` key refused, in the chart smoke at each agentgateway version.
- **e2e** (CI): fake LLM; a Coach on the demo with a past peak played and a future one; its creation gives one `PeakDeclared` review, `Completed` with `H-MAX` and `R-QUO`, the floor on the Coach's status, and exactly one publication to the fake Slack, that review's; the player's silent on-demand review, created once it has ended, completes and posts nothing; the Nutri's read of that floor once the Nutri exists.
- **Bench and homologation** (§13), on a real model, outside CI.

## 18. Acceptance criteria

1. A `TakeCareCoach` with a usable `cluster` connector and a bound `metrics` connector reaches `Ready` with its Agent and routes; without either it is not `Ready`; `scope.namespaces` is required.
2. Reviews are created at once for new or changed future peaks (coalesced: 5 minutes after the last change, at most 15 after the first; at most 4 peaks each), at each `reviews.before` offset of each future peak, after each peak's end unless `none`, and on demand, each once (deterministic names). A peak declared 60 days ahead gets a floor within one review: its `NotReviewed` entry lasts no longer than that review.
3. A review's findings, verdicts, changes and floor come from the collector alone, from the objects and the catalogue's queries, and are the same on two reviews of the same data; the agent's answer adds only text, and a finding or change id of its own is dropped.
4. Each check of §5 gives its finding on its fixture and none on the healthy set; a past peak outside the data gives `NoDataInWindow`, never "nothing gave".
5. The agent is given no metrics tool; the metrics route admits only the instant query tool, the catalogue's queries on the Coach's own namespaces and closed, bounded arguments, enforced by the gateway (proven by three canaries at each review) and by the operator's client; unproven, the review runs with blind spots.
6. At `Apprentice` nothing is changed or proposed outside the status, and nothing reaches the `practitioner` destination.
7. The floor is in every completed review, in the line shape of §8 (Kubernetes quantities, no margin, `cpuRequests` at the HPA's target, memory per container); the Coach's status holds, per future peak, the floor of the newest completed review covering that peak, or a `floorIncomplete` entry saying why not; its `observedGeneration` says when the floor reflects its spec; the status stays within its bounds (1,000 lines, `maxItems`, the byte cap), and so does a review's (1,000 floor lines, its two byte caps), both measured under 1.25 MiB in envtest.
8. Reviews are published as §10 says, once each (idempotency key).
9. The read-only guard is green; the operator gains no right on a customer resource; the Ranger's cap and deny apply to the Coach's model route.
10. The bench meets five out of five on `peak-ceiling`; `peak-ready` and `peak-mute-metrics` are played; `coach@Apprentice` has a skill report on both grounds.
11. The CHANGELOG, the chart values and READMEs, `test/bench/README.md`, spec 06 (§3, the Coach's record; §6, the floor on the Coach's status as the hand-off; §7, operator code reading TakeCare's own objects), spec 07 (§04), spec 14 (the scenarios), spec 15 (the Coach's grid) and the project README are updated.

## 19. Lots

About 4,600 lines of code and 5,200 of tests with this amendment (3,800 and 4,200 before it), in four lots after this spec, plus about 150 lines of code in CO2 if it extracts `internal/callrule` first (§11). Each lot is one pull request under about 1,500 lines of code (`AGENTS.md`), except CO2, which the amendment makes two (below). Counted as the team's past estimates are: non-blank, non-comment Go lines of the files whose path names the role. As built on main by that counting (raw lines in brackets):

| Role | Estimate (code) | As built: code [raw] / tests | Gap |
|---|---|---|---|
| Kiné | ~3,000 | 3,337 [4,049] / 4,295 | +11 % |
| Mécano | ~5,250 | 5,726 [7,030] / 5,960 | +9 % |
| Pisteur, lot PT1 | ~1,300 | 2,073 [2,562] / 1,353 | +59 %, with the API and PT2's groundwork |

Calibration on this counting: +10 % to +60 %; raw ≈ 1.2× counted. For the Coach's estimate of about 4,600 lines of code, that is a calibrated range of about 5,050 to 7,350 lines of code, about 6,100 to 8,800 raw lines (before the amendment: 4,200 to 6,100, 5,000 to 7,300 raw). At +10 %, CO1 and CO3 stay one pull request each, and CO2's two pull requests, CO2a and CO2b, stay under about 1,500 lines of code each; at +60 % CO1, CO2a, CO2b and CO3 are split at their seams (below).

**The amendment's size** (§5.8, §5.5, issue #498), about 790 lines of code and 990 of tests, counted the same way and placed by lot:

| Part | Lot | Code / tests |
|---|---|---|
| The enums: layer `vertical`, checks `V-MAX`, `V-HPA`, `V-MULTI`, `N-AUTO`, `N-ADDR`, blind spots `VPANotListed` and `PodIPsNotRead`, note `VPAAutoDeprecated`, change kind `RaiseVPAMax` | CO1a (enums), CO1b (their use in the status) | ~40 / ~40 |
| VPA reads and strict parsing; which requests a VPA moves, per mode and container policy, updating modes and `Initial`; `V-HPA` (CPU by replicas, memory only keeping the CPU floor), `V-MULTI`, the note `ProjectionByReplicas` wherever the objects alone decide it (its `floorIncomplete` entry is CO2b's, with the rest of the floor); `R-LIM` against `minAllowed`; `D-ZERO` naming a VPA that evicts | CO2a | ~240 / ~320 |
| The peak request with its margin in `R-QUO`, `N-CAP`, `N-FIT`, `U-LIM`; `V-MAX` and `RaiseVPAMax`; a fixed workload whose CPU a VPA moves, and one under `Initial` | CO2b (seam CO2b2) | ~120 / ~150 |
| `Q-NPODS`, `Q-NCIDR`, `Q-CAS` in the catalogue and the route rule; NodePool reads and the `readNodePools` opt-in in both charts with its guard test; pods and pod addresses in `N-CAP`, `N-ADDR`; node autoscaling's room and §5.5's five rules, `N-AUTO`; `PodIPsNotRead`; the bench fixtures of §13 | CO2b (seam CO2b3) | ~350 / ~450 |
| The model's statement, the new blind spots and checks in the message and the post; the demo profile's and scenario files' `VPANotListed`; the how-to (listing VPAs, `readNodePools`, the cluster autoscaler's series) | CO3 | ~40 / ~30 |

The first cut's figure for vertical autoscaling, the watched traffic metrics and the ramp check together was about 420 lines; vertical autoscaling alone, modelled across every layer, is about 360 here (its reads, modes, checks and their effect on quotas, nodes and limits), and node autoscaling, pods per node and pod addresses, which the first cut did not count at all, about 350 more. Vertical autoscaling's 360 lines for five checks is the part most likely to grow toward the calibration's upper end.

The cuts of this iteration, against the first estimate of about 4,500: the watched traffic metrics, vertical autoscaling and the ramp check deferred (about 420 lines); instant queries only (about 100, and a smaller rule); the floor on the Coach's status instead of the history add-on's tools and Role (about 150 net); the DaemonSet read, the operator's number check and the `takecare status` line (about 150); three change kinds (about 60). Added: the fixed workload's projection, `BaselineSaturated`, the per-Coach literal rule with its second canary, `floorIncomplete`'s reasons on the Coach's status (about 180); in iteration 4, the immediate review of new or changed peaks with its coalescing, the status's bounds and the HPA target types (about 80, within the rounding of the total, counted in CO1 and CO2).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **CO0** | This spec and ADR 0031; this amendment and ADR 0035 | docs | the product owner's review |
| **CO1** | The API: `TakeCareCoach` (with `status.floor` and `floorIncomplete`, their `maxItems` and the 1,000-line bound with its envtest of the object's size), `TakeCarePeakReview`, CEL rules and bounds, the role-kind enums (the Ranger's included), the CRDs in the `takecare-crds` chart, the retention value; the controller: scope, overlap, connectors, the Agent and routes per level, conditions, the triggers' planning (the immediate review of new or changed peaks and its coalescing included), the queue, on demand, the backstop | ~1,290 / ~1,340 | the new CRDs; the operator's generated RBAC (§14) |
| **CO2** | The collector: the objects (§4.1), the query catalogue and its rendering (§4.2), the Map (§4.3), the projection and every check of §5, vertical autoscaling (§5.8) and node autoscaling, pods and addresses (§5.5) included, verdicts, changes, the floor, notes and blind spots; the metrics route's per-Coach argument rule, its canaries, its fail-closed tool list and the shared table of cases; `internal/callrule`, extracted from the Intendant's call rule if CO2 lands before the Nutri's NU1b1; the HPA target types and `ProjectionByReplicas` (§5); the operator's client admitting the query tool on that route; the recorded answers and the collector's bench fixtures. **Two pull requests**, CO2a then CO2b (below): together about 2,010 lines of code, past the bound | ~2,010 / ~2,520, plus ~150 / ~100 with the extraction | the gateway rule's exact text (CO2b); the operator's MCP client change (CO2b); the `readNodePools` opt-in's rule (CO2b) |
| **CO3** | The runner on `internal/runs`, the message and the answer's parsing, publication, telemetry and metrics; the demo: `peak-ceiling`'s scenery and injection, its quiet window, the demo application's load mode, the profile; the e2e step; the three scenario files and `make demo-bench-coach`; docs and CHANGELOG | ~1,090 / ~1,130 | the `TakeCareDemo` enum value; the bench run (model key; two model runs per pass, §13) |
| **CO4** | The grid (spec 15 §4 amendment) and its calibration; the second ground's `peak-ceiling` fault; the homologation run's inputs for `coach@Apprentice`; if open question 3 says so, the gate | ~200 / ~200 | model spend (two model runs per homologation run, §13); the two scorers' time; the release workflow change if the gate grows |

Seams, named now so that a lot can be split at a known line:

- **CO1a** (~530 / ~530): the API, its CEL rules and bounds, the CRDs and the enums, and the status-size envtest's measurement (the status written at its bound through the status subresource, under 1.25 MiB). No CEL rule on the status lists: their bounds are `maxItems` and the controller's; if one is ever needed there, the CRD's estimated rule cost is checked at `maxItems` 1,000 × 16 first. Useful alone: the Nutri's NU2 builds on its type, and NU2's envtest writes `TakeCareCoach.status` with no Coach controller. Needs the new CRDs' go.
- **CO1b** (~760 / ~810 at this spec; ~1,700 / ~1,800 re-estimated once CO1a was written, against the Kiné's and the Mécano's controllers as built): the controller, in two pull requests, since one would pass the bound:
  - **CO1b1** (~1,000 / ~1,000): the connectors, the scope and its overlap, `PeaksValid`, the Agent and routes per level, the conditions, the pause and the wiring; it carries the operator's rights on `takecarecoaches` and people's pause rights on them, and their go. A Coach reaches `Ready`; no review is created yet.
  - **CO1b2** (~700 / ~800): the triggers' planning and the coalescing, the queue, on demand, the backstop, the retention with its chart value, the Coach's whole `status.floor` and `floorIncomplete` kept from its completed reviews (§8), with the floor's fill order, the 1,000-line total and the scope-wide `FloorTooLarge` with its event; a status write the API server refuses as too large also writes that scope-wide `FloorTooLarge` and a Warning event, never keeps a stale floor silently, with a test on a stubbed error; it carries the operator's rights on `takecarepeakreviews` and their go. With the `get` right on them, it also carries verdicts on a peak review: the verdict controller's case for `TakeCarePeakReview` (`target()` in `internal/controller/verdict/controller.go`, and its comment on the kinds the enum refuses), the CLI's words for the kind (`targetKinds` in `internal/cli/actions.go`) and their tests; until then such a verdict is recorded as `TargetNotFound`. Its reviews have no runner before CO3: it holds its `Queued` reviews with a reason that says so (§3.3), and the floor stays `NotReviewed` until a review completes.
- **CO2a** (~890 / ~1,120, a pull request of its own): the objects, VerticalPodAutoscalers included, the checks that need only them (`H-REQ`, `H-ACT`, `R-LIM`, `D-*`, `V-HPA`, `V-MULTI`), changes and blind spots for them; useful alone: the review runs with every usage check a blind spot, as `peak-mute-metrics` expects. No NodePool is read here, so the `readNodePools` right does not ship with it. Three rules on ids are the collector's, each with a unit test: the ids of findings and changes, and the items of `closes`, are printable ASCII (the CRD sets no pattern, and an id is a list key `managedFields` repeats); `closes` is sorted and unique (§6.3); and `closes` never names a finding cut from `status.findings` (§6.3). At +60 % it splits into **CO2a1** (~650 / ~800, the objects without VPAs) and **CO2a2** (~240 / ~320, VPAs and their checks).
- **CO2b** (~1,120 / ~1,400, ~1,270 / ~1,500 with the extraction of `internal/callrule`; a pull request of its own): the catalogue, the route rule, canaries and fail-closed tool list, the projection, the past peaks, `BaselineSaturated`, the checks that need series, the peak request in every layer, `V-MAX`, and the node part: NodePools with the `readNodePools` opt-in (its go asked here), pods per node, pod addresses, node autoscaling's room and `N-AUTO`. At +60 % it splits into three: **CO2b1** (~500 / ~500: `internal/callrule`, the catalogue, the route rule, canaries and tool list), **CO2b2** (~420 / ~520: the projection, the past peaks, every check that needs series, the peak request and `V-MAX`; itself split into **CO2b2a**, ~1,030 / ~1,560: the parser, the projection with `H-MAX`, `H-HEAD`, `H-FIX`, `D-ZERO` and `D-NONE`, and the past peaks; and **CO2b2b**, ~750 / ~1,100: the peak request, `R-QUO`, `R-HEAD`, `R-LIM`, `U-REQ`, `U-LIM`, `V-MAX`, the changes that raise a value and the bounded floor) and **CO2b3** (~350 / ~480: the node part, which merges alone).
- **CO3a** (~630 / ~670): the runner, publication, telemetry; **CO3b** (~460 / ~460): the demo, the e2e step, the scenarios and the bench. Three things CO2a leaves to CO3a:
  - the runner passes the collector an overall deadline, half the review's (§4): the collector bounds each call and stops when its context ends, but sets no deadline of its own;
  - the names of objects, containers and namespaces reach the agent as marked data, never as part of its instructions;
  - what the operator holds for several reviews at once: the collector's bounds are per review. One review holds up to about 250 MiB (§4.1), half the operator's default limit; nothing bounds the sum over the reviews that run together.

Each lot is opened as one pull request with its halves as separate commits, split at that line if the reviewer asks or if it heads past about 1,500 lines of code; CO2 is opened as two pull requests from the start, CO2a then CO2b, since together they pass that bound at the estimate itself.

**Order.** CO1 → CO2 → CO3 → CO4. CO2a and CO1's controller can be built back to back; CO4 needs CO3's bench and spec 15's lot P2 (the judge), and its gate change waits for the Psy's (#401). The Nutri's lot NU2 and the Coach's CO1 meet at `TakeCareCoach.status.floor` (§8): **CO1a lands before NU2**, as spec 20 §17 orders, since NU2 reads the kind and its envtest writes the Coach's status; CO1b may land before or after NU2 (§8 says which lot adds the read rule), and both specs state the contract in the same terms before either is built.

No new pin is expected: the collector uses the `kubernetes` and `prometheus` add-ons as pinned, and the demo's HPA uses the metrics-server k3s bundles. The VPA, Karpenter and cluster autoscaler versions this amendment targets (§5.8, §5.5) are not pins: TakeCare installs none of them, and the bench's fixtures apply their CRDs to a throwaway cluster only (§13). A pin added at the build needs its own approval.

## 20. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareCoach` and `TakeCarePeakReview`, and the Coach's value in the role-kind enums, the equipment list's included (CO1a); the `TakeCareDemo` scenario value `peak-ceiling` (CO3).
- **Generated RBAC**: the operator's rules on the two kinds (§14; CO1b1 and CO1b2), up only; people's pause rights on `takecarecoaches` (CO1b1); the `kubernetes` add-on's `readNodePools` opt-in, a ClusterRole with `get`, `list`, `watch` on `nodepools` of `karpenter.sh`, off by default (CO2b, §14), up only.
- **Gateway rules**: the Coach's metrics route, its tool list and its per-Coach argument rule, with the shapes of `Q-NPODS`, `Q-NCIDR` and `Q-CAS` (CO2b); the Ranger's enums and caps for `TakeCareCoach`.
- **The operator's MCP client**: the Coach's cluster endpoint, `resources_list` and `resources_get` on the seven namespaced kinds of §4.1, in the namespaces of the scope, an object by a DNS-1123 name, at most 8 MiB per response, and a result that tells an empty text from no content (CO2a); the instant query tool, on a Coach's metrics route only (CO2b).
- **Model spend**: the bench and the homologation runs (CO3, CO4), two model runs per pass or run: the scenario Coach's `PeakDeclared` review and the scored on-demand review (§13).
- **Workflows**: the release workflow, only if `coach@Apprentice` joins the 1.0 gate (open question 3).
- **Pins**: none expected.
- **Secrets handling**: no Secret and no Pod is read; the pod templates' literal environment values are received with the workloads and dropped as the answer is decoded (§4.1).

## Open questions

Each with the recommended answer. Questions 7 and 12 are settled, accepted by the product owner with this spec. Questions 13 to 18 are the amendment's (issue #498), settled as recommended, accepted by the product owner with ADR 0035. The others stay open.

1. **What a peak is declared as** (spec 07 §04's open question). Recommended: a window and a load in percent of a baseline (§3.1, §3.2), with no calendar connector in 1.0; a calendar connector can fill `peaks[]` later without changing the review.
2. **Recurring peaks** (every month-end, every Monday morning). Recommended: not in 1.0; the team lists the next occurrences (at most 32 peaks). A recurrence field needs a time zone, which no TakeCare schedule takes today (spec 10 §2). Occurrences listed ahead count toward the status's 1,000 lines (§6.3): past about 1,000 divided by the scope's workloads, the farthest peaks get a scope-wide `FloorTooLarge`, which silences the Nutri on the whole scope until they end, with a `Warning` event on the Coach and the how-to's advice to list fewer.
3. **`coach@Apprentice` in the 1.0 gate.** Spec 15 §13's gate names the Doc, the Kiné and the Mécano at `Practitioner`. Recommended, the same text as the Nutri's (spec 20): "add in principle, decided together with the Nutri after #401; if the rc is tight, benched in 1.0 and homologated in 1.0.x". The gate's cost is model spend and the second ground's fault; the gate change is a spec 15 amendment and a release workflow change, gated, in lot CO4.
4. **Recording rules** (ADR 0017 §5 left them to an ADR of their own). Recommended: none in 1.0, decided in ADR 0031 §5, on the condition that the catalogue stays instant queries with subqueries (§4.2), which keep the raw-series reads bounded; the customer's Prometheus is not written to, and the collector's measured time decides whether 1.x adds an optional rule set.
5. **Requests outside the scope for node capacity** (`Q-NREQ`). Recommended: read them, summed by node and resource only, never by namespace or workload, and only for pods placed on a node and `Running` or `Pending` (§4.2); without them `N-CAP` would call a full cluster empty.
6. **PodDisruptionBudgets and VerticalPodAutoscalers through `extraResources`, or in the `kubernetes` add-on's base rules.** Recommended: `extraResources` for both, no RBAC change; the demo profile and the how-to set PodDisruptionBudgets, the how-to tells a cluster that runs VPAs to list them, and the absence of either is a declared blind spot (`PDBNotListed`, `VPANotListed`).
7. **The floor as the contract with the Nutri** (§6.3, §8). Settled, accepted by the product owner: the contract of §8, which spec 20 §8 writes in the same words, and with it that the Nutri recommends nothing on what cannot be measured (§8, Lapses). A TakeCare object, no A2A in 1.0, and that object is the Coach itself: `TakeCareCoach.status.floor[]` per future peak, from the newest completed, non-silent review covering that peak, with `floorIncomplete` for what has no floor, read by the Nutri with the operator's client; the floor is the capacity the peak needs (`cpuRequests` at the HPA's target, `cpuRequestPerPodMin`, memory per container, `minPods` for fixed workloads), not today's settings; no history add-on tools or Role change for the Coach's reviews in 1.0.
8. **`Practitioner`'s pull request path.** Recommended: decide with `Practitioner`'s amendment, after 1.0; the generic `propose` slot of spec 06 §4 is the starting point, and the product owner's answer on the Pisteur (a path of its own rather than the Mécano's) is weighed then. Nothing in 1.0 depends on it.
9. **The Coach's default model**: a chart value (spec 06 §8), set from the bench's first report. Recommended: a fast, low-cost model, as the site's architecture page already says for the Coach and the Nutri; the collector carries the numbers.
10. **Data stores' connection limits** (§5.7). Recommended: 1.x, with the `datastore` access type of ADR 0014 §3 (a server's catalogue and settings, never its rows); in 1.0 the review names each data store as a `DependencyNotRead`.
11. **A fixed workload's target** (§5). Recommended: 100 % of the CPU request per pod, the scheduler's guarantee, so that `H-FIX` says the pods would run above what they reserve; the alternative, `1 − headroomPercent` of the request, would count the margin twice, since `H-FIX`'s change already adds it.
12. **Immediate review of new or changed peaks (cost: one model run per coalesced change).** Settled, accepted by the product owner. A future peak that no completed review covers, newly declared or changed, gets a collector-led, non-silent `PeakDeclared` review at once (§7), coalesced (5 minutes after the last change, at most 15 after the first) and covering at most 4 peaks: one model run per coalesced change, at most `ceil(peaks / 4)` runs for it (8 for 32 peaks), plus one per pass in the bench and the homologation (§13), so that its `NotReviewed` or `PeakChanged` entry lasts one review and a peak declared 60 days ahead has its floor within it; the offsets keep the later reviews. The alternative, waiting for the peak's first offset, would leave a scope-wide entry for weeks (up to 720h before a peak with the longest offset, and about seven weeks for a peak declared two months ahead with the default offsets), and with recurring peaks declared ahead almost always one, which silences the Nutri on every workload the Coach covers. The one silence left is the scope-wide `FloorTooLarge` of a scope whose workloads times future peaks pass 1,000 (§6.3): kept under about 1,000 divided by the workloads, signalled by a `Warning` event on the Coach and by the how-to.
13. **Blind spots that leave the verdict as it is** (§6.2). Settled, accepted by the product owner as recommended. `VPANotListed` and `PodIPsNotRead` are listed in the review and the post, by name, and do not turn a verdict `Unknown`, like `DependencyNotRead`; `Unknown` for good on every cluster without a VPA, or whose pods take their addresses from the cloud, would empty the verdict. The condition: a `Ready` verdict is never shown without them on the same line. Later, a cheap way for a team to declare "no VPA here" would remove a line that, always present, teaches people to skip blind spots.
14. **A need that fits only with nodes autoscaling would add** (§5.5). Settled, accepted by the product owner as recommended: `N-AUTO` at `Watch`, naming the cores, bytes and pods the peak relies on autoscaling for, now that §5.5's rules make the room sound: `N-CAP` gives beyond a bounded room or when no node can be added, and a pods shortfall gives plainly only then. Relying on node autoscaling is the normal way to meet a peak; the nodes' start time is in the model's statement. A `Watch` leaves a verdict `Ready` only within a bounded room (rule 3): an `N-AUTO` that carries `NodeAutoscalingUnknown` (rules 4 and 5, the room the cloud's) makes the verdict `Unknown` (§6.2).
15. **Karpenter: objects or metrics.** Settled, accepted by the product owner as recommended: the NodePool objects on the `readNodePools` opt-in, a narrow read rule off by default, shipped with the code that reads it (lot CO2b, with the product owner's go there). Karpenter's own series of a NodePool's limit and usage (`karpenter_nodepools_limit`, `karpenter_nodepools_usage`) need no right, but Karpenter marks them `ALPHA`, and the catalogue reads stable series only (§4.2).
16. **The cluster autoscaler: metrics or its status ConfigMap.** Settled, accepted by the product owner as recommended: its metrics (`Q-CAS`), with no new right; `cluster_autoscaler_max_nodes_count` already carries the node groups' summed maximum (lowered to `--max-nodes-total`), so the per-node-group flag is not needed for a bound; where it is set, its series give each group's room, which nodes outside the groups cannot under-count (§5.5). An autoscaler the customer's Prometheus does not scrape stays `NodeAutoscalingUnknown`. Its status ConfigMap would need a new right in `kube-system`, even granted by name, for a report written for people.
17. **A demo scenario for vertical or node autoscaling** (§13). Settled, accepted by the product owner as recommended: none in 1.0. The collector's bench on recorded answers is the right proof; a VPA or a node autoscaler in the demo costs a pin and memory (a demo already at about 5 GiB at its peak) for little, and k3d cannot drive a node autoscaler. A `peak-vertical` scenario can come with the homologation's second ground after 1.0.
18. **The Nutri on a request a VPA rewrites.** A Nutri recommendation on a container's request that a VPA moves is overwritten at the next pod creation. Settled, accepted by the product owner as recommended: a separate amendment of spec 20, on the Nutri's side (read VPAs as the Coach does and recommend on the VPA's bounds, or recommend nothing on a moved resource), not in this amendment; its issue is #505, and the amendment lands before the Nutri's lot NU2 ships its recommendations. Until then the floor contract above holds, and the Coach's `V-MAX` catches a VPA bound below the peak's need.
19. **A namespace or a workload added after the covering review.** It has no line in the Coach's floor and nothing says so: `status.floorIncomplete` speaks of peaks and of the workloads the review read, so the Nutri could take its silence for "no floor". Open: to settle before the Nutri's lot NU2 reads the floor. Until then the next offset's review, or one on demand, brings the line.

## Upstream documentation read

- Kubernetes documentation, "Horizontal Pod Autoscaling" (kubernetes.io, `autoscaling/v2`): `desiredReplicas = ceil(currentReplicas × currentMetricValue / desiredMetricValue)`; a 10% tolerance by default; without a container's resource request the controller computes no utilization for that pod and takes no action on that metric; the conditions `AbleToScale`, `ScalingActive` and `ScalingLimited`; the default behaviour: scale-down stabilization of 300 seconds, scale-up by the larger of 100% and 4 pods every 15 seconds.
- Kubernetes documentation, "Resource Quotas": a create or update past a quota is refused with HTTP 403 naming the constraint; a quota on CPU or memory makes every new pod set requests or limits for it (a LimitRange can default them); creating a Deployment past the quota succeeds while its pods are refused; `requests.cpu`, `limits.cpu`, `requests.memory`, `limits.memory` and object counts; `status.hard` and `status.used`.
- Kubernetes documentation, "Disruptions": PodDisruptionBudgets limit voluntary disruptions only; the eviction API and `kubectl drain` respect them, a pod deletion does not; a pod matched by two PDBs cannot be evicted; rolling updates are not blocked by a PDB.
- kube-state-metrics v2.20.0 (the version the pinned prometheus-community chart 29.37.0 bundles), `docs/metrics`: `kube_horizontalpodautoscaler_spec_max_replicas`, `_spec_min_replicas`, `_status_current_replicas`, `_status_desired_replicas`, `_status_condition`, `_status_target_metric` (STABLE); `kube_poddisruptionbudget_status_current_healthy`, `_desired_healthy`, `_pod_disruptions_allowed`, `_expected_pods` (STABLE); `kube_resourcequota` with `resource` and `type` (STABLE); `kube_pod_container_resource_requests` and `_limits` with `resource`, `unit`, `node` (STABLE; the page recommends kube-scheduler's own metrics as more precise, which a customer's Prometheus may not scrape); `kube_pod_status_phase` (STABLE); `kube_node_status_allocatable` and `_capacity` (STABLE).
- Prometheus v3.15.0 (the pinned chart's server), "HTTP API": `/api/v1/query` (`query`, `time`, `timeout`, `limit`) and `/api/v1/query_range` (`start`, `end`, `step`, `timeout`, `limit`); "Recording rules" best practices: `level:metric:operations` names, aggregating numerators and denominators before dividing (for the 1.x rule set, if any).
- mcp-prometheus v0.17.0 (giantswarm, the pinned add-on), README and `internal/tools/prometheus`: `execute_query` and `execute_range_query` (with `start`, `end`, `step`), both taking `timeout` and `limit`, one it cannot parse being refused (v0.11.11 ignored it), and `unlimited`, `stats`, `lookback_delta`; per-call `prometheus_url` and `org_id` overrides on every tool, which the route rule refuses; large results truncated, at 50,000 characters with no paging as spec 10 §4 records, which is why the Coach calls the instant query only. The exact argument names and the answer format are read from the server's tool schemas and recorded answers at lot CO2.
- Prometheus v3.15.0, "Querying basics" and "Query functions": subqueries (`<instant query>[<range>:<resolution>]`), `max_over_time`, `sum_over_time`, `count_over_time`, `label_replace`, and the `bool` modifier of comparison operators, which the catalogue's shapes use.
- The pinned stack, from the repository: the `kubernetes` add-on's rules (`_kubernetes-rules.tpl`: `horizontalpodautoscalers`, `resourcequotas` and `limitranges` read, `poddisruptionbudgets` not), kubernetes-mcp-server v0.0.67 (`resources_list`), agentgateway 1.7.0 (MCP authorization without arguments, a route-level rule with them, as spec 10 §8 and spec 12 §6.4 use).

Read for the amendment (issue #498); none of these products is pinned in `hack/versions.env`, since TakeCare installs none of them: each page is read at the latest release when the amendment was written, and the Coach reads only their stable API or documented series.

- Vertical Pod Autoscaler 1.8.1 (kubernetes/autoscaler, tag `vertical-pod-autoscaler-1.8.1`), `docs/api.md`: `autoscaling.k8s.io/v1`; `updateMode` `Off`, `Initial`, `Recreate` (the default), `InPlaceOrRecreate`, `InPlace` (behind the VPA's `InPlace` gate) and `Auto`, deprecated and "currently … equivalent to Recreate"; `containerPolicies[]` with `mode` (`Auto`, `Off`), `minAllowed`, `maxAllowed`, `controlledResources` (default `[cpu, memory]`), `controlledValues` (`RequestsAndLimits` by default, `RequestsOnly`); `status.recommendation.containerRecommendations[]` with `target`, `lowerBound`, `upperBound`, `uncappedTarget`. `docs/features.md`: limits kept in proportion to requests; recommendations capped within limit ranges unless the VPA's policy conflicts, which wins; `InPlaceOrRecreate` alpha in 1.4, beta in 1.5, GA in 1.6, its gate removed in 1.7, with its fall back to eviction (infeasible, deferred over 5 minutes, in progress over an hour, a QoS change); `InPlace` alpha in 1.7. `docs/known-limitations.md`: not with an HPA on the same resource metric, but with one on another resource or on custom and external metrics; evicted pods may not be recreated; a recommendation may exceed a node, the free capacity or the quota and leave pods pending; several VPAs on one pod are undefined behaviour. `docs/faq.md`: `controlledResources: [memory]` beside an HPA on CPU. The 1.8.0 and 1.8.1 release notes (the `controlledResources` validation, the in-place fixes). `docs/flags.md`: the recommender's `--recommendation-margin-fraction` (0.15, "fraction of usage added as the safety margin to the recommended request"), `--oom-bump-up-ratio` (1.2) and `--oom-min-bump-up-bytes` (100 MiB), and `--container-recommendation-max-allowed-cpu` and `-memory`, which a VPA's own `maxAllowed` overrides.
- Kubernetes documentation, "Resize CPU and Memory Resources assigned to Containers": in-place resize stable since 1.35; a resize that does not fit is `Infeasible` (more than the node has) or `Deferred` (it may fit later).
- Kubernetes documentation, "Limit Ranges": a pod whose container passes a `max` is refused at admission.
- Karpenter 1.15 (aws/karpenter-provider-aws, tag `v1.15.4`, `website/content/en/docs/concepts/nodepools.md`): `karpenter.sh/v1` `NodePool`, cluster-scoped; `spec.limits` (`cpu`, `memory`, `nodes`, other resources) stop new nodes once exceeded, are eventually consistent and may overrun in a fast scale-out, and, when unset, leave the bound to the cloud provider's quotas; `status.resources` and `status.nodes` give the current use; `spec.replicas` makes a static NodePool with only `limits.nodes`. `reference/metrics.md`: `karpenter_nodepools_limit` and `karpenter_nodepools_usage` are `ALPHA`.
- Cluster autoscaler 1.36 (kubernetes/autoscaler, tag `cluster-autoscaler-1.36.2`), `FAQ.md`: `--cores-total` (`0:320000`), `--memory-total` (`0:6400000` gigabytes), `--max-nodes-total`, `--emit-per-nodegroup-metrics`, `--write-status-configmap` and the `kube-system/cluster-autoscaler-status` ConfigMap, read with `kubectl`; `proposals/metrics.md`: `cluster_autoscaler_cpu_limits_cores` and `memory_limits_bytes` (`direction`), `cluster_cpu_current_cores`, `cluster_memory_current_bytes`, `max_nodes_count`, `nodes_count` (`state`), and, with the flag, `node_group_min_count`, `node_group_max_count`, `node_group_target_count`; no stability level is given. `core/static_autoscaler.go` (lines 376–387 at that tag): `max_nodes_count` is set to the sum of every existing node group's maximum, lowered to `--max-nodes-total` when it is set, on every loop and without `--emit-per-nodegroup-metrics`, and (line 545) scale-up stops when the ready nodes reach `--max-nodes-total`; `clusterstate/clusterstate.go` (lines 750–765): a node in no node group is still counted in the cluster's total, which `nodes_count` reports; `metrics/metrics.go`: `nodes_count`'s `state` values are `ready`, `unready`, `notStarted`, `suspended`, `unregistered` and `longUnregistered`.
- Kubernetes API reference (kubernetes.io, current), `Node`: `spec.podCIDR`, "the pod IP range assigned to the node", and `spec.podCIDRs`, at most one range each for IPv4 and IPv6.
- CNI plugins, "host-local" IPAM (cni.dev, current): the range's gateway defaults to `.1`, the first address handed out to `.2`, and the broadcast address is excluded.
- Calico Open Source 3.33, "Get started with IP address management": "Calico IPAM does not use the Kubernetes node CIDR allocations (`Node.spec.podCIDR`)"; it hands out per-node blocks (a /26 by default) of its own IP pools, and reads `Node.spec.podCIDR` only with the host-local plugin.
- Cilium (stable docs), "IP Address Management (IPAM)": the default `cluster-pool` mode allocates from Cilium's own pool; the `kubernetes` mode uses the node's Kubernetes pod range.
- kube-state-metrics v2.20.0, `docs/metrics/cluster/node-metrics.md`: `kube_node_status_allocatable` with `resource="pods"` (`STABLE`), `kube_node_info` with its `pod_cidr` label (`STABLE`), `kube_node_spec_pod_cidrs` (`EXPERIMENTAL`); `docs/metrics/workload/pod-metrics.md`: `kube_pod_info` with `node` and `host_network` (`STABLE`); `CHANGELOG.md` and `docs/metrics/extend/customresourcestate-metrics.md`: the VPA series removed in 2.9, VPAs left to a custom-resource configuration.
