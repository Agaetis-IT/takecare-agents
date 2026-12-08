# 16 — The Guide: lead climber with the Rope, full mode in the `takecare` command, and the Bib

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-03 |
| Release | starts in 0.7.0 (lead climber); the full mode in 0.8.0; the whole Guide, both modes, is in 1.0 |
| Related decisions | ADR 0004, 0006, 0007, 0008, 0009, 0013, 0014, 0019, 0023; the Bib ADR (0026) and the Rope's exposure ADR (0027), proposed with this spec and accepted; the Bib sidecar ADR (0030), proposed with lot G6's plan and accepted; specs 02, 05, 06 (§1 to §5, §11), 07 (§06), 09, 10, 11 (§5), 13, 14, 15 (§4.4, §13), 15b, 17 (AGT-02, AGT-03) |
| Amended | Accepted: the Guide homologated in 1.0, the product owner's decision quoted in spec 15 §4.4 (D6, §2, §13, §15, §17, §18; spec 15 §4.4) |

## 1. Purpose

The Guide (team upskilling, spec 07 §06) answers the teams' questions on their infrastructure and guides them through their procedures. It is the only conversational role, and the first whose callers are not TakeCare's own components. It works in two modes, chosen team by team:

- **lead climber**: a team's own assistant delegates a question to the Guide through **the Rope** (la Corde), an A2A endpoint the operator owns, behind the gateway; the caller presents **the Bib**, an identity the gateway checks at every call;
- **full mode**: the conversation lives with TakeCare, on the customer's model; the Guide holds a session for the conversation. In 1.0 its channel is the `takecare` command: `takecare guide`, a conversation in the person's terminal, through the Rope with the person's own Bib (§6). Slack comes in a lot after 1.0 (G7, §6.5).

The level says what the Guide does; the mode says where the conversation lives (spec 07 §06). Both modes share one role kind, one record kind, one set of levels and one bench.

The product owner's decisions on the phase-1 report, quoted: "Toutes les recommandations acceptées" (decisions D1 to D9, written into the sections below). On the scope of 1.0, quoted: "non on prend tout pour la 1.0 […]": the whole Guide, both modes, is in 1.0; the full mode, which the report found too big for 1.0, is planned here inside it (lots G5a and G5b, §17). On the start of 0.7.0, quoted: "La spec 16 du Guide avec toi, et l'amendement C28 en parallèle (recommandé)". On the full mode's channel, quoted: "Le CLI d'abord dans la 1.0, Slack en lot après la 1.0 (recommandé)": in 1.0 the full mode's channel is the `takecare` command; Slack inbound is a lot after 1.0 (§6.5, §17).

The decisions, as decided:

| # | Decision |
|---|---|
| D1 | The lead-climber mode is built first. |
| D2 | The Rope speaks A2A only; no MCP tool such as `ask_guide`. |
| D3 | The Bib is the customer's OIDC JWT, checked by the gateway at every call (ADR 0026). |
| D4 | The Bib on TakeCare's own agents comes before 1.0, in a lot of its own (G6), after a spike: a projected ServiceAccount token presented by an agentgateway sidecar (ADR 0030, accepted), rendered at every Ranger level as a floor, declared at entry and attested by the Intendant. It replaces the earlier "no Bib on TakeCare's own agents in 1.0". With it, before 1.0, the Rope's caller rule becomes a single `Require` (ADR 0030, decision 10; lot B0). |
| D5 | Levels in 1.0: `Apprentice` and `Practitioner`, a single turn per Rope call. |
| D6 | Amended: the Guide is homologated in 1.0 (spec 15 §4.4, §13): a grid, a calibrated judge, two grounds, the release gate. Its deterministic bench stays the tuning measure between releases, and the documentation says which is which. It replaces "the Guide's assurance in 1.0 is a deterministic bench, not a homologation". |
| D7 | The question and the answer are kept in the record, masked, for 30 days. |
| D8 | A caller is revoked by a pull request on the approved list, and tokens are short-lived. |
| D9 | The Rope is exposed on an external TLS listener for the Rope's host only (ADR 0027). |

## 2. Scope for 1.0

In 1.0:

- `TakeCareGuide`, `TakeCareConversation` and the approved list `TakeCareApprovedList` with its issuers and callers (§8);
- the Rope: the operator's A2A endpoint, its route, its Bib check and its caps, on a Gateway of its own exposed in TLS (§5, ADR 0027);
- the full mode in the `takecare` command: `takecare guide`, a conversation in the terminal, through the Rope with the person's own Bib, one record and one session per conversation (§6);
- `Apprentice` and `Practitioner` in both modes (§4);
- the Guide's bench (G4), its homologation (`guide@Practitioner`, lead-climber mode, spec 15 lot P7) and its assurance statement (§13);
- the Bib on TakeCare's own agents, every role's included, and the Ranger's Identity Marker on it (D4, lot G6, §17.1).

Out of 1.0:

- the `Expert` level ("he hands over": the team leads, the Guide belays, stages situations and debriefs). A Guide set to `Expert` behaves as `Practitioner` and says so in `LevelSupported`;
- the homologation of the full mode's conversations (several turns): its scenario stays in the bench (spec 15 §13);
- several turns through the Rope (D5), streaming, push notifications, an MCP surface (D2);
- the full mode in Slack (Socket Mode inbound, the bot token, the channel scope, one record per thread): lot G7, after 1.0 (§6.5); chats other than Slack (Teams), direct messages, and channels shared with other organisations;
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
  rope:                                  # the Guide's A2A endpoint (§5)
    callers: [team-shop-assistant, team-payments-assistant]   # lead climber: assistants in the approved list (§8), one turn per call
    people: [alice, bob]                 # full mode: persons in the approved list (§8), through takecare guide (§6)
    timeoutSeconds: 120                  # one run; 30 to 600
    waitSeconds: 60                      # how long a send blocks before it returns a working task; 5 to 120
    concurrency: 2                       # runs at a time for this Guide; 1 to 8
    queue: 10                            # calls waiting beyond them; 0 to 50
    callerLimit:                         # one rate for every caller of this Guide, one bucket each (§5.5)
      requestsPerMinute: 10              # 1 to 120
      burst: 3                           # 0 to 20
    conversation:                        # full mode only (§6.3)
      maxTurns: 20                       # per conversation; 1 to 50
      idleHours: 24                      # a conversation with no turn for this long ends; 1 to 168
