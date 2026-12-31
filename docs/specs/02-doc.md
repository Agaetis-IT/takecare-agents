# 02 — `TakeCareDoc`

| | |
|---|---|
| Status | Proposed (engine details confirmed by spike 001) |
| Date | 2026-10-16 |
| Related decisions | ADR 0001, 0003, 0004, 0006, 0007, 0008, 0009 |

## Purpose

The Doc diagnoses incidents, day and night. On every alert in its scope, it investigates read-only and publishes a sourced diagnosis: what it found and where, the root cause, the recommended action and who should take it, the leads it ruled out. **You decide on the treatment.**

This spec turns the challenge POC (Alertmanager → receiver → HolmesGPT → Slack) into an operator-managed role running on kagent, whose tools are connectors (ADR 0007, 0008).

## Resources

### `TakeCareDoc`

Its name is at most 50 characters, refused beyond at creation: its engine agent is `takecare-doc-<name>`, and kagent names the agent's Service after it and sets it as a label value, both at most 63 characters. A Doc stored with a longer name before the rule says so in `Ready` (reason `NameTooLong`), renders nothing more, and takes no alert (the intake counts it as `name_too_long`); what an earlier release rendered for it (routes, model configuration) goes when it is deleted. Each connector slot takes at most 16 names (the map one, one), each at most 253 characters.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDoc
metadata:
  name: doc
  namespace: takecare-system
spec:
  # RoleCommonSpec (ADR 0003)
  level: Practitioner            # Apprentice | Practitioner | Expert
  scope:
    namespaces: [demo-apps]      # must be covered by the bound cluster connector
    # entities: [service/billing-api]   # Map keys, covered through the bound Map (spec 08 §7)
  contentTools: [pods_log]       # content tools the Doc may read (ADR 0014)
  # Doc-specific
  connectors:                    # TakeCareConnector names, by type
    cluster: [kubernetes]
    metrics: [prometheus]
    knowledge: [incidents, runbooks, vendor]
    changes: [deployments]
    tickets: [support]
    cloud: [azure]               # cloud connectors (spec 05, ADR 0021): a ground without Kubernetes, read within their reach
    map: [map]                   # the Map connector (spec 08): one per scope, its five read tools given at every level
    report: report               # the report connector (Slack adapter, or log in a demo without Slack)
  report:
    apprentice: review           # destination of the report connector at the Apprentice level (optional: status only)
    practitioner: on-call        # destination at the Practitioner level
  alerts:
    matchers:                    # optional, Alertmanager-style; default: every alert in scope
      - { name: severity, value: critical }
  investigation:
    timeout: 300s
    cooldown: 15m                # per alert fingerprint
    maxConcurrent: 1
  actTools: []                   # Expert level only (not implemented in milestone 1)
```

**Coverage** (ADR 0014 §1-2, ADR 0008): the Doc is ready when its ground is covered, not when connector types are bound. A namespace of `scope.namespaces` is covered when a bound `cluster` connector declares it in `spec.kubernetes.namespaces` and that connector is given to the agent (its tools are known). Otherwise it is a **blind spot**, listed in `status.blindSpots` under its Map key with a one-sentence message: `NoAccess` when no bound connector declares it, `ConnectorNotReady` when the connectors that declare it are not given (never discovered, or no read tool). Some blind spots give `Degraded=True`, reason `BlindSpots`, naming them, and a `BlindSpotsChanged` event when their set changes; the Doc runs on what it covers. Nothing covered gives `ConnectorsReady=False`, reason `BlindSpots`, and the Doc runs nothing; a scope that selects nothing gives `EmptyScope`. `report` is **required from the `Practitioner` level** (at `Apprentice`, without a report connector, diagnoses stay in status): without it, `ConnectorsReady=False`, reason `ConnectorMissing`. `metrics`, `knowledge` and `changes` are **recommended**: a missing one gives `Degraded`, never `Ready=False`. The **Map** (`connectors.map`, one connector of type `map`, spec 08) is neither required nor recommended: when bound, its five read tools reach the agent at every level, and the instructions name it. The entities of `scope.entities` are covered through the bound Map's validated entries, by spec 08 §7's rule; an entity that is not is a blind spot too (`NotInMap`, `NotValidated`, `NoAccess` or `ConnectorNotReady`), keyed by its Map key. The Doc lists its log tools in `spec.contentTools`: a content tool it does not list stays out of its allow-list, on the agent and at the gateway, and the withheld content tools are named in a `ContentToolsWithheld` event (a listed name no bound connector exposes as content gives a `ContentToolUnknown` warning).

**Clusters** (ADR 0016 §5): a cluster connector reads one cluster, named by its `cluster.name` (a remote cluster, spec 05) or unnamed (the add-on, the demo). A namespace of `scope.namespaces` names no cluster: it is wanted on every cluster the Doc's cluster connectors read, so coverage is checked per (cluster, namespace) pair, and the blind spot's key is `environment/<namespace>` on the unnamed cluster, `environment/<cluster>.<namespace>` on a named one; the instructions name a named cluster's namespaces `cluster/namespace`. An entity lies where its Map sources say, on their cluster (spec 08 §3).

**Several Docs** run side by side when their scopes are disjoint (ADR 0015 §5), for example a second Doc with `scope.namespaces: [ack-system]` and the `report-log` connector beside the one above. Two scopes **overlap** when they share a namespace of one cluster (one namespace name on two clusters is not shared) or an entity, or when an entity of one lies, by its validated Map entry's `kubernetes` sources, in a namespace of the other's `scope.namespaces`. An overlap is a configuration error: the later Doc (by creation time, then name) gets `Ready=False`, reason `ScopeOverlap`, with a message naming the earlier Doc and the shared items and a `ScopeOverlap` warning event, and runs nothing; the earlier one keeps running. A later Doc is compared with every earlier one, whatever their own state: in a chain where A overlaps B and B overlaps C (A and C disjoint), B and C are both `ScopeOverlap`, and an alert in both B's and C's scopes goes to B, which runs nothing until the scopes are fixed. A Map that does not answer gives no overlap: one is never guessed. A Doc with `scope.entities` only is valid and takes the alerts that resolve to them.

### `TakeCareInvestigation`

One per handled alert, created by the operator, namespaced with the Doc. It is the investigation's record and the deduplication state (it replaces the POC's reliance on Holmes `HealthCheck` objects).

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareInvestigation
metadata:
  name: doc-3fa29c1b07-a1b2c3          # from the alert fingerprint and startsAt
  namespace: takecare-system
  labels:
    takecare.agaetis.fr/role: doc
    takecare.agaetis.fr/fingerprint: 3fa29c1b07e4d2aa
    takecare.agaetis.fr/alert-namespace: demo-apps
    takecare.agaetis.fr/alertname: HighErrorRate
    takecare.agaetis.fr/alert-entity: service.billing-api   # when the alert resolved to a Map entry
spec:
  roleRef: { kind: TakeCareDoc, name: doc }
  alert: { name: HighErrorRate, service: billing-api, namespace: demo-apps, workload: billing-api, firedAt: "2026-10-16T03:00:12Z", labels: {}, annotations: {}, source: alertmanager, entity: service/billing-api }
  level: Practitioner                  # level at creation time
  silent: false
status:
  phase: Completed                     # Queued | Running | Completed | Failed | TimedOut | Dropped
  startedAt: "2026-10-16T03:00:13Z"
  completedAt: "2026-10-16T03:00:51Z"
  engine: { kind: kagent, agent: takecare-system/doc, taskID: "…" }
  diagnosis: "…"                       # the agent's answer, unchanged
  published: { connector: report, destination: on-call, ok: true }
  usage: { modelCalls: 7, inputTokens: 41250, cachedInputTokens: 30200, outputTokens: 1310, estimatedCost: "0.0093 USD", approximate: false }
  traceID: 4bf92f3577b34da6a3ce929d0e0e4736
  confidence: High                     # High | Medium | Low | Unstated (§4, Confidence)
  confidenceCapped: false              # true when a stated High was recorded Medium
  resolvedAt: null
```

