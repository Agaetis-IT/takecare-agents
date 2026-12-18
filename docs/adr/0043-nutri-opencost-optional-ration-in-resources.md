# ADR 0043 — The Nutri works without OpenCost: savings in quantities always, priced when a cost source is bound, and a Ration in resources (amends ADR 0032's decisions 5 and 6)

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-18 |
| Amends | ADR 0032 (decision 5: OpenCost is no longer required, and "missing means not ready" becomes "missing means not priced"; decision 6: the Ration gains a form in resources) |
| Relates to | ADR 0014, ADR 0032; specs 06 (§11, the glossary), 20 (§1 to §7, §9 to §11, §13 to §19) |

## Context

ADR 0032 made OpenCost the Nutri's required cost source: without a bound, `Ready` cost source the Nutri is not `Ready`, no review starts, and there is "no quantities-only mode". Its Ration is a monthly envelope in money (decision 6).

Two facts weigh against that rule:

- Every check of the Nutri's catalogue (spec 20 §5: NUT-01 to NUT-05, NUT-08) detects waste from kube-state-metrics and cAdvisor alone; OpenCost only puts a price on what the checks found. TakeCare's own agents' cost (spec 20 §9) comes from the gateway's usage and the models' pricing, not from OpenCost.
- OpenCost is a building block the customer runs (ADR 0032, decision 5); a team without one got nothing from the Nutri, not even the quantities it had already measured.

The product owner decided, to the question "On rend OpenCost optionnel pour le Nutri ?": "Amender la spec 20 : quantités toujours, prix et Ration en argent si OpenCost". Asked whether the Ration is needed from the first level, since the Nutri compares it from `Apprentice` on (spec 20 §7), the product owner gave the go for a Ration in resources in the same version: "si on a besoin dès le niveau apprenti alors je donne mon Go pour une Ration exprimée en ressources sur la 0.11 avec l'implémentation du Nutri".

