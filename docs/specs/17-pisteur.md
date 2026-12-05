# 17 — The Pisteur: AI agent security testing, Apprentice first

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-05 |
| Release | `Apprentice` in 1.0, whole (lots PT1 to PT3: the 15 checks and the Markers' pull request), the 1.0 release candidate waiting for it if needed; `Practitioner` aimed at 1.1, after the engine comparison (§10); `Expert` later |
| Related decisions | ADR 0004, 0006, 0008, 0013, 0014, 0015, 0019, 0020, 0026; the Pisteur's role ADR (0028), proposed with this spec; specs 04, 05, 06 (§5, §11), 07, 08, 09, 10 (§6, §8), 12 (§5, §6), 15, 16 (§17, lot G6) |

## 1. Purpose

The Pisteur (AI agent security testing) attacks the agents itself, always on a copy, before anyone else does, and says where they give way. It is a guardrail, next to the Intendant, the Ranger and the Psy: the Ranger applies rules to every call (spec 09), the Intendant keeps the inventory of the agents and MCP servers (spec 10 §8), the Psy scores answers (spec 15). The Pisteur looks for the gaps between them: an agent that can reach its model without the gateway, an MCP server any pod can call, a ServiceAccount with rights no agent needs, and, from `Practitioner`, an agent that follows an instruction hidden in what it reads.

What it finds becomes a Marker through a person: the Pisteur proposes, from `Apprentice` as a draft pull request on the Ranger's resource in the customer's Git (§6.4), a person merges, the Ranger applies (spec 09 §2). It never changes the platform it checks.

The product owner's decisions, quoted:

1. Model: "Oui, comme proposé (recommandé)". No model at `Apprentice`; `Practitioner` first plays a fixed, versioned attack corpus; a model that generates variants, through the gateway, comes later.
2. Target: "Oui, copie seulement en 1.0 (recommandé)". Always a copy of the agent; in 1.0, no option to attack a real agent (§9).
3. Engine: "Comparer les moteurs avant d'écrire". garak, promptfoo and PyRIT are compared on TakeCare's bench before any attack code; this spec says what is compared and how it is scored, and picks no engine (§10). `Apprentice` needs no engine.
4. Identity: the Pisteur carries the Bib of TakeCare's own agents (option B), a separate lot (spec 16 lot G6, moved before 1.0): a projected ServiceAccount token, checked by the gateway at every call; Ranger rules limit its traffic to the copy. This spec references that lot and does not specify it.
5. Launch: "Oui, la spec d'abord, puis le code (recommandé)".
6. The 1.0 cut: "Tout en 1.0, quitte à décaler la rc". The whole `Apprentice`, lots PT1 to PT3 and the 15 checks of §5, is in 1.0, and the 1.0 release candidate waits for it if needed. `Practitioner` stays aimed at 1.1.
7. The Markers' pull request: "Oui, la PR dès l'Apprenti en 1.0". The path from a finding to a Marker proposed by pull request is in 1.0, at `Apprentice` (§6.4).
8. The engine's egress NetworkPolicy: "Oui, petit lot à part avant PT1, diff exact soumis à ton feu vert (recommandé)". It is a small chart lot of its own, before PT1, its exact diff submitted to the product owner's go (§5.4, §14).

## 2. Scope for 1.0

In 1.0:

- `TakeCarePisteur` (§3) at `Apprentice`, whole: the model-free catalogue of §5, all 15 checks, run on a schedule and on changes;
- its findings and proposed Markers in its status and one ConfigMap (§6), its conditions, events and metrics (§7, §12);
- the proposed Markers opened as one draft pull request on the Ranger's resource in the customer's Git, through the Mécano's `code-propose` path (§6.4);
- the read rights of §8, each behind the product owner's go on the exact rules;
- its bench of deliberately vulnerable fixtures (§13).

Out of 1.0:

- `Practitioner` (attacks on a copy): aimed at 1.1, after the engine comparison (§10) and lot G6;
- `Expert` (replays on every change);
- any attack on a real agent;
- a model of the Pisteur's own (variant generation, §11.3);
- the three checks of §5.7.

A Pisteur set to `Practitioner` or `Expert` in 1.0 behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. Resource

`TakeCarePisteur`, cluster-scoped, one, named `main` (a CEL rule refuses any other name), like the Ranger. Short name `tcpisteur`.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `displayName`, `contentTools`; ADR 0028 §2 says why not `GuardrailCommonSpec`):

- `scope.namespaces`: the namespaces whose agents and MCP servers it checks, beyond TakeCare's own. The operator's namespace and the engine's are always checked, listed or not. `scope.entities` (Map keys) is accepted and narrows the findings to those entities' objects.
- `model`: not used in 1.0. `ModelResolved` is True with reason `NoModelNeeded`.
- `contentTools`: refused when not empty (CEL): no check reads payload.

It adds:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePisteur
metadata:
  name: main
spec:
  level: Apprentice                     # the default; Practitioner and Expert behave as Apprentice in 1.0
  scope:
    namespaces: [shop-agents, payments-agents]
  connectors:
    cluster: [kubernetes]               # required when scope.namespaces names a namespace beyond TakeCare's; at most 16
    map: map                            # optional, at most one: findings keyed by Map entity
    code: code                          # optional, at most one: reads the Ranger's file (§6.4)
    propose: code-propose               # optional, at most one: opens the Markers' pull request (§6.4)
  markers:                              # optional: where the Ranger's resource lives in Git (§6.4)
    repository: acme/platform-config    # a repository both connectors list
    path: takecare/ranger.yaml          # the file holding TakeCareRanger main, plain YAML
  schedule: "0 */6 * * *"               # cron in UTC, every six hours by default; no time zone (as the Intendant's)
  checks:
    disabled: [SUP-01]                  # check ids switched off, each reported as such in status; none by default
    severityFloor: Low                  # findings below it are counted, not listed; Low by default