Printer columns: `ALERT`, `PHASE`, `PUBLISHED`, `CONFIDENCE`, `AGE`. Ended investigations are kept 90 days, at most 2000 of them, the oldest ended going first past that count; both are chart values (spec 11 §5).

## Flow

```text
Alertmanager ──POST /v1/alerts──▶ operator (alert intake)
                                    │ 1. authenticate, parse, keep firing alerts in scope
                                    │ 2. dedup: create TakeCareInvestigation (deterministic name), cooldown
                                    │ 3. start trace: invoke_agent doc
                                    ▼
                    A2A message/send ──▶ agentgateway ──▶ kagent Agent "doc"
                                                            │ MCP tools through the gateway,
                                                            │ restricted to the level's allow-list
                                                            ▼
                    task completed, artifact = diagnosis
                                    │
                                    ▼
          operator publishes through the report connector (destination by level), ends the trace,
          writes the TakeCareInvestigation status
```

### 1. Alert intake

- Built into the operator binary, on the `takecare-alerts` Service, port 8080. It is the Doc's trigger, configured on the Doc's controller, not on the platform.
- **One internal alert format** (ADR 0015 §4): each alert source has its path and an adapter that turns its payload into **alert records** (`spec.alert` of the investigation: name, fingerprint, namespace, workload, service, `firedAt`, labels, annotations, `source`, `entity`); nothing below the adapters reads a source's format. The state (firing or resolved) and the `takecare_silent` flag travel beside the record. Milestone 1 has one adapter: **Alertmanager** on `POST /v1/alerts` (webhook payload version 4). The body limit, the token and the `202`/`503` contract below are per path, shared code.
- Bearer token from a Secret generated by the chart (`takecare-alerting`, key `token`); the chart prints the Alertmanager receiver snippet to use (and creates an `AlertmanagerConfig` when Prometheus Operator is detected). Missing or wrong token: `401`. Body limited to 1 MiB; malformed payload: `400`.
- **The token identifies the cluster** (ADR 0016 §5): the intake accepts a request whose bearer token equals, in constant time, the operator's token (the unnamed cluster) or the token of a cluster connector's `cluster.alertTokenSecretRef` (that cluster: one token per workload cluster's Alertmanager). The token is compared with every candidate before deciding, so that the time says nothing of which matched; no match is `401`. A value the operator's token or an older connector already holds is not a candidate for a newer connector (ADR 0037): the first holder keeps it, and the newer connector is `Ready=False`, reason `AlertTokenNotAllowed`. The tokens are read by name from the API server, at most once every 10 seconds whatever the number of requests, authenticated or not (one read at a time; the requests that arrive during it take its result): the operator caches no Secret (§3). A `cluster` label that contradicts the token's cluster is ignored and counted (`takecare_alerts_ignored_total{reason="cluster_mismatch"}`); the record carries the cluster (`spec.alert.cluster`, label `takecare.agaetis.fr/alert-cluster`), empty for the unnamed cluster. From outside the administration cluster, the customer exposes `takecare-alerts` through their ingress with TLS termination (the token travels over TLS).
- Only `firing` alerts are investigated; `resolved` alerts set `resolvedAt` on the matching investigation.
- **Resolution to a Map entry**: a firing alert is resolved to a validated Map entry through the Map server's `/resolve` (rule in spec 08 §7) of the `Ready` map connectors of the operator namespace that are add-ons (a connector declared by `url` exposes the MCP contract only and is not asked), by name: the first hit wins, 2 s per call. A hit sets `spec.alert.entity` and the label `takecare.agaetis.fr/alert-entity` (`/` as `.`). A miss or an unreachable server is not an error: the alert goes on without an entity. `takecare_alerts_resolved_total{result}` counts `hit`, `miss` (a Map answered, none knew it), `unavailable` (an eligible connector is not `Ready` or its server did not answer) and `none` (no eligible connector: no call, so that an install without a Map never reads as a Map outage).
- **In scope** (ADR 0015 §5, ADR 0016 §5): a Doc covers the alert when the alert's entity is in its `scope.entities`, or its (cluster, namespace) is one of the Doc's places: the namespace in its `scope.namespaces` and the cluster one its cluster connectors read (from their spec; a Doc without a cluster connector reads the unnamed cluster); the Doc takes it when the alert also matches `spec.alerts.matchers` and the Doc is not suspended. Docs are taken by creation time, then name, so that an overlap (flagged `ScopeOverlap` on the later Doc) still routes to the earlier one; the intake does not read that condition. An alert whose entity, or place when it is covered by place only (`environment/<namespace>`, or `environment/<cluster>.<namespace>` on a named cluster), is one of the Doc's blind spots is counted `outside_ground`. Out-of-scope alerts are counted (`takecare_alerts_ignored_total{reason}`) and dropped.
- **Deduplication**: the investigation name is derived from the fingerprint and `startsAt`; creating it is the deduplication (`AlreadyExists` is success). Every replica serves the webhook; reconciliation runs on the leader. A fingerprint with an investigation created within `cooldown` is skipped. Deleting investigations clears their cooldown.
- **Delivery**: an error on one alert of a webhook answers `503` although the alerts before it are recorded; Alertmanager resends the whole group, which is idempotent by construction (deterministic names: a resent alert is a duplicate). The intake's metrics therefore count deliveries, not distinct alerts. The token is read by name, at most once every 10 seconds (a rotation is taken within 10 seconds and needs no restart); with `helm template` or a GitOps tool the Secret is created by the customer (`alerting.existingSecret`), since a generated one would change at every sync.
- **Grouping by incident** (issue #9): one incident can raise several alerts with distinct fingerprints (`missing-secret-key` raises `PodCrashLooping` and `PodNotReady` for the same pod). The incident key is the alert's **Map entry** when it resolved to one (`entity:` and the key), so that alerts of one entry on several workloads are one incident; otherwise the alert's cluster when named, its `namespace` and its **workload, taken from the alert's labels only** — `deployment`, `statefulset`, `daemonset` or `job_name`, else the `pod` label without its generated suffixes, else `service`, else the alert name (so that, within the cooldown, every alert of a namespace that carries none of these labels is one incident: grouping is preferred to a duplicate) — never from a read of the customer's cluster (the operator has no right there). Resolution is per alert: two alerts of one pod where one resolves and the other does not are two incidents; a Map whose entry lists every alert of the entity in `alertedBy` keeps them together. An alert whose incident already has an investigation created within `cooldown` is folded into it (`status.alerts`, counted as `grouped`) instead of opening its own: one investigation, one publication, one cost per incident. The fingerprint deduplication applies first.
- **Silent alerts**: label `takecare_silent="true"` → investigated, never published (status only). Used by the bench (spec 04).
- **Limit per cluster**: each cluster, the one the token identifies, has a token bucket of 5 investigations that earns one back each minute, per operator replica. The intake runs on every replica, each with its own buckets, and the Service spreads deliveries across them: with the production chart's 2 replicas, one cluster starts at most 10 investigations at once and earns 2 a minute (120 an hour at most; the run queue holds 20, so one cluster's burst takes at most half of it). Only an alert that would create an investigation spends a token: duplicates, cooldown and grouping cost nothing, so one incident's alerts still fold. A cluster that has spent its tokens never spends another's. The buckets are bounded (1,024; idle ones are dropped first, then the clusters past the bound share one overflow bucket). An alert that finds its cluster's bucket empty is not recorded and is counted `takecare_alerts_ignored_total{reason="rate_limited"}`; the rest of the delivery is handled (folds, resolutions, other alerts' records stay) and the answer is `429` with `Retry-After`, the seconds until the next token on the replica that answered (another replica may have one sooner). Alertmanager does not retry a `429`: a limited alert comes back with its group's next notification (`group_interval`, or `repeat_interval` when the group has not changed).
- **Bounds of a delivery**: one delivery handles at most 200 firing alerts; the firing ones past them are counted `{reason="over_cap"}` (Alertmanager's `max_alerts` bounds them at the sender). Resolved alerts past them are still handled, since they only stamp an existing investigation: Alertmanager sorts a group's alerts, so a dropped resolution would be dropped again at every notification. Its work is bounded at 45 s, so that a slow API server answers `503`, which Alertmanager retries, rather than a cut connection. The intake's server reads a request within 30 s (headers within 10 s, 64 KiB at most), answers within 60 s and closes an idle connection after 60 s.
- The endpoint answers `202` once the investigation is created; the work is asynchronous.

### 2. The engine: a kagent `Agent` (ADR 0007)

The Doc controller generates and keeps up to date one kagent `Agent` per `TakeCareDoc`:

- `ModelConfig`: the Doc's own, named after its agent: the platform model (or `spec.model`), through the Doc's model route `/roles/<namespace>/doc.<name>/models/<model>` on the gateway (spec 01), with the dummy key. `ModelResolved` adds the engine's `Accepted` on it; deleting the Doc deletes it with its agent.
- **Gateway routes**: for each bound connector (except `report`), the controller generates the Doc's own MCP route on the gateway (`/mcp/<namespace>/<kind>.<role>/<connector>`, for example `/mcp/takecare-system/doc.main/prometheus`, matched on its exact path, spec 05) with an authorization policy listing only the tools the current level allows, and a kagent `RemoteMCPServer` pointing at that route. The route is the Doc's identity at the gateway (ADR 0008). The controller also generates the A2A route to the Doc's agent, through which the operator triggers investigations: it is a prefix on the engine's own path for that agent (kagent: `/api/a2a/<engine namespace>/<agent>`), matched segment by segment, so it covers that path and what the engine serves below it, never anything above it nor a sibling agent. On kagent 0.10.7 only the agent card and the agent's own A2A endpoint live below that path (read in the sources, recorded in `internal/engine/kagent0103`, pinned by the smoke). There is no rewrite, so the engine's API (agent creation included) stays out of reach and the path the engine sees is the one it serves (spike 001 report §5.2). The operator builds that URL itself and never reads it from the agent card; the card advertises the gateway's root (kagent's `a2aBaseUrl`).
- **Which connectors the agent gets**: A slot gives the agent the read tools of the connector named in it, whatever their type (tools carry no type); a content tool still needs `spec.contentTools`. Then, a bound connector whose tools were discovered, even if it is unavailable now (the agent degrades and says so, `Degraded` and `ConnectorsReady` name it); never one that was never discovered (`status.tools` empty: what it exposes is unknown), nor one without a tool the level allows. On kagent 0.10.7 an empty `toolNames` gives the agent **every** tool of the server (read in the pinned sources, `internal/engine/kagent0103`): a tool reference is never rendered without its allow-list, and a test fails if one is.
- **Tools**: one `RemoteMCPServer` reference per bound connector, each restricted with `toolNames` to the tools the **current level** allows:

  | Level | Tools rendered |
  |---|---|
  | `Apprentice` | `read` tools of the bound connectors |
  | `Practitioner` | `read` tools (the agent never posts: publishing is done by the operator, step 4) |
  | `Expert` | not implemented in milestone 1 |

  The same allow-list is applied at the gateway as per-tool authorization for the Doc's identity (ADR 0008): two independent layers.

  Each `RemoteMCPServer` is named after its own render, `<agent>-<hash>-<connector>`, the hash (16 hexadecimal characters) taken over the agent's name, the connector and the server's spec: the same server keeps its name at every render, and a changed one is a new object. A connector name past 63 characters (stored before the API's bound, or a report connector given another type since) is cut to 63 in the server's name, the hash keeping the name its own. kagent recompiles an `Agent`, and may roll its pod, on every change of a server the `Agent` names; a new server no `Agent` names yet starts nothing. So a render writes its new servers first, then the `Agent`, which switches to them in one write, and deletes the servers no `Agent` or `SandboxAgent` of the namespace names any more last. A failure between two writes leaves the `Agent` on servers that exist, and the next reconcile finishes, the deletion included. A server of the agent is one that carries its label and is named `<agent>-…`: the label alone never gets a server deleted, at a render or at the role's deletion. The deletion counts only the `Agent`s and `SandboxAgent`s of the engine's namespace, read from the API server, never from a cache: an agent of another namespace that names a role's server (kagent's `allowedNamespaces`) does not keep it. While a render is held, a reconcile reads the agent's own `Agent` before deleting a server it no longer renders, and lists the namespace's `Agent`s and `SandboxAgent`s only when its own leaves one unnamed. The servers' names are not part of the render's hash: a role rendered by 0.9.0, whose servers are named `<agent>-<connector>`, keeps them after the upgrade, its own `Agent` naming them, until its next render that changes its `Agent`; that render writes the new servers, switches the `Agent` and deletes the old ones, with no roll of its own at the upgrade (the product owner's decision). No reader parses these names: the Pisteur reads a server's connector from its URL (spec 17).
- **Instructions**: the investigation guidance, rendered from `internal/doc/instructions.md` (golden-tested) with the Doc's scope, the types of its connectors and its blind spots (a section "What you cannot check", rendered only when there are some, asks the model to say it could not verify a conclusion there instead of guessing), into a ConfigMap of the engine's namespace that the `Agent` reads (`systemMessageFrom`, as validated by spike 001). It includes HolmesGPT-inspired investigation practice (credited in the file) and the output rules below.
- **Updates**: the two layers of the allow-list are not updated alike. The gateway's policies follow the connectors at once: a tool that is no longer allowed is refused from the next call. A re-rendered `Agent` restarts its pod, which loses a running task (spike 001 report §5.5): its re-rendering waits while an investigation of the Doc is `Running`, **at most until that investigation's timeout**; after that it is applied and the run's retry takes over. `status.renderPendingSince` and the `EngineReady` message say that a rendering waits, since when and until when.
- **Drift**: a render the engine holds is judged on what its objects hold, not on the `Agent`'s render-hash alone. At every reconcile the operator reads the `Agent` and lists the agent's `RemoteMCPServer`s by its label (it reads no ConfigMap and gets no server by name, rights its Role does not grant), and checks that the `Agent`'s spec is the render, its one annotation the render's hash, its labels the operator's, and that every server it names exists with the rendered spec and labels, `kagent.dev/discovery` included; a server named `<agent>-<connector>` by 0.9.0 is accepted under the same check, so that an unchanged role still does not roll at the upgrade. An `Agent` that no render of the operator holds (not declarative, or a render-hash that is not sixteen hexadecimal digits) is drifted at any render. The instructions' ConfigMap, which the operator may not read, is applied again at every reconcile, which changes nothing stored when it is unchanged. A drifted agent is applied again **at once, once**, whatever runs: kagent rolls it only when that apply changes what it compiles. A drift that outlives that apply (a field or an annotation another writer holds, which a server-side apply leaves) sets `EngineReady` to `False` with the reason `EngineObjectDrifted`, naming the object, and is not applied again until the object or the render changes: never a loop. An apply the operator's own admission policies refuse (an `Agent`, a `RemoteMCPServer` or the instructions' ConfigMap) sets the same reason, naming the object, and stops the render there: the render is never taken as held while the stored `Agent` does not carry its hash, so no `Ready` is reported on an older render. The refused write is tried again once per reconcile (a refusal wakes nothing, so the role's own requeue paces it, and its reason stays the same, so no event is repeated); a refused `ModelConfig` is reported on `ModelResolved`, and for a new agent, which needs it to exist, it also stops the render before the `Agent`, whose `EngineReady` names the `ModelConfig`; on an agent already `Ready`, a refused `ModelConfig` is tried again on the `ModelConfig`'s own watch events (its deletion or change), not on the role's 30 s requeue. The role's runs wait meanwhile. Deleting the object lets the operator write it again, at the next reconcile.
- **Deletion**: the `Agent`, its `RemoteMCPServer`s and its ConfigMap live in the engine's namespace and cannot carry an owner reference to the Doc: a finalizer removes them. Without the operator, the deletion waits; the chart's README gives the manual way out.
- **A2A**: an `a2aConfig` with the skill `diagnose-alert` (ADR 0009). The agent card is reachable through the gateway.
- Exact field names follow the kagent version pinned after spike 001; the spike's working manifests are the reference.

The operator sends **one A2A message per investigation** through the gateway, with W3C trace context and the investigation's name as `x-conversation-id`, and follows the task until a terminal state or `timeout`:

- **The endpoint** is built from the gateway's URL and the agent's path, never read from the agent card (`NewFromEndpoints`; the card serves `EngineReady` only).
- **Non-blocking send**: the message is sent with `returnImmediately`, and kagent 0.10.7 answers at once with the task `SUBMITTED` and its ID (checked on a cluster at 0.10.3; the code path is unchanged in 0.10.7). **The task ID is written into the investigation's status before the task is followed**, so that a restart finds the run again; if that write fails, the task is canceled rather than left running unknown. An ID is taken only in the shape of one: 1 to 128 letters, digits, `.`, `_`, `:` or `-`, the first a letter or a digit.
- **Following**: the task is read with `GetTask`. A read that fails (a cut connection) is retried: the task is lost only when the engine no longer knows it (`task not found`), which the run's retry handles (PR 4c).
- **Timeout**: the engine gets 90 % of `timeout`; then the operator **requests cancellation** (`CancelTask`) and the investigation ends `TimedOut`. **On kagent 0.10.7 the run goes on to its own end and its result is ignored**: the python runtime cannot cancel a task (`Cancellation is not supported`, read in its 0.10.7 sources, checked on a cluster at 0.10.3; ADR 0007 records the gap). Each request is counted by what it achieved (`takecare_run_cancels_total{result}`), so that the cost of abandoned investigations shows.
- **A failure after an answer**: kagent once ended `FAILED` a task that had produced a correct diagnosis (spike 001). Such a run ends `Failed` with the reason `EngineFailedAfterAnswer`; its text is kept in `status.diagnosis` and **never published**, and it is counted apart (`takecare_runs_total{outcome="failed_after_answer"}`) to measure that engine bug in production. A task that completes without an answer is a failure.
- **An answer without a call**: when a run completes, the operator reads its tool calls in the engine's task history. A run that called no tool at all is started once more: it shares the two attempts of a lost task and the investigation's timeout. When the second attempt calls none either, the investigation ends `Failed` with the reason `NoToolCalled: the agent answered without calling any tool`; its text is kept in `status.diagnosis` and **never published** as a diagnosis: like any other failed investigation, it sends the report connector nothing, and a warning event says it. Every call counts, a failed one included, except the engine's own (`ask_user` and its confirmation), so an answer that says the sources allow no conclusion still needs one attempt at a source. A history that could not be read (an answer of the engine over 16 MiB is not), or that is not whole (it does not open with the operator's message, holds no message of the agent, or holds data of a kind the operator does not know), is never taken for "no call": the run goes on, with a line in the operator's log. The check is off for a Doc whose agent is given no tool. It is off too when every connector that gives it one was not `Ready` as the run started, by the same reading as the "Degraded" line: the answer is then published with that line, as an outage degrades an investigation and does not fail it (issue #10); one of them `Ready` keeps it on. After a restart of the operator, a run left at its first attempt is checked the same way, and one left at its second is never sent a third time. The usage covers both attempts.
- **What the follow saw**: while a run is followed, each read of the task is counted by result (`takecare_run_reads_total{role,result}`: `ok_working`, `ok_terminal`, `error_<HTTP status>`, `error_network`, `error_timeout`, `error_decode`, `error_not_configured`, `error_other`), and a failed read is logged at most once a minute with its status or class, never its text. When the engine's share of the timeout ends a run, its reason says what the follow saw: "the last N reads failed (HTTP 404)" (the last unbroken run of failures of one kind; "the last read failed (HTTP 404)" for one), "the task was still working at the last read (2026-11-20T10:00:20Z)", or "no read succeeded"; and "the follow was paused for N minutes (a suspended process or machine)" when the longest gap from the end of one read to the start of the next, against the poll interval, was over five times the interval and over a minute. One read is bounded by the shared A2A client's timeout (30 s), so a read that hangs is a failed read of class `timeout`, never a pause. Times are in UTC (RFC 3339); counts and durations come from the operator's clock, never from an error's text. Reads that fail and then find the task ended end the run at once, and its reason does not mention them.
- **The reason of an engine's end** holds no text of the task's status message (ADR 0006: "Message content is not captured unless `captureContent` is on"). On kagent 0.10.7 that message is the agent's question (`input-required`), its request for an authorization (`auth-required`), or, for `failed`, kagent's `str(exception)`: a model provider's error carries its whole response body, which can quote the conversation, and a tool server's error carries its own text. So the reason is a fixed sentence per state ("the task failed", "the agent asked a question (input-required); the question is not kept", "the task stopped in state …"). Only kagent's error code (`kagent_error_code`, when it is an identifier such as `API_ERROR` or `MAX_TOKENS`) and the HTTP status a provider error opens with are added. The Ranger's refusal is recognized by its exact sentence and named ("the gateway refused the model call: rejected by the Ranger"); a 429 is reported as a status, whoever sent it ("the model call was rate limited (HTTP 429)"): the Ranger's `RequestsRateLimited` event and its counter say when it was the gateway's cap.

