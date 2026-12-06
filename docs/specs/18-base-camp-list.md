# 18 — The base camp's equipment list: what may equip an agent, pinned in the customer's Git

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Release | before 1.0, if the product owner judges, from §11's estimate, that the lots fit the 1.0 release candidate |
| Related decisions | ADR 0001, 0008, 0013, 0014, 0015, 0019, 0023, 0026; specs 05, 06 (§5, §11), 07 (§01, §06), 10 (§6 to §8), 13 (§3.4, §3.5, §5), 16 (§8), 17 (MCP-03, proposed) |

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

Two kinds, because the two lists change for different reasons, are reviewed by different people (identity versus platform), and one bad entry in either must not block a change to the other. Both follow ADR 0019 point 2: a resource kept in the customer's Git, applied by their GitOps, which the operator only reads.

**Words.** In the repository's text, "approved list" alone keeps meaning `TakeCareApprovedList`. This spec's list is always "the equipment list", never "approved list". The site's base camp card speaks of "the list of what is validated": that is the equipment list. ADR 0019's "approved list" is the concept; it is now carried by these two kinds, each for its own part of the decision. Open question 1 keeps the other option (one kind) on the table.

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
    - role: Doc                 # Doc, Kine, Mecano, Guide, Intendant
      digests:                  # 1 to 4: the instruction sets reviewed (§3.3)
        - sha256:c03d…
    - role: Intendant
      digests:
        - sha256:5e19…
