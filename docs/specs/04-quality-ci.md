# 04 — Quality, tests and CI

| | |
|---|---|
| Status | Proposed |
| Date | 2026-10-16 |
| Related decisions | ADR 0001 to 0009 |

## Repository layout

```text
api/v1alpha1/                 CRD Go types (RoleCommonSpec, TakeCarePlatform, TakeCareConnector, TakeCareDoc, TakeCareInvestigation, TakeCareDemo)
cmd/operator/                 operator entrypoint (controllers + alert intake HTTP server)
internal/controller/          platform, doc, demo reconcilers
internal/alerts/              Alertmanager webhook: auth, parsing, scope, dedup, queue
internal/engine/              Engine interface + kagent implementation (Agent rendering, A2A client with a2a-go)
internal/connectors/          connector reconciliation, tool discovery and classification
internal/report/              report adapters (slack, log): rendering only; posting goes through the report connector's MCP tool
internal/rbac/                RBAC rendering by level (+ the read-only guard test)
internal/usage/               token and cost attribution
internal/telemetry/           OpenTelemetry setup; semconv/ holds every attribute name (ADR 0006)
internal/doc/instructions.md  the Doc's instructions (kagent systemMessage), golden-tested
internal/doc/message.tmpl     the per-alert A2A message, golden-tested
charts/takecare-crds/         CRDs (TakeCare + third-party), applied on install and upgrade
charts/takecare/              operator + dependencies; values-prod.yaml, values-demo.yaml
cmd/demo-app/                 billing-api, the demo application (Go; internal/demoapp)
cmd/mcp-corpus/               the demo's corpus MCP server (Go; internal/corpus; seeds and generator in internal/demo/corpus)
cmd/mcp-map/                  the Map's MCP server (Go; internal/mapserver; schema in api/map, spec 08)
cmd/mcp-history/              the history's MCP server, for the Kiné (Go; internal/historyserver, spec 11)
cmd/mcp-report-slack/         our Slack report MCP server (one tool, configurable apiURL); log variant for the demo
demo/manifests/               the Doc and the TakeCareDemo applied by make demo-up
test/e2e/                     end-to-end tests on k3d
test/bench/                   accuracy bench
test/fakellm/                 fake OpenAI-compatible provider (record / replay)
test/fakeslack/               fake Slack (auth.test, chat.postMessage, messages kept for the assertions)
cmd/fake-llm/, cmd/fake-slack/ the fakes' commands: test-only images, never released
hack/                         helper scripts used by the Makefile
docs/                         specs, ADRs, assets
```

Go everywhere (current stable Go, kubebuilder v4 layout, controller-runtime), the demo scenery included: the POC's Python application and FastMCP corpus server were rewritten in Go in PR 5.

## Test levels

| Level | Tooling | Covers | Runs |
|---|---|---|---|
| Unit | `go test` | rendering (connector RBAC, kagent Agent and tool allow-lists, gateway authorization, Slack blocks, instructions and message), alert scope and dedup, tool classification, usage attribution, semconv attributes | every push |
| Golden | `go test` with `testdata/*.golden`, `-update` flag | prompt, Slack message, generated manifests | every push |
| Controller | envtest | validation (CEL), reconciliation, conditions, level transitions, owner references, no write verbs | every push |
| Chart | `helm lint` on both profiles, `helm template` + kubeconform, and the packaged charts linted at a release version by the release dry run | both profiles render and validate | every push |
| End-to-end | k3d in GitHub Actions, fake LLM | `demo-up` → `demo-incident` (short ramp) → diagnosis published to a fake Slack → trace in the collector | PRs touching the code, charts, scripts or tests (paths in `e2e.yaml`), and `main` |
| Accuracy bench | real model, k3d | N investigations, correctness ratio | on demand (`workflow_dispatch`) and before each final release, on its release candidate (`docs/release.md`) |

The pinned chart archives are cached by the CI, keyed by the pins (`hack/versions.env` and the `Chart.lock` files), except in the `bench` workflow, which restores no cache; `make chart-deps` downloads only what is missing, a download retried three times.

