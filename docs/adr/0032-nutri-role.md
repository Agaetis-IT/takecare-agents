# ADR 0032 — The Nutri weighs Kubernetes waste from the cluster's metrics, priced by OpenCost, with figures the operator computes, Apprentice first; the cloud bill waits for 1.x

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Relates to | ADR 0001, ADR 0004, ADR 0006, ADR 0008, ADR 0009, ADR 0013, ADR 0014, ADR 0017, ADR 0018, ADR 0021, ADR 0023, ADR 0031 (the Coach); specs 02, 05, 06 (§3, §4, §5, §6, §11), 07 (§05), 09, 10 (§4, §8), 12 (§4), 15, 19 (the Coach), 20 |

## Context

The product owner put the Coach and the Nutri into 1.0: "Les deux en 1.0, rc vers fin février, specs lancées maintenant". The rule for 1.0 is Kubernetes only: the Nutri reads waste inside the cluster, no cloud bill; Azure and the other clouds come in 1.x. Spec 07 §05 left the Nutri's perimeter open (cloud, Kubernetes, model cost) and spec 06 §4 planned a `billing` connector type for it.

After the first review of this ADR, the product owner made OpenCost required: "OpenCost obligatoire pour le Nutri", "car le nutri est le vrai pilier […], il faut qu'il soit solide. Après si opencost est déjà déployé chez un client il faut peut-être laisser la possibilité de s'y connecter voire de cumuler les 2 si besoins de couvrir un périmètre plus large, le réutiliser".

Facts that bound the decision:

