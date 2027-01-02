# 06 — The role model: how the ten roles fit the operator

| | |
|---|---|
| Status | Proposed |
| Date | 2026-10-30 |
| Related decisions | ADR 0001, 0003, 0004, 0007, 0008, 0009, 0022, 0028, 0036; specs 00, 01, 02, 05, 11, 17 |
| Source of truth for the collection | the concept (brief of 2026-11-04, outside this repository; the README reflects it) |

## Purpose

The collection counts **ten roles** in two natures: seven **agents** and three **guardrails**. The concept settled on nine; the Pisteur (spec 17, ADR 0028) is the tenth role and the third guardrail, by the product owner's decision. Around them, three **exercises** (Bootcamp, Stress Test, Handover) are tooling the roles practise with, not roles. The build so far (API types, charts, platform, connectors) was written for the first agent, the Doc, with a deliberately small shared core. Before the Doc's controller fixes the shape every later role will inherit, this spec says **what the ten roles have in common, where they differ, and how each nature maps onto the operator**. One page per role follows in spec 07.

This spec replaces the roadmap of spec 00 (eleven roles, a "Checkpoint", a `TakeCareRanger` agent), which predates the collection.

## The three natures map onto three integrations

| Nature | Roles | What it is in the product | Kubernetes shape |
|---|---|---|---|
| **Agent** | Intendant, Coach, Nutri, Guide, Doc, Kiné, Mécano | An LLM loop (kagent, ADR 0007) with tools (connectors, ADR 0008) and instructions, run by the operator | One kind `TakeCare<Role>` embedding `RoleCommonSpec`, plus one **record kind** per role for the work it produces (§3) |
| **Guardrail** | Ranger, Psy, Pisteur | A deterministic capability of the platform: gateway policies and agent identities (Ranger), evaluation of traces (Psy), vulnerability management: security checks of the agent platform and the watch of advisories (Pisteur, spec 17, ADR 0040). **No LLM loop of its own** (the Psy's judge model evaluates, it does not act; the Pisteur uses no model at `Apprentice`) | One kind each (`TakeCareRanger`, `TakeCarePsy`, `TakeCarePisteur`). The Ranger and the Psy have a **lighter** common spec: level, no scope in namespaces, no model except the Psy's judge. The Pisteur is the exception: the first guardrail with a ground, it embeds `RoleCommonSpec` (ADR 0028, decision 2) |
| **Exercise** | Bootcamp, Stress Test, Handover | What the roles practise with, run with the customer's teams on a copy or without touching anything | **No kind.** Tooling only: scenery and scenarios (as `TakeCareDemo` does), scripts, reports. An exercise may *use* agents and guardrails; it is not one |

Consequence for the code: `RoleCommonSpec` stays what the agents need. Guardrails do not embed it; they get a `GuardrailCommonSpec` (level, suspend) when the first one is built (Ranger). One exception, the Pisteur: it has a ground, a `scope` that says whose agents and MCP servers it checks and connectors that say how it reads them, so it embeds `RoleCommonSpec` where the Ranger and the Psy embed `GuardrailCommonSpec` (ADR 0028, decision 2; spec 17 §3). Scope, connectors and blind spots then work for it as for every agent role (ADR 0014). The `LevelSupported` condition and the three-level rule (§5) apply to both.

## 1. What every agent role shares (and what the Doc already fixes)

Already in `RoleCommonSpec` and to keep as is: `level`, `model` (per-role model, ADR 0004), `suspend`, the shared status (`observedGeneration`, effective `level`, conditions `Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`).

**`displayName` is an optional nickname** (concept C21), in `RoleCommonSpec` and in `GuardrailCommonSpec`: at most 32 characters, printable and on one line: a CEL rule refuses control, format and line-separator characters (so an emoji built with a zero-width joiner, a format character, is refused; a single-codepoint emoji is accepted) and the invisible letters that would look empty (U+115F, U+1160, U+3164, U+FFA0, U+2800); a nickname of spaces only counts as none. It is shown as "nickname · role" where a person reads the role: the header of its Slack posts and reports (the Doc, the Intendant, the Kiné, the Mécano), where it takes the place of the resource's name, the Ranger's alert events, `takecare status`, and a `Nickname` column in `kubectl get -o wide`. It changes nothing else: the resource's name, its labels, the trace attributes and the agent's identity stay what they were. The header is cut to Slack's 150 characters first; where Slack reads text as mrkdwn (the notification text), the whole header line, nickname and alert labels alike, then has its `&`, `<` and `>` escaped; the header block, a `plain_text` object, shows it as typed. A nickname is never a real colleague's first name; this is a rule for people, not enforced.

**`scope` is a set of selectors.** The shared `Scope` has two today, `scope.namespaces` and `scope.entities` (Map keys, spec 08; only validated entries count), both optional, with at least one required (ADR 0014 §4); selectors for other grounds (cloud accounts, teams), each with its access type, come with the roles that need them. Each kind says by a CEL rule which selectors it accepts or requires: the Doc requires `scope.namespaces` until its intake routes by Map entity (ADR 0015 §4), and accepts `scope.entities` meanwhile, without using them yet.

**A role's namespace is its boundary** (ADR 0036). The connectors a role names, its records, the verdicts on them, a record's `RoleRef` and a verdict's `targetRef` all resolve in the role's own namespace: a reference between TakeCare objects is a bare name, never a namespace and a name, and no kind holds a reference across namespaces that grants or resolves anything. The one case left open is lineage: a record may later name the pass it continues in another namespace, a reference that grants nothing. A role's ground (`scope.namespaces`) is what it reads, not such a reference. 1.0 serves the operator's namespace only; after 1.0 each Team (the boundary for rights, network policies, the agents' identities and the people's actions, defined in ADR 0036) gets a namespace of its own, and moving a role there is recreating it.

**Every agent role has, in its own spec, the four things the Doc has:** the connectors it binds (by type), how it is triggered, what it produces and where it goes, and the tunables of a run (timeout, cooldown, concurrency). The field names are per role; the *shape* is the same so that a reader of `TakeCareKine` is not surprised by `TakeCareDoc`.

## 2. Triggers: four kinds, one contract

| Trigger | Roles | What starts a run | Operator component |
|---|---|---|---|
| **Alert** | Doc | An Alertmanager webhook (spec 02 §1) | alert intake, in the operator binary |
| **Schedule** | Mécano, Nutri, Coach, Intendant (the survey) | A cron in the role's spec | a scheduler in the operator (one per role resource) |
| **Upstream record** | Kiné (after a Doc investigation), Mécano (after a Kiné finding), Intendant (a connector or an agent registered) | A record of another role reaching a phase: the investigation itself for the Kiné (ADR 0022, spec 11 §3), ADR 0009's `TakeCareFinding` from the Mécano on | a watch on the upstream record kind |
| **Conversation** | Guide | A human message in a chat (Slack, Teams) | a `chat` connector that delivers messages to the operator |

Contract shared by the four: a trigger **creates a record** (§3) with a deterministic name (deduplication is the create, as spec 02 does with the fingerprint), then the role's controller runs it. A conversation's record holds several messages: each is deduplicated by its turn, in the record (spec 16 §6.3). The engine (`engine.Engine`, PR 4) sees a run, never a trigger. Nothing in the engine boundary may assume an alert.

## 3. Records: one kind per role, one shared status

Each agent role produces a durable record of each run, as the Doc produces a `TakeCareInvestigation`. Decision: **one record kind per role**, not one generic `TakeCareRun`, because their specs differ (an alert record, a problem review, a maintenance plan, a cost review, a conversation) and so do their printer columns. CRDs are cheap; a generic kind with a free-form payload is not reviewable.

What is shared is extracted from today's `TakeCareInvestigationStatus` into a **`RunStatus`** embedded by every record: `phase` (`Queued`, `Running`, `Completed`, `Failed`, `Dropped`, plus role-specific phases), `startedAt`, `completedAt`, `engine` (`kind`, `agent`, `taskID`, free strings per ADR 0007), `usage`, `traceID`, conditions, and `reason` (why the run ended, or, while `Queued`, why it waits). Every ended record says its usage with the condition `UsageAttributed` (`Measured`, or `NotMeasured` with why, spec 02 §5): a survey's pass as an investigation. This is the second shared type, next to `RoleCommonSpec`. **To do in PR 4**: build `TakeCareInvestigation` on `RunStatus` from the start, so the extraction is not a refactor later.

**Write access to a record's status is the right to run and to publish.** The operator acts on what a record's status says: a `Queued` record is run, a `Running` one is followed or ended at the attempt it holds, and a `Completed` one that is not `published` is posted through the `report` connector, with the text its status holds. So give nobody `patch` or `update` on these records' `/status`: the charts grant it to the operator alone. The operator's own writes are each of one record (its UID) and, for a run's task, end and publication, of the state and attempt they were decided on; that keeps two of its writers apart, it does not judge what someone else wrote.

| Role | Record kind | Spec (what was asked) | Output (status) |
|---|---|---|---|
| Doc | `TakeCareInvestigation` (exists) | alert, level, silent | diagnosis, publication |
| Intendant | `TakeCareSurvey` | the ground surveyed, the Map revision | the survey layer by layer with what could not be seen; proposals for the Map and the inventory of the agents and connectors, in status; a human turns the proposals into pull requests |
| Kiné | `TakeCareReview` | the investigations reviewed, the period | problem statement, corrective actions, publication; at `Expert` the changes made |
| Mécano | `TakeCareMaintenance` | the inventory scope, the component targeted | state of the fleet, upgrade plan (a PR at `Practitioner`), changes applied at `Expert` |
| Coach | `TakeCarePeakReview` | the peak window, the past peaks replayed | what gave or would give, the preparation plan |
| Nutri | `TakeCareCostReview` | the cost sources, the period | savings found, adjustments proposed (`Practitioner`), applied (`Expert`) |
| Guide | `TakeCareConversation` | the channel, the question | the answers given, the runbook steps walked |

`ProductionReady` gaps that depend on roles (`role-without-report`) apply to every role that publishes.

## 4. Outputs and connector types

Everything an agent touches is a connector (ADR 0008). The seven types of spec 05 cover the Doc. The collection needs five more, **added to the enum when their first role is built**, never before:

| Type | Classes of tools | First role | Notes |
|---|---|---|---|
| `code` | `read` at `Apprentice` (repositories, manifests, IaC), `propose` at `Practitioner` (open a pull request), `act` at `Expert` (merge is **never** an agent's: a human merges) | Mécano, then Kiné | The first writing role writes **a pull request**, which is a `propose` tool: the three-layer guarantee of ADR 0008 holds unchanged. The `propose` tool is its own connector in the role's `propose` slot (spec 12 §6), a `code` connector with `spec.propose`, rendered only at `Practitioner` with its argument rule at the gateway; the read connectors stay in the `code` slot |
| `releases` | `read` (published versions and release cycles: registries, Helm repositories, forges' releases, endoflife.date) | Mécano | Read by the Mécano's collector, never rendered on an agent (spec 12 §7.1); a role does without it on the end-of-support dataset |
| `cost` | `read` (what namespaces, workloads and volumes cost, from an OpenCost) | Nutri | Read by the Nutri's collector, never rendered on an agent (spec 20 §6); optional: a Nutri without it gives quantities and no money |
| `billing` | `read` (cloud and Kubernetes cost exports, quotas) | Nutri | Scope is cloud accounts, not namespaces |
| `chat` | `read` (receive messages), `propose` (reply) | Guide | The `report` connector posts; a `chat` connector converses. Same Slack server, two surfaces |
| `history` | `read` | Kiné | **TakeCare's own records** (investigations, reviews, maintenances) exposed as an MCP server, an add-on with its own read-only ServiceAccount (spec 11 §4), so a role reads another role's history through the gateway with an allow-list, like any other source. No role reads the Kubernetes API for TakeCare objects |

`report` stays the only connector whose tools agents never get: publishing is the operator's (spec 02 §4), for every role.

## 5. The three levels, role by role

The rule of the concept: the Apprentice replays without touching anything, the Practitioner is the level once the replay proved the role's worth, the Expert is maturity, action by action. In the operator: `Apprentice` / `Practitioner` / `Expert` (ADR 0013). What changes between levels is **which tool classes the role gets and where its output goes** (spec 02's table generalised):

| Role | `Apprentice` | `Practitioner` (the level once the role has proven itself) | `Expert` |
|---|---|---|---|
| Doc | `read`; status or `review` destination | `read`; `on-call` destination | not implemented (step 1) |
| Kiné | `read`: recurrences and open actions on past incidents | `read`; proposes the post-mortem and corrective actions | `act`: carries out the validated actions (runbooks, alert rules) |
| Mécano | `read`: inventory (versions, end of support, certificates, drift) | `propose`: an upgrade plan **tested on a copy**, as a pull request | `act`: minor updates and renewals within the validated frame |
| Coach | `read`: on past peaks, what gave or would have | `read`; the preparation programme | `act` or `propose` within the validated envelope: capacity and quota changes as pull requests pre-approved by policy, or `act` tools listed one by one; reviews before each peak |
| Nutri | `read`: weighs every resource, agents' cost included | `read`; priced adjustments | `act`: resizes within the validated envelope |
| Guide | `read`: answers questions on the infra | `read`; walks runbooks step by step, **the team executes** | `read`: the team leads, the Guide checks and debriefs. At this level the **team** grows, not the agent |
| Ranger | audit mode (logs, no enforcement) | enforces: masking, allowed models and tools, caps, alerts | per-agent identity and rights, tool by tool |
| Intendant | `read`: inventory of the agents, MCP servers and skills in circulation; a first Map, proposed | proposes each Map update through its record's status and keeps the inventory of the agents and connectors; the team validates | checks each new version (provenance, rights asked), removes what is no longer compliant, keeps the Map current: `act` tools listed one by one |
| Psy | samples and scores | scores every run, flags drift | gates: holds an out-of-frame answer before its publication and tells a human; can still pause a drifting role (`suspend`) |

Four invariants that hold for all roles and must be enforced in the generic code, not role by role:

1. **A human merges, launches or approves.** `propose` tools open a pull request or a ticket; nothing an agent does at `Practitioner` changes the cluster. `act` tools exist only at `Expert`, listed explicitly (`actTools`), and show in the generated RBAC and gateway policy (spec 00 principle 1).
2. **A role never pages anyone at `Apprentice`** (spec 02 §4): the `Practitioner` destination is unreachable from `Apprentice`, for every role.
3. **The Psy can pause any role** (sets `suspend`) **and hold any record's publication**; only the Psy and a human can. A held record keeps its result in status, is never published, and says why. A human pauses a role either lastingly, with `suspend` through the resource's pull request, or for at most 24 hours with the annotation `takecare.agaetis.fr/paused-until` (ADR 0023), which changes nothing in the spec and ends by itself; a guardrail (the Ranger, the Pisteur, later the Psy) is never paused by a person: each guardrail kind has its own never-paused admission policy (ADR 0039). Whether a person may pause the Guide is open.
4. **Proposals need no `propose` tool below Practitioner.** What an Apprentice proposes (an entry for the Map, an addition to its own configuration) is returned in its record's status, like a diagnosis; a human, with the tooling, turns it into a pull request. The guard of spec 04 holds unchanged.

Holding a publication is a deterministic decision taken on the judge's score against validated thresholds, in the generic publishing path (spec 02 §4), never by the judged agent.

Changing level is changing the resource: a reviewed pull request, a traced change.

## 6. Hand-offs between roles (ADR 0009)

The concept's chains: Doc → Kiné → Mécano (an incident, its root cause, the upgrade that fixes it); Coach ↔ Nutri (margin before the peak versus hunting waste, never below the Coach's floor); Guide + Mécano (knowledge handover). In the operator, a hand-off is **a record plus an A2A call**:

- the **record** is the durable contract: a `TakeCareFinding` (ADR 0009) written by the upstream role's controller, or the upstream record itself reaching a phase; the downstream role watches it (§2, trigger "upstream record");
- the **A2A call** is how one agent asks another a question during a run. Through the gateway, with the caller's trace context (ADR 0006), and the callee's tools restricted by **the callee's** level, never the caller's. The Kiné makes none in 0.5.0: it reads the Doc's diagnosis through `history` (ADR 0022). Since lot G6's B3 (spec 16 §17.1), a role's A2A route admits the operator's token alone: the operator's runs and card checks pass, and the first agent-to-agent call will need its caller's subject added to the callee's rule, with its own go.

Exercises hand nothing to the operator: what a Bootcamp or a Handover reveals becomes a Map or Topo entry, and a flaw found in an agent becomes a Ranger policy, **through a human**.

## 7. Memory and history

- Every record is kept for a retention set in the chart: from 0.5.0, 90 days for investigations with a count cap, and 365 days for reviews, since the Kiné needs months (spec 11 §5); longer for maintenances too.
- Roles read history through the `history` connector (§4), never directly.
- No role has a private memory outside its records. If a role needs one (the Guide across conversations), it is a record kind, reviewable like the others.

## 8. Model, cost and traces per role

Already in place: `RoleCommonSpec.model`, the `takecare.role` and `takecare.level` attributes on the root span (ADR 0006), cost from the gateway's spans of the run's trace (spike 001). What the collection adds:

- the recommended model per role is a **chart value**, not an API field (the concept: one recommended model per role, replaceable; the bench of spec 04 is what justifies it);
- the Psy's judge is **never the model it judges** (concept, 2026-10-28). Amended (spec 15b §5.1, accepted): a `TakeCarePsy` cannot see the judged roles' models in CEL, so the kind's controller checks it before any judge call, with the family rule of spec 15 §6.1: a role on the judge's model or of its family is not judged, and `JudgeReady` names it.

## 9. Concept → build mapping (replaces the roadmap of spec 00)

| # | Role | Nature | Business name | Build shape | Record | Step |
|---|---|---|---|---|---|---|
| 01 | Intendant | agent | Infra inventory and mapping | `TakeCareIntendant` | `TakeCareSurvey` | **2** (0.3.0) |
| 02 | Ranger | guardrail | AI agent governance | `TakeCareRanger` (gateway policies, identities) | — | **2** (0.2.0) |
| 03 | Psy | guardrail | AI agent quality control | `TakeCarePsy` (traces) | `TakeCareEvaluation` | after the Mécano at Apprentice |
| 03b | Pisteur | guardrail | Vulnerability management | `TakeCarePisteur` (`RoleCommonSpec`, ADR 0028, ADR 0040; model-free checks of the agent platform, the watch of advisories) | — (findings in its status and one ConfigMap) | `Apprentice` from 0.8.0 (spec 17) |
| 04 | Coach | agent | Peak readiness | `TakeCareCoach` | `TakeCarePeakReview` | 3+ (last, with the Nutri) |
| 05 | Nutri | agent | Cloud cost control (FinOps) | `TakeCareNutri` | `TakeCareCostReview` | 3+ (last, with the Coach) |
| 06 | Guide | agent | Team upskilling | `TakeCareGuide` | `TakeCareConversation` | 3+ (after the Mécano) |
| 07 | Doc | agent | Incident diagnosis | `TakeCareDoc` | `TakeCareInvestigation` | **1** (v0.1) |
| 08 | Kiné | agent | Problem management | `TakeCareKine` | `TakeCareReview` | after the TUI |
| 09 | Mécano | agent | Lifecycle management | `TakeCareMecano` | `TakeCareMaintenance` | Apprentice after the Kiné; its other levels in step 3 |
| 10 | Bootcamp | exercise | Disaster recovery testing | tooling (scenery, scenarios) | — | the scenery from step 1; with the Mécano |
| 11 | Stress Test | exercise | Load testing and sizing | tooling | — | with the Coach and the Nutri |
| 12 | Handover | exercise | Knowledge transfer | tooling | — | with the Guide and the Mécano |

Steps ordered with the concept (2026-11-04). Step 1 is the Doc alone (v0.1). Step 2 makes the Govern pillar real, since its then three roles serve every other role: the Ranger (policies and identities), the Intendant (a light Map and Kubernetes discovery) and the Psy (logbooks from the first day); it adds the Kiné, so that the incident chain starts and the Doc is commissioned on a mapped ground. Step 3 and later: the Mécano and the Bootcamp, then the Guide and the Handover, then the Coach, the Nutri and the Stress Test, with cloud grounds. A group of roles opens on a ground only when all of them can work there. Exercises follow the roles they serve and block no step.

After 0.3.0, which delivers the Intendant beside the Doc and the Ranger, the order is: a corrections release, the TUI (spec 13), the Kiné, the Mécano at Apprentice, then the Psy. This order replaces the grouping of step 2 above for the Psy and the Kiné, and the Mécano's Apprentice level comes before the rest of step 3. The site's roadmap follows the same order.

## 10. What this changes in the build, and when

| Change | When |
|---|---|
| `TakeCareInvestigation` built on a shared `RunStatus` | PR 4 (the Doc), from the start |
| `engine.Engine` sees a run, not an alert | PR 4 |
| `scope.namespaces` optional in the shared type, `scope.entities` added, required per kind by CEL | step 2's foundations (done) |
| Connector types `code`, `history`, `billing`, `chat` | each with its first role |
| `GuardrailCommonSpec`, `TakeCareRanger` | step 2 |
| `history` MCP server, an add-on | with the Kiné (spec 11 §4) |
| Spec 00 roadmap replaced by §9 | now, with this spec |
| The Map as a connector, one internal alert format keyed by Map entity, readiness by ground coverage | two ADRs before step 2 |
| `TakeCareIntendant`, `TakeCareSurvey`, the Kubernetes import, the inventory | step 2 (spec 10) |

## 11. Equipment and places → build

The cards name things the product already has; one vocabulary for labels, CRD descriptions and READMEs.

| Card (French) | English | In the product | Owner |
|---|---|---|---|
| La Carte | Map | the infra mapping (spec 08) | Intendant |
| Les Archives | Archives | planned: the memory of events (peaks, incidents, maintenances), filed by the Intendant without a model; only the Kiné reads them | Intendant |
| La Réserve | Vault | planned: the guardrails' memory (the Pisteur's findings, the Psy's drifts, the Ranger's refusals and overruns), filed under seal by the Intendant; only the Ranger, the Psy and the Pisteur open it | Intendant |
| Le Dossard | Bib | an agent's identity at the gateway: its route today (ADR 0008); an identity recorded at registration and checked at every call from step 2 (ADR 0030, attested by the Intendant) | handed and checked by the Ranger |
| Les Balises | Markers | agentgateway policies | Ranger |
| Le Journal | Logbook | traces (OpenTelemetry, GenAI conventions) and their evaluations | Psy |
| La Dynamite | Dynamite | the Pisteur's attacks: its model-free checks at Apprentice (spec 17), then attacks led by a model on a copy, then continuous | Pisteur |
| Le Sac | Bag | an agent's configuration: its role resource (scope, connectors, level tools, instructions, model, report destination) plus the Map and Topo entries it relies on; a view, not a kind | each agent |
| Le Topo | Topo | runbooks and documentation: the `knowledge` connector | Guide, and all |
| La Trousse de secours | First-aid kit | the Doc's `actTools`, listed one by one; empty before Expert | Doc |
| La Rééduc | Rehab | corrective actions from post-mortems, tracked to the end | Kiné |
| L'Échéancier | Service schedule | end of support, versions to catch up on, upgrades to come, component by component; "Schedule" alone would clash with Kubernetes scheduling | Mécano |
| Le Plan | Plan | the capacity plan of a peak | Coach |
| La Ration | Ration | the validated cloud cost envelope of a scope, in reserved resources (CPU, memory, storage) or in money when a cost source prices it (spec 20 §7, ADR 0043); never exceeded at Expert | Nutri |
| Le Camp de base | Base camp | `TakeCarePlatform` and what the customer's Git holds (ADR 0019); it records the validated equipment in the equipment list, `TakeCareEquipmentList` (spec 18, ADR 0029), each piece living in its own brick (Markers in agentgateway, Logbooks in the trace backend, the Map in the customer's Git). Never "Basecamp" in a public name (a 37signals trademark) | kept by the Intendant |
| Le Terrain d'entraînement | Training ground | the replay and simulation bench; the demo mode is its first version; replaying the customer's history needs the `history` connector (step 2) | all |

## Settled

- The Psy with Langfuse (concept) or directly on the traces we already emit (ADR 0006): settled by the product owner with spec 15b. The Psy keeps its own judge (ADR 0024, ADR 0033); a customer already running Langfuse can receive TakeCare's traces through their own OpenTelemetry pipeline (Langfuse ingests OTLP), documented later in the docs lot; Langfuse stays on the weekly upstream watch.

## Open questions

- The Guide is the only conversational role: whether it runs on the same engine loop (one run per message) or needs a session (one run per conversation) is for its own spec.
- The Nutri's perimeter (cloud cost, Kubernetes cost, model cost through the gateway) is still open on the concept side.
