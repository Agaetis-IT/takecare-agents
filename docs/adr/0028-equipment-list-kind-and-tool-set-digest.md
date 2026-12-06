# ADR 0028 — The equipment list is a kind of its own, and an MCP server is pinned by the digest of its tool set

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-06 |
| Amends | ADR 0019 (point 2: the list's shape and its kind; what pins an MCP server) |
| Relates to | ADR 0001, ADR 0008, ADR 0014, ADR 0026; specs 05, 06 (§11), 10, 13, 16 (§8), 18 |

## Context

ADR 0019 decided that an agent is equipped only with what an approved list in the customer's Git pins, and left the list's shape to "the spec of the first role that takes a skill". Spec 16 §8 then shipped `TakeCareApprovedList` for the Rope's callers (the Bib, ADR 0026) and said that skills and prompts would later be added to the same kind.

Spec 18 fixes the list's shape before any role takes a skill, because every agent is already equipped with two pieces nobody pins: the MCP servers it calls and the instructions it runs on. It makes two decisions ADR 0019 did not make. An accepted ADR is not edited (`AGENTS.md`), so they are recorded here.

- **Two lists change for different reasons.** Who may call TakeCare changes when a team or a person joins or leaves, and is reviewed by whoever owns identity. What an agent may be equipped with changes when a server, a release or a skill changes, and is reviewed by whoever owns the platform. In one resource, one bad identity entry would hold back an equipment change, and the reverse.
- **An MCP server has no artefact the operator can pin.** It is reached by URL. The operator never sees the image behind a customer's URL, and could not without reading the customer's pods (ADR 0001, spec 10 §8). What the operator does see, through the connector discovery it already runs (spec 05), is the server's answer to `tools/list`. The operator's MCP client is the official Go SDK at v1.9.0 (`go.mod`). Its `Tool` type decodes `name`, `title`, `description`, `inputSchema`, `outputSchema`, `annotations` (the keys of `ToolAnnotations`), `icons` and `_meta`. It drops `execution` from the MCP specification's revision 2025-11-25, and it drops any annotation key it does not know.
- **The gateway checks tool names only.** The kagent agent calls `tools/list` itself, through the gateway, in its own session. The gateway's allow-list (ADR 0008) checks which tool is called, not what the server said about it.

## Decision

1. **The equipment list is a kind of its own: `TakeCareEquipmentList`.** It is cluster-scoped and named `main`, and it lists what an agent may be equipped with: MCP servers and instructions now, skills and prompts later, added to this kind by the first role that takes one. `TakeCareApprovedList` keeps listing who may call TakeCare (spec 16 §8), and only that. Both follow ADR 0019 point 2: a resource kept in the customer's Git, applied by their GitOps, which the operator only reads.
2. **An MCP server is pinned by the digest of its tool set.** The digest is the SHA-256 of the JSON Canonicalization Scheme form (RFC 8785) of the tools that `tools/list` returns, every page followed and the tools sorted by name. It covers only the fields the pinned SDK decodes, other than display and transport data: `name`, `title`, `description`, `inputSchema`, `outputSchema` and the known `annotations` keys. A field the SDK drops is not pinned. Arrays are hashed in the order the server sends them. The list's entry names the server (an add-on by name, or a URL) and the digests it accepts. A declared image reference is for the reader only, and the operator never checks it.
3. **A server is pinnable only if its tool set is stable.** Each discovery round calls `tools/list` in two separate sessions. If the two answers differ, or if one name appears twice, the server has no digest and equips no agent under enforcement. An answer that changed between rounds but is stable within a round is a new digest, which the Intendant proposes (ADR 0019 point 5).
4. **The limit of the pin is stated, not hidden.** The pin catches a server whose tool set changes for every caller. It does not catch a server that answers the operator's discovery and the agent's own session differently, or one that changes its list during a session (`notifications/tools/list_changed`). A change made for every caller goes unseen for at most one discovery interval, which is ten minutes today, plus one reconcile. Detecting a server that answers differently per session would need the gateway to compare what each session receives, and no gateway rule does that today.
5. **TakeCare's own instructions are pinned the same way.** Each role pins an explicit, exported list of its instruction parts: templates, message templates, answer schemas and fixed sentences. A guard test ties the rendered instructions to that list's digest, so that a sentence missing from the list fails the build.

## Consequences

- A reworded tool description, a new tool or a widened schema stops equipping an agent under enforcement until a person pins the new digest. So does a reworded TakeCare instruction.
- The operator's MCP client must keep each tool's pinned fields, not only its name, description and read-only hint. Discovery opens two sessions per round instead of one.
- An add-on's digest depends on its values and on the chart's profile. The repository publishes the digests for the profile its e2e proves; any other install takes the digests its connectors report.
- Specs that change: 16 §8 (skills and prompts go into the equipment list), 07 §01 and §06, 10 §6 to §8 (equipment proposals), 13 §3.4, §3.5, §5 and §6, and 06 §11. Spec 18 holds the details.
- Supersedes nothing. ADR 0019's decision stands: Git is the source, a list pins every piece, the operator packs at configuration time with no Git client, and staleness is proposed. This ADR fixes what ADR 0019 left open.

## Rejected alternatives

- **One kind for both lists (spec 16 §8 as written).** It would mean one review and one file, but it mixes identity entries and equipment entries, their reviewers, and the reasons they change. One bad entry would block both.
- **Pinning an MCP server by image digest.** The operator cannot see the image behind a customer's URL without reading the customer's pods, which ADR 0001 rules out. An image reference is still declared, for the reader and for the Pisteur.
- **Pinning by tool names only.** It would let a description be rewritten without anyone seeing it. That is a known route for hidden instructions, and closing it is the reason the digest exists.
- **Hashing the raw `tools/list` bytes, `execution` included.** The pinned SDK does not hand those bytes to the operator. Reading them would mean a second MCP client beside the SDK, for a field no agent of ours uses.
- **Normalising arrays (sorting `required`).** That would mean walking every JSON Schema with rules of our own. A server that reorders its arrays between sessions is caught by decision 3, and a stable order costs nothing.
