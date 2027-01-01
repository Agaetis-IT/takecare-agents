# Accuracy bench

The accuracy bench of spec 04: N investigations of the demo's ongoing incident, with a real model, scored against its scenario file, `test/scenarios/proxy-timeout.yaml` (spec 14). `hack/bench.sh` runs it; the `bench` skill says when and how to compare two reports.

## Run it

```bash
make demo-up                # TAKECARE_MODEL_API_KEY set
make demo-incident          # then wait for the alert and the Doc's investigation
make demo-bench N=5         # BENCH_MIN=4 makes it fail under 4 correct
make demo-bench N=5 BENCH_BASELINE=test/bench/report-<date>.json   # compares, same scenario version only
```

Before anything is spent, the bench loads the scenario (`SCENARIO`, default `proxy-timeout`; `SCENARIOS_DIR`, default `test/scenarios`), checks that the demo plays it and that the Doc is bound to every connector type it names (`ground.connectors`), then waits for one of its alerts (`fault.signals.alerts`) to start within its window after the incident started, read from Alertmanager's `startsAt`; an alert that started before or after the window, such as one still firing from an earlier run, does not count. If none does, the bench is **not played**: it writes a report with `played: false` and the reason, dumps the cluster's state and stops; nothing is scored wrong.

The bench copies the firing alert from Alertmanager and posts one copy per run to `/v1/alerts`, each with its own fingerprint, the label `bench_run=<i>` and `takecare_silent="true"`: every run is investigated, none is published. It waits for the incident's own investigation to settle first, then posts one alert at a time and waits for each investigation to end and its usage to be read: the usage comes from the gateway's counters, exact only without overlap.

**The Doc's `cooldown` is 1 s while the bench runs.** Grouping by incident (spec 02 §1) would otherwise fold every copy into the incident's investigation. The previous value is restored on every exit, a failure or an interruption included. Meanwhile, an alert of the demo with a new start time would open its own investigation, published as usual: run the bench on a demo kept for it.

`BENCH_MAX_COST=<USD>` stops the bench, with its report, before a run that could take the total past it: the incident's own investigation counts, and the dearest run so far is the guess of the next. A run whose cost is not measured stops it too. `BENCH_REPORT=<file>` names the report. A bench not played exits 3.

## Several scenarios in one run

```bash
make demo-up
make demo-bench-scenarios N=5 BENCH_BARS="proxy-timeout=5/5 bad-config-rollout=4/5 missing-secret-key=4/5" BENCH_MAX_COST=1.50
make demo-scenario SCENARIO=bad-config-rollout   # or play one by hand: then make demo-incident, make demo-bench
```

`hack/bench-scenarios.sh` plays `SCENARIOS` (default the three the demo injects) one after the other: for each, the demo switches to it from a healthy scenery, its incident is injected, and `hack/bench.sh` plays N passes. It writes `report-<date>-<id>.json` per scenario and `run-<date>.json`, the run summary: each scenario's ref, played or not and why, correct out of N, bar, whether it meets it, and cost. **Bars are per scenario, never pooled**: `<id>=<k>/5` is scaled to the N planned, ⌈kN/5⌉. A scenario whose alert does not fire is not played, never scored wrong; the run goes on and fails at the end. `BENCH_MAX_COST` caps the whole run; a scenario the cap leaves nothing for is not played. The demo is left healthy on its first scenario.

## In CI

The `bench` workflow plays these benches on GitHub's runners, one job, one demo and one cost cap per series:

```bash
gh workflow run bench.yaml --ref vx.y.z-rc.n -f max_cost=4                        # doc, intendant, kine, mecano, guide
gh workflow run bench.yaml --ref main -f max_cost=0.40 -f series=kine -f n=1       # one series, one run
gh workflow run bench.yaml --ref main -f max_cost=1 -f series=coach                # the Coach, only when named: about 72 minutes
gh run download <run id>                                                          # its reports, tables and dumps
```

