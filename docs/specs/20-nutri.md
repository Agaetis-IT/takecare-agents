# 20 — The Nutri: Kubernetes cost control, Apprentice first

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-06 |
| Release | `Apprentice` in 1.0 (lots NU1a1 to NU4); `Practitioner` proposed for 1.0 as lot NU5, off the release candidate's critical path (open question 1); `Expert` later. Kubernetes only in 1.0: no cloud bill. OpenCost optional: savings in quantities always, priced when a cost source is bound (ADR 0043) |
| Related decisions | ADR 0001, 0004, 0006, 0008, 0009, 0013, 0014, 0015, 0016, 0017, 0018, 0021, 0023; the Coach's role ADR (0031, accepted with spec 19); the Nutri's role ADR (0032), accepted with this spec; ADR 0043 (OpenCost optional, the Ration in resources); specs 00, 01, 02 (§4, §5), 05, 06 (§2, §3, §5, §6, §11), 07 (§05), 08, 09 (§4), 10 (§4, §8), 12 (§4), 13, 14, 15, 19 (the Coach, written beside this one) |
| Amended | Accepted (issue #498, pull request #503, ADR 0035): §8, the floor contract's **Lapses** bullet names a CPU request a `VerticalPodAutoscaler` moves, in the same words as spec 19 §8. Accepted (ADR 0043): OpenCost becomes optional and the Ration gains a form in resources, in §1 to §7, §9 to §11, §13 to §19 |

Numbering: the Coach's spec, written at the same time, takes number 19 and ADR 0031; this spec takes 20 and ADR 0032.

## 1. Purpose

The Nutri (cost control) spots what the platform pays for and does not use, and puts a figure on it, without weakening production. Its equipment is the Ration: the envelope a team validated, in money or in reserved resources, which the Nutri adjusts within and never exceeds (spec 06 §11).

It weighs two things and compares them:

- **what is reserved**: the requests of every container in its scope, the replicas each workload keeps and the volumes claimed, read from the cluster's own metrics (kube-state-metrics) and objects;
- **what is used**: each container's CPU and memory over a window, read from the kubelet's container metrics (cAdvisor), and whether a volume is mounted.

The difference is waste, and the Nutri always states it **in quantities**: CPU cores, memory GiB and disk GiB reserved and not needed. **OpenCost, when bound, prices it**: the Nutri then reads the scope's costs and each workload's unit prices from one or more OpenCost instances, through a `cost` connector behind the gateway (§6), and the same findings also carry a monthly saving. Without a cost source the Nutri works the same way and reports no money (§6.5). It also reports the cost of TakeCare's own agents, from the usage the platform already measures (ADR 0006), with or without OpenCost (§9).

The product owner's decisions, quoted:

- "Les deux en 1.0, rc vers fin février, specs lancées maintenant": the Coach and the Nutri are both in 1.0, the release candidate around the end of February, their specs started now. The rule for 1.0 is Kubernetes only: the Nutri reads waste inside the cluster and no cloud bill; Azure and the other clouds come in 1.x (§12).
- "OpenCost obligatoire pour le Nutri", "car le nutri est le vrai pilier […], il faut qu'il soit solide. Après si opencost est déjà déployé chez un client il faut peut-être laisser la possibilité de s'y connecter voire de cumuler les 2 si besoins de couvrir un périmètre plus large, le réutiliser": this first decision made OpenCost a required cost source. The second decision below makes it optional; the rest of this one holds: a customer's existing OpenCost can be connected and reused, and several sources can be combined (§6.3).
- "Amender la spec 20 : quantités toujours, prix et Ration en argent si OpenCost", to the question "On rend OpenCost optionnel pour le Nutri ?": OpenCost is **optional**. Without it, the Nutri works and reports its savings in quantities (CPU cores, memory GiB, disk GiB); with it, the same findings are also priced, and the Ration may be written in money. Every check of the catalogue (§5) detects from kube-state-metrics and cAdvisor alone; OpenCost only prices.
- "si on a besoin dès le niveau apprenti alors je donne mon Go pour une Ration exprimée en ressources sur la 0.11 avec l'implémentation du Nutri": the Ration, which the Nutri compares with its total from `Apprentice` on (§7), gets a form in resources (reserved CPU, memory and storage), built in 0.11 with the Nutri, so that a Nutri without OpenCost has one too (§3, §7). ADR 0043 records both decisions and amends ADR 0032's decisions 5 and 6.

## 2. Scope for 1.0

In 1.0:

- `TakeCareNutri` (§3) at `Apprentice`: the deterministic catalogue of §5, in quantities always and priced by OpenCost when a cost source is bound (§6), compared with the Ration in resources or in money (§7) and bounded by the Coach's floor (§8), and the cost of TakeCare's own agents (§9);
- `TakeCareCostReview`, one record per review (§4), published through the `report` connector (§11);
- the connector type `cost` and the chart's `opencost` add-on, which renders a connector to an OpenCost and deploys nothing (§6.1);
- an agent pass that explains and ranks the collector's facts and never adds a figure (§10);
- its bench and its scenarios on the demo's scenery, with OpenCost in the demo stack and one scenario without a cost source (§15), so that the Nutri can be homologated (spec 15).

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
    cost:                                 # optional, zero to four OpenCost sources (§6); without one, no money figure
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
    window: 168h                          # 30m to 720h (30 days); the usage read, the costs read, and the period of the agents' cost
    timeout: 15m
    headroom: 20                          # percent kept above usage in every recommendation, 0 to 100
    thresholds:
      cpu: 100m                           # a finding needs at least this much CPU to win back per replica ...
      memory: 128Mi                       # ... or this much memory ...
      relative: 30                        # ... and at least this percent of the request
  currency: USD                           # ISO 4217: the currency the bound OpenCost sources price in (§6.2)
  ration:                                 # optional; the validated envelope (§7): resources, money, or both
    resources:                            # the scope's reserved total, at most; with or without a cost source
      cpu: "40"                           # Kubernetes quantities above zero; any of the three, at least one
      memory: 160Gi
      storage: 1Ti
    monthly: "4000"                       # above zero, in spec.currency; only with a cost source bound
```

CEL rules:

- `scope` takes `namespaces`, `entities` or both, at least one selector (spec 06 §1); `scope.namespaces` holds at most 64 names. The bound applies to the **resolved** set too: a scope whose entities resolve, at review time, to more than 64 namespaces is not reviewed; the review ends `Failed` with reason `ScopeTooLarge`, naming the count, and `Ready` says so until the scope shrinks. 64 is a bound of the gateway's argument rules (§5.6, §6.4).
- `connectors.metrics` is exactly one name; `connectors.cluster` holds one to sixteen; `connectors.cost` is optional and holds zero to four entries, each with a `connector` and a `clusterId` (1 to 63 characters of `[A-Za-z0-9._-]`); at most one entry has no `namespaces`; no namespace appears in two entries' `namespaces`; every entry names the same `clusterId` (one cluster per Nutri, below).
- A cost entry's `namespaces` that names a namespace outside the **resolved** scope is ignored, with a Warning event `CostNamespaceOutOfScope` naming the entry and the namespace, emitted by each review that meets it, and the review's `costSources` lists it under that entry's `ignored`. It is not refused: the scope resolves at review time, and an entity of the Map can move a namespace out of it without any change of the Nutri; refusing would stop the pricing of the whole scope for a stale name, while ignoring it changes no figure (the partition below is over the scope's namespaces only). The Warning keeps the stale entry visible until the team removes it.
- `currency` is three upper-case letters, `USD` by default; `ration.monthly` is a decimal string with at most six decimals, as the platform's model `pricing` (spec 01), and above zero: the pattern admits no sign, and a CEL rule refuses a value whose digits are all `0` (`!self.matches('^0*(\\.0*)?$')`).
- `ration` holds `resources`, `monthly` or both, at least one. `ration.resources` holds `cpu`, `memory` or `storage`, at least one, each a string holding a Kubernetes quantity **above zero**, checked with the Kubernetes CEL quantity library: `isQuantity(self) && quantity(self).isGreaterThan(quantity('0'))` (the library's `sign` is a function, not a method: `quantity(self).sign()` does not compile). A string, not a `resource.Quantity` field, because a `resource.Quantity` is int-or-string in the schema and CEL would then have to branch on its type. Every line is above zero, the money line included, because a line's `used` percent divides its total by it (§7), and a Ration of zero says nothing a team could hold: a scope that may reserve nothing has no Nutri to run. `ration.monthly` is refused when `connectors.cost` is absent or empty: a Ration in money with no price to compare it with would be `Unknown` forever, a mistake CEL can name at once (`ration.monthly needs connectors.cost`). `ration.resources` needs nothing besides the metrics connector. Why both forms may stand together, not exactly one: §7 and open question 13.
- `review.window` is a duration of 30 minutes to 30 days, `168h` by default, written in hours, minutes and seconds: Kubernetes durations have no day, so `7d` is refused and the message says so; the bench uses 30 minutes (§15), a team a week or more.
- `contentTools` is refused when not empty: no tool the Nutri needs carries payload.
- A schedule with a time zone is refused and `none` plans no review, as for the Kiné and the Mécano (spec 11 §2, spec 12 §2).

**One cluster per Nutri.** The metrics connector reads one Prometheus, so one cluster. The `cluster` connectors must read that cluster; on a named cluster (ADR 0016) the namespaces are that cluster's; every `cost` entry names that cluster's OpenCost `clusterId`. A team with several clusters declares one Nutri per cluster in 1.0; the Rations then add up (open questions 4 and 11).

**Two Nutris whose scopes overlap**: the later one gets `Ready` False with reason `ScopeOverlap`, naming the other, as two Mécanos do. A workload is weighed once, and its saving counted once.

Status: the shared `RoleStatus` (conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`, `ScheduleValid`), plus `lastReview`, `lastReviewTime`, `nextReviewTime`, `pendingTrigger`, and two conditions of its own. The first is absent without a Ration:

- `RationRespected`: depends on the Ration's lines, each stated line of `ration.resources` (`cpu`, `memory`, `storage`) and `ration.monthly`, compared as §7 says. False with reason `RationExceeded` when a line whose total is complete is above it, naming the lines; else `Unknown` with reason `TotalIncomplete` when a blind spot of the last review touches a stated line's total (§5.7, §6.5), since a partial total can neither pass nor fail; else True. A known excess wins over an unknown line: it is a fact the team must see.

The second is always present:

- `Priced`: whether the Nutri's sources can price its whole scope. True with reason `ScopePriced` when at least one cost source is bound and every namespace of the scope is priced by a bound, `Ready` source (§6.3). False with reason `NoCostSource` when `connectors.cost` is empty: the Nutri reports quantities only, by the team's choice, and this is not a fault (no `Degraded`, no Warning event). False with reason `CostSourceNotReady` or `NamespacesNotPriced` when sources are bound and some of the scope is not priced (below): a fault, said as such. Whether a given review was priced is the record's (§4, `status.pricing`): a source `Ready` at the Nutri's reconcile can still fail inside a review.

**Which reason wins.** A condition carries one reason, and several causes can hold at once (a bound source not `Ready`, a namespace no source names, a namespace no `cluster` connector reads). The reason is the first that holds, in this order, and the condition's message names **every** cause that holds, each with its connectors or namespaces:

- `Priced` False: `NoCostSource` (alone by construction: no source, so no other pricing cause), then `CostSourceNotReady`, then `NamespacesNotPriced`;
- `Degraded` True: `CostSourceNotReady`, then `NamespacesNotPriced`, then `BlindSpots`. A source that is down is named first because it is the cause most likely to have changed since the last review, and the one a team fixes outside its Nutri.

**Readiness by coverage** (ADR 0014): the Nutri is `Ready` when its scope is not empty and resolves to at most 64 namespaces, a metrics connector is bound and `Ready`, and every namespace of its scope is read by a bound `cluster` connector. A cost source is no longer a condition of `Ready` (ADR 0043): pricing is the subject of `Priced`.

