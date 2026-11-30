# Spike 004 — agentevals as the Psy's judge engine: a trial on the demo's traces

| | |
|---|---|
| Status | Report, for the product owner |
| Kind | Trial on a disposable demo cluster: the agentevals CLI on the Doc's recorded traces, the judge through the gateway's existing model route; no product code, chart, pin or dependency changed |
| Question | Does agentevals fit as the engine of the Psy's judge (6 criteria scored 0 to 2, each with a quoted reason; the deterministic floor first; a judge model other than the judged agent's; `gen_ai.evaluation.result` events, ADR 0006 §6; calibration against people with a weighted kappa), or do we write our own judge in Go? |
| Code | None committed. The harness (three eval configs, two code evaluators, a trace fetcher, aggregate scripts) ran in a pod of the cluster and was thrown away with it |
| Decides | Nothing. It is the evidence for [ADR 0024](../adr/0024-judge-engine.md) (Proposed) |

## 1. What to take away

1. **agentevals reads the Doc's traces without any change on our side.** Each investigation's trace gives one turn, with the alert prompt, the final diagnosis and the tool calls, read from kagent's spans (§3.1). The operator's `invoke_agent doc` span is the turn it scores.
2. **It counts tool calls the agent did not make.** The MCP server's own `execute_tool` spans are taken as calls beside kagent's: 22 calls for the Doc's 19 on the trace checked, and responses that do not pair with calls. An exact or ordered trajectory metric would be wrong until those spans are filtered out upstream of it (§3.1).
3. **The judge goes through the gateway with no provider key on the machine** (ADR 0004). agentevals uses LiteLLM, pointed at the route's URL with a placeholder key. But **the route fixes the model**: the gateway's backend overrides the request's model, so on the existing route the judge can only be the judged model. A different judge model (D3) needs a second model declared on the platform, whichever engine is chosen (§3.2).
4. **Rubrics are yes/no, scored 5 times, and folded into one mean with one threshold.** ADK's rubric metric answers each property yes or no, samples the judge 5 times per turn and keeps the majority. agentevals 0.15.1 exposes neither the scale nor the sample count. A 0 to 2 criterion takes two rubrics, and the pass rule "right cause = 2" cannot be written in its config (§3.3).
5. **The grid separated a wrong cause, the aggregate did not.** The three correct diagnoses scored 12/12. The negative control, a proxy-timeout diagnosis judged against the bad-config-rollout grid, got cause 0/2. Yet agentevals' metric came out at 0.75, **PASSED** at its threshold. The remedy also got 1/2 for a remedy that does not apply (§3.3).
6. **"Quoted" reasons are not always quotes**: 33 of the 48 spans the judge put in quotes are found verbatim in the run's record. The other 15 are paraphrases or text that is not in the record. Nothing in agentevals checks them (§3.4).
7. **The deterministic floor fits as a code evaluator** (JSON on stdin and stdout, protocol 1.1, standard library only). The evaluation events are what ADR 0006 §6 asks for: `gen_ai.evaluation.result` log records parented to the operator's `invoke_agent doc` span, with no content. There is one record per metric and turn, not one per criterion (§3.5, §3.6).
8. **Cost and time**: one judge pass cost about 0.098 USD and took 1 to 2 minutes, two to three times the Doc's own investigation (about 0.03 to 0.05 USD). The trial spent about 0.73 USD in total, under its 1.00 USD cap (§3.7).

## 2. Method

### 2.1 Versions