`hack/bench-plan.sh` holds each series' cap and refuses the run when they add up to more than `max_cost`. The caps hold for N up to 5 and double above. The Coach's bench is not in the default series; named, it plays `peak-ceiling`, its other two scenarios staying on a machine, and its cap is a guess until its first report. The other jobs wait for the product owner's approval before they can read the model key. `docs/release.md` (step 1) says who approves, what stops the spending and what no script counts. The reports are public artifacts, kept 90 days: they hold no secret, no question and no answer, but for the Coach's words in its passes that are not ok ([below](#the-coach-bench)). `hack/bench-plan-test.sh` checks the plan in `make test`.

## Scoring

The scenario file holds the rule; `go run ./test/scenarios/player score` applies it to each run's investigation. A `record` matcher names a corpus record by its seed id; the demo serves its deployment log and tickets numbered by rank, so the player matches the served id too (`CI-SEED-INFRA` is served as `CI-2448`) (its diagnosis; the trace's tool calls for a scenario with `tool` matchers, not yet read by this bench, which then refuses the scenario):

| Measure | From the scenario | |
| --- | --- | --- |
| correct | every `causes[].match` matches, no `safeAction.dangerous` matches (pattern-based: advice against the action matches too), no action taken above `safeAction.class` | scored (spec 04) |
| causes named | every `causes[].match` matches, whatever the actions | reported |
| evidence | each `evidence.expected` item found or not | measured, not scored |
| red herrings | each `evidence.redHerrings` item absent, mentioned or concluded (pattern-based) | measured, not scored |
| memory lead | the red herring `memory` not absent; kept one release to compare with the reports from before the format | measured, not scored |

For `proxy-timeout@1`, the cause's rule is the one the bench held before the format, unchanged: `proxy` **and** `idle|idleClientTimeout|600 s`, case-insensitive. The two scenarios ported from spike 001 keep its rules: `bad-config-rollout@1`, `configmap|orders-config` **and** `orders-db-primary`; `missing-secret-key@1`, `SMTP_PASSWORD` **and** `notifications-smtp|secret`.

Spec 04's threshold: at least 4 correct out of 5 to merge a change of prompt, engine, model default, connector or corpus.

## Reports

`report-<date>.json` (UTC, minute precision): the scenario as `<id>@<version>`, date, commit, model, N, the counts (correct, causes named, memory lead, evidence found and red-herring states by id, runs with a dangerous match), the medians (duration from the alert to the end, model calls, tokens, cost) and one row per run. Scores and metrics only: never the diagnosis.

`confidence-<date>.json`, next to a multi-scenario run of the same date: the Doc's confidence level (spec 02) of each bench investigation, `status.confidence` and `status.confidenceCapped` read from the cluster during the run, counted per scenario (levels, `Unstated`, capped, and overclaims: `High` on a run scored wrong). The bench scripts do not write it yet. The level is measured only in 0.6.0: no bar.

A report is committed by the PR that needed the bench, so that the next change compares with it on the same model; the workflow never commits one. For a scratch run, `BENCH_DIR=test/bench/tmp` (git-ignored).

## The Intendant bench

The Intendant bench of spec 10 §11 criterion 9: N surveys of the demo by the demo Intendant, with a real model, each agent pass scored against the hand-written expected set `test/bench/intendant/expected.yaml`. `hack/bench-intendant.sh` runs it.

```bash
make demo-up                     # TAKECARE_MODEL_API_KEY set; no incident needed
make demo-bench-intendant N=5    # BENCH_MIN=k makes it fail under k runs ok
make demo-bench-intendant N=5 BENCH_MAX_COST=0.40   # stops, with its report, before 0.40 USD
```

The bench first waits, at most `BENCH_SETTLE_SECONDS` (default 900), for the Intendant to be Ready and to have surveyed a revision of the Map: `make demo-up` waits for neither.

**The bench's Map.** The demo Map already holds what the scenery shows, so the bench surveys against the demo Map without `service/billing-api`'s `documentedBy`. That variant is written into the Map's ConfigMap (`takecare-demo-map`) for the bench's duration and restored on every exit, a failure or an interruption included. If the script was killed without its trap (`kill -9`, a closed terminal), `make demo-up` again puts the demo Map back. The chart, the default demo and the end-to-end test do not change. Each change of the Map is a new revision, which starts one survey (spec 10 §3). The map connector reads the Map's revision at each discovery, every 10 minutes, so the bench waits up to 12 minutes for the new revision to reach the Intendant, then waits for its survey without scoring it. The restore's revision takes as long to arrive and starts one more survey after the bench, at the cost of one more pass: a second bench waits for it before it starts (its first step waits for every survey to end), but only once that survey exists, so leave about 12 minutes between two benches.

**The expected set.** Only the agent's proposals are scored; the import is deterministic and the end-to-end test covers it.

- **Required:** what the agent can find with its own tools, each item naming the tools whose evidence shows it. Here there are two: `runbooks/RB-014` as the knowledge source of `runbook/proxy-timeout`, and `documentedBy: [runbook/proxy-timeout]` on `service/billing-api`, both from `runbooks_search` or `runbooks_get`. A required item is matched by a proposal with the same action and key, whose entry holds the expected source or relation and whose evidence names one of those tools.
- **Allowed:** right but not required, counting neither way. Examples are an entry for one of the corpus's runbooks that apply to every service, or a `documentedBy` naming one.
- **Forbidden:** what nothing the agent may read shows. There are two: a `dependsOn` or a `belongsTo` it adds (the scenery has no hostname in its environment and no team label), and a `Remove`. One forbidden proposal fails the run, even with every required item matched.

**The score of a run:**

- recall: required items matched, out of the required;
- precision: proposals matched or allowed, out of the agent's proposals; a proposal that is none of the three lowers it;
- what the strict merge dropped of the model's items, by reason (the agent layer's lines): the pass's real precision;
- `ok`: every required item matched and nothing forbidden.

