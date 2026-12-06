# ADR 0033 — The `TakeCarePsy` kind's judge call is made by the operator, through the gateway and the judge library: a narrow exception to ADR 0001

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Relates to | ADR 0001 (an exception to it), ADR 0004, ADR 0006 (reads its item 4), ADR 0007, ADR 0009, ADR 0024 (extends it to the kind), ADR 0030 (amends its decision 5); specs 06 (§8), 15 (§6), 15b |

## Context

Spec 15b brings the `TakeCarePsy` kind into 1.0: the Psy re-reads a sample of the roles' completed runs in the customer's cluster and scores each one with the role's grid, through the judge of spec 15 §6. ADR 0024 (Proposed) made the judge our own Go code calling the model through the gateway, and placed it in the scenario player, a bench tool. Spec 15b moves the judge's core into a library, `internal/judge`, which the player and the operator both import, and has the operator make the call.

ADR 0001 (Accepted) says the operator does not "investigate, call a model or carry a role's business logic: that is the engine's job". Until now the operator has called no model: it drives runs on kagent over A2A (ADR 0007, ADR 0009) and publishes their results. ADR 0030 (Accepted), decision 5, lists the routes the operator's Bib is admitted on, and says "on no model route: the operator calls no model".

The judge call is not an investigation. It is one tool-less request per judged run, with our prompt and the grid, whose answer is a fixed schema the library parses strictly and checks quote by quote (spec 15 §6.3). Two shapes were weighed:

- **a kagent `Agent` with no tools**, triggered over A2A like every role. It keeps the operator thin in letter, but splits one function in two: the prompt would live in the `Agent`'s instructions and the strict parsing, the quote check and the retry in the operator. The answer's schema and the prompt hash that calibration keys on (spec 15 §7) would then depend on how kagent's runtime assembles the system prompt and the history, which the bench's player does not go through, so the bench's calibration would not carry to the cluster. It also adds an agent, its pod and its Bib sidecar (ADR 0030) for one HTTP call;
- **a narrow exception to ADR 0001**: the operator makes the one call itself, through the same library as the bench, so the bench's prompt hash is the cluster's.

ADR 0006, item 4, says content capture is "required for the Psy". It was written when the Psy was to read production traces. Spec 15b's kind reads no trace: it judges the answer the record already keeps and, only under `captureContent`, the tool arguments and results from the engine's task history. That is a narrower reading, in the conservative direction, and it belongs in an ADR rather than in a spec's paragraph.

## Decision

1. **The operator makes the Psy's judge call: an exception to ADR 0001, and the only one for model calls.** The exception covers exactly:
   - one chat completion request per judged run, plus at most one retry when the answer is refused by the quote check (spec 15 §6.3), never more;
   - with **no tool**: the request declares no tool and no function, and the library refuses an answer that asks for one;
   - built, parsed and checked by the judge library (`internal/judge`), the same code, prompt and schema as the bench's player, so that the prompt hash the calibration records name is the cluster's;
   - sent through the gateway (ADR 0004), on the judge's own model route (spec 15b §5.4), with the operator's shared HTTP client for the gateway and an explicit timeout; the operator holds no provider key;
   - made by the evaluator of the `TakeCarePsy` controller only, on the leader replica.

   Nothing else in the operator calls a model. The roles' reasoning stays the engine's (ADR 0007); the operator still drives their runs and never their reasoning. A second use of a model by the operator needs an ADR of its own.

2. **The operator's Bib is admitted on the judge's model route, and on no other model route.** This amends ADR 0030's decision 5, whose list gains one entry: the judge's route of the `TakeCarePsy` `main`. The judge's route admits the operator's subject only: no role's agent is admitted on it, so that no agent can reach the judge's model. The test over the operator's call sites that ADR 0030 decision 5 describes includes the evaluator's call.

3. **The `TakeCarePsy` kind runs with `captureContent` off, which is how this ADR reads ADR 0006, item 4.** Item 4's "required for the Psy" is read as: the Psy's richest input mode needs content capture; the Psy does not. With capture off, the Psy judges the answer its record already holds and the tools' names (the `live-answer` mode of spec 15b §5.2). With capture on, it also sends the tools' arguments and results, read from the engine's task history, to its judge (`live-full`). The record's status and everything the Psy writes keep none of them, in either mode. The default of `captureContent` is unchanged.

4. **The bound is tested.** A unit test holds that the library's request has no `tools` field and that the operator's package reaches a model only through the library; a golden test holds the judge route's Bib policy admitting the operator's subject alone.

## Consequences

- The bench's calibration carries to the cluster: one library, one prompt hash, one schema, one quote check (spec 15b §5.3, §10).
- The operator gains a model call, and with it a spend that is the customer's. Spec 15b §6 bounds it (deterministic sampling, the day's count and cost reserved in status before each call, a persisted cursor across restarts and the UTC day's turn, no retry on a timeout or a server error, `max_tokens` and an input bound, a token-rate cap on the judge's route).
- The operator's ServiceAccount token, admitted on the judge's route, reaches the judge's model: a stolen operator token could spend on it, up to the route's token-rate cap. ADR 0030's list of residual risks gains this line when lot K2 is built.
- ADR 0024's consequences point here for the kind (its new bullet); ADR 0006 is not edited: this ADR records the reading of its item 4.
- **Specs change**: spec 15b (§5.4, §11, §14, in this pull request); spec 15 §6.2's paragraph on ADR 0006 points here (in this pull request); spec 06 §8 (in this pull request: the judge rule checked by the controller, not CEL); spec 16 §17.1 and ADR 0030's consequences gain the judge's route among the operator's routes when lot K2 is built.
- **Gated items**, each with its own go when its lot is built: the judge's route and its Bib policy, the Ranger's allowed-model entry for the Psy and the route's token-rate cap (gateway rules, K2); the operator's Role for `takecarepsies` (generated RBAC, K2).

## Rejected alternatives

- **The judge as a kagent `Agent` with no tools, triggered over A2A.** It keeps ADR 0001 to the letter, but splits the judge between the `Agent`'s instructions and the operator's parsing, makes the prompt hash depend on kagent's assembly of the request, so that the bench's calibration no longer applies to the cluster, and adds an agent, a pod and a Bib sidecar for one tool-less call.
- **Amending ADR 0001 broadly** ("the operator may call models"): it would open the door to reasoning in the operator. The exception is one call, no tool, one library.
- **Reading production traces from the customer's backend**, as ADR 0006 item 4 first assumed: a new destination and a new credential, and content outside the cluster's records. Spec 15b keeps to the records and the engine's task history.
- **Requiring `captureContent` for the kind**: it would turn content capture on in the customer's production to use the Psy, against ADR 0006's default; the `live-answer` mode judges without it, calibrated on its own.