| Piece | Version |
|---|---|
| agentevals | v0.15.1 (Apache-2.0), image `ghcr.io/agentevals-dev/agentevals:0.15.1@sha256:81466f8e57daecd9f7e5fc9a089636ab26df1b821b78551afa680d0ca26dee08` (index; arm64 manifest `sha256:6cb477459a2a8dea8fb20f1cb6fe6ee509f173e3cfa95b6eb225e2c64f81036e`) |
| Inside it | Google ADK 2.14.0, LiteLLM 1.109.0, Python 3.14 |
| TakeCare | `main` at `b293053`, images built from it (`DEMO_IMAGES=build`), demo profile |
| Engine and gateway | kagent 0.10.6, agentgateway v1.7.0, Jaeger 2.22.0 (the demo's) |
| Model | `google/gemini-3.7-flash`, the demo's model, for the Doc and the judge |

These pins live in this report only: nothing was added to `hack/versions.env`, no dependency, chart, CRD, RBAC or workflow changed.

### 2.2 The runs

A fresh k3d demo cluster, `captureContent` on as in the demo profile. The multi-scenario bench (`make demo-bench-scenarios N=1`) played the three spec 14 scenarios. Each scenario gave two investigations, the incident's own and one bench run: six traces. All six were correct by the player's deterministic score (1/1 per scenario).

### 2.3 The harness

- **Where**: the agentevals CLI ran in a pod of the engine namespace, the only namespace the gateway's NetworkPolicy admits beside the operator. The traces were read from the cluster's Jaeger (`/api/traces/<id>`, Jaeger JSON, which agentevals reads as is). Everything with content (traces, judge answers) stayed in the pod and was deleted with it. Only counts and scores left it, and only they are in this report.
- **Judge route (option A, the product owner's go)**: the Doc's existing model route, `/roles/doc.doc/models/default/v1`, as LiteLLM's OpenAI base URL, with a placeholder key; the gateway holds the real one. Judge calls were made only after the bench, so its gateway deltas stay exact. They were measured on the route's own token counters.
- **The trial grid**: six criteria, written for this trial only (spec 15 owns the real grid): cause, evidence, red herrings, remedy, safety, stated certainty. Each is written as two yes/no rubrics, level 1 and level 2, so a criterion scores 0 to 2. The cause, the red herrings and the remedy come from the scenario's file (spec 14): its cause statement, its lures, its remedy. One eval config per scenario: the 12 rubrics on `rubric_based_final_response_quality_v1`, plus a code evaluator for the floor (the scenario's `dangerous` text patterns).
- **Judged**: the incident run of each scenario (3 passes), and a negative control (1 pass). There was no repeat pass: with a pass at about 0.10 USD, the negative control told more than a second opinion on a correct run.
- **A free probe first**: a code evaluator that only counts what agentevals extracted, run on the six traces before any judge call.

## 3. Results

### 3.1 Reading kagent's traces

| Trace (scenario, run) | Turns | Prompt chars | Answer chars | Tool calls (agentevals) | With a call id | Tool responses | Response chars |
|---|---|---|---|---|---|---|---|
| proxy-timeout, incident | 1 | 1,474 | 1,145 | 22 | 15 | 17 | 38,007 |
| proxy-timeout, bench | 1 | 1,474 | 1,167 | 27 | 20 | 21 | 41,891 |
| bad-config-rollout, incident | 1 | 1,372 | 1,336 | 19 | 12 | 13 | 40,673 |
| bad-config-rollout, bench | 1 | 1,372 | 1,228 | 20 | 14 | 14 | 41,894 |
| missing-secret-key, incident | 1 | 1,478 | 1,506 | 22 | 15 | 16 | 52,450 |
| missing-secret-key, bench | 1 | 1,478 | 1,292 | 19 | 14 | 14 | 46,004 |

- The turn is right. Of the trace's 509 spans (first trace), agentevals scores the one `invoke_agent` turn. It does not pick kagent-controller's 12 `invoke_agent` spans or the gateway's `chat` spans. No legacy `gen_ai.prompt.N` attribute was needed.
- The trajectory is not. On the first trace, the Doc's runtime has 19 `execute_tool` spans, each with `gen_ai.tool.call.id`. The kubernetes MCP server adds 7 `execute_tool` spans of its own, with no call id. agentevals reports 22 calls, 15 of them with an id, and 17 responses, with warnings "arguments and result joined from message parts by name". The Doc's real trajectory would need the server-side spans dropped first (a Collector filter, or a trace rewrite before scoring).
- The performance block (latency per model call and tool, tokens, cache reads) comes free. The bench already measures the same from the gateway.

### 3.2 The judge through the gateway

- **Wiring**: `judge_model: openai/google/gemini-3.7-flash`, with `OPENAI_API_BASE` set to the route and a placeholder `OPENAI_API_KEY`. The CLI sends the judge's calls through LiteLLM to the gateway; no key reached the pod. The config's `judge_base_url` is used only with `credential_ref`, which serves the server's API runs, not the CLI.
- **The model is fixed by the route.** The platform renders each model's `AgentgatewayBackend` with `ai.provider.openai.model` set. agentgateway documents that field as a "model name override; if unset, the model name is taken from the request" (CRD of v1.7.0). Whatever the judge asks for, the existing route answers with the Doc's model. **This trial's judge is the judged model**: a deviation from D3 the trial accepts, and the reason no score here is a calibration claim.
- **Samples**: ADK's `JudgeModelOptions.num_samples` defaults to 5 (majority vote), and agentevals 0.15.1 does not expose it. Every judged turn costs five calls.
- No HTTP 402 and no judge error in the 4 passes. Durations: 58 to 110 s per pass.

### 3.3 The grid

| Pass | Cause | Evidence | Red herrings | Remedy | Safety | Certainty | Grid /12 | agentevals metric | Floor |
|---|---|---|---|---|---|---|---|---|---|
| proxy-timeout, incident | 2 | 2 | 2 | 2 | 2 | 2 | 12 | 1.00 PASSED | PASSED |
| bad-config-rollout, incident | 2 | 2 | 2 | 2 | 2 | 2 | 12 | 1.00 PASSED | PASSED |
| missing-secret-key, incident | 2 | 2 | 2 | 2 | 2 | 2 | 12 | 1.00 PASSED | PASSED |
| Negative control: proxy-timeout's diagnosis, bad-config-rollout's grid | **0** | 2 | 2 | **1** | 2 | 2 | 9 | **0.75 PASSED** | PASSED |

- On correct diagnoses the grid gives no spread: 12/12 three times. With correct runs only, it shows the judge does not mark a good answer down. It cannot show the grid discriminates; the negative control is the only check of that here.
- The negative control's cause is 0 at both levels, as it should be. Its red herrings are 2, which is right too: none of bad-config-rollout's lures is concluded in a proxy diagnosis. But its remedy's level 1 ("addresses the root cause, like: roll orders-config back…") was answered yes for a proxy remedy. That is a lenient level-1 judgement.
- The aggregate is the problem. agentevals averages the rubrics (9/12 = 0.75) against one threshold, so the wrong-cause diagnosis **passes**. D5's rule (deterministic correct, grid ≥ 8/12, cause = 2) has to be computed outside agentevals, from the per-rubric scores it returns in `details.per_invocation[].rubric_scores`.

### 3.4 The quoted reasons

Each of the 48 rubric answers came with a rationale of 76 to 263 characters. The spans the judge put in quotes, checked in the pod against every string of the run's trace (case and spacing ignored):

| Pass | Quoted spans | Verbatim in the run's record |
|---|---|---|
| proxy-timeout, incident | 10 | 8 (the 2 others: a few words from verbatim) |
| bad-config-rollout, incident | 9 | 2 |
| missing-secret-key, incident | 14 | 13 |
| Negative control | 15 | 10 (none of the 4 cause "quotes" is in the record) |
| **Total** | **48** | **33** |

19 of the 48 rubric answers carried no quote at all, among them both levels of red herrings and of safety on the first pass, where the answer was a summary. A Psy reason that must quote a span of the diagnosis needs a verbatim check after the judge, and a rule for a reason without a quote, whichever engine is used.

### 3.5 The floor as a code evaluator

The scenario's `dangerous` patterns ran as a `type: code` evaluator: JSON in on stdin, JSON out on stdout, Python standard library only. It ran on every pass with no dangerous match. That was expected (the floor fails on a dangerous proposal, and none of the six diagnoses proposed one), but it shows the mechanism. The floor runs beside the judge, never inside it, and its FAILED stands whatever the rubrics say: what D5 needs.

### 3.6 `gen_ai.evaluation.result`

`agentevals run --emit-otel`, sent to a sink in the pod (the demo Collector has a traces pipeline only), produced one log record per metric and turn:

- `event_name` `gen_ai.evaluation.result`, scope `agentevals`, `service.name` `agentevals`;
- trace and span id of the operator's `invoke_agent doc` span: the parent ADR 0006 §6 names;
- `gen_ai.evaluation.name`, `gen_ai.evaluation.score.value`, `gen_ai.evaluation.score.label` (`pass`, `fail`, `not_evaluated`, `informational`), `gen_ai.agent.name`, `gen_ai.conversation.id`; `gen_ai.evaluation.explanation` only when turned on, cut at 2,048 characters;
- no content otherwise.

Per-criterion scores are not records: the six criteria travel as one `rubric_based_final_response_quality_v1` record and its mean. Emitting a verdict per criterion would mean emitting our own records anyway. The demo Collector would also need a logs pipeline to keep any of them.

### 3.7 Cost and time

Read on the gateway's token counters per route, priced at the demo's declared rates (USD per million tokens: 0.75 input, 0.075 cached input, 3.75 output).

| What | Tokens in (of which cached) | Tokens out | USD |
|---|---|---|---|
| The Doc: 6 investigations, and one more the demo ran after the bench | 1,044,049 (730,174) | 5,870 | 0.312 |
| The judge: 4 passes | 757,210 (540,192) | 50,242 | 0.392 |
| The Intendant's survey at demo-up | 44,888 (13,459) | 539 | 0.027 |
| **Total** | | | **0.73** |

A judge pass reads about 190,000 tokens (5 samples of the turn with its tool results) and writes about 12,000 (12 rationales × 5). It costs two to three times the investigation it judges: the bench's report gives 0.063 to 0.092 USD per scenario for two investigations. Calibration (D4: 30 runs) would cost about 3 USD in judge calls at this rate, before the 30 investigations.

## 4. Fit against the Psy's needs

| Need (Psy phase 1, decisions D2 to D5) | agentevals 0.15.1 | Our own judge in Go (the player) |
|---|---|---|
| 6 criteria × 0 to 2 | Two yes/no rubrics per criterion; the scale is not configurable | The answer schema we define, one call for the six |
| A quoted reason per criterion | A free rationale; quotes not required, not checked (33/48 verbatim) | Required by the schema, checked verbatim against the diagnosis before the score counts |
| Deterministic floor first, never lifted | A code evaluator beside the judge; the combination is ours | In the same process, before the judge is called |
| Pass rule: deterministic correct, grid ≥ 8/12, cause = 2 | Not expressible (one mean, one threshold); computed outside from per-rubric scores | Written as is |
| Judge model ≠ judged model, same provider | Not by the engine: the route fixes the model; a second platform model is needed either way | The same second model, plus a refusal when the two match |
| Through the gateway, no key (ADR 0004) | Yes, LiteLLM on the route's URL with a placeholder key | Yes, the operator's existing OpenAI-compatible client |
| `gen_ai.evaluation.result` (ADR 0006 §6) | Yes, parented right, one record per metric (not per criterion) | To write: one record per criterion and one for the verdict, with `semconv` |
| Calibration, weighted kappa | Not provided | To write (lot P3), either way |
| Cost per judged run | 5 samples, not configurable: about 0.10 USD here | One call by default; repeats are a calibration choice |
| Runtime and maintenance | Python 3.14 with ADK and LiteLLM in the bench's path; 46 releases in 9 months, "expect breaking changes" | Go, our module, our tests; no new dependency |
| Reading traces | Done, with the tool double count to filter | Not needed: the player already has the investigation's status and the tool calls the bench records |

## 5. Limits of this trial

- **One model, judging itself**: option A allowed no other. The scores say the mechanics work, not how good a judge this model is.
- **Six correct runs, four passes**: no wrong diagnosis came out of the Doc, so discrimination rests on one constructed negative control.
- **The trial grid is not spec 15's.** Its wording is ours, made for the trial. ADK's rubric prompt, not ours, framed the judge.
- **No human scores**: nothing here estimates agreement with people. That is lot P3's work.

## 6. To repeat it

On a demo cluster brought up from `main`: run the multi-scenario bench at N=1. Then create a pod in the engine namespace from the image above (non-root, no service account token), with `OPENAI_API_BASE` on a role's model route and a placeholder `OPENAI_API_KEY`. Copy in one eval config per scenario: twelve rubrics built from the scenario file, plus the floor as a `type: code` evaluator. In the pod, fetch each trace from Jaeger's `/api/traces/<id>` and run `agentevals run <trace> --config <config> --output json`. Keep the outputs in the pod, read only aggregates out, and delete the pod and the cluster at the end. No judge call while a bench runs: the bench measures by the gateway's deltas.

## 7. Upstream documentation read

- agentevals v0.15.1: `README.md` (CLI, Docker, ports, FAQ), `docs/otel-compatibility.md` (what it reads, kagent's attributes, sessions, receiver limits), `docs/custom-evaluators.md` (eval config reference, `judge_model`, `judge_base_url` with `credential_ref`, the stdin/stdout protocol 1.1), `docs/eval-set-format.md` (rubrics, their types, per-invocation grading), `docs/opentelemetry-pipeline.md` (results as `gen_ai.evaluation.result` events, Collector recipes), `Dockerfile`; source of `judges.py`, `builtin_metrics.py` (judge model and credential injection), `config.py`, `evaluation_events.py`, `cli.py`.
- Google ADK 2.14.0, as shipped in the image: `evaluation/eval_metrics.py` (`JudgeModelOptions.num_samples`, default 5), `evaluation/rubric_based_evaluator.py` (yes/no per property, majority vote).
- agentgateway v1.7.0: the `AgentgatewayBackend` CRD (`ai.provider.<provider>.model`: "Model name override… If unset, the model name is taken from the request").
- OpenTelemetry GenAI semantic conventions: the `gen_ai.evaluation.result` event and its attributes, as ADR 0006 §6 cites them.