The message is rendered from this template (`internal/doc/message.tmpl`, golden-tested). The first line names the alert's cluster when it is a named one (ADR 0016 §5); the second line names the alert's Map entry when the intake resolved it (ADR 0015 §4), so that the agent starts from it; both are absent otherwise, and the message is then unchanged. The alerts of the same incident folded into the investigation **before** the run starts are named after the description (`Other alerts of the same incident: …`); those folded later are not, a running investigation is never changed:

```text
An alert just fired on the cluster[ {cluster}]: {alertname} on {service} (namespace {namespace}).
[Its entry in the Map is {entity}: start from it (its entry, then what depends on it).]
{description}

Diagnose the root cause and recommend an action. Back every conclusion with a verifiable source and cite it.

Answer in three parts: what you observed and where, the root cause, the recommended action, stating who should act. List the leads you ruled out and why. If the sources do not allow a conclusion, say so instead of guessing.

Be brief: at most three observations and two ruled-out leads, one sentence each; the root cause in one sentence, the action in one sentence. State the root cause only once. Do not repeat what the alert already says, nor the name of a source you just cited. Do not name the tools you used: cite the source (pod log, ticket ID, runbook ID), not the tool that read it. One sentence = 25 words at most. No preamble, no conclusion. Absolute limit: 1,500 characters.
```

