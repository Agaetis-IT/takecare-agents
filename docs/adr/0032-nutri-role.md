# ADR 0032 — The Nutri weighs Kubernetes waste from the cluster's metrics, with figures the operator computes, Apprentice first; the cloud bill waits for 1.x

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Relates to | ADR 0001, ADR 0004, ADR 0006, ADR 0008, ADR 0013, ADR 0014, ADR 0017, ADR 0018, ADR 0021, ADR 0023; specs 02, 05, 06 (§3, §4, §5, §6, §11), 07 (§05), 09, 10 (§4, §8), 12 (§4), 15, 19 (the Coach), 20 |

## Context

The product owner put the Coach and the Nutri into 1.0: "Les deux en 1.0, rc vers fin février, specs lancées maintenant". The product owner's rule for 1.0 is Kubernetes only: the Nutri reads waste inside the cluster, no cloud bill; Azure and the other clouds come in 1.x. Spec 07 §05 left the Nutri's perimeter open (cloud, Kubernetes, model cost) and spec 06 §4 planned a `billing` connector type for it.

Facts that bound the decision:

- A container's request is what the scheduler reserves on a node, used or not (Kubernetes, "Resource Management for Pods and Containers"). The gap between requests and usage is therefore the first waste of a Kubernetes cluster, and it can be measured without a bill.
- kube-state-metrics exposes requests, replicas, claims, volumes, Services and HorizontalPodAutoscalers as series (v2.20.0, the sub-chart of the demo's pinned Prometheus chart 29.37.0); the kubelet's cAdvisor endpoint exposes each container's CPU and memory usage, scraped by that chart's default `kubernetes-nodes-cadvisor` job. A customer's Prometheus usually holds both. kube-state-metrics does not expose pod-level resources (beta since Kubernetes 1.34), nor an EndpointSlice's Service unless its labels are allow-listed.
- TakeCare already reads a customer's Prometheus through the `metrics` connector (mcp-prometheus v0.11.11), and the Intendant's import shows how the operator calls one of its tools with arguments a gateway rule checks, proven by a canary (spec 10 §4, §8). The add-on cuts an answer at 50,000 characters, without paging.
- TakeCare's own agents' usage and cost are measured already, per role and name, as `takecare_usage_tokens_total` and `takecare_usage_cost_total` (spec 02, ADR 0006), priced with the platform's model `pricing` (spec 01), and read by the cost dashboard.
- The OpenCost specification (v0.1) defines a workload's cost as `max(request, usage)` on reserved resources and idle cost as reserved and unused. OpenCost itself is a component to install, whose value beyond these definitions is its pricing of cloud resources, which 1.0 does not read.
- The concept's rules for the Nutri: it never weakens production, never goes below the Coach's floor (spec 06 §6), and never exceeds its Ration, the validated cost envelope (spec 06 §11).

## Decision

1. **The Nutri is an agent role** (spec 06's first nature), kind `TakeCareNutri`, namespaced in the operator's namespace, embedding `RoleCommonSpec`; its record kind is `TakeCareCostReview` (spec 06 §3). Triggers: a schedule (weekly by default) and on demand.

2. **1.0 is Kubernetes only.** The Nutri weighs, inside one cluster, its scope's requests against usage, idle and never-available workloads, claims never mounted, released volumes, load balancers with nothing behind them, and replicas above need (spec 20 §5). No `billing` connector type, no cloud scope and no bill in 1.0; they come in 1.x on the grounds of ADR 0018 and ADR 0021, additively (spec 20 §12).

3. **The figures are the operator's.** A deterministic collector, operator code with no model, reads the metrics and objects, computes every quantity, recommendation, price and saving, and writes them in the record. The agent explains, ranks and says what to check; it never adds or changes a figure, and a review without a model still completes with the figures.

4. **Data through the connectors, queries fixed.** The collector reads the customer's Prometheus through the `metrics` connector with one tool, `execute_query`, and only queries rendered from a closed set of templates whose parameters are the window and a namespace of the scope. A route-level argument rule at the gateway admits exactly those, with the keys `query` and `timeout` only, checked again by the operator's client and proven by a canary at each review, as the Intendant's `get_rules` rule is. The agent is given no metrics tool. Objects and labels (the opt-out label, the EndpointSlices' Service) are read through the `cluster` connector's listing. The operator gets no right in a customer namespace and the add-ons' RBAC does not change.

5. **A cost model the team configures, or quantities only.** Prices per vCPU-hour, per GiB-hour of memory, per GiB-month of storage (by storage class) and per load balancer-hour, in one currency, in the Nutri's spec. TakeCare ships no price. Without a cost model, the Nutri gives quantities. The report says the figures are a model of what the scope reserves, at the team's prices, not a bill.

6. **The Ration is a field of `TakeCareNutri`**, validated through the resource's pull request like any change of the role: a monthly envelope of the scope's priced resources and, optionally, one of TakeCare's own agents' model spend. The Nutri reports where the scope stands against it, never proposes an adjustment that would take the total above it, and at `Expert` changes nothing outside it.

7. **The Coach's floor bounds every recommendation.** The Nutri reads, from the Coach's resources on an overlapping scope, a floor per workload and the peak windows (spec 19 names the fields), and never recommends below the floor, nor any reduction inside a peak window. Without a Coach, no floor is invented: the recommendation stops at the observed usage with its headroom and at a fixed minimum.

8. **TakeCare's own agents' cost** is read from the `takecare_usage_*` counters over the review's window, in the Prometheus the platform names for usage and cost (ADR 0017 §3), with the operator's own client. The customer's own agents' cost through the gateway waits for their Bib (1.x).

9. **Levels.** `Apprentice`: weighs and prices, in its record and a review channel. `Practitioner`: adds a priced menu of adjustments (requests, replicas, off-hours scaling for namespaces the team lists, removals as recommendations), each judged by a person with a `TakeCareVerdict`; no tool beyond `read`. `Expert`: applies resizes alone within its Ration, through `act` tools listed one by one, on a writing path that gets its own ADR before any code; it never deletes a volume or a workload.

10. **No recording rules and no new dependency in 1.0.** Queries run at review time, bounded per query and per namespace, measured on the bench; recording rules on the customer's Prometheus (ADR 0017 §5) would need their own ADR. OpenCost's specification is a reference for definitions only.

## Consequences

- Two new kinds, `TakeCareNutri` and `TakeCareCostReview`, with their CEL rules and CRDs in the `takecare-crds` chart; later, `TakeCareVerdict`'s `targetRef.kind` admits `TakeCareCostReview` (`Practitioner`).
- The operator's generated RBAC gains its own kinds and a read of `TakeCareCoach`, each behind the product owner's go on the exact rules; no customer-namespace right, no change to the add-ons' rules. The demo's `kubernetes` connector lists EndpointSlices through its existing `extraResources` opt-in.
- A new gateway rule on the Nutri's metrics route, measured on the chart smoke at each agentgateway version, as the Intendant's.
- The Nutri depends on the customer's Prometheus holding kube-state-metrics and cAdvisor series with their default names; a missing family is a blind spot, never a finding. Pod-level resources are a known limit in 1.0.
- The Coach's spec must expose the floor and the peak windows (spec 20 §8); the two specs agree on them before the lot that reads them.
- The Nutri is benched and homologable on the demo's waste scenery (spec 20 §15): a deterministic floor of expected findings and red herrings, and a grid for the agent's text. Whether it joins the 1.0 release gate is spec 15's amendment to make.
- Specs 06 (§4: the `billing` type stays for 1.x; the Nutri's perimeter in its open questions is answered for 1.0) and 07 (§05: the sheet's reads and its open perimeter) need amendments when this ADR is accepted. They are not edited in the pull request that proposes it.

## Rejected alternatives

- **The cloud bill in 1.0.** Out by the product owner's rule; it also needs the `billing` type, the cloud grounds' connectors and their credentials, none of which 1.0 ships.
- **Installing OpenCost.** A new component and dependency for definitions TakeCare can apply in a few hundred lines; its distinctive value, the pricing of cloud resources, belongs to the bill, in 1.x. Its specification is kept as the reference for the definitions, so that a later reconciliation speaks the same terms.
- **Figures from the model.** A model's arithmetic varies between runs and cannot be checked by a pattern; a cost figure a person acts on must be reproducible, and the bench must be able to score it exactly.
- **Giving the agent `execute_query`.** Arbitrary PromQL from a model reads beyond the scope, loads the customer's Prometheus, and makes the review's facts depend on the run. The facts are the collector's; the agent reads them.
- **A recommender installed in the customer's cluster.** TakeCare does not install components in the customer's cluster for a role (ADR 0001, ADR 0011), and the Apprentice must not need write access to produce a recommendation.
- **The Ration as a kind of its own.** One more kind for an envelope that belongs to one Nutri's scope and changes with it; a field is validated by the same pull request.
- **Shipping default prices.** They would be wrong for most contracts and regions, and age; a figure at the wrong price is worse than a quantity.
