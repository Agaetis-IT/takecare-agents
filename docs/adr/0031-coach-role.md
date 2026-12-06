# ADR 0031 — The Coach is an agent role whose numbers come from a deterministic collector reading Prometheus in place, Apprentice first, with no recording rules in 1.0

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Amends | ADR 0017 (§5, last item: the Coach's part of "recording rules for the Coach and the Nutri get their own ADR") |
| Relates to | ADR 0004, ADR 0006, ADR 0008, ADR 0009, ADR 0013, ADR 0014, ADR 0015, ADR 0018, ADR 0022, ADR 0023; specs 06 (§3, §5, §6), 07 (§04), 10 (§4, §8), 12 (§4, §9), 14, 15, 19 |

## Context

The product owner put the Coach and the Nutri into 1.0: "Les deux en 1.0, rc vers fin février, specs lancées maintenant". The Coach (peak readiness) checks what will hold at a declared peak of activity and prepares the fixes (spec 07 §04). Spec 19 specifies it; this ADR records the decisions that shape it.

Facts that bound the decisions:

- Readiness for a peak is mostly arithmetic on facts the cluster and Prometheus already hold: an HPA's `maxReplicas` against the pods a load needs, a namespace quota's `hard` against what new pods add, a PodDisruptionBudget that allows no disruption, nodes' allocatable against requests, containers' use against their requests and limits. Kubernetes documents each rule ("Horizontal Pod Autoscaling", "Resource Quotas", "Disruptions"), and kube-state-metrics 2.20 marks the series they need `STABLE`.
- The Mécano (spec 12 §4) and the Intendant (spec 10 §4) already split their work this way: operator code collects the facts through the role's connectors, behind the gateway, with no model; the agent explains and orders them. The bench and the homologation (spec 15) score answers best when the facts under them do not vary between passes.
- A model asked to compute capacity writes numbers that look right. A wrong `maxReplicas` in a capacity plan is worse than none: it is applied with confidence.
- The customer's metrics are read in place through the `metrics` connector, never copied (ADR 0017 §5). ADR 0017 left the Coach's and the Nutri's recording rules to an ADR of their own. A recording rule lives in the customer's Prometheus: TakeCare would have to write to it, or ask the customer to load and keep a rule set in step with every release.
- The operator's MCP client calls a customer's tool only where a spec allows it, with its arguments checked twice (in the client and by a route-level rule at the gateway, proven by a canary), as the Intendant's `get_rules` (spec 10 §8). agentgateway's MCP authorization never sees a call's arguments; a route-level rule does.
- The Nutri, built beside the Coach, must never take capacity below what a peak needs (spec 06 §6). Both start at `Apprentice`, where no role calls another (ADR 0022 set the pattern: the upstream record is the hand-off).

## Decision

1. **The Coach is an agent role.** `TakeCareCoach` embeds `RoleCommonSpec` and requires `scope.namespaces`; its record is `TakeCarePeakReview`, built on `RunStatus`. It adds `peaks[]`, windows with a load in percent of a baseline (an integer, no float in the API), a readiness margin, review offsets before and after each peak, and the metrics watched as structured references, never PromQL (spec 19 §3).

2. **Its numbers come from a deterministic collector.** Operator code, with no model, reads objects through the `cluster` connector and series through the `metrics` connector, on the Coach's own routes, and computes the projected need, every finding, the verdict per peak, the proposed changes and the floor (spec 19 §4 to §6). The agent orders the findings, says why, and writes a reason per finding and change. A finding id or a number the collector did not produce is dropped or flagged, never recorded as a fact. An answer that does not parse leaves the collector's Plan intact.

3. **The agent gets no metrics tool.** The Coach's metrics route serves the collector's instant and range query tools only. A route-level argument rule admits a closed set of keys and only queries matching the shapes of a fixed, versioned catalogue (`internal/coach/collect/queries.yaml`), with the scope's label values substituted under their own patterns. The rule is proven by a canary before each review uses the route; unproven, the review runs on objects alone and declares every usage check a blind spot. The operator's client admits the two tools on a Coach's metrics route only, with the same check.

4. **The model of the load is linear and stated.** CPU and pods follow the declared load; memory per pod does not when pods are added. Every review says so, and a workload whose past peaks contradict it is marked. A model that fits each workload better is a later decision, measured on the bench first.

5. **No recording rules in 1.0.** The catalogue reads raw `STABLE` kube-state-metrics series and the kubelet's cAdvisor series in place, with bounded windows, steps, series limits and timeouts. TakeCare writes nothing to the customer's Prometheus and asks them to load nothing. The collector's time is measured on the bench and exported as a metric; if it shows that raw queries cannot meet half a review's deadline on real grounds, an optional rule set is proposed in 1.x, named after Prometheus' `level:metric:operations` convention, by its own ADR. This settles the Coach's part of ADR 0017 §5's last item; the Nutri's part stays with the Nutri's own ADR.

6. **Levels.** `Apprentice` in 1.0: past peaks replayed, next peaks projected, the Plan (findings, verdicts, changes, floor) in the record's status only (spec 06 §5, invariant 4). `Practitioner` after 1.0: the changes ready to launch, then a draft pull request on a path decided with its amendment. `Expert` later: adjustments within a validated envelope, through pre-approved pull requests or `act` tools listed one by one; the envelope's field enters the API with `Expert`. At every level the Coach never deletes, scales down or restarts anything.

7. **The floor is the hand-off to the Nutri.** Each review writes, per workload and per future peak, the capacity that must stay in place from the peak's start minus its warm-up to its end, without the margin. The history add-on serves the reviews; the Nutri reads the newest one and never proposes a saving below a floor line in its window. No A2A call between them at `Apprentice`; asking the Nutri what a margin costs comes with `Practitioner`.

8. **Kubernetes only in 1.0.** A dependency outside the cluster or outside the scope (a managed database's connection limit, a cloud load balancer's quota) is a declared blind spot, named in the review, never assumed to hold (ADR 0014, ADR 0018).

9. **The Coach is homologable.** A deterministic bench of the collector runs in CI; three public scenarios (an autoscaler ceiling, a peak that holds, the metrics source unproven) are played on the demo, with a bench bar of five out of five; a five-criterion grid is completed and calibrated under spec 15 for `coach@Apprentice`.

## Consequences

- Two new kinds and their CRDs in the `takecare-crds` chart; the role-kind enums (the Ranger's included) gain `TakeCareCoach`.
- The operator gains rights on its own two kinds only; no right on a customer resource. The history add-on's Role gains `takecarepeakreviews`. The `kubernetes` add-on's rules do not change: PodDisruptionBudgets and VerticalPodAutoscalers are read through `extraResources`. Each needs the product owner's go on its exact rules at its lot.
- A new gateway rule (the Coach's metrics route and its argument rule) and a new operator-called tool pair, approved at their lot with their exact text.
- Node autoscaling is not read in 1.0: a node capacity shortfall always carries a blind spot saying autoscaling may cover it.
- The Coach's reviews are deterministic in their facts, so the judge of spec 15 scores the reading, not arithmetic.
- Specs to amend when this ADR is accepted, not in the pull request that proposes it: spec 06 (§3, the record's output gains the floor; §6, the floor as the Coach–Nutri hand-off), spec 07 (§04, the open question on what a peak is), spec 05 and spec 11 §4 (the history tools), spec 14 (the scenarios), spec 15 (the Coach's grid, and the gate if the product owner adds `coach@Apprentice`).
- The Nutri's spec states its side of decision 7.

## Rejected alternatives

- **The agent computes capacity, with Prometheus tools.** Numbers would vary between passes and could be wrong with confidence; the bench would score arithmetic; and an agent with free PromQL on the customer's Prometheus reads more than the review needs.
- **Recording rules shipped with the chart for the customer's Prometheus.** TakeCare would write to the customer's monitoring, or depend on a rule set the customer must keep in step with each release; nothing yet shows the raw queries are too slow.
- **Recording rules in the embedded Prometheus (ADR 0017).** It holds TakeCare's own series only; copying the customer's metrics into it is what ADR 0017 §5 rules out.
- **Reading objects with the operator's own client.** It would give the operator rights in the customer's namespaces (spec 10 §8 forbids it); the connectors already hold the reads.
- **A cron schedule like the Mécano's.** A review matters relative to a peak; offsets from each peak's start, a replay after its end and on-demand reviews cover the need with no schedule to keep in step with the peaks.
- **A2A to the Nutri at `Apprentice`.** No role calls another at `Apprentice`; the floor in the record carries the constraint without a call, and survives either role being paused.
- **Peaks as Map entries.** Peaks are the team's calendar, not the infrastructure's shape; they live in the Coach's spec, reviewed like any field, and a calendar connector can fill them later.
