# 18 — The base camp's equipment list: what may equip an agent, pinned in the customer's Git

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-06 |
| Release | before 1.0, if the product owner judges, from §11's estimate, that the lots fit the 1.0 release candidate |
| Related decisions | ADR 0001, 0008, 0013, 0014, 0015, 0019, 0023, 0026, 0029 (amends 0019); specs 05, 06 (§5, §11), 07 (§01, §06), 10 (§6 to §8), 13 (§3.4, §3.5, §5), 16 (§8), 17 (MCP-03) |

## 1. Purpose

ADR 0019 decided that an agent is equipped only with what an approved list in the customer's Git names, each piece pinned to the version that was reviewed, and left the list's shape to "the spec of the first role that takes a skill". No role takes a skill yet, while the platform already equips every agent with two pieces nobody pins today: the MCP servers it calls and the instructions it runs on. This spec fixes the list's shape for those two pieces, reserves the place of skills and prompts, and says how the operator applies it and how the Intendant proposes its entries.

What this spec delivers, in one sentence: **the operator equips an agent only with the MCP servers and the instructions that a list kept in the customer's Git pins, and says, on the role, what it left out and why.**

Out of scope: skills and prompts (§3.4 reserves their place), any pull request opened by TakeCare (§6.4), any Git client in the operator.

## 2. Two lists, two names

`TakeCareApprovedList` (spec 16 §8, shipped in 0.7.0) already exists. It lists **who may call** the Guide through the Rope: identity providers and callers. Spec 16 §8 said that skills and prompts would later be added "to the same kind". This spec proposes the opposite, and amends that sentence (§10):

| | The approved list | The equipment list (this spec) |
|---|---|---|
| Kind | `TakeCareApprovedList` | `TakeCareEquipmentList` |
| Answers | who may call TakeCare (the Bib, ADR 0026) | what an agent may be equipped with (the Bag, ADR 0019) |
| Entries | issuers, callers | MCP servers, instructions; later skills and prompts |
| Read by | the Guide's controller, the Rope | every role's controller, the Intendant, the Pisteur |
| Changes when | a team or a person joins or leaves | a server, a release or a skill changes |

Two kinds, as the product owner decided: the two lists change for different reasons, are reviewed by different people (identity versus platform), and one bad entry in either must not block a change to the other. ADR 0029 records that split as an amendment of ADR 0019. Both follow ADR 0019 point 2: a resource kept in the customer's Git, applied by their GitOps, which the operator only reads.

**Words.** In the repository's text, "approved list" alone keeps meaning `TakeCareApprovedList`. This spec's list is always "the equipment list", never "approved list". The site's base camp card speaks of "the list of what is validated": that is the equipment list. ADR 0019's "approved list" is the concept; it is now carried by these two kinds, each for its own part of the decision (ADR 0029).

## 3. The shape

### 3.1 The resource

`TakeCareEquipmentList`, cluster-scoped, one, named `main` (a CEL rule refuses any other name), applied by the customer's GitOps from a file of their repository, by convention `base-camp/equipment.yaml`.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareEquipmentList
metadata:
  name: main
spec:
  enforcement: Audit            # Audit (default) or Enforce (§5)
  mcpServers:                   # at most 64
    - name: kubernetes
      addon: kubernetes         # a TakeCare add-on, by its name in the chart
      toolsDigests:             # 1 to 4: the tool sets reviewed (§3.2)
        - sha256:9f2c…          # 64 hex characters
    - name: shop-runbooks
      url: https://runbooks.shop.example.internal/mcp   # a customer's server, as its TakeCareConnector names it
      toolsDigests:
        - sha256:41aa…
      image: registry.example.com/runbooks-mcp@sha256:77be…   # optional, declared, never checked by the operator (§3.2)
  instructions:                 # at most 16
    - role: Doc                 # Doc, Kine, Mecano, Guide, Intendant, Coach
      digests:                  # 1 to 4: the instruction sets reviewed (§3.3)
        - sha256:c03d…
    - role: Intendant
      digests:
        - sha256:5e19…