`TakeCareNutri` and `TakeCareCostReview` are not released (they come with the Nutri's first lot, NU1a1), so the change of their API is a change of the spec, not a migration.

## Decision

1. **OpenCost is optional.** `connectors.cost` holds zero to four sources. A cost source is no longer a condition of `Ready` (ADR 0014's coverage): the Nutri is `Ready` with a metrics connector and its scope read by its `cluster` connectors.

2. **Quantities always, money when priced.** Every review writes its findings' savings and its totals in quantities (CPU cores, memory GiB, disk GiB), and the sum in `savings.resources`. A review is **priced** when at least one namespace of its scope got a price, and its record says which of three states it is in (`status.pricing`):
   - `NoCostSource`, no source bound: no money field, `SAVINGS` in quantities, no `takecare_nutri_savings` series, and the report's first sentence "not priced: no cost source is bound";
   - `Priced`, sources bound and at least one namespace priced, all or part: the money fields (`unitPrice`, a saving's `monthly`, `monthlyCost`, `savings.monthly`, the `other` total) over the namespaces priced, `SAVINGS` in money, the series set, and the report's sentence "priced by OpenCost at the prices it is configured with";
   - `PricesUnavailable`, sources bound and no namespace priced (every source not `Ready`, unreachable, its route unproven, its cluster unknown, or with no allocation): no money field, `SAVINGS` in quantities followed by `(prices unavailable)`, no series, and a third sentence naming each failing source and its reason.

   Money fields that are not written are absent, never `"0.00"`; the operator deletes the `takecare_nutri_savings` series an earlier priced review set when a later one is not priced. Two flags say what is partial: `savings.resourcesIncomplete` (a blind spot of the reads) and, when priced, `savings.monthlyIncomplete` (a blind spot of the reads or of the prices, a namespace no source prices, a workload with no allocation), which also stands for `monthlyCost`.

3. **Missing means not priced, and says so.** A new condition, `Priced`, True with `ScopePriced` when every namespace of the scope is priced by a bound, `Ready` source:
   - no cost source: `Priced` False with `NoCostSource`, by the team's choice; not `Degraded`, no Warning event, no price blind spot; the report says once "not priced";
   - a bound source not `Ready` (a bound connector of another type than `cost` included, on purpose: the team named it to price): the Nutri stays `Ready` and reviews, but `Degraded` and `Priced` say `CostSourceNotReady`, `ConnectorsReady` names the connector, and each review lists the namespaces it prices as the blind spot `CostSourceUnreachable`, so the money total is incomplete;
   - sources bound and a namespace of the scope none prices: `Priced` and `Degraded` say `NamespacesNotPriced`, and the namespace is the blind spot `CostNamespaceUnpriced` of the money total, never priced at zero.

   When several causes hold, the reason is the first in the order `CostSourceNotReady`, `NamespacesNotPriced` (then `BlindSpots` for `Degraded`), and the condition's message names every cause.

   This keeps ADR 0032's rejection of a **silent** fallback: there is still no fallback price, and a team that bound a source and lost it sees it in its conditions, every record and every report. What changes is that quantities, which need no price, are no longer withheld for a fault of pricing.

4. **The Ration has two forms**, either or both, at least one: `ration.resources` (`cpu`, `memory`, `storage`, any of them, as Kubernetes quantities, the most the scope may reserve) and `ration.monthly` (money, in `spec.currency`). Every line is above zero, since its `used` percent divides by it; CEL refuses a zero line and `ration.monthly` without a cost source. Each stated line is compared with its own total (the requests, the claims' sizes, or the priced total); `RationRespected` is False when a complete line is over, else `Unknown` when a line's total is incomplete, else True. A blind spot of the prices touches the money line only; a blind spot of the reads touches every line. The Ration is compared at every level, `Apprentice` included, and bounds `Practitioner`'s menu and `Expert`'s changes in either form.

5. **The bench keeps OpenCost on the demo** and adds one scenario without a cost source (spec 20 §15.1, `unpriced`): a second Nutri on a namespace of its own, `Ready`, not priced, with the same findings in quantities and a Ration in resources exceeded. The `opencost` add-on does not change.

## Consequences

- Spec 20 is amended in the same pull request as this ADR (§1 to §7, §9 to §11, §13 to §19), and spec 06's glossary line for the Ration.
- The API change (an optional `connectors.cost`, `ration.resources`, `savings.resources`, the two labels) lands with lot NU1a1 under the product owner's go on its diff, as every API change; the estimate of the `Apprentice` lots grows by about 200 lines of code and 275 of tests (spec 20 §17).
- A fourth metric, `takecare_nutri_savings_resources`, carries the savings in quantities; `takecare_nutri_savings` (money) has no series on a review not priced, never a 0, and the series a priced review set is deleted when the next one is not priced.
- For a failing source, this reverses ADR 0032's "missing means not ready": the Nutri stays `Ready` and `Degraded` (spec 20 open question 15).
- A customer can start the Nutri with Prometheus alone and add OpenCost later, keeping its Ration in resources.
- The site's pages that say the Nutri prices with OpenCost stay true of a Nutri with OpenCost; their wording is reviewed with the site's next pass.

## Rejected alternatives

- **Keeping OpenCost required** (ADR 0032 as accepted). It withholds the quantities, which need no price, from every team without OpenCost.
- **Default prices when OpenCost is missing.** A figure in money that no configured source gave would read as a cost; ADR 0032's reasons stand.
- **A bound source not `Ready` keeps the Nutri not `Ready`.** The team asked for prices and must see the fault, but stopping every review loses the quantities for a fault of pricing alone; `Degraded`, `Priced` and the blind spot say it at least as loudly.
- **A quiet switch to quantities when a bound source fails.** Indistinguishable, in a report, from a Nutri bound to no source; the team would not know its prices are gone.
- **The Ration in money only, decided later for `Practitioner`.** The Ration is compared from `Apprentice` (spec 20 §7), so a Nutri without OpenCost would have no Ration at all in 0.11.
- **Exactly one form of the Ration.** Simpler to compare, but a team adding OpenCost would have to drop its Ration in resources to write one in money; kept as spec 20's open question 13.
