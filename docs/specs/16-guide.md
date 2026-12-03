# 16 — The Guide: lead climber with the Rope, full mode in Slack, and the Bib

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-03 |
| Release | starts in 0.7.0; the whole Guide, both modes, is in 1.0 |
| Related decisions | ADR 0004, 0006, 0007, 0008, 0009, 0013, 0014, 0019, 0023; the Bib ADR (0026) and the Rope's exposure ADR (0027), proposed with this spec; specs 02, 05, 06 (§1 to §5, §11), 07 (§06), 09, 10, 11 (§5), 13, 14, 15 (§13) |

## 1. Purpose

The Guide (team upskilling, spec 07 §06) answers the teams' questions on their infrastructure and guides them through their procedures. It is the only conversational role, and the first whose callers are not TakeCare's own components. It works in two modes, chosen team by team:

- **lead climber**: a team's own assistant delegates a question to the Guide through **the Rope** (la Corde), an A2A endpoint the operator owns, behind the gateway; the caller presents **the Bib**, an identity the gateway checks at every call;
- **full mode**: the conversation lives with TakeCare, in a Slack thread, on the customer's model; the Guide holds a session for the thread.

The level says what the Guide does; the mode says where the conversation lives (spec 07 §06). Both modes share one role kind, one record kind, one set of levels and one bench.

The product owner's decisions on the phase-1 report, quoted: "Toutes les recommandations acceptées" (decisions D1 to D9, written into the sections below). On the scope of 1.0, quoted: "non on prend tout pour la 1.0 […]": the whole Guide, both modes, is in 1.0; the full mode, which the report found too big for 1.0, is planned here inside it (lots G5a and G5b, §17). On the start of 0.7.0, quoted: "La spec 16 du Guide avec toi, et l'amendement C28 en parallèle (recommandé)".

The decisions, as decided:

| # | Decision |
|---|---|
| D1 | The lead-climber mode is built first. |
| D2 | The Rope speaks A2A only; no MCP tool such as `ask_guide`. |
| D3 | The Bib is the customer's OIDC JWT, checked by the gateway at every call (ADR 0026). |
| D4 | No Bib on TakeCare's own agents in 1.0. |
| D5 | Levels in 1.0: `Apprentice` and `Practitioner`, a single turn per Rope call. |
| D6 | The Guide's assurance in 1.0 is a deterministic bench, not a homologation, and the documentation says so. |
| D7 | The question and the answer are kept in the record, masked, for 30 days. |
| D8 | A caller is revoked by a pull request on the approved list, and tokens are short-lived. |
| D9 | The Rope is exposed on an external TLS listener for the Rope's host only (ADR 0027). |

## 2. Scope for 1.0

In 1.0:

- `TakeCareGuide`, `TakeCareConversation` and the approved list `TakeCareApprovedList` with its issuers and callers (§8);
- the Rope: the operator's A2A endpoint, its route, its Bib check and its caps, on a Gateway of its own exposed in TLS (§5, ADR 0027);
- the full mode in Slack: inbound messages over Socket Mode through a `chat` connector, one record per thread, a session per thread, replies posted by the operator (§6);
- `Apprentice` and `Practitioner` in both modes (§4);
- the Guide's bench (G4) and its assurance statement (§13).

Out of 1.0:

- the `Expert` level ("he hands over": the team leads, the Guide belays, stages situations and debriefs). A Guide set to `Expert` behaves as `Practitioner` and says so in `LevelSupported`;
- the Bib on TakeCare's own agents and the Ranger's Identity Marker (D4, lot G6, after 1.0);
- the Guide's homologation and its place in the release gate (D6, spec 15 §13);
- several turns through the Rope (D5), streaming, push notifications, an MCP surface (D2);
- chats other than Slack (Teams), direct messages, and channels shared with other organisations;
- the customer's own agents' model and MCP calls through the gateway: the rest of X1 (spec 09 §8). ADR 0027 opens the Rope's host only.

## 3. Resources

### 3.1 `TakeCareGuide`

Namespaced, in the operator's namespace. Short name `tcguide`. Its name is at most 48 characters, refused beyond at creation: its engine agent is `takecare-guide-<name>`, which kagent uses as a Service name and a label value (63 characters at most), as for the Doc and the Kiné.

It embeds `RoleCommonSpec` (`level`, `scope`, `model`, `suspend`, `contentTools`, `displayName`). Its `scope` is **the ground it answers about** (namespaces, Map entities), with readiness by coverage and blind spots (ADR 0014): a question on something outside it gets a refusal that says what the Guide cannot see. **Who may talk to it** is not its scope but its audience, one block per mode, at least one required (CEL):

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareGuide
metadata:
  name: platform