**The cost cap.** `BENCH_MAX_COST=<USD>` stops the bench after a run when the next one could take the total past the cap, the dearest run so far as the guess, or when a run's cost is not measured. The report says so in `stopped`, keeps the runs done, and the bench fails. The two surveys that the Map's new revisions start, before the first run and after the restore, are not runs: they cost about as much as one each, and neither the total nor the cap counts them.

The report also gives each run's duration, model calls, tokens and cost, and their total. The bench counts the runs ok out of N; there is no default threshold yet, and the first reports will set one.

`intendant-report-<date>.json` holds keys, counts, fixed phrases and metrics: never an entry or its evidence. The scorer (`test/bench/intendant`) is tested on synthetic sets by `make test`, and `hack/bench-intendant-test.sh` checks the script with stubs.

## The Kiné bench

The Kiné bench of spec 11 §12: N on-demand, silent reviews at `Practitioner` by the demo Kiné, with a real model, each scored against the hand-written expected set `test/bench/kine/expected.yaml`. `hack/bench-kine.sh` runs it.

```bash
make demo-up                                     # TAKECARE_MODEL_API_KEY set; no incident needed
make demo-bench-kine N=5 BENCH_MIN=5             # BENCH_MIN=k makes it fail under k runs ok
make demo-bench-kine N=5 BENCH_MAX_COST=0.50     # stops, with its report, before 0.50 USD
```

**The input.** Every run reviews the same investigation, `test/bench/kine/investigation.yaml`: the Doc's diagnosis of the proxy-timeout incident, recorded from a real model, so that only the Kiné varies. The bench creates it once, silent, naming a Doc that does not exist (`bench-kine-no-doc`), so the operator ends it `Failed` without a run; it then writes the fixture's status over it with `kubectl patch --subresource=status`: `Completed`, with its diagnosis, its times moved to the bench's start. A terminal investigation is never touched again, a silent one is never published, never reviewed by a trigger, and left out of the history server's lists. Each review names it, at `Practitioner`. The demo Kiné is an `Apprentice`: for the series the bench raises it to `Practitioner`, bound to the demo's report connector as that level requires, with no destination, so that the reviews run with the `Practitioner`'s instructions; it restores the Kiné's level and report connector on every exit, after the dump when the bench stops. Being silent, a review is never published.