```

CEL rules: names are DNS labels and unique; an MCP server names exactly one of `addon` and `url`; an `addon` or a `url` appears once in the list; a `url` is `https` (or `http` to a `.svc` or `.svc.cluster.local` host, as spec 05 allows for in-cluster servers) without query, fragment or credentials; a digest is `sha256:` followed by 64 lower-case hex characters, unique in its entry; a `role` appears once; an `image`, when given, ends in `@sha256:` and 64 hex characters.

Status, written with `patch` only, by **one writer**: the equipment reconciler (`internal/controller/equipment`), which watches the list and the five role kinds, reads each role's `Equipped` condition (§5.5) and writes the aggregate. The role controllers never write the list's status, so the aggregate does not flap between them. The status holds `observedGeneration`; `Ready` (reason `Accepted`, or `Invalid` naming the first rule broken and the entry); the counts of entries by kind; `refused`, the number of pieces the operator left out (or would leave out under `Audit`) across every role, and the first 20 of them, sorted by role kind, namespace, name and piece, each with its reason (§5.2). No digest of the status is a secret: a tool set's digest and an instruction set's digest are public material.

### 3.2 An MCP server's pin: the digest of its tool set

An MCP server is reached by URL. The operator never sees the image behind a customer's URL, and could not without reading the customer's pods (ADR 0001, spec 10 §8). What the operator does see, through the discovery the connector controller already runs (spec 05), is the server's answer to `tools/list`: the tools' names, what they say they do and what they accept. So an MCP server is pinned by **the digest of its tool set** (ADR 0029):

- **The tools.** Those `tools/list` returns, every page followed (the connector controller already does this).
- **The fields.** Of each tool, the fields that the operator's MCP client, the official Go SDK at v1.9.0 (`go.mod`), decodes, other than display and transport data:
  - `name`, `title`, `description`;
  - `inputSchema` and `outputSchema`, as decoded JSON values;
  - in `annotations`, the keys of the SDK's `ToolAnnotations`: `title`, `readOnlyHint`, `destructiveHint`, `idempotentHint` and `openWorldHint`.

  `icons` and `_meta` are left out. **A field the SDK drops is not pinned**: `execution` (MCP specification, revision 2025-11-25) and any annotation key outside `ToolAnnotations`. A later SDK bump that decodes more fields changes every digest, and its pull request says so.
- **The serialization.** The tools are sorted by `name`. Each tool is serialized as JSON in the JSON Canonicalization Scheme (RFC 8785), only the fields above, absent ones omitted. The list is a JSON array of them, hashed with SHA-256. JCS sorts object keys but keeps array order, so `required`, `enum` and every other array are hashed in the order the server sends them. They are not normalised: a server that reorders them between sessions is caught by the stability rule below, and a stable order costs nothing.
- **A name twice.** If two tools of the answer (on one page or on two) carry the same name, the tool set has no digest. The MCP specification asks for unique names, and choosing one of the two would pin a tool the agent might not get.
- **The client.** `internal/mcp.Client.ListTools` keeps only a tool's name, description and read-only hint today. E1 widens its `Tool` to the fields above, and the connector controller's other uses are unchanged.

A tool added, removed or renamed, a description reworded (a known route for instructions hidden in a tool's text), or a schema widened changes the digest. Under `Enforce`, the server then no longer equips an agent until a person pins the new digest. A server that changes nothing keeps its digest across restarts and replicas.

**Stability, within one round.** Each discovery round calls `tools/list` in **two separate sessions**, one after the other, and computes both digests:

- the same digest twice: the connector's status shows it (`status.toolsDigest`, new) and a condition `ToolsPinned` True. An answer that differs from the previous round's but is the same in both sessions is a server that changed, for instance an upgraded image. It gets the new digest, and the role's reason is `DigestNotListed` (§5.2), which the Intendant proposes as an `Update` (§6.1);
- two different digests, or a name twice: `status.toolsDigest` is empty and `ToolsPinned` is False, with reason `ToolsVary` or `DuplicateToolName`; after a name twice, the status holds no tool either (spec 05, "Bounds"). The server is **not pinnable**: no entry can match it, the role says so (`NotPinnable`), and the Intendant proposes nothing for it. Under `Enforce`, such a server is refused, as the product owner decided: pinning by tool names only would let a description be rewritten unseen. A condition type adds no CRD field.

The two sessions double the discovery's `tools/list` calls, once per round (every ten minutes, `DiscoveryInterval`), and add nothing else. A round of a Ready connector that ends without a digest because the second session failed is run again after 30 seconds, then after as long as the failures have lasted, up to `DiscoveryInterval`, and one whose two sessions differed is run again once after 30 seconds, since a server being rolled out answers two tool sets for a moment. A failed second session also empties `status.toolsDigest`, a digest published by an earlier round included, because a digest must never outlive an unverified round; the retry keeps the gap short.

**What the pin proves, and its limit.** The pin proves what the operator's discovery received, twice in a row. The kagent agent calls `tools/list` itself, through the gateway, in its own session, and the gateway's allow-list (ADR 0008) checks tool names only. A server can therefore send the agent other descriptions than it sends the discovery, or change its list during a session (`notifications/tools/list_changed`, which the operator does not follow). **The pin catches a server that changes for everyone. It does not catch a hostile server that answers differently per session.** A change made for everyone goes unseen for at most one discovery interval (ten minutes today) plus one reconcile. Closing the per-session gap would need the gateway to compare what each session receives, and no gateway rule does that today (ADR 0029, decision 4).

`image` is declared for the reader and for the Pisteur, which may compare it with the image it sees in the server's pod where its collector reads that namespace (spec 17, SUP-01). The operator never checks it and never uses it to decide.

**The add-ons TakeCare ships** are pinned the same way, by name and tool-set digest. The chart pins their images (`hack/versions.env`), and the equipment list pins what the customer reviewed of them. **An add-on's tool set depends on how it is configured**: its own values (for the kubernetes MCP server, `tools`, `contentTools`, `readNodes` and `extraResources`), and the chart's profile. So:

- `config/equipment/digests.yaml` (§7.3) holds, for each add-on, the digest **of the demo profile** (`values-demo.yaml` with nothing else set). That is the profile the e2e installs and proves live (§7.2), and the file says so in its header;
- any other install (the production profile, or an add-on whose values a customer changed) has its own digests. The list takes them from the connectors' `status.toolsDigest`, which the Intendant proposes (`Add`, or `Update` after a change of values). A customer who changes an add-on's values gets a new digest, proposed like any other;
- before an upgrade under `Enforce`, such an install takes the new digests from a staging cluster with the same values, or follows the Audit window of §8.

### 3.3 Instructions: the digest of the role's instruction set

Instructions are TakeCare's own today. The operator renders each role's system message and its run messages from the parts its packages embed or hold as constants, plus the install's values (namespaces read, connector types bound, blind spots). The rendered text changes with the install, but the instruction set does not. So a role's instructions are pinned by **the digest of its instruction set**, as the product owner decided.

**The set is an explicit list, exported by each role.** Each role package exports `InstructionSet() []equipment.Part`, in a fixed order. A part has a name and its bytes. The set holds every part that reaches the model's input:

| Role | Parts |
|---|---|
| Doc | `internal/doc/instructions.md`, `internal/doc/message.tmpl`, and the sentences the Doc's rendering holds as Go constants (per connector type, blind spots, the run message's fixed lines) |
| Kiné | `internal/kine/instructions.md`, `internal/kine/message.tmpl`, `internal/kine/answer.schema.json`, and its Go-constant sentences |
| Mécano | `internal/mecano/instructions.md`, `internal/mecano/message.tmpl`, `internal/mecano/answer.schema.json`, and its Go-constant sentences |
| Guide | `internal/guide/instructions.md`, and its Go-constant sentences (the Rope's turn framing included) |
| Intendant | `internal/surveyagent/instructions.md`, and its Go-constant sentences |

Each role's engine agent description is a part too: kagent 0.10.7's runtime (Google ADK 1.38.0, `flows/llm_flows/identity.py`) writes it into the system instruction. The same line of the runtime writes the agent's internal name, `agent.name`, which is the kagent `Agent`'s name: it is derived from the role resource's name, an install value like the namespaces read, so it is not a part, and the runtime's fixed sentence around it is kagent's, pinned by its version in `hack/versions.env`. The shared sentences of `internal/roleagent` that a role's rendering uses are parts of that role's set. Embedded data that is not text for the model is not a part (the Mécano's end-of-support dataset, `internal/mecano/eos/dataset.yaml`), and each such file is named in the role's exclusion list with the reason.

The digest is the SHA-256 over the parts in their order, each as its name, its length and its bytes. `config/equipment/digests.yaml` records it for each role (§7.3).

**Two guard tests make the list complete, not just declared:**

- **Rendered golden versus digest.** For each role, a golden file holds two values together: the SHA-256 of the instructions rendered at fixed install values (the engine agent the role renders, its description and system message, and a fixed run message), and the instruction set's digest. If the rendered value changes and the digest does not, the test fails. That catches a sentence that reaches the model without being in the set. `-update` rewrites both values, and the diff shows both.
- **Every embedded file is accounted for.** Every file a role package embeds (`go:embed`) is either in its set or in its exclusion list.

A third test proves that rendering for another install changes the rendered value but not the digest.

Pinning instructions makes an upgrade that changes what an agent is told visible and approved, like any other piece. A new release that rewords the Doc's instructions brings a new digest, which the list must name before the Doc runs on it under `Enforce` (§8). Instructions a customer writes themself (spec 07's "consignes" of a team) do not exist yet; when they do, they are prompts (§3.4).

### 3.4 Reserved: skills and prompts

Not in the CRD until a role takes one; the first role that does adds them, additively, in this kind:

- `skills[]`: `name`, then either `image` (a reference ending in `@sha256:` and 64 hex characters) or `git` (`url`, `commit` of exactly 40 hex characters, optional `path`). kagent 0.10.7 takes skills from images (`skills.refs`), Git (`skills.gitRefs`, whose `ref` defaults to the branch `main`) and S3 (`skills.s3Refs`). The operator would render only the pinned form: an image by digest, a Git reference by its full commit, never a branch or a tag; S3 references are refused, since an object prefix has no content digest kagent checks.
- `prompts[]`: `name`, and the reference of a reviewed text with its digest; its source (a file of the customer's repository applied as a ConfigMap, a kagent prompt template) is decided with the first role that takes one.

A role resource would name a skill or a prompt by its entry's name, never by a reference, as ADR 0019 point 3 says.

### 3.5 What a Bag is, then

A Bag (spec 06 §11) stays a view, not a kind and not an entry. The operator **packs** it at configuration time: the role resource's connectors resolved to the MCP servers the list pins, the role's instructions resolved to a pinned instruction set, the Map and the Topo at the revision their connectors serve. The Map needs no pin in the equipment list: its entries are already approved by a merged pull request in the customer's repository (ADR 0015, ADR 0019 point 1), and the Map connector serves a known revision.

A Bag entry per role in the list (which servers this role may take) would repeat the role resource, itself reviewed in Git: ADR 0019 rejected that repetition, and the product owner confirmed it: there is no per-role Bag in the list.

## 4. How the list reaches the operator

**No Git access, by design.** ADR 0019 point 2 holds: the operator has no Git client and no Git credential for the list, and no connector reads it. The read-only path from Git to the cluster is the customer's GitOps (Argo CD, Flux or their pipeline), which already applies the role resources and connectors; it applies `base-camp/equipment.yaml` with them. The operator reads the resource from its cache (get, list and watch on `takecareequipmentlists`) and writes nothing in it but its status.

So the list's history, its reviews and its rights are the customer's repository's. A change takes effect one reconcile after GitOps applies it, with no restart.

`takecare validate --equipment <file>` (§6.3) checks the file offline with the CRD's rules and the operator's own checks, for a person before a commit and for a CI job on the customer's repository.

## 5. How the operator applies it

### 5.1 When

At configuration time (ADR 0019 point 3): every time a role controller renders its engine agent and its gateway routes, and every time the list, a bound connector's `status.toolsDigest` or the operator's version changes. Never during a run: an agent never asks for equipment while it runs, and the model never decides what it is equipped with (spec 06 §5).

The resolution sits behind one interface (`internal/equipment`), so that a registry may later become a second source of pinned references without changing the roles (ADR 0019 point 4).

### 5.2 Resolution

For each role resource (Doc, Kiné, Mécano, Guide, Intendant):

- **each bound connector** resolves to the list's MCP server whose `addon` or `url` matches the connector's `spec.mcp`, and whose `toolsDigests` holds the connector's current `status.toolsDigest`. Otherwise it is left out with a reason: `NotListed` (no entry names it), `DigestNotListed` (the entry exists, its tool set changed: both digests are named), `NotDiscovered` (no digest yet), `NotPinnable` (§3.2);
- **how a URL matches.** Both URLs, the connector's and the entry's, are normalised the same way, then compared as exact strings. Normalising lower-cases the scheme and the host, drops the scheme's default port (`:443` for `https`, `:80` for `http`), and drops one trailing `/` from the path. Nothing else is normalised: the path keeps its case, and no DNS name is resolved or compared with an IP. An add-on matches by its name, which its connector carries. The check for a duplicate `url` in the list (the operator's check and `takecare validate --equipment`, §6.3) uses the same normalised form;
- **the role's instructions** resolve when the list's entry for the role's kind holds the digest of the instruction set this operator carries. Otherwise: `InstructionsNotListed`, naming the digest needed.

**The operator's own calls are not gated in 1.0**, as the product owner decided. The list gates what an agent is equipped with, not what the operator calls itself. Those calls keep running on a connector the list leaves out:

- publishing through the report connector (spec 02 §4). Report connectors are not equipment, since their tools are never given to an agent: they are resolved and shown like the others, but never left out;
- the Intendant's deterministic import through the Map, cluster and metrics connectors (spec 10 §8);
- the Mécano's deterministic collection through its cluster and code connectors (spec 12).

Gating them would stop publication and surveys whenever a digest changes. It may be reconsidered after 1.0, as a decision of its own.

### 5.3 What `Enforce` does

- **A connector left out** is treated as a connector not bound. Its tools are not given to the agent, the role's MCP route to it is not rendered, and its namespaces count as not covered by the coverage rule (ADR 0014). The role may become not `Ready`, exactly as when the connector is missing. There is no new gateway policy: the role's other routes and their allow-lists are rendered as today.
- **The role's own route to that connector is pruned.** `routes.Prune` removes the role's MCP route to the connector and its call policies, as it does today when a connector is unbound. When the list names the connector again, the next reconcile renders them again.
- **A route the operator's own code reads stays, with the operator's tools only**, as the product owner decided. The agent loses a left-out connector's tools in every case. The route is pruned only when the agent alone uses it. When operator code also calls the connector through the role's route (the Intendant's import through its Map and cluster connectors, the Mécano's collection through its cluster and code connectors, §5.2), the route stays and its allow-list holds only the operator's tools; `ConnectorsReady` says that the agent gets none of the connector's tools.
- **Instructions left out** mean the agent is not rendered. The role's `Ready` (for the Guide and the Intendant, `EngineReady`) goes False with reason `InstructionsNotListed`, naming the digest needed. The engine agent last rendered is left as it is and receives no run. When the list gains the digest, the next reconcile renders the agent and the role resumes, with no restart. What a run does meanwhile depends on the role kind:

  | Role kind | What happens while its instructions are not listed |
  |---|---|
  | Doc, Kiné, Mécano | A run that would start waits `Queued` with reason `InstructionsNotListed`, as runs wait for a not-Ready role today. It starts once the digest is listed. |
  | Guide | The Rope keeps accepting calls in both modes. It authenticates the caller and writes the conversation record (`TakeCareConversation`) as today. The turn ends `Failed` with the Rope's existing fixed phrase "the Guide is not ready to answer" (`rope.PhraseNotReady`), and the caller's A2A task ends in the `failed` state with that phrase. The caller is not told the reason, which only the Guide's condition carries. No new phrase or status code is added. |
  | Intendant | The survey runs. Its deterministic import and the equipment proposals (§6.1) are operator code and are not gated, so the survey still proposes the missing instruction digest. The agent pass does not run, and the survey records it with its existing phrase, "the agent pass did not run: the agent is not ready", as when its engine is not ready today. |

- **Nothing else is deleted.** A connector, a route or policy of another role, a record or a kagent session is never removed because of the list. In the gateway confirmation of §9 this reads: "the role's own route and policies to a connector left out are pruned, as for an unbound connector; no other object is removed".

### 5.4 What `Audit` does

Every role is equipped as without a list. The resolution runs and reports what `Enforce` would leave out, in the same condition, events and status, with reason prefixed `Audit` (`Equipped` stays True, reason `AuditWouldRefuse`). `Audit` is the default, as the product owner decided: a list applied by GitOps never stops a running install on its first apply. A first list is written from the Intendant's proposals (§6), read in `Audit` until nothing would be refused, then switched to `Enforce` by a pull request.

### 5.5 What a person sees

- On each role, a condition `Equipped`: True (`Equipped`, or `AuditWouldRefuse` with the pieces), False (`EquipmentRefused`) naming each piece left out and its reason, on one line cut at 1,024 characters with how many more. Adding a condition type changes no CRD.
- One `EquipmentRefused` Warning event per role at the transition, and one `EquipmentAccepted` event when the last refused piece is resolved; never at each reconcile.
- On the `TakeCarePlatform`, a condition `EquipmentList`: `NoList` (§8), `Audit` or `Enforce`, with the counts.
- A gauge `takecare_equipment_refused{kind, piece}`, set by the equipment reconciler (§3.1) from the roles' `Equipped` conditions (`piece` is `mcpServer` or `instructions`), the number of roles of that kind with a piece left out (or that would be, under `Audit`); its labels have a few values per cluster.
- `takecare status` shows the `Equipped` condition with the others (no change to the command: it already prints the roles' conditions).

## 6. The Intendant's part

### 6.1 It proposes, in its status

At each survey, after the inventory (spec 10 §8), the operator computes the **equipment proposals**: operator code, no model, from the `TakeCareConnector`s and their digests, the list and the role kinds, read through the API reader outside the operator's cache (a survey is rare, and a first cached read of a kind would start its informer inside the survey's time), plus the instruction digests the operator carries. The agent pass never proposes equipment.

- `Add`: a bound connector that no entry names, with its digest; the instruction set of a role kind that has a resource on the cluster and no entry for that kind.
- `Update`: an entry whose server's digest changed, or a role kind's entry that lacks the instruction digest this operator carries. The new digest is appended to the entry's digests, and the old ones are kept so that a person removes them once nothing uses them. A server's `Update` carries the evidence of what changed, **by tool name only**: the tools added, removed and changed. A description or a schema is never in the evidence, since they are the server's text. The tools are compared by their own digest (`status.tools[].digest` on the connector, the JCS SHA-256 of one tool as §3.2 hashes it) against the tool set the previous survey recorded for the entry's newest digest (below); without that record, the evidence names the new digest only. A tool name longer than the 128 characters MCP sets for one is named, in the evidence and in the record, by `long-name-sha256:` and the SHA-256 of its name: a server chooses its names, and one over the bound must not push an evidence item past its 253 characters and fail the survey's status. An instruction `Update` names the digest this operator carries (the evidence holds tool names and digests only).
- **A full entry.** An entry holds at most four digests. When it already holds four, the `Update` drops the oldest digest that no connector and no role uses now: digests are appended, so the first in the entry is the oldest. The evidence names the dropped digest. If all four are in use, the proposal is written with no `entry` and the evidence `entryFull`. `takecare review` shows it and cannot accept it, and a person frees a digest first. So a proposal never yields an entry that does not validate.
- `Remove`: an entry no connector names, or a digest no connector and no role uses since the last two surveys. "Since the last two surveys" is read from the status: each survey records what it found unused in `status.equipmentProposals.unused` (`Kind/name` for an entry, `Kind/name/digest` for a digest, at most 400, sorted), and a `Remove` is proposed only for what the previous completed survey of the same Intendant recorded as well. A `Remove` never empties an entry's digests and is not proposed beside an `Update` of the same entry.

Every connector of the Intendant's namespace counts, report connectors included. A connector whose tool set is not pinnable (`ToolsPinned` False) is proposed nothing. A list that does not validate gives no equipment proposal, and the survey gains one layer, `equipment`, whose one `notSeen` line says so.

Each item is `{id, action, kind, name, entry, evidence[]}`, `kind` being `McpServer` or `Instructions`, `entry` the YAML the list's entry would hold (empty for a whole-entry `Remove` and for `entryFull`), ids stable across surveys (the first 16 hex characters of the SHA-256 of `equipment`, the action, the kind and the name, separated by NUL bytes), as for the Map's proposals (spec 10 §7). They go into a new `status.equipmentProposals` (the first 20, the counts, the ConfigMap's name and the unused record) and into a ConfigMap of their own, `survey-<survey>-equipment`, named in `status.equipmentProposals.configMap`. That ConfigMap has the same rights, bound and lifecycle as the Map's proposals ConfigMap (spec 10 §7): owned by the survey, 900 KiB, replaced when the survey runs again. Its data is one key per proposal id, the proposal as YAML in the status's shape, plus one key `toolsets`: for each tool-set digest seen, the tool names and each tool's digest, at most 256 tools, never a description. The next survey reads `toolsets` to name the tools that changed. The operator's generated RBAC does not change.

ADR 0019 point 5 is what this does: a newer version never reaches an agent by itself, it is proposed, and a person merges the new pin.

At `Practitioner`, the digest the Intendant posts (spec 10 §6) counts the equipment proposals by action, with their names in the first 20 keys, in a section of its own after the Map's; nothing else changes in it. A survey whose only proposals are equipment proposals posts no digest, as one with no proposal.

### 6.2 The team validates with `takecare review`

`takecare review` (spec 13 §3.4) gains the equipment proposals, after the Map's, on the same screens: the proposal, its evidence and the diff of the equipment file. `--equipment-file` names the file (default `base-camp/equipment.yaml`). It computes the resulting list in memory, validates it as `takecare validate --equipment` does, writes the file, records the decided ids in `.takecare/review.yaml`, then makes its local branch and commit (spec 13 §7). **It never pushes and opens nothing.** The team then pushes and merges through their own Git flow, and their GitOps applies the list.

An accepted proposal never changes `enforcement`: switching to `Enforce` is a person's edit of the file, in its own pull request. The file's comments are kept; a file that does not exist yet is created with `enforcement: Audit`. If the resulting Map or the resulting list does not validate, nothing is written and the command exits 1.

### 6.3 `takecare validate --equipment`

Offline: the file against the CRD's schema and CEL rules (embedded at build time), and the checks they cannot express: a digest's form, duplicate `addon` or `url` across entries. Exit codes as `validate` today (spec 13 §2).

### 6.4 No pull request opened by TakeCare

TakeCare opens no pull request for the equipment list, and no role's code-propose path is reused for it: the product owner rejected reusing the Mécano's path for another role. The product owner decided against an automated pull request for the list now. The question stays open for later (§13), with no mechanism proposed here, and if it is revisited it will be with spec 12's path, as a decision of its own.

## 7. The proof

### 7.1 Unit and envtest

- The tool-set digest: golden digests for fixed tool lists. The digest is the same whatever the order of tools and of JSON object keys, and with `icons`, `_meta`, `execution` or an unknown annotation key changed. It differs for a description reworded, a tool added, an `inputSchema` property added, a known annotation changed, and a `required` array reordered (arrays keep their order). A name twice, on one page or across two pages, gives no digest.
- Stability over two sessions, on a fake MCP server: a server whose answer changed between rounds but is the same in both sessions of a round gets the new digest, `ToolsPinned` True, and the role's reason is `DigestNotListed` (the upgrade case). A server whose two sessions differ gets no digest, `ToolsPinned` False (`ToolsVary`), and the role's reason is `NotPinnable`.
- The URL normalisation: host case, default port and trailing slash match. A path in another case, another port, or an IP for a name do not.
- The instruction-set digest: each role's digest changes when one part of its set changes, and not when the install's values change. The rendered-golden guard and the embedded-file guard of §3.3 run for each of the five roles.
- The CEL rules: another name than `main`, `addon` and `url` together or neither, a duplicate `addon` or `url`, a malformed digest, more than four digests, an `http` URL outside the cluster, a duplicate role.
- The resolution table: every reason of §5.2, the report connector never left out.
- envtest, per role kind: without a list, the rendered agent and routes are byte-for-byte those of today's goldens (the migration's proof); under `Enforce`, an unlisted connector's route is absent, its tools are not on the agent, `Equipped` is False with `NotListed` and one event is emitted; under `Audit`, the rendering is today's and `Equipped` says what would be refused; an entry removed unequips after one reconcile, and the role's own route and policies to it are pruned while no other object is removed. For an instruction set not listed, each role kind is covered as §5.3 says: the Doc's, the Kiné's and the Mécano's next run waits `Queued`; a Guide turn ends `Failed` with the not-ready phrase and its record is written; an Intendant survey runs its import and proposes the digest, and records that the agent pass did not run. In each case nothing is rendered until the digest is listed, and listing it resumes the role.
- The equipment reconciler is the only writer of the list's status. A test runs five role kinds with refused pieces and checks one status, sorted and stable over repeated reconciles.
- The Intendant's equipment proposals on fixtures: Add, Update (evidence by tool name, no description), Remove, stable ids; an Update on a full entry drops the oldest unused digest, and one on an entry whose four digests are all in use is written with no `entry` and `entryFull`.
- `takecare review` and `validate --equipment` on a fixture file: Add, Update and Remove written; a result that does not validate writes nothing; the command's write client's method-set test unchanged.

### 7.2 The e2e

On its fresh cluster, before the Doc's investigation, the e2e applies a list in `Enforce` built from the repository's digests file (§7.3), naming the demo's add-ons and the five roles' instruction sets. Then:

1. the Doc's investigation completes as today: this proves the published digests are those of the add-ons as pinned, and fails the run when a pin bump changed a tool set without updating the file;
2. a second knowledge connector, not listed, bound to the Doc: `Equipped` False (`NotListed`), the Doc's route to it absent from the gateway, the investigation still completes on its other connectors;
3. a survey of the Intendant proposes that connector's `Add`; `takecare review --accept <the equipment proposals' ids> --no-commit --map-dir <tmp> --equipment-file <tmp>/equipment.yaml`, from the applied list, writes a file that `takecare validate --equipment` accepts. The ids are named rather than `all` because the survey's Map proposals do not apply to an empty Map directory.

