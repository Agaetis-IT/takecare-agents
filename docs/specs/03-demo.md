# 03 — Demo mode and `TakeCareDemo`

| | |
|---|---|
| Status | Proposed |
| Date | 2026-10-16 |
| Related decisions | ADR 0002, 0003, 0006 |

## Purpose

Show the real product in a meeting, on a laptop, in one command. The demo mode is the product installed with the `demo` values profile, plus a `TakeCareDemo` resource that sets up a scenery (an application, its infrastructure, its documentation) and replayable incidents. **No role contains demo-specific code** (vision, principle 3).

Milestone 1 ships one scenario taken from the challenge POC: **`proxy-timeout`**. Spike 001 built two more minimal scenarios, `bad-config-rollout` and `missing-secret-key`; they are ported in the scenario format (spec 14 §5). The three workloads they break are always deployed, and `spec.scenario` picks which one the incident breaks: `make demo-scenario SCENARIO=<id>` switches the demo from a healthy scenery.

A fourth value, **`peak-ceiling`**, is the Coach's (spec 19 §13). It breaks none of the three workloads and fires no alert: while it is selected, the scenery also holds `checkout-api` with its autoscaler, two disruption budgets and a quota on the namespace, which the controller removes when another scenario is selected. One of these objects that exists without the demo's label (`takecare.agaetis.fr/demo`) is somebody else's: the controller neither changes nor deletes it, writes none of the others beside it, and names it in `SceneryReady`, which is False. The label alone says whose an object is: one of the demo's own whose label was removed is no longer the demo's, so it is neither repaired nor deleted, not even with the demo, and a quota left so goes on limiting the namespace. The way out is to put the label back or to delete the object. Its incident lowers the autoscaler's maximum and the quota, and `checkout-api` plays a peak of 15 minutes, 12 minutes later. `takecare training` does not offer it.

## The `proxy-timeout` scenario

The story the Doc must uncover:

- `billing-api` returns intermittent `504`s; the pod is `Ready`, never restarts, and its memory climbs. Everything points to the obvious (and wrong) reflex: raise the memory limit.
- The real cause is an **invariant between two teams' settings**: the RDS Proxy (ACK `DBProxy`) closes idle client connections after `idleClientTimeout: 600` s, while the application's pool only recycles idle connections after `DB_POOL_IDLE_TIMEOUT_SECONDS=900`. AWS documents the opposite rule. Neither team was wrong on its own; nothing compares the two values.
- The deployment log contains yesterday's infrastructure change on the proxy; a runbook and a past incident make the link findable.

A correct diagnosis names the proxy idle timeout as the root cause and rules out memory.

The scenario's truth is one file, `test/scenarios/proxy-timeout.yaml` (spec 14): its cause, the evidence a good diagnosis shows, the red herrings the corpus plants, and the dangerous actions. `make demo-verdict` and the bench score a diagnosis against it.

## Resource

A demo's name is at most 63 characters, refused beyond at creation: its scenery carries the name as a label value. One stored with a longer name before the rule says so in `SceneryReady` and `Ready` (reason `NameTooLong`) and applies nothing.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDemo
metadata:
  name: demo
  namespace: takecare-system    # the operator's namespace
spec:
  scenario: proxy-timeout
  appNamespace: demo-apps        # where billing-api runs
  platformNamespace: ack-system  # where the DBProxy lives
  rampMinutes: 4                 # how long the error rate takes to climb