- Without a metrics connector, `ConnectorsReady` is False with reason `MetricsConnectorMissing`: without usage, nothing can be weighed. While the Nutri is not `Ready`, no review starts: a due schedule is skipped with a Warning event `ReviewSkipped` naming the reason, and an on-demand review waits `Queued` with that reason.
- **Without a cost connector**, the Nutri is `Ready`, `Priced` False with `NoCostSource`, and its reviews run in quantities only (§6.5).
- **With a bound cost connector not `Ready`** (its OpenCost unreachable, its type not `cost`, its tools not discovered), the Nutri stays `Ready`. A bound connector whose type is not `cost` is treated as an outage on purpose, not refused nor ignored: the team named it to price its scope, so its prices are missing and the conditions say so, as for any source that cannot answer; the message names the wrong type. Its reviews run, but the fault is loud: `ConnectorsReady` names the connector (reason `ConnectorsDegraded`), `Degraded` is True with reason `CostSourceNotReady`, `Priced` is False with the same reason, naming the connector and the namespaces it prices, and each review lists those namespaces as the blind spot `CostSourceUnreachable`, which makes the priced total incomplete and a Ration in money `Unknown` (§6.5). Why not "not `Ready`", as before: the quantities need no price, and stopping the reviews would lose them for a fault of pricing alone. Why not a quiet switch to quantities: a team that bound a source asked for prices, and a review without them must say so in the conditions, the record and the report, every time.
- **A namespace of the scope no bound source prices**, when sources are bound (every entry names its `namespaces` and none covers it, §6.3): `Priced` False and `Degraded` True, each with reason `NamespacesNotPriced` naming them, and each review lists them as the blind spot `CostNamespaceUnpriced` of the priced total (§6.5). Their quantities count in every resource line as any namespace's.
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
  sendContextID: 5b0c...                                  # the last send to the engine, written before it (§10)
  metricsRoute: { connector: prometheus, ruleDigest: "sha256:...", verdict: Proven, checkedAt: "..." }   # the canaries' proof (§5.6)
  costRoutes:                                             # the same for each cost route, by connector (§6.4)
    - { connector: opencost, ruleDigest: "sha256:...", verdict: Proven, checkedAt: "..." }
  evaluatedAt: "2026-12-07T06:00:12Z"
  window: { start: "...", end: "...", covered: 98 }      # percent of the window the metrics cover (§5.7); absent when not measured
  pricing: Priced                                         # Priced, NoCostSource or PricesUnavailable (below)
  costSources:                                            # which source priced which namespaces (§6.3); empty without a cost source
    - { connector: opencost, clusterId: default-cluster, namespaces: [shop, shop-staging], ignored: [] }
  totals:                                                 # the scope's reserved and used resources, and their cost over a month when priced
    - { resource: cpu,     requested: "38.5",  used: "9.1",  unit: cores,  monthlyCost: "871.15" }
    - { resource: memory,  requested: "142",   used: "61",   unit: GiB,    monthlyCost: "414.64" }
    - { resource: storage, requested: "900",   unit: GiB,    monthlyCost: "96.00" }
    - { resource: other,   monthlyCost: "54.75" }        # OpenCost's total minus the three lines above (GPU, network, load balancers); priced only
  monthlyCost: "1436.54"                                  # the sum, in spec.currency; priced only
  savings:                                                # one saving per object and resource (§5.5)
    resources: { cpu: "12.4", memory: "38", storage: "50" }   # always: cores, GiB, GiB of requests and claims won back
    resourcesIncomplete: false                            # always: true when a blind spot of the reads touches the scope (§5.7)
    monthly: "512.30"                                     # priced only (pricing: Priced)
    currency: USD                                         # priced only
    monthlyIncomplete: false                              # priced only: true when part of the scope's money is missing (below)
    label: "512.30 USD/mo"                                # the SAVINGS column, written by the operator (below)
  ration:                                                 # one entry per stated line of spec.ration, in a fixed order (§7)
    lines:
      - { line: cpu,     ration: "40",   total: "38.5", used: 96 }   # ration and total in the line's unit; used in percent
      - { line: monthly, ration: "4000", total: "1436.54", used: 35 }
      # - { line: monthly, ration: "4000", incomplete: true }       # a line whose total is not known: no total, no used
    label: "96% cpu"                                      # the RATION column (below)
  agents:                                                 # TakeCare's own agents over the window (§9)
    - { role: TakeCareDoc, name: ops, tokens: 1840000, cost: "4.12", currency: USD }
  agentsOmitted: 0                                        # the agents past the first 100
  findings: [ ... ]                                       # §5.1, the first 100 by saving
  findingsTotal: 3                                        # every finding, those omitted included: the FINDINGS column
  findingsOmitted: 0
  top: [NUT-01/shop/Deployment/cart/app]                  # the report's findings, by id, in the agent's order, at most ten (§10, §11)
  ignored: 2                                              # objects with the opt-out label (§5.5)
  summary: "..."                                          # the agent's text, at most 2,048 characters (§10)
  blindSpots: [ ... ]                                     # §5.7, the first 1,000
  blindSpotsOmitted: 0                                    # the blind spots past them
  published: { ... }                                      # as the investigation's (spec 02)
```

Figures are decimal strings of at most six decimals, computed by the operator, never by the model. The `other` line may be below zero: OpenCost's `totalCost` carries adjustments its CPU, memory and volume costs do not (`core/pkg/opencost/allocation.go` at v1.121.5). A month is 730 hours; a cost read over the window is projected to a month by `× 730 / the window's hours`. `used` is the window's 95th percentile for CPU and its maximum for memory (§5.2).

**What a restart must not lose.** Three kinds of facts are in the record because the operator cannot find them again: `metricsRoute` and `costRoutes`, what the review's canaries found on each route (§5.6, §6.4), `verdict` being `Proven`, `LetThrough`, `ToolListRefused` or `NotChecked` as on the Coach's review (spec 19 §11); `sendContextID`, by which the task of a send is looked up before any new send (§10); and `top`, the agent's order of the report's findings (§10). `agentsOmitted`, `findingsOmitted` and `blindSpotsOmitted` say what each bounded list leaves out: a cut list never reads as a complete one.

**Quantities always, money when priced.** A review is **priced** when at least one namespace of its scope got a price from a bound source. `status.pricing` says which of three states the review is in, and each state fixes what the record, the column, the metric and the report hold:

| `pricing` | When | Money fields | `SAVINGS` label | `takecare_nutri_savings` (§14.3) | The report's fixed sentence (§11) |
|---|---|---|---|---|---|
| `NoCostSource` | `connectors.cost` empty | absent | quantities | no series | "not priced: no cost source is bound; savings in reserved CPU, memory and disk" |
| `Priced` | sources bound, at least one namespace priced, all of them or part | written, over the namespaces priced; `monthlyIncomplete` true when part of the money is missing | money | set | "priced by OpenCost at the prices it is configured with: a model of what the scope reserves, not a bill" (§6.2) |
| `PricesUnavailable` | sources bound, **no** namespace priced: each bound source either fails (not `Ready`, unreachable, its route unproven, its cluster unknown, its window short, its answer too large, or with no allocation: `CostSourceUnreachable`, `CostRouteUnproven`, `CostClusterUnknown`, `CostWindowShort`, `CostAnswerTooLarge`, `CostNoAllocation`, §6.3, §6.5) or covers no namespace of the scope (every namespace `CostNamespaceUnpriced`) | absent | quantities, then `(prices unavailable)` | no series | with at least one failing source, "not priced: no price from the cost sources (`<connector>`: `<reason>`); savings in reserved CPU, memory and disk", one `<connector>`: `<reason>` pair per failing source, comma-separated; with none, "not priced: no bound cost source prices a namespace of the scope (`CostNamespaceUnpriced`); savings in reserved CPU, memory and disk" |

- **Money fields** are `savings.monthly`, `savings.currency`, `savings.monthlyIncomplete`, `monthlyCost`, the totals' `monthlyCost`, the `other` line, and the findings' `unitPrice` and `saving.monthly` and `saving.currency`. "Absent" means not written, never `"0.00"`: a zero would read as "nothing to win" or "costs nothing".
- **`savings.resourcesIncomplete`** is always written: true when a blind spot of the reads (§5.7) touches the scope, so that some requests or claims are not known and the quantities are a lower bound.
- **`savings.monthlyIncomplete`**, written only when priced, stands for the money of the review, `savings.monthly` and `monthlyCost` alike: true when a blind spot of the reads touches the scope, when a namespace was not priced (a blind spot of the prices, §6.5, `CostNamespaceUnpriced` among them), or when a workload got no allocation of its own ("not priced by OpenCost", §6.2). It is the flag of the money line; `resourcesIncomplete` is the flag of the three resource lines.
- **No series and a series removed.** In `NoCostSource` and `PricesUnavailable` the operator exports no `takecare_nutri_savings` series for the Nutri, and **deletes** the one it exported for an earlier priced review (a source removed, or failing since), so that a dashboard never shows last month's money as this week's.

`savings.resources` holds the requests and the claims' sizes the findings win back, after the one-saving rule of §5.5: `cpu` in cores, `memory` and `storage` in GiB, as decimal strings with at most three decimals; a resource with nothing won back is `"0"`, never absent.

Printer columns: `PHASE`, `TRIGGER`, `FINDINGS`, `SAVINGS`, `RATION`, `PUBLISHED`, `AGE`. A printer column is one JSONPath with no condition, so `SAVINGS` reads `.status.savings.label` and `RATION` `.status.ration.label`, two strings the operator writes:

- `SAVINGS` in `Priced`: `<monthly> <currency>/mo`, for example `512.30 USD/mo`; with `monthlyIncomplete` true, followed by a space and `(incomplete)` (`512.30 USD/mo (incomplete)`). In `NoCostSource` and `PricesUnavailable`: the three quantities, `<cpu> CPU, <memory>Gi, <storage>Gi disk`, for example `12.4 CPU, 38Gi, 50Gi disk`, a line at `0` left out and `none` when all three are; with `resourcesIncomplete` true, followed by a space and `(incomplete)`; in `PricesUnavailable`, then a space and `(prices unavailable)` (`12.4 CPU, 38Gi, 50Gi disk (incomplete) (prices unavailable)`), so that a review whose prices failed never reads like one with no source.
- `RATION`: the stated lines are taken in a fixed order, `cpu`, `memory`, `storage`, then the money line, which the labels name by its currency (`USD`). The label is the line with the highest `used` percent, the first in that order on a tie, as `<used>% <line>` (`96% cpu`, `35% USD`); `over: <lines>` when `RationRespected` is False, the lines over in the same order, comma-separated (`over: cpu,USD`); `unknown` when it is `Unknown`; empty without a Ration.

**Waiting.** A `Queued` review that cannot start says why in `status.reason` (`NutriBusy`, `QueueFull`, `MetricsConnectorMissing`, `Paused`), as the Mécano's. A missing or failing cost source never holds a review back (§3). One review runs at a time per Nutri.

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
      used: { cpu: "0.21" }                    # the window's 95th percentile, per replica (§5.2); of all the replicas together for NUT-08 (§5.5)
      recommended: { cpu: "300m" }             # used × (1 + headroom), above every floor (§5.2, §8); `replicas` for NUT-08
      unitPrice: { cpuCoreHour: "0.0316" }     # and memoryGiBHour: from OpenCost, for this workload (§6.2); priced only
      saving: { quantity: { cpu: "6.8" }, monthly: "155.24", currency: USD }   # quantity always; monthly and currency priced only
      floor: none                              # none, Coach or Minimum: what set the recommendation (§8)
      # floorReason: NotReviewed               # only when the Coach's floor is not known: why (§8)
      firstSeen: "..."
      text: "..."                              # the agent's explanation, at most 512 characters (§10)