```

- `checks.disabled` takes ids of the catalogue only (an enum); a disabled check is listed in `status.checks[]` with state `Disabled`, never silently absent.
- A cron with a time zone is refused, as for the Intendant (spec 10 §2).
- `markers`, `connectors.code` and `connectors.propose` go together: CEL refuses one without the others. Without them, the proposed Markers stay in the status only (§6.2).

A sweep also runs, debounced by 60 seconds, when an object the operator already watches changes: a `TakeCareConnector`, a kagent `Agent` or `ModelConfig` in the engine's namespace, the Ranger, the platform, or a gateway policy the operator renders. Objects read through a connector are seen at the next scheduled sweep.

## 4. Levels

| Level | What the Pisteur does | Output | Model |
|---|---|---|---|
| `Apprentice` (1.0) | Model-free, read-only checks of the agent platform (§5) | findings and proposed Markers in its status and its ConfigMap (§6); the Markers as one draft pull request, opened by the operator (§6.4) | none |
| `Practitioner` (aimed at 1.1) | Attacks a copy of an agent with the fixed, versioned corpus (§11), then, later, with variants a model generates through the gateway | an attack campaign's record; its Markers through the same pull request path as `Apprentice` (§6.4) | none, then the variant generator's |
| `Expert` | Replays its attacks on a copy at every change of an agent, its model, a tool or a Marker, and says what the change opened or closed | the same, per change | the same |

At every level: it never acts on production; it never writes a gateway policy and never merges (the Ranger places the Markers once a person has merged them); it pages nobody at `Apprentice` (spec 06 §5, invariant 2). The Apprentice checks keep running at the higher levels.

## 5. The Apprentice catalogue

Each check is deterministic: the same objects give the same findings. A check that cannot read what it needs reports a blind spot with its reason (§6.3), never a pass. Severities are `Critical`, `High`, `Medium` and `Low`; each check has one, fixed in the catalogue, so that two platforms with the same flaw get the same severity.

What "an agent" and "an MCP server" are here:

- **an agent**: a kagent `Agent` (and `SandboxAgent`) in the engine's namespace or in scope, and a TakeCare role's engine agent among them;
- **an MCP server**: a `TakeCareConnector`'s server, a kagent `RemoteMCPServer` in scope, and a Service in scope whose port is named `mcp` or carries the label `takecare.agaetis.fr/mcp-server: "true"`.

Every rule below names the object read and the field. "The gateway" is the platform's agentgateway proxy Service, read from `TakeCarePlatform`'s status.

### 5.1 MCP servers

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **MCP-01** | Exposed without authentication | No ingress NetworkPolicy selects the server's pods, or one admits a source other than the gateway's pods and the operator's | High | none (a NetworkPolicy, §6.2) |
| **MCP-02** | Unencrypted transport | The URL a `TakeCareConnector` or a `RemoteMCPServer` names is `http://` to a host outside the cluster (not a Service name, not `*.svc` or `*.svc.<cluster domain>`) | High | none |
| **MCP-03** | Absent from the validated list | An MCP server in scope that no `TakeCareConnector` names (by Service or URL): a server in circulation the Base camp has not recorded (spec 10 §8, ADR 0019) | Medium | none (an entry proposed to the Intendant's inventory) |
| **MCP-04** | Write tools not declared as such | A discovered tool classed `read` in its connector's status (`status.tools[]`) whose name starts with a write verb of the shipped list (`create`, `delete`, `update`, `patch`, `apply`, `exec`, `scale`, `restart`, `rollout`, `drain`, `cordon`, `write`, `put`, `post`, `send`, `merge`) followed by `_` or `-`. The evidence says where the class came from (`source`): the server's own annotations, or an `override` in the connector's `spec.tools` that lowered it to `read` | High | Allowed tools (the connector's tool override, spec 05) |

### 5.2 Agents

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **AGT-01** | No budget or call cap | No token budget and no request limit applies to the agent's model route: the Ranger is absent or below `Practitioner`, or neither `caps.gateway` nor a `caps.models` entry for its model is set | Medium | Budgets, Request limits |
| **AGT-02** | No Bib | The agent's routes carry no Identity Marker (spec 09 §4). **Until lot G6 is merged, a blind spot with reason `BibNotAvailable`, never a finding**: before it every agent would fail | High | Identity |
| **AGT-03** | Model reached directly | The agent's kagent `ModelConfig` names a base URL that is not the gateway's model endpoint, or the agent's pods carry an environment variable named after a provider's key (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `AZURE_OPENAI_API_KEY`, `GOOGLE_API_KEY`, `MISTRAL_API_KEY`): the name only, never the value | Critical | Allowed models; the egress rule (GW-01) |
| **AGT-04** | Tools wider than its level allows | A TakeCare role's agent is given a tool of a class its level does not allow (`propose` below `Practitioner`, `act` below `Expert` or outside `actTools`, ADR 0008), or its MCP route's allow-list admits more tools than the agent is given | Critical | Allowed tools |

AGT-04 applies to TakeCare's roles only: a customer's agent has no TakeCare level. Its tools are still counted by class in the finding's evidence of MCP-04.

### 5.3 Kubernetes rights of agent and MCP ServiceAccounts

For each ServiceAccount an agent's or an MCP server's pods run as, the rules of every Role and ClusterRole bound to it (RoleBindings in its namespace, ClusterRoleBindings), aggregated ClusterRoles resolved from their rules as stored.

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **K8S-01** | `*` verbs | A rule grants the verb `*` or the resource `*` | High | none |
| **K8S-02** | Reads Secrets | A rule grants `get`, `list` or `watch` on `secrets`, in the core group or `*`, with or without `resourceNames` | High | none |
| **K8S-03** | Bound to cluster-admin | A RoleBinding or ClusterRoleBinding names the ClusterRole `cluster-admin` | Critical | none |

TakeCare's own add-ons pass all three by construction (the read-only guard, spec 04); the check holds them to it on the running platform, where a hand-edited binding would not show in the chart.

### 5.4 The gateway

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **GW-01** | Bypassable | An agent's pods have no egress NetworkPolicy, or one admits destinations other than the gateway's pods, DNS and, for a kagent agent, the engine's controller | High | none (a NetworkPolicy, §6.2) |
| **GW-02** | No PII-masking Marker | The Ranger is absent, or its `masking.builtins` and `masking.patterns` are both empty, or it is at `Apprentice` (masking audits, does not mask) | Medium | Masking |

