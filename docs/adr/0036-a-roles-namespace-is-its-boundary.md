# ADR 0036 — A role's namespace is its boundary

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-10 |
| Relates to | ADR 0001, ADR 0003, ADR 0008, ADR 0023; specs 06 (§1), 12, 19, 20; issues #506, #507 |

## Context

ADR 0003 moves the API to `v1beta1` as soon as a customer runs TakeCare outside a demo, with no more breaking changes without a conversion webhook (`docs/adr/0003-api-naming-versioning-language.md:70`). A conversion webhook converts an object's fields from one version to another. It cannot move an object to another namespace, and it cannot change what a bare name in a stored object refers to. Whatever a reference means when `v1beta1` ships, it means for good.

Every reference between TakeCare objects is already a bare name, resolved in the namespace of the object that holds it or, for a cluster-scoped singleton, in the operator's namespace:

- a record's `RoleRef` is a kind and a name, with no namespace (`api/v1alpha1/takecareinvestigation_types.go:36-41`), and the operator reads the role in the record's namespace (`internal/controller/investigation/controller.go:146`, `internal/controller/investigation/worker.go:821`);
- a role's connectors are listed by name (`api/v1alpha1/takecaredoc_types.go:55-56`) and read in the role's namespace (`internal/controller/investigation/worker.go:758`, `internal/controller/kine/runner.go:576`, `internal/controller/intendant/triggers.go:277`, `internal/controller/guide/connectors.go:89`);
- a verdict's `targetRef` names the record judged "in the verdict's namespace" (`api/v1alpha1/takecareverdict_types.go:53-58`; ADR 0023, `TakeCareVerdict`), and the operator reads it there (`internal/controller/verdict/controller.go:155`);
- a connector's `SecretRef` names a Secret "in the referring object's namespace" (`api/v1alpha1/takecareconnector_types.go:259-263`);
- the newer specs write the same rule for their own references: `mecanoRef`, `coachRef` and `nutriRef` are "in the record's namespace" (`docs/specs/12-mecano.md:74`, `docs/specs/19-coach.md:131`, `docs/specs/20-nutri.md:129`).

Today all of these resolve in one namespace: the operator caches its connectors, roles, records and verdicts in the operator's namespace only (`internal/cachescope/cachescope.go:33`, `:50-62`).

A design study (#506) settled, for after 1.0, that a Team is a namespace: the boundary for rights, network policies, the agents' identities and the people's actions. The product owner decided that the operator's namespace is the only Team in 1.0, with no migration, and remarked that this is temporary: after 1.0 each Team, the SRE Team included, gets a namespace of its own. Writing the rule now keeps a new kind from adding a reference across namespaces before the API freezes, which a later version could not undo.

## Decision

1. **A role's namespace is its boundary.** The connectors a role names, the records it produces (investigations, surveys, reviews, maintenances, conversations, whose `spec.guide` names their Guide, and every later record kind), the verdicts on those records, a record's `RoleRef` and a verdict's `targetRef` all live in, and resolve in, the role's own namespace. A reference between TakeCare objects is a bare name (with its kind where several kinds are possible), never a namespace and a name.
2. **No TakeCare kind holds a reference across namespaces that grants or resolves anything.** No field lets an object in one namespace bind, read, judge, pause or act on an object in another. A new kind or field that would need one starts with a new ADR.
3. **One case is left open: lineage.** A record may later name the pass it continues, and that pass may live in another namespace (a hand-off to another Team crosses the boundary by design). Such a field is a lineage reference only: it is shown and followed by people and tools, it grants nothing, and no controller resolves rights, connectors or targets through it. This ADR does not promise that a run's conversation id is the record's name: a record's name is unique within its namespace only.
4. **1.0 serves the operator's namespace only.** Every role, record, verdict and connector of 1.0 lives there. This is temporary: after 1.0, each Team gets a namespace of its own, the SRE Team included, and the operator's namespace keeps the operator and the platform-wide objects (the cluster-scoped `main` singletons and what they name, such as the platform's gateway). Moving a role to its Team's namespace is recreating it there, with its connectors; no conversion is involved, and none is promised.
5. **What the rule does not cover.** A role's ground (`scope.namespaces`, a cluster connector's `kubernetes.namespaces`) names the workload namespaces it reads; that is what it looks at, not a reference between TakeCare objects. A namespace recorded in a status or a finding (an alert's namespace, a Pisteur finding's object, a survey's inventory item, an equipment refusal) describes what was seen, and resolves nothing.

## Consequences

- Spec 06 §1 states the rule and points here. Specs that add a reference write it as a bare name "in the record's namespace", as specs 12, 19 and 20 already do.
- A reviewer refuses a new `namespace` field next to a reference between TakeCare objects, unless it is a lineage reference under decision 3 or a new ADR allows it.
- Moving to one namespace per Team after 1.0 widens the operator's cache and its Roles from one namespace to a list, and recreates roles where they belong; the stored objects keep their meaning.
- The companions frozen before 1.0 with this rule, by the product owner's decision, none adding an API field:
  - F2: the model route path gains the namespace (`/roles/<namespace>/<kind>.<name>/models/<model>`), as the MCP paths already have it: lot B3, #467, a gateway rule change with its own go;
  - F3: the Coach's node-level checks stay a layer a Coach can run without: #503;
  - F4: a stored judgement or archive entry names its role by namespace, kind and name: #487, #442;
  - F5: every new command keeps `--namespace` and prints the namespace in its JSON: #449, #450.
- What stays additive after 1.0, without a conversion: a Team field or a `TakeCareTeam` kind, the Map's team key, list scopes for the operator and the commands, and the Bib's subject format, which is unchanged.

## Rejected alternatives

- **Namespaced references now (`{namespace, name}`)**: it would let a role in one namespace bind or judge objects in another, which is exactly what a Team boundary must forbid, and a field once shipped in `v1beta1` cannot be taken back without a breaking change.
- **Leave the rule unwritten until Teams are designed**: every reference already follows it, but nothing would stop a new kind from adding a cross-namespace reference before the freeze; after `v1beta1`, a conversion webhook could not undo it.
- **One namespace per Team in 1.0**: the product owner chose to serve only the operator's namespace in 1.0, with no migration; the rule keeps the later move to a recreation.