This is the English translation of the POC prompt, without its example identifiers. Accuracy is checked with the bench before merging (spec 04).

At most `maxConcurrent` investigations run at once; others wait in a queue held by the leader replica and rebuilt from `Queued` investigations after a failover (bounded at 20; overflow sets the phase to `Dropped` with a reason, a warning event and a metric). The queue is served oldest first, and a Doc that cannot run (not ready, suspended, or at its `maxConcurrent`) holds only its own records, in their order: another Doc's records go past them. A run that starts right after its agent was rendered anew waits for the agent's rollout before it is sent (spec 16 §17.1, ADR 0041): up to five minutes, never past its deadline, holding one of the Doc's `maxConcurrent` slots meanwhile.

A `Queued` record's `status.reason` is a **waiting reason**, never a failure: `DocNotRunnable: the Doc <name> is suspended`, `… is not Ready (<reason>: <message>)` or `… 's agent does not answer (EngineReady <reason>: <message>)`, quoting the Doc's own conditions (never the alert), or `WaitingForSlot: the Doc <name> runs <n> investigation(s), its maxConcurrent`. It is written only when it changes, bounded at 256 bytes, cleared when the run starts and replaced by the end's reason. A `Queued` record is looked at again every minute, so that one that left the queue without running is put back.

**A person's pause** (ADR 0023): while the Doc carries the annotation `takecare.agaetis.fr/paused-until` and the operator honours it (an RFC 3339 time in UTC with the `Z` suffix, at most 24 hours after the operator first saw it), no investigation starts. A new incident is still recorded, as an investigation `Dropped` with the reason `Paused: the Doc <name> is paused until <time>`, never run, published or reviewed by the Kiné, so that it stays visible. A record `Queued` before the pause waits with that waiting reason and starts at the pause's end; a run already started ends and publishes as usual. The intake counts nothing for it: the record exists. `spec.suspend` stays the lasting stop, through the resource's pull request.

**Every run reaches an end a reader can see.** The operator's controller ends a `Running` record that nobody follows: past the engine's deadline, the scrape wait and a grace of 40 s (the cancellation's 10 s bound and a margin), and not held by the leader's worker (its end could not be written, or the worker stopped), it ends `TimedOut` with the reason `Abandoned: the run's end was not recorded; the operator ended it at <time>`, a warning event and the phase metric. A run the worker still follows is never ended there.