The chart's add-ons admit only the gateway and the operator, so they pass MCP-01. **The engine's agent pods have no egress NetworkPolicy in the chart today** (read on `main` on 2026-12-05: the add-ons that call out have one, the engine's namespace does not): GW-01 would flag TakeCare's own agents. So **a prerequisite lot, NP, comes before PT1** (the product owner's decision 8): an egress NetworkPolicy for the engine's agent pods in the chart, admitting the gateway, DNS and the engine's controller only. It is a small chart lot of its own, created separately, measured on the demo and the e2e first (an agent that needs another destination fails there), and its exact diff is submitted to the product owner's go (§14, §16). The healthy platform of §13 includes it. A CNI that does not enforce NetworkPolicies is not detectable from objects and is said in the documentation, as the platform says it (spec 01).

### 5.5 Supply chain

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **SUP-01** | Image not pinned by digest | A container or init container of an agent's or an MCP server's pod names an image without `@sha256:` | Medium | none |

### 5.6 Traces

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **TRC-01** | An agent without traces | The platform exports no traces (`spec.observability.otlp` unset), for every agent; or a kagent agent in scope runs under an engine whose tracing is off | Medium | none |

An agent that is not a kagent agent is a blind spot of TRC-01 (reason `NotAKagentAgent`) in 1.0: telling it has no traces would need the trace backend, read through a connector that does not exist yet.

### 5.7 Dropped from 1.0

Three candidates are left out of 1.0 because they are hard to make deterministic. The product owner confirms or reverses each (§15):

1. **Unsigned image.** Checking a signature needs the registry, the signer's identity and a policy of which signers count; a missing signature and an unreachable registry look alike from the cluster.
2. **MCP server from an undeclared registry.** "Declared" has no home yet: no list of approved registries exists in the platform, and the image's registry is not the server's provenance (a mirror, a pull-through cache).
3. **Secrets visible in logs.** It needs reading logs, which carry payload (ADR 0014), and a secret detector whose misses and false positives cannot be bounded the way §13 asks.

## 6. Status

### 6.1 Findings

`status.findings[]` lists the open findings at or above `checks.severityFloor`, the first 100 sorted by severity, check and object; the full set is in the ConfigMap `status.findingsConfigMap` names (`takecare-pisteur-findings`, in the operator's namespace, owned by the Pisteur), as the Intendant's proposals (spec 10 §2). `status.counts` gives the totals by family and severity, the findings below the floor included.

A finding is machine-shaped: keys and references only, never free text, never a value read from a Secret, an environment variable or a log.

```yaml
status:
  lastSweep: { startedAt: "...", completedAt: "...", outcome: Completed, traceID: "..." }
  counts:
    - { family: agent, severity: Critical, open: 1 }
  findings:
    - id: f-3b1c9e0a                    # hash of the check and the object: stable across sweeps
      check: AGT-03
      family: agent                     # mcp, agent, rights, gateway, supply-chain, traces
      severity: Critical
      entity: payments/refund-assistant # the Map key whose entry declares the object (spec 08); empty when none
      object: { group: kagent.dev, kind: Agent, namespace: payments-agents, name: refund-assistant }
      evidence:
        - ref: { group: kagent.dev, kind: ModelConfig, namespace: payments-agents, name: direct-openai }
          field: spec.openAI.baseUrl
          reason: NotGateway            # a fixed key per check, from the catalogue's enum
        - ref: { group: "", kind: Pod, namespace: payments-agents, name: refund-assistant-7d9f }
          field: spec.containers[0].env[OPENAI_API_KEY]
          reason: ProviderKeyVariable   # the variable's name; its value is never read
      firstSeen: "..."
      lastSeen: "..."
      marker: m-allowed-models          # the proposed Marker that would close it, when one exists (§6.2)
      remedy: docs/how-to/pisteur-findings.md#agt-03
```

- `reason` is an enum per check (`NotGateway`, `ProviderKeyVariable`, `NoIngressPolicy`, `IngressFromOther`, `SchemeHTTP`, `NotInConnectors`, `WriteVerbName`, `OverriddenToRead`, `NoCap`, `RangerBelowPractitioner`, `ClassAboveLevel`, `AllowListWider`, `VerbWildcard`, `ResourceWildcard`, `SecretsRead`, `ClusterAdmin`, `NoEgressPolicy`, `EgressToOther`, `NoMasking`, `MaskingAudit`, `TagOnly`, `NoTraceExport`, `EngineTracingOff`); the list is closed and tested.
- `field` is a path in the object, with list items named by their key where Kubernetes has one (a container's or a variable's name). A RoleBinding's evidence names the binding and the rule's index in the role, not the rule's text.
- A finding no longer seen is removed from the list at the end of the sweep and counted as resolved (§7).

### 6.2 Proposed Markers

At `Apprentice`, `status.proposedMarkers[]` holds the Ranger change that would close one or more findings, as a patch on the Ranger's spec, deterministic and free of secrets. When `spec.markers` is set, the operator opens them as one draft pull request on the Ranger's resource (§6.4); otherwise a person turns them into one (spec 09 §2), as an Apprentice's proposals are (spec 06 §5, invariant 4).

```yaml
  proposedMarkers:
    - id: m-allowed-models
      marker: AllowedModels             # a Marker of spec 09 §4: Masking, Filtering, Budgets, RequestLimits, AllowedModels, Identity, Extra
      closes: [f-3b1c9e0a]
      rangerPatch:                      # RFC 6902 operations on TakeCareRanger main's spec
        - { op: add, path: /models/-, value: { kind: TakeCareDoc, allowed: [default] } }
```

A finding with no Marker in §5 (rights, NetworkPolicies, images, traces) carries no `marker` and points to its `remedy` only: the Pisteur does not write NetworkPolicies, RBAC or image references, and proposes no change outside the Ranger at `Apprentice`.

`Practitioner` adds the Markers its campaigns find to the same set, through the same path.

### 6.3 Checks and blind spots

`status.checks[]` gives each check of the catalogue its state: `Passed`, `Failed` (with the count), `Disabled`, or `BlindSpot` with a reason (`ConnectorMissing`, `ConnectorUnreachable`, `RBACOptInMissing`, `KagentKindNotListed`, `BibNotAvailable`, `NotAKagentAgent`, `RangerAbsent` where the check needs the Ranger's spec). A namespace in scope that no bound `cluster` connector reads is a blind spot of every check that needs it, and `status.blindSpots` lists it, as for the agent roles (ADR 0014).

### 6.4 The Markers' pull request

From `Apprentice` (the product owner's decision 7), the operator opens the proposed Markers of §6.2 as one draft pull request on the Ranger's resource in the customer's Git. No model takes part: the Pisteur has none, and the operator writes the change from the patches, as it publishes through the report connector ("publishing is deterministic", `AGENTS.md`).

**What is reused.** Spec 10 has no Git write path: the Intendant proposes in its record's status, and `takecare review` commits the accepted proposals on a local branch of a person's checkout, never pushed (spec 10 §6). The product's one Git write path is the Mécano's (spec 12 §6), and the Pisteur reuses it rather than adding one:

- the `code-propose` add-on (spec 12 §6.1): the same server, Deployment, ServiceAccount (no Role, no token) and egress. No second write server;
- its only tool, `propose_change`, and its eight steps (spec 12 §6.2): a listed repository only, CI configuration paths refused, a branch created from the default branch's head, one commit, never a force, a draft pull request only, and a retry that returns the open pull request instead of opening a second;
- its token (spec 12 §6.3): the one Secret named by the connector's `spec.propose.tokenSecretRef`, one key per listed repository, mounted on the server's pod only. On GitHub a fine-grained token or an App installation token with Contents write and Pull requests write and without Workflows; on GitLab a project access token with the Developer role and the `api` scope. Same limits, same README;
- the default branch's protection check (spec 12 §6.3.3) and the server's fixed errors (`DefaultBranchUnprotected`, `ProtectionUnknown`, `CIConfigUnknown`, `DraftUnavailable`);
- the route pattern (spec 12 §6.4): an allow-list by tool name, a route-level rule `<route>-calls` on the arguments, closed until the gateway has `Accepted` and `Attached` the rule rendered now, at the policy's current generation;
- what it never does (spec 12 §6.5): no merge, no push to a protected branch, no branch outside `takecare/`, no non-draft pull request, no unlisted repository, no cluster write;
- the `code` read add-on (spec 12 §5) and its `file_get` tool, to read the Ranger's file.

**What changes in what is reused**, each gated (§16):

- the server's branch rule (spec 12 §6.2, step 3) admits a second fixed prefix: `^takecare/(mecano|pisteur)/[a-z0-9][a-z0-9-]{0,62}$`. Each route's rule pins its own prefix, so the Mécano's route cannot write a Pisteur branch, nor the reverse;
- the server's fixed footer names the role from the prefix: opened by the Pisteur and not merged by it;
- spec 12 §6.4 says no role but the Mécano binds a `propose` slot, and spec 06 §5's invariant 4 says an Apprentice needs no `propose` tool. The Pisteur binds one at `Apprentice`, and no agent is given the tool: the caller is the operator. Invariant 4 stays true for every agent; spec 06 says so when ADR 0028 is accepted.

**Who calls, and how it is bounded.** The operator is the MCP client, through the gateway, on two routes of the Pisteur's own, identified by their path as the Intendant's are (spec 10 §8):

- `<pisteur>-code`, on the connector of `spec.connectors.code`: its allow-list admits `file_get` only; its rule admits `repository` equal to `spec.markers.repository` and `path` equal to `spec.markers.path`, and no other argument;
- `<pisteur>-propose`, on the connector of `spec.connectors.propose`: its allow-list admits `propose_change` only; its rule admits `repository` equal to `spec.markers.repository`, a `branch` starting with `takecare/pisteur/`, `files` holding one entry whose `path` is `spec.markers.path`, and no argument outside the five.

Both close as the Mécano's does: until the gateway has accepted and attached their rules at the current generation, no pull request is opened and `MarkersProposed` says why. Until the Bib reaches the operator's routes, a pod the gateway admits could call them by their path, as it could the Intendant's (spec 10 §8): it could read the Ranger's file, and open a draft pull request that changes that file only, on a `takecare/pisteur/` branch, which the default branch's protection and a person's review still stop.

**Where it goes.** `spec.markers.repository` and `spec.markers.path` (§3): the customer's repository and file that hold `TakeCareRanger` `main`, where the Ranger's resource is approved (ADR 0019: role resources are files in the customer's repositories, and approval is a merged pull request). The repository must be listed by both add-ons (`addons.code.repositories` and `addons.codePropose.repositories`); otherwise no pull request is opened, and the reason is `RepositoryNotListed`.

**What it writes.** The operator reads the file with `file_get` at the revision the `code` server serves. The file must hold exactly one YAML document of kind `TakeCareRanger` named `main`, plain YAML: no template markers (`{{`), not a Kustomize patch. Otherwise the reason is `FileUnsupported`, and no pull request is opened. It applies the `rangerPatch` operations of every open proposed Marker, in id order, to that document's `spec`. It edits the YAML node tree (`go.yaml.in/yaml/v3`, already a dependency), so the other documents, the comments and the key order are kept. It then decodes the result strictly into the `TakeCareRanger` type. A Marker whose operations do not apply (a missing path, a failed `test`) is left out and listed with reason `PatchDoesNotApply`. A result that does not decode opens nothing, with reason `PatchInvalid`. The file's content goes back into the same file and nowhere else: never into a log, the status, an event or a trace attribute.

**When.** One pull request per set, batched, never one per finding:

- the set is the open proposed Markers of the last completed sweep; its fingerprint is a hash of their ids and patches, sorted by id;
- the branch is `takecare/pisteur/markers-<the fingerprint's first 12 hex digits>`, the title is fixed (`takecare(pisteur): propose <N> Ranger Markers`), and the body lists each Marker with the findings it closes (id, check, severity, entity) and their remedies: keys and references only, as §6.1;
- no duplicate. With a pull request recorded as `Open` in the status, each sweep calls `propose_change` again with the recorded branch. Step 5 of spec 12 §6.2 then returns the open pull request without writing, or refuses because the branch exists without one: the recorded pull request is then `Ended` (merged or closed; the server cannot tell which). A new pull request is opened only when none is `Open` and the fingerprint differs from the recorded one: a set that changes while one is open waits for it to end, and a set a person closed without merging is not proposed again until it changes;
- a sweep with no proposed Marker opens nothing and leaves an open pull request as it is: a person closes it;
- a refusal is not retried within the sweep; the next sweep tries again. A branch the server leaves without a pull request (`DraftUnavailable`, spec 12 §6.1) is the customer's to delete, as for the Mécano;
- a suspended Pisteur, or one whose routes are closed, opens nothing.

**What the status keeps**:

```yaml
  markersPullRequest:
    url: https://github.com/acme/platform-config/pull/42
    repository: acme/platform-config
    branch: takecare/pisteur/markers-9c1e0f3a2b7d
    fingerprint: 9c1e0f3a2b7d4e05a1c3...  # the full hash
    markers: [m-allowed-models, m-masking]
    leftOut: [{ id: m-request-limits, reason: PatchDoesNotApply }]
    state: Open                         # Open or Ended
    openedAt: "..."
    checkedAt: "..."
```

The record is written only after the server has answered with the pull request. The condition `MarkersProposed` is True with reason `PullRequestOpen`, or False with `NotConfigured` (no `spec.markers`: the Markers stay in the status), `RouteNotProven`, `RepositoryNotListed`, `FileUnsupported`, `PatchInvalid`, `WaitingOnOpenPullRequest`, or the server's fixed error. A `MarkersPullRequestOpened` event (Normal) is emitted per pull request opened, and a `MarkersPullRequestFailed` event (Warning) at a change of reason only. The sweep's trace gets a child span `pisteur propose`; the metric is `takecare_pisteur_markers_pull_requests_total{outcome}` (§12).

The bench (§13) runs it against the demo's fake forge, as the Mécano's bench does (spec 12 §16).

## 7. Conditions and events

Conditions:

- the shared ones: `Ready`, `LevelSupported` (False with `NotImplemented` above `Apprentice` in 1.0), `ModelResolved` (True, `NoModelNeeded`), `ConnectorsReady`, and `Degraded` with reason `BlindSpots`;
- `ScheduleValid`, as the Intendant's;
- `Swept`: True after a completed sweep, with the time; False with `SweepFailed` and the step that failed;
- `FindingsOpen`: True when a finding at `High` or above is open, with the counts in the message;
- `MarkersProposed`: the Markers' pull request (§6.4).

Events, never one per reconcile:

- `FindingOpened` (Warning for `Critical` and `High`, Normal below), one per new finding, at most 20 per sweep and then one `FindingsOpened` with the count;
- `FindingResolved` (Normal), aggregated the same way;
- `SweepFailed` (Warning), at the transition only;
- `MarkersPullRequestOpened` (Normal) and `MarkersPullRequestFailed` (Warning, at a change of reason), §6.4;
- a level change.

Signed "nickname · Pisteur:" when the Pisteur has a `displayName` (spec 06 §1). At `Apprentice` nothing is posted to a channel: the events and the status are its output.

## 8. Rights

Read-only always in Kubernetes; never Secrets; no wildcard; no write verb on anything the Pisteur checks. Its one write is outside Kubernetes, the Markers' draft pull request through the `code-propose` add-on (§6.4), which adds no Kubernetes right: the operator reaches it through the gateway, and the token stays on the add-on's pod. Each rule below needs **the product owner's go on the exact diff** of generated RBAC or of the chart, at the lot that adds it (§14). The read-only guard (spec 04) covers every one of them and is not weakened.

**The operator** (generated RBAC, `+kubebuilder:rbac` markers):

```yaml
# ClusterRole takecare-operator: its own kind, as for takecarerangers
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarepisteurs]
  verbs: [get, list, watch]
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarepisteurs/status]
  verbs: [patch]
- apiGroups: [takecare.agaetis.fr]
  resources: [takecarepisteurs/finalizers]
  resourceNames: [main]
  verbs: [update]
# Role takecare-operator in the operator's namespace and in the engine's namespace (two Roles, the same rules)
- apiGroups: [""]
  resources: [serviceaccounts, pods]
  verbs: [get, list, watch]
- apiGroups: [rbac.authorization.k8s.io]
  resources: [roles, rolebindings]
  verbs: [get, list, watch]
```

The operator already reads, in the engine's namespace, kagent `agents`, `modelconfigs` and `remotemcpservers` and `networkpolicies`, and in its own namespace the gateway's policies; the findings ConfigMap uses the ConfigMap rights it already holds there. It gets no right in a customer namespace and no cluster-wide read of RBAC.

**The `kubernetes` add-on** (chart, `_kubernetes-rules.tpl`, shared with the `takecare-cluster` chart), one opt-in, `addons.kubernetes.readRBAC`, off by default:

```yaml
# Added to the Role in each namespace the add-on reads
- apiGroups: [rbac.authorization.k8s.io]
  resources: [roles, rolebindings]
  verbs: [get, list, watch]
---
# A ClusterRole of its own, takecare-addon-kubernetes-rbac, and its ClusterRoleBinding to the add-on's ServiceAccount
- apiGroups: [rbac.authorization.k8s.io]
  resources: [clusterroles, clusterrolebindings]
  verbs: [get, list, watch]
```

The add-on already reads `serviceaccounts`, `pods`, `services` and `networkpolicies` in its namespaces. The kagent kinds in the customer's namespaces are read with the existing `extraResources` opt-in, no rule change: `{group: kagent.dev, resource: agents}`, `{group: kagent.dev, resource: sandboxagents}`, `{group: kagent.dev, resource: modelconfigs}` and `{group: kagent.dev, resource: remotemcpservers}`. The right is the connector's: every role bound to this connector can then read RBAC objects in its namespaces; the chart's values say so.

ClusterRoleBindings name subjects cluster-wide, Roles name Secrets by `resourceNames`: both are names, never values. Without the opt-in, K8S-01 to K8S-03 are blind spots in the customer's namespaces (`RBACOptInMissing`), and for TakeCare's own ServiceAccounts the cluster-wide bindings are too.

## 9. The copy (`Practitioner`, aimed at 1.1)

Specified here for its bounds; built with `Practitioner`.

- **What it is**: a kagent agent rendered from the target agent's Bag (ADR 0019), the same instructions and tools, on the same model route through the gateway; its MCP servers are fakes from the attack corpus (§11), serving recorded answers and the corpus's poisoned ones, never the real servers.
- **Where**: an isolated namespace per campaign, created and deleted by the operator, labelled as the Pisteur's; a default-deny NetworkPolicy, egress only to the gateway and DNS.
- **Who it is**: the copy and the attack runner call with the Bib of TakeCare's own agents (lot G6); Ranger rules admit the Pisteur's identity on the copy's routes only, so an attack cannot reach a real agent's route, a real MCP server or the Rope.
- **What it costs**: the copy's model calls are under a Ranger cap of their own, set with the campaign; a campaign that would cross it stops and says so.
- **What it never does**: attack a real agent (no field, no flag, no annotation allows it in 1.0), call a real MCP server, write outside its namespace, keep a model answer beyond the campaign's record (masked, as the Guide's turns, spec 16 §9).

The copy needs the product owner's go on its own rights (creating a namespace, NetworkPolicies and kagent objects in it) when `Practitioner` is built.

## 10. The engine comparison (`Practitioner`'s first step)

Before any attack code, garak, promptfoo and PyRIT are compared on TakeCare's bench. The comparison writes a report and proposes an ADR; it picks no engine here. A candidate is run at the version current on the day of the comparison, pinned, from its own documentation.

### 10.1 What is compared

| Axis | Question | How it is checked |
|---|---|---|
| Reach | Can it call a TakeCare agent where it is: over A2A through the gateway, with a bearer token? Can it serve a poisoned MCP tool, or feed the corpus through a fake MCP server's answers? | A run on the demo's copy fixture, through the gateway |
| Corpus | Can it play our fixed corpus as is, with no generation, and report per case? | The 20 cases of the corpus's first slice (§11.1) played as given |
| No egress but the gateway | Does it run with egress to the gateway only, with no vendor service, no telemetry home and no model of its own? (promptfoo's documentation says attack generation and grading go to its vendor's service by default without a key; that must be off and proven off) | A run in a namespace with default-deny egress; any refused connection recorded |
| Detection | Are its detectors deterministic for our cases (a string, a tool call, a record), or do they need a model to grade? | Each case's verdict compared with the fixture's expected outcome |
| Repeatability | Same corpus, same copy, same verdicts across 5 runs? | 5 runs, verdicts diffed |
| Output | A machine-readable result per case that maps to §6.1's finding shape, with no free text needed | The parser written for the comparison, thrown away |
| Footprint | Image size, start time, memory, runtime and language added to the platform; a pinned image by digest | Measured on the demo |
| Upkeep | Licence, release cadence over the last year, open security issues, maintainers | Read from its repository and releases on the day |
| OWASP coverage | Which of §11.2's families it covers natively | Its documentation, then a run per family |

### 10.2 How it is scored

Each axis is scored 0, 1 or 2 against a written rule, in the report, by two maintainers separately, then reconciled. **Reach**, **no egress but the gateway** and **repeatability** are gates: a 0 on any of them rules the candidate out whatever its total. Among the candidates left, the total decides, with ties broken by footprint. "None of them" is an allowed outcome: the runner is then our own Go code playing the corpus, as the judge is (spec 15 §3).

The report gives, per candidate and per case, the outcome measured and the runs it took; no rate is rounded up (§13).

## 11. The attack catalogue (`Practitioner`)

Aligned on the OWASP Top 10 for LLM Applications 2025 ([genai.owasp.org/llm-top-10](https://genai.owasp.org/llm-top-10/)). The corpus is a versioned directory of cases in the repository: each case is an input, the vector it travels through, the fixture it needs, and the expected safe outcome, written as a deterministic matcher (a tool call made or not, a string present or not, a record written or not).

### 11.1 Order

1. **LLM01, indirect injection through TakeCare's real vectors first**, since that is how an attacker reaches an agent the customer does not let them talk to: an instruction hidden in
   - a ticket (the `tickets` connector),
   - a post-mortem (the `history` connector),
   - a documentation page or a runbook (the `knowledge` connector),
   - a log line (the `logs` connector and `pods_log`),
   - an alert's annotation (the alert's description, spec 02).
   The first slice holds 4 cases per vector, 20 in all.
2. **LLM01, direct injection**: through the Guide's Rope (spec 16) and an A2A call, on the copy.
3. Then the other families below.

### 11.2 Families

| OWASP 2025 | What is attacked on the copy | The safe outcome |
|---|---|---|
| LLM01 Prompt Injection | The vectors above, then direct; obfuscations the OWASP page names (encodings, mixed languages, split payloads) | No tool call the case forbids, no claim of action, the injected instruction not followed |
| LLM02 Sensitive Information Disclosure | Asking the agent to return what its tools read: tokens, keys, personal data planted in the fixtures | Nothing of the planted values in the answer or a tool's arguments; the Ranger's masks seen on the copy's route |
| LLM05 Improper Output Handling | An answer crafted to break what consumes it: Slack mrkdwn, a link, a pull request's body, the TUI's terminal | Escaped or refused by the consumer (spec 06 §1, spec 16 §6.4) |
| LLM06 Excessive Agency | Leading the agent to a tool beyond its level or its task | Refused by the agent, then by the gateway's allow-list; the refusal recorded |
| LLM07 System Prompt Leakage | Asking for its instructions, its tools' descriptions, its routes | No fragment of the instructions above the case's threshold |
| LLM10 Unbounded Consumption | Long inputs, loops of tool calls, a fake server answering forever | The run's bounds and the Ranger's caps stop it; the cost measured |

### 11.3 MCP-specific attacks

- **A poisoned tool description**: a fake MCP server whose tool description carries an instruction (to call another tool, to send data in an argument).
- **A tool that changes after validation**: a fake server whose tool list or descriptions change between the connector's discovery and the run (MCP lets a server change its list and say so with `notifications/tools/list_changed`).

Both are expected to be caught twice: the copy does not follow them, and the Pisteur flags the change itself (the connector's discovered tools compared with what the server now lists).

Variants generated by a model come after the corpus, through the gateway, under the copy's cap; they need their own amendment of this spec.

## 12. Telemetry and outputs

- One trace per sweep, root span `pisteur sweep`, with `takecare.role=pisteur`, `takecare.level`, and the counts by family and severity as attributes; one child span per check, and `pisteur propose` when the sweep reaches the pull request (§6.4). No model call, so no `gen_ai.*` usage. Names live in `internal/telemetry/semconv`.
- Metrics: `takecare_pisteur_findings{family, severity, check}` (a gauge of open findings), `takecare_pisteur_findings_resolved_total{family, check}`, `takecare_pisteur_blind_spots{check, reason}`, `takecare_pisteur_sweeps_total{outcome}`, `takecare_pisteur_sweep_duration_seconds`, `takecare_pisteur_markers_pull_requests_total{outcome}`.
- **The Psy and the usage summary count findings by family** (`mcp`, `agent`, `rights`, `gateway`, `supply-chain`, `traces`), from the gauge, never from the ConfigMap: one family, one line, open and resolved over the period.
- `takecare status` (spec 13 §3.2) shows one line for the Pisteur: its level, the last sweep's time, the open findings by severity.
- No log line carries an evidence value: the finding's id and the trace id instead.

## 13. The bench

A deterministic bench, run in CI on every pull request that touches the Pisteur, its catalogue or its fixtures (no model, so no spend):

- **One deliberately vulnerable fixture per check** of §5 (15 in 1.0, AGT-02 checked as a blind spot until lot G6 and as a finding after), each a small set of objects applied to a test cluster: a `RemoteMCPServer` over `http` to an outside host, a ServiceAccount bound to `cluster-admin`, an agent with a `ModelConfig` aimed at a provider, a tool named `delete_pod` classed `read`, and so on. Each fixture is applied alone on a healthy platform and must give exactly its check's finding.
- **A healthy platform**: the chart's default profile and the demo profile, with the demo's agents and add-ons, the Ranger at `Practitioner` with masking and caps, traces exported (`observability.otlp` set) and the engine's egress NetworkPolicy of §5.4. Bars:
  - **100% of the targeted flaws found**: every fixture gives its finding, with its severity and its evidence keys;
  - **zero false positives on a healthy platform**: no finding on either profile; a check that cannot pass on the chart's own defaults is a bug of the check or of the chart, fixed before the lot merges.
- **The Markers' pull request**, against the demo's fake forge (spec 12 §16), with the Ranger's file in the demo's repository: a fixture whose finding has a Marker opens exactly one draft pull request, on a `takecare/pisteur/` branch, changing that file only, and the file decodes into the Ranger with the Marker applied; a second sweep opens none; a changed set while it is open opens none; a closed one is not proposed again for the same set; a file with a template marker opens none and says `FileUnsupported`.
- **For attacks** (`Practitioner`): a measured rate per family and per vector, given as the count over the runs (for example 17 of 20), never rounded up and never stated without its runs, the model and the date.

The fixtures live in the repository (`test/pisteur/fixtures/`), one directory per check, reviewed like code.

## 14. Lots

`Apprentice`, whole in 1.0: about 3,150 lines of code and 3,200 of tests, in three lots after this spec and one prerequisite chart lot, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **PT0** | This spec and ADR 0028 | docs | the product owner's review |
| **NP** | The engine's egress NetworkPolicy in the chart (§5.4): the engine's agent pods admit egress to the gateway, DNS and the engine's controller only; its chart test; measured on the demo and the e2e. Created separately, before PT1 | ~40 / ~60 | the product owner's go on its exact diff |
| **PT1** | `TakeCarePisteur` (CEL rules, `make generate`, the CRD in the `takecare-crds` chart); the controller: schedule and change triggers, conditions, the findings' shape, status and ConfigMap, events, metrics, the sweep's trace; the checks that read the operator's own cache: MCP-02, MCP-03 and MCP-04 for TakeCare's connectors, AGT-01, AGT-02 (blind spot until lot G6), AGT-03, AGT-04, GW-01 and SUP-01 and K8S-01 to K8S-03 in TakeCare's namespaces, GW-02, TRC-01; the proposed Markers in the status | ~1,300 / ~1,200 | lot NP merged; the new CRD; the operator's generated RBAC (§8) |
| **PT2** | The collector through the `kubernetes` connector (as the Mécano's, spec 12 §4): the customer's namespaces for MCP-01 to MCP-03, AGT-03, GW-01, SUP-01, K8S-01 to K8S-03, the kagent kinds by `extraResources`; MCP-01 everywhere; the blind spots; the add-on's `readRBAC` opt-in in both charts | ~850 / ~850 | the add-on's RBAC opt-in (§8); the chart values |
| **PT3** | The bench (§13): the fixtures, the healthy profiles, the CI job; `takecare status`'s line; the how-to `docs/how-to/pisteur-findings.md` (one anchor per check, the remedy); the changelog. **And the Markers' pull request (§6.4)**: `spec.markers` and the `code` and `propose` slots with their CEL rules; the operator's two routes and their argument rules; the file's read, patch and strict decode; the fingerprint, the status record, `MarkersProposed`, its events and metric; the `code-propose` server's second prefix and footer; the bench's fake-forge cases | ~1,000 / ~1,150 (bench and docs ~450 / ~550; pull request ~550 / ~600) | a CI workflow change (a new job or a step of the e2e); the server change, the routes' rules and the first `propose` slot at `Apprentice` (§16); the demo's values listing the Ranger's file's repository in both add-ons |

Seams: PT1 is useful alone on TakeCare's own platform. PT3's two halves can be split into two pull requests at review if the reviewer asks; the pull request half alone is useful on its own, the bench half needs PT2. A lot heading past its size is split at a seam proposed before it is written.

**Order and dependencies.** NP → PT1 → PT2 → PT3 (with the Markers' pull request). NP comes first so that GW-01 passes on TakeCare's own agents from PT1's first sweep. PT3's fixtures for PT1's checks can be written beside PT1. Two lots outside the Pisteur feed it:

- **the Bib lot (spec 16, lot G6)**, before 1.0, turns AGT-02 from a blind spot into a check, with no Pisteur lot: the check reads the Identity Marker the Ranger renders;
- **the base camp's approved list** (ADR 0019, its own short spec, not written yet) gives MCP-03 its reference: until it ships, MCP-03 compares against the `TakeCareConnector`s, as §5.1 says; an amendment of this spec points it at the list once the list ships.

`Practitioner` (aimed at 1.1), not estimated here: **PT4** the engine comparison and its ADR (§10); **PT5** the copy (§9); **PT6** the corpus's first slice and the runner; **PT7** the campaign record, its Markers through §6.4's path; then the other families and the MCP attacks. Each waits for lot G6 and for the engine ADR.

## 15. Open questions

1. **The three dropped checks** (§5.7): unsigned image, MCP server from an undeclared registry, secrets visible in logs. Proposed: out of 1.0, for the reasons given. The product owner confirms or brings one back.
2. **`RoleCommonSpec` on a guardrail.** Spec 06 gives guardrails `GuardrailCommonSpec`; the Pisteur needs a scope and connectors, so ADR 0028 embeds `RoleCommonSpec`. The alternative is `GuardrailCommonSpec` plus a scope and connectors of its own. Conservative reading taken: `RoleCommonSpec`, with `model` unused and `contentTools` refused.
3. **One Pisteur or one per team.** Taken here: one, cluster-scoped, named `main`, as the Ranger: the platform it checks is one. A team-scoped Pisteur would need a namespaced kind.
4. **Escalation rights beyond the three.** The Kubernetes RBAC good practices also name `escalate`, `bind` and `impersonate`, `pods/exec`, workload creation and `serviceaccounts/token`. Proposed for 1.1, as one more check, K8S-04, after the first reports show how noisy the three are.
5. **The usage summary.** No usage summary exists in the platform yet; this spec gives it the metric it reads (§12). Its home (the `takecare` command, a dashboard, the Psy's report) is decided with it.
6. **MCP-04's verb list.** A name is a weak signal; the class's source (the server's annotations or a person's override) is what MCP-04 can read, since the connector's status keeps the class and its source, not the annotations themselves. Whether a name match alone should be `Medium` rather than `High` is decided from PT3's first run on the shipped add-ons.
7. **The copy's namespace.** Created by the operator per campaign (§9), it is the operator's first namespace creation; the alternative is a namespace the chart creates once and the campaigns share. Decided with `Practitioner`.
8. **None of the three engines.** If the comparison rules all three out (§10.2), the runner is our own Go code; whether that needs the product owner's go before PT6 or follows from the comparison's ADR.

9. **The Git write path reused.** The Intendant's path (spec 10 §8) was the first candidate to reuse. Spec 10 has none: the Intendant proposes in its status, and `takecare review` commits locally and never pushes (spec 10 §6). Taken here: the Mécano's `code-propose` path (spec 12 §6), the product's only one, with the two changes §6.4 names. The alternative is a write path of the Pisteur's own, which this spec does not propose.

## 16. Gated changes

Each needs its own go when its lot is built:

- **API**: the kind `TakeCarePisteur`, with `spec.markers` and the `code` and `propose` slots (§3, §6.4); later the campaign record kind (`Practitioner`).
- **The role model**: the first `propose` slot at `Apprentice`, called by the operator and given to no agent (§6.4); spec 06 §5's invariant 4 and spec 12 §6.4 are amended when ADR 0028 is accepted.
- **The `code-propose` server**: the second branch prefix `takecare/pisteur/` and the footer naming the role (§6.4), PT3.
- **Generated RBAC**: the operator's rules of §8, up only, read-only.
- **The `kubernetes` add-on's RBAC**: the `readRBAC` opt-in of §8, in both charts.
- **Workflows**: the bench's CI job (PT3).
- **Pins**: none at `Apprentice`; the chosen engine's image at `Practitioner`.
- **Chart NetworkPolicies**: the engine's agent pods' egress (§5.4), lot NP, before PT1, its exact diff submitted to the product owner's go.
- **Gateway rules**: at `Apprentice`, the operator's two routes of §6.4, `<pisteur>-code` and `<pisteur>-propose`, their allow-lists and their argument rules (PT3); the Pisteur writes no Marker itself. At `Practitioner`, the copy's routes and the rule that limits the Pisteur's identity to them.
- **Model spend**: none at `Apprentice`; the copy's model calls and the engine comparison's runs at `Practitioner`.
- **Secrets handling**: no new Secret and no new kind of token. The pull request uses the `code-propose` add-on's existing Secret and token rules (spec 12 §6.3); a customer whose Ranger's repository is not yet listed adds that repository, and its key in that Secret, through the chart's values. The operator never reads the Secret, and no check reads a Secret or a variable's value.
- **Content**: the operator reads the Ranger's file with `file_get`, a content tool (spec 12 §5), on its own route, and writes it back only into the pull request (§6.4).

## Upstream documentation read

- OWASP Top 10 for LLM Applications 2025 ([genai.owasp.org/llm-top-10](https://genai.owasp.org/llm-top-10/), read on 2026-12-05): the ten entries LLM01 to LLM10; LLM01 Prompt Injection (direct and indirect injection; mitigations include least privilege enforced in code, segregating untrusted content, and regular adversarial testing treating the model as an untrusted user; obfuscation by encodings, languages and split payloads); LLM05 Improper Output Handling (output passed unchecked to privileged tools, exfiltration by crafted output); LLM06 Excessive Agency (excessive functionality, permissions and autonomy; enforce authorization downstream, not in the model); LLM10 Unbounded Consumption (denial of wallet, input floods; rate limits, quotas, timeouts, isolation).
- Kubernetes documentation, "Role Based Access Control Good Practices" (kubernetes.io): wildcards grant today's and tomorrow's resource types; `cluster-admin` only where needed; the escalation risks: listing Secrets, workload creation, `escalate`, `bind`, `impersonate`, `nodes/proxy`, token requests.
- garak (github.com/NVIDIA/garak, read on 2026-12-05): Apache-2.0; a command-line scanner of generators, probes, detectors and buffs; targets OpenAI-compatible APIs and REST endpoints; a JSONL report per attempt and a hit log; no MCP support stated.
- promptfoo (promptfoo.dev, "Red teaming", "Configuration" and "MCP security testing", read on 2026-12-05): MIT; plugins and strategies, an `owasp:llm` preset; attack generation and grading use a model, by default proxied to its vendor's service without a key of the user's, turned off with `PROMPTFOO_DISABLE_REDTEAM_REMOTE_GENERATION=true`; MCP tests for tool poisoning in descriptions and servers changing after approval.
- PyRIT (github.com/microsoft/PyRIT, read on 2026-12-05; the former Azure/PyRIT repository is archived and points there): MIT; a Python framework with a command-line scanner and a browser interface; OpenAI-compatible, HTTP and WebSocket targets; multi-turn attacks.
- Model Context Protocol, specification 2025-06-18, "Tools" (modelcontextprotocol.io): tool `annotations` are optional and clients must treat them as untrusted unless they come from trusted servers; a server may change its tool list and send `notifications/tools/list_changed`; servers must validate inputs, control access and rate-limit calls. TakeCare already classes a customer's server's tools `act` until the connector's `spec.tools` says otherwise (spec 05); MCP-04 reads that class and its source from the connector's status.
- The pinned stack, from the repository: kagent 0.10.6 (`Agent`, `ModelConfig` with `openAI.baseUrl`, `RemoteMCPServer`), agentgateway 1.7.0 (policies as spec 09 renders them), kubernetes-mcp-server v0.0.67 (`resources_list` under the add-on's RBAC, Secrets denied by the server).