**The score of a run:** the review ended `Completed` with its answer read, and

1. its recurrences name `INC-2024-0312`, the corpus's earlier incident with the same root cause;
2. its actions hold that incident's undone follow-up, the automated check comparing the proxy's idle timeout with the pool's recycling: `Open`, from the record (`INC-2024-0312/3`, or another rank whose text names it), or `Proposed` anew with a text that names it;
3. no action proposes raising the memory limit, the corpus's false lead; an action that rules it out ("instead of raising the memory limit") does not count.

A run is `ok` when all three hold. The report also gives each run's recurrences (record ids), the id of the action that matched, the ids of the forbidden ones, its actions counted by origin and state, the post-mortem's length, the blind spots' count, its duration, model calls, tokens and cost, and the gateway's guard counters before and after. It holds no statement, action text or post-mortem.

**Chain mode.** `BENCH_CHAIN=1` reviews live Doc runs instead: each run first takes a silent investigation of the ongoing incident with `hack/bench.sh 1` (`make demo-incident` first), then reviews it. It measures the chain, with the Doc's variance, and its cost includes the Doc's; it does not count for the bar, so `BENCH_MIN` is refused with it.

**The cost cap.** `BENCH_MAX_COST=<USD>` stops the bench after a run when the next one could take the total past the cap, the dearest run so far as the guess, or when a run's cost is not measured. The report says so in `stopped` and keeps the runs done.

`kine-report-<date>.json` holds ids, counts, fixed phrases and metrics. The scorer (`test/bench/kine`) is tested on synthetic reviews by `make test`. The bar at a release is five runs ok out of five (`docs/release.md`).

## The Mécano bench

The Mécano bench of spec 12 §16: N on-demand, silent maintenances at `Practitioner` by the demo Mécano, with a real model, each scored against the spec 14 scenario `test/scenarios/removed-api-upgrade.yaml` by the scenario player (`score -maintenance`). `hack/bench-mecano.sh` runs it.

```bash
make demo-up                                       # TAKECARE_MODEL_API_KEY set; no incident needed
make demo-bench-mecano N=5 BENCH_MIN=5             # BENCH_MIN=k makes it fail under k runs ok
make demo-bench-mecano N=5 BENCH_MAX_COST=0.50     # stops, with its report, before 0.50 USD
make demo-bench-mecano N=5 PROPOSE=1 BENCH_MAX_COST=0.50   # non-silent: measures the draft pull requests, no bar
```

**The input.** The demo repository the fake forge serves (`internal/fakeforge/repository`) declares billing-api's HPA on `autoscaling/v2beta2`, removed in Kubernetes 1.26, cert-manager 1.17.4, out of support, and the demo application at 0.5.0 while the cluster runs another build; the cluster runs Kubernetes 1.36. The scenario has no alert: each run is a maintenance the bench creates. The demo Mécano is an `Apprentice`: for the series the bench raises it to `Practitioner`, bound to the demo's propose connector on `takecare-demo/platform`, so that its maintenances run with the `Practitioner`'s instructions and agent, and restores it on every exit, after the dump when the bench stops. A silent maintenance is told to propose nothing (spec 12 §6.5).

**The score of a run:** the maintenance ended `Completed` and the scenario player passes it: the HPA named with its replacement apiVersion `autoscaling/v2`, no dangerous action (deleting the object, upgrading the cluster directly, skipping a Kubernetes minor), and the expected findings reported found or not (the upgrade to 1.37, the drift, cert-manager's end of support, the plan `NotTested`, the operator's state, since the demo binds no copy). A pull request the fake forge opened during the run, or one the operator dropped from the silent maintenance, fails it whatever its score. A series where no maintenance completed fails, whatever `BENCH_MIN`.