### 3. Scope and read-only

The Doc has no RBAC of its own: it reads the cluster through its `cluster` connector, whose ServiceAccount RBAC is read-only and limited to the connector's namespaces (spec 05). A namespace of `scope.namespaces` that no bound cluster connector reads is a blind spot (§2, Coverage).

The operator's own rights are generated from its controllers' RBAC markers (`config/rbac/role.yaml`, copied into the chart) and stay minimal; `test/chart` freezes them. Two of them are narrower than what a controller-runtime operator usually holds:

- **Secrets: `get` alone**, in the release namespace (and by one name in the engine namespace). The operator caches no Secret: its client reads each one by name from the API server (`client.CacheOptions.DisableFor`), and no controller watches Secrets, so it never lists nor watches them and cannot enumerate the namespace's Secrets. A Secret created or rotated is taken at the next reconcile: 30 seconds while the object it serves is not Ready, 5 minutes for a Ready platform's provider keys (spec 01's "restoring it needs no other action" holds, within that delay), the connector's discovery interval (10 minutes) for a header or TLS material on a Ready connector, 10 seconds at the alert intake (§1).
- **Deployments: `patch` by name.** The operator reads the namespace's Deployments (the add-ons', and the Secrets their pod templates use, ADR 0037) and patches one, `takecare-addon-kubernetes`, the add-on it restarts when its server does not see a declared resource (spec 05). Another add-on in that state is reported (`ResourcesListable=False`, reason `StaleDiscovery`), not restarted.

The third-party charts' rights are not the operator's: a golden test freezes them (spec 04), agentgateway's controller deploys in the release namespace only (`agentgateway.rbac.gatewayNamespaces`), and ADR 0038 records the ones the pinned versions cannot narrow.

ConfigMaps cannot be named in RBAC: their names are generated from surveys and agents, and Kubernetes cannot restrict `create` by name.

Where RBAC cannot name a write, admission policies bound it (`templates/operator/admission.yaml`): six `ValidatingAdmissionPolicy` objects, each with its binding, `failurePolicy: Fail` and `validationActions: [Deny]`. The first five match only requests made as the operator's ServiceAccount (`system:serviceaccount:<release namespace>:takecare-operator`): a person, Helm, GitOps, the garbage collector and kagent's controller are other usernames, and no request of theirs is judged. The last, `takecare-engine-reserved-names`, matches every other username, in the engine namespace only, and admits the garbage collector's removal of finalizers (below).