- A container's request is what the scheduler reserves on a node, used or not (Kubernetes, "Resource Management for Pods and Containers"). The gap between requests and usage is therefore the first waste of a Kubernetes cluster, and it can be measured without a bill.
- kube-state-metrics exposes requests, replicas, claims and autoscalers as series (v2.20.0, the sub-chart of the demo's pinned Prometheus chart 29.37.0); the kubelet's cAdvisor endpoint exposes each container's CPU and memory usage. A customer's Prometheus usually holds both. kube-state-metrics does not expose pod-level resources (beta since Kubernetes 1.34), and its default collectors in that chart do not include EndpointSlices.
- OpenCost (v1.121.5, chart 2.5.35) implements the OpenCost specification (a workload's cost is `max(request, usage)` on reserved resources; idle cost is reserved and unused), prices nodes and volumes from a cloud provider's list prices or from custom prices, and stores its series in a Prometheus it needs. It is installed once per cluster and reads the whole cluster (nodes, pods, Services, ConfigMaps, volumes, workloads; no Secret). It ships a built-in MCP server (streamable HTTP, port 8081, on by default in its chart) with four tools: `get_allocation_costs`, `get_asset_costs`, `get_cloud_costs` and `get_efficiency`, without annotations. Its allocations give per-workload costs and core-hours and byte-hours, from which a unit price follows; they do not give a usage percentile.
- TakeCare already reads a customer's Prometheus through the `metrics` connector (mcp-prometheus v0.11.11), and the Intendant's import shows how the operator calls one of its tools with arguments a gateway rule checks, proven by a canary (spec 10 §4, §8). The Coach (spec 19, ADR 0031) reads the same way, with a catalogue of queries.
- TakeCare's own agents' usage and cost are measured already, per role and name, as `takecare_usage_tokens_total` and `takecare_usage_cost_total` (spec 02, ADR 0006), priced with the platform's model `pricing` (spec 01).
- The concept's rules for the Nutri: it never weakens production, never goes below the Coach's floor (spec 06 §6), and never exceeds its Ration, the validated cost envelope (spec 06 §11).

## Decision

1. **The Nutri is an agent role** (spec 06's first nature), kind `TakeCareNutri`, namespaced in the operator's namespace, embedding `RoleCommonSpec`; its record kind is `TakeCareCostReview` (spec 06 §3). Triggers: a schedule (weekly by default) and on demand.

2. **1.0 is Kubernetes only.** The Nutri weighs, inside one cluster, its scope's requests against usage, idle and never-available workloads, claims never mounted, and replicas above need (spec 20 §5). No `billing` connector type, no cloud scope and no bill in 1.0; they come in 1.x on the grounds of ADR 0018 and ADR 0021, additively (spec 20 §12).

3. **The figures are the operator's.** A deterministic collector, operator code with no model, reads the metrics, objects and costs, computes every quantity, recommendation and saving, and writes them in the record. The agent explains, ranks and says what to check; it never adds or changes a figure, and a review without a model still completes with the figures.

4. **Usage through the `metrics` connector, with a fixed catalogue, one mechanism with the Coach.** The collector reads the customer's Prometheus with `execute_query` and only queries rendered from a versioned catalogue whose parameters are the window and a namespace of the scope. The route rule, the client check, the fail-closed tool list, the canary and the blind spot (`MetricsRouteUnproven`) are one shared package with the Coach and the Intendant (spec 20 §5.6). The agent is given no metrics tool. Objects and the opt-out label are read through the `cluster` connector's listing. The operator gets no right in a customer namespace and the add-ons' RBAC does not change.

5. **OpenCost is the required cost source.** Every cost and price comes from OpenCost; TakeCare ships no price and the Nutri has no cost model of its own:
   - **OpenCost is the customer's building block**, as Prometheus is: TakeCare does not install it in production (ADR 0001: the operator installs no building block; ADR 0017 §2: the embedded stack watches TakeCare only, and OpenCost reads the customer's whole cluster). The demo stack installs it as demo infrastructure, a pinned dependency under `demo.enabled`, as the demo's Prometheus.
   - **A new connector type, `cost`**, `read` only, reaches an OpenCost's own MCP server by URL (spec 05). The chart's `opencost` add-on deploys nothing: it renders the connector, with `get_allocation_costs` and `get_asset_costs` declared `read` (the server's tools are unannotated, so untrusted). `get_cloud_costs` (the bill) and `get_efficiency` (OpenCost's own rightsizing) are never admitted. A customer's existing OpenCost is the same connector with its URL.
   - **The cost route** gets an argument rule from the same shared package: two tools, closed keys, the filter bound to the Nutri's cluster and scope, a canary at each review (`CostRouteUnproven`). The agent gets no cost tool.
   - **Several sources, no double counting:** a Nutri binds one to four sources, each with OpenCost's cluster id; every namespace of the scope is priced by exactly one of them (a partition checked by CEL), every call filters on the cluster, and idle and shared costs are never requested.
   - **Missing means not ready:** without a bound, `Ready` cost source the Nutri is `Ready` False with reason `CostSourceMissing` and no review starts. There is no fallback price and no quantities-only mode. A source lost during a review blinds the namespaces it prices, and the Ration's condition becomes `Unknown`.
   - **What the Nutri still computes itself:** usage percentiles, requests, findings, recommendations, floors, and each saving as the quantity won back times the workload's unit price from OpenCost's allocation.

6. **The Ration is a field of `TakeCareNutri`**, validated through the resource's pull request like any change of the role: a monthly envelope of the scope's priced total, in the currency the Nutri states for its sources. The Nutri reports where the scope stands against it (`RationRespected`, `Unknown` when the total is incomplete), never proposes an adjustment that would take the total above it, and at `Expert` changes nothing outside it. TakeCare's own agents' spend is reported beside it, not compared with it.

7. **The Coach's floor bounds every recommendation.** The collector reads, with the operator's own client, the newest completed, non-silent `TakeCarePeakReview` of each Coach whose scope overlaps its own, not through `history`: the hand-off is the record (ADR 0009). The floor is the capacity needed at each future peak (total cores and bytes, and pods for a fixed workload), not today's request; every line still to come bounds a lasting recommendation; inside a peak's window there is no reduction at all; a workload whose floor is not known (no completed review, `floorIncomplete`) gets no recommendation. Without a Coach, no floor is invented: the recommendation stops at the observed usage with its headroom and at a fixed minimum. Spec 19 states the same contract on its side.

8. **TakeCare's own agents' cost** is read from the `takecare_usage_*` counters over the review's window, in the Prometheus the platform names for usage and cost (ADR 0017 §3), with the operator's own client. The customer's own agents' cost through the gateway waits for their Bib (1.x).

9. **Levels.** `Apprentice`: weighs and prices, in its record and a review channel. `Practitioner`: adds a menu derived one to one from the findings (requests, replicas, removals as recommendations), each judged by a person with a `TakeCareVerdict`; no tool beyond `read`. `Expert`: applies resizes alone within its Ration, through `act` tools listed one by one, on a writing path that gets its own ADR before any code; it never deletes a volume or a workload.

10. **No recording rules in 1.0**, as ADR 0031 decides for the Coach and the Nutri together (it amends ADR 0017 §5); this ADR refers to it. Queries run at review time, bounded per query and per namespace, measured on the bench.

## Consequences

- Two new kinds, `TakeCareNutri` and `TakeCareCostReview`, with their CEL rules and CRDs in the `takecare-crds` chart, and a new connector type `cost`; later, `TakeCareVerdict`'s `targetRef.kind` admits `TakeCareCostReview` (`Practitioner`).
- The operator's generated RBAC gains its own kinds, behind the product owner's go on the exact rules; the read of `TakeCareCoach` and `TakeCarePeakReview` comes with the Coach's first lot. No customer-namespace right, no change to the add-ons' rules.
- Two new gateway rules on the Nutri's routes (metrics and cost), measured on the chart smoke at each agentgateway version; the operator's MCP client admits the Nutri's three tools on its own routes only; the Ranger's enums and caps gain `TakeCareNutri`.
- A customer who wants the Nutri runs OpenCost (or already does) and a Prometheus that holds kube-state-metrics and cAdvisor series with their default names; a missing family is a blind spot, never a finding. The how-to gives OpenCost's install at the pinned version and how to connect an existing one. Pod-level resources are a known limit in 1.0.
- The demo grows by OpenCost's exporter and node-exporter, pinned in `hack/versions.env`, their memory measured against the demo's 6 GiB check before the lot merges.
- The figures depend on OpenCost's pricing configuration (list prices, custom prices, or its documented defaults), which the Nutri cannot see: the report says the figures are OpenCost's model of what the scope reserves, not a bill.
- The Coach's spec carries the same floor contract (spec 20 §8, spec 19 §6.3 and §8); the two pull requests agree before either is accepted.
- The Nutri is benched and homologable on the demo's waste scenery (spec 20 §15). Whether it joins the 1.0 release gate is spec 15's amendment to make, decided together with the Coach's.
- Specs 05 (the `cost` type and the `opencost` preset), 06 (§4: the `billing` type stays for 1.x; the Nutri's perimeter in its open questions is answered for 1.0) and 07 (§05) need amendments when this ADR is accepted. They are not edited in the pull request that proposes it.

## Rejected alternatives

- **The cloud bill in 1.0.** Out by the product owner's rule; it also needs the `billing` type, the cloud grounds' connectors and their credentials, none of which 1.0 ships.
- **A cost model of the Nutri's own** (prices per vCPU, GiB and load balancer typed into the Nutri), proposed in the first version of this ADR. It made the figures depend on numbers a team types once and forgets, and duplicated what OpenCost does with its provider pricing and custom prices. Superseded by the product owner's decision.
- **Installing OpenCost with TakeCare's chart in production**, or inside the embedded observability stack. OpenCost reads the customer's whole cluster and needs a Prometheus of the customer's workloads; installing it would make TakeCare own a building block and its cluster-wide reads (against ADR 0001 and ADR 0017 §2), and a second OpenCost next to a customer's would price the same cluster twice. The customer installs it, or already has it; the demo installs it as scenery.
- **OpenCost's own rightsizing (`get_efficiency`).** Its recommendations rest on averages and a buffer, with no floor, no threshold and no p95; a recommendation a person acts on must be the collector's, reproducible and benched against the Coach's floor.
- **Usage from OpenCost instead of Prometheus.** Its allocations give costs and hours over a window, not the 95th percentile or the maximum a recommendation needs.
- **A silent fallback when OpenCost is missing** (quantities only, or default prices). A Nutri that cannot price must say so in its readiness, not publish a quieter review.
- **Figures from the model.** A model's arithmetic varies between runs and cannot be checked by a pattern; a cost figure a person acts on must be reproducible, and the bench must be able to score it exactly.
- **Giving the agent `execute_query` or OpenCost's tools.** Arbitrary PromQL or cost queries from a model read beyond the scope, load the customer's Prometheus and OpenCost, and make the review's facts depend on the run. The facts are the collector's; the agent reads them.
- **The Ration as a kind of its own.** One more kind for an envelope that belongs to one Nutri's scope and changes with it; a field is validated by the same pull request.