No new cluster, no model: the e2e's fake model and fake Slack.

### 7.3 The digests file

`config/equipment/digests.yaml` holds, for the version being built:

- each role's instruction-set digest, written by `make generate` from the roles' exported sets;
- each add-on's tool-set digest **for the demo profile** (§3.2), written by `make equipment-digests` from a live discovery on the e2e's cluster. The add-ons are servers whose tool lists exist only when they run. The e2e of §7.2 checks the values.

The file's header says which profile and values its add-on digests hold for. Other profiles and changed values have their own digests (§3.2).

At a release, the file at the tag is the reference: a customer copies it into their list before upgrading, and the release notes point to it. As the product owner decided, it is not published as a release asset in 1.0, and the release workflow does not change.

### 7.4 Benches

None needed: the list changes what an agent is equipped with, not how it reasons, and the equipment proposals are deterministic. The benches of a release run with no list, as today; a release where an instruction set changes already runs the role's bench for that change.

## 8. Upgrade and migration

- **No list: today's behaviour, stated plainly.** Without a `TakeCareEquipmentList`, every role is equipped exactly as before this change: every bound connector and the instructions the operator carries. The platform's `EquipmentList` condition says `NoList`: "no equipment list: every bound connector and the shipped instructions equip the roles". The chart's README and the upgrade note say that the filter is off until a list exists. A refusal without a list was weighed and rejected: it would stop every running install at upgrade.
- **The first list** is written from the Intendant's proposals and applied in `Audit` (the default); a person switches it to `Enforce` once nothing would be refused.
- **Each later upgrade, under `Enforce`**, is two pull requests, after `takecare-crds` is upgraded (the older CRD refuses a list naming a role it does not know): first add the new release's digests from its `config/equipment/digests.yaml` to the list (up to four digests per entry let the old and new sets be listed together), then upgrade `takecare`, then remove the old digests (the Intendant proposes their removal). The instructions of a role kind new in the release are added after `takecare`, before that role is created: listed earlier, they make the older operator, which does not know the role kind, show the list `Ready` False (`Invalid`) until the new one takes over, with no effect on what equips the roles (an Intendant's survey gives no equipment proposal meanwhile). Upgrading without the first step holds every role whose instruction set changed (§5.3) and leaves out every add-on whose tool set changed, until the list is updated; the `Equipped` conditions and the events name each digest needed. The release's upgrade note says so whenever a digest changes.
- **An install whose add-on values differ from the demo profile's** cannot take its new add-on digests from `digests.yaml` (§3.2). It takes them from a staging cluster with the same values, or it uses an Audit window: a pull request sets `enforcement: Audit`, then the upgrade, then the Intendant's `Update` proposals are accepted, then a pull request sets `Enforce` again. During the window every role is equipped as without a list, and `Equipped` says what `Enforce` would refuse.
- **Deleting the list** returns to the behaviour without a list at the next reconcile.