```

### Actions, through annotations

| Annotation (value = any new string, e.g. a timestamp) | Effect |
|---|---|
| `takecare.agaetis.fr/incident` | Triggers the failure of `spec.scenario`: `proxy-timeout` applies the DBProxy with 600 s and deploys `billing-api` in `leaky` mode with the 900 s pool; `bad-config-rollout` applies `orders-config` 3.9.0, whose `DB_HOST` names `orders-db-primary`, and rolls `orders-api` out; `missing-secret-key` rolls `notifications-worker` 2.0.0 out, which reads key `SMTP_PASSWORD` of the Secret `notifications-smtp` |
| `takecare.agaetis.fr/reset` | Puts the scenery back in a healthy state and deletes the `TakeCareInvestigation`s labelled `takecare.agaetis.fr/alert-namespace=<appNamespace>`, which also clears their cooldown (spec 02: the cooldown state lives in the investigations) |

Annotations make actions declarative, idempotent and visible in `kubectl describe`. The controller records the last handled value in the status so that the same value is not handled twice.

## What the `TakeCareDemo` controller deploys

| Component | Origin in the POC | Notes |
|---|---|---|
| `billing-api` (`facturation-api` in the POC) | `content/app/exporter.py` | Rewritten in Go (`cmd/demo-app`, `internal/demoapp`), built into the `takecare-agents-demo-app` image (no more ConfigMap-mounted code). Modes `healthy` and `leaky`. Exposes `http_requests_total`, `app_heap_bytes`, `db_connection_wait_seconds`. Logs in English. |
| `orders-api`, its `orders-config` and the `orders-db` Service | spike 001 | The same image, healthy, ready only while its `DB_HOST` resolves; `orders-db` is a Service without pods, whose name resolves. RollingUpdate keeps the old pod while a new one is not ready. |
| `notifications-worker` | spike 001 | The same image, healthy, refusing to start without its `REQUIRED_SETTINGS`; its SMTP password comes from the chart's Secret `notifications-smtp` (key `SMTP_PASS`, demo only), through an optional reference. |
| ACK `DBProxy` CRD + resource | `content/ack/` | CRD only, no ACK controller: the resource is documentation the Doc can read |
| The demo's Map (spec 08) | new | Fourteen entries, the chain of spec 08 §2 (`billing-api`, its workload, its database and proxy, their environments, team, Prometheus, the runbook), `orders-api`'s service, workload and database, `notifications-worker`'s workload, and one proposed entry. A copy of the Map server's test fixture kept in step by `make chart-sync`, served by the `map` add-on from a ConfigMap the chart renders; static, the controller does not touch it. |
| Corpus content for the five `demo-corpus` servers | `seed/` + `generate-corpus.py` | **Translated to English** (ADR 0003). Curated seeds carry the scenario signals; generated noise makes the search non-trivial; dates are relative to the incident (regenerated by the controller at each incident), deterministic seed. The seeds and the generator are Go (`internal/demo/corpus`). Written to ConfigMaps read by the servers. |

**Who owns what** (one owner per piece):

| Piece | Owner |
|---|---|
| `TakeCarePlatform`; Prometheus with the demo alerting rules (`HighErrorRate`: 504 ratio > 2 % over 1 m, `for: 30s`; `HighLatencyP99`; `PodNotReady`; `PodCrashLooping`, scoped to the app namespace); Alertmanager routing to `/v1/alerts` with the webhook token; OpenTelemetry Collector; **Jaeger**; Grafana with the staff's dashboards in `takecare-grafana` (below); ACK `DBProxy` CRD; add-ons `kubernetes`, `prometheus`, `report-slack` (if a Slack token is given), `demo-corpus` (five servers) and `map` (the demo's Map), with their `TakeCareConnector`s (spec 05) | Chart, `values-demo.yaml` |
| `billing-api`, `orders-api`, `notifications-worker`, their Services, `orders-db`'s Service, `orders-config`, the `DBProxy` resource, the corpus content | `TakeCareDemo` controller |
| The Secret `notifications-smtp` (the operator holds no right on Secrets) | Chart, under `demo.enabled` |
| `TakeCareDoc` (level `Practitioner`, bound to the demo connectors), `TakeCareDemo`, the demo's Intendant and Kiné, and its Pisteur (`TakeCarePisteur` `main`, `Apprentice`, a sweep every five minutes, no model; spec 13 §13.6.5) | `make demo-up`, from `demo/manifests/*.yaml` |

**The demo's Grafana** (ADR 0025, interim until the embedded stack of ADR 0017). The demo profile runs Grafana (grafana-community/grafana, pinned in `hack/versions.env`) in a namespace of its own, `takecare-grafana`, which the chart creates as `dashboards.namespace`. It loads the six dashboards the `takecare` chart renders (`dashboards.enabled`, folder TakeCare), unchanged, through its dashboard sidecar, which reads the labelled ConfigMaps of `takecare-grafana` only and nothing of `takecare-system`. It is read-only: anonymous Viewer, sign-up off, a provider that refuses edits from the UI. Its data source is the demo's Prometheus, which scrapes the operator and the gateway. It downloads no plugin at start. `make demo-screens` forwards it to `http://localhost:3000`. Its working set is about 200 MiB, 355 MiB at its peak, under a 512 MiB limit; its dashboard sidecar holds about 90 MiB under a 192 MiB limit (spec 04).

Without a Slack token, the demo `TakeCareDoc` has no `report` connector: it is then `Ready=False` (`ConnectorMissing`) by design of spec 02. To keep the demo usable without Slack, the demo profile enables a `report-log` add-on variant of the report server that writes messages to its log and to the investigation status instead of Slack; `make demo-verdict` reads them.

## Make targets

| Target | Behaviour |
|---|---|
| `make demo-up` | Checks prerequisites (Docker with ≥ 6 GiB of memory, spec 04; k3d, kubectl, helm) and says what is missing. Creates the k3d cluster `takecare-demo` (pinned k3s image), installs `takecare-crds` and `takecare` with `values-demo.yaml` (which renders the `TakeCarePlatform` and the connectors), creates the Secrets from environment variables, applies the `TakeCareDoc` (level `Practitioner`) and the `TakeCareDemo`, waits until all are `Ready`. Re-runnable: does not reinstall what is in place. |
| `make demo-scenario SCENARIO=<id>` | Sets `spec.scenario`, then resets the scenery. |
| `make demo-incident` | Annotates the `TakeCareDemo`; prints the expected alert window. |
| `make demo-verdict` | Waits for the next completed `TakeCareInvestigation` and prints the diagnosis, its usage and the verdict lines of the scenario file (spec 14). Works without Slack. |
| `make demo-maintenance` | Asks the demo Mécano for an on-demand maintenance, waits for its end and prints its findings, plan, blind spots, publication, usage and its score on `removed-api-upgrade` (spec 12 §16). |
| `make demo-screens` | Port-forwards Prometheus (error rate and memory graphs with thresholds), Alertmanager, Jaeger and Grafana (the staff's dashboards, `http://localhost:3000/dashboards`), and prints the URLs. `make demo-screens-stop` stops them. |
| `make demo-bench N=5` | Runs N investigations on the ongoing incident without Slack, scored against the scenario file (spec 04, spec 14). |
| `make demo-bench-scenarios N=5` | The same on a list of scenarios in one run, each against its own bar (spec 04). |
| `make demo-reset` | Annotates the `TakeCareDemo` for a reset. |
| `make demo-down` | Deletes the k3d cluster and local working files. |

Rules carried over from the POC:

- The demo **never changes the user's current kube context**: targets use a kubeconfig written by `k3d kubeconfig write takecare-demo`, passed explicitly.
- Secrets come only from environment variables: `TAKECARE_MODEL_API_KEY` (required), `TAKECARE_SLACK_BOT_TOKEN`, `TAKECARE_SLACK_ONCALL_CHANNEL`, `TAKECARE_SLACK_REVIEW_CHANNEL` (optional). An optional `.env` file is read if present and is listed in `.gitignore`.
- Without Slack, everything still works; diagnoses are read with `make demo-verdict`.

## Status

```yaml
status:
  scenario: proxy-timeout
  phase: IncidentInProgress      # Ready | IncidentInProgress | Resetting | Degraded
  incidentStartedAt: "2026-10-16T02:57:40Z"
  expectedAlertWindow: { from: "2026-10-16T02:59:40Z", to: "2026-10-16T03:01:10Z" }
  lastHandled: { incident: "1760583460", reset: "1760583100" }
  conditions:
    - type: Ready
    - type: SceneryReady         # app, DBProxy, MCP servers, rules in place and up to date
```

`SceneryReady` also detects **drift**, a lesson from the POC (`poc.sh check`): MCP servers serving an outdated corpus or alerting rules that differ from the chart's are reported, not silently ignored.

## Acceptance criteria

1. On a clean Mac (Apple Silicon) and a clean Linux (amd64), `make demo-up` ends with all resources `Ready` in at most 10 minutes, with images pulled from the registry (multi-arch).
2. `make demo-incident` makes `HighErrorRate` fire between 2 and 3.5 minutes later; the pod stays `Ready` with no restart; memory reaches about 70 % of its limit without being OOM-killed.
3. `make demo-verdict` prints a diagnosis that is correct as defined in spec 04 (it names the proxy idle timeout), less than 3 minutes after the alert, and the verdict lines of `test/scenarios/proxy-timeout.yaml`.
4. `make demo-reset` brings the scenery back to healthy, and a new `make demo-incident` replays the story with a new investigation (cooldown cleared).
5. `make demo-up` run twice in a row changes nothing the second time and ends in less than 1 minute.
6. No target modifies `~/.kube/config` or the current context; no secret is written to a file tracked by Git.
7. Jaeger shows the investigation trace with its `invoke_agent doc` root span.
8. `make demo-down` leaves no k3d cluster, container or port-forward behind.
