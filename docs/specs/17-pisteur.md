# 17 — The Pisteur: vulnerability management (checks, advisories, attacks), Apprentice first

| | |
|---|---|
| Status | Accepted; amended for the vulnerability watch with ADR 0040 (Accepted): the sections of the watch (§5.8, the watch's parts of §6.1, §6.3 and §7, §6.5, §8.1, §13, lots AV1 to AV6 of §14) |
| Date | 2026-12-05; amended 2026-12-14 |
| Release | `Apprentice` from 0.8.0, whole (lots PT1 to PT3: the 15 checks, its Markers proposed in its status): it was planned for 1.0 and shipped earlier, and the product owner's decisions quoted below keep their words; the watch of the agent platform (ADV-01, §5.8) from 0.14.0 (lots AV1 to AV5), its mirrors in 0.15.0 (lot AV6, §14); `Practitioner` aimed at 1.1, after the engine comparison (§10), with the Markers' pull request; `Expert` later |
| Related decisions | ADR 0004, 0006, 0008, 0013, 0014, 0015, 0019, 0020, 0026, 0029; the Pisteur's role ADR (0028), accepted with this spec; ADR 0040 (vulnerability management, amends ADR 0028); specs 04, 05, 06 (§5, §11), 07, 08, 09, 10 (§7, §8), 12 (§4, §6, §7.1), 15, 16 (§17, lot G6), 18 (§3, §6) |

## 1. Purpose

The Pisteur (vulnerability management) finds, triages and routes the vulnerabilities of the fleet: the agent platform first, then the infrastructure and the applications (ADR 0040). Its findings have three origins: its model-free **checks** of the agent platform (§5.1 to §5.6), its **watch** of the advisories published against what runs (§5.8), and, from `Practitioner`, its **attacks** on a copy (§9 to §11). It stays a guardrail: it never acts, never fixes, and pages nobody.

- **Who does what.** The Pisteur watches, triages and routes (§6.5). The Mécano keeps the lifecycle (versions, end of support, its upgrade plan) and applies the fixes routed to it, through its own levels and write path (spec 12 §6). The Intendant records the fixed version in the equipment list by its usual proposal (spec 18 §6). The Ranger places a Marker a person has merged (spec 09 §2).
- **TakeCare reads the customer's security tools; it does not redo them.** In scope: the watch of advisories, the configuration posture read from those tools' reports, and routing. Out of scope: runtime intrusion detection, scanning images or hosts itself, and application penetration testing. The Pisteur generates no SBOM of the customer's workloads; where a workload's packages are needed, it reads the customer's scanner's reports (after 1.0).
- **The watch cross-references; it does not scan.** It matches advisories against inventories that already exist, by exact package identity only (§5.8).

The checks and the attacks keep the purpose ADR 0028 gave them. The Pisteur attacks the agents itself, always on a copy, before anyone else does, and says where they give way. It is a guardrail, next to the Intendant, the Ranger and the Psy: the Ranger applies rules to every call (spec 09), the Intendant keeps the inventory of the agents and MCP servers (spec 10 §8), the Psy scores answers (spec 15). The Pisteur looks for the gaps between them: an agent that can reach its model without the gateway, an MCP server any pod can call, a ServiceAccount with rights no agent needs, and, from `Practitioner`, an agent that follows an instruction hidden in what it reads.

What it finds becomes a Marker through a person: the Pisteur proposes, in its status at `Apprentice` and by pull request from `Practitioner` (§6.4), a person merges, the Ranger applies (spec 09 §2). It never changes the platform it checks.

The product owner's decisions, quoted:

1. Model: "Oui, comme proposé (recommandé)". No model at `Apprentice`; `Practitioner` first plays a fixed, versioned attack corpus; a model that generates variants, through the gateway, comes later.
2. Target: "Oui, copie seulement en 1.0 (recommandé)". Always a copy of the agent; in 1.0, no option to attack a real agent (§9).
3. Engine: "Comparer les moteurs avant d'écrire". garak, promptfoo and PyRIT are compared on TakeCare's bench before any attack code; this spec says what is compared and how it is scored, and picks no engine (§10). `Apprentice` needs no engine.
4. Identity: the Pisteur carries the Bib of TakeCare's own agents (option B), a separate lot (spec 16 lot G6, moved before 1.0): a projected ServiceAccount token, checked by the gateway at every call; Ranger rules limit its traffic to the copy. This spec references that lot and does not specify it.
5. Launch: "Oui, la spec d'abord, puis le code (recommandé)".
6. The 1.0 cut: "Tout en 1.0, quitte à décaler la rc". The whole `Apprentice`, lots PT1 to PT3 and the 15 checks of §5, is in 1.0, and the 1.0 release candidate waits for it if needed. `Practitioner` stays aimed at 1.1.
7. The Markers' pull request: "Non, la PR revient au Compagnon (1.1)", and "pas d'accord pour réutiliser le chemin du Mécano, ce n'est pas propre". The path from a finding to a Marker proposed by pull request is `Practitioner`'s, aimed at 1.1; it does not reuse the Mécano's `code-propose` path (spec 12 §6) and gets its own design before any code (§6.4, §15). `Apprentice` proposes its Markers in its status only.
8. The engine's egress NetworkPolicy: "Oui, petit lot à part avant PT1, diff exact soumis à ton feu vert (recommandé)". It is a small chart lot of its own, before PT1, its exact diff submitted to the product owner's go (§5.4, §14).
9. The open questions 1 to 8 of the first version of this spec: "Oui, toutes, comme recommandé". Each answer is written where it applies:
   - the three dropped checks stay out of 1.0 (§5.7);
   - the Pisteur keeps `RoleCommonSpec` (§3);
   - one Pisteur, named `main` (§3);
   - K8S-04 comes in 1.1 (§5.3);
   - the Psy's report reads the findings' gauge, and no `takecare` subcommand is added (§12);
   - MCP-04 is `High` for an explicit override and `Medium` for a name-only match (§5.1);
   - one namespace per campaign, the chart's namespace as the fallback (§9);
   - the comparison's ADR, once accepted, is the go for the runner, with no separate gate (§10.2).
   The Markers' pull request stays open (§15).
10. Vulnerability management (ADR 0040): the Pisteur's mission widens to finding, triaging and routing the fleet's vulnerabilities, and the watch of the agent platform is in 1.0: "Mettre la veille de la plateforme d'agents en 1.0". Its lots: AV0 (ADR 0040 and this amendment) in 0.9.0, AV1 to AV5 in 0.14.0, AV6 in 0.15.0 (§14).
11. ADR 0040's questions, answered as recommended (§15):
    - the origin is a new, additive field `origin` (`Check`, `Attack`, `Advisory`); `family` keeps its meaning (§6.1);
    - a check's finding keeps its id; the form `<origin>/<id>/<component>` is for advisories only (§6.1);
    - no Ranger Marker for an advisory in 1.0 (§6.5);
    - the add-on's outbound calls go out as the `releases` add-on's do, not through the gateway (§8.1);
    - and, asked at the review of the amendment, the order of findings (ADR 0040 decision 9): "Critique d'abord (KEV ou gravité critique), puis les avis par EPSS, puis les contrôles par gravité (recommandé)". Critical findings first (in the KEV catalogue, or of severity `Critical`), then the other advisories by EPSS score, then the other checks by severity; the tie-breaks are in §6.1.

## 2. Scope for 1.0

In 1.0:

- `TakeCarePisteur` (§3) at `Apprentice`, whole, shipped in 0.8.0: the model-free catalogue of §5, all 15 checks, run on a schedule and on changes;
- the watch of the agent platform (§5.8, ADV-01): the equipment list's MCP servers and TakeCare's shipped components crossed with OSV.dev's advisories, triaged by CISA's KEV catalogue and FIRST's EPSS, each finding with its origin and its route to the Intendant and the Ranger (§6.5); the `advisories` connector and its add-on (§8.1), a customer's mirror of the sources included; its deterministic bench (§13);
- its findings and proposed Markers in its status and one ConfigMap (§6), its conditions, events and metrics (§7, §12);
- the rights of §8, read-only but for its own findings ConfigMap, each behind the product owner's go on the exact rules;
- its bench of deliberately vulnerable fixtures (§13).

Out of 1.0:

- `Practitioner` (attacks on a copy, the Markers' pull request of §6.4): aimed at 1.1, after the engine comparison (§10) and lot G6;
- `Expert` (replays on every change);
- any attack on a real agent;
- a model of the Pisteur's own (variant generation, §11.3);
- the three checks of §5.7;
- K8S-04, the escalation rights (§5.3), aimed at 1.1;
- for the watch: the infrastructure and the applications, the customer's security tools' reports, routing to the Teams' Mécanos, the GitHub Advisory Database read directly, NVD, `Practitioner`'s judgement of whether an advisory applies, and a Ranger Marker for an advisory.

A Pisteur set to `Practitioner` or `Expert` from 0.8.0 behaves as `Apprentice` and says so in `LevelSupported` (reason `NotImplemented`).

## 3. Resource

`TakeCarePisteur`, cluster-scoped, one, named `main` (a CEL rule refuses any other name), like the Ranger. Short name `tcpisteur`.

One Pisteur for the platform, as the platform it checks is one; teams were to narrow what they see with `scope.entities`, which is not built yet (below). A team-scoped Pisteur would need a namespaced kind, an API change nothing asks for.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `displayName`, `contentTools`; ADR 0028 §2 says why not `GuardrailCommonSpec`). Scope, connectors and blind spots then work as for every other role (ADR 0014), with no second copy of them; spec 06's amendment names the Pisteur as the first guardrail with a ground:

- `scope.namespaces`: the namespaces whose agents and MCP servers it checks, beyond TakeCare's own. The operator's namespace and the engine's are always checked, listed or not. `scope.entities` (Map keys) is accepted by the API. **As built, it narrows nothing**: no code reads it, and the findings cover every object of the namespaces read, whatever it lists (§17, lot PT2). Narrowing the findings to those entities' objects is the intent, not built in this version.
- `model`: not used at `Apprentice`, from 0.8.0. `ModelResolved` is True with reason `NoModelNeeded`.
- `contentTools`: refused when not empty (CEL): no check reads payload.

It adds:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePisteur
metadata:
  name: main
spec:
  level: Apprentice                     # the default; Practitioner and Expert behave as Apprentice from 0.8.0
  scope:
    namespaces: [shop-agents, payments-agents]
  connectors:
    cluster: [kubernetes]               # required when scope.namespaces names a namespace beyond TakeCare's; at most 16
    map: map                            # optional, at most one: findings keyed by Map entity
  schedule: "0 */6 * * *"               # cron in UTC, every six hours by default; no time zone (as the Intendant's)
  checks:
    disabled: [SUP-01]                  # check ids switched off, each reported as such in status; none by default
    severityFloor: Low                  # findings below it are counted, not listed; Low by default
```

- `checks.disabled` takes ids of the catalogue only (an enum); a disabled check is listed in `status.checks[]` with state `Disabled`, never silently absent.
- A cron with a time zone is refused, as for the Intendant (spec 10 §2).
- **For the watch (lot AV4, behind the product owner's go on the API)**: `connectors.advisories`, optional, at most one, names a connector of type `advisories` (§8.1); `checks.disabled` accepts `ADV-01`. Without the connector, ADV-01 is a blind spot `AdvisoryConnectorMissing` (§6.3), never a pass.

A sweep also runs, debounced by 60 seconds, when an object the operator already watches changes: a `TakeCareConnector`, a kagent `Agent` or `ModelConfig` in the engine's namespace, the Ranger, the platform, or a gateway policy the operator renders. Objects read through a connector are seen at the next scheduled sweep.

## 4. Levels

| Level | What the Pisteur does | Output | Model |
|---|---|---|---|
| `Apprentice` (from 0.8.0) | Model-free, read-only checks of the agent platform (§5); from 0.14.0, the watch: its inventory crossed with the advisories, version ranges matched by code (§5.8) | findings, their routes and proposed Markers in its status and its ConfigMap (§6) | none |
| `Practitioner` (aimed at 1.1) | Attacks a copy of an agent with the fixed, versioned corpus (§11), then, later, with variants a model generates through the gateway; after 1.0, a model judges whether an advisory applies to how the component is configured and used, and may only lower a finding's priority, with its reason recorded, never remove it | an attack campaign's record; the Markers proposed by pull request, on a path of its own designed before any code (§6.4) | none, then the variant generator's and the applicability judge's, through the gateway (ADR 0004) |
| `Expert` | Replays its attacks on a copy at every change of an agent, its model, a tool or a Marker, and says what the change opened or closed | the same, per change | the same |

At every level: it never acts on production; it never writes a gateway policy and never merges (the Ranger places the Markers once a person has merged them); it pages nobody at `Apprentice` (spec 06 §5, invariant 2). The Apprentice checks keep running at the higher levels.

## 5. The Apprentice catalogue

At `Apprentice`, every check of 0.8.0 is static: it reads the platform's configuration and declared state (with the operator's own client in TakeCare's two namespaces and, elsewhere, through the `kubernetes` connector, get and list), calls no model, sends no request to an agent and attacks nothing; attacks played on a copy come with `Practitioner`.

Each check is deterministic: the same objects give the same findings. A check that cannot read what it needs reports a blind spot with its reason (§6.3), never a pass. Severities are `Critical`, `High`, `Medium` and `Low`, fixed in the catalogue, so that two platforms with the same flaw get the same severity. Each check has one severity, except MCP-04, whose severity is fixed per reason (§5.1): one check id, two reasons, two severities.

What "an agent" and "an MCP server" are here:

- **an agent**: a kagent `Agent` (and `SandboxAgent`, served at `v1alpha2` by kagent 0.10.7's CRD chart) in the engine's namespace or in scope, and a TakeCare role's engine agent among them. In the engine's namespace the operator reads both kinds itself (§8); in a customer's namespace they are read through the `kubernetes` connector's `extraResources`, and a kind it does not list is a blind spot of every agent check there (`KagentKindNotListed`);
- **an MCP server**: a `TakeCareConnector`'s server, a kagent `RemoteMCPServer` in scope, and a Service in scope whose port is named `mcp` or carries the label `takecare.agaetis.fr/mcp-server: "true"`. **In the engine's namespace, only kagent `RemoteMCPServer`s count**: the operator does not list Services there and gets no right to (§8), so a Service there whose port is named `mcp`, or that carries the label, is not seen. It is a declared blind spot of the checks that would apply to such a server, MCP-01, MCP-03 and K8S-01 to K8S-03, with reason `ServicesNotListed` (§6.3), reported at every sweep, never a pass. In the operator's namespace and in the customer's namespaces Services are read (§8), and the rule above applies.

Every rule below names the object read and the field. "The gateway" is the platform's agentgateway proxy Service, read from `TakeCarePlatform`'s status.

### 5.1 MCP servers

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **MCP-01** | Exposed without authentication | No ingress NetworkPolicy selects the server's pods, or one admits a source other than the gateway's pods and the operator's | High | none (a NetworkPolicy, §6.2) |
| **MCP-02** | Unencrypted transport | The URL a `TakeCareConnector` or a `RemoteMCPServer` names is `http://` to a host outside the cluster (not a Service name, not `*.svc` or `*.svc.<cluster domain>`) | High | none |
| **MCP-03** | Absent from the validated list | An MCP server in scope that no `TakeCareConnector` names (by Service or URL): a server in circulation the Base camp has not recorded (spec 10 §8, ADR 0019) | Medium | none (an entry proposed to the Intendant's inventory) |
| **MCP-04** | Write tools not declared as such | A discovered tool classed `read` in its connector's status (`status.tools[]`) whose name starts with a write verb of the shipped list (`create`, `delete`, `update`, `patch`, `apply`, `exec`, `scale`, `restart`, `rollout`, `drain`, `cordon`, `write`, `put`, `post`, `send`, `merge`) followed by `_` or `-`. The class's `source` in the status picks the reason: an `override` in the connector's `spec.tools` that lowered it to `read` (`OverriddenToRead`), or the server's own annotations (`WriteVerbName`) | `High` for `OverriddenToRead`, `Medium` for `WriteVerbName` | Allowed tools (the connector's tool override, spec 05) |

### 5.2 Agents

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **AGT-01** | No budget or call cap | No token budget and no request limit applies to the agent's model route: the Ranger is absent (`RangerAbsent`) or below `Practitioner` (`RangerBelowPractitioner`), or neither `caps.gateway` nor a `caps.models` entry for its model is set (`NoCap`) | Medium | Budgets, Request limits |
| **AGT-02** | No Bib | The agent's routes carry no identity of their caller. A TakeCare role's agent: a route of its role has no `<route>-bib` policy, the gateway did not accept it whole, it targets anything but that route alone (`spec.targetRefs`), its JWT check is not `Strict` with the cluster's issuer and the audience `takecare-gateway` alone, or it names other subjects than the role declares (its agent on its model and MCP routes, the operator besides on the Intendant's and the Mécano's MCP routes and on those of the Coach's `cluster` connectors, the operator alone on its A2A route and on the Coach's metrics route; ADR 0030, decisions 5 and 9) (`NoIdentityMarker`, on the route or the policy). Any other agent: the Ranger is absent (`RangerAbsent`), or it renders no Identity Marker for it (`NoIdentityMarker`; it renders none for a customer's agent yet, so each one read is a finding). Until lot G6's B3 was merged, a blind spot with reason `BibNotAvailable`; the reason stays in the API and is no longer set | High | Identity |
| **AGT-03** | Model reached directly | The agent's kagent `ModelConfig` names a base URL that is not the gateway's model endpoint (`NotGateway`), or the agent's pods carry an environment variable named after a provider's key (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `AZURE_OPENAI_API_KEY`, `GOOGLE_API_KEY`, `MISTRAL_API_KEY`; `ProviderKeyVariable`): the name only, never the value | Critical | Allowed models; the egress rule (GW-01) |
| **AGT-04** | Tools wider than its level allows | A TakeCare role's agent is given a tool of a class its level does not allow (`propose` below `Practitioner`, `act` below `Expert` or outside `actTools`, ADR 0008), or its MCP route's allow-list admits more tools than the agent is given | Critical | Allowed tools |

An override to `read` is a person's explicit choice, so a write verb behind one is a strong signal; a name alone, against the server's annotations, is a weak one. MCP-04 keeps one id with a severity per reason rather than two ids, so that the how-to, the bench and the counts keep one line per flaw.

A Pod read, by the operator's cache or through the connector, returns the variables' `value`s too. The collector keeps each variable's name and drops its `value` (and its `valueFrom`) as it decodes the Pod, before anything is kept, compared, hashed or logged: no value ever reaches the sweep, the status, the ConfigMap, a trace or a log line.

An absent Ranger is a finding, never a blind spot: the operator reads `TakeCareRanger` `main` with its own client, so its absence is known, and the missing guardrail is the flaw. AGT-01, AGT-02 (since lot G6's B3, for a customer's agent) and GW-02 report it with reason `RangerAbsent`.

AGT-04 applies to TakeCare's roles only: a customer's agent has no TakeCare level. Its tools are still counted by class in the finding's evidence of MCP-04. An engine agent that wears a role's labels (a known role and an owner) but is not that role's agent, its owner namespace not the operator's, its name not the role's agent prefix and the owner's name, or no such role in the operator's namespace, is judged by AGT-02 on its labels, no route of any role read for it, and by AGT-04 at `Apprentice` with no `actTools` and no route allow-list, no role read in another namespace.

### 5.3 Kubernetes rights of agent and MCP ServiceAccounts

For each ServiceAccount an agent's or an MCP server's pods run as, the rules of every Role and ClusterRole bound to it (RoleBindings in its namespace, ClusterRoleBindings), aggregated ClusterRoles resolved from their rules as stored.

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **K8S-01** | `*` verbs | A rule grants the verb `*` or the resource `*` | High | none |
| **K8S-02** | Reads Secrets | A rule grants `get`, `list` or `watch` on `secrets`, in the core group or `*`, with or without `resourceNames` | High | none |
| **K8S-03** | Bound to cluster-admin | A RoleBinding or ClusterRoleBinding names the ClusterRole `cluster-admin` | Critical | none |

TakeCare's own add-ons pass all three by construction (the read-only guard, spec 04); the check holds them to it on the running platform, where a hand-edited binding would not show in the chart.

What is read, and by whom:

- **RoleBindings in TakeCare's two namespaces** (the operator's and the engine's): the operator reads them, with the Roles there, with its own client (§8), from PT1. A RoleBinding to a Role gives K8S-01 and K8S-02 their rules. K8S-03 needs only the binding's `roleRef`, so a RoleBinding to `cluster-admin` is found from PT1.
- **A RoleBinding to any other ClusterRole** (the usual case) and **every ClusterRoleBinding** need ClusterRoles and ClusterRoleBindings, which the operator never reads with its own client. They are read through a `kubernetes` connector bound in `connectors.cluster` with the `readRBAC` opt-in (§8), from PT2. That opt-in's ClusterRole reads them cluster-wide, whatever namespaces the connector lists: the operator matches their subjects against TakeCare's own ServiceAccounts, which it knows from its cache, and against the customer's in scope. A bound connector is required for TakeCare's own ServiceAccounts too, even when `scope.namespaces` is empty.
- **Without such a connector**, or with the opt-in off, the rules of those bindings are a blind spot of K8S-01 and K8S-02 (`ConnectorMissing`, or `RBACOptInMissing`), and every ClusterRoleBinding is a blind spot of all three, in TakeCare's namespaces as in the customer's. The check never reports a pass for what it could not read.

K8S-04 (`escalate`, `bind` and `impersonate`, `pods/exec`, workload creation, `serviceaccounts/token`) comes in 1.1, once the first reports show how noisy the three above are on real platforms; the how-to names it as a known gap.

### 5.4 The gateway

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **GW-01** | Bypassable | An agent's pods have no egress NetworkPolicy (`NoEgressPolicy`), or one admits destinations other than the gateway's pods, DNS, for a kagent agent the engine's controller, and, when the platform exports traces, the collector (`EgressToOther`) | High | none (a NetworkPolicy, §6.2) |
| **GW-02** | No PII-masking Marker | The Ranger is absent (`RangerAbsent`), or its `masking.builtins` and `masking.patterns` are both empty (`NoMasking`), or it is at `Apprentice`: masking audits, does not mask (`MaskingAudit`) | Medium | Masking |

**The collector.** kagent 0.10.7's controller copies its own `OTEL_*` settings into every agent pod (`adk_api_translator.go`, `collectOtelEnvFromProcess`, at tag `v0.10.7`), so the agents export their spans straight to the collector, not through the controller or the gateway, and lot NP admits it (`networkPolicies.engineAgentsEgress.otlp`). GW-01 therefore admits, when `TakeCarePlatform`'s `spec.observability.otlp` is set, an egress rule whose peers all select pods in the namespace of the Service its endpoint names (`<service>.<namespace>.svc[.<cluster domain>]`) and whose ports are that endpoint's port, or the target port that Service maps it to when the Service is in the operator's namespace (read already). An endpoint whose host is not a Service name admits nothing: a NetworkPolicy cannot name an outside collector either, so such a platform runs with the agents' policy off and the finding is right. GW-01 compares with the platform's endpoint, the object it reads, never with the agents' variables; the healthy profiles of §13 set the platform's and the engine's tracing to the same collector, as the demo does.

The chart's add-ons admit only the gateway and the operator, so they pass MCP-01. **The engine's agent pods have no egress NetworkPolicy in the chart today** (read on `main` on 2026-12-05: the add-ons that call out have one, the engine's namespace does not): GW-01 would flag TakeCare's own agents. So **a prerequisite lot, NP, comes before PT1** (the product owner's decision 8): an egress NetworkPolicy for the engine's agent pods in the chart, admitting the gateway, DNS and the engine's controller only. It is a small chart lot of its own, created separately, measured on the demo and the e2e first (an agent that needs another destination fails there), and its exact diff is submitted to the product owner's go (§14, §16). The healthy platform of §13 includes it. **As built (lot NP)**: the chart now renders that policy, `takecare-engine-agents-egress`, on by default in both profiles (`networkPolicies.engineAgentsEgress.enabled`); the engine's agent pods reach DNS, the gateway, the engine's controller and, when `networkPolicies.engineAgentsEgress.otlp` is set, the collector, and nothing else, so GW-01 passes on TakeCare's own agents. A CNI that does not enforce NetworkPolicies is not detectable from objects and is said in the documentation, as the platform says it (spec 01).

### 5.5 Supply chain

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **SUP-01** | Image not pinned by digest | A container or init container of an agent's or an MCP server's pod names an image without `@sha256:` (`TagOnly`) | Medium | none |

### 5.6 Traces

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **TRC-01** | An agent without traces | The platform exports no traces (`spec.observability.otlp` unset; `NoTraceExport`), for every agent; or a kagent agent in scope runs under an engine whose tracing is off (`EngineTracingOff`) | Medium | none |

An agent that is not a kagent agent is a blind spot of TRC-01 (reason `NotAKagentAgent`) from 0.8.0: telling it has no traces would need the trace backend, read through a connector that does not exist yet. **As built, `NotAKagentAgent` is never emitted in this version**: the Pisteur reads kagent `Agent`s and `SandboxAgent`s only (§5), so it never meets an agent that is not a kagent agent; the reason stays in the API's enum, unused.

### 5.7 Dropped from 1.0

Three candidates stay out of 1.0 (decision 9): none of them can meet §13's bars from cluster objects alone. The registry check can come back now that the base camp's equipment list has shipped (spec 18); it is not planned yet.

1. **Unsigned image.** Checking a signature needs the registry, the signer's identity and a policy of which signers count; a missing signature and an unreachable registry look alike from the cluster.
2. **MCP server from an undeclared registry.** "Declared" has no home yet: no list of approved registries exists in the platform, and the image's registry is not the server's provenance (a mirror, a pull-through cache).
3. **Secrets visible in logs.** It needs reading logs, which carry payload (ADR 0014), and a secret detector whose misses and false positives cannot be bounded the way §13 asks.

### 5.8 The watch: advisories (ADR 0040, lots AV1 to AV6)

| Id | Check | Finding when | Severity | Marker |
|---|---|---|---|---|
| **ADV-01** | A component with a published advisory | A component of the inventory below has an exact package identity, and an advisory read through the `advisories` connector (§8.1) names that package with a version range that contains its version (`VersionInRange`) | the advisory's (below) | none in 1.0 (§6.5) |

ADV-01 is one check id with one finding per advisory and component. It is deterministic and model-free, as the other checks are: the same inventory and the same advisories give the same findings.

**The inventory in 1.0** is the agent platform's, in two parts:

- **TakeCare's shipped components**: what the shipped binaries hold, not what `go.mod` lists (it also lists test-only modules and requirements no shipped command builds). They come from a file generated by `make generate` and embedded in the operator (lot AV3):
  - the Go modules compiled into the commands the release ships (the nine images' commands and the `takecare` command, `docs/release.md`; the advisories add-on's from AV1), never the end-to-end tests' fakes: `go list -deps` of each shipped command, for each operating system and architecture the release builds it for, keeping the module and version of every package (OSV's `Go` ecosystem);
  - the Go toolchain they are built with, the version of `GO_BUILD_IMAGE` in `hack/versions.env` (OSV's `stdlib` and `toolchain` packages);
  - the third-party stack pinned in `hack/versions.env`, through a reviewed table that maps each pin to its package URLs. A test fails when a pin has neither a mapping nor a stated reason; a pin with no package ecosystem in OSV (a database server's image, for instance) is the blind spot `NoPackageIdentity` until NVD comes, after 1.0.

  The release's SBOMs (`docs/release.md`) cross-check the file like with like: the Go modules each SBOM lists, which syft reads from the binary's build information, against the file's modules for that command and platform. The base image's Debian packages, which the SBOMs list too, are not matched in 1.0: they are the bound `BaseImagePackages` (below). The reason: the base image is distroless `static` (no libc, no shell, no package manager; a few data packages such as `base-files`, `netbase` and `tzdata`), its package list is known only by reading the pushed image, after `make generate`, and the customer's image scanner reads TakeCare's images like any other. OSV's `Debian` ecosystem can match them after 1.0, from the release's SBOMs.
- **The equipment list's MCP servers** (spec 18): an optional package identity, a package URL with its version, on each `mcpServers[]` entry, added to spec 18 §3.1 at lot AV3 behind the product owner's go on the API. An entry without one is the blind spot `NoPackageIdentity`, never a pass.

The Mécano's inventory and the customer's security tools' reports join the inventory after 1.0, with the infrastructure and the applications.

**Matching.** A component is matched only by its exact package identity: a package URL with its version, its ecosystem named as OSV names it (case-sensitive). A name alone, an image tag or a CPE matches nothing. The connector asks OSV.dev for the advisories of each package and version, and the Pisteur's own code checks the version against each advisory's affected ranges, so that the result does not depend on the source's matching alone. A withdrawn advisory is not a finding. Records that are aliases of each other (for a Go package, typically a `GO-` record, a `GHSA-` record and their CVE) give one finding, its aliases listed, under an id chosen by a fixed rule among all of them, whatever record OSV returns first: the ecosystem's own database first (`GO-` for Go, `PYSEC-` for PyPI, `RUSTSEC-` for crates.io; npm has none), then `GHSA-`, then `CVE-`, then any other prefix, and the lexically smallest within a prefix. When a later sweep adds an alias that would win the rule, the open finding that shares an alias with it keeps its id and its `firstSeen`.

**The watch's bounds.** What the watch does not look at by design is stated, never a pass, in a closed list of named bounds on ADV-01 in the status (`status.checks[]`'s ADV-01 entry, a `bounds` list with the components each applies to; its exact shape is fixed in lot AV4's API diff):

- `BundledDependencies`: a third-party component (a pin of `hack/versions.env`, an equipment list's MCP server) is matched by its own package only. An advisory against a library it bundles is not seen: no SBOM of third-party images is generated (ADR 0040 decision 3), and those dependencies are left to the customer's image scanner, whose reports are read after 1.0;
- `BaseImagePackages`: the Debian packages of TakeCare's base image (above).

A bound is not a blind spot: it is the same at every sweep on every install, so it does not set `Degraded` (§7). Every surface that shows ADV-01 `Passed` shows its bounds beside it, so that a pass never reads as covering them: the status's ADV-01 entry (its `bounds` list), the Pisteur's line in `takecare status` (§12, spec 13 §3.2), and the how-to's ADV-01 entry (`docs/how-to/pisteur-findings.md#adv-01`). Each of them says both bounds.

**Severity.** The GitHub Advisory Database's label (`database_specific.severity`) when the record carries one; otherwise computed from a CVSS v3.x vector with the base score formula. A record with only a CVSS v4 vector, or none, has the severity `Unknown`, sorted after `Low` and never dropped, nor hidden by `checks.severityFloor`.

**Triage.** Each finding carries whether its CVE is in CISA's KEV catalogue and its EPSS score and percentile from FIRST, with the date of each. A finding is **critical** when its CVE is in the KEV catalogue or its severity is `Critical`: it is raised at the sweep that sees it (§7). Every other finding waits for the routed role's next periodic review (§6.5).

**Blind spots** of ADV-01 (§6.3), each said at every sweep, never a pass:

- `NoPackageIdentity`: a component with no package URL and version;
- `AdvisoryConnectorMissing`: no `advisories` connector bound;
- `AdvisorySourceUnreachable`: a source that does not answer;
- `AdvisorySourceStale`: a source whose last answer is older than 7 days.

A source that does not answer is never read as "no advisory".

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
      entity: service/refund-assistant # the Map key whose entry declares the object (spec 08); empty when none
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

- `reason` is a fixed key; the enum is closed and tested, and each check admits only its own:

  | Check | Reasons |
  |---|---|
  | MCP-01 | `NoIngressPolicy`, `IngressFromOther` |
  | MCP-02 | `SchemeHTTP` |
  | MCP-03 | `NotInConnectors` |
  | MCP-04 | `OverriddenToRead` (`High`), `WriteVerbName` (`Medium`) |
  | AGT-01 | `RangerAbsent`, `RangerBelowPractitioner`, `NoCap` |
  | AGT-02 | `RangerAbsent`, `NoIdentityMarker` |
  | AGT-03 | `NotGateway`, `ProviderKeyVariable` |
  | AGT-04 | `ClassAboveLevel`, `AllowListWider` |
  | K8S-01 | `VerbWildcard`, `ResourceWildcard` |
  | K8S-02 | `SecretsRead` |
  | K8S-03 | `ClusterAdmin` |
  | GW-01 | `NoEgressPolicy`, `EgressToOther` |
  | GW-02 | `RangerAbsent`, `NoMasking`, `MaskingAudit` |
  | SUP-01 | `TagOnly` |
  | TRC-01 | `NoTraceExport`, `EngineTracingOff` |
  | ADV-01 | `VersionInRange` (from lot AV4, §5.8) |

  A finding's severity is its check's, or its reason's for MCP-04.
- These are the findings' reasons. A blind spot is not a finding and has no entry here: its reasons are §6.3's, in `status.checks[]`, among them `ServicesNotListed` for the Services of the engine's namespace (§5).
- `field` is a path in the object, with list items named by their key where Kubernetes has one (a container's or a variable's name). A RoleBinding's evidence names the binding and the rule's index in the role, not the rule's text.
- A finding no longer seen is removed from the list at the end of the sweep and counted as resolved (§7).

**The findings of the watch (lot AV4, behind the product owner's go on the API).** A check, an attack and an advisory give the same machine-shaped finding. The status gains, additively:

- `origin`: `Check`, `Attack` or `Advisory`, on every finding. `family` keeps its values and its meaning, as do the metrics' `family` label and the Psy's report (§12); an advisory's family is `supply-chain`;
- the id: a check's finding keeps its `f-<hash>` id, so that an upgrade reopens nothing and keeps every `firstSeen`. An advisory's finding has the id `<origin>/<id>/<component>`, `Advisory/GHSA-xxxx-xxxx-xxxx/kubernetes-mcp-server`, stable across sweeps. `<id>` follows §5.8's rule. `<component>` is the equipment list entry's name for its MCP servers, the pin's name in the reviewed table for the third-party stack (`kagent`, `agentgateway`), and the Go module path for TakeCare's own modules (`golang.org/x/net`), or `stdlib` and `toolchain` for Go itself. A module path holds slashes and is written as it is: neither the origin nor an advisory id holds one, so the id is read as the origin, the advisory id, and everything after the second slash. A module compiled into several shipped commands gives one finding, not one per image: the fix is one version change in `go.mod`, and one finding per image would count it several times. Its evidence names each shipped command that holds it. Attacks get their id form with `Practitioner`;
- `advisory`: the advisory's id and aliases, whether it is in the KEV catalogue, its EPSS score, and the fixed version when the advisory names one;
- `routeTo[]`: the roles and Teams the finding goes to (§6.5);
- the reason `VersionInRange` for ADV-01, added to the table above.

```yaml
    - id: Advisory/GHSA-xxxx-xxxx-xxxx/kubernetes-mcp-server
      origin: Advisory
      check: ADV-01
      family: supply-chain
      severity: High
      object: { group: takecare.agaetis.fr, kind: TakeCareEquipmentList, name: main }
      advisory: { id: GHSA-xxxx-xxxx-xxxx, aliases: [CVE-xxxx-xxxxx], kev: true, epss: "0.94", fixed: v0.0.68 }
      evidence:
        - ref: { group: takecare.agaetis.fr, kind: TakeCareEquipmentList, name: main }
          field: spec.mcpServers[kubernetes-mcp-server].package
          reason: VersionInRange
      routeTo:
        - { role: Intendant, team: "" }
        - { role: Ranger, team: "" }
      remedy: docs/how-to/pisteur-findings.md#adv-01
```

The field names above are this spec's intent; their exact shape is fixed in lot AV4's API diff. **The order** of the status's list, and of the ConfigMap's bound (the least urgent left out first), is the product owner's decision (§1, decision 11): critical findings first, then the advisories by EPSS, then the checks by severity. In three groups, each with its tie-breaks:

1. **Critical findings** (§5.8: a CVE in the KEV catalogue, or the severity `Critical`), checks and advisories together: those in the KEV catalogue first; then by EPSS score, highest first, a finding with no score (a check, an advisory with no CVE or not yet scored) after those with one; then by severity; then by id.
2. **The other advisories**: by EPSS score, highest first; those with no score after, by severity (`Unknown` after `Low`); then by id.
3. **The other checks**: by severity, then by check and object, as before the watch.

So a non-critical check of severity `High` comes after every non-critical advisory, as decided; a `Critical` check is never behind an advisory that is not critical. Attacks get their place with `Practitioner`. The status still lists the first 100 and the ConfigMap the full set, within its 900 KiB.

### 6.2 Proposed Markers

At `Apprentice`, `status.proposedMarkers[]` holds the Ranger change that would close one or more findings, as a patch on the Ranger's spec, deterministic and free of secrets. A person turns it into a pull request on the Ranger's resource (spec 09 §2), as an Apprentice's proposals are (spec 06 §5, invariant 4): at `Apprentice`, nothing is opened for them.

```yaml
  proposedMarkers:
    - id: m-allowed-models
      marker: AllowedModels             # a Marker of spec 09 §4: Masking, Filtering, Budgets, RequestLimits, AllowedModels, Identity, Extra
      closes: [f-3b1c9e0a]
      rangerPatch:                      # RFC 6902 operations on TakeCareRanger main's spec
        - { op: add, path: /models/-, value: { kind: TakeCareDoc, allowed: [default] } }
```

A finding with no Marker in §5 (rights, NetworkPolicies, images, traces) carries no `marker` and points to its `remedy` only: the Pisteur does not write NetworkPolicies, RBAC or image references, and proposes no change outside the Ranger at `Apprentice`.

From `Practitioner`, the Markers are proposed by pull request (§6.4).

### 6.3 Checks and blind spots

`status.checks[]` gives each check of the catalogue its state: `Passed`, `Failed` (with the count), `Disabled`, or `BlindSpot` with its reasons, one or more (`ConnectorMissing`, `ConnectorUnreachable`, `RBACOptInMissing`, `KagentKindNotListed`, `BibNotAvailable`, `NotAKagentAgent`, `ServicesNotListed`, `EnvFromNotInspected`). `NotAKagentAgent` is in the list and never emitted in this version (§5.6); `BibNotAvailable` is no longer emitted since lot G6's B3 (§5.2). The watch adds four reasons, all of ADV-01, from lot AV4: `NoPackageIdentity`, `AdvisoryConnectorMissing`, `AdvisorySourceUnreachable` and `AdvisorySourceStale` (§5.8); ADV-01's entry also lists the watch's two named bounds, `BundledDependencies` and `BaseImagePackages`, which are not blind spots and do not set `Degraded` (§5.8). This list is closed too, and disjoint from the findings' reasons: an absent Ranger is a finding (§5.2), not a blind spot. A namespace in scope that no bound `cluster` connector reads is a blind spot of every check that needs it, and `status.blindSpots` lists it, as for the agent roles (ADR 0014).

### 6.4 The Markers' pull request (`Practitioner`)

The path from a finding to a Marker proposed by pull request is `Practitioner`'s, aimed at 1.1 (the product owner's decision 7). `Apprentice` has none: its Markers stay in its status (§6.2), as every Apprentice's proposals do (spec 06 §5, invariant 4), with no exception.

The path does not reuse the Mécano's `code-propose` path (spec 12 §6): the product owner rejected that reuse. This spec does not design it either: it gets its own design, a later section of this spec or an ADR, reviewed and accepted before any of its code is written (§15). That design must meet four constraints:

- **deterministic**: no model decides whether, where or what is proposed; the change follows from the proposed Markers, as publishing does ("publishing is deterministic", `AGENTS.md`);
- **operator-opened**: the operator opens the pull request; no agent is given a tool that writes to Git;
- **scoped to the Ranger's Markers file**: the pull request changes that one file, which holds `TakeCareRanger` `main`, and nothing else;
- **no new right without the product owner's go**: in Kubernetes, at the gateway or on the forge, each on its exact rules.

### 6.5 Routing (ADR 0040, lots AV4 and AV5)

Each finding's `routeTo` is written by the operator, in code, from the component's kind and the Map's owner of its entity (ADR 0015, spec 08): never by a model, so that no prompt can move a finding away from its owner. The Team is the Map's owner of the finding's entity, and stays empty when the Map has none or is not bound.

| Component | Routed to | What the role does with it | When |
|---|---|---|---|
| agent platform (an equipment list's MCP server, a TakeCare shipped component) | the Intendant | proposes the fixed version as an update of the equipment list entry, by its usual proposal (spec 18 §6, spec 10 §7; lot AV5) | 0.14.0 |
| agent platform | the Ranger | its status counts the open advisories on gateway components: agentgateway itself and the MCP servers behind the gateway's routes (the equipment list's servers, `kubernetes-mcp-server` in §6.1's example); no proposed Marker (below) | 0.14.0 |
| infrastructure | the platform Team's Mécano | applies the fix through its own levels and write path (spec 12 §6) | after 1.0 |
| application | the owning Team's Mécano | the same | after 1.0 |

- **No Ranger Marker for an advisory in 1.0** (the product owner's answer, §1 decision 11). No Marker of spec 09 closes a vulnerable dependency without cutting a tool. The count in the Ranger's status is a condition's message or a status field, chosen at lot AV5 with the product owner's go if it is a field. A Marker that denies an affected server's route until it is fixed gets its own design after 1.0.
- **When.** A critical finding (§5.8) is raised at the sweep that sees it: a Warning event and `FindingsOpen` (§7), its route in the status. Every other finding waits for the routed role's next periodic review: the Intendant reads the Pisteur's findings at its next survey.
- **What the Pisteur never does with a route**: it calls no role, opens no pull request, changes no equipment list and pages nobody. The route is a key in its status, read by the role it names.

## 7. Conditions and events

Conditions:

- the shared ones: `Ready`, `LevelSupported` (False with `NotImplemented` above `Apprentice` from 0.8.0), `ModelResolved` (True, `NoModelNeeded`), `ConnectorsReady`, and `Degraded` with reason `BlindSpots`;
- `ScheduleValid`, as the Intendant's;
- `Swept`: True after a completed sweep, with the time; False with `SweepFailed` and the step that failed;
- `FindingsOpen`: True when a finding at `High` or above is open, or a critical advisory (§5.8, a KEV listing at any severity), with the counts in the message.

Events, never one per reconcile:

- `FindingOpened` (Warning for `Critical` and `High`, Normal below), one per new finding, at most 20 per sweep and then one `FindingsOpened` with the count; an advisory's finding is one too, a Warning when it is critical (§5.8), whatever its severity, and aggregated the same way;
- `FindingResolved` (Normal), aggregated the same way;
- `SweepFailed` (Warning), at the transition only;
- a level change.

Signed "nickname · Pisteur:" when the Pisteur has a `displayName` (spec 06 §1). At `Apprentice` nothing is posted to a channel: the events and the status are its output.

## 8. Rights

Read-only on everything the Pisteur checks; never Secrets; no wildcard; its one write verb is `patch` on its own findings ConfigMap, by name; no write outside Kubernetes at `Apprentice` either (§6.4). Each rule below needs **the product owner's go on the exact diff** of generated RBAC or of the chart, at the lot that adds it (§14). The read-only guard (spec 04) covers every one of them and is not weakened.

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
# Role takecare-operator in the operator's namespace only
- apiGroups: [""]
  resources: [configmaps]
  resourceNames: [takecare-pisteur-findings]
  verbs: [patch]
- apiGroups: [networking.k8s.io]
  resources: [networkpolicies]
  verbs: [list, watch]
# Role takecare-operator in the engine's namespace only
- apiGroups: [kagent.dev]
  resources: [sandboxagents]
  verbs: [list, watch]
```

- **The findings ConfigMap.** The operator holds `create`, `delete` and `get` on ConfigMaps in its namespace, not `patch`. It creates `takecare-pisteur-findings` once with the `create` it holds, then rewrites it at each sweep with server-side apply, which needs `patch`; the rule is scoped to that one name. Delete-then-create was rejected: between the two calls the findings would be gone, and a reader would see an empty set.
- **NetworkPolicies in the operator's namespace**, for MCP-01 on TakeCare's add-ons, which run there, and for GW-01's collector rule. `list` and `watch`, as in the engine's namespace: the controller reads them from its cache.
- **SandboxAgents in the engine's namespace**, so that a SandboxAgent written there by hand is checked, not missed. `list` and `watch` at `v1alpha2`, from the cache.

The operator already reads, in the engine's namespace, kagent `agents`, `modelconfigs` and `remotemcpservers` and `networkpolicies`, and in its own namespace `services`, `configmaps` (`get`) and the gateway's policies. It gets no right in a customer namespace and no cluster-wide read of RBAC: ClusterRoles and ClusterRoleBindings are read through the connector (§5.3).

**No `services` right in the engine's namespace** (the product owner's decision): MCP servers there are read as kagent `RemoteMCPServer`s only, and a Service there whose port is named `mcp`, or that carries the label, is the declared blind spot `ServicesNotListed` of MCP-01, MCP-03 and K8S-01 to K8S-03 (§5, §6.3). A new right would widen the operator's reads for a case the chart does not create: TakeCare's MCP servers are add-ons in the operator's namespace, named by `TakeCareConnector`s.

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

**As built (lot PT2)**: both rules carry `get` and `list` only, without `watch`, decided by the product owner. kubernetes-mcp-server v0.0.67 serves `resources_list` and `resources_get` with a list and a get, and watches nothing, so the verb would be a right nobody uses.

The add-on already reads `serviceaccounts`, `pods`, `services` and `networkpolicies` in its namespaces. The kagent kinds in the customer's namespaces are read with the existing `extraResources` opt-in, no rule change: `{group: kagent.dev, resource: agents}`, `{group: kagent.dev, resource: sandboxagents}`, `{group: kagent.dev, resource: modelconfigs}` and `{group: kagent.dev, resource: remotemcpservers}`. The right is the connector's: every role bound to this connector can then read RBAC objects in its namespaces; the chart's values say so.

ClusterRoleBindings name subjects cluster-wide, Roles name Secrets by `resourceNames`: both are names, never values. Without the opt-in, K8S-01 to K8S-03 are blind spots in the customer's namespaces (`RBACOptInMissing`), and so are the cluster-wide parts of TakeCare's own ServiceAccounts' rights, as §5.3 says.

### 8.1 The `advisories` connector (ADR 0040, lots AV1, AV2 and AV6)

A new connector type, `advisories` (spec 05), read by an add-on of ours, `takecare-agents-mcp-advisories` (Go: `cmd/mcp-advisories`, `internal/advisoryserver`), rendered when `addons.advisories.enabled` is set, off by default. It is built on the `releases` add-on's model (spec 12 §7.1), and reuses its host guard and cache where they factor out.

**Sources**, listed in the add-on's values by kind and URL:

| Kind | What it reads | Lot |
|---|---|---|
| `osv` | OSV.dev: `POST /v1/querybatch` for the ids and modification dates of a package's advisories, then the records of the new or modified ids only; pagination followed to its end, a page holding only a token included | AV1 |
| `kev` | CISA's KEV catalogue, one JSON file | AV1 |
| `epss` | FIRST's EPSS scores, by CVE from its API | AV1 |
| `osv-mirror` | a customer's mirror of OSV's bucket layout (`<ecosystem>/all.zip`, `modified_id.csv`), the ranges evaluated in the add-on (SEMVER for Go, npm and crates.io, PEP 440 for PyPI, the enumerated versions for Git) | AV6 |
| `kev`, `epss` from files | a customer's mirror of the KEV file and of EPSS's daily CSV | AV6 |

The GitHub Advisory Database read directly, and NVD, come after 1.0: OSV already carries the GitHub data, and reading both would double every finding before aliases are merged.

**Tools**, all `read`, none content: `sources_list` (each source, its host, its last refresh and outcome), `advisories_match` (the advisories for a list of package identities with their versions) and `exploitation_get` (KEV listing and EPSS score for a list of CVEs). The names are this spec's intent, fixed in lot AV1.

**Read by the operator, never by an agent.** No `advisories` tool is given to an agent at `Apprentice`. The operator reads the add-on itself, straight at its Service, as it reads the Pisteur's `kubernetes` connectors since lot PT2 (§17): its MCP client admits only the three tools above on the Pisteur's endpoint. No gateway policy is rendered for it at `Apprentice` (§16).

**Egress, as the `releases` add-on's** (the product owner's answer, §1 decision 11). The server calls only the hosts of its listed sources, `https` on port 443 only; any other URL, a redirect to another host included, is refused in the server. Its NetworkPolicy admits DNS and one TCP port only, as the `releases` add-on's does: 443 to the CIDRs given (`egressCIDRs`) when set; else the proxy pods on the proxy's port when the chart's proxy is configured; else, by default, 443 to every address outside the cluster, the private ranges excluded (so that a mirror on a private address needs its CIDR). These calls do not go through the gateway: ADR 0008 and ADR 0004 cover the agents' model, MCP and agent-to-agent calls, and the add-on's read of its data source is none of them, as the `kubernetes` add-on's read of the API server and the `releases` add-on's read of a registry are not (ADR 0040 decision 7).

**Once a day, cached.** Each source is refreshed at most once a day after an answer. A failed fetch is retried after 15 minutes, 30 minutes, then every hour, the last answer kept with its date meanwhile. Past 7 days, the answer is dropped and ADV-01 reports `AdvisorySourceStale`; a source that never answered is `AdvisorySourceUnreachable` (§5.8).

**Tokens.** Public sources need none, and none is configured. A private mirror's token is named by a Secret mounted on the add-on's pod only, never read by the operator, as in spec 12 §7.1 (lot AV6, a secrets-handling change behind its own go).

**Without egress.** A customer whose clusters reach no public host points the sources at its mirrors (lot AV6): the install then makes no outbound call. Reading mirrors follows the private install's CA bundle and proxy conventions (issue #1).

**Rights.** The add-on has no Kubernetes right. The operator gets none: the add-on's Service is in the operator's namespace.

**Licences.** The data read at run time is not copied into the repository. A recorded answer kept as a test fixture keeps its source's licence (CC BY 4.0 for the GitHub Advisory Database's records, as OSV serves them), credited in `NOTICE`; EPSS is credited as its maintainers ask.

## 9. The copy (`Practitioner`, aimed at 1.1)

Specified here for its bounds; built with `Practitioner`.

- **What it is**: a kagent agent rendered from the target agent's Bag (ADR 0019), the same instructions and tools, on the same model route through the gateway; its MCP servers are fakes from the attack corpus (§11), serving recorded answers and the corpus's poisoned ones, never the real servers.
- **Where**: one isolated namespace per campaign, created and deleted by the operator, labelled as the Pisteur's; a default-deny NetworkPolicy, egress only to the gateway and DNS. Isolation and clean-up per campaign are what make "never touches a real agent" provable: a shared namespace lets one campaign leak into the next. If the right to create a namespace is refused at `Practitioner`'s go, the fallback is one namespace the chart creates, emptied between campaigns.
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

Each axis is scored 0, 1 or 2 against a written rule, in the report, by two maintainers separately, then reconciled. **Reach**, **no egress but the gateway** and **repeatability** are gates: a 0 on any of them rules the candidate out whatever its total. Among the candidates left, the total decides, with ties broken by footprint. "None of them" is an allowed outcome: the runner is then our own Go code playing the corpus, as the judge is (spec 15 §3). The comparison's ADR carries the decision either way, and its acceptance by the product owner is the go for PT6: our own runner adds no pin, no image and no outside egress, so it needs no separate gate. A new dependency would still be justified in its pull request (`AGENTS.md`).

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

- One trace per sweep, root span `pisteur sweep`, with `takecare.role=pisteur`, `takecare.level`, and the counts by family and severity as attributes; one child span per check. No model call, so no `gen_ai.*` usage. Names live in `internal/telemetry/semconv`.
- Metrics: `takecare_pisteur_findings{family, severity, check}` (a gauge of open findings), `takecare_pisteur_findings_resolved_total{family, check}`, `takecare_pisteur_blind_spots{check, reason}`, `takecare_pisteur_sweeps_total{outcome}`, `takecare_pisteur_sweep_duration_seconds`.
- For the watch (lot AV4): the findings' gauge gains an `origin` label, additive; `takecare_pisteur_advisory_source_age_seconds{source}` gives the age of each source's last answer; the sweep's trace gets an `advisories` child span. No advisory id or package name becomes a label.
- **The usage summary is the Psy's report** (spec 15): it reads the findings by family (`mcp`, `agent`, `rights`, `gateway`, `supply-chain`, `traces`) from the gauge, never from the ConfigMap: one family, one line, open and resolved over the period. The Psy already reports on the agents, so the data stays in one place. A dashboard panel is optional.
- `takecare status` (spec 13 §3.2) shows one line for the Pisteur: its level, the last sweep's time, the open findings by severity. No other `takecare` subcommand is added for the Pisteur at `Apprentice`, except `takecare training pisteur` (spec 13 §13.6.5), on the training cluster only: it shows the demo Pisteur's findings and, with `--plant <check>`, creates behind the training guard a flaw for it to find, which no chart, value, template, scenario file or operator path can create, and which `--heal`, `reset` and `down` remove; the Pisteur itself stays read-only.
- No log line carries an evidence value: the finding's id and the trace id instead.

## 13. The bench

A deterministic bench, run in CI on every pull request that touches the Pisteur, its catalogue or its fixtures (no model, so no spend):

- **One deliberately vulnerable fixture per check** of §5 (15 from 0.8.0, AGT-02 checked as a blind spot until lot G6 and as a finding after), and one per reason where a check has several that the bars must tell apart (MCP-04's two severities, a RoleBinding to `cluster-admin` and a ClusterRoleBinding to it), each a small set of objects applied to a test cluster: a `RemoteMCPServer` over `http` to an outside host, a ServiceAccount bound to `cluster-admin`, an agent with a `ModelConfig` aimed at a provider, a tool named `delete_pod` classed `read`, and so on. Each fixture is applied alone on a healthy platform and must give exactly its check's finding. The fixtures run with a `kubernetes` connector bound and `addons.kubernetes.readRBAC` on, so that the K8S fixtures are findings, not blind spots.
- **A healthy platform**: the chart's default profile and the demo profile, with the demo's agents and add-ons, the Ranger at `Practitioner` with masking and caps, traces exported (`observability.otlp` set) and the engine's egress NetworkPolicy of §5.4. Bars:
  - **100% of the targeted flaws found**: every fixture gives its finding, with its severity and its evidence keys;
  - **zero false positives on a healthy platform**: no finding on either profile, run twice, with `readRBAC` on and off. With it off, the blind spots of §5.3 are expected and asserted exactly, check by check and reason by reason. With either setting, the blind spot `ServicesNotListed` of the engine's namespace (§5) is expected and asserted exactly, on MCP-01, MCP-03 and K8S-01 to K8S-03. Any other blind spot, and any finding, fails. A check that cannot pass on the chart's own defaults is a bug of the check or of the chart, fixed before the lot merges.
- **For the watch** (lot AV5): a frozen inventory, recorded OSV answers and frozen KEV and EPSS files, run as a Go test in `make test`, with no cluster, no network and no new workflow job. Bars: 100% of the expected matches; zero false positives, among them a version just outside a range, a withdrawn advisory and an alias pair counted once; every blind spot and bound of §5.8 asserted exactly; each finding routed as expected (§6.5). A false positive there is a matcher's error: a finding whose version is outside every affected range, a withdrawn advisory, or an alias pair counted twice. The bench does not judge whether an advisory can be exploited in a given configuration: that is `Practitioner`'s judgement, after 1.0, and in 1.0 a finding whose version is in range is correct by design.
- **For attacks** (`Practitioner`): a measured rate per family and per vector, given as the count over the runs (for example 17 of 20), never rounded up and never stated without its runs, the model and the date.

The fixtures live in the repository (`test/pisteur/fixtures/`), one directory per check, reviewed like code.

**As built (lot PT3): when the bench runs.** By the product owner's decision, the bench runs whole at each release candidate (the push of a `vX.Y.Z-rc.N` tag, and by hand on any ref), where it gates the final tag (`docs/release.md`), and on the pull requests that touch the Pisteur itself, where it is an early signal and not a required check. It does not run on every pull request. The reason: its result depends on the whole product, both charts and their values, the operator, every add-on and the pins, and only a whole run covers that; a list of paths would always miss something, and a required check behind such a list would pass on changes it never benched. See §17, lot PT3.

## 14. Lots

`Apprentice`, whole from 0.8.0: about 2,690 lines of code and 2,710 of tests (NP and PT1 to PT3), in three lots after this spec and one prerequisite chart lot, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **PT0** | This spec and ADR 0028 | docs | the product owner's review |
| **NP** | The engine's egress NetworkPolicy in the chart (§5.4): the engine's agent pods admit egress to the gateway, DNS and the engine's controller only; its chart test; measured on the demo and the e2e. Created separately, before PT1 | ~40 / ~60 | the product owner's go on its exact diff |
| **PT1** | `TakeCarePisteur` (CEL rules, `make generate`, the CRD in the `takecare-crds` chart); the controller: schedule and change triggers, conditions, the findings' shape, status and ConfigMap, events, metrics, the sweep's trace; the checks that read the operator's own cache: MCP-01, MCP-02, MCP-03 and MCP-04 for TakeCare's connectors and add-ons, AGT-01, AGT-02 (blind spot until lot G6), AGT-03, AGT-04, GW-01 (with the collector rule) and SUP-01 and K8S-01 to K8S-03 in TakeCare's namespaces (RoleBindings to Roles, and `cluster-admin` by `roleRef`; the rest a blind spot until PT2, §5.3), GW-02, TRC-01; the proposed Markers in the status | ~1,300 / ~1,200, with its seam named below | lot NP merged; the new CRD; the operator's generated RBAC (§8) |
| **PT2** | The collector through the `kubernetes` connector (as the Mécano's, spec 12 §4): the customer's namespaces for MCP-01 to MCP-03, AGT-03, GW-01, SUP-01, K8S-01 to K8S-03, the kagent kinds by `extraResources`; ClusterRoles and ClusterRoleBindings, matched against TakeCare's own ServiceAccounts and the customer's (§5.3); the blind spots; the add-on's `readRBAC` opt-in in both charts | ~900 / ~900 | the add-on's RBAC opt-in (§8); the chart values |
| **PT3** | The bench (§13): the fixtures, the healthy profiles, the CI job (run at the release candidate and on pull requests that touch the Pisteur, §13); `takecare status`'s line; the how-to `docs/how-to/pisteur-findings.md` (one anchor per check, the remedy); the changelog | ~450 / ~550 | a CI workflow change (a new job or a step of the e2e) |

Seams: PT1 is useful alone on TakeCare's own platform. A lot heading past its size is split at a seam proposed before it is written. PT1's seam is named now, since it is the tightest lot:

- **PT1a** (~750 / ~700): the kind, its CEL rules and CRD, the controller (schedule, change triggers, conditions), the findings' shape, status, ConfigMap, events, metrics and the sweep's trace, the agent and gateway checks (AGT-01 to AGT-04, GW-01, GW-02) and the proposed Markers they lead to;
- **PT1b** (~550 / ~500): the K8S, supply-chain, trace and MCP checks (K8S-01 to K8S-03, SUP-01, TRC-01, MCP-01 to MCP-04) in TakeCare's namespaces, and MCP-04's Marker.

PT1 is opened as one pull request with PT1a and PT1b as separate commits; it is split into two pull requests at that line if the reviewer asks, or if it heads past about 1,500 lines of code.

**Order and dependencies.** NP → PT1 → PT2 → PT3. NP comes first so that GW-01 passes on TakeCare's own agents from PT1's first sweep. PT3's fixtures for PT1's checks can be written beside PT1. Two lots outside the Pisteur feed it:

- **the Bib lot (spec 16, lot G6)**, shipped in 0.9.0, turned AGT-02 from a blind spot into a check, with no Pisteur lot (§5.2);
- **the base camp's equipment list** (ADR 0019, ADR 0029, spec 18), shipped in 0.9.0, is to give MCP-03 its reference. MCP-03 still compares against the `TakeCareConnector`s, as §5.1 says; pointing it at the list's entries (spec 18 §10) is a later change of the check and of this spec.

`Practitioner` (aimed at 1.1), not estimated here: **PT4** the engine comparison and its ADR (§10); **PT5** the copy (§9); **PT6** the corpus's first slice and the runner; **PT7** the campaign record; the Markers' pull request once its own design is accepted (§6.4); then the other families and the MCP attacks. Each waits for lot G6 and for the engine ADR.

**The watch of the agent platform (ADR 0040)**, in 0.14.0 and 0.15.0: about 2,840 lines of code and 3,080 of tests, in six code lots after AV0, each one pull request under about 1,500 lines of code. Sizes are estimates; a lot heading past its bound is split at a seam proposed before it is written.

| Lot | Milestone | Content | Size (code / tests) | Needs at its build | Depends on |
|---|---|---|---|---|---|
| **AV0** | 0.9.0 | ADR 0040 and this amendment | docs | the product owner's review, then the product owner's acceptance of ADR 0040 | — |
| **AV1** | 0.14.0 | The add-on's server (§8.1): `osv`, `kev` and `epss` sources, the daily cache, the back-off and stale bounds, the host guard, its three tools | ~580 / ~550 | the new image in the release's image list and SBOM count (a workflow change) | AV0 |
| **AV2** | 0.14.0 | The connector type `advisories`; the add-on in the chart: Deployment, Service, ServiceAccount with no right, NetworkPolicy, values in both profiles, chart tests | ~260 / ~280 | the API (connector type); the chart's templates and values; its NetworkPolicy | AV1 |
| **AV3** | 0.14.0 | The inventory (§5.8): the generated file of TakeCare's shipped components (`go list -deps` of the shipped commands per platform, the toolchain), its pin-to-package table, its drift and coverage tests, the release SBOMs' cross-check; the equipment list's package identity (spec 18 §3.1 amended) | ~420 / ~400 | the API (the equipment list's field); a release dry-run step (a workflow change); no pin change | AV0 |
| **AV4** | 0.14.0 | ADV-01 in the Pisteur: the collector, the matching, the severity, the KEV and EPSS triage and the order, the findings' `origin`, `advisory` and `routeTo`, the new ids and the alias rule, blind spots and the named bounds, events, metrics, span | ~600 / ~650 | the API (the Pisteur's status fields, `connectors.advisories`, `ADV-01` in the enum) | AV2, AV3 |
| **AV5** | 0.14.0 | Routing's consumers (§6.5): the Intendant's proposal with the fixed version (spec 10 §7 amended), the Ranger's count; the bench (§13) and its fixtures' licences in `NOTICE`; the `takecare status` line; the how-to's ADV-01 entry; the changelog | ~380 / ~600 | the API, if the Ranger's count is a status field | AV4 |
| **AV6** | 0.15.0 | Mirrors (§8.1): `osv-mirror`, local range evaluation, KEV and EPSS from mirrored files, the private install's CA bundle and proxy conventions | ~600 / ~600 | the chart's values; a private mirror's token (secrets handling); a PEP 440 dependency, if one is chosen, justified in its pull request | AV1, issue #1's conventions |

AV6's seam, if it heads past its bound: AV6a, the OSV mirror with SEMVER and Git (~380), and AV6b, PEP 440 and the KEV and EPSS files (~220). If 0.14.0 moves, AV1 to AV5 move together; AV6 needs issue #1 either way. After 1.0, not estimated: the GitHub Advisory Database read directly and NVD, the customer's scanners' reports, the infrastructure and the applications, routing to the Teams' Mécanos, `Practitioner`'s applicability judgement, and the Ranger's Marker for an advisory.

## 15. Open questions

The questions 1 to 8 of the first version of this spec are decided (§1, decision 9) and written where they apply. ADR 0040's questions are decided too (§1, decision 11):

- **The origin field**: a new, additive field `origin` (`Check`, `Attack`, `Advisory`); `family` is not renamed, so the metrics' `family` label and the Psy's report keep working (§6.1).
- **Check ids**: unchanged (`f-<hash>`); the form `<origin>/<id>/<component>` is for advisories only, so that an upgrade reopens no finding (§6.1).
- **The order of findings**: critical findings first (in the KEV catalogue, or of severity `Critical`), then the advisories by EPSS, then the checks by severity (§6.1).
- **The Ranger's Marker for an advisory**: none in 1.0; the Ranger's status counts the advisories on gateway components (agentgateway and the MCP servers behind its routes), and a Marker that denies an affected server's route gets its own design after 1.0 (§6.5).
- **The add-on's outbound path**: as the `releases` add-on's, with the host list held by the server and a NetworkPolicy to DNS and TCP 443, not through the gateway (§8.1, ADR 0040 decision 7).

One stays open:

1. **The Markers' pull request, for 1.1.** The path from a finding to a Marker proposed by pull request is `Practitioner`'s (§6.4) and has no design yet; the Mécano's `code-propose` path (spec 12 §6) is not reused. Its design, a later section of this spec or an ADR, is reviewed and accepted before any code, and must be deterministic, opened by the operator, scoped to the Ranger's Markers file, and add no right without the product owner's go on its exact rules. Open: the mechanism itself, which this spec does not propose.

## 16. Gated changes

Each needs its own go when its lot is built:

- **API**: the kind `TakeCarePisteur`; later the campaign record kind (`Practitioner`).
- **Generated RBAC**: the operator's rules of §8, up only, read-only but for the one `patch` on the findings ConfigMap, by name.
- **The `kubernetes` add-on's RBAC**: the `readRBAC` opt-in of §8, in both charts.
- **Workflows**: the bench's CI job (PT3).
- **Pins**: none at `Apprentice`; the chosen engine's image at `Practitioner`.
- **Chart NetworkPolicies**: the engine's agent pods' egress (§5.4), lot NP, before PT1, its exact diff submitted to the product owner's go.
- **Gateway rules**: none at `Apprentice` (the Pisteur renders no policy); at `Practitioner`, the copy's routes and the rule that limits the Pisteur's identity to them.
- **Model spend**: none at `Apprentice`; the copy's model calls and the engine comparison's runs at `Practitioner`.
- **The copy's namespace** (`Practitioner`): the operator's right to create and delete a namespace per campaign, or the chart's namespace as the fallback (§9).
- **Secrets handling**: none; no check reads a Secret or a variable's value.
- **The Markers' pull request** (`Practitioner`): whatever its design (§6.4) needs, gated with it.
- **The watch** (ADR 0040, §14), each item on its exact diff at its lot:
  - **API**: the connector type `advisories` (AV2); the equipment list's package identity (AV3); the Pisteur's `connectors.advisories`, `ADV-01` in `checks.disabled`'s enum, and the status's `origin`, `advisory`, `routeTo` and new reasons (AV4); the Ranger's count, if it is a status field (AV5);
  - **chart templates and values**: the add-on and its values, both profiles (AV2); the CA bundle and proxy reuse (AV6);
  - **chart NetworkPolicies**: the add-on's egress, DNS and one TCP port, to the CIDRs, the proxy or, by default, the addresses outside the cluster (§8.1, AV2);
  - **workflows**: the new image in the release's image, SBOM and signature lists (AV1, AV2); the SBOM cross-check of the components file (AV3);
  - **secrets handling**: a private mirror's token, mounted on the add-on's pod only (AV6);
  - **none** for generated RBAC, gateway rules, pins or model spend.

## 17. As built

### Lot PT1a

Lot PT1a carries the kind, the controller and the agent and gateway checks (AGT-01 to AGT-04, GW-01, GW-02). Where it reads this spec more precisely, or differs from it:

- **AGT-03 and the engine's dummy key.** kagent 0.10.7 sets a provider's key variable on every agent pod from its `ModelConfig`'s `apiKeySecret` (`OPENAI_API_KEY` for `OpenAI`, `ANTHROPIC_API_KEY`, `AZURE_OPENAI_API_KEY`, `GOOGLE_API_KEY` for `Gemini`; `adk_api_translator.go` at tag `v0.10.7`). TakeCare's own agents therefore carry `OPENAI_API_KEY`, holding the engine's dummy key (ADR 0004). `ProviderKeyVariable` exempts that one variable, and only when the agent's own `ModelConfig` reaches the gateway and its `apiKeySecret` names the platform's dummy key Secret (`takecare-engine-dummy-key`), compared by name, never by value, only in the agent's own container, `spec.containers[kagent]`, the one container kagent 0.10.7 gives that variable (`manifest_builder.go` at tag `v0.10.7`), and only when the variable itself takes its value from that Secret by `secretKeyRef`, as kagent writes it. Any other provider's key variable is a finding, and so is that one in an init container, a sidecar or an ephemeral container, as a literal value or from another Secret, or when the `ModelConfig` is not aimed at the gateway or names another Secret.
- **AGT-03 and the Bib's loopback** (ADR 0030 decision 9, ADR 0034). A `ModelConfig` base URL on `127.0.0.1` reaches the gateway only when the agent's `Agent` has exactly one extra container. That container must be named `takecare-bib`, run the pinned image, and carry an inline configuration (its `--config` argument) whose one upstream is the gateway Service's host and port. Every gateway of that configuration must be bound to `127.0.0.1`. A command override, or any other argument (a configuration file, `-f` or `--file`), makes the sidecar not the operator's. Any other loopback base URL is still `NotGateway`. The same holds for MCP-02, where a loopback address is not "outside", and for MCP-03, where a `RemoteMCPServer` on that loopback is matched to its connector by its path at the gateway.
- **AGT-03 and `envFrom`.** `ProviderKeyVariable` reads the variables a pod spec names, in its containers, init containers and ephemeral containers. A container that takes its variables from a whole Secret (`envFrom` with a `secretRef`) does not name them: they are the Secret's keys, which the Pisteur never reads (§8). AGT-03 then says so: a blind spot with reason `EnvFromNotInspected`, added to §6.3's list by this lot, reported at every sweep beside any finding, never a pass. An `envFrom` from a ConfigMap is not one: a provider's key does not belong in a ConfigMap.
- **What GW-01 admits.** A peer of an egress rule is admitted when it selects pods of one of these, on these ports only:
  - DNS: `kube-system`, pods labelled `k8s-app: kube-dns`, port 53 over UDP and TCP;
  - the gateway's proxy pods: the operator's namespace, pods labelled `gateway.networking.k8s.io/gateway-name: <the platform's Gateway>`, on the port of `status.gatewayURL` or the target port its Service maps it to;
  - the engine's controller: the engine's namespace, pods labelled `app.kubernetes.io/name: kagent` and `app.kubernetes.io/component: controller`, port 8083;
  - the collector, as §5.4 says.

  These are the chart's own rules (lot NP). A peer whose namespace is not named by its `kubernetes.io/metadata.name` label, an IP block, a rule with no peer or no port, a port range and a named port all count as other destinations. An agent with no pod running has nothing for GW-01 or `ProviderKeyVariable` to read: no finding until a pod runs. GW-01 reads Kubernetes NetworkPolicies only: a pod on the host's network, which they do not apply to, and a CNI's own policy kinds (Cilium's, Calico's) are not seen.
- **AGT-01.** A suspended Ranger counts as below `Practitioner`: it renders nothing. The model of a TakeCare role's agent is read from its `ModelConfig`'s base URL, which names the role's model route (`/roles/<namespace>/<kind>.<name>/models/<model>/`, or the path of 0.8 without the namespace until 1.0.0-rc.1). A customer's agent has no such route, so only `caps.gateway` covers it.
- **AGT-04.** The connector of each tool server a role's agent names is read from the URL of the `RemoteMCPServer` the sweep collected, and only from it: never from a name, which whoever edits the `Agent` chooses, while the URL is what is called. Only a reference to a `RemoteMCPServer` of the agent's namespace (`apiGroup` `kagent.dev` or empty, `kind` `RemoteMCPServer`, `namespace` empty or the agent's) is placed that way, and only when that server's URL is the role's own MCP route to a connector of the sweep, exactly as the operator renders it: the platform's gateway URL, or the loopback address of this agent's own Bib sidecar, followed by `/mcp/<namespace>/<role>/<connector>` with nothing after it. AGT-04 does not use MCP-03's wider reading of a URL (any connector's URL or Service, any role's route): it asks which allow-list binds this role. Any other server is unresolved, and AGT-04 fails closed on it: a reference of another kind (`MCPServer`, a `Service`) or namespace, a server the sweep did not collect, a URL that is not the role's own route (another role's route, a direct URL, another port, a query, a fragment, an escape, a path after the route, the loopback without this agent's own Bib), and a tool entry that names no tool server (an agent called as a tool). None of its tools is listed by a connector's `status.tools[]`, so each counts as `act` (`ClassAboveLevel` below `Expert` or outside `actTools`). An empty `toolNames`, which kagent 0.10.7 reads as every tool of the server, is `ClassAboveLevel` on `spec.declarative.tools[<server>].toolNames` whether the server is placed or not: the operator never renders one. On a placed server it is also `AllowListWider` only when the route's allow-list admits every tool too. A collected server whose URL reaches no connector is MCP-03's as well. A missing server never turns a finding into a pass: the engine writes a role's servers before its `Agent` and deletes the old ones after it (spec 02), and a server 0.9.0 rendered is still collected by its URL. A role's new server is named by no `Agent` from its write until the `Agent` switches to it, and for as long as that `Agent`'s write keeps failing: a sweep in that window cannot map a server on the Bib's loopback URL to its connector through the agent, and MCP-03 reports it as not in connectors until the switch. The window is transient and accepted. A tool its connector's `status.tools[]` does not list counts as `act`, as an untrusted server's tools do (spec 05). An MCP authorization policy whose expression is not the allow-list the operator writes counts as wider. kagent bounds no server or tool name, while an evidence `field` holds 512 characters: a name past 200 characters is written as its index and the first 8 hex digits of its SHA-256 (`toolNames[#2~1a2b3c4d]`), the same at every sweep.
- **Proposed Markers.** `m-budgets` closes AGT-01: `replace /level Practitioner` when the Ranger is below it, and `add /caps/gateway {requestsPerMinute: 60}` when no gateway cap is set. The figure is a starting point for a person to tune before merging, never applied. `m-masking` closes GW-02: `add /masking/builtins` with the four builtins when masking is empty, and the level raised when it audits. An absent Ranger has no spec to patch: nothing is proposed. AGT-03 and AGT-04 propose no Ranger patch in PT1a: their fix is the agent's `ModelConfig` or the role's tools.
- **States.** `status.checks[]` lists the checks of lot PT1b with the state `NotImplemented` until that lot lands: never `Passed`.
- **Namespaces beyond TakeCare's.** Until lot PT2, a namespace of `scope.namespaces` other than the operator's and the engine's is not read. It is a blind spot `ConnectorMissing` of AGT-01, AGT-03, AGT-04 and GW-01, even with a connector bound, and `Degraded` names it.
- **SandboxAgents, read, not watched.** §8 grants `list` and `watch` from the cache. PT1a lists them from the API server at each sweep and grants `list` only: a cache entry for a kind makes the operator resolve it at startup, so an engine without the SandboxAgent CRD would stop the operator. Without the CRD, the sweep reads no SandboxAgent and goes on.
- **Events.** client-go's events broadcaster folds the events of the same type, action, reason, regarding and related object into one series, whatever their note. Each `FindingOpened` and `FindingResolved` event therefore carries its check as the action and the finding's object as the related object: one event per finding, as §7 says.
- **Past the ConfigMap's bound.** The ConfigMap's data stops at 900 KiB, the least severe findings left out first. A finding left out of both the ConfigMap and the status (which lists the first 100) is opened again at the next sweep: a new event and a new `firstSeen`. This takes thousands of findings, so PT1a leaves it as is.
- **The findings ConfigMap.** §8 creates it with `create`, then rewrites it by server-side apply. PT1a creates it with the same apply that rewrites it, which needs the `create` the operator holds and the `patch` on its name: a key written by a `create` belongs to another operation of the field manager, and the next apply would never remove it, so a resolved finding would stay in the ConfigMap.
- **Scope.** `RoleCommonSpec`'s scope needs at least one selector, so a Pisteur names at least the operator's namespace: `scope.namespaces: [takecare-system]`.
- **Entity.** A finding's `entity` stays empty until the Map is read through `connectors.map` (lot PT2).
- **Rights.** PT1a adds the following, all from §8. The serviceaccounts, Roles and RoleBindings, and the operator's namespace's pods wait for PT1b:
  - the Pisteur's own kind;
  - pods `get`, `list` and `watch` in the engine's namespace, cached with every variable's `value` and `valueFrom` dropped by the cache's transform before storage, but for a `secretKeyRef`'s Secret name, which AGT-03 compares with the dummy key's, and with kubectl's `last-applied-configuration` annotation, which repeats the values, dropped too;
  - sandboxagents `list` in the engine's namespace, read from the API server at each sweep, never cached;
  - networkpolicies `list` and `watch` in the operator's namespace;
  - `patch` on the one ConfigMap `takecare-pisteur-findings`.

### Lot PT1b

Lot PT1b carries the MCP, Kubernetes rights, supply-chain and trace checks (MCP-01 to MCP-04, K8S-01 to K8S-03, SUP-01, TRC-01) in TakeCare's two namespaces. No check is `NotImplemented` any more. Where it reads this spec more precisely, or differs from it:

- **The MCP servers.** In the operator's namespace, a Service a connector names counts as well as one whose port is named `mcp` or that carries the label: the chart's add-ons name their port `http`, and a connector names them by `mcp.addon` (`takecare-addon-<name>`) or by its URL's Service. A `RemoteMCPServer` aimed at a role's route on the gateway (`/mcp/<namespace>/<role>/<connector>`) reaches that connector's server, which is checked as such: the gateway's pods are never read as an MCP server's. A `RemoteMCPServer` aimed straight at a Service of the operator's namespace gets that Service's pods.
- **MCP-01.** The admitted sources are the gateway's proxy pods (`gateway.networking.k8s.io/gateway-name: <the platform's Gateway>`) and the operator's (`app.kubernetes.io/name: takecare`, `app.kubernetes.io/component: operator`), both in the operator's namespace, on any port: the chart's add-ons' own rules. A policy with no `policyTypes` governs ingress, as the API reads it.
- **MCP-02.** A host is in the cluster when it is a Service's short name (no dot) or `<service>.<namespace>.svc[.<cluster domain>]`. An address, and a two-label name (`mcp.tools`, which may as well be a domain), count as outside.
- **MCP-03.** A `RemoteMCPServer` is named by a connector when its URL is a role's route on the gateway to an existing connector, a connector's own URL, or a Service a connector names.
- **MCP-04's Marker.** §5.1 names "Allowed tools (the connector's tool override)", but a proposed Marker is a patch on the Ranger's spec (§6.2), which holds no tool allow-list. MCP-04 proposes no Ranger patch: its remedy names the connector's `spec.tools` override. When a connector carries both reasons, its one finding lists the overrides first, so that its severity is `High`.
- **K8S-01 to K8S-03.** A finding's object is the ServiceAccount; its evidence names the RoleBinding and, for a rule, its index in the bound Role (`roleRef.rules[i]`). The ServiceAccount is read from the pod's `spec.serviceAccountName` (`default` when empty), so the `serviceaccounts` right of §8 is not needed and not added. A binding covers it as the API server's authorizer reads it: by its name (in the binding's namespace when the subject names none), by its user name `system:serviceaccount:<namespace>:<name>`, or by the groups `system:serviceaccounts`, `system:serviceaccounts:<namespace>` and `system:authenticated`. A `*` verb or resource counts for K8S-02 as for K8S-01. A binding to a missing Role grants nothing. The blind spots are said at every sweep: `ServicesNotListed` (§5) and `ConnectorMissing` (ClusterRoleBindings, and RoleBindings to ClusterRoles other than `cluster-admin`, until PT2).
- **TRC-01.** kagent 0.10.7's chart sets `OTEL_TRACING_ENABLED` on its controller whatever its value, and `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` only when `otel.tracing.exporter.otlp.endpoint` is set (`helm/kagent/templates/controller-configmap.yaml` at tag `v0.10.7`); the controller copies them into the agent pods. The Pisteur never reads a value, so `EngineTracingOff` is an agent's pod whose `kagent` container carries neither endpoint variable. An engine with an endpoint and tracing set to `false` is not seen. `NoTraceExport` is reported on every agent, with or without a pod.
- **SUP-01 and the chart.** The chart pins kagent's agents' image by digest (`kagent.controller.agentImage.tag` is `<KAGENT_VERSION>@<digest>` and `fullDigest` its `-full` variant's digest, from `hack/versions.env`), so SUP-01 does not report the agent pods. TakeCare's own images are named by digest in the released charts: each chart lists them under `images.digests`, empty in the repository, and the release writes each pushed image's index digest there before it packages the charts (`hack/chart-digests.sh`, `docs/release.md`). A released chart on its defaults therefore meets §13's bar, no finding on a healthy platform, and the chart test checks it with every digest set. The chart in the repository has no digest to name, since none exists before a release pushes the images: installed from the tree (`make demo-up`, the end-to-end tests), it names its own images by tag and SUP-01 reports the add-ons among them, which the same test lists exactly. A digest is added only to the image tagged with the chart's version; an image given another tag is named as given.
- **Namespaces beyond TakeCare's.** A namespace of `scope.namespaces` not read is a blind spot `ConnectorMissing` of MCP-01 to MCP-03, SUP-01 and TRC-01 too.
- **Triggers.** Pods of the operator's namespace join the watched objects. Roles, RoleBindings and `RemoteMCPServer`s are read from the cache at each sweep, and not watched as triggers: §3 does not list them, so a change to them is seen at the next sweep.
- **Rights.** PT1b adds the following, all from §8: pods `get`, `list` and `watch` in the operator's namespace, cached with the same transform as the engine's (every variable's value dropped before storage); Roles and RoleBindings `get`, `list` and `watch` in the operator's namespace and in the engine's.

### Lot PT2

Lot PT2 reads the customer's namespaces, the ClusterRoles and the ClusterRoleBindings through the Pisteur's `kubernetes` connectors, keys the findings by the Map, and adds the add-on's `readRBAC` opt-in. Where it reads this spec more precisely, or differs from it:

- **How the connector is read.** As the operator reads a report or a map connector (spec 05): straight at the add-on's Service, or at a connector's URL with its headers, never through a route of the gateway; the Pisteur renders no gateway policy at `Apprentice` (§16). The operator's MCP client admits, on the Pisteur's endpoint, `resources_list` and `resources_get` only, each classed read and not content by discovery, on the kinds of §5 in a namespace of the connector that is in the scope, and on ClusterRoles and ClusterRoleBindings with no namespace: never a Secret, a ConfigMap or another kind. Each kind is listed, then each object the checks read is got: every kagent object, Service, NetworkPolicy, Role, RoleBinding and ClusterRoleBinding, the pods of an agent (kagent's labels) or selected by a Service, and the ClusterRoles a binding gives an agent's or an MCP server's ServiceAccount. A pod's variables' values are dropped as it is decoded, as the cache's transform drops them (§5.2).
- **Which connector.** A namespace of the scope beyond TakeCare's is read through the first connector of `connectors.cluster`, by name, whose `kubernetes.namespaces` lists it; the ClusterRoleBindings and ClusterRoles through the first that may read them. A connector of a workload cluster (ADR 0016) reads another cluster's namespaces: it is not read in this lot, and its namespaces stay `ConnectorMissing`.
- **Blind spots.** A namespace no connector reads is `ConnectorMissing` of the namespace checks and of K8S-01 to K8S-03. A connector that fails a call, may not read a Service, a pod or a NetworkPolicy, or answers in a shape the collector does not know (kubernetes-mcp-server v0.0.67's, as the Mécano's collector reads it) leaves the whole namespace `ConnectorUnreachable`, with nothing of it kept. A Role or RoleBinding it may not read is `RBACOptInMissing` of K8S-01 to K8S-03. A kagent kind it may not read is `KagentKindNotListed`: an Agent or SandboxAgent of AGT-01 to AGT-04, GW-01, SUP-01 and TRC-01, a ModelConfig of AGT-03, a RemoteMCPServer of MCP-01 to MCP-03; a kind the cluster does not serve has nothing to read. For the ClusterRoleBindings: `ConnectorMissing` with no bound connector of this cluster, `RBACOptInMissing` when one answered that it may not, `ConnectorUnreachable` otherwise, whatever the connectors' order. A list of ClusterRoleBindings with none in it is `ConnectorUnreachable` too: a cluster always has some, so that answer is not a reading. The ClusterRoleBindings are kept only with the ClusterRoles they need: when those cannot be read, neither is used.
- **A customer's agent** has no TakeCare role, whatever its labels: AGT-04 does not apply to it, and AGT-01 reads `caps.gateway` only.
- **Bounds.** One sweep gets at most 2,000 objects one by one and reads through its connectors for at most two minutes; past either, the sweep fails at its `collect` step, its last findings kept, never a pass. The sweep still runs within the reconcile, as in PT1.
- **Triggers.** Nothing read through a connector is watched: a change there is seen at the next scheduled sweep (§3).
- **Entity.** The Map is read at each sweep through `connectors.map`, at the day's date: `map_at` for the list of keys, then for each entry, at most 1,000 entries. A finding's `entity` is the key of the entry whose `kubernetes` source is the finding's object, `<namespace>/<Kind>/<name>`, the first key by name when several are. A Map that cannot be read leaves every `entity` empty, and `Degraded` says so. A key of the Map that is no entity key of the API (the pattern and the length of `entity`, spec 08's eleven types) is left out, neither read nor kept: the API server would refuse the whole status for it. The findings of its objects carry no entity, or the next valid key's, and `Degraded` counts the keys left out, under its `BlindSpots` reason, with no new blind-spot reason. `scope.entities` is accepted by the API and read by no code: it narrows nothing in this version (§3).
- **Rights.** The operator's generated RBAC does not change. The add-on's opt-in `addons.kubernetes.readRBAC` (`cluster.readRBAC` in the `takecare-cluster` chart), off by default and in both profiles, renders §8's rules: `roles` and `rolebindings` added to the add-on's Role in each namespace it reads, and the ClusterRole `takecare-addon-kubernetes-rbac` (`<release>-rbac`) with `clusterroles` and `clusterrolebindings`, bound to the add-on's ServiceAccount alone. The verbs are `get` and `list`, without the `watch` of §8's first text (the product owner's decision): the server lists and gets, and watches nothing (kubernetes-mcp-server v0.0.67, `pkg/kubernetes/resources.go`).

### Lot PT3

Lot PT3 carries the bench of §13, the Pisteur's line in `takecare status` (spec 13 §3.2) and the how-to's last entries. Where it reads this spec more precisely, or differs from it:

- **Where the bench runs.** On k3d, in a CI job of its own (`pisteur bench (fixtures and healthy profiles on k3d)`, `make pisteur-bench`, `hack/pisteur-bench.sh`, the `pisteur-bench` workflow). It runs whole at the push of a release candidate's tag (`vX.Y.Z-rc.N`; a final tag does not start it) and by hand on any ref, and the release procedure makes the release candidate's run the gate of the final tag (`docs/release.md`), so every version has a release candidate. It also runs on a pull request that touches the Pisteur itself, its catalogue, its fixtures, the kubernetes add-on's templates or the pins (`hack/pisteur-bench-paths.sh`, a narrow list on purpose); on any other pull request the job reports with nothing run. It is not a required check: §13 says why. It no longer runs on each push to `main`, which would bench again what the pull request or the next release candidate benches. A failed run keeps what it recorded (each sweep's findings and checks, the kubernetes server's captured answers; no Secret) as an artifact for a week. It calls no model: the platform's model address names a Service that does not exist. The comparisons are Go tests (`test/pisteur`, the `pisteurbench` tag); `make test` checks, without a cluster, that each check of the catalogue has its fixture, that each fixture expects what the catalogue can say, and that every object of the bench is one the pinned CRDs admit.
- **The fixtures.** 17 cases under `test/pisteur/fixtures/`, one directory per check: the 15 checks, MCP-04 twice (`OverriddenToRead`, High; `WriteVerbName`, Medium) and K8S-03 twice (a RoleBinding and a ClusterRoleBinding to `cluster-admin`). A case is `objects.yaml`, `expected.yaml` and, where the flaw is the Ranger's own spec (AGT-01, GW-02), a merge patch of `TakeCareRanger` `main` put back after it. A fixture's agent is a kagent `Agent` in the bench's namespace, `pisteur-bench`, read through the kubernetes connector as a customer's namespace is, with a pod carrying kagent's labels that no node can run: the Pisteur reads objects, so nothing starts, and no fixture holds a Secret or an image that can be pulled. Each case is applied alone on the demo profile with `readRBAC` on; the sweep must then equal the healthy platform's plus the case's findings, the whole table of checks included, and the healthy platform's again once the case is removed. AGT-02 was asserted as the blind spot `BibNotAvailable` until lot G6's B3; since, its case is a customer's agent, and every case whose objects add one expects its AGT-02 finding too (AGT-04's agent, wearing the demo Doc's labels without being the Doc's agent, on its own labels, `metadata.labels`: no route of the Doc is read for it, and the Doc's routes and policies are not named).
- **One fixture gives two findings.** MCP-04's `WriteVerbName` needs an add-on whose server calls a tool named `delete_pod` read-only, which no server TakeCare ships does: the bench runs its own (`test/fakeslack`, `Addon`), built by the run and never released, so it has no digest, and SUP-01 reports it too. The fixture expects both findings, exactly.
- **What healthy means for the default profile.** The chart's defaults alone do not start (no model, no database for kagent) and name no namespace to read. The bench installs them with `test/pisteur/values-default.yaml`: what a person must set to run the chart at all (a model, kagent's database, the kubernetes add-on and its namespaces with the kagent kinds), and §13's own conditions for a healthy platform: the Ranger at `Practitioner` with a cap, traces exported, the engine's tracing on, and one Doc so that an agent runs. With the chart's bare defaults, a platform with a role shows GW-02 `MaskingAudit` and, for each agent, AGT-01 `RangerBelowPractitioner` and TRC-01 `NoTraceExport`: findings that are true of an install nobody has hardened yet, not bugs of the checks. By the product owner's decision the chart's defaults stay as they are, and the how-to says which values clear each of the three ("A fresh install", with the bench's values file as the worked example); a unit test holds a bare-defaults inventory to exactly these three findings.
- **An install from the tree shows SUP-01 on TakeCare's own images.** The repository's chart names them by tag, their digests existing only once a release has pushed them (`images.digests`). The bench installs from the tree, so it admits SUP-01 `TagOnly` on the Services of `test/pisteur/healthy.yaml`, per profile, on containers that run one of the images of `images.digests` at the run's tag, and requires each of them (a SUP-01 that stopped seeing them would no longer bite). Any other finding fails. A released chart shows none: `test/chart` proves it on the rendered demo profile with the release's digests.
- **The demo profile's overrides** (`test/pisteur/values-demo.yaml`): the model's address, the bench's namespace and the kagent kinds for the kubernetes add-on, and a cap on the gateway as a whole. The demo caps its one model, which covers TakeCare's own agents; a customer's agent is covered by `caps.gateway` only (lot PT2), so without it every fixture's agent would also be an AGT-01 finding.
- **Twice, and the same.** Each healthy profile is swept until it is healthy, then once more: the second sweep must be healthy at once, with the same finding ids, first-seen dates and order as the first.
- **The connector's real answers.** The run calls `resources_list` and `resources_get` on the kubernetes add-on, with the collector's shapes through the collector's gate, for a Pod, a ClusterRole and a ClusterRoleBinding, and keeps the answers with the run's files. The collector's test data (`internal/controller/pisteur/testdata/`) is taken from them: a list is a table whose columns differ by kind, of which the collector reads `Name`, `Namespace` for a namespaced kind and `Labels`, and an object without labels says `<none>`.
- **`takecare status`.** One line under the Pisteur's row: its last sweep's start and outcome, and its open findings by severity, summed from `status.counts`. A reader's role needs `list` on `takecarepisteurs`: without it `status` shows the rest and the line `TakeCarePisteur: not readable`, and does not stop, so that a role written before the Pisteur keeps working. A cluster whose CRDs predate the Pisteur is shown without it.

### Never paused

The Pisteur is a guardrail: no one pauses it, as no one pauses the Ranger (ADR 0023).

- **At admission.** The chart's policy `takecare-pisteur-never-paused` refuses, for every requester, a `TakeCarePisteur` created or updated with the annotation `takecare.agaetis.fr/paused-until`: "a guardrail is never paused by a person: the Pisteur takes no takecare.agaetis.fr/paused-until". It is the Ranger's rule on the Pisteur's kind, in a policy of its own so that the refusal names the Pisteur. A value the object already carried may stay unchanged through other updates and may be removed; it never gets a new value.
- **In the controller.** Where the policy is absent (a cluster that removed it, or a value set before it), the controller ignores the annotation and says so once per value, with the Warning event `PauseIgnored`: the sweeps go on.
- **In the command.** `takecare pause` and `takecare resume` refuse the Pisteur before any request, as they refuse the Ranger (spec 13 §14).
- **The lasting stop** is `spec.suspend`, changed through the Pisteur's pull request.
- **Rights.** None added: an admission policy grants nothing, and `takecare-pause` never named the Pisteur's kind.

## Upstream documentation read

- For the watch (§5.8, §8.1), read on 2026-12-14 and listed in ADR 0040: the OSV.dev API (`POST /v1/query`, `POST /v1/querybatch`) and its data dumps; GitHub's REST API, "Global security advisories"; CISA's KEV catalogue and its JSON schema; FIRST's EPSS API, FAQ and data page. NVD's CVE API 2.0 pages could not be read by our tooling; they are read at the lot that adds NVD, after 1.0.
- OWASP Top 10 for LLM Applications 2025 ([genai.owasp.org/llm-top-10](https://genai.owasp.org/llm-top-10/), read on 2026-12-05): the ten entries LLM01 to LLM10; LLM01 Prompt Injection (direct and indirect injection; mitigations include least privilege enforced in code, segregating untrusted content, and regular adversarial testing treating the model as an untrusted user; obfuscation by encodings, languages and split payloads); LLM05 Improper Output Handling (output passed unchecked to privileged tools, exfiltration by crafted output); LLM06 Excessive Agency (excessive functionality, permissions and autonomy; enforce authorization downstream, not in the model); LLM10 Unbounded Consumption (denial of wallet, input floods; rate limits, quotas, timeouts, isolation).
- Kubernetes documentation, "Role Based Access Control Good Practices" (kubernetes.io): wildcards grant today's and tomorrow's resource types; `cluster-admin` only where needed; the escalation risks: listing Secrets, workload creation, `escalate`, `bind`, `impersonate`, `nodes/proxy`, token requests.
- garak (github.com/NVIDIA/garak, read on 2026-12-05): Apache-2.0; a command-line scanner of generators, probes, detectors and buffs; targets OpenAI-compatible APIs and REST endpoints; a JSONL report per attempt and a hit log; no MCP support stated.
- promptfoo (promptfoo.dev, "Red teaming", "Configuration" and "MCP security testing", read on 2026-12-05): MIT; plugins and strategies, an `owasp:llm` preset; attack generation and grading use a model, by default proxied to its vendor's service without a key of the user's, turned off with `PROMPTFOO_DISABLE_REDTEAM_REMOTE_GENERATION=true`; MCP tests for tool poisoning in descriptions and servers changing after approval.
- PyRIT (github.com/microsoft/PyRIT, read on 2026-12-05; the former Azure/PyRIT repository is archived and points there): MIT; a Python framework with a command-line scanner and a browser interface; OpenAI-compatible, HTTP and WebSocket targets; multi-turn attacks.
- Model Context Protocol, specification 2025-06-18, "Tools" (modelcontextprotocol.io): tool `annotations` are optional and clients must treat them as untrusted unless they come from trusted servers; a server may change its tool list and send `notifications/tools/list_changed`; servers must validate inputs, control access and rate-limit calls. TakeCare already classes a customer's server's tools `act` until the connector's `spec.tools` says otherwise (spec 05); MCP-04 reads that class and its source from the connector's status.
- kubernetes-mcp-server v0.0.67 (`README.md` and `docs/configuration.md` at tag `v0.0.67`, read for lot PT2): `resources_list` takes `apiVersion` and `kind`, and optionally `namespace` (ignored for a cluster-scoped kind; without it, every namespace), `labelSelector` and `fieldSelector`; `resources_get` takes `apiVersion`, `kind`, `name` and optionally `namespace`; `list_output` defaults to `table`; `read_only` exposes only the tools annotated read-only; `denied_resources` makes kinds inaccessible (the add-on denies Secrets). The table's `structuredContent.items` columns (`Name`, `Namespace`, `Labels`) and `resources_get`'s `structuredContent` object are read from the answers captured at that version in `internal/discovery/testdata` and `internal/mecano/collect/testdata`, which the docs do not describe.
- Kubernetes documentation, "Using RBAC Authorization" (kubernetes.io, read for lot PT2): a ClusterRoleBinding grants a ClusterRole's rules cluster-wide; an aggregated ClusterRole's `rules` are filled by the controller manager from its `aggregationRule`, so the rules as stored are the ones that apply.
- kagent `helm/kagent/templates/controller-configmap.yaml` at tag `v0.10.6` (read for lot PT1b): `OTEL_TRACING_ENABLED` is always set; `OTEL_EXPORTER_OTLP_ENDPOINT` (traces and logs to one endpoint) or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` only when `otel.tracing.exporter.otlp.endpoint` is set.
- Kubernetes documentation, "Using RBAC Authorization" (kubernetes.io, read for lot PT1b): a RoleBinding's ServiceAccount subject, the user name `system:serviceaccount:<namespace>:<name>`, and the groups `system:serviceaccounts`, `system:serviceaccounts:<namespace>` and `system:authenticated` a ServiceAccount belongs to; a RoleBinding may reference a ClusterRole; `*` in verbs, resources and API groups.
- The pinned stack, from the repository: kagent 0.10.6 (`Agent`, `SandboxAgent` at `v1alpha2`, `ModelConfig` with `openAI.baseUrl`, `RemoteMCPServer`; at tag `v0.10.6`, `adk_api_translator.go`'s `collectOtelEnvFromProcess` copies the controller's `OTEL_*` environment into the agent pods, so the agents export spans to the collector directly, as lot NP's pull request also reads), agentgateway 1.7.0 (policies as spec 09 renders them), kubernetes-mcp-server v0.0.67 (`resources_list` under the add-on's RBAC, Secrets denied by the server).