## 9. Rights, CRD, chart, gateway: each change and its gate

| Change | Gate | Exact rule where known |
|---|---|---|
| New kind `TakeCareEquipmentList` (cluster-scoped, `main`), its CEL rules and status; the CRD in the `takecare-crds` chart | API | §3.1 |
| `TakeCareConnector.status.toolsDigest` | API | a string, `sha256:` and 64 hex characters, or empty when not pinnable, written by the connector controller; its new condition type `ToolsPinned` adds no field |
| `TakeCareSurvey.status.equipmentProposals` | API | §6.1, first 20 items, the counts |
| Operator's generated RBAC | RBAC | Added: `get`, `list`, `watch` on `takecareequipmentlists`, and `patch` on `takecareequipmentlists/status`, used only by the equipment reconciler (§3.1). Unchanged: `update` on `takecareconnectors/status` (for `toolsDigest` and `ToolsPinned`) and `patch` on `takecaresurveys/status` (for `equipmentProposals`) is already granted, and neither rule changes. Nothing else changes: no Secrets, no write verb on any other resource, and the read-only guard is unchanged. |
| The people's reader role: `get`, `list`, `watch` on `takecareequipmentlists` | docs | As the product owner decided, a reader may read the list: it holds no secret (§3.1), and a team needs to see why a role is not equipped. The chart ships no reader role today: people's read rights are a Role or ClusterRole the team writes, from the `takecare-reader` example of spec 13 §6 and `docs/how-to/takecare-command.md`. That example gains a rule with `get`, `list` and `watch` on `takecareequipmentlists`. `takecare status` uses `get` and `list`, and `watch` is for a team's own tools, such as a GitOps view. No ClusterRole of the chart changes. |
| The role's own routes and policies to a connector left out, pruned under `Enforce` | gateway rules, for confirmation | No new policy and no new rule. The role's own route and policies to a connector left out are pruned, as for an unbound connector, and no other object is removed (§5.3). |
| `config/equipment/digests.yaml` and the `make equipment-digests` target | none | generated, reviewed like code |
| `takecare review --equipment-file`, `takecare validate --equipment` | the `takecare` command, spec 13 amended | local file and local commit only; no new cluster write; its write client's method-set test unchanged |
| Secrets, `captureContent`, pins, workflows, `AGENTS.md` | none | nothing changes; the release workflow publishes no new asset (§7.3) |