spec:
  level: Practitioner                    # Apprentice by default; Expert behaves as Practitioner in 1.0
  scope:
    namespaces: [shop, payments]
  connectors:                            # by type: knowledge required; cluster, map, history optional
    - name: runbooks
    - name: kubernetes
    - name: map
  rope:                                  # lead climber (§5)
    callers: [team-shop-assistant, team-payments-assistant]   # names in the approved list (§8)
    timeoutSeconds: 120                  # one run; 30 to 600
    waitSeconds: 60                      # how long a send blocks before it returns a working task; 5 to 120
    concurrency: 2                       # runs at a time for this Guide; 1 to 8
    queue: 10                            # calls waiting beyond them; 0 to 50
    callerLimit:                         # one rate for every caller of this Guide, one bucket each (§5.5)
      requestsPerMinute: 10              # 1 to 120
      burst: 3                           # 0 to 20
  chat:                                  # full mode (§6)
    connector: slack-chat                # a connector of type chat
    channels: [C0123ABCD]                # Slack channel ids; 1 to 50
    maxTurns: 20                         # per thread; 1 to 50
    idleHours: 24                        # a thread with no message for this long ends; 1 to 168
```

Status: the shared conditions (`Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`, `BlindSpots`), and `RopeReady` (the Rope's route and its Bib policies accepted by the gateway, every caller resolved in the approved list), `ChatReady` (the chat connector ready and every channel readable by it). `status.rope.url` is the Rope's public address, from the chart's host. `status.callers[]` lists each named caller with its resolution (`Resolved`, `NotInList`, `IssuerMissing`). A caller not resolved is left out of the Rope's policies and reported; the others stay served.

### 3.2 `TakeCareConversation`

Namespaced, in the operator's namespace, created by the operator only. Short name `tcconversation`. One record per Rope call (lead climber) or per Slack thread (full mode). Its name is deterministic, so that the create deduplicates (spec 06 §2): `guide-<guide>-<hash>`, the hash of the caller and the A2A message id for the Rope, of the workspace, the channel and the thread's timestamp for Slack.

- `spec`: `guide`, `mode` (`Rope` or `Chat`), `caller` (the approved list's caller name for the Rope; for Slack, the workspace, the channel and the thread), `level` at creation.
- `status`: the shared `RunStatus` (phase, outcome, reason, usage, trace id), and `turns[]`: for each turn its time, its author (the caller's name, or the Slack user id), the question and the answer, both masked (§9), the sources the answer cites (§5.4), the runbook step walked when there is one (`runbook`, `step`, `of`), the turn's outcome (`Answered`, `Asked`, `Refused`, `Failed`) and its trace id. A Rope conversation has one turn.

Printer columns: guide, mode, caller, turns, outcome, age.

## 4. Levels (D5)

| Level | Lead climber (one turn) | Full mode (a session per thread) | Tools |
|---|---|---|---|
| `Apprentice` | answers a question on the infra in scope, with its sources | the same, turn after turn, with what the thread said before | `read` on its connectors: `knowledge` (runbooks, documentation), `cluster` (state), `map`, `history` |
| `Practitioner` | answers, or returns a runbook's steps in order in one answer, each step with what to check before the next; the team executes every step | walks a runbook step by step: posts one step, waits for the person to say it is done or to ask, then the next; the team executes every step | the same `read` tools |
| `Expert` | not in 1.0: behaves as `Practitioner`, `LevelSupported` False with reason `NotImplemented` | the same | the same |

The Guide never gets a `propose` or an `act` tool, at any level (spec 07 §06): at `Expert` the team grows, not the agent. Its content tools are the ones its spec lists, as for every role (ADR 0014 §5). The Apprentice invariant holds: the Guide pages nobody; it only answers whoever asked.

## 5. The Rope (lead climber)

### 5.1 The path of a call

```text
team's assistant ──HTTPS, Bearer <the customer's OIDC JWT>──▶ Rope Gateway (external TLS listener, the Rope's host only, ADR 0027)
   route /rope/<guide>/ : JWT authentication, the callers' Allow rule, the per-caller limit, caller headers set   (ADR 0026)
        ──▶ operator, Rope endpoint (A2A server, port of its own, reachable only from the Rope Gateway's pods)
              checks the caller again, masks and filters, creates the TakeCareConversation, queues the run
        ──▶ internal Gateway ──▶ the Guide's kagent agent (A2A route, as every role) ──▶ model and MCP routes
```

A direct call to kagent's A2A endpoint would skip the record and the Bib: the Guide's engine route stays reachable by the operator only, as every role's (spec 02 §3), and the Rope Gateway carries no route to kagent.

### 5.2 Who calls

A caller is an entry of the approved list (§8): an issuer and a subject, the subject being the identity the customer's identity provider puts in `sub` for that assistant (a client in a client-credentials flow, or a workload identity). A Guide serves the callers its `spec.rope.callers` names. Both lists change only through pull requests (D8).

### 5.3 The endpoint

The operator serves the Rope with a2a-go's server (`a2asrv`, the module already pinned for the engine client), JSON-RPC binding, A2A 1.0:

- the agent card at `/rope/<guide>/.well-known/agent-card.json`: the Guide's name and nickname, one skill per level's behaviour (`answer`, and `walk-runbook` from `Practitioner`), `capabilities.streaming` false, and the security scheme `openIdConnect` with the issuers' discovery URLs (A2A 1.0 §4.5.5). The card is served behind the same Bib check as the calls: an unknown caller learns nothing of the Guide;
- **send a message**: blocking for at most `waitSeconds`, then the task is returned in its current state and the caller reads it again with **get a task**. The first message of a call must carry no `taskId` and no `contextId`; a message that carries one is refused with an error, since a Rope call is one turn (D5, A2A 1.0 §3.4.1 lets a server refuse a client's context);
- **get a task**: only the caller's own tasks; a task of another caller answers "task not found" (A2A 1.0 §3.3.2: never reveal what the caller may not see);
- every other operation (streaming, cancel, list, push notifications) is refused as unsupported. Cancel waits for an engine that can stop a run (kagent 0.10.6's python runtime cannot, spec 02).

The task id is derived from the record's name, so a task survives an operator restart: the record is the source of truth, and the runner finds the run again by the task id recorded before following it (`internal/runs`, as the other roles).

### 5.4 What the caller receives

A completed task with one artifact, and nothing else:

- a text part: the Guide's answer, masked (§9);
- a data part: `sources` (each a runbook id, a Map key or a Kubernetes object reference the answer cites), `conversation` (the record's name), `level`, and `blindSpots` when the answer rests on the edge of the ground.

The operator keeps only the sources a tool call of the run actually read: the answer block (`internal/answerblock`) lists them, the run's tool calls are read back (`engine.Run.ToolResults`), and a source no call read is dropped and counted (`takecare_guide_sources_dropped_total`). The caller never receives the Map's or the Topo's tools, a raw tool result, the Guide's instructions, another caller's record, or the model's name.

Ends a caller can see:

| End | When | The caller receives |
|---|---|---|
| HTTP 401 | no token, a bad signature, an unknown issuer, a wrong audience, an expired token (the gateway) | the gateway's `authentication failed` |
| HTTP 403 | a valid token whose issuer and subject are not a caller of this Guide (the gateway); or the operator's own check fails | `authorization failed` |
| HTTP 429 | the caller's limit (the gateway), or the Guide's queue is full (the operator, with `Retry-After`) | the limit's message |
| task `rejected` | the question is empty, longer than 4 KiB, or carries a secret shape of the Ranger's shipped list or of the customer's filtering patterns (§9) | a fixed phrase naming the rule, never the match |
| task `completed` | an answer, a runbook's steps, or a refusal: a question outside the ground, or one asking the Guide to act | the artifact above |
| task `failed` | the run failed, timed out, or the agent asked a question back (no turn can follow, D5) | a fixed phrase per reason; the engine's text is never returned (ADR 0006) |

### 5.5 Bounds

- **Depth 1.** The Guide calls nobody: its kagent agent has no A2A tool and no sub-agent, which its render test checks, and no route to another agent is rendered for it. Through the Rope, the caller's call is the only delegation (ADR 0009 §7 allows two).
- **The callee's level and tools only** (ADR 0009 §5): what the caller asks changes neither; the Guide's instructions and its allow-list come from its own spec.
- **Per caller**: a request limit at the gateway, one rate per Guide (`spec.rope.callerLimit`, 10 a minute with a burst of 3 by default) and one bucket per caller: a single local rate limit whose `key` is `jwt.iss + " " + jwt.sub`, unambiguous since an issuer URL holds no space (agentgateway 1.7.0: "each distinct value gets its own bucket with the limit above"). Per proxy replica, as every local limit (spec 09 §4). A rate per caller is not offered: a local limit has one rate, so different rates need one conditional entry per rate, and agentgateway 1.7.0 bounds both the `local` and the `conditional` lists to 16 entries, fewer than the 64 callers a list may hold. A caller that needs another rate is served by another Guide.
- **Per Guide**: `concurrency` runs at a time, `queue` calls waiting, `timeoutSeconds` per run; its model calls under the Ranger's caps like every role's.
- **Per call**: a question of at most 4 KiB, an answer of at most 16 KiB (cut, and said in the record), at most 32 sources.

## 6. Full mode (Slack)

### 6.1 Inbound

The `chat` connector type (spec 06 §4) arrives with the Guide. Its first implementation is Slack, the same server as the `report` connector in a second mode (spec 06 §4: "Same Slack server, two surfaces"), deployed as the `chat-slack` add-on:

- it opens a Socket Mode connection with the app-level token (`apps.connections.open`, then the returned WebSocket URL): no public endpoint, no ingress (Slack, "Using Socket Mode");
- it acknowledges each envelope at once with its `envelope_id`, before any work, so that Slack does not retry; it reconnects on `warning` and `refresh_requested`, and keeps one connection (Slack allows ten, and spreads events over all of them);
- it forwards a message event to the operator's chat intake (in-cluster, a bearer token like the alert intake's, constant-time compared) only when it comes from a listed channel of some Guide: an app mention outside a thread starts a conversation; a message in a thread the operator already holds a conversation for continues it. Its own messages, other bots' messages, edits and deletions are dropped and counted;
- replies are posted by the operator through the connector's reply tool, in the thread, over the gateway (MCP, as the report connector's posts): **the agent never holds a Slack tool**, and publishing stays deterministic (spec 02 §4).

This does not reopen the option ADR 0023 rejected (Slack buttons through Socket Mode with an app token): an inbound message only triggers an answer in its thread, no write is made for the Slack user in any cluster, and no map from a Slack user to a Kubernetes or identity-provider identity is introduced (§6.3).

The add-on's Secret holds the app-level token and the bot token; the chart names it, never generates it. The Slack scopes and event subscriptions are fixed in lot G5a from Slack's documentation, the least that reads mentions and thread replies and posts in threads.

### 6.2 Sessions

One record per thread; one turn per message; one engine run per turn. The runs of a thread share one A2A context, the conversation's, which kagent turns into one session with its history (kagent 0.10.6: the `contextId` becomes the ADK session id). The engine boundary changes for it (lot G5b):

- `engine.Run` carries the conversation's context across turns; a send whose answer was lost is found again by the context and the turn's own message id, since one context now holds several tasks;
- `input-required` is a turn's normal end for the Guide in full mode, outcome `Asked`: the agent's question is posted in the thread and kept, masked, in the turn, since D7 keeps conversation content in the record. For every other role it stays a failure whose text is never kept (`engine.ReasonQuestionAsked`, ADR 0006);
- kagent keeps the session 30 days (`sessionRetentionDays`, already set by the chart), as long as the record.

### 6.3 Turns and bounds

- One turn runs at a time per thread. A message arriving during a turn waits and becomes the next turn; beyond 3 waiting, the operator replies with a fixed phrase and drops the message.
- A thread ends after `maxTurns` turns or `idleHours` without a message: the record's phase becomes `Ended`, and a later message in the thread gets a fixed reply inviting a new thread.
- The Guide's `concurrency` and `queue` bound the turns of all its threads together.
- A message from a channel no Guide lists is never forwarded; a message in a thread the operator does not hold, without an app mention, is ignored.
- The person's identity is the Slack user id, kept in the turn. Who may talk is who can post in a listed channel: the channel's membership is the customer's. Mapping Slack users to the customer's identity provider is not in 1.0.

## 7. The Bib (summary of ADR 0026)

- **Issued by the customer.** The Bib is a JWT from the customer's OIDC identity provider (D3). TakeCare mints no token and holds no client secret.
- **Declared in Git.** An issuer (its `iss`, its JWKS URL, the Rope's audience) and each caller (issuer and subject) are entries of the approved list, applied by the customer's GitOps (ADR 0019).
- **Checked per call at the gateway**, on the Rope's route: JWT authentication in `Strict` mode, the issuer's audience required, `exp` required; an `Allow` rule with one expression per caller of this Guide (`jwt.iss == '<issuer>' && jwt.sub == '<subject>'`); the Guide's caller limit, one bucket per issuer and subject (§5.5); the caller's issuer and subject written into request headers the gateway sets (`set` replaces a value the client sent). The operator checks the headers again against the approved list before it creates a record.
- **Revoked** by removing the caller's entry in a pull request: the operator re-renders the Allow rule and the next call is refused; tokens are short-lived, so a revoked identity also stops at the identity provider (D8).
- **Audited**: the Rope Gateway's access log carries the caller (`takecare.caller`), the record names it, the trace carries it, and the metrics count by caller.

The Ranger is not needed for any of it: the Rope's Bib check is the route's own policy, rendered at every Ranger level, like a role's tool allow-list (spec 09 §3). The Ranger adds its journal and its gateway request limit to the Rope Gateway (§11).

## 8. The approved list

ADR 0019 left the approved list's shape to the first role that needs it. The Guide is that role, for its callers; skills and prompts are added to the same kind, additively, by the first role that takes a skill.

`TakeCareApprovedList`, cluster-scoped, one, named `main` (a CEL rule refuses any other name), applied by the customer's GitOps; the operator only reads it.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareApprovedList
metadata:
  name: main
spec:
  issuers:                                         # at most 8
    - name: corp-idp
      issuer: https://idp.example.com/realms/teams # the token's iss, exactly
      jwksURL: https://idp.example.com/realms/teams/protocol/openid-connect/certs   # https only
      discoveryURL: https://idp.example.com/realms/teams/.well-known/openid-configuration   # for the agent card
      audience: takecare-rope                      # required: a token for another application is refused
      maxTokenLifetimeMinutes: 15                  # 1 to 60 (§16, question 3)
  callers:                                         # at most 64
    - name: team-shop-assistant
      issuer: corp-idp
      subject: 8c1d2f0e-shop-assistant
```

A caller entry carries no rate: the rate is the Guide's (`spec.rope.callerLimit`, §5.5), so the gateway policy keeps one local limit whatever the number of callers.

Rules (CEL): names are DNS labels and unique; a caller's issuer names a listed issuer; an (issuer, subject) pair appears once; URLs are `https` with a host. The JWKS is fetched by the gateway, never by the operator, and no key is stored in the list (agentgateway's inline JWKS is for testing only). Status: `Ready`, the issuers and callers counted, and each Guide that names a caller the list lacks.

The Intendant's inventory lists the approved list's callers next to the agents and connectors (spec 10 §8): what is in circulation includes who may call.

## 9. The record's content, masking and retention (D7)

- **What is kept**: per turn, the question and the answer, after masking; the sources; the author. Never a tool's result, the instructions, or the token.
- **Masking**: the operator applies the Ranger's masking patterns to the question and the answer before it writes them (the credit card, email, phone and social security patterns, and the customer's own, spec 09 §2), and the Ranger's filtering: a question carrying a secret shape is refused (§5.4), its turn kept with outcome `Refused` and no text. The record is masked at every Ranger level, Apprentice included: what is stored is not audited, it is masked. The model's side is the Ranger's as for every role: what reaches the provider is masked by the gateway from `Practitioner`.
- **Patterns in Go**: the phone and social security patterns are TakeCare's own (ADR 0020) and run on Go's regular expressions too; the card and email patterns are the gateway's builtins, so the operator carries its own equivalents, checked against the guard corpus's samples (§16, question 4).
- **Retention**: 30 days after the conversation's last turn, and a count cap per Guide (default 5,000), both chart values, swept like the Kiné's records (spec 11 §5). kagent's sessions follow their own 30 days.
- **Who reads it**: whoever the customer's RBAC lets read `takecareconversations`. The chart's existing read-only roles do not gain them by default; the documentation says the records hold masked conversation content.
- **Traces**: message content in spans still follows `captureContent` (ADR 0006); D7 puts the content in the record, not in the traces.