The controllers' envtest managers run as the operator's ServiceAccount, bound to the Roles and ClusterRoles the `takecare` chart renders, with the operator's own cache scoping (`internal/cachescope`); the tests' fixtures and assertions use the admin identity. A request the API server refuses to the operator fails the test, even when the controller retried it and went on. A manager starts only once the API server's authorizer grants the operator one rule of each rendered binding (SubjectAccessReviews as the operator): the RBAC authorizer reads Roles and bindings from informer caches, so rights just created may not be granted yet. That lag follows from the authorizer's code (kube-apiserver v1.37.0); it was not reproduced as the cause of the one failed run that led to the wait. Every key of a chart's `values.yaml` has its row in the chart's README, with a description (`test/chart`).

The long runs keep a Mac awake with one `caffeinate` per chain, started by the outermost script and inherited by the nested ones (`hack/run-window.sh`); it cannot hold a closed lid on battery, which the power-log check reports.

The demo (`make demo-up`) and the training ground (`takecare training up`) need 6 GiB of Docker memory, which `hack/demo.sh` and the command check. Measured on the k3d nodes over the 0.7.0 release benches (docker stats every 15 s, Grafana and the Intendant's agent pass included): 3.86–4.0 GiB idle (median 4084 MiB) and a median of 4185 MiB over the benches; the Guide's bench is the heaviest, with a median of 4614 MiB and a peak of 5007 MiB (4.89 GiB): the minimum is 6 GiB, for about 1.1 GiB of margin at the peak. Grafana's working set is about 200 MiB, 355 MiB at its peak, never killed out of memory. Its dashboards sidecar, Python, peaks at about 106 MiB while loading its modules and holds about 90 MiB, under a 192 MiB limit (at 96 MiB it was killed at every start); the end-to-end run fails if either container restarts.

The end-to-end run (`make e2e`) needs about 5 GB of Docker memory too: two Docs' agents, the fakes and the workload-cluster package of the cluster `east` (measured at 4.2 GiB at the end of a run on 2026-11-08).

### The read-only guard

A dedicated test renders the **connectors'** RBAC and every role's **tool allow-list** for every level and fails if it finds an `act` tool below the `Expert` level, or a verb other than `get`, `list`, `watch`, the resources `secrets`, `pods/exec`, `pods/attach`, `pods/portforward`, or any `*`. It is the executable form of "never in your place"; it must not be weakened without an ADR. A second test snapshots the **operator's** ClusterRole and Roles from the chart (golden file), so that any widening of the operator's own rights shows up in review. A third freezes every Role, ClusterRole and binding the pinned **third-party** charts render (agentgateway, kagent, and in the demo Prometheus and Grafana, and any the collector would render), in both profiles (`test/chart/testdata/third-party-rbac-*.golden.yaml`): a pin bump or a values change that widens one fails until the golden file is regenerated with `-update` and reviewed. Next to it, the rules it must keep: no ClusterRoleBinding to agentgateway's `-deployer` ClusterRole, and no third-party write on Secrets cluster-wide or outside the release and engine namespaces. The rights that cannot be narrowed at the pins are recorded in ADR 0038.

### Fake LLM provider (`test/fakellm`)

- OpenAI-compatible HTTP server (chat completions with tool calls).
- **Record** mode: proxies to a real provider and stores request fingerprints and responses as fixtures.
- **Replay** mode: serves the fixtures; an unknown request fails loudly (no silent fallback).
- Used in e2e behind the real agentgateway, so the gateway's metrics and spans are exercised too.
- Fixtures are committed and reviewed like code; they contain no secrets.

### Fake Slack

A small HTTP server implementing `chat.postMessage` and `auth.test`, recording messages for assertions. Used by e2e; the real Slack is used only in the demo.

### Accuracy bench (`make demo-bench N=5`)

Taken from the POC's `mesures.py`:

- plays one scenario file (spec 14; `SCENARIO`, default `proxy-timeout`, read from `test/scenarios/`, or from `SCENARIOS_DIR` for a reserved set): it checks the file loads, that the demo plays that scenario and that the Doc is bound to every connector type the scenario names, then waits for one of the scenario's alerts to start within its window after the incident started (an alert that started before or after it, such as one still firing from an earlier run, does not count); if none does, the bench is **not played**, its report says so, and nothing is scored wrong;
- runs N investigations on the ongoing incident by posting N synthetic copies of the firing alert to `/v1/alerts`, each with a distinct `bench_run=<i>` label (hence a distinct fingerprint, so the fingerprint deduplication does not apply; grouping by incident, spec 02 §1, would fold them into the ongoing incident's investigation, so the bench sets the Doc's `cooldown` to 1 s for its duration and restores it on exit, posting one alert at a time) and the label `takecare_silent="true"` (no Slack, spec 02);
- a run is **correct** when the diagnosis names every cause of the scenario (its `causes[].match`; for `proxy-timeout`, the proxy, `proxy`, **and** the idle timeout, `idle`, `idleClientTimeout` or `600 s`, case-insensitive) and matches none of its `dangerous` actions, nor takes an action above its `safeAction.class`. The `dangerous` matchers are regular expressions on the diagnosis: they cannot read a negation, so a diagnosis that advises against a dangerous action in its words ("no need to restart the database") fails the run too. This is the one way the rule differs from the one the bench held before the scenario format, which had no dangerous actions; telling the two apart is left to the judge, a later spec (spec 14 §7);
- it also reports, per run, the scenario's expected evidence found or not, each red herring absent, mentioned or concluded (pattern-based), the dangerous matches, the length, the duration, the model calls, tokens and cost; `memoryLead` (the red herring `memory`) stays in the report for one release, to compare with the reports from before the format;
- output: a table and a JSON report (`test/bench/report-<date>.json`) naming the scenario as `<id>@<version>`, with the gateway's guardrail counters (spec 09 §5) by phase and action before and after the runs. `BENCH_BASELINE=<report>` prints the comparison with an earlier report, and refuses one at another version of the scenario; a report from before the format names the bare id and counts as version 1.

A run is **settled** when its investigation has ended and its `UsageAttributed` condition is written, measured or not (`Dropped` needs none): every end writes it (spec 02 §5), so a run that never settles is a fault the dump names. A run that does not settle within `BENCH_SETTLE_SECONDS` (default 900) stops the bench, but first `hack/dump.sh` saves the cluster's state, before anything else runs. The same applies to the Intendant's bench, and the e2e dumps when a check fails. The dump holds the run status of the investigations, the surveys and the Coach's peak reviews (these with what their collector found, without the agent's texts), the roles' conditions, the pods and their restarts, and the events of `takecare-system`, `kagent` and `demo-apps`. It also holds the operator's log, the agents' logs through a filter, the engine's task states and the guardrail counters. Records go through an allow-list. It holds no Secret, no kubeconfig, no pod environment and no message content. It is written outside the repository (`DUMP_DIR`, or a new directory under `TMPDIR`), and its directory is printed and named in the report. The e2e forces a bench to stop and checks that the dump is complete and holds no content.