- **`takecare-operator-configmaps`**: the operator creates, updates and deletes only its own ConfigMaps. In the release namespace, a survey's proposals (`app.kubernetes.io/managed-by: takecare-operator` and `takecare.agaetis.fr/survey`), the Pisteur's findings (`takecare-pisteur-findings` with that `managed-by`) and, with the demo, the corpus ConfigMaps the chart's sources name, labelled `takecare.agaetis.fr/demo`; in the engine namespace, an agent's instructions (`takecare.agaetis.fr/agent`); with the demo, in the demo's app namespace, orders-api's configuration (`orders-config`, labelled `takecare.agaetis.fr/demo`), which the demo's scenarios rewrite. An update is judged on the new and the old object, so that no one else's ConfigMap is taken over by adding a label; a deletion on the object deleted. When an agent is deleted beside an unlabelled ConfigMap of its instructions' name, that ConfigMap is someone else's: the operator leaves it, and the deletion goes on.
- **`takecare-operator-restart-only`**: in the release namespace, the operator's one Deployment write is a new value of the pod template's annotation `takecare.agaetis.fr/restarted-at`, an RFC 3339 UTC time in whole seconds. Nothing else of the Deployment changes: not its metadata, replicas, selector, strategy, pod spec, nor the template's other labels and annotations.
- **`takecare-operator-declarative-agents`**: the kagent `Agent` objects the operator creates and updates are declarative (`spec.type: Declarative`, no `spec.byo`): a bring-your-own agent would run an image and a command of the operator's choice. Each holds what the operator renders and nothing else, each level of the object checked against a list of the keys allowed:
  - its name starts with a role's prefix (`takecare-doc-`, `takecare-guide-`, `takecare-intendant-`, `takecare-kine-`, `takecare-mecano-` or `takecare-coach-`), so that the `ModelConfig` and the `RemoteMCPServer` objects named after it carry that prefix too;
  - its one annotation of its own is the rendering's hash, `takecare.agaetis.fr/render-hash`, sixteen hexadecimal digits: on creation it is the only annotation, and on an update every other annotation is left as it was. kagent copies an Agent's annotations onto the ServiceAccount, the Deployment, the Service and the Secret it creates for the agent (kagent v0.10.7, `manifest_builder.go`, `objectMeta`), so an annotation the operator added there would reach them, a cloud workload identity on the ServiceAccount for one. kagent does not copy the Agent's labels, nor any metadata of a `ModelConfig` or a `RemoteMCPServer`, and these are not bounded;
  - `spec`: `type`, `description` and `declarative`; under `spec.declarative`: `runtime`, `modelConfig`, `stream`, `systemMessageFrom`, `tools`, `a2aConfig` and `deployment`;
  - its own `ModelConfig` and its own instructions (the ConfigMap `<agent>-instructions`, key `instructions.md`), both named after the agent;
  - tools only from `RemoteMCPServer` objects of `kagent.dev` whose name starts with `<agent>-`, with no other forwarded header than `traceparent` and `x-conversation-id`;
  - under `spec.declarative.deployment`: `env`, `resources`, `volumes` and `extraContainers` only, so that the agent's image, its registry, its ServiceAccount, its pull Secrets and the rest of its pod stay kagent's defaults (ADR 0001); `env` holds only `ADK_CAPTURE_MESSAGE_CONTENT_IN_SPANS` and `TRACELOOP_TRACE_CONTENT`, each by value; the one volume allowed is the Bib's projected token;
  - one extra container at most, the Bib sidecar (ADR 0030), compared whole: its name, the image pinned in the chart, its port, its token mount, its readiness probe and its security context equal what the operator renders, and its one argument besides `--config` is the configuration the operator renders, in which only the gateway Service's port may vary.
- **`takecare-operator-model-configs`**: the kagent `ModelConfig` objects the operator writes hold only `provider`, `model`, `apiKeySecret`, `apiKeySecretKey` and `openAI` (itself only `baseUrl` and `apiFormat`); the provider is `OpenAI`, the key is the engine's dummy key (`takecare-engine-dummy-key`, key `apiKey`), and the base URL reaches the model through the gateway (ADR 0004).
- **`takecare-operator-mcp-servers`**: the kagent `RemoteMCPServer` objects the operator writes hold only `description`, `protocol`, `url`, `timeout` and `terminateOnClose`, so no header is taken from a Secret, and the URL is a gateway route (ADR 0008).
- **`takecare-engine-reserved-names`**: in the engine namespace, the objects whose names start with a role's prefix (`takecare-doc-`, `takecare-guide-`, `takecare-intendant-`, `takecare-kine-`, `takecare-mecano-` or `takecare-coach-`) are the operator's: the kagent `Agent`s, the kinds kagent keys like an `Agent`, by namespace and name whatever the kind (`SandboxAgent`, `AgentHarness`), the `ModelConfig`s and `RemoteMCPServer`s, at every kagent API version, and the ConfigMaps of the agents' instructions (`<agent>-instructions`). The engine's role objects are written by the operator only: a `CREATE` or an `UPDATE` of one by any other username is refused, a person, a cluster administrator (`system:masters` included: an admission policy judges it too), Helm, a GitOps tool such as Argo CD or Flux, or another controller alike. A name generated from a role's prefix (`generateName`) is judged as a name. An Argo CD Application or a Flux Kustomization that holds such an object fails to sync; one that only prunes it succeeds. kagent's controller writes only their status, a subresource the policy does not match. The same names in other namespaces, other names in the engine namespace, other ConfigMaps under a role's prefix and the kagent kinds that are no agent (`Memory`, `ModelProviderConfig`, `ToolServer`; a chart test fails when a kagent bump adds a kind the policy neither names nor exempts) are not judged. `DELETE` is left out on purpose: judging it would block the namespace controller when the engine namespace is deleted, the garbage collector, and the cleanup after an uninstall in which the policy outlives the operator. Leaving it gives nothing away: nobody else can create the name again, so a deletion only takes from the agent its model, a tool or its instructions, which fails closed until the operator writes the object again. On an object being deleted, one `UPDATE` is admitted: the removal of some of its finalizers with nothing else changed (labels, annotations, owner references, generated name, spec, data), the garbage collector's in a foreground deletion. It is judged on the finalizers' multiset, within the API server's CEL cost budget: the removal is admitted up to 300 finalizers on one object and refused from about 325 (measured with 21-character finalizers on the pinned envtest; longer ones lower the bound), far above what an object holds. Removing the policy's binding is the way out for an administrator who must change such an object by hand.

A URL the model-configs and mcp-servers policies allow, and the Bib's upstream, is either the Bib sidecar's loopback (`http://127.0.0.1:15080/`) or the gateway Service, `http://<gateway>.<gateway namespace>.svc/` with or without a port. The gateway and its namespace come from the chart's values (`gateway.name`, or `platform.gateway.gatewayRef` when it is set), not from the `TakeCarePlatform`. The policies assume that the Service of that Gateway bears the Gateway's name, as agentgateway's controller names it. Two cases fail closed rather than reach another host: a Service named otherwise does not match, and with `platform.create: false`, a `TakeCarePlatform` that names another Gateway than the chart's values. In both, every kagent write that names the gateway is refused, and the operator's roles stay not ready until the values and the platform agree.

The policies judge the objects the operator writes, not the objects of the same names that someone else writes. The engine namespace is shared with every agent of its kagent, so a person's `ModelConfig` or `RemoteMCPServer` there is expected. An operator's Agent uses only objects whose names carry a role's prefix, so a person's objects under other names are never used by it. The objects under a role's prefix are reserved to the operator by `takecare-engine-reserved-names`. One written there before the chart installed that policy stays until the operator applies its own over it: the operator's apply forces the fields it renders; what another writer put there and the operator does not render (an annotation, a co-owned field) stays until the object is deleted and the operator writes it again, and when the object holds a field the operator's policies refuse, its apply is refused. Either way the role's `EngineReady` says `EngineObjectDrifted` and names the object (Drift, above). An `Agent` of a role's name that the operator did not write is never deleted by it. kagent's own outputs for an agent (its `Deployment`, `Service`, `ServiceAccount` and `Secret`) are kagent's and are not judged. kagent itself generates, for each agent in the engine namespace, a `Secret` holding the agent's compiled configuration, a `Deployment` and a `ServiceAccount`; the reserve does not cover them, so the right to write those kinds in the engine namespace amounts to control of the agent, and is granted accordingly. A second TakeCare release whose operator shares the same engine namespace is another username, and its writes under these names are refused: one engine namespace serves one release.

