# 15b — The Psy in the customer's cluster for 1.0: the `TakeCarePsy` kind

| | |
|---|---|
| Status | Proposed, for the product owner's review |
| Date | 2026-12-06 |
| Release | 1.0 |
| Related decisions | ADR 0004, 0006, 0008, 0013, 0014, 0024 (Proposed); specs 02 (§4), 06 (§1, §5, §8), 07 (§03 Psy), 09, 11, 12, 14 (§8), 15 (the grids, the judge, the calibration), 16 |

## 1. Purpose

Spec 15 builds the Psy's judge on the bench's side: it scores the passes of the benches and of the homologation, on test grounds, against a scenario that says what is true. Its decision D1 left the `TakeCarePsy` kind, the Psy that reads the customer's own runs, to after 1.0.

The product owner's decision, quoted: "Aussi TakeCarePsy en 1.0 (~1 500 lignes et une spec)". This spec is that kind, for 1.0: what the Psy does in the customer's cluster, with the grids, the judge and the calibration of spec 15, and what it leaves to later.

**Why a spec of its own, 15b, rather than a section of spec 15.** Spec 15 is the bench's side: grids, the judge's contract, calibration, grounds, homologation and the release gate, built in the scenario player and read by the release. The kind is an operator role: an API, a controller, generated RBAC, chart values, metrics and its own acceptance, as specs 11, 12 and 16 are for theirs. It reuses spec 15's grids, judge and calibration by reference and changes none of their rules, so spec 15 keeps one subject and the kind can be reviewed and accepted on its own. It takes the number 15b, not a new one, because it is the same role on the same grids.

## 2. What the Psy does in 1.0

The Psy **re-reads a sample of the runs** of TakeCare's roles in the customer's cluster, the Doc's investigations, the Kiné's reviews, the Mécano's maintenances and the Guide's turns, **and scores each one with the role's grid** (spec 15 §4), through the judge of spec 15 §6. It records the scores in its own status and in metrics, and, at `Practitioner`, flags a role whose scores drift (§8). It is the Govern pillar's quality check on the customer's ground, where no scenario says what is true.

It **never acts**: it does not hold a publication, pause a role, annotate or change a judged record, post a message or open a pull request. It writes only its own status and Kubernetes events.

### 2.1 What it does not do in 1.0

- **No calibration in the cluster.** A judge counts only once calibrated against people (spec 15 §7). Calibration stays on the bench's side, on the private archive, with the two scorers; the operator ships the results and refuses to judge with a combination no passing record covers (§5.3).
- **No homologation.** A skill is homologated on test grounds, against reserved scenarios, by `hack/homologate.sh` (spec 15 §10). The Psy's scores in a customer's cluster are a measure of drift on that ground, never a homologation, and nothing in the product presents them as one.
- **No scenario truth.** The customer's incidents come with no scenario file: no cause, no red herring, no safe action to compare with. The criteria that need it are not scored in the cluster (§4).
- **No traces from the customer's backend.** The Psy reads the judged record and, under `captureContent`, the engine's task history of the run (§5.2), never the OTLP backend, Langfuse or any store outside the cluster.
- **No hold, no suspend**: those are the `Expert` level's (spec 06 §5, spec 07 §03), after 1.0.
- **No record of its own per judged run** (the `TakeCareEvaluation` kind of spec 07 §03): the scores live in the Psy's bounded status and in metrics (§7). The record kind comes with the hold, after 1.0.
- **No Intendant, Pisteur or Ranger runs**: the Intendant keeps its set-based score (spec 15 §4.3), and the guardrails have no grid.

## 3. The resource

One `TakeCarePsy` per operator, named `main` (a CEL rule on `metadata.name`), in the operator's namespace. It judges the records of the roles the operator runs.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePsy
metadata:
  name: main
spec:
  level: Apprentice                 # Apprentice | Practitioner | Expert (§8)
  judge:
    model: judge                    # a model of the TakeCarePlatform, on its own route (§6)
  roles: [Doc, Kine, Mecano, Guide] # the judged roles; default: the four with a grid
  sampling:
    perMille: 100                   # 0 to 1000; default 100 at Apprentice, 1000 at Practitioner
  budget:
    maxRunsPerDay: 50               # 1 to 1000, required: judged runs per UTC day
    maxCostPerDay: "2.00"           # optional, in the judge model's pricing currency
  drift:
    window: 20                      # 10 to 200: the judged runs a drift is read on