## 10. Amendments to other specs

Made when this spec is accepted, in the first build lot:

- spec 16 §8: "skills and prompts are added to the same kind, additively, by the first role that takes a skill" becomes "skills and prompts go into the equipment list, `TakeCareEquipmentList` (spec 18)";
- spec 07 §01: the "Open" line on the list's shape points to spec 18; §06: "the same approved list as the agents' Bags" becomes "the equipment list (spec 18)";
- spec 10 §6 to §8: the equipment proposals (§6.1);
- spec 13 §3.4, §3.5 and §5: `review --equipment-file`, `validate --equipment`; the line "the approved list of ADR 0019 is not written by `init`" becomes "the equipment list (spec 18) is not written by `init`"; §6: the `takecare-reader` example gains `get`, `list`, `watch` on `takecareequipmentlists` (§9), and so does the rights table of `docs/how-to/takecare-command.md`;
- spec 06 §11: the Base camp row names the equipment list;
- spec 17, once it is accepted and this list ships: MCP-03 compares an MCP server in scope with the equipment list's entries (by `addon` or `url`) instead of the `TakeCareConnector`s, as spec 17 already plans; a listed server whose current digest is not listed is the role's `Equipped` condition, not a new check.

**ADR 0029 (written with this spec) amends ADR 0019**, as the product owner asked. It records the two decisions ADR 0019 did not make: the split into two kinds (§2), and the tool-set digest as the pin of an MCP server, with its trust model and its stated limit (§3.2). ADR 0019's decision itself stands: Git is the source, a list pins every piece, the operator packs at configuration time without a Git client, and staleness is proposed. ADR 0019 is not edited.