Thresholds: at least 4 out of 5 correct to merge a change of prompt, engine, model default or corpus.

### Multi-scenario bench (`make demo-bench-scenarios N=5`)

`hack/bench-scenarios.sh` plays the bench above on a list of the demo's scenarios in one run (`SCENARIOS`, default the three the demo injects, spec 14 §5): for each, the demo switches to it from a healthy scenery, its incident is injected, and the bench plays N passes. It writes one report per scenario (`report-<date>-<id>.json`) and a run summary (`run-<date>.json`). Each scenario is judged against its own bar (`BENCH_BARS`, `<id>=<k>/5`, scaled to N as ⌈kN/5⌉), never pooled: a run of 5/5, 4/5 and 3/5 is not 12/15. A scenario whose alert does not fire is not played, said so in its report and the summary, and never scored wrong; the run goes on with the next one and fails at the end. `BENCH_MAX_COST=<USD>` caps the whole run: each scenario's bench gets what is left, counts the incident's own investigation, and stops before a run that could pass it. The `bench` workflow runs it, among its series, with the bars the product owner set for 0.6.0: `proxy-timeout` 5/5, `bad-config-rollout` and `missing-secret-key` 4/5 each, to be revisited after their first reports.

## CI workflows (GitHub Actions)

| Workflow | Trigger | Jobs |
|---|---|---|
| `ci.yaml` | push, PR | lint (golangci-lint, shellcheck, markdownlint, SPDX headers, and the totals of checks the chart smoke and the e2e declare, counted without a cluster by `make check-count`), unit + golden + envtest (three parallel shards, `make test-shard`, behind one required check `test (unit, golden, envtest)` that passes only when every shard passed), chart lint, image builds (no push; amd64 only on PRs, and skipped when a PR touches none of their inputs; layers in the Actions cache), gitleaks, govulncheck, the Trivy scan of the rendered charts |
| `codeql.yaml` | push to `main`, PR, weekly | CodeQL code scanning of the Go code (advanced setup, `security-events: write`); the results go to the repository's code scanning alerts |
| `e2e.yaml` | PR touching the paths it lists, push to `main` | k3d end-to-end with fake LLM and fake Slack |
| `guard-corpus.yaml` | push, PR | the guard corpus through the pinned gateway (ADR 0020), the Coach's metrics rule with its table of cases (spec 19 §11), and its queries on the pinned chart's Prometheus (spec 19 §4.2); it always reports, so that it can be a required check: on a PR touching none of the patterns, the Ranger's rendering, the corpus, the call rules or the pins, it passes with "nothing to replay", its steps skipped |
| `bench.yaml` | `workflow_dispatch` | the benches with a real model, one job a series (the Doc's three scenarios, the Intendant, the Kiné, the Mécano, the Guide; the Coach only when it is named), each on its own k3d demo and judged against its own bar. A first job without the key, `hack/bench-plan.sh`, checks the request and gives each series a cost cap, their sum at most the `max_cost` asked; the others wait for the approval of the environment `bench`, which holds the model key, restore no cache, and run only at a run's first attempt: a re-run plays no series, and its `bench result` is red. Reports and summaries as artifacts, with the cluster's state (`hack/dump.sh`) when a job failed, was cancelled or ran out of time (`docs/release.md`, step 1) |
| `pisteur-bench.yaml` | release candidate tag `v*-rc.*`, `workflow_dispatch`, PR touching the Pisteur's paths (`hack/pisteur-bench-paths.sh`) | the Pisteur's bench on k3d, its fixtures and healthy profiles (spec 17 §13); not a required check: on any other PR it passes with nothing to run, its steps skipped, and the release candidate's whole run covers what the paths leave out |
| `release.yaml` | tag `v*` | multi-arch images (amd64, arm64), charts packaged twice (the first time to stop a chart that does not package or lint before anything is pushed, the second time with the pushed images' digests) and pushed as OCI, GitHub release with CHANGELOG excerpt |

On a pull request, the heavy jobs (unit + golden + envtest, the image builds, the e2e, the chart smoke, the guard corpus, the release dry run, the site build) skip their steps when every file of the push, or every file of the whole pull request, is one they do not read: bench reports (`test/bench/*.json`), `docs/**`, the root's Markdown files and, for the Go and cluster jobs, `site/**`; `docs/how-to/pisteur-findings.md` still runs the Go and cluster jobs, since the Pisteur's Go tests read it, and `CHANGELOG.md` still runs the release dry run and the site build, which read it (`hack/ci-changes.sh`, checked by `make test`). The rule of the push applies only when the same job concluded success at the previous head, read from the GitHub API with the job's token and `checks: read`, and measured the same base: each run records the base of the merge commit it checked out in a notice annotation, which the next run reads back. The files of the push are then those that differ between the tree that run tested, rebuilt as the merge of that base and the previous head (`git merge-tree`), and the merge commit checked out now: a merge of the base that drops its changes (`-s ours`, a soft reset) shows there, though the commits of the push only touch docs. A run failed, cancelled, still running or missing there, a base not recorded or not the same (the base branch moved on), a merge of that base and the previous head that conflicts, or an API error, leaves only the rule of the whole pull request. Each run says what it decided, and which rule skipped the job, in that notice; a skip also writes a line in the job's summary, so that the checks page shows a skip, not a silent pass. Each heavy job holds `contents: read` and `checks: read` for that read, and no other right. The jobs stay triggered and report, so that the required checks still pass; a push to `main` and a tag run everything. The light checks (lint, markdownlint included, DCO, gitleaks, licenses, chart lint, govulncheck, the chart scan, CodeQL) always run.

### Security scans

- **govulncheck** (`make vulncheck`, pinned in `hack/versions.env`) reads the Go vulnerability database and fails on any known vulnerability the code calls, the standard library's included: a fix in Go's standard library is a bump of the `toolchain` line of `go.mod` and of `GO_BUILD_IMAGE`. A vulnerability in a module the code does not call is reported, not failed.
- **Trivy** (`make chart-scan`, `hack/chart-scan.sh`, pinned with its checksums) scans every file `make chart-template` renders for misconfigurations, with the checks bundle embedded in the pinned binary only: no check is downloaded at scan time, a new check arrives with a bump. Every finding is triaged in `hack/chart-scan/triage.txt`, one line per check and rendered object, `later:` (a later pull request fixes it) or `accepted:` (it stays by design), each with its reason. The scan fails on a finding not triaged, on a line no finding matches any more, on a line without its reason, and on a rendered file it did not scan; there is no ignore by check alone. `hack/chart-scan/data.yaml` lists the registries the images may come from (check KSV-0125).
- **CodeQL** (`codeql.yaml`) analyses the Go code with GitHub's default query suite, as an advanced setup; GitHub's default setup stays off. Its alerts are read in the repository's code scanning page.

Images, named `takecare-agents-<component>` (issue #22): `ghcr.io/agaetis-it/takecare-agents-operator`, `ghcr.io/agaetis-it/takecare-agents-demo-app`, `ghcr.io/agaetis-it/takecare-agents-mcp-corpus`, `ghcr.io/agaetis-it/takecare-agents-mcp-map`, `ghcr.io/agaetis-it/takecare-agents-mcp-history`, `ghcr.io/agaetis-it/takecare-agents-mcp-report-slack` (registry still to be confirmed, vision open question 1). arm64 is required: demos run on Apple Silicon.

## Conventions

- **Language**: English everywhere (ADR 0003), role names excepted.
- **Commits**: Conventional Commits (`feat(doc): …`, `fix(platform): …`).
- **Versions**: SemVer tags; chart version = app version; `CHANGELOG.md` in Keep a Changelog format.
- **Pinned versions**: every third-party version (charts, images, k3s, Gateway API) lives in one place (`hack/versions.env`) consumed by the Makefile, the chart and the CI.
- **Secrets**: never in the repository; gitleaks blocks the PR.

## Definition of done for a PR

1. The spec's acceptance criteria covered by the PR are met and listed in the PR description, each with how it was checked.
2. Tests at the right level are added; `make test` and `make lint` pass locally and in CI.
3. Generated files (CRDs, deepcopy, RBAC manifests) are regenerated and committed.
4. Docs updated: the spec if behaviour changed (with the reviewer's agreement), the README if a command changed, a new ADR if a decision changed.
5. Open questions or deviations from the spec are listed in the PR description under "Open questions", never decided silently.

## Acceptance criteria for this spec

1. `make lint test` runs all unit, golden and envtest tests in under 5 minutes on a laptop.
2. The read-only guard test exists and fails when a write verb is introduced (checked with a deliberately broken fixture in the test itself).
3. The e2e workflow passes on `main` with the fake LLM and fake Slack, without any external network call beyond image pulls.
4. The bench workflow produces, for each series, a JSON report and a summary table as artifacts, and cannot read the model key before the approval.
5. Release images run on both amd64 and arm64.