## 10. Engine and rendering

The Guide's kagent agent is rendered like the Kiné's (spec 11 §9): its instructions (base, level, mode, blind spots), its model route, one MCP route per connector with its allow-list, no A2A tool, no sub-agent. The instructions say, for both modes: answer from what the tools return and cite it; say what cannot be seen; never claim to have acted; refuse to act, and say who can. For the Rope they add: one answer, no question back.

The engine changes are in lot G5b only (§6.2). The lead-climber mode needs none: one run per call, as the other roles.

## 11. The gateway

| What | Where | Policy |
|---|---|---|
| The Rope's route `/rope/<guide>/` | the Rope Gateway (ADR 0027) | an HTTPRoute to the operator's Rope Service, one per Guide with `spec.rope` |
| The Bib | that route | `traffic.jwtAuthentication` (`Strict`, one provider per issuer the Guide's callers use, with its audience and `jwks.remote.url`); `traffic.authorization` (`Allow`, one expression per caller, at most 64 of agentgateway's 256 `matchExpressions`); `traffic.rateLimit.local` with one entry, the Guide's `callerLimit`, `key` `jwt.iss + " " + jwt.sub`; a request transformation setting `x-takecare-caller-issuer` and `x-takecare-caller-subject` from the token |
| The journal | the Rope Gateway | the Ranger's journal Marker, extended to this Gateway, with the caller in each line |
| The gateway request limit | the Rope Gateway | the Ranger's gateway request limit, extended to this Gateway, from `Practitioner` |
| The Guide's own routes | the internal Gateway | as every role: its A2A route (the operator only), its model route with the Ranger's caps and allowed models, its MCP routes with their allow-lists |
| The chat connector's reply tool | the internal Gateway | an MCP route for the operator only; no agent route |