## 11. Lots and estimate

About 2,450 lines of code and 2,550 of tests, in three lots after this spec. Each lot is one pull request under about 1,500 lines of code (`AGENTS.md`). The split of E1 is planned now, not kept as a fallback. Against the first estimate (1,800 / 1,950), the review's fixes add about 650 lines of code:

- the wider MCP client and the two-session rule;
- the explicit instruction sets and their guards;
- the URL normalisation;
- the single status writer;
- each role kind's own holding;
- the full-entry rule.

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **E0** | This spec and ADR 0029 | docs | the product owner's reading |
| **E1a** | Content: `TakeCareEquipmentList` (CEL, status, `make generate`, the CRD in `takecare-crds`); `internal/mcp.Client.ListTools` widened to the pinned fields (§3.2); the tool-set digest, the two sessions per round, `status.toolsDigest` and `ToolsPinned` in the connector controller; each role's exported instruction set and its exclusion list, with the two guards of §3.3; `internal/equipment` (the resolver behind its interface, the URL normalisation, the reasons of §5.2) as a library with its table tests; the equipment reconciler, sole writer of the list's status, with the gauge; `config/equipment/digests.yaml` with `make generate` and `make equipment-digests`; ADR 0029's amendments of §10 to spec 16 §8, spec 07 and spec 06. **Useful alone:** the list is validated, the digests are shown on the connectors and in the file, and a team writes its first list by hand. No role is filtered yet: the reconciler reports `NoList` or the list's counts, and the roles' `Equipped` conditions arrive with E1b. | ~1,000 / ~1,050 | the API changes; the operator's generated RBAC (§9) |
| **E1b** | The resolver's use in the five role controllers' rendering and routes (the Doc's, `kine`, `mecano`, `guide`, `intendant`, each with its own connector path), `Audit` and `Enforce`; each role kind's holding of §5.3 (Queued, the Guide's failed turn, the Intendant's skipped pass); `Equipped`, the events and the platform's `EquipmentList`; the envtests per role kind of §7.1; the e2e's steps 1 and 2; the upgrade note and the changelog | ~750 / ~850 | the gateway confirmation (§9) |
| **E2** | The Intendant's equipment proposals (`status.equipmentProposals`, the ConfigMap keys, the digest's counts, the full-entry rule); `takecare review --equipment-file` and `takecare validate --equipment`; the e2e's step 3; the amendments of spec 10 and spec 13 (the reader example included) and of `docs/how-to/takecare-command.md`; `docs/how-to/equipment-list.md` | ~700 / ~650 | the API change on `TakeCareSurvey`; the spec 13 amendment |

