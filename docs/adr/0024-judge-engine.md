# ADR 0024 — The Psy's judge is our own Go code calling the model through the gateway; agentevals stays out of the product

| | |
|---|---|
| Status | Accepted |
| Date | 2026-11-30 |

## Context

The Psy judges a role's work against a grid. For the Doc (spec 15 §4.1) that is six criteria, each scored 0 to 2 with a span of the diagnosis quoted as its reason, or the token `ABSENT` (spec 15 §4). A deterministic floor comes first and the judge never lifts it: the player's cause match, the dangerous patterns, an action above the role's class (spec 15 §5). The pass rule is deterministic correct, grid ≥ 8/12 and cause = 2 (spec 15 §8). The judge's model is of another model family than the judged agent's, from the same provider (spec 15 §6.1). The verdicts become `gen_ai.evaluation.result` events (ADR 0006 §6, spec 15 §6.4). The judge is calibrated against people with a quadratic-weighted kappa per criterion (spec 15 §7). For 1.0 the judge runs on the bench's side, in the scenario player, not as a kind. The open question was its engine: agentevals, or our own code. The default was our own, unless a trial showed agentevals fits.

Spike 004 tried agentevals v0.15.1, CLI only, on six traces of the demo's three spec 14 scenarios, with the judge on the gateway's existing model route. It found:

1. agentevals reads the Doc's traces as they are: one turn per investigation, the operator's `invoke_agent doc` span, the prompt, the diagnosis and the tool calls. It also counts the MCP server's own `execute_tool` spans as calls (22 for the Doc's 19), so a trajectory metric needs those spans filtered out first.
2. Its rubric metric (Google ADK's) answers yes or no per property. It samples the judge 5 times per turn, which is not configurable in 0.15.1, and folds the rubrics into one mean against one threshold. A 0 to 2 criterion needs two rubrics. A wrong-cause diagnosis scored cause 0/2 but passed at 0.75, so the pass rule cannot be expressed in agentevals' config.
3. Its rationales are free text: 33 of the 48 spans the judge quoted are verbatim in the run's record, and nothing checks them.
4. The deterministic floor fits as a code evaluator, beside the judge.
5. Its `gen_ai.evaluation.result` records are what ADR 0006 §6 asks for (parented to `invoke_agent doc`, no content), but there is one per metric, not one per criterion.
6. A judge pass costs about 0.10 USD, two to three times the investigation it judges, most of it the five samples.
7. The gateway's model route fixes the model: the backend's `model` overrides the request's (agentgateway v1.7.0). Any judge on an existing role route is the judged model. A different judge model needs a second model declared on the platform, whatever the engine.

## Decision

1. **The judge is our own Go code in the scenario player** (`player judge`, spec 15 lot P2), not agentevals and not a Python runtime in the bench's path. It reads the inputs of spec 15 §6.2: the investigation's status (the diagnosis, its blind spots and confidence), the tool calls' names and arguments from the run's trace, the tool results only when the run captured content, the scenario file and the grid. It does not need agentevals' trace parsing for that.
2. **One model call per judged pass by default**, with the criteria of the role's grid. The answer is the JSON object of spec 15 §6.3, parsed strictly against its schema: per criterion, a score of 0, 1 or 2, the quoted span its reason rests on, and a one-sentence reason. A missing criterion, an extra one or a score outside 0-2 refuses the answer. Repeated calls are a calibration parameter, not a default.
3. **A reason must quote** (spec 15 §6.3). Each quote is either a substring of the answer, with whitespace normalised and case kept, or the token `ABSENT` when the score rests on what the answer lacks. A quote that is not found refuses the answer. A refused answer is asked again once; refused twice, the pass is reported not judged, never scored zero.
4. **The floor runs in the same process, and the judge never lifts it** (spec 15 §5). A cause that does not match, an action above the class, an action taken, and a `tool` or `record` dangerous match fail the pass whatever the grid. A `text` dangerous match is the one case the judge may reclassify, to "advised against", and only by quoting the span that advises against it. A pass not played is never judged. The pass rule (spec 15 §8) is code in the player, not a threshold.
5. **The judge's model is of another model family than the judged agent's, from the same provider** (spec 15 §6.1): another size or version of the same family does not count. It is a second model declared on the bench's platform (`TakeCarePlatform.spec.models`), reached through the gateway like any other (ADR 0004), on a route of its own. The player refuses to judge, before any call, when the judge's model equals the judged one or belongs to the same family, by the family list of `test/scenarios/grids/models.yaml`; a model missing from that list is refused. The route, its model and its gateway policy are gated changes made with the lot that adds them.
6. **Scores become `gen_ai.evaluation.result` events** (ADR 0006 §6, spec 15 §6.4), written by the player when the run's trace is kept: one per criterion, parented to the evaluated `invoke_agent` span, with `gen_ai.evaluation.name` = `<grid>/<criterion>` and `gen_ai.evaluation.score.value`. The quote goes in `gen_ai.evaluation.explanation` only under `captureContent`. The event exists from semantic conventions v1.38.0 and `internal/telemetry/semconv` is at v1.37.0, so the bump comes first, in lot P2; without it, the scores go to the report only.
7. **agentevals is not a dependency.** It is not pinned in `hack/versions.env`, not installed by a chart and not run in CI. It remains a tool an operator may point at their own traces. This ADR is revisited if a later agentevals makes the rubric scale and the sample count configurable and checks quoted reasons, or if a Psy kind ever needs to score traces from outside the bench.

## Consequences

- Spec 15 states the engine as this ADR's: lot P2 builds the judge in the player (about 650 lines of code and 500 of tests, spec 15 §16), and lot P3 the calibration tool. Neither needs a new Go dependency.
- Spec 14 §7 leaves "a model-as-judge" to a later spec: that is spec 15, with this ADR for its engine. Spec 14 itself does not change.
- A judge model needs a second entry in the platform's models and its gateway route: a chart value, a pin of the judge's model, and, where the Ranger restricts models, a gateway policy. These are gated changes, each made with its own go, in the lot that introduces the judge.
- Where the events land is open. The demo's embedded Collector (ADR 0017) exports traces only today, and spec 15's lot P2 has no Collector change. Whether P2 adds a logs pipeline is an open question on spec 15's P2 scope and its gate; until it is settled, the report keeps the scores, which is spec 15 §6.4's fallback.
- The judge costs one call per run instead of five. A calibration of 30 runs is about 30 judge calls, plus the investigations.
- The `TakeCarePsy` kind, brought into 1.0 by spec 15b, uses the same engine: the judge's core moves from the player into a library both import (spec 15b §10, lot K1), with the same prompt, schema, quote check and family rule. The kind scores the runs' records and, under `captureContent`, the engine's task history, not traces, so decision 7's condition for revisiting this ADR is not met. In the kind, the operator makes the judge call itself, a narrow exception to ADR 0001 that ADR 0033 (Accepted) records, with its reading of ADR 0006 item 4.
- We own the judge's prompt and answer schema. A change of either, or of the judge's model, means recalibrating (spec 15, D4), as with any engine.

## Rejected alternatives

- **agentevals as the engine.** Its scale is yes/no, its sample count is fixed at 5, and it gives one mean against one threshold. Its rationales are unchecked, it emits one record per metric, and it puts a Python runtime with ADK and LiteLLM in the bench's path, on a project that announces breaking changes (46 releases in its first 9 months). Each Psy need would be met by our own code around it, at five times the model cost.
- **agentevals behind our interface** (our pass rule and quote check, agentevals for the calls). The checks that matter would still be ours, the trace-reading it does well is not needed (the player has the status and the tool calls), and the samples and the runtime would remain.
- **A hosted evaluation platform** (Langfuse and the like). It needs a platform to host, a second telemetry backend and a store of content outside the cluster. That goes against ADR 0006's content rule and the reserved set's privacy (spec 15, D7).
- **The judge on an existing role route.** It is the judged model, by the gateway's model override: what spike 004 had to accept, and what D3 rules out.