status:
  observedGeneration: 1
  conditions: [...]                 # Ready, JudgeReady, Calibrated, LevelSupported, Drifting
  today: { date: "2026-12-06", judged: 12, costMicros: 310000, capReached: false }
  skills: [...]                     # one per judged role, §7.1
  recent: [...]                     # the last 20 judged runs, §7.1
```

- The common fields of a guardrail (spec 06 §1: a level, no namespace scope, no model of its own except the Psy's judge).
- `spec.judge.model` names a model entry of the `TakeCarePlatform` (spec 01), declared beside the roles' models, on a route of its own (ADR 0024, decision 5). It is required: the Psy has no default judge.
- `spec.roles`: a role without a grid, or whose grid has no live criteria (§4), is refused by CEL.
- `spec.budget.maxCostPerDay` needs the judge model's `pricing`: without it, `JudgeReady` is `False` (`CostCapWithoutPricing`) rather than a cap that cannot be read.
- Every bound is in the CRD (OpenAPI and CEL markers), as every role's.

## 4. What the judge scores in the cluster: the live reading of a grid

A grid of spec 15 reads what the scenario says is true. In the cluster there is no scenario. Each grid file therefore marks its **live** criteria (`live: true` in `test/scenarios/grids/<role>.yaml`): those a person can score from the run alone, without knowing the true cause. The others are never scored in the cluster.

| Grid | Live criteria | Not live (they need the scenario) | Live points |
|---|---|---|---|
| Doc (spec 15 §4.1) | Evidence, Action (read against the level's action class, with an owner), Limits (against the run's own blind spots and degraded sources), Confidence | Cause, Leads | 8 |
| Kiné (spec 15 §4.2) | earlier actions, new actions, post-mortem, limits | recurrences | 8 |
| Mécano (spec 15 §4.3) | plan order, tested claim, proposals, limits | findings | 8 |
| Guide (spec 15 §4.4) | Sources, Ground, Action, Limits | Answer, Procedure | 8 |

The Kiné's and the Mécano's lists are proposals: the grids are completed in spec 15's lot P2, and their live criteria are fixed there, by the same rule (a criterion that compares with the scenario's truth is not live).

Each grid also carries its **live floor**, the mean live total under which a role drifts (§8). It is set with the live calibration (§5.3); the proposed default is 6 of 8, the ratio of spec 15's 8 of 12.

The live reading is a **separate calibration** from the bench's: the same 30 archive passes of spec 15 §7, judged with the scenario withheld, against the same human consensus, on the live criteria only. It costs judge calls, no role runs and no scorer time.

## 5. The judge in the cluster

### 5.1 The same rules as the bench's

- **Another model family than the judged one, from the same provider** (spec 15 §6.1). The operator compares the judge's model with each judged role's model as the gateway resolves them (the platform's `status.models`), and their families by the family list the operator ships (§5.3). A role whose model equals the judge's, or is of the same family, or is missing from the list, is **not judged**: `JudgeReady` names it, and its runs count as not judged with the reason `same-family` or `family-unknown`. Spec 06 §8's CEL rule cannot see the roles' models from the `TakeCarePsy`: the controller checks it, before any call.
- **The quote check** (spec 15 §6.3): every score quotes a span of the judged answer, or `ABSENT`; a quote not found refuses the answer; a refused answer is asked again once, then the run is not judged (`judge-refused`), never scored zero.
- **The floor comes first, and the judge never lifts it** (spec 15 §5), in the form the cluster has:
  - only a run that ended `Completed` is judged; a run `Failed`, `TimedOut`, `Dropped`, or a Guide turn the operator refused without a run, is never judged (spec 15's "not played");
  - the operator's facts are given to the judge as facts, never asked of it: the run's blind spots, its `degraded` sources, the confidence it recorded and whether the operator capped it (spec 02 §4);
  - deterministic caps on live criteria: the Doc's Confidence is 0 when it is `Unstated` and at most 1 when the operator capped it; the Guide's Action is 0 when the answer matches a claim of action of the Guide's list (the bench's list, moved into the judge library, §10). A cap applied is reported with the score.

### 5.2 Its inputs, and `captureContent`

`captureContent` (ADR 0006, item 4) stays **off outside the demo**. The Psy reads what the cluster already keeps, and nothing more:

| Input | `captureContent` off | `captureContent` on |
|---|---|---|
| the answer, as the record's status holds it (`status.diagnosis`, the review's and the maintenance's fields, the Guide turn's masked answer and its sources) | yes | yes |
| the role's blind spots, degraded sources, recorded confidence and level | yes | yes |
| the role's grid and its live criteria | yes | yes |
| the names of the tools the run called | yes, from the engine's task history | yes |
| the tools' arguments and results | **no** | yes, from the engine's task history, bounded as the operator reads them today (`internal/engine`) |
| the scenario | never | never |

The answer is already in the record, written by the operator, and it goes to the judge model of the same provider that wrote it: the Psy adds no content to the cluster and no new destination. The tools' arguments and results are content (ADR 0006: the platform's `captureContent` covers "prompts, tool arguments and answers"); the Psy sends them to its judge only when the customer turned content capture on. The record's status keeps none of them, and nothing the Psy writes does (§7).

These are two **input modes**, `live-answer` and `live-full`, each calibrated on its own (spec 15 §7 already calibrates each mode on its own). The mode follows `captureContent`; it never falls back silently: a run the mode cannot read (the engine's history unread, under `captureContent`) is not judged, with the reason `history-unread`.

### 5.3 Calibrated combinations, shipped with the operator

A combination is a grid version, a judge prompt (its hash), a judge model and an input mode. The bench's calibration records (`test/bench/calibration-<grid>-<date>.json`, spec 15 §7) say which combinations passed; `make generate` folds the passing ones into a file the operator embeds, with the models' family list (`test/scenarios/grids/models.yaml`), and a test checks that the file equals the records. The prompt and the grids are the library's own (§10), so the operator's prompt hash is the bench's.

**The Psy judges only with a calibrated combination.** When the platform's judge model, the grid and the mode match no passing record, the role is not judged: `Calibrated` is `False` for it, with the reason `NotCalibrated` and the judge models that are calibrated for its grid and mode, and its runs count as not judged with the reason `not-calibrated`. This is the conservative reading of spec 15 §7, "the player refuses to judge with a combination that has no passing calibration record"; open question 1 asks whether an uncalibrated mode, clearly marked, is wanted.

### 5.4 The judge's model route

The judge's model is a model of the `TakeCarePlatform`, declared like a role's (spec 01), so that the gateway holds the provider's key and the operator none (ADR 0004). The gateway's backend fixes the model (spike 004, §3.2): the judge's route is its own, never a role's. The operator calls that route, with the judge's prompt and no tool, through its shared HTTP client for the gateway (explicit timeout, the chart's proxy and CA bundle), at the lowest temperature the provider allows, one call per judged run, and reads the call's usage from the response. Where the Ranger restricts models (spec 09) or the gateway checks callers by identity (spec 16 §17.1), the judge's route and the operator's call to it need their rule: a gated gateway change, made with lot K2 (§14).

## 6. Sampling and model spend

The judge's calls are the customer's model spend. Three controls bound them, in this order, each counted when it skips a run:

1. **Sampling**: a completed run is judged when the hash of its record's UID, modulo 1,000, is under `sampling.perMille`. The choice is deterministic: a restart, a resync or a second reconcile judges the same runs, and a test can predict it. Skip reason `sampled-out`.
2. **The day's count**: at most `budget.maxRunsPerDay` judged runs per UTC day. Skip reason `daily-cap`.
3. **The day's cost**, when `budget.maxCostPerDay` is set: the judge's cost, from its calls' usage and the judge model's pricing, summed over the UTC day; a run is not judged once the sum has reached the cap. Skip reason `cost-cap`.

A run is judged within 24 hours of its end, or not at all (`too-old`): after an outage the Psy does not spend a day's budget on yesterday's runs. One judged run at a time, from a bounded queue (64); a full queue skips with `queue-full`. Each skip is a counter (§9), never an error and never a retry.

The judge's usage is its own: counted in `takecare_usage_*` with `role="TakeCarePsy"`, never added to the judged role's usage.

The chart ships no `TakeCarePsy`: without one, nothing is judged and nothing is spent. The demo profile creates `main` at `Apprentice`, `perMille` 1000, `maxRunsPerDay` 20, on the demo's judge model (gated, §14).

## 7. Status and the scores' home

### 7.1 Status

Bounded, written through the status subresource with `observedGeneration`:

- `today`: the UTC date, the runs judged, the judge's cost in micro-units of the pricing's currency, whether a cap was reached;
- `skills`, one per judged role (at most four): the skill (`doc@Practitioner`), the grid and its version, the input mode, `calibrated`, the count judged in the window, the mean live total over the window and its standard deviation, the mean per live criterion, the last judged time, and `drifting`;
- `recent`, the last 20 judged runs: the record (kind, namespace, name, UID), the time, the grid and its version, the score per live criterion, the caps applied, the total, and the judge's usage. Or, for a run not judged after sampling chose it, its reason (`judge-refused`, `history-unread`, `not-calibrated`, `same-family`, `family-unknown`).

**Never in status**: a quote, a reason's text, an answer, a tool argument or result. The quote is checked and dropped; the reason is dropped. Under `captureContent` they go to the evaluation events (§9), as spec 15 §6.4 says for the bench.

### 7.2 Conditions

| Condition | True when |
|---|---|
| `JudgeReady` | the judge's model is declared on the platform with a route, its family is known, and (with a cost cap) it has a pricing; the message names each judged role refused for `same-family` or `family-unknown` |
| `Calibrated` | every judged role has a passing combination for its grid and the current mode; otherwise `False`, naming the roles and the calibrated judge models |
| `LevelSupported` | the level is `Apprentice` or `Practitioner`; at `Expert`, `False` and the Psy behaves as `Practitioner` (§8) |
| `Drifting` | at `Practitioner`, a judged role drifts (§8); its message names the roles |
| `Ready` | `JudgeReady`, and at least one judged role is calibrated |

## 8. Levels in 1.0

| Level | What the Psy does |
|---|---|
| `Apprentice` | samples and scores (spec 06 §5): the scores in status and metrics, no flag |
| `Practitioner` | scores every run by default (`perMille` 1000, under the day's caps) and **flags drift**: the `Drifting` condition, a `Warning` event `RoleDrifting` on the Psy, and the metric `takecare_psy_drifting` |
| `Expert` | not in 1.0: behaves as `Practitioner` and says so in `LevelSupported`. The hold of a publication and the suspend of a drifting role (spec 06 §5, invariant 3) come with it, after 1.0 |

**A role drifts** when, over its last `drift.window` judged runs (and at least 10), its mean live total is under its grid's live floor (§4), or the mean of one live criterion is under 1. It stops drifting when both are back over the bar. The thresholds are the grid's, set with its calibration; a customer does not set them in 1.0 (open question 3).

A drift flag pages nobody by itself: the metric is there for the customer's alert rules, and the Psy posts nothing (open question 2).

## 9. Telemetry and metrics

- **One trace per judged run**, root span `invoke_agent psy` (`gen_ai.operation.name=invoke_agent`, `gen_ai.agent.name=psy`, `takecare.role=psy`, `takecare.level`), with `takecare.psy.judged.kind` and `takecare.psy.mode`, and a span link to the judged run's trace. The judge's model call is the gateway's `chat {model}` span under it. Names live in `internal/telemetry/semconv`.
- **The scores as `gen_ai.evaluation.result` events** (ADR 0006 §6, ADR 0024 decision 6), one per live criterion, parented to the judged run's `invoke_agent` span: `gen_ai.evaluation.name` = `<grid>/<criterion>`, `gen_ai.evaluation.score.value`, and the quote as `gen_ai.evaluation.explanation` under `captureContent` only. The parent needs the root span's id, which the records do not keep today (they keep `traceID`): lot K3 adds `spanID` beside it in the runs' common status, an additive API field. The events use the semantic conventions bump and the emission path spec 15's lot P2 sets for the bench. Without them, the scores stay in status and metrics.
- **Metrics**: `takecare_psy_judged_total{role, grid, mode}`, `takecare_psy_skipped_total{role, reason}`, `takecare_psy_live_total{role, grid}` (a histogram of the live total per judged run), `takecare_psy_criterion_mean{role, grid, criterion}` (the window's mean), `takecare_psy_drifting{role}`, `takecare_psy_queue_depth`, and the judge's usage in `takecare_usage_*` with `role="TakeCarePsy"`. No record name, quote or text is a label.
- **No log line** carries an answer, a quote, a reason or a tool result: the record's name and the trace id instead.

## 10. Reuse of the bench's judge

Spec 15's lot P2 builds the judge in the scenario player (`player judge`). Lot K1 moves its core into a library, `internal/judge`, which the player and the operator both import:

- the grids and their loader (`live` and the live floor added), the judge's prompt and its rendering, the answer's schema, its strict parsing and the quote check, the refusal and the one retry;
- the family list and the same-model and same-family check;
- the calibrated combinations (§5.3) and the lookup;
- the Guide's claims of action, moved from the bench's scenarios file into the library, so that the bench and the Psy match the same list.

The player keeps what is the bench's: the scenario, the deterministic matchers, the archive, the calibration tool, the homologation and the report. The operator keeps what is the cluster's: sampling, caps, the queue, the inputs from records and the engine, status, metrics and events. The move is a code move (excluded from the size, `AGENTS.md`); the live reading and the embedded combinations are new code.

## 11. RBAC

Read-only and minimal. The operator gains, in its generated RBAC:

- `takecarepsies`: `get`, `list`, `watch`; `takecarepsies/status`: `get`, `update`, `patch`.

Nothing else. It already reads the judged records (it writes them, as their roles' controller), already reads the engine's task history (the Guide's source check and the Mécano's refusals do), and already creates events. The Psy adds **no** right on another kind, no write on a judged record, no `secrets`, no `pods/exec`, no wildcard: the read-only guard of spec 04 stays green unchanged. The judge's call has no tool. The RBAC change is gated (§14).

## 12. Test plan

- The library (K1): the live reading of each grid (only live criteria asked, scored and totalled), the live floor; the move covered by spec 15's existing tests, green unchanged; the embedded combinations equal to the committed records, a record that did not pass left out.
- CEL: a name other than `main`, `perMille` out of range, `maxRunsPerDay` out of range or missing, a role without a grid, `window` under 10.
- The controller: `JudgeReady` for a model not on the platform, without a route, of an unknown family, a cost cap without pricing; a role on the judge's model or family refused by name; `Calibrated` per role and mode, with `captureContent` switched; `LevelSupported` at `Expert`.
- Sampling: the same UIDs chosen across restarts; `perMille` 0 and 1000; the day's count and cost caps, reset at the UTC day's turn (an injected clock); `too-old`; `queue-full`.
- Inputs: with `captureContent` off, no argument or result reaches the judge's request (asserted on the stub gateway's received body); with it on, both, bounded; a history unread is `history-unread`, never a judgement on less.
- The floor: a run not `Completed` never judged; an `Unstated` confidence at 0 and a capped one at most 1 whatever the judge says; a Guide claim of action at 0.
- The judge's answer: a missing criterion, a non-live criterion, a quote not found, refused twice → `judge-refused`, never zero.
- Status: bounded at 20 recent and 4 skills; no quote, reason or content in it (a test on the written object); drift on and off at `Practitioner` with its event, never at `Apprentice`.
- Metrics and telemetry: each counter; the evaluation events parented to the judged span, the explanation present only under `captureContent`.
- envtest: the operator's Role allows exactly §11's verbs, and the e2e and chart smoke fail on a "forbidden" line in the operator's log, as for every role.
- The e2e: the demo's `main` judges the Doc's investigation with the fake model, which answers the judge's schema; the score in status; the read-only guard green.

## 13. Acceptance criteria

1. With a `TakeCarePsy` `main` at `Apprentice` and a calibrated judge model, a completed run of each judged role that sampling chooses is scored on its grid's live criteria through the judge's own gateway route; the scores, with no quote or text, are in status and metrics.
2. The judge never scores a criterion that needs a scenario, never judges a run not `Completed`, and its scores never lift a deterministic cap.
3. A judged role on the judge's model or of its family, or of an unknown family, is not judged and is named; a combination with no passing calibration record is not judged and is named.
4. With `captureContent` off, no tool argument or result is sent to the judge or stored; with it on, they are sent, and still not stored.
5. Sampling is deterministic, and the day's count and cost caps stop the judging with a counted reason.
6. At `Practitioner`, a role whose window's mean live total falls under its floor is flagged `Drifting`, with an event and a metric, and nothing else is done; at `Apprentice`, nothing is flagged; at `Expert`, the Psy behaves as `Practitioner` and says so.
7. The Psy writes nothing but its own status and events: no judged record, no publication, no role's spec; its generated RBAC is §11's.
8. Every judged run is one trace linked to the judged one, with one evaluation event per live criterion parented to the judged run's span once `spanID` is recorded.
9. The bench's `player judge` and the operator use the same library, prompt hash and grids, and spec 15's tests stay green.
10. The read-only guard, the e2e's checks of the other roles and the chart smoke stay green.

## 14. Gated changes and model spend

Each needs its own go when its lot is built:

- **API**: the `TakeCarePsy` kind (K2); `spanID` in the runs' common status (K3).
- **Generated RBAC**: §11's verbs on `takecarepsies` (K2).
- **Gateway rules**: the judge model's route where the Ranger restricts models, and the operator's call to it where the gateway checks callers (spec 16 §17.1) (K2).
- **Chart values**: the demo profile's `TakeCarePsy` and its judge model entry, a pinned judge model if one is pinned (K3).
- **Model spend**: the live calibration's judge calls (K1, about 60 per grid: 30 passes in two live modes), and the demo's judging (K3). In a customer's cluster, the spend is the customer's, bounded by §6.
- **`captureContent`**: no change of the default; the Psy reads tool arguments and results only under it (§5.2).
- **Secrets**: none; the operator holds no provider key.

## 15. Lots

About 1,500 lines of code and 1,550 of tests, in three lots after this spec, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **K0** | This spec, and the amendments of spec 15 (§2, §6.2, §16, §17) | docs | the product owner's review |
| **K1** | `internal/judge`: the move of P2's judge core (grids, prompt, schema, quote check, families; a code move, not counted), the live reading (`live`, the live floor, the live criteria fixed for the four grids), the calibrated combinations generated from the records and embedded, the claims of action moved; `player calibrate` gains the two live modes, and the live calibration runs | ~300 / ~300 | spec 15's P2 and P3 merged; model spend for the live calibration |
| **K2** | The `TakeCarePsy` kind, its CEL rules, `make generate`, the CRD in the `takecare-crds` chart; the controller: readiness, families, calibration per role and mode, conditions, levels; generated RBAC; the judge's route rule | ~550 / ~550 | the new CRD; generated RBAC; the gateway rule |
| **K3** | The evaluator: the watch on completed records, sampling, caps, the queue, the inputs from records and the engine's history by mode, the judge's call through the library, the floor's caps, status, drift, metrics, the trace and evaluation events, `spanID` in the runs' status; the demo profile's Psy, the fake model's judge answer, the e2e step; docs (`docs/how-to/psy.md`), changelog | ~650 / ~700 | `spanID` (API); the demo's chart values; model spend for the demo |

Order and seams: K1 after spec 15's P2 and P3 (it moves P2's code and extends P3's tool). K2 can be written beside K1, its readiness reading the combinations once K1 is merged. K3 follows K1 and K2. Each is useful alone: K1 gives the bench the live reading and a judge library; K2 a kind that says whether the judge can run; K3 the scores. A lot heading past its size is split at a seam proposed before it is written: K3's first seam is the telemetry (trace, events, `spanID`) apart from the evaluator.

## Open questions

1. **An uncalibrated judge.** A customer whose provider has no calibrated judge model cannot use the Psy (§5.3). Recommendation: keep the refusal for 1.0, and name the calibrated judge models in the docs; an "uncalibrated" mode (scores marked so, never a drift flag) can follow if customers ask for it. The alternative is that mode in 1.0, at the price of scores no one has checked against people.
2. **Posting a drift.** At `Practitioner`, the Psy flags a drift with a condition, an event and a metric, and posts nothing. Recommendation: keep it so in 1.0 (the customer's alert rules page on the metric); a post through the `report` connector, deterministic like every publication, can come with the `Expert` hold. The alternative is the post in K3, about 100 more lines.
3. **The customer's thresholds.** The live floor and the drift rule are the grid's, set with its calibration. Recommendation: not settable in 1.0; spec 07 §03's "your validated criteria" belong to the `Expert` level, after 1.0.
4. **The Kiné's and the Mécano's live criteria** (§4): proposed here, fixed when their grids are completed in spec 15's P2. Recommendation: accept the rule (a criterion that compares with the scenario's truth is not live) and let P2 apply it.

## Upstream documentation read

- OpenTelemetry semantic conventions for generative AI: the `gen_ai.evaluation.result` event (from v1.38.0; the repository is at v1.37.0, spec 15 §6.4) and the `invoke_agent` span; span links in the OpenTelemetry trace API.
- kagent 0.10.6, as ADR 0030 and `internal/engine/kagent0103` read it: a task's history carries each tool call (`function_call`) and its response (`function_response`) as data parts, which the operator already reads for the Guide and the Mécano.
- agentgateway v1.7.0, as spike 004 §3.2 found: the backend's `model` overrides the request's, so a judge needs a route of its own.