Order and seams: E1a, then E1b, then E2. E1b follows E1a. E2 needs E1a's digests and resolver, not E1b's filtering, so E2 may be built beside E1b once E1a has merged.

## 12. Acceptance criteria

1. Without a list, every role's rendering is byte-for-byte today's (envtest goldens), and the platform says `NoList`.
2. Under `Enforce`, a connector no entry pins, or whose tool-set digest the entry does not hold, equips no agent: it gets no tool and no route, and the role's own route and policies to it are pruned. The role says why in `Equipped` and one event, and its coverage follows ADR 0014.
3. Under `Enforce`, a role whose instruction set is not listed renders no agent and says which digest is needed. Each role kind behaves as §5.3 says: a run of the Doc, the Kiné or the Mécano waits `Queued`; a Guide turn ends `Failed` with the not-ready phrase and its record is written; an Intendant survey runs its import and its equipment proposals without the agent pass. Listing the digest resumes the role at the next reconcile, with no restart.
4. Under `Audit`, the default, every role is equipped as without a list, and `Equipped` names what `Enforce` would refuse.
5. A server whose tool description is reworded no longer equips an agent under `Enforce` until its new digest is listed. A server upgraded once, with a stable answer, is `DigestNotListed` and proposed as an `Update`. A server whose two sessions in a round differ is `NotPinnable` and refused.
6. Each role's instruction set is an explicit exported list. Its rendered-golden guard fails when a sentence reaches the rendered instructions without being in the set.
7. The Intendant proposes an `Add` for an unlisted connector, an `Update` for a changed tool set (by tool name only, never past four digests) and a `Remove` for an unused entry, in its status, without the agent pass.
8. `takecare review` writes the accepted equipment proposals into the equipment file, validates it, commits on a local branch and pushes nothing. `takecare validate --equipment` rejects an invalid file.
9. The operator's new rights are only those of §9, and the list's status has one writer. The read-only guard is unchanged and green, and the operator has no Git client or credential for the list.
10. The e2e of §7.2 is green, which proves the published demo-profile digests match the pinned add-ons.