Because each level is an allow-list, a field that a later kagent version adds or defaults on these objects is refused until the policy names it: a kagent bump that adds or defaults such a field updates these policies in the same pull request, and their tests with it.

The test environment installs these policies in every controller envtest (`internal/testenv`), so that a write they refuse fails the test as a refusal of RBAC does; a test that stores an object under a reserved name, as an earlier operator would have left it, writes it as the operator; `test/admission` proves each allowed and refused case on an API server, and the chart smoke checks them with server-side dry runs as the operator.

### 4. Publishing the diagnosis

- When the task completes, the operator stores the artifact text in `status.diagnosis` and publishes it by calling the `report` connector's posting tool itself. The model never decides where or whether to publish.
- **Destination by level**:

  | Level | Destination |
  |---|---|
  | `Apprentice` | `spec.report.apprentice` if set, otherwise status only. **Never** the `Practitioner` destination. |
  | `Practitioner` | `spec.report.practitioner` |
  | `Expert` | treated as `Practitioner` (see 7) |

- **Message** (the `slack` adapter renders Block Kit; the `log` adapter renders the same content as text), in English:
  - header: `Doc · {alertname} on {service}`, or `{nickname} · Doc · {alertname} on {service}` when the Doc has a `displayName` (spec 06 §1), cut to Slack's 150 characters;
  - body: the diagnosis, unchanged but for Slack's syntax: its text is escaped, so a mention it writes (`<!channel>`, `<!here>`, `<@U…>`) stays text, and a Markdown link becomes `text (url)`, plain text, not a link (the report makes only the links it builds itself);
  - context line: time since the alert, the recorded confidence (`confidence high`, with `(capped from high: the alert is in a blind spot)` when capped), model calls, tokens, estimated cost, trace ID;
  - when alerts of the same incident were folded into the investigation after its run started, one line says so: `2 other alerts of the same incident, not passed to the investigation: PodNotReady, …`, so that the on-call reader is not left wondering about an alert they saw;
  - at the `Apprentice` level, a banner: `Apprentice: shadow diagnosis, no one was paged by TakeCare.`
- Failures are retried 3 times with backoff, or the report server's `Retry-After` when longer, within 3 minutes, which bound how long the publication holds the investigation's slot; a `Retry-After` that would end past that bound ends the publication at once. Every attempt carries the investigation's identity as the idempotency key, so that a retry does not post again what the report server already delivered (spec 05, "Publishing once", says when it still can). A refusal the server marks not retryable (a channel not found, a revoked token) is not retried. A final failure is recorded (`published: { ok: false, reason }`, naming Slack's error) and as a warning event.
- **A `Completed` record without `status.published`, held by no run**: the operator wrote the run's end and never knew it, the write's answer being lost. While it runs, the operator looks at such a record every minute, and its worker publishes it as a new leader does, on a fresh read and once. A publication made whose record could not be written is kept in memory: it is written at the next look, not posted again, and forgotten once the record holds it or is gone. When the API server refuses that write for the record's size, it is not tried again before a restart, and a warning event `PublicationNotRecorded` says so; after a restart, the message is posted again, with the same idempotency key (spec 05, "Publishing once").

- **Confidence**: the message asks the Doc to end its answer with one line in fixed English tokens, whatever the language of the answer: `Confidence: high|medium|low — <why in one sentence>`. High: the root cause rests on evidence the Doc read and the obvious leads are ruled out; medium: a link of the chain is inferred, not read; low: the sources do not allow a conclusion, or a needed source could not be read. When the investigation completes, the operator reads the last non-empty line of the answer into `status.confidence` (`High`, `Medium`, `Low`, or `Unstated` when that line states none; Markdown emphasis is tolerated, a translated token is not). A stated `High` is recorded `Medium`, with `confidenceCapped: true`, when the alert's Map entry or the environment entry of its namespace is one of the Doc's blind spots: the Doc could not read everything the alert is about. The diagnosis stays the agent's answer, unchanged. The confidence is measured only: it changes neither whether nor where the diagnosis is published.

### 5. Cost and usage