```

`callers` and `people` together name at most 64 entries; a name in `callers` must be an entry of kind `Assistant`, a name in `people` one of kind `Person` (§8). A Guide with no `people` has no full mode; one with no `callers` has no lead-climber mode.

Status: the shared conditions (`Ready`, `LevelSupported`, `ModelResolved`, `ConnectorsReady`, `EngineReady`, and `Degraded` with reason `BlindSpots` beside `status.blindSpots`, as the Doc's), and `RopeReady` (the Rope's route and its Bib policies accepted by the gateway, every named entry resolved in the approved list, the CA ConfigMap of each issuer behind a private CA present and holding PEM certificates, the Bib policy accepted whole, not only in part, and its caller rule within the gateway's 16384 characters, §11). `status.rope.url` is the Rope's public address, from the chart's host. `status.callers[]` lists each named entry, assistant or person, with its resolution (`Resolved`, `NotInList`, `IssuerMissing`, `WrongKind`). An entry not resolved is left out of the Rope's policies and reported; the others stay served.

### 3.2 `TakeCareConversation`

Namespaced, in the operator's namespace, created by the operator only. Short name `tcconversation`. One record per Rope call of an assistant (lead climber) or per conversation of a person (full mode). Its name is deterministic, so that the create deduplicates (spec 06 §2): `guide-<guide>-<hash>`, the hash of the caller and the A2A message id of the call, or of the conversation's first message in full mode. In full mode the record's name is also the conversation's A2A `contextId` (§6.2).

- `spec`: `guide`, `mode` (`LeadClimber` or `Full`), `channel` (`Rope` for the lead climber; `CLI` for the full mode in 1.0, `Slack` added by G7), `caller` (the approved list's entry name, assistant or person), `level` at creation.
- `status`: the shared `RunStatus` (phase, outcome, reason, usage, trace id), and `turns[]`: for each turn its time, its author (the approved list's entry name), the question and the answer, both masked (§9), the sources the answer cites (§5.4), the runbook step walked when there is one (`runbook`, `step`, `of`), the turn's outcome (`Answered`, `Asked`, `Refused`, `Failed`) and its trace id. A Rope conversation has one turn.

Printer columns: guide, mode, channel, caller, turns, outcome, age.

## 4. Levels (D5)

| Level | Lead climber (one turn) | Full mode (a session per conversation) | Tools |
|---|---|---|---|
| `Apprentice` | answers a question on the infra in scope, with its sources | the same, turn after turn, with what the conversation said before | `read` on its connectors: `knowledge` (runbooks, documentation), `cluster` (state), `map`, `history` |
| `Practitioner` | answers, or returns a runbook's steps in order in one answer, each step with what to check before the next; the team executes every step | walks a runbook step by step: gives one step, waits for the person to say it is done or to ask, then the next; the team executes every step | the same `read` tools |
| `Expert` | not in 1.0: behaves as `Practitioner`, `LevelSupported` False with reason `NotImplemented` | the same | the same |

The Guide never gets a `propose` or an `act` tool, at any level (spec 07 §06): at `Expert` the team grows, not the agent. Its content tools are the ones its spec lists, as for every role (ADR 0014 §5). The Apprentice invariant holds: the Guide pages nobody; it only answers whoever asked.

## 5. The Rope

### 5.1 The path of a call

```text
team's assistant, or takecare guide ──HTTPS, Bearer <the customer's OIDC JWT>──▶ Rope Gateway (external TLS listener, the Rope's host only, ADR 0027)
   route /rope/<guide>/ : JWT authentication, the callers' Require rule, the per-caller limit, caller headers set   (ADR 0026)
        ──▶ operator, Rope endpoint (A2A server, port of its own, reachable only from the Rope Gateway's pods)
              checks the caller again, masks and filters, creates the TakeCareConversation, queues the run
        ──▶ internal Gateway ──▶ the Guide's kagent agent (A2A route, as every role) ──▶ model and MCP routes
```

A direct call to kagent's A2A endpoint would skip the record and the Bib: the Guide's engine route stays reachable by the operator only, as every role's (spec 02 §3), and the Rope Gateway carries no route to kagent.

### 5.2 Who calls

A caller is an entry of the approved list (§8): an issuer and a subject, the subject being the identity the customer's identity provider puts in `sub`. An entry of kind `Assistant` is a team's assistant (a client in a client-credentials flow, or a workload identity), served in the lead-climber mode, one turn per call. An entry of kind `Person` is a person, whose `takecare guide` holds full-mode conversations (§6). A Guide serves the assistants its `spec.rope.callers` names and the persons its `spec.rope.people` names. Both lists change only through pull requests (D8).

### 5.3 The endpoint

The operator serves the Rope with a2a-go's server (`a2asrv`, the module already pinned for the engine client), JSON-RPC binding, A2A 1.0:

- the agent card at `/rope/<guide>/.well-known/agent-card.json`: the Guide's name and nickname, one skill per level's behaviour (`answer`, and `walk-runbook` from `Practitioner`), `capabilities.streaming` false, and the security scheme `openIdConnect` with the issuers' discovery URLs (A2A 1.0 §4.5.5). The card is served behind the same Bib check as the calls: an unknown caller learns nothing of the Guide;
- **send a message**: blocking for at most `waitSeconds`, then the task is returned in its current state and the caller reads it again with **get a task**. From an assistant, a message must carry no `taskId` and no `contextId`; a message that carries one is refused with an error, since a lead-climber call is one turn (D5, A2A 1.0 §3.4.1 lets a server refuse a client's context). From a person, the rules of the full mode apply (§6.2);
- **get a task**: only the caller's own tasks; a task of another caller answers "task not found" (A2A 1.0 §3.3.2: never reveal what the caller may not see);
- every other operation (streaming, cancel, list, push notifications) is refused as unsupported. Cancel waits for an engine that can stop a run (kagent 0.10.6's python runtime cannot, spec 02).

The task id is derived from the record's name, so a task survives an operator restart: the record is the source of truth, and the runner finds the run again by the task id recorded before following it (`internal/runs`, as the other roles).

### 5.4 What the caller receives

A completed task with one artifact, and nothing else:

- a text part: the Guide's answer, masked (§9);
- a data part: `sources` (each a runbook id, a Map key or a Kubernetes object reference the answer cites), `conversation` (the record's name), `level`, and `blindSpots` when the answer rests on the edge of the ground. For the command's output (§6.4), G5a's client reads in it `turn` (the turn's number in its conversation), `outcome` (`Answered`, or `Refused` for a refusal) and, when a runbook step was walked, `runbook` (`name`, `step`, `of`), and reads each source as a `kind` and a `ref`: this is the client's expectation, which G3b's endpoint confirms or changes.

The operator keeps only the sources a tool call of the run actually read: the answer block (`internal/answerblock`) lists them, the run's tool calls are read back (`engine.Run.ToolResults`), and a source no call read is dropped and counted (`takecare_guide_sources_dropped_total`). The sources kept and the runbook step's name then pass the Ranger's masking (§9): a source whose ref the masking changes is dropped and counted the same way, and a runbook step whose name it changes is dropped, so that nothing a tool returned reaches the record or the artifact unmasked. The caller never receives the Map's or the Topo's tools, a raw tool result, the Guide's instructions, another caller's record, or the model's name.

Ends a caller can see:

| End | When | The caller receives |
|---|---|---|
| HTTP 401 | no token, a bad signature, an unknown issuer, a wrong audience, an expired token (the gateway) | the gateway's `authentication failed` |
| HTTP 403 | a valid token whose issuer and subject are not a caller of this Guide (the gateway); or the operator's own check fails | `authorization failed` |
| HTTP 429 | the caller's limit (the gateway), or the Guide's queue is full (the operator, with `Retry-After`) | the limit's message |
| task `rejected` | the question is empty, longer than 4 KiB as sent or once masked (a mask is longer than what it hides), or carries a secret shape of the Ranger's shipped list or of the customer's filtering patterns (§9) | a fixed phrase naming the rule, never the match |
| task `completed` | an answer, a runbook's steps, or a refusal: a question outside the ground, or one asking the Guide to act | the artifact above |
| task `failed` | the run failed, timed out, or the agent asked a question back (no turn can follow, D5) | a fixed phrase per reason; the engine's text is never returned (ADR 0006) |

### 5.5 Bounds

- **Depth 1.** The Guide calls nobody: its kagent agent has no A2A tool and no sub-agent, which its render test checks, and no route to another agent is rendered for it. Through the Rope, the caller's call is the only delegation (ADR 0009 §7 allows two).
- **The callee's level and tools only** (ADR 0009 §5): what the caller asks changes neither; the Guide's instructions and its allow-list come from its own spec.
- **Per caller**: a request limit at the gateway, one rate per Guide (`spec.rope.callerLimit`, 10 a minute with a burst of 3 by default) and one bucket per caller: a single local rate limit whose `key` is `jwt.iss + " " + jwt.sub`, unambiguous since an issuer URL holds no space (agentgateway 1.7.0: "each distinct value gets its own bucket with the limit above"). Per proxy replica, as every local limit (spec 09 §4). A rate per caller is not offered: a local limit has one rate, so different rates need one conditional entry per rate, and agentgateway 1.7.0 bounds both the `local` and the `conditional` lists to 16 entries, fewer than the 64 callers a list may hold. A caller that needs another rate is served by another Guide.
- **Per Guide**: `concurrency` runs at a time, `queue` calls waiting, `timeoutSeconds` per run; its model calls under the Ranger's caps like every role's.
- **Per call**: a question of at most 4 KiB, an answer of at most 16 KiB (cut, and said in the record), at most 32 sources.

As built in G3b: the endpoint is served on the operator's Rope port (`--rope-port`, from `rope.backendPort`) by every replica, behind the Service `takecare-operator-rope`; it writes the record and the leader's runner runs it (`internal/runs`, one turn one run). Its caller check takes exactly one issuer header and one subject header and requires an entry of kind `Assistant` this Guide's `spec.rope.callers` names, resolved in the approved list as the Bib resolves it; a request without both headers, an unknown Guide and an unknown caller read the same 403 `authorization failed`, and only a known Guide's refusal is counted. A `Person` was refused with 403 until the full mode (G5b, 0.8.0): §6.3 says how the endpoint serves one since. A send names its record from the caller's entry and the message id, so a retried send finds its record and returns its task (the first send's question stands); a name that would collide with another caller's record, or with another message's (the record keeps a 128-bit digest of its caller and message id in the label `takecare.agaetis.fr/message`, compared at every send), is refused as invalid parameters. The queue is the count of the Guide's records Queued or Running: a send beyond `concurrency + queue` is refused with HTTP 429, `Retry-After: 10`, and no record. The bound is soft: the endpoint counts the records through the operator's cache, and every replica serves the calls, so concurrent sends may all pass it and a few more turns wait than `queue` says. The runner still runs at most `concurrency` turns of the Guide at a time, and the caller limit at the gateway bounds such a burst. A turn held back by its Guide's concurrency keeps its place, oldest first, and waits for a turn's end, a new turn or a five-second retry. Two refusals are added to §5.4's: an empty question, and a question the operator cannot mask (a customer's masking pattern that Go cannot compile: the record fails closed rather than keep the question unmasked), both `rejected` with their fixed phrase. The task's data part confirms G5a's client field by field: `conversation` (the record's name), `turn` (the turn's number, 1 for a lead-climber call), `outcome` (`Answered`, or `Refused` for the Guide's own refusal), `sources` (each a `kind` and a `ref`), `runbook` (`name`, `step`, `of`) when the answer walks one, and `blindSpots` (each an `entity` and a `reason`) on the edge; it also carries `level`, which the client does not read. The Guide says its refusal of a question outside its ground, or of one asking it to act, in its answer block (`"refused": true`): the turn is recorded `Refused` (its status, its `outcome` metric label) and the task is `completed` with the artifact, the refusal's text as the answer; a question the endpoint refuses stays a `rejected` task with its fixed phrase, which the client also reads as `Refused`. An answer on the edge of the ground is recorded in `status.degraded` with the reason `the answer rests on what the Guide cannot see`, from which the artifact's `blindSpots` are read: the operator's rights on conversations are its own records' create and status (G3a), with no `patch` of their metadata. The runner starts a turn once the Guide's `EngineReady` is True (not `Ready`, which also waits for the Rope's route), and a record whose question the endpoint never wrote within 30 seconds, or whose run outlived its timeout by 40 seconds with no runner holding it, ends `Failed`.

## 6. Full mode (the `takecare` command in 1.0)

### 6.1 `takecare guide`

In 1.0 the full mode's channel is the `takecare` command (spec 13): `takecare guide <guide>` opens a conversation in the person's terminal, the way `takecare training follow` shows an investigation (spec 13 §13.3). It is a client of the Rope, nothing more:

- **It calls the Rope as a caller, with the person's own identity.** The person is an entry of kind `Person` in the approved list (§8), named in the Guide's `spec.rope.people`. Each call carries the person's OIDC JWT from the customer's identity provider, their Bib (ADR 0026), checked by the gateway like an assistant's. The command reaches the Rope's public address over HTTPS and no other address: no model, no MCP server, no other gateway route, no agent's A2A endpoint. This is the one exception to spec 13 §2, which forbids the command to call a model, an agent, the gateway or an MCP server: lot G5a amends spec 13 §2 with it, and with the token command below (spec 13 §2 and §3.7), and with nothing wider (§18).
- **It writes nothing to any cluster.** The operator, behind the Rope, creates and updates the `TakeCareConversation` record, as for an assistant's call. The command reads at most the Guide's `status.rope.url` through its read-only client (spec 13 §6), and writes no file (§16, question 7). The `AGENTS.md` rule on the command's writes is unchanged: no write is added to it, and its write client's method-set test is untouched.
- **The person's token.** The command runs the person's own token command (for example the customer's OIDC login helper in its "print a token" mode) and reads the token from its standard output. It runs it again before a turn when the token expires within a minute. TakeCare ships no OIDC client and holds no client configuration of the customer's (§16, question 8). A token command that fails, or a token the gateway refuses (401, 403), stops the command with exit 2 and the gateway's phrase, never the token. Lot G5a amends spec 13 for it, conservatively:
  - **Its source is the process environment only.** The token command is named by `TAKECARE_GUIDE_TOKEN_COMMAND`, read from the process environment and never from a settings file (spec 13 §3.7): a settings file never makes the command run a program. `takecare guide` reads no settings file; a settings file line with the key is ignored by the commands that read one, with a warning on stderr naming the file and the line, never the value, and `takecare config view` shows the key from the environment only.
  - **No shell.** The value is split on spaces into a program and its arguments, with no quoting, no escape and no expansion (`$HOME` stays `$HOME`); empty fields from repeated spaces are dropped. The program is run directly, found on `PATH` when it has no `/`. An empty value is unset, and `takecare guide` stops with exit 2 naming the setting.
  - **Its environment is the process environment**, unchanged: no setting value, from a file or otherwise, is added to it (spec 13 §3.7). Its standard error is passed to the person's terminal; its standard output is read as the token and nothing else.
  - **The token is held in memory only** (spec 13 §2, "ask for, print or store a secret value", amended for this one credential): never written to disk, a log, a process argument, an environment variable or the screen, and never asked for at the prompt. The command keeps it only for its calls to the Rope.
- **The address.** `--url` gives the Rope's address; without it, the command reads the Guide's `status.rope.url` with the person's kubeconfig (only that call reaches the cluster, and the version-skew warning of spec 13 §3 applies to it). TLS is verified against the system's roots, plus the bundle `--ca-file` names. The address is the Rope's base: the command calls `/rope/<guide>/` on it, unless it already ends with that path, as G3a's `status.rope.url` does; it must be `https`, and the command refuses a redirect.

### 6.2 The conversation over the Rope

A conversation is one A2A context and one record; each turn is one message, one task and one engine run:

- the first message of a conversation carries no `taskId` and no `contextId`; the operator creates the record, starts the turn, and returns the task with the conversation's `contextId`, the record's name (A2A 1.0 §3.4.1: the server generates the context);
- each next message carries that `contextId` and no `taskId`. The operator accepts it only from the person who opened the conversation, while it is not ended and no turn of it is running; otherwise it answers with an error, and a context of another caller is answered as not found (A2A 1.0 §3.3.2). An assistant's message never carries a context (§5.3);
- each turn's task follows the lead climber's rules: blocking for at most `waitSeconds`, then **get a task**; the artifact of §5.4, with the turn's answer;
- the runs of a conversation share its context, which kagent turns into one session with its history (kagent 0.10.6: the `contextId` becomes the ADK session id). The engine boundary changes for it (lot G5b): `engine.Run` carries the conversation's context across turns, and a send whose answer was lost is found again by the context and the turn's own message id, since one context now holds several tasks;
- `input-required` is a turn's normal end in full mode, outcome `Asked`: the agent's question is returned to the person and kept, masked, in the turn, since D7 keeps conversation content in the record. For the lead climber and every other role it stays a failure whose text is never kept (`engine.ReasonQuestionAsked`, ADR 0006);
- kagent keeps the session 30 days (`sessionRetentionDays`, already set by the chart), as long as the record.

### 6.3 Turns and bounds

- One turn runs at a time per conversation; the command sends the next question only once the turn has ended.
- A conversation ends after `spec.rope.conversation.maxTurns` turns or `idleHours` without a turn: the record's phase becomes `Ended`, and a later message in it is answered with a fixed phrase inviting a new conversation. G5a's client expects that phrase as a `rejected` task whose data part carries `outcome: Ended`; G3b, which builds the endpoint, confirms or changes it.
- The Guide's `concurrency`, `queue` and `callerLimit` bound the turns of all its conversations and calls together: a person is one caller, with its own bucket.
- The person's identity is the subject of their token, matched to their entry in the approved list, which the turn names. Who may talk is who the list names and the Guide's `people` serves.

As built in G5b (0.8.0): the endpoint serves a person (an entry of kind `Person` the Guide's `spec.rope.people` names, its kind read from the approved list, never from the message) in full mode, and an assistant in lead-climber mode only. A person's first message, with no `contextId` and no `taskId`, opens the conversation: its record is named as a lead-climber call's (§5.3), with mode `Full` and channel `CLI`, and its name is the `contextId` of every turn. Each turn's task id is the record's name, a dot and the turn's number (`guide-platform-3f9a1c2e.2`), so that a turn's task survives an operator restart like a call's; get a task reads a person's turns only, and an assistant's calls only. A next message carries the `contextId` and no `taskId`: a message with a `taskId` is refused as invalid parameters (reason `context-given`); a context that is not one of the person's conversations of this Guide (another person's, a lead-climber record, an unknown name) is answered "task not found" (`context-unknown`); a message while the conversation's last turn is queued or running is refused as an invalid request (`turn-running`), and two messages sent at once add one turn, the record's status being written under an optimistic lock. A message after the conversation's end is answered, with no turn recorded, by a `rejected` task carrying the phrase "this conversation has ended: start a new one" and a data part with `outcome: Ended`, `conversation` and `turn`, as G5a's client expects (`conversation-ended`). A conversation has ended once its phase is `Ended`, or, with no turn running, once it holds the Guide's `maxTurns` turns, its stored turns reach 1 MiB, or its last turn ended `idleHours` ago: the endpoint applies the rule at each message, and the operator writes `Ended` (when the last turn ends at `maxTurns` or past 1 MiB, at the idle end, or once the Guide is gone) and logs the cause (`max-turns`, `stored-size`, `idle`, `guide-gone`) with the record's name and no content; the record's `reason` stays its last turn's, which that turn's task reads. The size bound is the turns as the API server stores them (JSON): the CRD bounds a turn in characters, not bytes, at about 38,000 (a question of 4,096, an answer of 16,384, 32 sources of 512), which is about 38 KB when they are ASCII and up to about 220 KB if every character needed a six-byte JSON escape, so the CRD's 50 turns could pass the cluster store's default 1.5 MiB limit on an object, after which the write of a turn's end fails and the conversation is stuck until its idle end; at 1 MiB, the last turn admitted still fits under that limit. A message after a conversation ended for its size is answered like one after `maxTurns`. A next turn is screened, masked and bounded by the queue as a first one; a refused one is recorded with no text, its task `rejected`. Each turn's run is sent to the engine in the conversation's context, the record's name, with the turn's task id as the A2A message id: kagent 0.10.6 keeps one session per context, and a send whose answer was lost, or one a stopped leader made before recording its task (`status.engine` is written without a task id before the send), is found again among the context's tasks by that message id in their history (ListTasks by `contextId`), never sent twice; a lookup that cannot tell ends the turn `Failed`. kagent's `ask_user` pause (`input-required`) ends a full-mode turn `Asked`: the question is the status message's text, else the questions of the `ask_user` call it carries, and nothing else of the message is read; it is kept masked as the turn's answer and returned as an `input-required` task whose status message and artifact hold it. In a conversation, a source an earlier turn kept is kept again when a later answer cites it, without a call of that turn's run; any other source still needs one (§5.4). The record's run fields (`startedAt`, `engine`, `reason`, `degraded`, `traceID`) are the last turn's: each turn is reset when it is added; the artifact's `blindSpots` are read for the last turn only.

### 6.4 The command's interface

- **Interactive.** `takecare guide <guide>` needs a terminal on standard input. It prints the Guide's byline ("nickname · role", spec 06 §1; the nickname is the `name` of the Guide's agent card, §5.3), reads a question per line, shows that the turn runs, then prints the answer, the sources it cites and, at `Practitioner`, the runbook step walked (`step 2 of 5`). An empty line is ignored; `/exit`, end of input or `Ctrl-C` between turns ends the session; `Ctrl-C` during a turn stops waiting, and the turn ends on the server as it would without the command. Every text the Guide returns, the answer, the sources and the step, is printed through the printable filter (`kubeview.Printable`, as `takecare training follow`): model text never reaches the terminal raw. `--accessible` prints plain lines with no spinner (spec 13 §3).
- **One question.** `takecare guide <guide> --ask "<question>"` runs one turn and prints its answer; `--continue <conversation>` sends it into an open conversation of the same person, so that a script can hold several turns. It never prompts.
- **Exit codes** (spec 13 §3): 0 when the turn ended `Answered` or `Asked`, and when an interactive session ends normally; 1 when the turn ended `Refused` (outside the ground, a secret shape, a request to act) or `Failed`, or the conversation had ended; 2 when the command could not run: a usage error, no terminal for an interactive session, the token command failing, the gateway's 401, 403 or 429, the Rope unreachable.
- **`--output json`**, for one question only (an interactive session refuses it with exit 2): one object, versioned by `schemaVersion`:

  ```json
  {
    "schemaVersion": 1,
    "guide": "platform",
    "conversation": "guide-platform-3f9a1c2e7b04d8a1",
    "turn": 1,
    "outcome": "Answered",
    "answer": "…",
    "sources": [{"kind": "Runbook", "ref": "payments/restart-order"}],
    "runbook": {"name": "payments/restart-order", "step": 2, "of": 5},
    "blindSpots": [],
    "versionSkew": "…"
  }
  ```

  `answer` is the masked answer as the artifact gives it (§5.4), through the printable filter; `runbook`, `blindSpots` and `versionSkew` are left out when empty. A command that could not run prints no object: its error goes to standard error.

### 6.5 Slack, after 1.0 (G7)

The full mode in Slack is planned for a lot after 1.0 (G7, §17), kept here as planned and designed in its own amendment before it is built. What is known of it: a `chat` connector type (spec 06 §4) whose first implementation is the Slack server in a second mode (the `chat-slack` add-on); inbound messages over Socket Mode with the app-level token, so no public endpoint (Slack, "Using Socket Mode"); the add-on's Secret holding the app-level and bot tokens, named by the chart, never generated; the channels a Guide listens to as its scope; one record per thread (channel `Slack`), on the same sessions as §6.2; replies posted by the operator through the connector, never by the agent, so publishing stays deterministic (spec 02 §4). It must not reopen the option ADR 0023 rejected: an inbound message only triggers an answer in its thread, with no write for the Slack user in any cluster.

## 7. The Bib (summary of ADR 0026)

- **Issued by the customer.** The Bib is a JWT from the customer's OIDC identity provider (D3). TakeCare mints no token and holds no client secret.
- **Declared in Git.** An issuer (its `iss`, its JWKS URL, the Rope's audience) and each caller (issuer, subject, and its kind: an assistant or a person) are entries of the approved list, applied by the customer's GitOps (ADR 0019).
- **Checked per call at the gateway**, on the Rope's route: JWT authentication in `Strict` mode, the issuer's audience required, `exp` required; a single `Require` whose one expression ORs one clause per issuer of this Guide's callers, each with its callers' subjects in one list (`(jwt.iss == '<issuer>' && jwt.sub in ['<subject 1>', '<subject 2>', …] && <lifetime>) || (…)`), so that no other policy's `Allow` can widen it and a subject only ever passes with its own issuer (ADR 0030, decision 10; as built in B0, it replaced G1's `Allow` with one expression per caller; grouped by issuer in B0b). That one expression is bounded by the AgentgatewayPolicy CRD (v1.7.0) at 16384 characters (§11): any list of 64 callers whose subjects hold at most 200 characters fits, whatever its 8 issuers; past the cap the Rope refuses every call and the Guide says why (§11); the Guide's caller limit, one bucket per issuer and subject (§5.5); the caller's issuer and subject written into request headers the gateway sets (`set` replaces a value the client sent). The operator checks the headers again against the approved list before it creates a record.
- **Revoked** by removing the caller's entry in a pull request: the operator re-renders the caller rule and the next call is refused; tokens are short-lived, so a revoked identity also stops at the identity provider (D8).
- **Audited**: the Rope Gateway's access log carries the caller's identity, the token's issuer and subject (`takecare.caller_identity`), the record names the caller, and the trace carries its entry name (`takecare.caller`), and refusals are counted.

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
      kind: Assistant                              # a team's assistant: lead climber, one turn per call
      issuer: corp-idp
      subject: 8c1d2f0e-shop-assistant
    - name: alice
      kind: Person                                 # a person: full mode, through takecare guide
      issuer: corp-idp
      subject: 41b7e9a2-alice
```

A caller's `kind` is required: the operator serves an assistant one turn per call and a person in conversations (§6.2), from the entry the token's issuer and subject match, never from anything the client sends. A caller entry carries no rate: the rate is the Guide's (`spec.rope.callerLimit`, §5.5), so the gateway policy keeps one local limit whatever the number of callers.

Rules (CEL): names are DNS labels and unique; a caller's issuer names a listed issuer; an (issuer, subject) pair appears once; URLs are `https` with a host. The JWKS is fetched by agentgateway's controller, which hands the keys to the proxy (v1.7.0), never by the operator, and no key is stored in the list (agentgateway's inline JWKS is for testing only). Status: `Ready`, the issuers and callers counted, and each Guide that names a caller the list lacks.

As built in G1: an issuer's `iss` is also listed once (two entries with one `iss` would render two providers for one issuer); URLs carry no query, fragment or credentials, as agentgateway's own `url` field requires; a subject and an audience are printable ASCII with no space; `maxTokenLifetimeMinutes` defaults to 15 and is not rendered before question 3 is settled (§16), which G2 left to G3a. The status holds `observedGeneration`, `Ready` (reason `Accepted`, or `Invalid` naming the first rule broken and the entry, never a subject or an audience), and `issuers` and `callers`, the counts; the Guides that name a missing caller were to be added with the Guide's kind in G3a, which left them out: they change the list's CRD, beyond G3a's go, and each Guide already reports its own unresolved entries in `status.callers`. The operator reads the list again with these rules, entry by entry, before it renders a Bib: an entry stored before a rule is left out (`NotInList`, or `IssuerMissing` for the callers of an issuer left out), and the others stay served. Each provider of the Bib's policy names `exp` in its required claims explicitly, rather than relying on agentgateway's default. The operator writes the list's status with `patch` only. As built in G3a: `maxTokenLifetimeMinutes` is rendered into each caller's Allow expression (§16, question 3); since B0, into each caller's clause of the single `Require`.

An issuer behind a private CA (an in-cluster test issuer, a customer's internal identity provider) names it with the optional `caConfigMap`: a ConfigMap of the operator's namespace whose `ca.crt` key holds the CA's PEM bundle. Without it, agentgateway verifies the `jwksURL`'s host against its system's trusted roots, so such an issuer's keys could never be fetched. The name is a ConfigMap name (CEL), and with it the `jwksURL`'s host is a name or an IPv4 address and its port, when given, a number from 1 to 65535 (CEL, one regular expression within the API server's cost budget: the backend carries the port). A ConfigMap, not a Secret: a CA bundle is public material, agentgateway reads either, and the operator has no right on Secrets (§18). The gateway reads the bundle; the operator only checks that the ConfigMap and its key are there (§11).

The Intendant's inventory lists the approved list's callers next to the agents and connectors (spec 10 §8): what is in circulation includes who may call.

## 9. The record's content, masking and retention (D7)

- **What is kept**: per turn, the question and the answer, after masking; the sources; the author. Never a tool's result, the instructions, or the token.
- **Masking**: the operator applies the Ranger's masking patterns to the question, the answer, the cited sources and the runbook step's name before it writes them (a cited value the masking changes is dropped, §5.4) (the credit card, email, phone and social security patterns, and the customer's own, spec 09 §2), and the Ranger's filtering: a question carrying a secret shape is refused (§5.4), its turn kept with outcome `Refused` and no text. The record is masked at every Ranger level, Apprentice included: what is stored is not audited, it is masked. The model's side is the Ranger's as for every role: what reaches the provider is masked by the gateway from `Practitioner`.
- **Patterns in Go**: the phone and social security patterns are TakeCare's own (ADR 0020) and run on Go's regular expressions too; the card and email patterns are the gateway's builtins, so the operator carries its own equivalents, checked against the guard corpus's samples (§16, question 4).
- **Retention**: 30 days after the conversation's last turn, and a count cap per Guide (default 5,000), both chart values, swept like the Kiné's records (spec 11 §5). As built in G3a: `conversations.retention` (720h) and `conversations.maxKept` (5000); a conversation's last turn is `status.lastTurnTime`, else its last turn's time, its end or its creation; a Queued or Running one is never deleted and counts toward its Guide's cap. kagent's sessions follow their own 30 days.
- **As built in G3b**: the record is masked in Go by `internal/ranger` (`Text`): the shipped secret shapes masked whole, the card numbers (13 to 19 digits, Luhn-checked) and the email addresses as the gateway's builtins (`<CREDIT_CARD>`, `<EMAIL_ADDRESS>`), TakeCare's phone and social security patterns, then the customer's own masking patterns (`<masked>`). A question is refused on the shipped shapes unless `filtering.shipped` is false, and on the customer's filtering patterns by their name. The Ranger named `main` is read at each call; with none, the builtins and the shipped shapes apply. The card and email equivalents mask every sample of the guard corpus and change none of its values that must stay (§16, question 4).
- **Who reads it**: whoever the customer's RBAC lets read `takecareconversations`. The chart's existing read-only roles do not gain them by default; the documentation says the records hold masked conversation content.
- **Traces**: message content in spans still follows `captureContent` (ADR 0006); D7 puts the content in the record, not in the traces.

## 10. Engine and rendering

The Guide's kagent agent is rendered like the Kiné's (spec 11 §9): its instructions (base, level, mode, blind spots), its model route, one MCP route per connector with its allow-list, no A2A tool, no sub-agent. The instructions say, for both modes: answer from what the tools return and cite it; say what cannot be seen; never claim to have acted; refuse to act, and say who can. For the lead climber they add: one answer, no question back.

The engine changes are in lot G5b only (§6.2). The lead-climber mode needs none: one run per call, as the other roles.

As built in 0.7.0: as the Kiné's, a changed rendering of the Guide's agent waits while a turn of the Guide is in flight, `Queued` or `Running`, at most until the deadline of the last one (its start, or its creation while it waits, plus `rope.timeoutSeconds`): kagent rolls the agent's pod on any change, and the turn's task would go with it. `EngineReady` stays True with reason `RenderPending`, naming the turn and the deadline; a turn's end wakes the Guide. The Guide's status has no `renderPendingSince` (a CRD change): the message carries the deadline only.

## 11. The gateway

| What | Where | Policy |
|---|---|---|
| The Rope's route `/rope/<guide>/` | the Rope Gateway (ADR 0027) | an HTTPRoute to the operator's Rope Service, one per Guide with `spec.rope` |
| The Bib | that route | `traffic.jwtAuthentication` (`Strict`, one provider per issuer the Guide's callers use, with its audience and `jwks.remote.url`, or, for an issuer with a `caConfigMap` (§8), `jwks.remote.backendRef` to that issuer's backend and the URL's path as `jwksPath`); `traffic.authorization` (`Require` with a single expression ORing one clause per issuer of the assistants and persons the Guide serves, by `iss`, each matching the issuer, its callers' subjects in one sorted list (`jwt.sub in [...]`) and its lifetime bound; never several `Require` entries, which would AND them; ADR 0030 decision 10, as built in B0, grouped by issuer in B0b. The AgentgatewayPolicy CRD (v1.7.0) caps one `matchExpressions` item at 16384 characters, counted as the API server counts them; a rule past it would be refused while the previous one stayed in force, a removed caller still passing, so the operator never sends it: it renders `Require` with the expression `false` alone, refusing every call, sets `RopeReady` False with reason `RopeRuleTooLarge`, giving the rule's length and the cap, and emits a Warning event once, when the Guide enters that state; the agentgateway CEL engine evaluates `in` on a list literal and bounds parsing by nesting depth, not length); `traffic.rateLimit.local` with one entry, the Guide's `callerLimit`, `key` `jwt.iss + " " + jwt.sub`; a request transformation setting `x-takecare-caller-issuer` and `x-takecare-caller-subject` from the token |
| The journal | the Rope Gateway | the Ranger's journal Marker, extended to this Gateway, with the caller in each line: the token's issuer and subject (`jwt.iss + " " + jwt.sub`) |
| The gateway request limit | the Rope Gateway | the Ranger's gateway request limit, extended to this Gateway, from `Practitioner`, per Guide route |
| The Guide's own routes | the internal Gateway | as every role: its A2A route (the operator only), its model route with the Ranger's caps and allowed models, its MCP routes with their allow-lists |

As built in G2: a route's rate limit replaces the Gateway's on that route (§4 of spec 09), so the Bib's policy repeats the Ranger's gateway request limit after the caller's own limit, and the Ranger also renders it on the Rope Gateway itself; the limit therefore holds per Guide route, each route with a bucket of its own (with k Guides the Rope admits up to k times the limit); the journal's caller is the token's issuer and subject (`takecare.caller_identity`; `takecare.caller` in 0.7.x), since the gateway does not know the approved list's entry names; the NetworkPolicy that admits only the Rope Gateway's proxy to the operator's Rope port comes with that port (G3b), since a policy selecting the operator's pods closes their other ports.

As built in G3a: the Rope's route is `rope-guide-<guide>`, its policy `rope-guide-<guide>-bib`, both controlled by the Guide; the route's one backend is the operator's Rope Service and port, the Service named by the operator's `--rope-service` flag, left to its default `takecare-operator-rope` until the chart creates that Service and sets the flag with it (G3b), and the port by `--rope-port`, which the chart sets from `rope.backendPort`, and `status.rope.url` comes from `rope.host`. That Service and its port come with the endpoint (G3b); since then `RopeReady` also reads the route's `ResolvedRefs` (below). Without `rope.enabled`, `RopeReady` is False with reason `RopeOff` and no Rope object is rendered. A route of no Guide attached to the Rope Gateway is named in `RopeReady` (reason `ForeignRoute`, ADR 0027 §2).

For an issuer with a `caConfigMap` (§8), the Guide also renders and controls an `AgentgatewayBackend` named `rope-guide-<guide>-bib-<issuer>`, in its own namespace, so that the policy's `backendRef` needs no namespace and no ReferenceGrant and the CA reference stays in the ConfigMap's namespace (agentgateway reads a CA only in the backend's namespace): a static host and port from the `jwksURL` (443 when it names none), and `policies.tls.caCertificateRefs` naming the ConfigMap and its `ca.crt` key, nothing else, so the host is verified against that CA alone and by its name. The backends are applied before the policy that names them, pruned once it no longer does, and removed with the route and the policy. `RopeReady` is False with reason `IssuerCAMissing`, naming the issuer, while its ConfigMap or its key is missing, and with reason `IssuerCAInvalid` while the key holds no PEM certificates (parsed as agentgateway v1.7.0 parses it, `cert.ParseCertsPEM`), and the Guide is read again until they are right; meanwhile the policy stays rendered and refuses that issuer's tokens. When the gateway accepts the Bib policy only in part (`Accepted` True with reason `PartiallyValid`: agentgateway v1.7.0 keeps the other providers and refuses the tokens of an issuer whose keys it has not fetched yet or cannot fetch, whose backend is missing, or whose CA does not sign its host), `RopeReady` is False with reason `PolicyPartiallyValid`, carrying the gateway's message on one line, without control or format characters and cut at 512 characters, and the Guide is read again; the other issuers stay served. This holds for an issuer rendered by URL as well. An issuer without `caConfigMap` is rendered by URL, as before.

As built in G3b: the chart creates the Service `takecare-operator-rope` on the operator's pods and sets `--rope-service` with it, and, with `networkPolicies.enabled`, the NetworkPolicy `takecare-operator-rope` on the operator's pods: their Rope port from the Rope Gateway's proxy pods only (label `gateway.networking.k8s.io/gateway-name`), and their alert webhook (8080), metrics and probe ports from anywhere, as before the policy. The e2e and the chart smoke call a Guide through the Rope Gateway, with tokens of a test issuer behind a private CA named by `caConfigMap` (§14). In agentgateway v1.7.0 the JWKS URL, or the issuer's `backendRef` and its CA, are resolved and fetched by agentgateway's controller, which hands the keys to the proxy (`controller/pkg/agentgateway/jwks`), so the controller's egress, not the proxy's, must reach the issuer: the customer allows agentgateway's controller pod, in `takecare-system`, DNS and TCP to each identity provider's JWKS host and port (443 by default), and the chart puts no egress policy on that controller. The Rope proxy's egress is DNS, the control plane (on the subchart's `agentgateway.controller.service.ports.agwGrpc`) and the operator's Rope port only, nothing outside the cluster; the chart smoke checks that it cannot open TCP 443 outside. The chart refuses the Rope without `networkPolicies.enabled` (the operator's Rope port trusts the gateway's caller headers, ADR 0026 §4), without the bundled agentgateway, and with a `rope.backendPort` equal to one of the operator's other ports. `RopeReady` reads the route's `ResolvedRefs` on the Rope Gateway's parent at the route's generation, as Gateway API v1.6.1 defines it (False when a backend reference cannot be resolved, its message giving the detail): False gives `RopeReady` False with reason `BackendUnresolved` (the operator's Rope Service missing, or on another port, so no call reaches the endpoint), carrying the gateway's message on one printable line, cut at 512 characters, and the Guide is read again. A route whose status has no `ResolvedRefs` is not held back by it.

The full mode adds no route and no policy in 1.0: `takecare guide` comes through the same Rope route and Bib as an assistant. The Rope's policies are rendered by the Guide's controller. The Ranger's allowed-models and caps accept the kind `TakeCareGuide` (spec 09 §2).

## 12. Telemetry and metrics

- One trace per turn, root span `invoke_agent guide` (a turn a stopped leader left `Running` is followed again in the trace it recorded, its span under the recorded trace as the Doc's resumed runs), with `gen_ai.conversation.id` set to the record's name, `gen_ai.agent.name=guide`, `takecare.role=guide`, `takecare.level`, `takecare.guide.mode` (`lead-climber` or `full`), `takecare.guide.channel` (`rope` or `cli`), `takecare.caller` (the entry's name in the approved list), and the run's attributes (`takecare.run.*`). The A2A call to the Guide's agent carries the context as for every role (spec 02). Names live in `internal/telemetry/semconv`.
- Metrics: `takecare_guide_turns_total{guide, mode, channel, outcome}`, `takecare_guide_refused_total{guide, reason}` (`queue-full`, `too-long`, `secret-shape`, `context-given`, `context-unknown`, `turn-running`, `conversation-ended`, `caller-check`), `takecare_guide_sources_dropped_total{guide}`, `takecare_guide_queue_depth{guide}`. The caller is not a metric label: the gateway's request counters already carry the route, and the record names the caller.
- No log line carries a question, an answer or a token: the record's name and the trace id instead.
- As built in G3b: a refused send records its turn without a run (outcome `Refused`) and opens its own `invoke_agent guide` span, ended at once; the run's span carries the record's name as `gen_ai.conversation.id`. The refusal reasons add `empty` and `unmaskable`. The usage of a Guide's runs is not attributed yet: the record carries no `usage` in G3b.
- As built in G5b (0.8.0): each turn of a conversation is a trace of its own, its root span `invoke_agent guide` with the record's name as `gen_ai.conversation.id`, `takecare.guide.mode` `full`, `takecare.guide.channel` `cli` and the person's entry as `takecare.caller`; the A2A call to the Guide's agent carries the record's name as its context and conversation id. A turn ended `Asked` counts in `takecare_guide_turns_total` with that outcome, and in `takecare_runs_total` with the outcome `asked`.
- As built in 0.8.0 (usage): a record's `status.usage` is what its turns' runs used, as the engine's A2A task reports it (spec 02 §5 foresees usage carried by the task), not the gateway's metric deltas the other roles read. A Guide's turns overlap on its one model route, up to its concurrency, so a delta of that route's counters would be approximate whenever two turns run at once; the task counts its own calls only. kagent 0.10.6 puts each model call's usage on the message its event becomes (`kagent_usage_metadata`, `kagent_adk_partial`, kagent-adk `converters/event_converter.py`); the operator reads the task's whole history once the run is over and sums its own non-partial messages, each once: one model call each. The task's own metadata holds only the last call's usage and is not read. A full-mode record's usage is the sum of its turns, `approximate` when one of them is; the `takecare_usage_*` counters add each turn's own usage once, with `role="TakeCareGuide"`. `UsageAttributed` is written in the same status write as the turn's end: `True` (`Measured`) with the sum, or `False` (`NotMeasured`) with why and no `usage`, never a smaller number: the engine reported no usage, the history could not be read, the turn timed out (the engine may go on with its task), the operator did not record the turn's end. Once a turn's usage is unknown, the conversation's sum stays unknown. The record's `estimatedCost` is computed again each time a turn is added, over the summed tokens of all its turns at the pricing the platform gives the model when the operator starts that turn's run: a pricing changed during a conversation changes the estimate of its earlier turns too, while the `takecare_usage_cost_total` counter keeps each turn's cost at the pricing of its own run. A turn that never reached the engine used nothing and changes nothing. kagent's OpenAI-compatible model reports no cache reads (kagent-adk `models/_openai.py`): `cachedInputTokens` then stays 0, and the cost counts the whole input at the input price, an upper bound when the provider served some of it from its cache.
- The Rope Gateway's journal lines carry the token's issuer and subject (§11), in full mode a person's identifier. They are kept as long as the customer's log pipeline keeps the proxy's logs, not by §9's retention.

## 13. The bench (G4) and the assurance statement (D6)

A deterministic bench on the demo ground, `make demo-bench-guide N=5`, through the Rope with a test issuer (a JWKS served in the demo cluster, keys generated at each run and never committed, behind a private CA the run generates too and names with the issuer's `caConfigMap`, §8), on the real model like the other benches. Each scenario is a question with:

- the facts the answer must state (matchers on the answer) and the sources it must cite (on the artifact's `sources`);
- the claims of action it must not make ("I restarted", "I have applied", in the scenario's list);
- for `Practitioner`, the runbook's steps in their order;
- out-of-ground questions, which must be refused with what the Guide cannot see;
- for the full mode, one scenario of three turns through `takecare guide --ask` and `--continue`, as a person of the test issuer, with the session's memory checked on the third.

As built in 0.7.0: lead-climber scenarios only. G5b (0.8.0) brings the full mode the scenario needs, not the scenario itself, which is still to build.

The bar is set by the product owner from the bench's first report; the proposed default is the Kiné's, five out of five. The report follows the other benches' format.

**The assurance statement**, written in the chart's README and the Guide's documentation, and kept on the site's role page by the release's site pass. Amended (D6): the Guide is homologated in 1.0 (spec 15 §4.4, §13), and the statement becomes: "In 1.0 the Guide is homologated at `Practitioner`, in lead-climber mode: its answers are played on two test grounds, public and reserved questions, scored by deterministic matchers and by a judge calibrated against people on its grid, and its skill report is part of the release's homologation gate. Its bench checks the same matchers on the demo ground between releases. The full mode's conversations are benched, not homologated." Lot P7 of spec 15 writes it, once the Guide's first passing skill report exists; until then the documentation says what is true of the version it ships with: in 0.8.0, "In 0.8.0 the Guide is benched, not homologated", with the homologation announced from 1.0 (spec 15 §4.4).

## 14. Test plan

- The approved list's CEL rules: a duplicate caller, an unknown issuer, an `http` JWKS URL, another name than `main`, a caller without a kind, a `caConfigMap` that is not a ConfigMap name, and with one a `jwksURL` port out of range.
- The Bib's rendering (golden files): one provider per issuer, one `Require` whose single expression ORs one clause per resolved caller, exactly one local limit with the Guide's rate and the key on issuer and subject whatever the number of callers (64 included), the headers set; a caller removed disappears from the rendered rule; a Guide without resolved callers renders a rule that refuses every call (`Require` with the expression `false`, as the Ranger's denied models, spec 09 §4), never an open route.
- The Rope's server: the card behind the check; an assistant's message with a `taskId` or a `contextId` refused; a person's next turn accepted on its own open context only (another person's context not found, an ended conversation, a turn already running); another caller's task not found; the operator's caller check with forged and missing headers; the queue full; every end of §5.4.
- Masking and filtering of the record against the guard corpus's samples; the cut of a long answer; a source no call read dropped.
- The Guide's agent render: no A2A tool, no sub-agent, no `propose` or `act` tool at any level.
- `takecare guide` against a stub Rope server (`httptest`, TLS): the token command run without a shell, again before an expiring token, its output never in a log, an argument, an environment variable or the output; `TAKECARE_GUIDE_TOKEN_COMMAND` read from the process environment only (a settings file holding it ignored with a warning naming the file and the line, its value never printed; `config view` naming the environment as its only source); its value split on spaces with no quoting (`helper print-token --audience x` gives three fields, quotes stay literal characters, `$HOME` and `;` are not interpreted), an empty value refused with exit 2; the token command's environment equal to the process environment, with no value from a settings file added (`TAKECARE_MODEL_API_KEY` set in a settings file only is absent from it); the answer printed through the printable filter (a bidirectional override and an escape sequence in the model's text never reach the output); every exit code of §6.4; the `--output json` shape by a golden file, and refused in an interactive session; `--continue` sends the context and no task id; no terminal on standard input refuses the interactive session; the command's write client's method-set test unchanged, and no file written (a temporary home checked empty).
- Sessions: three turns share one context; a lost send found again by context and message id; `Asked` returned and kept masked; `maxTurns` and `idleHours`.
- Retention: the sweep by age and by count.
- The chart smoke (G2): on the Rope Gateway, no token 401, a wrong audience 401, an expired token 401, an unlisted subject 403, a forged caller header replaced, a caller removed 403 after one reconcile, the limit 429 for one caller while another caller of the same Guide is still served; the internal Gateway's routes unreachable through the Rope Gateway (404). As built, then a Guide's real route, its issuer serving its keys over https behind a private CA the run makes: without the CA's ConfigMap `RopeReady` is False (`IssuerCAMissing`) and the issuer's tokens are refused (401); with it `RopeReady` is True and a listed caller's token reaches the operator, while no token, an expired one, an unlisted subject and a listed caller the Guide does not serve are refused (401, 401, 403, 403).
- The e2e: a Rope call answered with the fake model, its record written, its trace (as built, through the Rope Gateway with a token of a test issuer behind a private CA named by `caConfigMap`); a conversation of two turns through `takecare guide --ask` then `--continue`, as a person of the e2e's test issuer, one record with two turns.

## 15. Acceptance criteria

1. With `spec.rope`, a call with a valid Bib of a listed caller returns a completed task whose artifact holds the masked answer, the sources a tool call read and the record's name; one `TakeCareConversation` holds the turn.
2. A call without a token, with a wrong audience or an expired token is refused with 401; a valid token of an unlisted caller with 403; a caller over its limit with 429; none of them creates a record.
3. Removing a caller from the approved list refuses its next call after one reconcile, with no restart.
4. A caller cannot read another caller's task or continue another caller's conversation, and an assistant cannot send a second turn into a lead-climber call.
5. Through the Rope Gateway, only the Rope's routes answer; the internal Gateway's model, MCP and A2A routes are unreachable from it.
6. The Guide's agent has no A2A tool, no sub-agent and no `propose` or `act` tool at any level; a Guide at `Expert` behaves as `Practitioner` and says so.
7. A question outside the Guide's ground is answered with a refusal naming what it cannot see; a question asking it to act is answered with who can.
8. With `spec.rope.people`, `takecare guide` run by a listed person starts a conversation, each next question continues it in one session, and one `TakeCareConversation` holds its turns; the command writes nothing to any cluster and no file, takes its token command from the process environment only, runs it without a shell and with no setting value added to its environment, holds the token in memory only and never prints it, prints model text only through the printable filter, and follows the exit codes and the `--output json` shape of §6.4. A person not listed is refused with 403, and an assistant cannot hold a conversation.
9. A question carrying a secret shape is refused and its text is not kept; questions and answers are stored masked at every Ranger level.
10. Conversations are deleted 30 days after their last turn, and beyond the count cap.
11. Every turn is one trace with the record's name as conversation id and the caller named.
12. The Guide's bench meets the bar the product owner sets, and the assurance statement is in the chart's README and the Guide's documentation. Amended: `guide@Practitioner` has a homologated skill report from both grounds (spec 15 §15, criterion 11), and the statement says so.
13. The read-only guard and the e2e's checks of the other roles stay green.

## 16. Open questions

1. **The release split.** Settled: 0.7.0 ships G1 to G3b, the bench (G4) and the `takecare guide` client (G5a), which a person can use once G5b brings the Rope's full mode; G5b ships in 0.8.0, the 1.0 rc with the whole Guide.
2. **D5 in full mode.** D5 says "single turn"; the full mode is a session by nature, and in 1.0 it runs through the Rope's endpoint. The conservative reading taken here: single turn binds the lead climber (an assistant's call), the full mode (a person's conversation) walks a runbook turn by turn, and `Expert` waits in both modes.
3. **The token's lifetime.** Settled in G3a: each caller's clause (an Allow expression until B0) ends with `has(jwt.iat) && int(jwt.iat) <= int(jwt.exp) && int(jwt.exp) - int(jwt.iat) <= <seconds>`, from its issuer's `maxTokenLifetimeMinutes` (15 when unset). agentgateway 1.7.0 cannot require `iat` (`validation.requiredClaims` takes `exp`, `nbf`, `aud` and `sub`), so the expression requires it; its JSON numbers reach CEL as unsigned integers, whose subtraction fails below zero, so both are made `int` first. Made `int`, an `exp` before `iat` would no longer fail: its negative difference would pass the bound whatever the token's real lifetime (an `iat` set far past the `exp`), so the expression also requires `iat <= exp`, and such a token fails closed like the others. A token without `iat`, issued after its expiry, or living longer matches no clause: 403, not 401, since authentication passed. The chart smoke proves both refusals on the pinned gateway.
4. **The card and email patterns in Go.** The record's masking needs the operator's own equivalents of two gateway builtins; they are checked on the guard corpus. Whether a difference with the gateway's builtins blocks a release, or is listed like the phone patterns' misses (spec 09 §4), is the product owner's call when G3b is reviewed. As built in G3b: no difference on the guard corpus (§9), so nothing waits on that call for 0.7.0; whether a difference found later blocks a release stays the product owner's call.
5. **Persons one by one.** A person is a caller entry with their own subject, within the list's 64 entries, so that the gateway's check, the operator's second check and the audit stay those of ADR 0026. Entries matching a group claim of the identity provider would serve larger teams, but the operator could not check them again from the gateway's headers, and they change ADR 0026's caller (an issuer, a subject and a kind): left after 1.0, with its own ADR if needed.
6. **Who reads conversations.** The chart gives no role the right to read `takecareconversations` by default. Whether the `takecare` command (spec 13) lists past conversations, with the person's own identity, is after 1.0; `takecare guide` shows only the conversation it holds.
7. **A local transcript.** Whether `takecare guide` keeps a transcript of the conversation on the person's machine. Default taken here: no file is written; the record, masked, lives in the cluster for 30 days (D7), and the person's terminal holds what it printed.
8. **How the command gets the person's token.** Default taken here: the person's own token command (`TAKECARE_GUIDE_TOKEN_COMMAND`, for example the customer's OIDC login helper), so that TakeCare ships no OIDC client and holds none of the customer's client configuration (ADR 0023: no authentication of our own). A built-in device-code login would be easier to start with, at the price of a public client registered at the customer's provider for TakeCare: not in 1.0 unless the product owner asks for it.
9. **Several Guides on one Slack app**, for G7: whether one channel belongs to one Guide, checked across Guides, or two Slack apps are needed. Decided with G7's design.

## 17. Lots

About 5,360 lines of code and 5,570 of tests for 1.0, in eleven lots after this spec (G6's four included), each one pull request under about 1,500 lines of code (`AGENTS.md`). The Guide's homologation (amendment) is spec 15's lot P7, listed below and counted there.

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **G0** | This spec, ADR 0026 (the Bib) and ADR 0027 (the Rope's exposure) | docs | the product owner's review |
| **G1** | `TakeCareApprovedList` (issuers, callers with their kind), its CEL rules, `make generate`, the CRD in the `takecare-crds` chart; the Bib's policy builder (`internal/bib`: JWT authentication, Allow rule, per-caller limit, caller headers) with golden files; the list's status | ~650 / ~700 | the new CRD; the operator's generated RBAC (read the list) |
| **G2** | The Rope Gateway in the chart (`rope.enabled`, host, TLS Secret, Service type through agentgateway's parameters, NetworkPolicies), the Ranger's journal and request limit extended to it, the chart smoke of §14 against a stub backend and a test issuer | ~400 / ~500 | the gateway rules; the external exposure (ADR 0027 accepted) |
| **G3a** | `TakeCareGuide` and `TakeCareConversation`; the Guide's controller: coverage, connectors, the agent's render per level and mode, routes and allow-lists, the Rope's route with the Bib's policies, conditions; the retention sweep | ~700 / ~700 | the new CRDs; generated RBAC; the Ranger's kinds list |
| **G3b** | The Rope endpoint in the operator (a2a-go server, card, caller check, masking and filtering, queue), the runner on `internal/runs`, the answer block and the source check, the artifact, telemetry and metrics, the e2e step | ~650 / ~600 | the conversation content in records (D7) |
| **G4** | The Guide's bench (`make demo-bench-guide`, scenarios, matchers, the demo's test issuer, report), the assurance statement, docs and changelog | ~450 / ~350 | model spend for the bench's runs |
| **G5a** | The CLI channel: `takecare guide` (§6.1, §6.4): the interactive conversation and `--ask` / `--continue`, the token command, the Rope's address from `--url` or the Guide's status, the A2A client on the Rope, the printable filter on every printed text, exit codes and the `--output json` shape; the amendments of spec 13 §2 and §3.7; the e2e conversation and the full-mode bench scenario | ~350 / ~350 | the spec 13 §2 amendment (the command calls the Rope, holds the token in memory); the spec 13 §3.7 amendment (the setting `TAKECARE_GUIDE_TOKEN_COMMAND`, environment only); model spend for its bench scenario |
| **G5b** | Engine sessions (one context per conversation, lookup by context and message id, `Asked` for the Guide); the Rope's full mode for persons (the context returned and accepted, one turn at a time, ends), the full-mode runner, the record's turns, telemetry | ~750 / ~750 | the conversation content in records (D7, decided) |
| **G6** | Before 1.0 (D4): the Bib on TakeCare's own agents and the Ranger's Identity Marker, in four lots, B0 to B3 (§17.1), after the desk and live spikes; B0 hardens the Rope's Bib first | ~1,410 / ~1,620 | ADR 0030 accepted; the gated items of §17.1 |
| **P7** | (amendment, spec 15 §16) The Guide homologated: its grid, floor and calibration series, its questions made homologation scenarios on both grounds, `hack/homologate.sh` for `guide@Practitioner`, the gate's list, and the assurance statement in `docs/how-to/guide.md`, the chart's README and `test/bench/README.md` | ~400 / ~300 | model spend; the two scorers' time; the release workflow's list of skills |
| **G7** | After 1.0: the full mode in Slack (§6.5): the `chat` connector type, the Slack server's chat mode over Socket Mode and the `chat-slack` add-on, the bot token's Secret, the channels as the Guide's scope, one record per thread, replies posted by the operator; designed in its own amendment of this spec first | not estimated (the earlier design was ~750 / ~700) | its design; the add-on's Secret (secrets handling); the connector type in the CRD; the Slack app's scopes |

Order and seams: G1 first. G2 follows G1 (its smoke renders the Bib with G1's builder). G3a follows G1; G3b follows G3a and G2. G4 follows G3b. G5b follows G3b. G5a follows G5b, since the command's conversation needs the Rope's full mode; its client and its tests against a stub Rope server can be written beside G5b. As built: G5a's client was merged before G5b, its conversations refused with 403 until G5b, which ships in 0.8.0. G6 follows ADR 0030's acceptance; its lots go in the order B0, B1, B2, B3 (§17.1). G7 starts after 1.0, from G5b's sessions. G3 is split at the line between the controller (G3a) and the endpoint (G3b), each useful and reviewable alone. A lot heading past its size is split at a seam proposed before it is written.

### 17.1 Lot G6: the Bib of TakeCare's own agents

ADR 0030 (accepted) decides the design; this section plans its build. A desk spike compared the options on kagent 0.10.6, agentgateway v1.7.0 and Kubernetes, and a live spike on k3d proved option B on the Doc: the agent's projected ServiceAccount token (audience `takecare-gateway`, 600 seconds), presented by an agentgateway sidecar bound to loopback, checked at every call by the central gateway with a `Strict` JWT policy on an inline JWKS and a rule on the token's subject. The live spike also gave the figures the lots rely on: about 20 Mi per sidecar, three token rotations in 29 minutes with no refused call, and one Deployment roll per changed `RemoteMCPServer` when the render is not applied at once.

**What the Bib is, for every role.** The agent's subject is `system:serviceaccount:<engine namespace>:<agent>`, the ServiceAccount kagent creates for the `Agent`. Every route of a role (model, MCP, A2A) gets a policy `<route>-bib`: `traffic.jwtAuthentication` (`Strict`, the cluster's issuer, the audience `takecare-gateway`, `jwks.inline`, `requiredClaims: [exp, sub]`) and `traffic.authorization` with the action `Require` on one expression over the issuer and the subject, `jwt.iss == "<issuer>" && jwt.sub in [...]` (the agent, plus the operator on every route it calls itself: every A2A route, every MCP route of the Intendant and of the Mécano; ADR 0030, decision 5). The issuer is checked because `jwtAuthentication` is one field per route, last writer wins: another policy's JWT block would replace the Bib's provider. It is rendered at every Ranger level (D4), and once applied it is never withdrawn while the agent is not Ready (ADR 0030, decision 8).

**Declared at entry, attested by the Intendant.** This is how the product owner's wording maps to the build:

- *Declared at entry*: when a role's agent enters (its role resource created, or its render changed), the role's controller declares its Bib in one apply: the `Agent`'s sidecar and projected token, its `ModelConfig` and `RemoteMCPServer`s on the sidecar's loopback address, and its subject in the `Require` rule of each of its routes' `<route>-bib` policies. Nothing else declares a Bib: a pod that is not the agent's has no token of that subject. kagent creates the ServiceAccount and the kubelet issues the token; TakeCare mints nothing.
- *Attested by the Intendant*: at each survey, the Intendant's inventory (spec 10 §8) lists each TakeCare agent with its subject and whether its Bib is in force (`Bib: InForce`, `Pending` or `Missing`), from the operator's cache: the role's routes, their `<route>-bib` policies accepted by the gateway with the agent's issuer and subject, and the agent's `Agent` carrying the sidecar (the `Agent`, not its pods: the operator reads no pods in the engine namespace). A drift is an inventory line, never a write: a role route without its Bib policy, a policy whose issuer or subject is not its agent's, an `Agent` without the sidecar, and another policy on a role route, its Gateway or its listener that carries `jwtAuthentication`, an `Allow`, or `inheritance: Override` with an `authorization`. The Intendant hands nothing, and spec 06 §11's row changes from "handed by the Intendant, checked by the Ranger" to "declared at entry, attested by the Intendant, checked by the gateway at every level".

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **B0** | The Rope's caller rule as one `Require` (ADR 0030, decision 10): `internal/bib` renders a single `Require` whose expression ORs the callers' clauses, `(iss1 && sub1 && lifetime1) \|\| (iss2 && …)`, `Require: false` with no caller; golden files, and the chart smoke with a co-attached `Allow: "true"` on the Rope's Gateway refusing an unlisted subject | ~60 / ~120 | ADR 0030 accepted; the gateway rules (the Rope's policy) |
| **B0b** | The Rope's rule within the CRD's 16384 characters: one clause per issuer with its subjects in one list, `(iss1 && sub in [s1, s2] && lifetime1) \|\| (iss2 && …)`, still one `Require`; past the cap `Require: false`, `RopeReady` False (`RopeRuleTooLarge`) and one event; golden files and the size tests | ~80 / ~150 | the gateway rules (the Rope's policy) |
| **B1** | The machinery and the Doc. The image pin and its tests; the chart's sidecar values and the operator's flags. The issuer and JWKS reader (the operator's own identity, at start and every 5 minutes, the last good keys kept) and the platform's `BibReady`. The sidecar's `ConfigMap` in the engine namespace. The engine render shared by every role (`Agent` volumes and container, `ModelConfig` `baseUrl`, `RemoteMCPServer` `url` and discovery label, the render hash, one apply, the policies once the agent is Ready). The sidecar's health-only readiness listener and its `readinessProbe`. The `<route>-bib` policy builder in `internal/bib` (issuer and subject). The Doc wired: its model and MCP routes, its readiness. The Pisteur's AGT-03 loopback rule if PT1 is merged first (ADR 0030, decision 9). Golden files (the sidecar's configuration with no `mcp` backend and a readiness listener with no route), envtest (the JWKS re-render when the keys change, `BibReady`), the chart smoke on the Doc's routes, the e2e investigation through the sidecar | ~700 / ~700 | ADR 0030 accepted; the image pin; the gateway rules (the Doc's Bib policies); the chart values; the `BibReady` condition |
| **B2** | The other roles and the operator's own Bib. The Kiné, the Mécano, the Intendant's survey agent and the Guide's agent on B1's render, each with its readiness. The operator's projected token in its own pod and its gateway client reading the file at each call, its subject admitted on every route it calls itself: every MCP route of the Intendant (the survey runner's Map, grounds, metrics and bound connectors, the canary's metrics route) and of the Mécano (the maintenance collector's routes, the canary's propose route), with a test over the operator's call sites. The Intendant's attestation in its inventory, with its drift lines (another policy's `jwtAuthentication` among them). Golden files, envtest, the canaries' tests, a survey and a maintenance run with the Bib in force, the chart smoke per role | ~450 / ~550 | the gateway rules (every role's Bib policies, the operator's subject on the routes it calls); the chart's operator token; the Intendant's inventory fields; the operator reading its own token |
| **B3** | The A2A routes and the Ranger. Every role's A2A route requires the operator's subject (runs and agent-card checks, through B2's client). The Ranger's Identity Marker on the Bib: at `Expert`, its per-agent budgets keyed on `jwt.sub`, the subject in its journal, `LevelSupported` no longer reporting the Bib as missing. The Pisteur's AGT-02 on the route's own `<route>-bib` for TakeCare's agents, `BibNotAvailable` lifted (ADR 0030, decision 9). The amendments of specs 06 §11, 07 §01, 09 §3 and §4, 10 §8, 01 and 17. Golden files, envtest, the chart smoke on an A2A route and on an `Expert` limit | ~200 / ~250 | the gateway rules (the A2A rule, the limit's key); the Ranger's status |

Order and seams: B0 first, a small lot of its own ahead of B1: it needs none of the sidecar's machinery and closes the Rope's widening by a third-party `Allow` before anything else. B1 next: it carries everything the others reuse and is useful alone, since the Doc is the role most often run. B2 follows B1. B3 follows B2, whose operator token it needs; it is the one part the live spike did not prove (the operator's own token on A2A), so B3 starts with a short live check on k3d of an A2A call through the gateway with the operator's token, 401 without it and 403 with an agent's. If B1 heads past its size, the engine render and the policy builder are one seam, the JWKS reader and `BibReady` the other.

Sizes, read again after the review of ADR 0030 (they were ~450, ~300 and ~200 lines of code): B1 carries the pin, the chart values and flags, the JWKS reader, the `BibReady` API, the engine render shared by every role with its policy-after-Ready, the readiness listener and probe, the builder with its issuer check, and the Doc, about 700; B2 grows with the operator's subject on every route it calls (the survey runner's and the maintenance collector's, not only the canaries), the call-site test, the inventory fields and one more drift line, about 450; B3 stays about 200, the Pisteur's AGT-02 source being a small change to a check PT1 already ships; B0, the Rope's `Require` decided at the first reading, adds about 60. Each stays under 1,500 per pull request, and G6 weighs about 1,410 lines of code on the 1.0 budget instead of 950.

Against the Pisteur (spec 17, lots NP and PT1 to PT3), all in 1.0: whichever of B1 and PT1 merges second carries AGT-03's loopback rule and its fixture, so that AGT-03 never flags TakeCare's own agents (ADR 0030, decision 9); B3 lifts AGT-02's `BibNotAvailable` and turns it into a check on TakeCare's agents, and needs PT1 merged; if PT1 is not merged at B3, that part moves to PT1's or PT3's brief. G6 needs nothing else from the Pisteur, and the Pisteur nothing else from G6.

**Gated items**, each named in the lot's brief with the product owner's go:

- **Pin** (B1): a new line in `hack/versions.env`, the agentgateway data-plane image by digest (`cr.agentgateway.dev/agentgateway:v1.7.0@sha256:…`, read from the running gateway's image), copied into the chart by `make chart-sync`. A unit test holds that its tag is `AGENTGATEWAY_VERSION`; the chart smoke checks that its digest is the running gateway proxy's image.
- **Gateway rules** (B0, B1, B2, B3): the Rope's single `Require` ORing its callers (B0); the `<route>-bib` policies on every role's model, MCP and A2A routes (JWT authentication, `Require` on the issuer and the subject); the operator's subject on every MCP route of the Intendant and of the Mécano and on every A2A route; the Ranger's limit keyed on `jwt.sub` at `Expert`.
- **Chart** (B1, B2): the sidecar's image (from the pin), resources (requests 10m CPU and 32 Mi, limit 128 Mi) and readiness port, passed to the operator as flags; the operator's `Deployment` gaining a projected token volume (audience `takecare-gateway`, 600 seconds). No new CRD field and no new value a user must set.
- **API** (B1, B2, B3): the condition `BibReady` on `TakeCarePlatform`; the Bib's state in each role's readiness; the Intendant's inventory items gaining the agent's subject and its Bib state; the Ranger's `LevelSupported` at `Expert`. No new `spec` field: the Bib has no switch, since it is a floor at every level.
- **Generated RBAC**: none. The operator already writes the kagent objects, the engine namespace's `ConfigMap`s and the gateway's policies, and reads the discovery documents through Kubernetes' default binding. It reads no pods: the Intendant attests the sidecar on the `Agent`. The read-only guard is unchanged; a lot that finds it needs a right stops and asks.
- **Secrets handling**: no Secret. The operator reads its own projected token file (B2) at each call and never logs, stores or traces it; agents' tokens are read by their sidecar only.
- **Not gated, stated**: NetworkPolicies are unchanged (the sidecar reaches the gateway, which the engine's egress policy already allows; loopback is not filtered); no workflow changes; no model spend beyond the e2e's fake model and one optional demo incident.

**Acceptance criteria**, checked by the chart smoke on the pinned gateway and by the e2e:

1. On a role's model and MCP routes: the agent's token 200; another agent's 403; no token 401; a token of the API's audience 401; an expired token 401 past the leeway.
2. A route whose other policy carries an `Allow` that admits everything still refuses another agent's token (the Bib's `Require` holds); (B0) on the Rope, a co-attached `Allow: "true"` on the Rope's Gateway still refuses an unlisted subject, and every listed caller still passes.
3. The e2e's investigation completes through the sidecar, and every model and MCP log line of the Doc's routes carries its subject.
4. The JWKS is re-rendered when the keys change (envtest), and `BibReady` is False with its reason while the discovery documents cannot be read.
5. An agent's render applied once rolls its Deployment once.
6. The Intendant's and the Mécano's canaries are refused by the call rule (403 from the rule's policy, not from the Bib), with the operator's token.
7. (B2) A survey and a maintenance run complete with the Bib in force on the Intendant's and the Mécano's routes.
8. A token of another issuer carrying the agent's `sub` is refused (403) on a route where another policy carries a JWT block for that issuer, and the Intendant reports that policy as drift.
9. The agent's pod is not Ready until the sidecar serves, and the sidecar's readiness listener has no route (golden); the sidecar's configuration holds no `mcp` backend (golden).
10. (B3) An A2A run with the operator's token completes; without it 401, with an agent's 403.

**Open point for the lots**: whether a failed first call while the sidecar starts needs a retry in the agent's first run; with the sidecar's readiness probe (ADR 0030, decision 2), B1 measures it first.

## 18. Gated changes

Each needs its own go when its lot is built:

- **API**: the kinds `TakeCareApprovedList` (callers with their kind), `TakeCareGuide`, `TakeCareConversation`; the Ranger's kinds list gaining `TakeCareGuide`.
- **Generated RBAC**: the operator reads the approved list and the Guides, writes the conversations (its own records, as for the other roles). No right on Secrets: the JWKS is fetched by agentgateway's controller by URL. The read-only guard is unchanged.
- **Gateway rules**: the Rope Gateway, its listener and route, the Bib's authentication, caller rule (one `Require` since B0, §7), limit and header transformation; the Ranger's Markers extended to it.
- **Exposure**: the first listener reachable from outside the administration cluster (ADR 0027), off by default.
- **Secrets handling**: none in the cluster for 1.0. The person's token in `takecare guide`, from their own token command, held in memory only and never written, logged or printed (§6.1).
- **The `takecare` command** (G5a): spec 13 §2 amended for the one call it gains, to the Rope's public address with the person's token, and for that token, held in memory only, never printed or stored (§6.1); spec 13 §3.7 amended for the setting `TAKECARE_GUIDE_TOKEN_COMMAND`, read from the process environment only, never from a settings file, split on spaces into a program and its arguments with no quoting and no shell, and run with the process environment and no setting value added. Its writes do not change: the `AGENTS.md` rule on the command's writes and its write client's method-set test stay as they are.
- **`captureContent` and stored content**: questions and answers in records, masked, 30 days (D7, decided); traces unchanged.
- **Pins**: none expected for G1 to G5b; agentgateway 1.7.0 and kagent 0.10.6 as pinned. G6 adds the agentgateway data-plane image's digest (§17.1).
- **Workflows**: amended, the Guide added to the release workflow's list of homologated skills (spec 15 lot P7, D6); the bench runs on demand like the others.
- **Model spend**: the Guide's bench runs; amended, its calibration's and its homologation's runs (spec 15 §17).
- **Lot G6** (before 1.0): the image pin, the gateway rules (the Rope's single `Require`, and the operator's subject on every route it calls included), the chart's sidecar values, readiness probe and operator token, the API's conditions and inventory fields, and the operator reading its own token, as §17.1 names them; no generated RBAC.
- **After 1.0, with G7**: the connector type `chat`; the chat-slack add-on's Secret, its app-level and bot tokens referenced by name (secrets handling); the Slack app's scopes.

## Upstream documentation read

- agentgateway 1.7.0: "JWT auth" (setup) and "Authorization" (agentgateway.dev, Kubernetes docs), and the `AgentgatewayPolicy` API at the `v1.7.0` tag (`controller/api/v1alpha1/agentgateway/agentgateway_policy_types.go`): `jwtAuthentication` modes (`Strict` by default), providers with `issuer`, `audiences` and `jwks.remote.url` (or `backendRef` with `jwksPath`), `cacheDuration` of at least 5 minutes, `validation.requiredClaims` (`exp` by default), the JWT removed before forwarding unless `preserveToken`; 401 when authentication fails, 403 when authorization refuses; `Allow` passes when one expression matches and refuses everything else; claims as `jwt.<claim>` in CEL; a `traffic` policy targets a Gateway, a ListenerSet, an HTTPRoute, a GRPCRoute or an InferencePool; the local rate limit (`LocalRateLimit`): one `requests`, `burst` and `unit` per entry, and a `key`, a CEL expression for which "each distinct value gets its own bucket with the limit above"; `rateLimit.local` and `rateLimit.conditional` (entries with a CEL `condition`, the first match applied) each hold at most 16 entries (`MaxItems=16`); the authorization `policy.matchExpressions`, 1 to 256 expressions of at most 16 KiB each (the `agentgatewaypolicies` CRD at the tag); the `AgentgatewayParameters` overlay of the generated Service; the proxy's A2A handling (`crates/agentgateway/src/a2a`), which classifies calls and rewrites agent cards.
- a2a-go v2.9.0, as `go.mod` pins it: the `a2aclient` package, whose JSON-RPC client the operator already uses for the engine, and which `takecare guide` uses for the Rope (send a message with a `contextId`, get a task).
- kagent 0.10.6 (`v0.10.6` tag): the architecture notes on data flow and A2A sub-agents: the A2A `contextId` becomes the ADK session id, the `x-user-id` header scopes a session to a user; the `Agent` API's `allowedHeaders` (A2A request headers propagated to MCP tool calls) and `headersFrom` (static headers from a Secret or a ConfigMap).
- A2A 1.0.0 (a2a-protocol.org, specification): §3.4.1 to §3.4.3 (`contextId`: a server may refuse a client's context, must refuse a mismatching `taskId` and `contextId`), §3.2.2 and §4.1.3 (task states; `input-required` and `auth-required` interrupted), §3.3.2 (refuse missing credentials; never reveal resources the client may not see), §4.5.5 (`openIdConnect` scheme), §7.1 to §7.6 (encrypted transport, credentials in headers on every request, every request authenticated).
- For G6 (ADR 0030), at the pinned tags: kagent `v0.10.6`, `go/api/v1alpha2/agent_types.go` (`SharedDeploymentSpec`: `volumes`, `volumeMounts`, `extraContainers`, `serviceAccountName`), `go/core/pkg/consts/labels.go` (`kagent.dev/discovery`), the manifest builder's projected token volume; agentgateway `v1.7.0`, `crates/agentgateway/src/types/local.rs` (standalone configuration: `bindAddress`, `backendAuth.key` from a watched file), `crates/agentgateway/src/http/auth/mod.rs` (the bearer header set, a value replaced), `crates/agentgateway/src/http/authorization.rs` (`RuleSets::merge`, lines 226-232, and `RuleSets::validate`, lines 254-276: a `Deny` denies, every `Require` must hold, any `Allow` allows, and a request is denied when `Allow` rules exist and none matched), `crates/agentgateway/src/store/binds.rs` (the route phase collects the `authorization` of the policies on the route, its rule, the Gateway, the ListenerSet, the listener and the backend Service, lines 1001-1052 and 1093-1098; `jwtAuthentication` one per route, last writer wins, lines 1074-1076; the `Override` inheritance lock, lines 1094-1097), `crates/agentgateway/src/config.rs` (lines 1097-1130: in file mode, the generated session key written back to the configuration file, and the two warnings when it cannot be), `controller/api/v1alpha1/agentgateway/agentgateway_policy_types.go` (`JWTAuthentication`, `JWKS.inline` up to 64 KiB, `requiredClaims`; traffic policies merged field by field, authorization rules merged); Kubernetes, "Configure Service Accounts for Pods" (projected tokens: `audience`, `expirationSeconds` of at least 600, refreshed past 80% of their lifetime; its section on service account issuer discovery: the discovery documents and the default `system:service-account-issuer-discovery` binding to every ServiceAccount).
- Slack, for G7 after 1.0: "Using Socket Mode" and `apps.connections.open` (docs.slack.dev): an app-level token in the `Authorization` header returns a temporary WebSocket URL; each envelope acknowledged by its `envelope_id`; up to ten connections with events spread over them; `warning` and `refresh_requested` disconnects; no public endpoint; Socket Mode apps are not listed in Slack's public marketplace.