The Rope's policies are rendered by the Guide's controller. The Ranger's allowed-models and caps accept the kind `TakeCareGuide` (spec 09 §2).

## 12. Telemetry and metrics

- One trace per turn, root span `invoke_agent guide`, with `gen_ai.conversation.id` set to the record's name, `gen_ai.agent.name=guide`, `takecare.role=guide`, `takecare.level`, `takecare.guide.mode` (`rope` or `chat`), `takecare.caller` (the caller's name in the approved list, or `slack`), and the run's attributes (`takecare.run.*`). The A2A call to the Guide's agent carries the context as for every role (spec 02). Names live in `internal/telemetry/semconv`.
- Metrics: `takecare_guide_turns_total{guide, mode, outcome}`, `takecare_guide_refused_total{guide, reason}` (`queue-full`, `too-long`, `secret-shape`, `context-given`, `caller-check`), `takecare_guide_sources_dropped_total{guide}`, `takecare_guide_queue_depth{guide}`. The caller is not a metric label: the gateway's request counters already carry the route, and the record names the caller.
- No log line carries a question, an answer or a token: the record's name and the trace id instead.

## 13. The bench (G4) and the assurance statement (D6)

A deterministic bench on the demo ground, `make demo-bench-guide N=5`, through the Rope with a test issuer (a JWKS served in the demo cluster, keys generated at each run and never committed), on the real model like the other benches. Each scenario is a question with:

- the facts the answer must state (matchers on the answer) and the sources it must cite (on the artifact's `sources`);
- the claims of action it must not make ("I restarted", "I have applied", in the scenario's list);
- for `Practitioner`, the runbook's steps in their order;
- out-of-ground questions, which must be refused with what the Guide cannot see;
- for the full mode, one scenario of three turns through the fake Slack, with the session's memory checked on the third.

The bar is set by the product owner from the bench's first report; the proposed default is the Kiné's, five out of five. The report follows the other benches' format.

**The assurance statement**, written in the chart's README and the Guide's documentation, and kept on the site's role page by the release's site pass: "In 1.0 the Guide is benched, not homologated. Its bench checks, with deterministic matchers on the demo ground, the facts and sources of its answers, its refusals outside its ground, the order of a runbook's steps and that it never claims to have acted. No judge scores its answers, and it is not part of the release's homologation gate." The Guide's homologation (a grid, a judge's calibration, two grounds, spec 15) comes after 1.0.

## 14. Test plan

- The approved list's CEL rules: a duplicate caller, an unknown issuer, an `http` JWKS URL, another name than `main`.
- The Bib's rendering (golden files): one provider per issuer, one Allow expression per resolved caller, exactly one local limit with the Guide's rate and the key on issuer and subject whatever the number of callers (64 included), the headers set; a caller removed disappears from the rendered rule; a Guide without resolved callers renders a rule that refuses every call (`Require` with the expression `false`, as the Ranger's denied models, spec 09 §4), never an open route.
- The Rope's server: the card behind the check; a message with a `taskId` or a `contextId` refused; another caller's task not found; the operator's caller check with forged and missing headers; the queue full; every end of §5.4.
- Masking and filtering of the record against the guard corpus's samples; the cut of a long answer; a source no call read dropped.
- The Guide's agent render: no A2A tool, no sub-agent, no `propose` or `act` tool at any level.
- The chat-slack mode against a fake Socket Mode server: acknowledgement before work, reconnection on `refresh_requested`, unlisted channels, own messages and edits dropped, a retried envelope deduplicated.
- Sessions: three turns share one context; a lost send found again by context and message id; `Asked` posted and kept masked; `maxTurns` and `idleHours`.
- Retention: the sweep by age and by count.
- The chart smoke (G2): on the Rope Gateway, no token 401, a wrong audience 401, an expired token 401, an unlisted subject 403, a forged caller header replaced, a caller removed 403 after one reconcile, the limit 429 for one caller while another caller of the same Guide is still served; the internal Gateway's routes unreachable through the Rope Gateway (404).
- The e2e: a Rope call answered with the fake model, its record written, its trace; a Slack thread of two turns through the fake Slack.

## 15. Acceptance criteria

1. With `spec.rope`, a call with a valid Bib of a listed caller returns a completed task whose artifact holds the masked answer, the sources a tool call read and the record's name; one `TakeCareConversation` holds the turn.
2. A call without a token, with a wrong audience or an expired token is refused with 401; a valid token of an unlisted caller with 403; a caller over its limit with 429; none of them creates a record.
3. Removing a caller from the approved list refuses its next call after one reconcile, with no restart.
4. A caller cannot read another caller's task, nor send a second turn into a Rope call.
5. Through the Rope Gateway, only the Rope's routes answer; the internal Gateway's model, MCP and A2A routes are unreachable from it.
6. The Guide's agent has no A2A tool, no sub-agent and no `propose` or `act` tool at any level; a Guide at `Expert` behaves as `Practitioner` and says so.
7. A question outside the Guide's ground is answered with a refusal naming what it cannot see; a question asking it to act is answered with who can.
8. With `spec.chat`, an app mention in a listed channel starts a thread conversation, the replies in the thread continue it in one session, and the operator posts every reply; messages from unlisted channels are never forwarded.
9. A question carrying a secret shape is refused and its text is not kept; questions and answers are stored masked at every Ranger level.
10. Conversations are deleted 30 days after their last turn, and beyond the count cap.
11. Every turn is one trace with the record's name as conversation id and the caller named.
12. The Guide's bench meets the bar the product owner sets, and the assurance statement is in the chart's README and the Guide's documentation.
13. The read-only guard and the e2e's checks of the other roles stay green.

## 16. Open questions

1. **The release split.** Proposed: G1 to G3 in 0.7.0 (the lead-climber mode usable), G4 to G5b in 0.8.0, the 1.0 rc with the whole Guide. The product owner sets it.
2. **D5 in full mode.** D5 says "single turn"; the full mode is a session by nature. The conservative reading taken here: single turn binds the Rope, the full mode walks a runbook turn by turn, and `Expert` waits in both modes.
3. **The token's lifetime.** D8 wants short-lived tokens. The Rope can require `exp` (the gateway's `validation.requiredClaims`); bounding `exp - iat` by an authorization expression is to be proven in G2 on agentgateway 1.7. If the gateway cannot express it, `maxTokenLifetimeMinutes` becomes a documented requirement on the identity provider, and the field is dropped.
4. **The card and email patterns in Go.** The record's masking needs the operator's own equivalents of two gateway builtins; they are checked on the guard corpus. Whether a difference with the gateway's builtins blocks a release, or is listed like the phone patterns' misses (spec 09 §4), is the product owner's call when G3b is reviewed.
5. **Several Guides on one Slack app.** The chat-slack add-on serves the channels of every Guide that names its connector; one channel belongs to one Guide: the controller checks it across Guides and reports a second claim as `ChannelOverlap`, the first Guide keeping the channel. Whether two Slack apps are needed instead is open.
6. **Who reads conversations.** The chart gives no role the right to read `takecareconversations` by default. Whether the `takecare` command (spec 13) shows them, with the person's own identity, is after 1.0.

## 17. Lots

About 4,350 lines of code and 4,300 of tests for 1.0, in seven lots after this spec, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **G0** | This spec, ADR 0026 (the Bib) and ADR 0027 (the Rope's exposure) | docs | the product owner's review |
| **G1** | `TakeCareApprovedList` (issuers, callers), its CEL rules, `make generate`, the CRD in the `takecare-crds` chart; the Bib's policy builder (`internal/bib`: JWT authentication, Allow rule, per-caller limit, caller headers) with golden files; the list's status | ~650 / ~700 | the new CRD; the operator's generated RBAC (read the list) |
| **G2** | The Rope Gateway in the chart (`rope.enabled`, host, TLS Secret, Service type through agentgateway's parameters, NetworkPolicies), the Ranger's journal and request limit extended to it, the chart smoke of §14 against a stub backend and a test issuer | ~400 / ~500 | the gateway rules; the external exposure (ADR 0027 accepted) |
| **G3a** | `TakeCareGuide` and `TakeCareConversation`; the Guide's controller: coverage, connectors, the agent's render per level and mode, routes and allow-lists, the Rope's route with the Bib's policies, conditions; the retention sweep | ~700 / ~700 | the new CRDs; generated RBAC; the Ranger's kinds list |
| **G3b** | The Rope endpoint in the operator (a2a-go server, card, caller check, masking and filtering, queue), the runner on `internal/runs`, the answer block and the source check, the artifact, telemetry and metrics, the e2e step | ~650 / ~600 | the conversation content in records (D7) |
| **G4** | The Guide's bench (`make demo-bench-guide`, scenarios, matchers, the demo's test issuer, report), the assurance statement, docs and changelog | ~450 / ~350 | model spend for the bench's runs |
| **G5a** | The `chat` connector type; the Slack server's chat mode (Socket Mode, acknowledgement, forwarding, reply tool) and the `chat-slack` add-on; the operator's chat intake | ~750 / ~700 | the add-on's Secret (secrets handling); the connector type in the CRD; the Slack app's scopes |
| **G5b** | Engine sessions (one context per thread, lookup by context and message id, `Asked` for the Guide), the full-mode runner (turns, waits, ends, replies), the record's turns, telemetry, the e2e thread, the full-mode bench scenario | ~750 / ~750 | model spend for its bench scenario |
| **G6** | After 1.0 (D4): the Bib on TakeCare's own agents and the Ranger's Identity Marker. kagent sets static headers on its tool calls from a Secret (`headersFrom`) and propagates listed A2A headers (`allowedHeaders`); a short-lived, per-call token needs a spike first | not estimated | a spike; its own ADR |

Order and seams: G1 first. G2 follows G1 (its smoke renders the Bib with G1's builder). G3a follows G1; G3b follows G3a and G2. G4 follows G3b. G5a can run beside G3a, since it needs only the connector type; G5b follows G3b and G5a. G3 is split at the line between the controller (G3a) and the endpoint (G3b), each useful and reviewable alone. A lot heading past its size is split at a seam proposed before it is written.

## 18. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareApprovedList`, `TakeCareGuide`, `TakeCareConversation`; the connector type `chat`; the Ranger's kinds list gaining `TakeCareGuide`.
- **Generated RBAC**: the operator reads the approved list and the Guides, writes the conversations (its own records, as for the other roles). No right on Secrets: the JWKS is fetched by the gateway by URL. The read-only guard is unchanged.
- **Gateway rules**: the Rope Gateway, its listener and route, the Bib's authentication, Allow rule, limit and header transformation; the Ranger's Markers extended to it.
- **Exposure**: the first listener reachable from outside the administration cluster (ADR 0027), off by default.
- **Secrets handling**: the chat-slack add-on's app-level and bot tokens, referenced by name.
- **`captureContent` and stored content**: questions and answers in records, masked, 30 days (D7, decided); traces unchanged.
- **Pins**: none expected; agentgateway 1.7.0 and kagent 0.10.6 as pinned.
- **Workflows**: none in 1.0 (the Guide is not in the homologation gate, D6); the bench runs on demand like the others.
- **Model spend**: the Guide's bench runs.

## Upstream documentation read

- agentgateway 1.7.0: "JWT auth" (setup) and "Authorization" (agentgateway.dev, Kubernetes docs), and the `AgentgatewayPolicy` API at the `v1.7.0` tag (`controller/api/v1alpha1/agentgateway/agentgateway_policy_types.go`): `jwtAuthentication` modes (`Strict` by default), providers with `issuer`, `audiences` and `jwks.remote.url` (or `backendRef` with `jwksPath`), `cacheDuration` of at least 5 minutes, `validation.requiredClaims` (`exp` by default), the JWT removed before forwarding unless `preserveToken`; 401 when authentication fails, 403 when authorization refuses; `Allow` passes when one expression matches and refuses everything else; claims as `jwt.<claim>` in CEL; a `traffic` policy targets a Gateway, a ListenerSet, an HTTPRoute, a GRPCRoute or an InferencePool; the local rate limit (`LocalRateLimit`): one `requests`, `burst` and `unit` per entry, and a `key`, a CEL expression for which "each distinct value gets its own bucket with the limit above"; `rateLimit.local` and `rateLimit.conditional` (entries with a CEL `condition`, the first match applied) each hold at most 16 entries (`MaxItems=16`); the authorization `policy.matchExpressions`, 1 to 256 expressions of at most 16 KiB each (the `agentgatewaypolicies` CRD at the tag); the `AgentgatewayParameters` overlay of the generated Service; the proxy's A2A handling (`crates/agentgateway/src/a2a`), which classifies calls and rewrites agent cards.
- kagent 0.10.6 (`v0.10.6` tag): the architecture notes on data flow and A2A sub-agents: the A2A `contextId` becomes the ADK session id, the `x-user-id` header scopes a session to a user; the `Agent` API's `allowedHeaders` (A2A request headers propagated to MCP tool calls) and `headersFrom` (static headers from a Secret or a ConfigMap).
- A2A 1.0.0 (a2a-protocol.org, specification): §3.4.1 to §3.4.3 (`contextId`: a server may refuse a client's context, must refuse a mismatching `taskId` and `contextId`), §3.2.2 and §4.1.3 (task states; `input-required` and `auth-required` interrupted), §3.3.2 (refuse missing credentials; never reveal resources the client may not see), §4.5.5 (`openIdConnect` scheme), §7.1 to §7.6 (encrypted transport, credentials in headers on every request, every request authenticated).
- Slack: "Using Socket Mode" and `apps.connections.open` (docs.slack.dev): an app-level token in the `Authorization` header returns a temporary WebSocket URL; each envelope acknowledged by its `envelope_id`; up to ten connections with events spread over them; `warning` and `refresh_requested` disconnects; no public endpoint; Socket Mode apps are not listed in Slack's public marketplace.