```

CEL rules: names are DNS labels and unique; an MCP server names exactly one of `addon` and `url`; an `addon` or a `url` appears once in the list; a `url` is `https` (or `http` to a `.svc` or `.svc.cluster.local` host, as spec 05 allows for in-cluster servers) without query, fragment or credentials; a digest is `sha256:` followed by 64 lower-case hex characters, unique in its entry; a `role` appears once; an `image`, when given, ends in `@sha256:` and 64 hex characters.

Status, written with `patch` only: `observedGeneration`; `Ready` (reason `Accepted`, or `Invalid` naming the first rule broken and the entry); the counts of entries by kind; `refused`, the number of pieces the operator left out (or would leave out under `Audit`) across every role, and the first 20 of them, sorted by role kind, namespace, name and piece, each with its reason (§5.2). No digest of the status is a secret: a tool set's digest and an instruction set's digest are public material.

### 3.2 An MCP server's pin: the digest of its tool set

An MCP server is reached by URL; the operator never sees the image behind a customer's URL, and cannot, without reading the customer's pods (ADR 0001, spec 10 §8). What the operator does see, through the discovery the connector controller already runs (spec 05), is the server's answer to `tools/list`. That answer is what an agent is equipped with: the tools' names, what they say they do and what they accept. So an MCP server is pinned by **the digest of its tool set**:

- the tools `tools/list` returns, every page followed (the connector controller already does);
- of each tool, the fields of the MCP specification (revision 2025-11-25, "Tools"): `name`, `title`, `description`, `inputSchema`, `outputSchema`, `annotations` and `execution`; `icons` and `_meta` are left out, as display and transport data;
- the tools sorted by `name`, each tool serialized as JSON in the JSON Canonicalization Scheme (RFC 8785), the list as a JSON array of them, then hashed with SHA-256.

A tool added, removed or renamed, a description reworded (a known route for instructions hidden in a tool's text) or a schema widened changes the digest, and the server no longer equips an agent until a person pins the new digest. A server that changes nothing keeps its digest across restarts and replicas.

A connector's digest is shown in its status (`status.toolsDigest`, new) after each discovery. A server whose digest differs between two consecutive discoveries without a change of the connector's spec, for instance one that builds its tool list per session, is **not pinnable**: its entry cannot match it, the role says so (`NotPinnable`), and the Intendant proposes nothing for it (open question 6).

`image` is declared for the reader and for the Pisteur, which may compare it with the image it sees in the server's pod where its collector reads that namespace (spec 17, SUP-01); the operator never checks it and never uses it to decide.

The add-ons TakeCare ships are pinned the same way, by name and tool-set digest: the chart pins their images (`hack/versions.env`), and the equipment list pins what the customer reviewed of them. Each release publishes the add-ons' digests (§7.3), so that a list can be updated before an upgrade.

### 3.3 Instructions: the digest of the role's instruction set

Instructions are TakeCare's own today: each role's system message is rendered by the operator from the instruction template and the fixed sentences its package embeds (`internal/<role>/instructions.md`, `internal/surveyagent/instructions.md` for the Intendant, the per-connector sentences, the message template), plus values of the install (namespaces read, connector types bound, blind spots). The rendered text changes with the install; the instruction set does not. So a role's instructions are pinned by **the digest of its instruction set**: a SHA-256 over the role's embedded template and fixed texts, in a fixed order, as built into the operator. Each role package exports that set; a unit test proves that changing one sentence changes the digest and that rendering for another install does not.

Pinning instructions makes an upgrade that changes what an agent is told visible and approved, like any other piece: a new release that rewords the Doc's instructions brings a new digest, which the list must name before the Doc runs on it under `Enforce` (§8). Instructions a customer writes themself (spec 07's "consignes" of a team) do not exist yet; when they do, they are prompts (§3.4).

### 3.4 Reserved: skills and prompts

Not in the CRD until a role takes one; the first role that does adds them, additively, in this kind:

- `skills[]`: `name`, then either `image` (a reference ending in `@sha256:` and 64 hex characters) or `git` (`url`, `commit` of exactly 40 hex characters, optional `path`). kagent 0.10.6 takes skills from images (`skills.refs`), Git (`skills.gitRefs`, whose `ref` defaults to the branch `main`) and S3 (`skills.s3Refs`). The operator would render only the pinned form: an image by digest, a Git reference by its full commit, never a branch or a tag; S3 references are refused, since an object prefix has no content digest kagent checks.
- `prompts[]`: `name`, and the reference of a reviewed text with its digest; its source (a file of the customer's repository applied as a ConfigMap, a kagent prompt template) is decided with the first role that takes one.

A role resource would name a skill or a prompt by its entry's name, never by a reference, as ADR 0019 point 3 says.

### 3.5 What a Bag is, then

A Bag (spec 06 §11) stays a view, not a kind and not an entry. The operator **packs** it at configuration time: the role resource's connectors resolved to the MCP servers the list pins, the role's instructions resolved to a pinned instruction set, the Map and the Topo at the revision their connectors serve. The Map needs no pin in the equipment list: its entries are already approved by a merged pull request in the customer's repository (ADR 0015, ADR 0019 point 1), and the Map connector serves a known revision.

A Bag entry per role in the list (which servers this role may take) would repeat the role resource, itself reviewed in Git: ADR 0019 rejected that repetition. Open question 5 keeps it for the product owner.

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
- **the role's instructions** resolve when the list's entry for the role's kind holds the digest of the instruction set this operator carries. Otherwise: `InstructionsNotListed`, naming the digest needed.

Report connectors are not equipment: their tools are never given to an agent, the operator calls them to publish (spec 02 §4). They are resolved and shown like the others, but never left out (open question 3).

### 5.3 What `Enforce` does

- A connector left out is treated as a connector not bound: its tools are not given to the agent, the role's MCP route to it is not rendered, and its namespaces count as not covered by the coverage rule (ADR 0014), so the role may become not `Ready` exactly as when the connector is missing. No new gateway policy: the role's other routes and their allow-lists are rendered as today.
- Instructions left out mean the agent is not rendered: the role goes `Ready` False with reason `InstructionsNotListed`; a run that would start waits `Queued` with that reason, as runs wait for a not-Ready role today; the engine agent last rendered is left as it is and receives no run. When the list gains the digest, the next reconcile renders the agent and the runs start.
- Nothing is deleted: a connector, a route of another role, a record or a kagent session is never removed because of the list.

### 5.4 What `Audit` does

Every role is equipped as without a list. The resolution runs and reports what `Enforce` would leave out, in the same condition, events and status, with reason prefixed `Audit` (`Equipped` stays True, reason `AuditWouldRefuse`). `Audit` is the default: a first list is written from the Intendant's proposals (§6), read in `Audit` until nothing would be refused, then switched to `Enforce` by a pull request.

### 5.5 What a person sees

- On each role, a condition `Equipped`: True (`Equipped`, or `AuditWouldRefuse` with the pieces), False (`EquipmentRefused`) naming each piece left out and its reason, on one line cut at 1,024 characters with how many more. Adding a condition type changes no CRD.
- One `EquipmentRefused` Warning event per role at the transition, and one `EquipmentAccepted` event when the last refused piece is resolved; never at each reconcile.
- On the `TakeCarePlatform`, a condition `EquipmentList`: `NoList` (§8), `Audit` or `Enforce`, with the counts.
- A gauge `takecare_equipment_refused{kind, piece}` (`piece` is `mcpServer` or `instructions`), the number of roles of that kind with a piece left out (or that would be, under `Audit`); its labels have a few values per cluster.
- `takecare status` shows the `Equipped` condition with the others (no change to the command: it already prints the roles' conditions).

## 6. The Intendant's part

### 6.1 It proposes, in its status

At each survey, after the inventory (spec 10 §8), the operator computes the **equipment proposals**: operator code, no model, from what the survey already reads (the `TakeCareConnector`s and their digests from the operator's cache) plus the list and the instruction digests the operator carries. The agent pass never proposes equipment.

- `Add`: a bound connector that no entry names, with its digest; the instruction set of a role kind that has a resource on the cluster and no entry with this digest.
- `Update`: an entry whose server's digest changed: the new digest added to `toolsDigests` (the old kept, so that a person removes it once nothing uses it), with the evidence of what changed, **by tool name only**: the tools added, removed and changed. Never a description or a schema in the evidence: they are the server's text.
- `Remove`: an entry no connector names, or a digest no connector and no role uses since the last two surveys.

Each item is `{id, action, kind, name, entry, evidence[]}`, `kind` being `McpServer` or `Instructions`, `entry` the YAML the list's entry would hold, ids stable across surveys (a hash of the action, the kind and the name), as for the Map's proposals (spec 10 §7). They go into a new `status.equipmentProposals` (the first 20, and the counts) and into the survey's proposals ConfigMap under keys prefixed `equipment-`, within its existing 900 KiB bound; the ConfigMap's rights do not change.

ADR 0019 point 5 is what this does: a newer version never reaches an agent by itself, it is proposed, and a person merges the new pin.

At `Practitioner`, the digest the Intendant posts (spec 10 §6) counts the equipment proposals by action, with their names in the first 20 keys; nothing else changes in it.

### 6.2 The team validates with `takecare review`

`takecare review` (spec 13 §3.4) gains the equipment proposals, after the Map's, on the same screens: the proposal, its evidence and the diff of the equipment file. `--equipment-file` names the file (default `base-camp/equipment.yaml`). It computes the resulting list in memory, validates it as `takecare validate --equipment` does, writes the file, records the decided ids in `.takecare/review.yaml`, then makes its local branch and commit (spec 13 §7). **It never pushes and opens nothing.** The team then pushes and merges through their own Git flow, and their GitOps applies the list.

An accepted proposal never changes `enforcement`: switching to `Enforce` is a person's edit of the file, in its own pull request.

### 6.3 `takecare validate --equipment`

Offline: the file against the CRD's schema and CEL rules (embedded at build time), and the checks they cannot express: a digest's form, duplicate `addon` or `url` across entries. Exit codes as `validate` today (spec 13 §2).

### 6.4 No pull request opened by TakeCare

TakeCare opens no pull request for the equipment list, and no role's code-propose path is reused for it: the product owner rejected reusing the Mécano's path for another role. Any automated pull request for the list is an open question for later (question 7), with no mechanism proposed here.

## 7. The proof

### 7.1 Unit and envtest

- The tool-set digest: golden digests for fixed tool lists; the same digest whatever the order of tools and of JSON keys and with `icons` or `_meta` changed; a different digest for a description reworded, a tool added, an `inputSchema` property added, an annotation changed.
- The instruction-set digest: each role's digest changes when one sentence of its set changes, and not when the install's values change.
- The CEL rules: another name than `main`, `addon` and `url` together or neither, a duplicate `addon` or `url`, a malformed digest, more than four digests, an `http` URL outside the cluster, a duplicate role.
- The resolution table: every reason of §5.2, the report connector never left out.
- envtest, per role kind: without a list, the rendered agent and routes are byte-for-byte those of today's goldens (the migration's proof); under `Enforce`, an unlisted connector's route is absent, its tools are not on the agent, `Equipped` is False with `NotListed` and one event is emitted; under `Audit`, the rendering is today's and `Equipped` says what would be refused; an entry removed unequips after one reconcile; an instruction set not listed holds the role's next run `Queued` and renders nothing until the digest is listed.
- The Intendant's equipment proposals on fixtures: Add, Update (evidence by tool name, no description), Remove, stable ids.
- `takecare review` and `validate --equipment` on a fixture file: Add, Update and Remove written; a result that does not validate writes nothing; the command's write client's method-set test unchanged.

### 7.2 The e2e

On its fresh cluster, before the Doc's investigation, the e2e applies a list in `Enforce` built from the repository's digests file (§7.3), naming the demo's add-ons and the five roles' instruction sets. Then:

1. the Doc's investigation completes as today: this proves the published digests are those of the add-ons as pinned, and fails the run when a pin bump changed a tool set without updating the file;
2. a second knowledge connector, not listed, bound to the Doc: `Equipped` False (`NotListed`), the Doc's route to it absent from the gateway, the investigation still completes on its other connectors;
3. a survey of the Intendant proposes that connector's `Add`; `takecare review --accept all --no-commit --map-dir <tmp> --equipment-file <tmp>/equipment.yaml` writes a file that `takecare validate --equipment` accepts.

No new cluster, no model: the e2e's fake model and fake Slack.

### 7.3 The digests file

`config/equipment/digests.yaml` holds, for the version being built, each role's instruction-set digest (written by `make generate`, from the operator's embedded sets) and each add-on's tool-set digest (written by `make equipment-digests` from a live discovery on the e2e's cluster, since the add-ons are third-party servers whose tool lists exist only when they run, and checked by the e2e of §7.2). At a release, the file at the tag is what a customer copies into their list before upgrading; the release notes point to it. Publishing it as a release asset would change the release workflow (open question 10).

### 7.4 Benches

None needed: the list changes what an agent is equipped with, not how it reasons, and the equipment proposals are deterministic. The benches of a release run with no list, as today; a release where an instruction set changes already runs the role's bench for that change.

## 8. Upgrade and migration

- **No list: today's behaviour, stated plainly.** Without a `TakeCareEquipmentList`, every role is equipped exactly as before this change: every bound connector and the instructions the operator carries. The platform's `EquipmentList` condition says `NoList`: "no equipment list: every bound connector and the shipped instructions equip the roles". The chart's README and the upgrade note say that the filter is off until a list exists. A refusal without a list was weighed and rejected: it would stop every running install at upgrade.
- **The first list** is written from the Intendant's proposals and applied in `Audit` (the default); a person switches it to `Enforce` once nothing would be refused.
- **Each later upgrade, under `Enforce`**, is two pull requests: first add the new release's digests from its `config/equipment/digests.yaml` to the list (up to four digests per entry let the old and new sets be listed together), then upgrade, then remove the old digests (the Intendant proposes their removal). Upgrading without the first step holds every role whose instruction set changed (§5.3) and leaves out every add-on whose tool set changed, until the list is updated; the `Equipped` conditions and the events name each digest needed. The release's upgrade note says so whenever a digest changes.
- **Deleting the list** returns to the behaviour without a list at the next reconcile.

## 9. Rights, CRD, chart, gateway: each change and its gate

| Change | Gate | Exact rule where known |
|---|---|---|
| New kind `TakeCareEquipmentList` (cluster-scoped, `main`), its CEL rules and status; the CRD in the `takecare-crds` chart | API | §3.1 |
| `TakeCareConnector.status.toolsDigest` | API | a string, `sha256:` and 64 hex characters, written by the connector controller |
| `TakeCareSurvey.status.equipmentProposals` | API | §6.1, first 20 items, the counts |
| Operator's generated RBAC | RBAC | `get`, `list`, `watch` on `takecareequipmentlists`; `patch` on `takecareequipmentlists/status`. Nothing else; no Secrets, no write verb on any other resource; the read-only guard unchanged |
| The chart's read-only viewer role gaining `get`, `list` on `takecareequipmentlists` | RBAC (chart) | so that `takecare status` and a team can read it; optional, open question 9 |
| The role routes of an unlisted connector not rendered under `Enforce` | gateway rules, for confirmation | no new policy and no new rule: fewer routes from the existing rendering |
| `config/equipment/digests.yaml` and the `make equipment-digests` target | none | generated, reviewed like code |
| `takecare review --equipment-file`, `takecare validate --equipment` | the `takecare` command, spec 13 amended | local file and local commit only; no new cluster write; its write client's method-set test unchanged |
| Secrets, `captureContent`, pins, workflows, `AGENTS.md` | none | nothing changes (open question 10 for the release workflow) |

## 10. Amendments to other specs

Made when this spec is accepted, in the first build lot:

- spec 16 §8: "skills and prompts are added to the same kind, additively, by the first role that takes a skill" becomes "skills and prompts go into the equipment list, `TakeCareEquipmentList` (spec 18)";
- spec 07 §01: the "Open" line on the list's shape points to spec 18; §06: "the same approved list as the agents' Bags" becomes "the equipment list (spec 18)";
- spec 10 §6 to §8: the equipment proposals (§6.1);
- spec 13 §3.4, §3.5 and §5: `review --equipment-file`, `validate --equipment`; the line "the approved list of ADR 0019 is not written by `init`" becomes "the equipment list (spec 18) is not written by `init`";
- spec 06 §11: the Base camp row names the equipment list;
- spec 17, once it is accepted and this list ships: MCP-03 compares an MCP server in scope with the equipment list's entries (by `addon` or `url`) instead of the `TakeCareConnector`s, as spec 17 already plans; a listed server whose current digest is not listed is the role's `Equipped` condition, not a new check.

No ADR changes: ADR 0019's decision stands (Git is the source, a list pins every piece, the operator packs at configuration time without a Git client, staleness is proposed). This spec fixes the list's shape before a role takes a skill, which ADR 0019 left to that role's spec; open question 8 asks whether the product owner wants that recorded in an amending ADR.

## 11. Lots and estimate

About 1,800 lines of code and 1,950 of tests, in two lots after this spec, each one pull request under about 1,500 lines of code (`AGENTS.md`).

| Lot | Content | Size (code / tests) | Needs at its build |
|---|---|---|---|
| **E0** | This spec | docs | the product owner's reading |
| **E1** | `TakeCareEquipmentList` (CEL, status, `make generate`, the CRD in `takecare-crds`); the tool-set digest in the connector controller and `status.toolsDigest`; each role's instruction-set digest; `internal/equipment` (resolver behind its interface, the reasons of §5.2); its use in the five role controllers' rendering and routes, `Audit` and `Enforce`; `Equipped`, the events, the platform's `EquipmentList`, the gauge; `config/equipment/digests.yaml` with `make generate` and `make equipment-digests`; the e2e's steps 1 and 2; the amendments of §10 except spec 10 and 13; the upgrade note and changelog | ~1,150 / ~1,350 | the API changes; the operator's generated RBAC (§9); the gateway confirmation (§9) |
| **E2** | The Intendant's equipment proposals (`status.equipmentProposals`, the ConfigMap keys, the digest's counts); `takecare review --equipment-file` and `takecare validate --equipment`; the e2e's step 3; the amendments of spec 10 and 13; `docs/how-to/equipment-list.md` | ~650 / ~600 | the API change on `TakeCareSurvey`; the spec 13 amendment |

Seams: E1 is useful alone: a team writes its list by hand from `config/equipment/digests.yaml` and the connectors' `status.toolsDigest`, and the filter works. E2 follows E1. If E1 heads past its size, it splits between the kind, the digests and the resolver (E1a) and the role controllers' use of it (E1b), at the cost of one more pull request.

## 12. Acceptance criteria

1. Without a list, every role's rendering is byte-for-byte today's (envtest goldens), and the platform says `NoList`.
2. Under `Enforce`, a connector no entry pins, or whose tool-set digest the entry does not hold, equips no agent: no tool, no route; the role says why in `Equipped` and one event; its coverage follows ADR 0014.
3. Under `Enforce`, a role whose instruction set is not listed renders no agent and starts no run, and says the digest needed; listing it resumes the role at the next reconcile, with no restart.
4. Under `Audit`, every role is equipped as without a list, and `Equipped` names what `Enforce` would refuse.
5. A server whose tool description is reworded no longer equips an agent under `Enforce` until its new digest is listed.
6. The Intendant proposes an Add for an unlisted connector, an Update for a changed tool set (by tool name only) and a Remove for an unused entry, in its status, without the agent pass.
7. `takecare review` writes the accepted equipment proposals into the equipment file, validates it, commits on a local branch and pushes nothing; `takecare validate --equipment` rejects an invalid file.
8. The operator's new rights are only those of §9; the read-only guard is unchanged and green; the operator has no Git client or credential for the list.
9. The e2e of §7.2 is green, which proves the published digests match the pinned add-ons.

## 13. Open questions

1. **One kind or two.** Spec 16 §8 planned to add skills and prompts to `TakeCareApprovedList`. This spec proposes a second kind (§2). The other option keeps one list and one review, at the price of mixing identity entries and equipment entries in one resource, one file and one set of reviewers. Recommendation: two kinds.
2. **The default enforcement.** `Audit` is proposed (§5.4), so that a first list never stops an install. `Enforce` by default would make a list mean filtering at once.
3. **The operator's own calls.** The list gates what an agent is equipped with. The operator's own calls (publishing through the report connector, the Intendant's import through the cluster and metrics connectors) are not gated: gating them would stop publication or surveys on a digest change. They could be gated under `Enforce` later.
4. **Pinning TakeCare's instructions.** Proposed (§3.3), so that a reworded instruction reaches an agent only once approved. The cost is one list update per release whose instructions change. The other option pins third-party pieces only (MCP servers, later skills and prompts).
5. **A Bag per role in the list.** Not proposed (§3.5, ADR 0019's rejected alternative). It would let the list say which role may take which server, beyond the role resource.
6. **Servers whose tool list varies.** A server that answers `tools/list` differently per session or per caller cannot be pinned by digest (§3.2). Whether such a server is refused under `Enforce`, as proposed, or pinned by another means (a set of tool names only) is for the product owner.
7. **An automated pull request for the list.** Later, with no mechanism proposed (§6.4).
8. **An amending ADR.** None proposed (§10). If the product owner wants the split of ADR 0019's list into two kinds, or the tool-set digest as the pin of an MCP server, recorded as a decision, an ADR that amends ADR 0019 is written with E1.
9. **Who reads the list.** Whether the chart's read-only role gains read on `takecareequipmentlists` (§9).
10. **Publishing the digests.** Whether `config/equipment/digests.yaml` is also published as a release asset, which changes the release workflow; until then, the file at the release's tag is the reference.

## Upstream documentation read

- MCP specification, revision 2025-11-25, "Server features / Tools" (modelcontextprotocol.io, `docs/specification/2025-11-25/server/tools.mdx`): a tool's fields `name`, `title`, `description`, `icons`, `inputSchema`, `outputSchema`, `annotations` and `execution`; tool names case-sensitive, 1 to 128 characters; `listChanged` and `notifications/tools/list_changed` when the list changes; clients must treat annotations as untrusted unless the server is trusted. The operator's MCP client is the official Go SDK at v1.9.0, as `go.mod` pins it.
- kagent 0.10.6, the `Agent` API at the `v0.10.6` tag (`go/api/v1alpha2/agent_types.go`): `skills` (`SkillForAgent`) with `refs` (images, at most 20), `gitRefs` (`url`, `ref` defaulting to `main`, which may be a branch, a tag or a commit, `path`, `name`), `s3Refs`, `gitAuthSecretRef` and `imagePullSecrets`; the skills fetched by an init container into `/skills`; `systemMessage`, `systemMessageFrom` (a ConfigMap or a Secret) and `promptTemplate`.
- RFC 8785, JSON Canonicalization Scheme, for the tool set's serialization.