## 13. Decisions of the product owner

The product owner answered the ten open questions of the first draft: "Oui, toutes, comme recommandé" ("Yes, all of them, as recommended"). Each answer is now in the body:

1. **One kind or two:** two kinds (§2), recorded in ADR 0029.
2. **The default enforcement:** `Audit` (§5.4).
3. **The operator's own calls:** not gated in 1.0 (§5.2).
4. **Pinning TakeCare's instructions:** yes, with a complete explicit set and its guard tests (§3.3).
5. **A Bag per role in the list:** no (§3.5).
6. **Servers whose tool list varies:** refused under `Enforce`, detected by two sessions per round so that an upgraded server is not taken for a varying one (§3.2).
7. **An automated pull request for the list:** not now. It stays open, with no mechanism (§6.4).
8. **An amending ADR:** yes, ADR 0029, written with this spec. It covers the split into two kinds and the tool-set digest's trust model (§10).
9. **Who reads the list:** the people's reader role gets `get`, `list` and `watch` on `takecareequipmentlists` (§9).
10. **Publishing the digests:** no release asset in 1.0. The file at the tag is the reference (§7.3).

No question is left open in this spec. Decision 9 takes the conservative reading the product owner chose: the chart ships no reader role, so the documented `takecare-reader` example of spec 13 §6 and its how-to gain `get`, `list` and `watch` on `takecareequipmentlists` (§9), and the chart's RBAC does not change.

## Upstream documentation read

- MCP specification, revision 2025-11-25, "Server features / Tools" (modelcontextprotocol.io, `docs/specification/2025-11-25/server/tools.mdx`): a tool's fields `name`, `title`, `description`, `icons`, `inputSchema`, `outputSchema`, `annotations` and `execution`; tool names case-sensitive, 1 to 128 characters; `listChanged` and `notifications/tools/list_changed` when the list changes; clients must treat annotations as untrusted unless the server is trusted. The operator's MCP client is the official Go SDK at v1.9.0, as `go.mod` pins it.
- kagent 0.10.6, the `Agent` API at the `v0.10.6` tag (`go/api/v1alpha2/agent_types.go`): `skills` (`SkillForAgent`) with `refs` (images, at most 20), `gitRefs` (`url`, `ref` defaulting to `main`, which may be a branch, a tag or a commit, `path`, `name`), `s3Refs`, `gitAuthSecretRef` and `imagePullSecrets`; the skills fetched by an init container into `/skills`; `systemMessage`, `systemMessageFrom` (a ConfigMap or a Secret) and `promptTemplate`.
- RFC 8785, JSON Canonicalization Scheme, for the tool set's serialization: object members sorted by key, array order kept.
- The MCP Go SDK v1.9.0, `mcp.Tool` and `mcp.ToolAnnotations` as the review of this spec read them: the fields decoded are `name`, `title`, `description`, `inputSchema`, `outputSchema`, `annotations` (`title`, `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`), `icons` and `_meta`. There is no `execution` field, and unknown annotation keys are dropped. E1a re-reads it at the pinned version before widening `internal/mcp.Client`.