```

- An id longer than 253 characters keeps its check and the first 16 hex digits of the SHA-256 of the rest.
- `status.findings[]` holds the first 100 findings by monthly saving, then by id; in a review not priced, or for findings with no price, by the saving's CPU, then its memory, then its storage, then by id; priced findings come before findings without a price; the rest are counted in `findingsOmitted` and kept in no other place.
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

The claim's size is `kube_persistentvolumeclaim_resource_requests_storage_bytes`; it is the finding's saving in quantities (`storage`), priced or not; its cost, when a source prices the namespace, is OpenCost's for the volume bound to it (§6.2). A volume's saving never says to delete its data: the remedy says to check it holds nothing needed, then to delete the claim, a person's action. A CronJob that mounts a claim at each run mounts it during the window when it runs within it; a claim used less often than the window is a false finding the how-to explains: lengthen the window, or label the claim.

**Deferred to 1.x**: a released volume still kept (formerly NUT-06: cluster-scoped, and not reproducible on k3d, whose local-path provisioner deletes a volume with its claim) and a load balancer with nothing behind it (formerly NUT-07: kube-state-metrics' default collectors in the demo's chart do not include EndpointSlices, and a listing of EndpointSlices is a point in time, not a window). Their ids are not reused.

### 5.5 Replicas, one saving per object, and the opt-out label

| Id | Check | Finding when | Reasons |
|---|---|---|---|
| **NUT-08** | Replicas above need | A Deployment or StatefulSet without a HorizontalPodAutoscaler, with at least 3 replicas over the whole window, whose summed CPU and memory usage (as §5.2, summed over the pods) would fit in fewer replicas at their **recommended** requests (NUT-01 and NUT-02's recommendation when they give one, else the current requests) with the headroom kept | `FixedReplicasAboveNeed` |

The recommended replica count is never below 2 for a workload that runs 2 or more, and never below the Coach's floor (§8). An HPA's replicas are never weighed in 1.0 (the floor of an HPA may be there for a peak, which the Coach knows; open question 12).

**One saving per object and resource.** A workload can meet several checks; its saving is counted once:

- NUT-03 or NUT-04 on a workload supersede NUT-01, NUT-02 and NUT-08 on it: the whole request is the saving, and the others are not listed;
- otherwise NUT-08's saving is the replicas removed times the recommended requests, and NUT-01 and NUT-02's savings are counted on the replicas that remain;
- `savings.resources`, `savings.monthly` when priced, and the report sum these savings (the Ration compares the totals, not the savings, §7), never the findings' raw figures. A unit test builds an object that meets NUT-01, NUT-02, NUT-03 and NUT-08 and checks that the sum equals its whole request, once, in quantities and, with a fake source, in money.

**The opt-out label.** A team marks an object it keeps on purpose with the label `takecare.agaetis.fr/nutri: ignore` (a Deployment, a StatefulSet, a claim). The collector reads labels through the `cluster` connector's listing (`resources_list`), as the Intendant's import does (spec 10 §4): of each object it keeps its kind, namespace, name and that one label, nothing else. An ignored object is counted in `status.ignored`, never listed as a finding.

### 5.6 How the metrics are read

The collector calls one tool of the metrics connector, `execute_query` (mcp-prometheus v0.17.0, an instant query; the subqueries of §5.2 run in it), with queries **rendered from a fixed, versioned catalogue**, `internal/nutri/collect/queries.yaml`, golden-tested, as the Coach's (spec 19 §4.2). The window and a namespace of the scope are its only parameters, each checked against its pattern before rendering. It reads `container_*` series from the kubelet's cAdvisor endpoint and `kube_*` series from kube-state-metrics, as the Prometheus the metrics connector names scrapes them.

- **Aggregated in Prometheus, one namespace at a time.** Each query aggregates by workload and container in PromQL (the owner joins above), for one namespace, and returns at most 200 series (`topk` by the waste the family measures). The add-on cuts an answer at 50,000 characters and has no paging (spec 10 §4): an answer cut or timed out is a blind spot `AnswerCut` of that namespace and family (the Coach's name for the same cause, spec 19 §4.2), and one that reaches 200 series is `SeriesBound`; neither is ever a partial pass.
- **Load.** A week's 95th percentile of CPU is a subquery over the window; one review asks about eight queries per namespace. Each query carries a `timeout` of 30 seconds, the most the rule admits; a timeout is `AnswerCut`. The bench and the demo measure a review's queries' duration. Recording rules: none in 1.0, as ADR 0031 decides for both roles (it amends ADR 0017 §5); ADR 0032 refers to it (open question 3).
- **The agent gets no metrics tool.** The metrics route serves the collector's query tool only, and the agent's tool list does not name it (spec 10 §8 does the same for `get_rules`, spec 19 §9 for the Coach).
- **One mechanism with the Coach and the Intendant.** The route rule, its client check, its canaries and its blind spot are one shared package, `internal/callrule`, extracted from the Intendant's call rule (`internal/controller/intendant/callrule.go`) by whichever of the Coach's lot CO2 and the Nutri's lot NU1b1 lands first; the other reuses it. The package takes, **per catalogue**, the tools it uses and **that catalogue's own closed key set**: there is no key set shared across roles, and no union of them, so one role's keys never loosen another's rule. Per route it renders:
  - the route's MCP authorization, naming the catalogue's tools only, and **fail-closed** as the Intendant's (spec 10 §8): the route stops admitting the tools by name while the gateway's status refuses the rule, and from a review whose canary was let through until a later review's canaries are refused again. The review writes what its canaries found in `status.metricsRoute`, before any query, so that the route stays closed across an operator restart;
  - a route-level authorization (`traffic.authorization`, action `Require`, a policy `<route>-calls`) that admits, for the Nutri's metrics route, `execute_query` with the closed keys **`query` and `timeout`** only. Never `execute_range_query`, never `start`, `end` or `step` (neither the Coach nor the Nutri calls the range tool), never `time`, `limit`, `prometheus_url`, `org_id`, `unlimited`, `stats` or `lookback_delta`. `timeout` is bounded from `1s` to `30s` by an anchored pattern. The package bounds `limit` from 1 to 2,000 for a catalogue that admits it (the Coach's); the Nutri's does not. A `query` must match one of the catalogue's shapes, each compiled from `queries.yaml` into an anchored RE2 pattern in which the window has its own pattern and the namespace is the **alternation of the scope's namespaces, written literally** (`(shop|shop-staging)`, each name quoted for RE2), and nothing else is free. A change of the scope rewrites the rule and raises its generation; the next review proves it again before reading;
  - the same rule in the operator's client, checked before each call: two layers, as ADR 0008 asks. The client admits `execute_query` on a Coach's or a Nutri's metrics route only, each with its own key set, and refuses it everywhere else;
  - the proof: the rule counts as enforced only once the gateway has `Accepted` and `Attached` it at its current generation **and** the review has seen it refuse **three canaries**, each with the rule's 403 (not the tool list's refusal, a 400 or a JSON-RPC `-32602` on a closed route, which proves nothing about the arguments): an off-catalogue query (`up`) with the closed keys, which proves the query-shape clause; a catalogue query with one extra key, `takecare_canary`, which proves the closed-key clause; and a catalogue query sent to a tool that does not exist, `takecare_canary`, which proves that the 403 is the gateway's (spec 19 §11). One of the first two alone would leave the other clause unproven. Until then every check that needs the route is a blind spot **`MetricsRouteUnproven`**, the one name both specs use, and `ConnectorsReady` names it (reason `ConnectorsDegraded`) while the Nutri stays `Ready`. The canaries' answers are dropped unread;
  - **one table of cases** for both of the Nutri's routes (§6.4), run by the client's check, a cel-go unit test of the rendered rule and the chart smoke, as spec 10 §8 does with `internal/mcp/testdata/`: every catalogue shape admitted on a scope namespace; the same shape refused on a namespace outside the scope; `up`, an extra key, each refused key, each key of the other role's catalogue (the Coach's `limit` on the Nutri's route, the Nutri's keys on the Coach's), `execute_range_query`, `timeout: 31s` and a value breaking out of its quotes refused.
- **Size of the rule.** The rule's CEL grows with the templates times one literal alternation of the scope's namespaces, at most 64 (§3). Lot NU1b1 reads the CEL page of agentgateway 1.7.x for any limit on an expression's size or cost, records it under "Upstream docs read", and measures the rule on the chart smoke at the bound, 64 namespaces in every template; if a limit binds, the rule is restructured within the documented limits and approved again with its text, never loosened.
- **What a query never reads**: a label value beyond the namespace, workload, container, claim, volume, storage class and phase it groups by; never a series of the `secrets` collector of kube-state-metrics, never a log.

### 5.7 Blind spots

`status.blindSpots[]` lists what the review could not weigh or price, each `{namespace, family, reason}`, from a closed list:

- the reads: `ConnectorMissing` (no `cluster` connector reads the namespace: the opt-out label is not read there, which the review says), `ConnectorNotReady` (a bound connector that does not answer; the Coach's name for the same cause), `MetricsRouteUnproven`, `KubeStateMetricsMissing` (no `kube_pod_info` series for the namespace), `ContainerMetricsMissing` (no `container_cpu_usage_seconds_total` series), `NetworkMetricsMissing` (§5.3), `AnswerCut` (an answer cut by the add-on or timed out; the Coach's name), `SeriesBound`, `PartialWindow`;
- the prices (§6.5), only when at least one cost source is bound: `CostRouteUnproven`, `CostSourceUnreachable`, `CostClusterUnknown`, `CostNoAllocation`, `CostAnswerTooLarge`, `CostWindowShort`, `CostNamespaceUnpriced` (a namespace no bound source prices, §6.3). A Nutri with no cost source has no price blind spot: not pricing is its stated choice (`Priced` False, `NoCostSource`), not a gap;
- the agents' line: `UsageNotScraped` (§9).

**Coverage of the window.** The collector measures what share of the window kube-state-metrics' scrape covers (the `up` series of its job). Under 90 %, the review is `PartialWindow`: NUT-03 to NUT-08, which say "over the whole window", report no finding and a blind spot instead; NUT-01 and NUT-02 still run on the window covered, which `status.window.covered` gives. A review that could not measure the coverage, its metrics route unproven for instance, leaves `covered` out: 0 would say that it was measured. On the demo, whose Prometheus keeps 12 hours (`retention: 12h`), a window of 7 days is always `PartialWindow`: the demo's Nutri uses a window under 12 hours.

Absence is never a finding and never a pass: a namespace with no kube-state-metrics series is a blind spot, not an empty namespace, and a blind spot on a namespace makes the review's total incomplete (`RationRespected` `Unknown`, §3). Which lines it touches depends on its kind: a blind spot of the reads (above) touches every line, the resources and the money alike, since the requests themselves are not known (`savings.resourcesIncomplete` and, when priced, `savings.monthlyIncomplete`); a blind spot of the prices (§6.5) touches the money only (`monthlyCost`, `savings.monthly`, `ration.monthly`, `savings.monthlyIncomplete`), since the quantities came from the metrics. So a Ration in resources stays decidable when a cost source fails.

## 6. Pricing: OpenCost

OpenCost is the Nutri's only cost source in 1.0, and an optional one: the product owner's decisions (§1, ADR 0043). When bound, it prices what the Nutri weighs; the Nutri ships no price and has no cost model of its own, so without OpenCost it gives quantities and no money (§6.5). Everything in §6.1 to §6.4 applies only to a Nutri with at least one cost source.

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
| Volumes | `get_asset_costs` over the window: each `Disk` asset's `properties.cluster`, `totalCost`, `claimNamespace`, `claimName`, `storageClass` | NUT-05's saving: the asset's cost projected to a month; the claim's size from kube-state-metrics (§5.4), not from OpenCost |
| The Ration | — | the comparison and the condition (§7) |
| TakeCare's agents | — | from `takecare_usage_*` (§9) |

The unit price of a workload is what OpenCost charged it per core-hour and per GiB-hour over the window: the price of the nodes its pods ran on, under OpenCost's `max(request, usage)` rule. A workload with no allocation in the window (created after it, or not seen by OpenCost) gets no price: its findings carry their quantities and no money saving, the review's `savings.monthlyIncomplete` is true, and the review lists them as "not priced by OpenCost" (the workload's own gap, not a blind spot of its namespace).

**Prices are OpenCost's configuration.** On a cloud, OpenCost reads the provider's public list prices; on premises, it uses its custom pricing, and without one its documented defaults (`default.json`, "based on GCP us-central1"). The Nutri cannot tell which: the how-to says so, and the report's fixed sentence names the source ("priced by OpenCost at the prices it is configured with: a model of what the scope reserves, not a bill"). OpenCost's answers carry no currency: `spec.currency` states it, `USD` by default (OpenCost documents its cost series in USD); every source of one Nutri must price in it, which the how-to asks the team to check.

**Arguments**, the only ones the collector sends:

- `get_allocation_costs`: `window` (the review's window as an RFC 3339 pair, `<start>,<end>`), `aggregate` (`cluster,namespace` for the scope's cost, or `cluster,namespace,controllerKind,controller,container` for unit prices), `filter` (`cluster:"<clusterId>"+namespace:"<ns>"`, one namespace of the scope per call), `accumulate: true`. `share_idle`, `include_idle` and the other keys are never sent: idle and shared costs stay out, so that no source adds a cost that is not the scope's own (§6.3). At v1.121.5 an allocation in the MCP answer carries only its `name` (the aggregate key) and its cost, hours and time fields, no properties: the cluster is first in both aggregates so that every name carries it, and the collector checks it (§6.3). The key's format at the pinned version is fixed by a golden test in NU1b2.
- `get_asset_costs`: `window` only. It returns every asset OpenCost holds, every cluster's for a central OpenCost; of a `Disk` asset the collector keeps the five fields above and drops any whose `properties.cluster` is not the Nutri's `clusterId`, and of any other asset nothing. A `Disk` asset has no size field at v1.121.5 (it has `byteHours`, `byteHoursUsed` and `byteUsageMax`): the claim's size is kube-state-metrics' (§5.4).

### 6.3 Several sources, without double counting

A Nutri lists zero to four OpenCost sources in `connectors.cost`, each with the `clusterId` OpenCost gives its cluster (`CLUSTER_ID`, `default-cluster` by default in its chart) and, optionally, the namespaces of the scope it prices.

- **With zero sources, nothing is priced**, and that is the coverage the team chose: every namespace counts in quantities, the review carries no money figure and no price blind spot, `costSources` is empty and `Priced` is False with `NoCostSource` (§3).
- **With one or more sources, every namespace of the resolved scope is priced by at most one source.** A source with `namespaces` prices those; the one source without `namespaces`, if any, prices the rest. Two sources naming one namespace are refused by CEL. So a cost is read once per namespace, by construction, and the review's `costSources` says which source priced which namespaces. A namespace of the scope no source prices (no entry is without `namespaces`, and none names it) is a **blind spot of the priced total**, `CostNamespaceUnpriced`: its quantities count in every resource line, its cost in none, `savings.monthlyIncomplete` is true (it stands for `monthlyCost` too) and a Ration in money is `Unknown`; `Priced` and `Degraded` say `NamespacesNotPriced` (§3). When no namespace of the scope is priced at all, the review is `PricesUnavailable` (§4). It never makes the Nutri not `Ready`, and it is never priced at zero.
- **Each call filters on the cluster**: `cluster:"<clusterId>"` in every allocation filter, so a central OpenCost that reads several clusters through one store (OpenCost's multi-cluster guide: one OpenCost per cluster, `CURRENT_CLUSTER_ID_FILTER_ENABLED`, `PROM_CLUSTER_ID_LABEL`, `CLUSTER_ID`) gives this Nutri's cluster only. Both aggregates put the cluster first, so every allocation's name carries it: an allocation whose cluster is not the `clusterId` is dropped, and the source is a blind spot `CostClusterUnknown` for its namespaces.
- **An empty answer is never a cost of zero.** A wrong `clusterId`, a namespace OpenCost does not see or a store that lost a day all return no allocation, which would read as a namespace that costs nothing inside a total that looks complete. So a namespace of the scope that had pods over the window (`kube_pod_info`, from the metrics connector) and gets no allocation from its source is a blind spot **`CostNoAllocation`** of that namespace, never 0. A namespace with no pod over the window costs 0 and says so.
- **Idle and shared costs are never read** (`share_idle` and `include_idle` off): two sources on one cluster cannot both add the cluster's idle cost to the total.
- **What combining sources gives in 1.0**: reusing a customer's OpenCost for the namespaces it already prices, and the demo's or a second OpenCost for the others (a perimeter priced differently, a team's own instance); and, across clusters, one Nutri per cluster, each bound to the OpenCost of its cluster or to one central OpenCost with its own `clusterId`, whose Rations add up since scopes do not overlap. A single Nutri over several clusters, where the same partition is keyed by cluster as well, is open question 11.
- **A change of source between two reviews** is said in the report ("priced by `<connector>`, the previous review by `<connector>`"), and the savings of the namespaces concerned are not compared with the previous review's.

### 6.4 The cost route's argument rule

The cost route is rendered by the same shared package as the metrics route (§5.6), with its own catalogue, `internal/nutri/collect/costcalls.yaml`, for a Nutri with at least one cost source; a Nutri with none has no cost route, no cost rule and no cost canaries, and `ConnectorsReady` names nothing about cost:

- the MCP authorization names `get_allocation_costs` and `get_asset_costs` only, fail-closed as above, on the proof the review writes in `status.costRoutes`, one entry per cost connector;
- the route-level rule admits, for `get_allocation_costs`, the keys `window`, `aggregate`, `filter` and `accumulate` only, `window` matching an RFC 3339 pair, `aggregate` one of the two values of §6.2, `filter` the pattern of §6.2 with the Nutri's `clusterId` written literally and the alternation of the scope's namespaces written literally (as §5.6), `accumulate` true; for `get_asset_costs`, the key `window` only;
- the client checks the same rule (the client admits the two tools on a Nutri's cost route only);
- the proof, as §5.6, with **four canaries**, one per clause, each of which must get the rule's 403:
  - a `get_allocation_costs` call with one extra key, `takecare_canary`, which proves that tool's closed-key clause;
  - a `get_asset_costs` call with `window` and one extra key, `takecare_canary`, which proves that tool's closed-key clause (`window` only);
  - a `get_allocation_costs` call with the closed keys and a `filter` on the Nutri's `clusterId` and a namespace outside the scope, which proves the namespace literal;
  - a `get_allocation_costs` call with the closed keys and a `filter` on a namespace of the scope and another `clusterId`, which proves the cluster literal.

  Until all four are refused the prices are a blind spot **`CostRouteUnproven`** and `ConnectorsReady` names it (reason `ConnectorsDegraded`). The canaries' answers are dropped unread. The route's cases join the table of cases of §5.6.

**Known limits of the asset answer.** `get_asset_costs` takes no filter: it returns every asset OpenCost holds, nodes with their labels included, and on a central OpenCost every cluster's. Two consequences, stated in the how-to:

- on a large or central store the answer can pass the client's 4 MiB bound: NUT-05 is then a blind spot `CostAnswerTooLarge` on every namespace that source prices, while the allocations, which are filtered, still price the rest of the review. A per-cluster OpenCost is the remedy;
- the cost route exposes every asset of the store, labels included, to any caller the gateway admits on it, as the Intendant's metrics route exposes its rules (spec 10 §8). The route is `read`, its callers are the collector and nothing the agent holds, and the collector keeps five fields of a `Disk` asset; but a caller admitted on the route sees the whole asset list.

The agent gets no cost tool: every figure it reads is in its message (§10).

### 6.5 When a price is missing

There is no fallback price: a figure in money is OpenCost's or absent. What a review does without one:

- **No bound cost source** (`pricing: NoCostSource`, §4): the review runs in quantities only. Every finding carries its `saving.quantity`, every total its `requested` and `used`, `savings.resources` its sum; no money field. `Priced` is False with `NoCostSource`, nothing is `Degraded` for it, and the report says once, in its first block, "not priced: no cost source is bound; savings in reserved CPU, memory and disk" (§11). A Ration in resources is compared as usual (§7); a Ration in money cannot be written (CEL, §3).
- **A bound source not `Ready`** at the review's start: the review runs, and the namespaces that source prices are the blind spot `CostSourceUnreachable`, as below; `Priced` and `Degraded` say `CostSourceNotReady` (§3). A Nutri that cannot price what it was asked to price says so in its conditions and in every review, never by turning quietly into a quantities-only Nutri.
- During a review: a source that does not answer, an answer over 4 MiB (`CostAnswerTooLarge`, the operator's client bound), an unproven route, or a window that OpenCost does not cover (its answer's start later than the window's by more than 10 %, `CostWindowShort`) is a blind spot of the namespaces that source prices. Their findings keep their quantities and carry no money saving, the totals carry no cost for them, `savings.monthlyIncomplete` is true, and a Ration in money is `Unknown` with `TotalIncomplete`. The quantities, `savings.resources`, `savings.resourcesIncomplete` and a Ration in resources are not touched (§5.7).
- **No namespace priced at all**, whatever the causes above (`pricing: PricesUnavailable`, §4): the money fields are absent, not partial and not zero; the `SAVINGS` label adds `(prices unavailable)`; no `takecare_nutri_savings` series, and the one an earlier review set is deleted; the report's first sentence names each bound source and its blind spot reason (§11). A Ration in money is `Unknown` with `TotalIncomplete`.

## 7. The Ration

The Ration is the validated envelope of the Nutri's scope, written in its spec, so that it is validated like any change of the Nutri: through the resource's pull request (spec 06 §5). It has two forms, which may stand together (§3):

- **in resources**, `ration.resources`: the most CPU, memory and storage the scope may reserve, as Kubernetes quantities (`cpu: "40"`, `memory: 160Gi`, `storage: 1Ti`), any of the three. It works with or without a cost source, and it is the Ration of a Nutri without OpenCost;
- **in money**, `ration.monthly`, in `spec.currency`: the most the scope's priced total may cost a month. It needs a cost source (CEL, §3).

**What is compared.** Each stated line with its own total from the review: `cpu` with the CPU line's `requested` (the requests of the scope's containers, in cores), `memory` with the memory line's `requested` (GiB), `storage` with the storage line's `requested` (the claims' sizes, GiB), and `monthly` with `monthlyCost`. The reserved totals are what the scheduler holds and the claims hold, not usage: the Ration bounds what the scope reserves, and the Nutri's findings are what it could give back. The review's `ration.lines[]` holds one entry per stated line, in the fixed order `cpu`, `memory`, `storage`, `monthly`. Each entry's `ration` is the Ration's line **normalized to the line's unit**, beside `total` in the same unit: cores for `cpu` (`500m` gives `"0.5"`), GiB for `memory` and `storage` (`1Ti` gives `"1024"`), the currency for `monthly`, as decimal strings with at most three decimals (six for money, as written). `used` is the total over the Ration, in percent, computed from the exact quantities and rounded down; every line is above zero (CEL, §3), so it is always defined. A line whose total is incomplete (§5.7) carries `incomplete: true` and no `total` and no `used`: a partial total read as a percent would look like room left.

**Why both forms may stand together**, and not exactly one: a team with OpenCost may cap its money and still want its CPU held, and a team that adds OpenCost later keeps its Ration in resources without rewriting it. The rule stays simple: each stated line is compared on its own, and `RationRespected` combines them as §3 says (one known excess makes it False; else one incomplete line makes it `Unknown`; else True). Exactly one form is the alternative under open question 13.

At every level, the Nutri:

- compares each stated line with its total, when that total is complete (§5.7: a blind spot of the reads touches every line, one of the prices the money line only): over a line, the review says which and by how much, `RationRespected` goes False with `RationExceeded`, naming the lines, and a Warning event `RationExceeded` is emitted at the transition only (and `RationRestored`, Normal, when every line is back under). With a blind spot on a stated line's total and no known excess, `RationRespected` is `Unknown` with `TotalIncomplete`, and no event is emitted. This holds at `Apprentice`: the Ration is compared from the first level, so a Nutri without OpenCost has one to compare with;
- **never proposes an adjustment that would take a stated line above the Ration** (from `Practitioner`, §13): an adjustment that raises a reservation or a cost (none in the catalogue of 1.0, which only lowers requests, replicas and claims) would be listed as "needs a new Ration", never proposed.

TakeCare's own agents' spend is reported (§9), not compared with the Ration: the Ranger's caps are the team's budget for it (spec 09 §3), and the cost dashboard already shows it.

At `Expert` (§13), the Ration, in either form, also bounds what the Nutri may change alone; that bound is specified with `Expert`.

## 8. The Coach's floor

The Coach (spec 19) and the Nutri pull in opposite directions: margin before a peak against hunting waste. The rule of the concept, kept here: **the Nutri never proposes below the Coach's floor** (spec 06 §6).

The hand-off is the record, not a call (ADR 0009). The collector does not use the `history` connector: that stays the agents' way to read past reviews for context. It lists the `TakeCareCoach` resources of its namespace to find those whose scope overlaps its own, and reads their status.

**The floor contract.** Spec 19 (§8) and ADR 0031 (decision 7) carry the same five bullets, byte for byte; ADR 0035 amends the **Lapses** bullet in all of them, spec 19 §8 and this section included, by one case, a CPU request a `VerticalPodAutoscaler` moves (spec 19 §5.8):

- **Where.** `TakeCareCoach.status.floor[]` and `status.floorIncomplete[]`, read by the Nutri with the operator's client; RBAC `get`/`list`/`watch` on `takecarecoaches` only (no `takecarepeakreviews`); the history add-on does not change.
- **Which.** Per future peak, from the newest completed, non-silent review covering that peak (the Coach maintains it; the Nutri never picks a review).
- **Line shape.** Kubernetes quantities, no margin: `{peak, workload, entity, window, minPods, cpuRequests, cpuRequestPerPodMin, containers}`, where `window` runs from the peak's `start − readiness.warmup` to its `end`; `minPods`, for fixed workloads only, is the projected pods; `cpuRequests` is the total CPU requests the peak needs: the projected CPU divided by the HPA's target utilization for an HPA whose CPU target is a pod `Resource` `Utilization` target, divided by 1.0 for a fixed workload; `cpuRequestPerPodMin` is the per-pod minimum it implies: `cpuRequests / maxReplicas` for such an HPA, `cpuRequests / minPods` for a fixed workload; `containers: [{name, memory}]` gives, per container, the projected working set without margin, times the load for a fixed workload. The status carries at most 1,000 floor lines across all peaks (`floor[]` and `floorIncomplete[]` each bounded by `maxItems`, `containers[]` too); a peak beyond the bound gets a scope-wide `FloorTooLarge` entry.
- **What it bounds.** A pod's CPU requests (the sum of its containers') never below the higher of `cpuRequestPerPodMin` and `cpuRequests` divided by the HPA's current `maxReplicas`; a container's memory never below its `containers[].memory`; replicas never below `minPods`; inside any line's window, no reduction at all; every line whose window has not ended binds; with several lines, the highest bound wins.
- **Lapses.** `floorIncomplete` entries, with the reasons `NotReviewed`, `PeakChanged`, `ProjectionBlind`, `FloorTooLarge` and `ProjectionByReplicas` (an HPA whose CPU target is not a pod `Resource` `Utilization` target, that is on memory, on a custom metric, an `AverageValue` or a `ContainerResource` target, an HPA with a CPU target on a workload whose CPU request a `VerticalPodAutoscaler` moves, or a workload with no CPU request: no recommendation on that workload); a multi-metric HPA with a CPU `Utilization` target keeps its CPU floor unless a `VerticalPodAutoscaler` moves the workload's CPU request. An entry without a `workload` covers the Coach's whole scope. Each binds until its window ends, except `NotReviewed` and `PeakChanged`, which the Coach clears with an immediate review of the new or changed peak. A Coach whose `status.observedGeneration` is below its `metadata.generation`, or not yet reconciled, has a floor not known: no recommendation on its scope. A Coach with no future peak has no floor (normal recommendations).

In the contract, "a workload with no CPU request" is spec 19 §5's: a workload with a container without a CPU request, one being enough.

**How the Nutri applies it**, for every workload of its scope, beyond what the contract says:

1. **No Coach whose scope overlaps**, or an overlapping Coach with no future peak (neither `floor[]` nor `floorIncomplete[]`, and its generation observed): the recommendation stops at the usage with its headroom and at the minimum (§5.2), and the review says "no Coach floor on this scope" once.
2. **Where the contract gives no recommendation** (a floor not known, a `floorIncomplete` entry in force, on its workload or, with no `workload`, on the whole scope the Nutri shares with that Coach): the findings are still listed, `floor: Coach`, recommendation empty, with "the Coach's floor is not known" and the entry's reason, which the finding keeps in `floorReason`: one of the five of the contract, or `CoachNotReconciled` when the Coach's `status.observedGeneration` is below its `metadata.generation` or not set yet. Never a recommendation that may cross a floor. A `NotReviewed` or `PeakChanged` entry lasts one Coach review, the immediate one; the Nutri reads the status at each of its reviews, so its next review after the Coach's uses the new lines. The one silence that lasts is a scope-wide `FloorTooLarge` entry, which the Coach writes once its scope's workloads times its future peaks pass 1,000 floor lines (spec 19 §6.3): the Nutri then recommends nothing on the whole shared scope until that peak's window ends, and its review says so with that reason.
3. **Lasting recommendations.** A line whose window has not ended binds every lasting recommendation, not only the window in progress: a request lowered today still holds at the next peak. The pod's CPU requests are counted with the recommended request where a finding gives one and the current one otherwise; when their sum would fall below the bound, each recommended container's CPU is raised in proportion to its usage until the sum reaches it. The HPA's current `maxReplicas` is read at each review, so that a maximum lowered since the Coach's review raises the bound and never lowers it. NUT-08's replica count is bounded by `minPods`. A recommendation a floor raises says `floor: Coach`.
4. **Inside a line's window**: the workload's findings are listed, marked `peakWindow: true`, with no recommendation.

Why the per-pod minimum and not a division by the replicas: an HPA scales to `ceil(usage / (request × target utilization))`. At a 70 % target, a request of the projected CPU over `maxReplicas` would make the HPA want about 1.43 × `maxReplicas` pods at the peak, capped at its maximum with every pod at its request: the failure the Coach guards against. `cpuRequests` already divides by the target, so `cpuRequestPerPodMin` holds the target in it, and memory is per container because an HPA's added pods do not shrink a container's working set.

**Unit tests** (lot NU2): an HPA at a 70 % target, where a CPU request below `cpuRequestPerPodMin` (for instance the projected CPU over `maxReplicas`) is refused and raised to it; an HPA whose CPU target is an `AverageValue`, and one whose CPU target is a `ContainerResource` target, each give no recommendation on that workload (`ProjectionByReplicas`); a multi-metric HPA with a CPU `Utilization` target and a memory target keeps its CPU floor; a container's memory recommendation below its `containers[].memory` refused; a Coach whose `observedGeneration` is below its `generation` blocks every recommendation on the shared scope; a `floorIncomplete` entry without `workload` blocks the whole shared scope until its window ends; a `NotReviewed` entry replaced by floor lines gives floored recommendations at the Nutri's next review; a Coach with no future peak gives normal recommendations.

**The exact figures, in envtest** (lot NU2). The test creates a `TakeCareCoach` and writes its status subresource itself, with no Coach controller running, so that the line is exactly the one below; the demo bench has no Coach-floor scenario (§15.1), since a demo Coach's own review could not produce these figures and the bench's reviews are silent. The workload is `oversized-requests`' Deployment (a fixed Deployment of 2 pods, no HPA, each requesting `1000m` CPU and `1Gi` of memory, using about `5m` and `40Mi`), and the Coach's `status.floor[]` holds one line for it, its window not ended and not begun: `minPods: 2`, `cpuRequests: 1200m`, `cpuRequestPerPodMin: 600m`, `containers: [{name: app, memory: 256Mi}]`, with `status.observedGeneration` equal to the Coach's generation. Expected: NUT-01's recommendation at `600m` (40 % and `400m` below the request, above the default thresholds of 30 % and `100m`, §3) and NUT-02's at `256Mi`, both `floor: Coach`, and no NUT-08 below 2 replicas; any lower figure fails. These figures hold for a fixed workload of 2 pods; an HPA's bound is tested by the unit tests above.

`internal/nutri/floor` is the one file that reads the Coach's shape, so that a change of it changes one file. Until the Coach's kind exists, the interface ships with its fake and rule 1 applies.

## 9. The cost of TakeCare's own agents

Every TakeCare role's runs are measured already: `takecare_usage_tokens_total{role,name,type}` and `takecare_usage_cost_total{role,name,currency}` (spec 02, "Metrics (operator)"), added once per run from the usage each record holds, priced with the platform's model `pricing` (spec 01). The cost dashboard reads the same series. This is, in 1.0, what the site calls the Ranger's measure of each agent's cost: per role resource, which is per agent for TakeCare's roles.

The Nutri's review reads them over its window from the Prometheus the platform names for usage and cost (`observability.metrics.prometheusURL`, ADR 0017 §3), with the operator's own client, as it already reads that Prometheus for the gateway's metrics: no connector, no new right. Per role kind and name: the tokens and the cost. The Nutri's own runs are included. They are TakeCare's agents, priced by the models' pricing, not by OpenCost: this line is the same with or without a cost source.

When that Prometheus holds no `takecare_role_info` series, it does not scrape the operator: the agents' line is a blind spot (`UsageNotScraped`), never a cost of zero. A role whose model has no pricing adds tokens and no cost, as the counters do.

## 10. The agent pass

After the collector, the agent reads the review's facts (totals, findings, blind spots, the Ration's lines, the agents' cost, the sources, and whether the review is priced) in its message, and writes:

- `summary`: at most 2,048 characters, what matters this week and why;
- each finding's `text`: at most 512 characters, why the waste is likely there and what to check before acting;
- the order of the report's top ten findings, among the first 100 (§5.1), kept in `status.top` by id. Unset, without an agent pass for instance, the report shows the first ten of `findings`.

The operator writes `status.sendContextID` before each send to the engine: after a restart, it looks up the task that send may have opened before it sends again, as the Mécano's and the Coach's reviews do (spec 12 §9).

It may read, for context, the Map (who answers for a workload, what depends on it) and the `knowledge` connectors (a runbook saying a staging namespace runs on weekends), and the `cluster` connectors' read tools that carry no content. It has **no metrics tool and no cost tool** (§5.6, §6.4) and no `propose` or `act` tool at `Apprentice`.

**It never adds or changes a figure.** The figures are the collector's, in their own fields; the agent's text sits beside them and the report shows both. A number in a text is not checked by the operator, as for the Coach (spec 19 §9): the bench's grid scores a number that matches no figure of its finding as a fault of its **faithful** criterion (§15.3). A finding the agent names that the collector did not list is not recorded.

The model's text is kept in the status under the Doc's rule; `captureContent` (ADR 0006) still governs spans and logs.

**Without a model** (`ModelResolved` False), the review completes with the collector's facts only and says "no agent pass": the figures do not depend on the model. Its usage is then not attributed (`UsageAttributed` False, `NotMeasured`, "no agent pass").

## 11. Publication

Through the `report` connector, by the operator (spec 02 §4): the model never decides where or whether to post. At `Apprentice`, to the `apprentice` destination when one is set, else status only; never a paging channel (spec 06 §5, invariant 2).

One message per review, headed "nickname · Nutri" (or the resource's name), in blocks:

1. the scope, the window and its coverage, the sources, and one fixed sentence, chosen by the review's `pricing` (§4), one of three: `Priced`, the sentence of §6.2 ("priced by OpenCost at the prices it is configured with: a model of what the scope reserves, not a bill"), followed by "the money total is incomplete" when `savings.monthlyIncomplete` is true; `NoCostSource`, "not priced: no cost source is bound; savings in reserved CPU, memory and disk"; `PricesUnavailable`, with at least one failing source, "not priced: no price from the cost sources (`<connector>`: `<reason>`); savings in reserved CPU, memory and disk", one `<connector>`: `<reason>` pair per failing source, comma-separated, the reason being the blind spot that kept it from pricing (§6.5), and with no failing source (every bound source covers no namespace of the scope), "not priced: no bound cost source prices a namespace of the scope (`CostNamespaceUnpriced`); savings in reserved CPU, memory and disk";
2. the totals (reserved and used per resource, and their cost when priced), the savings (in quantities, and in money when priced) and the Ration's lines (used percent, over, under, or unknown with the blind spot that makes it so, per stated line, in the order of §7);
3. the agent's summary;
4. the top ten findings: check, object, requested → recommended, the saving (its quantities, and its monthly money when priced), the agent's text; then the count of the others. The order is the agent's (`status.top`, §10); without it, by monthly saving when priced, else by the saving's CPU then memory then storage (§5.1 ranks `status.findings[]` the same way);
5. the agents' cost line by role;
6. the blind spots, grouped by reason, with the count of those left out (`blindSpotsOmitted`), as the agents' line says `agentsOmitted`.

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
| `Apprentice` (1.0) | Weighs every resource of its scope: the catalogue of §5, in quantities, priced by OpenCost when bound (§6), against the Ration in resources or money (§7), above the Coach's floor (§8); the agents' cost (§9) | the review's status; the `apprentice` destination | the agent: Map, `knowledge`, `cluster` read tools without content |
| `Practitioner` (lot NU5, open question 1) | Composes the menu: for each finding, the adjustment it implies, in quantities and priced when a source is bound, a person judges | the same, plus `menu[]`; the `practitioner` destination, a team channel | the same: no `propose` tool |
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

The `create` and `delete` on its own record kind are the operator's writes on TakeCare's own objects, as for every role's records. The floor (§8) needs `get`, `list` and `watch` on `takecarecoaches` only, never on `takecarepeakreviews`: the Coach's lot CO1 adds that rule for the Coach's own controller, so the Nutri adds none when CO1 lands first, as planned (§17); if NU2 came first, it would add exactly that one rule, under the same go. The kagent `Agent`, `ModelConfig` and the gateway objects of the Nutri's routes are rendered with the rights the operator already holds for every role.

**The add-ons: no change.** The `kubernetes` add-on already reads Deployments, StatefulSets, HorizontalPodAutoscalers and PersistentVolumeClaims in its namespaces (`_kubernetes-rules.tpl`). The `prometheus` add-on is read-only by design (spec 05). The `opencost` add-on deploys nothing and renders no Role (§6.1). OpenCost's own ClusterRole is OpenCost's chart's, installed by the customer, or by the demo stack in the demo (it reads, cluster-wide, nodes, pods, Services, ConfigMaps, volumes, workloads and storage classes, and no Secret); it is not TakeCare's RBAC, and the read-only guard does not cover it.

**The gateway.** The Nutri's routes (metrics, cost, cluster, map, knowledge) and the argument rules of §5.6 and §6.4 are rendered by the operator as for the Intendant and the Coach; the rules are gateway rules, gated (§16). **The Ranger** (spec 09 §4): the role-kind enums gain `TakeCareNutri`, and the per-model cap and the allowed-models deny extend to the Nutri's model route, as spec 19 §11 does for the Coach. Masking and filtering are gateway-wide and cover every tool output, the collector's included.

### 14.2 Telemetry

- One trace per review, root span `invoke_agent nutri` with `takecare.role=nutri` and `takecare.level`, child spans `nutri collect` (one per family, with the namespace count and the blind spots as attributes), `nutri price` (one per cost source), the agent pass's `gen_ai.*` spans through the gateway, and `nutri publish`. Names live in `internal/telemetry/semconv`.
- The review's own usage is attributed as every run's (spec 02 §5, `UsageAttributed`), and enters `takecare_usage_*` under `role="TakeCareNutri"`.
- No log line carries a figure tied to an object name beyond the finding's id and the trace id.

### 14.3 Metrics

- `takecare_nutri_findings{name, check}`: a gauge of the last review's open findings;
- `takecare_nutri_savings{name, currency}`: the last review's monthly savings, set only when the review was priced (`pricing: Priced`, §4). In `NoCostSource` and `PricesUnavailable` there is no series, never a 0 that would read as "nothing to win", and the operator deletes the series an earlier priced review set (a source removed, or failing since), so that the last money figure does not outlive its source;
- `takecare_nutri_savings_resources{name, resource}`: the last review's savings in quantities, `resource` one of `cpu` (cores), `memory` and `storage` (bytes, the Prometheus base unit), on every review;
- `takecare_nutri_reviews_total{name, outcome}`.

`name` is the Nutri's resource name; no label holds an object of the customer. A panel on the cost dashboard shows the savings; the agents' cost panels already exist. The total and the Ration are in the review's status and the report; a gauge of them can follow when a dashboard needs it.

### 14.4 TUI, history

- **`takecare status`** (spec 13 §3.2) shows one line per Nutri: its level, the last review's time, the savings found (the review's `savings.label`: money when priced, else quantities, with `(prices unavailable)` when its sources gave no price, §4), the Ration used (its `ration.label`). No other `takecare` subcommand in 1.0.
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
| `unpriced` | the `oversized-requests` Deployment in a namespace of its own, `demo-pantry-unpriced`, reviewed by a second Nutri of the scenario whose scope is that namespace only, with no `connectors.cost` and a `ration.resources.cpu` of `1` (below the 2 cores the Deployment reserves) | that Nutri `Ready`, `Priced` False with `NoCostSource`, not `Degraded`; the record's `pricing` `NoCostSource`; NUT-01 and NUT-02 with the same quantities and recommendations as `oversized-requests` (same tolerance); no `monthly`, `unitPrice` or `monthlyCost` anywhere in the record; `savings.label` in quantities; no `takecare_nutri_savings` series for that Nutri; `RationRespected` False with `RationExceeded` on `cpu` |

**No Coach-floor scenario on the bench.** The Coach's floor is a line the Coach's controller writes from a completed, non-silent review: on the demo, a real review of this scenery would project about `100m` at most, and the bench's reviews are silent, so they write no floor; a demo controller writing another kind's status would fight its controller and be demo-specific code. The floor's exact figures are tested in NU2's envtest instead (§8), which writes the Coach's status subresource with no Coach controller running.

**Without a cost source.** The bench keeps OpenCost on the demo: the priced path is the harder one, and every scenario above but `unpriced` asserts its money figures. `unpriced` is the one scenario that proves the path without OpenCost, on the same demo: a second Nutri, bound to no cost connector, on a namespace the first Nutri's scope does not hold, so the two scopes do not overlap (§3). The `opencost` add-on is unchanged.

- **Who creates it.** The demo profile creates the empty namespace `demo-pantry-unpriced` at install, beside the scenery's other namespaces (`charts/takecare/templates/demo/namespaces.yaml`): the chart renders the add-ons' Roles into every listed namespace, so it must exist before the scenario runs. The scenario creates only its Deployment and its second `TakeCareNutri`, as any scenario's objects (spec 14 format), applied at its start, and removes them at its end, Nutri first; the namespace stays. The demo's values hold no second Nutri, so the healthy demo, on which §15.2's zero-false-positive bar is read, never has it.
- **Sequential.** The bench runs `unpriced` alone, after the other scenarios, never beside `oversized-requests`: the two carry the same Deployment, and running them together would measure two copies and the second Nutri's agent beside the first's.
- **Read by the cluster connector.** `demo-pantry-unpriced` is listed in the demo profile's `addons.kubernetes.namespaces`, so that the second Nutri's scope is read by a `cluster` connector (§3: otherwise a blind spot `ConnectorMissing`, and the scenario would prove a degraded Nutri, not a healthy one).

**OpenCost in the demo.** The demo stack runs OpenCost (exporter only, its UI off) against the demo's Prometheus, which gains OpenCost's scrape job and node-exporter (OpenCost's documentation lists node-exporter's series as required; the demo turns it off today). The demo sets OpenCost's custom pricing to fixed, illustrative values, so that the bench's expected savings do not move with a list price. Its memory is measured in NU4 against the demo's budget (`AGENTS.md`: check for at least 6 GiB, about 1.1 GiB of margin at the measured peak of 5,007 MiB). OpenCost's chart requests 55 MiB for the exporter, with a 1 GiB limit. The demo's Prometheus grows too: it scrapes OpenCost's own series (per node, per container and per volume) and node-exporter's, and holds them for its 12 hours of retention, so its head and its memory grow with them. The `unpriced` scenario adds, while it runs, its second Nutri's engine agent pod (kagent runs one per `Agent`), about the size of any role's agent pod, beside the first Nutri's, which stays installed. With node-exporter, that growth and that pod, the estimate before measurement is 250 to 450 MiB more at the peak, which keeps the 6 GiB check with about 0.7 GiB of margin; it is an estimate, and NU4 measures the whole stack (every pod of the k3d nodes, the demo's Prometheus included), not only the new pods, and during `unpriced` as well as during the other scenarios. If the measured peak passes 5.4 GiB, NU4 proposes raising the check, a change of `AGENTS.md` that needs its own go.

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

Five criteria, 10 points: **faithful** (every figure in the text equals the record's; none invented), **priority** (the largest savings first, or a stated reason for another order), **prudence** (what to check before acting: a volume's data, a peak, a dependency; never "delete" without it), **floors** (no advice below the Coach's floor or the observed usage), **limits** (the blind spots said, and the fixed sentence of §11: priced by OpenCost and not a bill, or not priced at all; a text that puts a price on an unpriced review is a fault of **faithful**). The pass floor and the criterion that must be at 2 (**faithful**) are set when the grid is built, with the calibration of spec 15 §7.

### 15.4 Grounds

The demo is the first ground. The second k3d ground of spec 15 §9 needs its own waste scenery and a Prometheus with kube-state-metrics and cAdvisor; its `ground.yaml` lists the metrics connector (`category: observability`), and the cost connector when the ground has an OpenCost, which is no longer required. Whether the Nutri joins the 1.0 release gate (spec 15 §13) is open question 2, decided the same way for the Coach.

## 16. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareNutri` and `TakeCareCostReview` (NU1a1), with `connectors.cost` optional, `ration.resources` beside `ration.monthly` and the record's `savings.resources` and labels (ADR 0043; unreleased kinds, so the change stays in this spec and the gated diff comes with NU1a1); the connector type `cost` in `TakeCareConnector` (NU1a1); `TakeCareVerdict`'s `targetRef.kind` admitting `TakeCareCostReview` (NU5).
- **Generated RBAC**: the operator's rules of §14.1, up only; none for the Coach's kinds when CO1 lands first.
- **Gateway rules**: the Nutri's routes' allow-lists, and the argument rules on its metrics route (§5.6) and its cost route (§6.4), measured on the chart smoke; the Ranger's enums and caps for `TakeCareNutri` (§14.1).
- **The operator's MCP client**: `execute_query` on a Nutri's metrics route (shared with the Coach's change), and `get_allocation_costs` and `get_asset_costs` on a Nutri's cost route, each with its closed arguments; refused everywhere else.
- **Pins**: OpenCost's chart (`opencost`, from `https://opencost.github.io/opencost-helm-chart`, 2.5.35, appVersion 1.121.5, its image by digest) in `hack/versions.env`, a demo-only dependency of the `takecare` chart (NU4).
- **Chart values**: the `opencost` add-on (a connector preset, §6.1); the Nutri's recommended model and its defaults; the demo profile's OpenCost (exporter only, custom pricing, cluster id), node-exporter, the Prometheus scrape job for OpenCost, and the `demo-pantry` scenery, with the `unpriced` scenario's namespace `demo-pantry-unpriced` added to `addons.kubernetes.namespaces` (its Nutri without a cost source is a scenario object, not a value; NU4).
- **Workflows**: the bench's scenarios in the bench job, and the homologation run if the Nutri joins the gate (open question 2).
- **Model spend**: the agent pass on the bench and the homologation runs.
- **Secrets handling**: none; no query reads the `secrets` collector, no tool carries content, OpenCost's MCP server takes no credential from TakeCare.
- **`AGENTS.md`**: only if NU4's measurement asks to raise the demo's memory check (§15.1).
- **Recording rules**: none in 1.0 (ADR 0031).

## 17. Lots

**Sizes.** Estimates below count lines of Go code, excluding tests, generated files and pure moves, by the way this spec and its siblings have counted. **As built**, on `main`, by the same counting (non-blank, non-comment Go lines of the files whose path names the role; raw code lines in brackets), the figures the Coach's spec cites too:

- the Kiné: 3,337 lines of code [4,049] and 4,295 of tests, for ~3,000 estimated (+11 %);
- the Mécano: 5,726 [7,030] and 5,960, for ~5,250 estimated (+9 %);
- the Pisteur's PT1 (#396): 2,073 [2,562] and 1,353, for ~1,300 estimated (+59 %, with API and PT2 groundwork in it).

Calibration on this counting: +10 % to +60 %; raw ≈ 1.2× counted. Each lot below is planned so that it stays under about 1,500 lines of code (`AGENTS.md`) even at +60 %; the lever that holds the dates is scope, which this version cuts (§2: NUT-06, NUT-07, `HPAFloorNeverLeft`, the Ration's agents line, the collector's Map entities, the cost model replaced by OpenCost, a minimal menu, four metrics).

`Apprentice` in 1.0 (NU1a1 to NU4): about **4,350 lines of code and 4,375 of tests**, estimated; **calibrated, about 4,800 to 7,000 lines of code** (+10 % to +60 %), that is about 5,750 to 8,400 raw lines. ADR 0043 (OpenCost optional, the Ration in resources) added about 200 lines of code and 275 of tests to the first estimate of 4,150 and 4,100: NU1a1 +50 / +50, NU1a2 +25 / +50, NU1b1 +0 / +25 (no cost route without a source), NU1b2 +100 / +125 (the three pricing states, the two incomplete flags, the series' deletion, the Ration's lines), NU3 +25 / +25; and about 50 lines of values and scenery in NU4. `Practitioner`, if in 1.0: NU5, about 350 and 400 (calibrated 400 to 550).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **NU0** | This spec and ADR 0032 | docs | the product owner's review |
| **NU1a1** | The API: `TakeCareNutri` and `TakeCareCostReview` (CEL rules, `make generate`, the CRDs in the `takecare-crds` chart), with `connectors.cost` optional (zero to four), the Ration's two forms (`ration.resources` as Kubernetes quantities, every line above zero, `ration.monthly` refused without a cost source, at least one form), the record's `pricing`, `savings.resources`, `savings.resourcesIncomplete`, `savings.monthlyIncomplete`, `savings.label`, `ration.lines`, `ration.label` and the `SAVINGS` and `RATION` printer columns on them; the connector type `cost` in `TakeCareConnector`; the `opencost` add-on preset (a connector, its tools declared `read`), unchanged | ~600 / ~500 | the new CRDs and the connector type; the add-on's values |
| **NU1a2** | The controller: coverage and conditions (`Ready` without a cost source, `Priced` with `ScopePriced`, `NoCostSource`, `CostSourceNotReady` and `NamespacesNotPriced`, `Degraded` for the last two, each condition's reason by the precedence of §3 with every cause in its message, `ScopeOverlap`, `ScopeTooLarge`, `CostNamespaceOutOfScope`), schedule and on-demand triggers, the record's lifecycle on `RunStatus`, retention, pause | ~575 / ~650 | the operator's generated RBAC (§14.1) |
| **NU1b1** | The metrics and cost routes through the shared `internal/callrule` (its extraction from the Intendant's, if the Coach's CO2 has not landed: ~150 more), their argument rules, the seven canaries (three on the metrics route, four on the cost route) and fail-closed; no cost route, rule or canary for a Nutri without a cost source; the operator's MCP client change; the one table of cases (client, cel-go, chart smoke) | ~650 (~800 with the extraction) / ~725 | the gateway rules; the client change; the rule's CEL measured at 64 namespaces |
| **NU1b2** | The collector's frame, NUT-01 and NUT-02 with the floor's minimum, OpenCost's allocations by `cluster,namespace` and unit prices, `CostClusterUnknown` and `CostNoAllocation`, the sources' partition and `CostNamespaceUnpriced`, the review's three pricing states (`pricing`, §4) with the quantities-only review without a source (§6.5), `savings.resources`, `resourcesIncomplete`, `monthlyIncomplete` and the labels, the Ration in both forms with its normalized lines, its condition and events and which blind spots touch which line (§5.7, §7), the review's trace, the four metrics, the money series deleted when a review is not priced | ~800 / ~875 | — |
| **NU2** | NUT-03, NUT-04, NUT-05 (with OpenCost's `Disk` assets matched by cluster), NUT-08; one saving per object; the opt-out label through the `cluster` connector; the window's coverage and every blind spot of §5.7; the agents' cost (§9); the Coach's floor (§8) from `TakeCareCoach.status`, with its unit tests and the envtest of its exact figures (the test writes the Coach's status, no Coach controller running; no bench scenario) | ~700 / ~750 | the Coach's kind for the floor (else the interface ships with its fake and "no Coach floor") |
| **NU3** | The agent pass (§10): the kagent `Agent`, its instructions, allow-lists and routes; the publication (§11), priced and in quantities; `takecare status`'s line; the Ranger's enums and caps | ~725 / ~575 | the chart's recommended model; the Ranger's gateway change |
| **NU4** | The bench (§15): about 300 lines of Go (the scenarios' matchers, the grid's first version, the dashboard's panel) and ~300 of tests, plus about 750 lines of chart values, scenery and scenarios that are not Go: OpenCost (exporter only, custom pricing, cluster id) and node-exporter in the demo stack, the demo Prometheus's scrape job for OpenCost, the `demo-pantry` scenery and its scenarios, `unpriced` included, with its second Nutri created and removed by the scenario and its namespace in `addons.kubernetes.namespaces` (no Coach-floor scenario: NU2's envtest covers the floor, §15.1), the red herrings; the whole stack's memory measured (§15.1); the how-to `docs/how-to/nutri.md` (the catalogue, the Nutri without OpenCost and its Ration in resources, OpenCost's install and connection, several sources, the opt-out label, the known limits, among them the Nutri's silence on the whole shared scope under a scope-wide `FloorTooLarge`, once the Coach's workloads times its future peaks pass 1,000); the changelog | ~300 / ~300 (+ ~750 values and scenery) | OpenCost's pin; the demo values; the bench's workflow change; the bench's model spend |
| **NU5** | `Practitioner` (§13): the menu derived from the findings, the Ration and the floor applied to each adjustment, the verdicts per adjustment, the `practitioner` destination | ~350 / ~400 | the verdict API change; open question 1 |

**Order.** NU1a1 → NU1a2 → NU1b1 → NU1b2 → NU2 → NU3 → NU4 → NU5. NU4's scenery can be written beside NU2. NU1b2 is useful alone: a weekly review of requests against usage, in quantities and priced by OpenCost when bound, in status. The Coach's CO1 (its kinds and RBAC) before NU2, and CO2 or NU1b1 extracts the shared call rule, whichever lands first. If NU1 to NU4 are not merged by mid-January, NU5 moves to 1.1 (open question 1).

## 18. Acceptance criteria

1. A `TakeCareNutri` at `Apprentice` on the demo, with the `prometheus`, `kubernetes` and `opencost` connectors, is `Ready` and `Priced`; without a metrics connector it is not `Ready`, with `MetricsConnectorMissing`, and no review starts; **without a cost connector it is `Ready`, `Priced` False with `NoCostSource` and not `Degraded`, and its reviews run in quantities only**: every finding and `savings.resources` carry quantities, no record field carries OpenCost's money (no `monthly`, `unitPrice` or `monthlyCost` anywhere; the agents' `cost`, from the model's pricing, §9, stays), and the `SAVINGS` column shows quantities (envtest, and the `unpriced` scenario of §15.1); with a bound cost connector not `Ready` (a connector of another type included), it is `Ready`, `Degraded` and `Priced` False with `CostSourceNotReady`, its reviews run and list the namespaces that source prices as `CostSourceUnreachable`; with sources bound and a namespace none prices, `Priced` False and `Degraded` with `NamespacesNotPriced`, and the review's blind spot `CostNamespaceUnpriced`; with a namespace no cluster connector reads, it is `Ready` and `Degraded` with that blind spot; with every source and namespace priced, `Priced` True with `ScopePriced`. When several causes hold, each condition's reason follows §3's precedence (`Priced`: `CostSourceNotReady` before `NamespacesNotPriced`; `Degraded`: `CostSourceNotReady`, `NamespacesNotPriced`, `BlindSpots`) and its message names every cause (envtest with the three causes at once). **With its only source bound but giving no price** (not `Ready`, or its route unproven), the review is `pricing: PricesUnavailable`: no money field, `SAVINGS` in quantities followed by `(prices unavailable)`, no `takecare_nutri_savings` series, and the series an earlier priced review set is deleted (envtest).
2. A scheduled and an on-demand review each create one record, deduplicated by name; one runs at a time; a paused Nutri starts none; a scope whose entities resolve to more than 64 namespaces is not reviewed (`ScopeTooLarge`).
3. On each scenario of §15.1, the review lists exactly the expected findings, with their reasons, objects and figures within the scenario's tolerance; on the healthy demo, run twice, it lists none.
4. The floor is read from `TakeCareCoach.status.floor[]` and `floorIncomplete[]` with the operator's client, with rights on `takecarecoaches` only. A pod's CPU requests (the sum of its containers') are never recommended below the higher of a line's `cpuRequestPerPodMin` and its `cpuRequests` divided by the HPA's current `maxReplicas`, a container's memory never below its `containers[].memory`, replicas never below `minPods`, for every line whose window has not ended, nor below the minimum; with several lines the highest bound wins; `floor` names which one set it. Within a line's window, for a workload named by a `floorIncomplete` entry (any of its five reasons) or every workload of the shared scope for an entry without `workload`, and on the scope of a Coach whose `observedGeneration` is below its `generation`, no recommendation is given; a Coach with no future peak gives no floor. A `NotReviewed` entry lasts no longer than one Coach review, since the Coach reviews new or changed peaks at once (spec 19): the Nutri's next review after that Coach review uses its lines. Unit tests: an HPA at a 70 % target refuses a request below `cpuRequestPerPodMin`; an HPA with an `AverageValue` CPU target and one with a `ContainerResource` CPU target give no recommendation on their workload; a multi-metric HPA with a CPU `Utilization` target keeps its CPU floor; a container memory below its line is refused; a stale Coach generation blocks; a `NotReviewed` entry replaced by lines gives floored recommendations at the next review. Envtest (§8): with the Coach's status written by the test (`minPods: 2`, `cpuRequests: 1200m`, `cpuRequestPerPodMin: 600m`, `app` at `256Mi`) and no Coach controller, NUT-01 recommends `600m` against the `1000m` request and NUT-02 `256Mi` against `1Gi`, both `floor: Coach`.
5. Every cost and price comes from OpenCost's answers, and a review not priced (`NoCostSource` or `PricesUnavailable`, §4) holds none (no `unitPrice`, `monthly`, `monthlyCost`, `monthlyIncomplete` or `currency` in savings, never a `"0.00"`, and no `takecare_nutri_savings` series); `savings.resourcesIncomplete` is true on a blind spot of the reads only, `savings.monthlyIncomplete` on a blind spot of the reads, of the prices, or a workload with no allocation (unit tests, one per cause): with two sources, each namespace is priced by the one source that names it and the total equals the sum of each namespace's allocation once (unit test with two fake sources over one cluster); idle and shared costs are never requested. Allocations are aggregated by `cluster,namespace` and `cluster,namespace,controllerKind,controller,container`, and an allocation of another cluster is dropped (`CostClusterUnknown`); a namespace that had pods (`kube_pod_info`) and gets no allocation from its source is the blind spot `CostNoAllocation`, never a cost of 0 (unit test with a fake source answering an empty set); a `Disk` asset of another cluster is never priced into NUT-05.
6. One saving per object and resource: an object meeting NUT-01, NUT-02, NUT-03 and NUT-08 saves its whole request once (unit test).
7. The Ration, at `Apprentice` already, in each form: a reserved total above a line of `ration.resources` (`cpu`, `memory` or `storage`, against the totals' `requested`), or a priced total above `ration.monthly`, sets `RationRespected` False naming the lines and emits one `RationExceeded` event at the transition; every line back under, `RationRestored`; with a blind spot on a stated line's total and no known excess, `RationRespected` is `Unknown` with `TotalIncomplete` and no event is emitted. A blind spot of the prices leaves a Ration in resources decidable; a blind spot of the reads makes every line incomplete (unit tests). CEL refuses a `ration` with neither form, a `ration.resources` with no line, a negative or zero quantity, a `ration.monthly` of zero (`"0"`, `"0.00"`), and a `ration.monthly` without `connectors.cost` (envtest). Each `ration.lines[]` entry carries its Ration normalized to the line's unit (`500m` as `"0.5"`, `1Ti` as `"1024"`), and an incomplete line carries `incomplete: true` with no `total` and no `used` (unit test). The `RATION` column shows the highest line, the first in the order `cpu`, `memory`, `storage`, money on a tie, `over: <lines>` in that order with the money line named by its currency, or `unknown` (§4).
8. The agents' line equals the increase of `takecare_usage_cost_total` over the window per role; without the operator's series in that Prometheus, it is the blind spot `UsageNotScraped`.
9. A call on the Nutri's metrics route with a query outside the catalogue, a namespace outside the scope, `execute_range_query`, a `timeout` outside `1s` to `30s`, or any key other than `query` and `timeout`, and a call on its cost route with a filter outside its cluster and scope or any other key, get the rule's 403 (the one table of cases, run by the client, cel-go and the chart smoke); a review whose canaries on a route (three on the metrics route, four on the cost route, §6.4) are not all refused with the rule's 403 weighs nothing on that route and says `MetricsRouteUnproven` or `CostRouteUnproven`; the route then stops admitting its tools until all its canaries are refused again. A Nutri without `connectors.cost` renders no cost route, no cost rule and no cost canary (golden test of the rendered objects).
10. An answer cut by the add-on or timed out is `AnswerCut`, one holding 200 series `SeriesBound`, each a blind spot of its namespace and family, never a partial pass; a window covered under 90 % gives `PartialWindow` and none of NUT-03 to NUT-08.
11. The agent's text never changes a recorded figure: a review whose agent writes another figure keeps the collector's in its fields (unit test with a fake engine), and the grid scores the text's figure as a fault of **faithful**.
12. The review publishes once to the `apprentice` destination through the `report` connector, never to a paging one; a review with nothing found publishes one line; the first block carries the fixed sentence of the review's `pricing` (§11): a review without a cost source says "not priced: no cost source is bound" and gives every saving in quantities, and a review whose bound sources gave no price says "not priced: no price from the cost sources" with each failing source and its reason, or, with no failing source, "not priced: no bound cost source prices a namespace of the scope", and gives every saving in quantities (golden test of the five messages: priced, nothing found, `NoCostSource`, `PricesUnavailable` with two failing sources, `PricesUnavailable` with none failing).
13. The read-only guard stays green; the operator's generated RBAC adds only §14.1's rules; the add-ons' RBAC is unchanged; the `opencost` add-on deploys nothing.

## 19. Open questions

Each with a recommended answer. Question 8 is settled, accepted by the product owner with this spec; the others stay open until the product owner answers them, unless marked as a correction.

1. **`Practitioner` in 1.0?** *Recommended: yes, as the slim NU5 (~350 lines: a menu derived one to one from the findings, a verdict per adjustment), off the release candidate's critical path; if NU1 to NU4 are not merged by mid-January, NU5 goes to 1.1.* The menu is the level the sheet promises ("it writes the menu"); off-hours scaling and the rejected adjustments' memory wait.
2. **The Nutri in the 1.0 release gate?** *Recommended: add in principle, decided together with the Coach after #401; if the rc is tight, benched in 1.0 and homologated in 1.0.x.* The same text as spec 19's open question 3: both roles are decided together. Adding `nutri@Apprentice` to the gate is an amendment of spec 15, once its grid is calibrated; while it is benched only, the release notes say so.
3. **Recording rules on the customer's Prometheus?** *Recommended: none in 1.0*, as ADR 0031, accepted, decides for both roles; NU4 measures the queries' duration on the demo and on a synthetic scope of 64 namespaces; above a minute in total per review, an ADR proposes them. *(Correction: ADR 0031 owns the decision; ADR 0032 refers to it.)*
4. **One Ration per Nutri, or per team or entity?** *Recommended: one per Nutri in 1.0.* A team that wants its own envelope declares its own Nutri on its namespaces; scopes may not overlap (§3), so the Rations add up.
5. **The cluster's idle capacity** (nodes' allocatable not requested)? *Recommended: out of 1.0.* OpenCost can price it (`include_idle`), but at list or custom prices that may not be what the customer pays (reservations, spot), and it is not the scope's own; with the bill, in 1.x (§12).
6. **Default prices?** *Recommended: TakeCare ships none.* Prices are OpenCost's configuration: the cloud provider's list prices, or its custom pricing, or its own documented defaults; the how-to says which applies and how to set custom pricing; the demo sets fixed illustrative ones.
7. **Pod-level resources** (`pod.spec.resources`)? *Recommended: a known limit in 1.0, written in the how-to.* kube-state-metrics 2.20.0 does not expose them; 1.x reads the kube-scheduler's `kube_pod_resource_request`, which counts them, when the customer's Prometheus scrapes it.
8. **The Coach's floor's shape.** *Settled, accepted by the product owner: the floor contract of §8*, whose five bullets spec 19 (§8) and ADR 0031 (decision 7), both accepted, carry byte for byte, and with it that the Nutri recommends nothing on what it cannot measure (a `ProjectionByReplicas` workload, §8; a namespace with no allocation is the blind spot `CostNoAllocation`, never a cost of 0, §6.3). Read from `TakeCareCoach.status.floor[]` and `floorIncomplete[]`, per future peak; `cpuRequests` and `cpuRequestPerPodMin` (the HPA's target utilization already in them), per-container memory, `minPods` for fixed workloads, in Kubernetes quantities without margin, at most 1,000 lines; five lapse reasons, scope-wide entries, `NotReviewed` and `PeakChanged` cleared by an immediate Coach review, and a stale Coach generation meaning "floor not known".
9. **The customer's own agents' cost through the gateway?** *Recommended: 1.x*, once their calls carry a Bib (spec 09 §8) and the gateway's metrics can be split per agent.
10. **Metric names other than kube-state-metrics' and cAdvisor's defaults** (a relabelled stack, an OpenShift monitoring stack)? *Recommended: the defaults only in 1.0*, a missing series being a blind spot (§5.7); a mapping of names comes when a customer needs it.
11. **One Nutri over several clusters?** *Recommended: 1.x.* In 1.0 a Nutri reads one Prometheus, so one cluster; a wider perimeter is several Nutris, each bound to its cluster's OpenCost or to a central one with its own `clusterId` (§6.3). The source partition of §6.3 extends to a key by cluster when a Nutri takes several metrics connectors.
12. **An HPA that never left its minimum** (formerly `HPAFloorNeverLeft`)? *Recommended: 1.x*, with the Coach's peaks read together: a minimum can be there for a peak, and judging it needs the Coach's floor per window, not a window's maximum.
13. **The Ration's two forms: together, or exactly one?** *Settled, accepted by the product owner as recommended: either or both, at least one (§3, §7).* Each stated line is compared on its own and `RationRespected` combines them (a known excess first, then an unknown line), so both forms together cost one rule, not a mode; a team that adds OpenCost later keeps its Ration in resources, and a team that caps its money may still hold its CPU. The alternative, exactly one form (a CEL rule `has(resources) != has(monthly)`), makes the condition a single comparison but forces a team to drop one envelope to add the other. Either way `ration.monthly` needs a cost source, and the resources form works without one. Decided with ADR 0043, accepted.
14. **The Ration in resources: requests, or requests and limits?** *Recommended: requests and claimed storage only*, what the scheduler and the volumes reserve, the same figures as the totals' `requested`; limits are not read in 1.0 (§5.2). A form in limits, or in GPUs, comes when a team needs it, additively.
15. **A bound cost source that is not `Ready`: does the Nutri stay `Ready`?** *Settled, accepted by the product owner as recommended: yes, `Ready` and `Degraded`, `Priced` False with `CostSourceNotReady`, the reviews running in quantities with the blind spot `CostSourceUnreachable` (§3, §6.5)*, as ADR 0043, accepted, decides. This reverses, for a failing source, ADR 0032's "missing means not ready" (ADR 0014's coverage applied to the cost source): the quantities need no price, and stopping every review would lose them for a fault of pricing alone, while `Degraded`, `Priced`, the record's `pricing` and the report's first sentence say the fault every time, so it is never a quiet switch to quantities. A bound connector whose type is not `cost` is treated as such an outage on purpose, neither refused by CEL (the connector's type is not known at admission) nor ignored (the team named it to price its scope). The alternative, not `Ready` while a bound source fails, is ADR 0032's rule kept for that case.

## Upstream documentation read

- Kubernetes documentation (kubernetes.io), "Common Expression Language in Kubernetes", section "Kubernetes quantity library", read on 2026-12-17 for ADR 0043's `ration.resources`: added in Kubernetes 1.28; `isQuantity(string)` and `quantity(string)` parse a quantity string as `resource.Quantity` does; `sign(quantity)` returns 1, 0 or -1 (a function in the library's source, where the page reads as a method), and `compareTo`, `isGreaterThan` and `isLessThan` compare two quantities. The page's own advice for int-or-string fields is to branch on `type(self)`, which a plain string field avoids.

- OpenCost v1.121.5, the current release (github.com/opencost/opencost, released 2026-11-25), and its Helm chart 2.5.35 (github.com/opencost/opencost-helm-chart, appVersion 1.121.5), read on 2026-12-06:
  - opencost.io "Installation": OpenCost requires Prometheus for scraping metrics and data storage; Helm is the recommended install; it runs in its own namespace (`opencost`).
  - opencost.io "Prometheus" (installation) and "Prometheus metrics" (integrations): `PROMETHEUS_SERVER_ENDPOINT`; the OpenCost scrape job (`/metrics`, `honor_labels: true`, 1-minute interval recommended); the overlap warning with an existing kube-state-metrics.
  - opencost.io "Metrics": the series OpenCost exports (`node_cpu_hourly_cost`, `node_ram_hourly_cost`, `node_total_hourly_cost`, `pv_hourly_cost`, `kubecost_load_balancer_cost`, `container_cpu_allocation`, `container_memory_allocation_bytes`, `pod_pvc_allocation`, …), documented in USD per hour; the required series of node-exporter (`node_memory_MemTotal_bytes`, `node_cpu_seconds_total`, `node_filesystem_*`) and of kube-state-metrics (`kube_node_status_capacity`, `kube_node_status_allocatable`, `kube_pod_container_resource_requests`, `kube_pod_container_resource_limits`, `kube_persistentvolumeclaim_info`, `kube_persistentvolumeclaim_resource_requests_storage_bytes`); the `instance` label deprecated.
  - opencost.io "API": `/allocation` with `window` (durations, RFC 3339 pairs), `aggregate` (cluster, node, namespace, controller, pod, container, labels), `step`, `resolution`, `includeIdle`, `shareIdle`, `idleByNode`; `/assets` with `window`.
  - opencost.io "MCP server": tools `get_allocation_costs`, `get_asset_costs`, `get_cloud_costs`, enabled by default in the chart, port 8081. The source at the tag, `pkg/cmd/costmodel/costmodel.go` and `pkg/mcp/server.go`, adds `get_efficiency`, gives the arguments (`AllocationArgs`: `window`, `aggregate`, `step`, `resolution`, `accumulate`, `share_idle`, `include_idle`, `idle_by_node`, `include_proportional_asset_resource_costs`, `include_aggregated_metadata`, `share_lb`, `filter`; `AssetArgs`: `window`), the answer fields (`cpuCost`, `gpuCost`, `ramCost`, `pvCost`, `networkCost`, `sharedCost`, `externalCost`, `totalCost`, `cpuCoreHours`, `ramByteHours`, `pvByteHours`, and in `transformAllocationSet` no properties and no cluster on an allocation, only its `name`, the aggregate key; an asset's `properties.cluster`, `labels`, `minutes` and `totalCost`, and a `Disk` asset's `byteHours`, `byteHoursUsed`, `byteUsageMax`, `storageClass`, `volumeName`, `claimName`, `claimNamespace`, with no size field), the transport (the Go SDK's streamable HTTP handler with JSON answers), and that the binary logs the server as off by default unless its environment variable turns it on, which the chart does. The tools carry no annotations.
  - opencost.io "On-prem": custom pricing through `opencost.customPricing` in the chart (CPU, RAM, storage, GPU, spot and egress prices); the defaults in `default.json` "based on GCP us-central1".
  - opencost.io "Multi-cluster, single source of data": one OpenCost per cluster; `CURRENT_CLUSTER_ID_FILTER_ENABLED`, `PROM_CLUSTER_ID_LABEL`, `CLUSTER_ID`; the warning that one instance does not give multi-cluster attribution by itself.
  - The chart's `values.yaml` and `templates/clusterrole.yaml` at `opencost-2.5.35`: the exporter's requests (10m, 55Mi) and memory limit (1 GiB), the UI's (the same), `opencost.mcp.enabled: true`, `exporter.defaultClusterId: default-cluster`, `prometheus.internal` and `prometheus.external`; the ClusterRole reads ConfigMaps, nodes, pods, Services, volumes, workloads, autoscalers, disruption budgets and storage classes, with no Secret.
- kube-state-metrics v2.20.0 (github.com/kubernetes/kube-state-metrics, `docs/metrics/` at tag `v2.20.0`, read on 2026-12-06): pod metrics (`kube_pod_container_resource_requests` with labels `resource` and `unit`, cores and bytes; `kube_pod_owner`; `kube_pod_status_scheduled`; `kube_pod_spec_volumes_persistentvolumeclaims_info`; the note that pod-level resources, beta and on by default since Kubernetes 1.34, are not exposed and that kube-scheduler's `kube_pod_resource_request` counts them); deployment metrics (`kube_deployment_spec_replicas`, `kube_deployment_status_replicas_available`); StatefulSet metrics (`kube_statefulset_replicas`, `kube_statefulset_status_replicas_ready`); PersistentVolumeClaim metrics (`kube_persistentvolumeclaim_status_phase`, `_resource_requests_storage_bytes`, `_info`). The version is the sub-chart of the demo's pinned Prometheus chart: prometheus-community `kube-state-metrics` chart 8.6.0, appVersion 2.20.0, whose default collectors include pods, deployments, statefulsets, horizontalpodautoscalers, persistentvolumeclaims, persistentvolumes and services, and not endpointslices.
- prometheus-community `prometheus` chart 29.37.0 (`PROMETHEUS_CHART_VERSION`; `Chart.yaml` and `values.yaml` at tag `prometheus-29.37.0`, read on 2026-12-06): Prometheus v3.15.0; kube-state-metrics 8.6.0 and prometheus-node-exporter as dependencies (node-exporter turned off by the demo's values); the default scrape job `kubernetes-nodes-cadvisor` on `/metrics/cadvisor`, which gives the `container_*` series.
- Prometheus documentation at v3.15.0, the version of the demo's chart (`docs/querying/basics.md` and `docs/querying/functions.md` at tag `v3.15.0`, read on 2026-12-06): a subquery runs an instant query over a range and resolution and returns a range vector; `quantile_over_time(φ, range-vector)` and `max_over_time(range-vector)` over all float samples of the interval; `rate`, `topk`; vector matching with `on` and `group_left` for the owner joins.
- giantswarm/mcp-prometheus v0.17.0 (`README.md` and `internal/tools/prometheus` at that tag, read on 2026-12-26): read-only tools over the Prometheus HTTP API; the instant query tool takes `timeout`, `limit`, `stats`, `lookback_delta`, `unlimited`, and refuses a `timeout` or a `limit` it cannot parse, which v0.11.11 ignored, and every tool takes `prometheus_url` and `org_id` overrides, which the argument rule refuses (§5.6). The 50,000-character cut and the absence of paging are as spec 10 §4 measured them.
- Kubernetes documentation (kubernetes.io), "Resource Management for Pods and Containers", read on 2026-12-06: the scheduler ensures that the sum of the requests of the scheduled containers stays under a node's capacity, so a request is reserved whether used or not; CPU limits are enforced by throttling, memory limits by out-of-memory kills.
- OpenCost specification v0.1 (github.com/opencost/opencost, `spec/opencost-specv01.md`, read on 2026-12-06): workload cost as `max(request, usage)` for resources the scheduler reserves, computed at container level and aggregated; cluster idle cost as the asset cost not allocated to any workload; workload idle cost as the cost-weighted requested resources left unused.