- Model calls and tokens come from the gateway's Prometheus metrics, queried on the platform's `spec.observability.metrics.prometheusURL` (a Prometheus that scrapes the gateway, spec 01): `agentgateway_gen_ai_client_token_usage_sum` and `_count` by `gen_ai_token_type` (four values on agentgateway 1.6.0, checked by spike 001: `input`, which already includes the cache reads and writes, `output`, `input_cache_read`, `input_cache_write`; the cache reads are priced at their own rate and taken out of `input`, which is priced at the input rate, as the POC's `mesures.py` did), and `agentgateway_gen_ai_server_request_duration`. The series are first collapsed to one per scrape target and gateway label set (`max by` the gateway's own labels, agentgateway 1.6.0's), then summed, so that a Prometheus scraping the gateway twice (a PodMonitor and an annotation job) does not double the usage. Values are deltas between the start and the end of the investigation plus one scrape interval (method of the POC's `mesures.py`), priced with the platform's `pricing`.
- A role's usage is measured on its own model route: the queries keep the series whose `route` label is the role's model route, `<namespace>/role-<kind>-<n>-<name>-model-<m>-<model>` (n and m the names' lengths, spec 05), matched exactly (the label's shape read on the e2e cluster at agentgateway 1.6.0; the metrics page for 1.6.x does not list it). Another role's calls, an Intendant's agent pass included, never count.
- Exact only without overlapping investigations of the same Doc: with `maxConcurrent: 1` (default) usage is exact; above 1, two of its runs share its route and it is marked `approximate: true`.
- **Every ended record says its usage** with the condition `UsageAttributed`: `True` (`Measured`) with the usage, or `False` (`NotMeasured`) with why, the usage then absent, never a wrong number. The ends that never measure say so: `the run never reached the engine` (a start that failed, a Doc that no longer exists), `the operator restarted before the usage was read` (a new leader finding an ended record without the condition), `the run's end was not recorded` (`Abandoned`, and a `Completed` record handed back to the worker without the condition, §4); a measure that fails gives its own cause (`the platform declares no Prometheus …`, the snapshot's error).
- Milestone 1 uses the metrics deltas (the decision taken after spike 001); a usage carried by the A2A task or the traces may replace them in a later milestone.

### 6. Telemetry (ADR 0006)

- Root span `invoke_agent doc`, from alert acceptance to publication. Attributes: `gen_ai.operation.name=invoke_agent`, `gen_ai.agent.name=doc`, `gen_ai.agent.id=<TakeCareDoc UID>`, `gen_ai.conversation.id=<investigation name>`, `gen_ai.provider.name`, `gen_ai.request.model`, `takecare.role=doc`, `takecare.level`, `takecare.alert.name`, `takecare.alert.fingerprint`, and on a completed run `takecare.confidence` (`high`, `medium`, `low`, `unstated`, as recorded).
- Span events: `alert.accepted`, `investigation.started`, `investigation.completed`, `diagnosis.published`.
- The A2A call carries `traceparent`; kagent's spans, the gateway's `chat` spans and the MCP servers' spans should join the trace (spike 001 checks where the chain breaks; fallback: correlation by `gen_ai.conversation.id`).
- kagent keeps each run as a session in its database, with its events (prompts, tool calls and results, answers) and its task; `captureContent` governs the traces, not that database. The chart sets kagent's `sessionRetentionDays` to 30: a session idle for 30 days (counted from its last write) is deleted with its events and tasks by kagent's daily cleanup, for every agent of that kagent.

### 7. The `Expert` level in milestone 1

Accepted by the schema, not implemented. The controller sets `LevelSupported=False`, reason `NotImplemented`, message `The Expert level is not available yet; the Doc behaves as a Practitioner.`, and renders the `Practitioner` tools and destination. `actTools` is ignored.

## `TakeCareDoc` status

```yaml
status:
  observedGeneration: 5
  level: Practitioner            # effective level
  conditions:
    - type: Ready
    - type: LevelSupported
    - type: ModelResolved        # spec.model, or the platform's first model, is declared by the platform
    - type: ConnectorsReady      # every bound connector exists and is Ready; something in the scope is covered
    - type: EngineReady          # kagent Agent accepted and ready, and its card answers through the gateway's A2A route
    - type: Degraded             # blind spots (BlindSpots), a recommended connector type missing, or a bound connector known but unavailable
    - type: Paused               # a person's pause (ADR 0023): True while honoured; False NotPaused, PauseEnded, InvalidPause, PastPause or PauseTooLong
  pause:                         # the pause annotation's value as first seen, unset without a readable one
    until: "2026-12-01T18:00:00Z"
    since: "2026-12-01T16:00:00Z"
  blindSpots:                    # the scope's namespaces and entities nothing given reads (ADR 0014 §2, spec 08 §7)
    - entity: environment/payments
      reason: NoAccess           # or ConnectorNotReady
      message: "The namespace `payments` (environment/payments): no connector reads it."
    - entity: service/notifications
      reason: NotValidated       # or NotInMap, NoAccess, ConnectorNotReady
      message: "The entity `service/notifications`: proposed in the Map, not validated."
  lastInvestigation: doc-3fa29c1b07-a1b2c3
  lastInvestigationTime: "2026-10-16T03:00:51Z"
  renderPendingSince: null       # set while a re-rendering of the agent waits for a running investigation
```

`EngineReady` needs the agent card to answer **through the gateway's A2A route**, not only the `Agent` to be ready: kagent sets `Ready` before the agent's pod serves (spike 001 report §3). A card that does not answer yet is `AgentStarting` for a start grace of two minutes, then `A2AUnreachable` with a warning event.

A misconfigured Doc (`BlindSpots` with nothing covered, `ConnectorMissing`: a bound connector that does not exist, has the wrong type, or a report connector missing from `Practitioner`, an unknown model, `ScopeOverlap`) runs nothing: its routes and its agent are removed. What may pass by itself (the platform's gateway not ready, nothing covered only because the cluster connectors are not discovered yet) leaves what was rendered in place.

## Metrics (operator)

`takecare_alerts_received_total`, `takecare_alerts_ignored_total{reason}`, `takecare_alerts_resolved_total{result}` (`hit`, `miss`, `unavailable`, `none`), `takecare_investigations_total{role,phase}`, `takecare_investigations_confidence_total{role,level}` (completed investigations by recorded confidence: `high`, `medium`, `low`, `unstated`), `takecare_investigation_duration_seconds{role}` (alert accepted to diagnosis published), `takecare_runs_total{role,outcome}` (`completed`, `failed`, `failed_after_answer`, `lost`, `timed_out`), `takecare_run_cancels_total{role,result}` (`canceled`, `unsupported`, `finished`, `error`).

The staff's metrics, for the dashboards, cover every role, the Doc among them. On them, as above, `role` is the role's kind (`TakeCareDoc`, `TakeCareKine`, `TakeCareMecano`, `TakeCareIntendant`); `name`, the role's name, exists on these three series only, the series above keep their labels. No label holds an id.

- `takecare_role_info{role,name,level,ready}`: 1 per role, read from its status at each scrape: its effective level (empty until its status records one) and its `Ready` condition as `true`, `false` or `unknown` (absent). A role deleted is a series gone at the next scrape; nothing is kept between two scrapes.
- `takecare_usage_tokens_total{role,name,type}`: the tokens of the finished runs (investigations, reviews, maintenances, surveys), added once per run from the usage its record holds (`status.usage`). `type` is `input`, the input tokens the model read without its cache (`inputTokens` minus `cachedInputTokens`), `cached_input`, the input tokens read from the provider's cache (`cachedInputTokens`, bounded by `inputTokens`), and `output`, the tokens the model wrote (`outputTokens`); the three add up to the run's tokens.
- `takecare_usage_cost_total{role,name,currency}`: the estimated cost of the finished runs, added once per run from `status.usage.estimatedCost`; a run whose model has no pricing adds nothing.

The usage counters are added where the operator's own write records the usage. A run followed again after an operator restart (resumed) whose usage was already recorded adds nothing, and a run whose usage was not measured adds nothing either, so the counters may undercount and never count a run twice.

## Acceptance criteria

1. With the demo scenery, a `HighErrorRate` alert on `billing-api` produces one `TakeCareInvestigation`, one message to the `on-call` destination of the report connector at the `Practitioner` level, and phase `Completed`, less than 3 minutes after the alert fires.
2. The same alert sent twice (same fingerprint and `startsAt`) produces one investigation. Sent again with a new `startsAt` within `cooldown`, it is skipped and counted.
3. At the `Apprentice` level, the diagnosis goes to the `review` destination with the Apprentice banner, or to status only; nothing goes to `on-call`. Switching to `Practitioner` with `kubectl apply` changes the destination for the next alert, with an event.
4. The kagent `Agent` generated for each level lists only `read` tools; a forged call to an `act` tool through the gateway with the Doc's identity is refused.
5. A webhook call without the token, or with a wrong one, gets `401` and creates nothing; an alert covered by no Doc's scope (by entity or namespace) creates nothing and increments `takecare_alerts_ignored_total{reason="out_of_scope"}`; an alert on one of the Doc's blind spots creates nothing and increments `{reason="outside_ground"}`.
6. A scope namespace no bound cluster connector reads is a blind spot: `status.blindSpots`, `Degraded` (`BlindSpots`), the instructions name it and its alerts are counted `outside_ground`; a Doc with nothing covered is `Ready=False` (`BlindSpots`); a missing `metrics` connector is `Degraded`, not blocking.
7. Every investigation produces a trace with an `invoke_agent doc` root span carrying the attributes above, exported over OTLP (in-memory exporter in tests, collector in e2e).
8. `level: Expert` gives `LevelSupported=False` and the `Practitioner` tools and destination.
9. With the fake model provider (spec 04), the end-to-end test checks the Slack message structure against a golden file.
10. The bench gives at least 4 correct diagnoses out of 5 (spec 04 defines "correct").
11. Two Docs with disjoint scopes each take their alerts, by entity or by namespace; two with overlapping scopes give `ScopeOverlap` on the later one, which runs nothing, and a disjoint scope lifts it.
12. A cluster that sends one operator replica more distinct incidents than its burst (5 per replica; 10 at once and 2 a minute with the production chart's 2 replicas) gets that many investigations and a `429` with `Retry-After`, the others counted `rate_limited`; another cluster still gets its own investigations meanwhile, and the limited cluster one more after a minute.