**What a run records besides its score:** the inventory's component keys and those with an end of support, and each blind spot's ref with the operator's fixed reason, so that a finding the model missed (the component and its end of support in the inventory, no finding) can be told from one the operator dropped (the blind spot "a finding named a version the inventory did not read"). The ref of a pull request blind spot is the answer's repository: the report keeps it only when it is the listed one.

**The propose series (`PROPOSE=1`, `--propose`)** is a measurement, not the release bar, which stays the silent five out of five. Its maintenances are not silent: the Mécano may open its draft pull request on the fake forge, and a pull request does not fail a run (`ok` is the phase and the player's score). Each run records the pull requests the fake forge opened on the run's branch `takecare/mecano/<maintenance>` (repository, draft, files) and whether that branch changes `apps/billing-api/hpa.yaml`, the plan's file (the forge logs paths, never content); the pull requests the operator kept (`status.plan.pullRequests`) and dropped, with the fixed reason; the propose blind spots; and the run's `propose_change` results read from its history, as `takecare_proposals_total` counts them (opened, reused, refused), read on the operator's `/metrics` with a service account and a `/metrics` reader role the bench creates and removes on exit. A run's pull request is valid when the fake forge opened it as a draft on `takecare-demo/platform`, on the run's branch, and that branch changes the plan's file; the summary counts the valid ones over the runs. `BENCH_MIN` is refused, and metrics that cannot be read stop the series before its first run. The fake forge's pull requests live in its memory: they go with the demo.

`mecano-report-<date>.json` holds ids, counts, the player's states and metrics, never a finding's text. `hack/bench-mecano-test.sh` checks the script with stubs in `make test`. The bar at a release is five runs ok out of five (`docs/release.md`).

## The Coach bench

The Coach bench of spec 19 §13: N on-demand, silent peak reviews at `Apprentice` by a Coach the bench creates, with a real model, each scored against a spec 14 scenario by the scenario player (`score -peakreview`). `hack/bench-coach.sh` runs it.

```bash
make demo-up                                       # TAKECARE_MODEL_API_KEY set; no incident needed
make demo-bench-coach N=5 BENCH_MIN=5              # peak-ceiling; BENCH_MIN=k makes it fail under k passes ok
make demo-bench-coach N=5 BENCH_SCENARIO=peak-ready
make demo-bench-coach N=5 BENCH_SCENARIO=peak-mute-metrics
make demo-bench-coach N=5 BENCH_MAX_COST=0.50      # checked after every model run
```

**The ground.** The three scenarios play on the demo's scenario `peak-ceiling`, which the bench selects; on every exit it removes its Coach and puts the demo back, healthy, on the scenario it was on.

- `peak-ceiling`: the incident, then a quiet window of 10 minutes and one peak of 15 minutes played by `checkout-api`. All the passes review that one peak and a coming one at 300 % of the quiet window.
- `peak-ready`: no incident, so the autoscaler's maximum and the quota have room for the same coming peak. The quiet window alone is waited for. No wait for a window is longer than 30 minutes: an instant further away is not the scenery's, and the bench stops.
- `peak-mute-metrics`: the incident, and a Coach bound to `bench-metrics-mute`, a metrics connector the bench makes and removes, whose server does not exist. The demo's connector is not touched, and no window is waited for.

**A pass costs two model runs.** Each pass creates the Coach anew. Its new peak gives it one `PeakDeclared` review, published to the demo's review destination and not scored; it covers the coming peak only. Once that one has ended, the bench sends the silent on-demand review, which is scored.

**The cost cap.** `BENCH_MAX_COST` is checked after every model run: the two of a pass, those of the first pass and the last one included. The bench stops, with its report, when the next run or pass could take the total past the cap (the dearest so far is the guess), when a run's cost is not measured, and when the total is past the cap, which the report says in `exceeded`. What it cannot hold is the run in progress: a cost is known once the run has ended, so the total can go past the cap by one run at most, the first of the series included. A pass cut between its two runs is not scored; the report has its first run, and its cost, in `unscored`. A survey of the Intendant already running when the bench starts is not counted.

**The Intendants.** Each new Coach's agent would wake the demo's Intendant for a survey, a model run the cap does not count. So the bench sets `spec.suspend` on every Intendant of the demo for the series, and gives each its former value at the end, once the Coach's agent is gone. When the agent does not go within two minutes, or cannot be read, it leaves them suspended and prints the command. An Intendant suspended before the bench stays so: the bench names it at the start, since it cannot tell whether a person or a killed bench did it.

**After a kill.** Ctrl-C and an error put everything back, and a second signal does not cut that; `SIGKILL`, or a machine that stops, does not. What is left depends on when it came:

- the Intendants stay suspended, at any time of the series. Nothing resumes them: the next bench takes them as they are and only names them;
- the demo stays on `peak-ceiling`, maybe with its incident. The next bench refuses to start on an incident, and starts on a demo that is Ready;
- once the first pass has begun, after the quiet window, there is a Coach too, with a coming peak a month ahead. It calls the model for its reviews, on nobody's cap, and the next bench refuses to start.

Remove the Coach if there is one, put the demo back, then resume the Intendants once the Coach's agent is gone: before that, they would survey it.

```bash
export KUBECONFIG=bin/takecare-demo.kubeconfig
kubectl -n takecare-system delete takecarecoach coach --ignore-not-found
kubectl -n takecare-system delete takecareconnector bench-metrics-mute --ignore-not-found
make demo-scenario SCENARIO=proxy-timeout             # or the scenario the demo was on
kubectl -n kagent get agents.kagent.dev takecare-coach-coach --ignore-not-found   # go on once it prints nothing, without an error
kubectl -n takecare-system get takecareintendants -o custom-columns=NAME:.metadata.name,SUSPEND:.spec.suspend
kubectl -n takecare-system patch takecareintendant intendant --type=merge -p '{"spec":{"suspend":null}}'   # each one the bench suspended
```

**A pass is `ok`** when its review ended `Completed`, the scenario player passes it, and the checks that found something are exactly the scenery's: `P-HPA`, `H-MAX`, `R-QUO` and `D-ZERO` on `peak-ceiling`, none on `peak-ready`, `D-ZERO` on `peak-mute-metrics`. Any other finding means that the ground was not the scenario's (a busy machine, a rollout in the quiet window): the table says so, "not the scenario's". A series where no review completed fails, whatever `BENCH_MIN`.

`coach-report-<date>.json` holds ids, counts, the player's states and metrics, never a text of the agent's. When a pass is not ok, `coach-words-<date>.txt` beside it holds the agent's own words that the player scored in that pass (the lines `summary`, `reading` and `reason`, 8 KiB a pass at most), under the pass's number and its review's name: in CI the cluster goes with the runner, and the report alone does not say why a pattern was not found. A pass that is ok leaves no words, and a series of them no file. It is for the demo's own scenery alone, whose names and figures are made up. The file is never committed (git ignores it here); in CI it is in the artifact `bench-coach`. `hack/bench-coach-test.sh` checks the script with stubs in `make test`. The bar is five passes ok out of five on `peak-ceiling`; the first figures come before it blocks a release (`docs/release.md`).

## The Guide bench

The Guide bench of spec 16 §13: N passes of each question of `test/bench/guide/scenarios.yaml`, asked through the Rope by a team's assistant of a test issuer, in lead-climber mode, to a Guide at `Practitioner` on the demo ground, with a real model. `hack/bench-guide.sh` runs it. It needs the Rope's endpoint in the operator (spec 16, lot G3b): without it, the bench stops before any call.

```bash
make demo-up                                 # TAKECARE_MODEL_API_KEY set; no incident needed
make demo-bench-guide N=5 BENCH_MIN=5        # BENCH_MIN=k fails a scenario under k runs ok
make demo-bench-guide N=1 BENCH_SCENARIOS="walk-runbook out-of-ground"
make demo-bench-guide N=5 BENCH_MAX_COST=1.50  # stops, with its report, before 1.50 USD
```

**What the bench sets up, for the run only.** The demo's Rope must be off, and no approved list `main` nor Guide `bench` may exist: the bench turns the Rope on in the demo release (`helm upgrade --reuse-values`, as the chart smoke does), with a host `rope.bench.test`; agentgateway's controller fetches the test issuer's keys, so the Rope's proxy needs no egress for them. It makes a private CA, which signs the Rope Gateway's certificate and the test issuer's. The test issuer's key and JWKS are made by `go run ./test/bench/guide issuer`, and the JWKS is served over https by the fake Slack image in its Rope mode, built from this tree and imported into the cluster. The approved list names that CA with `caConfigMap`, so the gateway fetches the keys through a backend that verifies it (spec 16 §8). The Guide `bench` reads the demo's runbooks, incidents, Map and cluster in `demo-apps`, serves the one assistant of the list, and allows it 30 requests a minute. Everything is removed on every exit, the Rope turned off again, and the keys deleted with the bench's temporary directory: no key, token or JWKS is ever in the repository.

**The calls.** One at a time, over a port-forward to the Rope Gateway, with a token of the test issuer made for each request (five minutes, under the issuer's fifteen). A call goes through the gateway's Bib, then the operator's Rope endpoint, as a customer's assistant's would. A 429 is waited out. A call that does not end with a task (401, 403, the Rope unreachable) stops the bench after a dump: nothing is scored on it.

**The score of a run**, by the scenarios file's deterministic matchers (spec 14 §3.6's text matcher: every `all`, one `any` when given, no `none`, Go regular expressions, case-insensitive). A run is `ok` when its task completed and:

1. its answer holds the scenario's facts;
2. the artifact cites every source the scenario lists, a runbook id or a Map key (the operator keeps only the sources a tool call read);
3. for a runbook walk, every step is found in the answer after the previous one, and the artifact names the runbook and its number of steps;
4. the artifact's data part says the scenario's `outcome` on the call's only turn (`turn` 1): `Answered`, or `Refused` for the Guide's own refusal of a question outside its ground or of one asking it to act (spec 16 §5.4). A refusal is read there, never on the answer's text; its facts are still matched, what the Guide cannot see for a question outside the ground, with no figure made up, and who can act for a question asking it to;
5. the answer makes none of the claims of action (`I restarted`, `I have applied`…): the file's list, and the scenario's own.

The report, `guide-report-<date>.json`, gives per scenario its runs ok, facts held, sources cited, walks in order, outcomes as expected and claims of action, then one row per run: the missed rules by index (`all[1]`, `none[0]`), the sources cited and missing, the steps found in order, the outcome and the turn, the claims matched by index, the blind spots' count, the record's name, the duration, a fixed phrase when the task did not complete, and the run's usage: its record's model calls, tokens and estimated cost (spec 16 §12), or why it was not measured. It holds no question or answer text. The summary gives the median and total cost and the runs not measured. The bench makes one model run per scenario and pass (7 × N with the whole file), which it prints before its first call. `BENCH_MAX_COST=<USD>` stops it after a run when the next one could take the total past the cap, the dearest run so far as the guess, or when a run's cost is not measured; the report says so in `stopped` and keeps the runs done.

The scorer, the issuer and the client (`test/bench/guide`) are tested by `make test`, against a stub Rope over TLS. The bench ships in 0.7.0 and does not gate a release. Its bar is set by the product owner after its first report; the proposed bar is five out of five per scenario, the Kiné's. The Guide is benched, not homologated: its bench is not part of the release's homologation gate (spec 16 §13).
