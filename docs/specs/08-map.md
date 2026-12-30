# 08 — The Map

| | |
|---|---|
| Status | Proposed |
| Date | 2026-11-05 |
| Related decisions | ADR 0008, 0014, 0015, 0044 (§10); specs 02, 05, 06 (§5 invariant 4, §11), 07 (§01 Intendant), 10, 13, 17, 19 |

## 1. Purpose

The Map is the customer's. One common Map per scope, owned by the customer's team, shared by every agent. Light, multi-layer and vendor-neutral, its vocabulary is aligned with the [Backstage software catalogue](https://backstage.io/docs/features/software-catalog/) and the [OpenTelemetry semantic conventions](https://opentelemetry.io/docs/specs/semconv/). A knowledge graph may later replace its storage; nothing in the agents depends on that.

The Intendant keeps it (spec 07, sheet 01); every agent reads it through the `map` connector (ADR 0015).

## 2. Ontology

**Entity types (11).**

| Type | Key prefix | Definition | Example |
|---|---|---|---|
| Service | `service` | Something a team answers for, as its users see it | `service/billing-api` |
| Compute unit | `compute` | What runs a service: a workload, a virtual machine, a function | `compute/billing-api` (the Deployment) |
| Data store | `datastore` | A database or cache a service reads and writes | `datastore/billing-db` |
| Storage | `storage` | A volume, a bucket, a file share | `storage/billing-exports` |
| Network element | `network` | A load balancer, a proxy, a gateway, a DNS zone | `network/billing-db-proxy` |
| Identity | `identity` | An account a workload acts as: a ServiceAccount, a cloud role | `identity/billing-api` |
| External dependency | `external` | A service outside the customer's ground: a payment provider, a SaaS API | `external/payment-provider` |
| Team | `team` | Who answers for entries | `team/platform` |
| Environment | `environment` | Where entries are deployed: a namespace, an account, a region; a workload cluster `environment/<cluster>`, a namespace of a named cluster `environment/<cluster>.<namespace>` (ADR 0016 §5) | `environment/demo-apps` |
| Observability source | `observability` | Where signals about entries come from | `observability/prometheus` |
| Runbook | `runbook` | A procedure that applies to entries | `runbook/proxy-timeout` |

**Relations (7).**

| Relation | From → to | Definition | Example (the demo) |
|---|---|---|---|
| depends on | any → any | The source needs the target to work | `service/billing-api` depends on `datastore/billing-db` |
| runs as | service → compute unit | The compute unit that runs a service | `service/billing-api` runs as `compute/billing-api` |
| belongs to | any → team | The team that answers for the entry | `service/billing-api` belongs to `team/platform` |
| deployed in | compute unit, data store, network element → environment | Where the entry runs | `compute/billing-api` deployed in `environment/demo-apps` |
| observed by | any → observability source | Where the entry's signals come from | `service/billing-api` observed by `observability/prometheus` |
| documented by | any → runbook | The procedures that apply | `service/billing-api` documented by `runbook/proxy-timeout` |
| alerted by | any → an alert name | The alerts that fire on the entry, by name as the alert source names them | `service/billing-api` alerted by `HighErrorRate` |

Read together, the demo's chain: `service/billing-api` runs as `compute/billing-api`, deployed in `environment/demo-apps`, depends on `datastore/billing-db`, observed by `observability/prometheus`, alerted by `HighErrorRate`, documented by `runbook/proxy-timeout`.

## 3. Entries

Every entry carries:

- a stable **key** `type/name` (`service/billing-api`), never a cloud resource ID alone;
- its **provenance**: `declared` (written by a human), `discovered` (found by the deterministic discovery), `proposed` (suggested by an agent);
- its **status**: `proposed` or `validated`;
- its **dates**: `created`, `lastValidated`, `lastSeen` (by the discovery);
- free **`labels`**;
- an **`owner`**, a team key;
- its **`sources`**: the cloud or cluster identifiers it maps to. A `kubernetes` source is `[<cluster>/]<namespace>[/<Kind>/<name>]`, the segments' count telling the forms apart: a namespace, a named cluster's namespace, an object, a named cluster's object. Without a cluster, the source is on the unnamed cluster (a single-cluster install, the demo), which coexists with named ones; the cluster is a DNS label and needs its entry `environment/<cluster>`, as a dotted environment key does (ADR 0016 §5). A `knowledge` source, `<connector>/<recordId>`, names the record of a `knowledge` connector that a runbook entry maps to (`knowledge: runbooks/RB-014`, spec 10 §4).

Only validated entries are used for routing and scope.

## 4. Storage and layout

- Files in the customer's Git, UTF-8 YAML, **one file per entity** at `map/<type>/<name>.yaml`, validated by pull request.
- A relation is declared on the entry it starts from (the "from" side of the table above).
- A `map/README.md`, written by the Map tooling, says how the directory is organised.
- A schema (JSON Schema 2020-12, shipped in this repository as `api/map/entry.schema.json`) validates the files in the customer's CI; the server also checks what the schema cannot express: the key matches the file's place, every relation target exists, the types at each end of a relation follow §2, the dates exist. It reports every fault at once. The Map server refuses a Git reference that does not validate and keeps serving the last valid one.
- Git history is the Map's history: `map_at(date)` reads the last commit at or before that date.

```yaml
# map/service/billing-api.yaml
key: service/billing-api
provenance: declared
status: validated
created: 2026-11-05
lastValidated: 2026-11-05
owner: team/platform
labels: { tier: critical }
sources:
  - kubernetes: demo-apps/Deployment/billing-api
relations:
  runsAs: [compute/billing-api]
  dependsOn: [datastore/billing-db]
  observedBy: [observability/prometheus]
  alertedBy: [HighErrorRate]
  documentedBy: [runbook/proxy-timeout]
```

An `alertedBy` item is the alert's name, or `{name, expr}` when it carries the alert's expression as the alert source defines it (the Intendant's import does, spec 10 §4):

```yaml
relations:
  alertedBy:
    - name: HighErrorRate
      expr: sum by (service, namespace) (rate(http_requests_total{status="504"}[1m])) / sum by (service, namespace) (rate(http_requests_total[1m])) > 0.02
```

## 5. The connector

Type `map`, server `takecare-agents-mcp-map`, an add-on like `report-slack` (spec 05). It reads one repository and one branch, with a read-only deploy key or token from a Secret (spec 05's rules), and polls on an interval; the webhook comes when the open question on its secret is settled.

The server is configured with the repository's URL (HTTPS or SSH), the branch, the directory holding `map/` and the poll interval (one minute by default, ten seconds at least). The credential is a file mounted from a Secret, read at every fetch: an HTTPS token with its username, or an SSH deploy key with a `known_hosts` file, required (a host key is always checked). HTTPS goes through the CA bundle and the proxy of the environment. At every poll the server lists the branch's head on the remote; when it moved, it clones the branch into a fresh in-memory storage, keeps a compact history (each commit's hash, date and first parent, and the trees and files under `map/`, shared between revisions) and drops the clone. Between polls its memory is the Map's own history, never the rest of the repository; while a moved head is read it holds the whole branch once, and the chart's values say how to size the memory limit for it. `map_at` reads that compact history and still reaches every revision of the branch. A revision that does not validate is reported in `/statusz` and the last valid one keeps serving; a server that starts on an invalid head serves the newest valid revision before it.

| Tool | Input | Output |
|---|---|---|
| `entry` | `key` | the entry as declared, plus `inbound`: the entries whose relations point to it, by relation |
| `neighbours` | `key`, `relation?`, `direction?` (`out`, `in`, both by default) | `[{key, type, status, relation, direction}]` |
| `blast_radius` | `key`, `maxDepth?` (5 by default, 20 at most) | `[{key, type, status, depth, via}]`, nearest first |
| `path` | `from`, `to` | `{found, steps: [{from, relation, direction, to}]}`, the shortest chain in either direction |
| `map_at` | `key?`, `date` (YYYY-MM-DD or RFC 3339) | the entry, or the list of entries (key, type, status), as the Map was at that date, with its revision |

Blast radius follows the reverse of `dependsOn`, `runsAs` and `deployedIn`: what depends on the entry, runs as it, or is deployed in it. For `map_at`, a date without a time means the end of that day; over Git, it reads the last commit of the branch at or before that time, by committer date, and a revision that does not validate is an error, never a fall-back to another one (the last 16 revisions read are kept loaded).

All five are `read`, none `content` (ADR 0014). Errors: unknown key, invalid reference, date before the first commit.

The server also answers **`GET /resolve`** for the operator's alert intake (spec 02 §1), with the query `namespace`, `alert` (the alert name), `workload`, `service` and `cluster` (optional; empty for the unnamed cluster): `200 {key, revision}` on a hit, `404 {reason, revision}` on a miss (`reason` is `none` or `ambiguous`), `503` while no Map is loaded. It is not an MCP tool: agents never call it and the gateway does not route it; the add-on's ingress policy admits the operator. The rule is in §7.

## 6. Who writes

Never an agent. The Intendant's survey (spec 10) proposes entries in its record's status, the deterministic import's and the agent's alike (spec 06 §5, invariant 4); a human turns them into a pull request with `takecare review` (spec 13 §3.4), which writes the accepted entries as files and commits them on a local branch, and merges it. `takecare review` never writes into a cluster and never pushes: the person pushes and opens the pull request with their own tools. A validated entry that the import no longer sees is not marked: it keeps its `lastSeen`, and the survey proposes its removal.

## 7. What the Map is used for

- **Scope by entities** (ADR 0014 §4).
- **Routing and the incident key** (ADR 0015 §4 and §5). The intake resolves a firing alert to an entry with `/resolve` (§5): among the `validated` entries, those with a `kubernetes` source `[<cluster>/]<namespace>/<Kind>/<name>` on the alert's cluster (`/resolve`'s `cluster` parameter, empty for the unnamed cluster) and in its namespace whose `<name>` is the alert's workload or, when none is, its `service` label; one candidate is a hit; with several, the one whose `alertedBy` lists the alert's name is the hit; anything else is a miss, `none` without a candidate, `ambiguous` with several left. A `proposed` entry never resolves. The demo's `HighErrorRate` on `billing-api` resolves to `service/billing-api`: `compute/billing-api` has the same source, the service's `alertedBy` decides.
- **Readiness by coverage** (ADR 0014 §1). A role's `scope.entities` are read through its Map connector's `entry` tool. An entity is checked when its type has state on a ground: `service`, `compute`, `datastore`, `storage`, `network`, `identity`. It is covered when it is `validated` and one of its `sources` is read:
  - `kubernetes: [<cluster>/]<namespace>/...` in a namespace that a cluster connector of that cluster, given to the role, reads;
  - `azure: <ARM ID>`, `/subscriptions/<id>[/resourceGroups/<name>][/providers/...]`, whose subscription is in the reach of a cloud connector given to the role and, when that subscription lists resource groups, whose group is one of them (ADR 0021 §6). A resource outside any group is held only by a whole-subscription reach. Every comparison folds case; an extension resource keeps its first resource group; an ID with an empty segment (a doubled or trailing slash) or another shape is not read as a source.

  Otherwise it is a blind spot:
  - `NotInMap`: the key is not in the Map;
  - `NotValidated`: the entry is `proposed`;
  - `NoAccess`: neither a `kubernetes` nor an `azure` source among its sources;
  - the reason of its first unread source: its namespace's, or for an `azure` source, `NoAccess` when no bound cloud connector's reach holds it and `ConnectorNotReady` when the ones that do are not given.

  `environment/<namespace>` is covered when the namespace is read. `team`, `observability`, `runbook` and `external` are never blind spots: there is nothing to read on a ground. When the Map connector is not given to the role (not discovered, no read tool), every checked entity is `ConnectorNotReady` and the role is `Degraded`, not blocked: its namespaces may still cover the ground. The operator caches the answers per connector and Map revision (`status.mapRevision`, which the connector controller reads from the add-on's `/statusz`): a new revision re-reconciles the role, and a customer's own Map server, which has no revision, is asked at every reconcile with a three-second timeout. The lookups stop at the first server error: the remaining entities carry that error.
- **Replay**, with `map_at` and the `history` connector (step 2).

## 8. Out of scope for the light Map

Runtime metrics, logs and secrets (they stay in their sources); automatic writes; vendor-specific types; the Intendant's discovery importers (spec 10).

## 9. Acceptance criteria

1. The demo scenery's Map validates against the schema, and its `map` connector is Ready with the five read tools, none content; the Doc binds the Map and the tools answer through the gateway with its allow-list (bench of 2026-11-07).
2. `map_at` on a date before a change returns the earlier entry.
3. A file that fails the schema leaves the server on the last valid reference, with a condition on the connector.
4. An alert whose labels resolve to a validated entity is keyed by that entity; one that does not is keyed by namespace plus workload.
5. Two Docs with overlapping `scope.entities` give `ScopeOverlap` on the later one.

## 10. The Map at scale (amendment, ADR 0044)

Accepted with ADR 0044, which gives the reasons. **Not built yet**: §1 to §9 describe what runs until issue #428, except `entries` (§10.6), which comes with issue #596. Where this section differs from §1 to §9, it replaces them once built.

### 10.1 Entries and attached objects

People review entries of the types service, team, environment, data store, external dependency, runbook and observability source, with their relations and alerts. Workloads (Deployment, StatefulSet, DaemonSet, CronJob), Services, Ingresses and HTTPRoutes, ServiceAccounts and volume claims **attach** to a service by a selector and need no file. A file for one of them stays valid.

A `service` entry may carry `attach`, a list of selectors:

```yaml
schemaVersion: 2
key: service/checkout
provenance: declared
status: validated
created: 2026-12-30
owner: team/shop
attach:
  - kubernetes: shop
    labels: { app.kubernetes.io/instance: checkout }
```

- `kubernetes`, required: `[<cluster>/]<namespace>`, the namespace forms of §3's `kubernetes` source. A cluster needs its entry `environment/<cluster>`, as in a source.
- `labels`, optional: at most four exact pairs, all required. Absent or empty: every object of the five kinds in the namespace.
- `attach` holds 1 to 50 selectors; an empty list, and two equal selectors in one file, are faults.
- Any other type of entry with `attach` is a fault. Only validated services attach objects.

An object goes to, in order: the validated entry whose `sources` names it (a `proposed` entry's `sources` counts for nothing); for a volume claim, where its StatefulSet goes (§10.4); the service whose matching selector has the most label pairs; nothing, when two services tie or none matches. When two selectors of one service match with as many pairs, the first in the file is the one recorded. An object that goes to nothing is **unattached**, and listed in the survey. Azure entries (spec 10 §4.1) are not concerned.

### 10.2 Teams and attachments

In all of §10, a namespace is one cluster's (ADR 0016 §5): `east/shop` and `west/shop` are two namespaces, never judged, counted or listed together.

The team of an entry is its `owner`; without one, every team of its `belongsTo` counts. The entries of a namespace are the validated entries, of any type, that name it in `sources` or `attach`, and its environment entry. The namespace is **shared** when these entries show one of:

- two different teams, on two entries or on one;
- two services or more, one of them without a team;
- a service without a team beside an entry that has one.

An entry of another type without a team does not count.

- **In a namespace that is not shared**, a new object attaches; an object whose labels now match another service follows them; an object whose labels match nothing any more, or tie, keeps its last service, and the survey proposes to name it in `sources`. It keeps it only while the selector that attached it is in the service's file, unchanged. The survey lists each of the three.
- **In a shared namespace**, nothing attaches. The survey proposes to name each matching object in a service's `sources`, one proposal per object.

An attachment gives no right: it is no input to a connector's namespaces, a Kubernetes right, a gateway rule or an allow-list, never the target of a tool that acts, and never moves a workload in or out of a role's review. Coverage (§7) and `ScopeOverlap` read the namespaces written in the selectors, as they read those of the sources.

### 10.3 The record and resolution

**The survey's record.** Each survey writes its attachments in a ConfigMap of its own, with the proposals' rules (spec 10 §7). For each namespace, it gives the time of the last survey that listed it whole, every kind (one that the cluster does not serve, such as HTTPRoute without the Gateway API, does not count against it, and its entries are not counted as missing); under it, each service and its selector, written once; under the selector, the objects it attached, each with, when it is missing, since when and for how many surveys. The same counts are kept for the entries whose objects are missing. Two things are in no file: the last service of an object that lost its label, and these counts. Losing them only makes a removal later, or an alert a miss.

- A survey starts from the record of its Intendant's newest completed survey, which retention keeps (spec 10 §10). A survey that failed records nothing.
- What a survey tried to list and could not, a kind or a namespace, is carried over unchanged, its counts and its time included. **A namespace that the survey no longer has to list leaves the record at once**: out of the Intendant's scope, dropped from the connector, or on the list of ignored namespaces. No removal is proposed for its entries on that account. A namespace deleted from the cluster is another case: its objects are missing (§10.4), and their counts are kept, in scope or not.
- The record holds at most 900 KiB, shared between the namespaces it speaks of: each may use an equal part, and what the smaller ones leave goes to the larger ones (spec 19 §4.1's rule). A namespace that needs more than its part keeps, in order: the workloads already there, the new workloads, the Services, the other kinds, the counts of missing entries; each by name. The survey says how many it left out of which namespace. The proposals' ConfigMap is shared out the same way, between the namespaces of its proposals; those tied to no namespace count as one more.
- An object takes about 40 bytes, 80 when it is missing: `{"object":"Deployment/checkout-worker"},` is 40, and the same with `"missingSince":"2026-12-28","missed":2` is 79. A namespace with one service adds about 200. With 100 namespaces that all need their whole part (9 KiB), each then keeps about 200 objects, or about 110 if all were missing.

**The Map server's copy** is the ConfigMap `takecare-map-attachments`, in the operator's namespace, owned by the connector that the chart installs for its Map server.

- It holds the attachments only. Each namespace comes whole from one record: among the newest completed survey of each Intendant that binds this connector, the one that listed the namespace whole last. A namespace that no survey listed whole is still taken, as the oldest; between two such, from the newest survey. What is carried over keeps its older time, so it never hides a fresh listing. The copy has the record's bound and shares.
- The operator's leader alone writes it, after each completed survey, and at its start when the copy is missing: deleted, then created, with a precondition on its UID, since the operator has no `update`. A survey that finds the copy changed or created meanwhile reads the records again and starts its replacement again, a few times; so does one whose creation fails. After that it says so, and the next survey replaces the copy. A ConfigMap of that name with another owner is never touched, and the survey says so.
- It carries the two labels that the chart's admission policy `takecare-operator-configmaps` asks of a survey's ConfigMap: `app.kubernetes.io/managed-by: takecare-operator`, and `takecare.agaetis.fr/survey` with the name of the survey it was made after, as its proposals carry it. So neither that policy nor the operator's rights (create, get and delete on ConfigMaps, `update` on the connectors' finalizers for the owner reference) change.
- Retention does not remove it: it deletes surveys, whose ConfigMaps go by their owner reference, and nothing selects a ConfigMap by the `survey` label. A later clean-up by that label must leave out what no survey owns.
- The server mounts it as an optional volume, never by `subPath`, which would not be refreshed: the chart's template gains the mount. Without it, the server starts and works from its files. When it disappears, the server keeps the last one read for ten minutes, longer than the replacement and the kubelet's refresh (two minutes by default), then has no attachment.

**What the server keeps of it.** The server filters the copy once, against the revision it serves, and again when either changes; every tool and `/resolve` read only the result. An attachment is dropped when its service is not in the revision, is not validated or no longer has the selector that made it, when a validated entry names the object in `sources`, or when the namespace is shared.

**Resolution.** `/resolve` keeps its parameters (§5) and applies §7's rule first, unchanged. On `none` only, it looks among the attachments of the alert's cluster and namespace. One parameter is added, `workloadFrom`, since the intake fills `workload` with the `service` label, else with the alert's name, when no label names a workload:

| `workloadFrom` | When | What is looked at |
|---|---|---|
| `label` | the name comes from a `deployment`, `statefulset`, `daemonset`, `job_name` or `pod` label | the attached **workloads** (Deployment, StatefulSet, DaemonSet, CronJob) of that name; when no attached workload has it, the attached **Services** named after `service` |
| `fallback` | it comes from anything else | the attached Services named after `service` alone |
| absent (an older intake) | | as `fallback` when `workload` equals `service`, as `label` otherwise |

A CronJob is reached by the `pod` label, whose suffixes are removed: `job_name` carries the Job's own name (`backup-28391234`), which is not the CronJob's, a miss as today. An older server ignores the parameter. No other kind is looked at. One service is a hit; with several, the one whose `alertedBy` lists the alert is; otherwise `ambiguous`. A hit says its `origin`, `declared` or `derived`. When the intake asks several Map servers, a declared hit on any of them comes before a derived one.

### 10.4 Survey and review

- The survey proposes no new entry for the five kinds. It still matches, updates and proposes to remove the existing ones. It keeps, of each object, the labels that ADR 0044's decision 1 lists and those that the selectors use.
- It makes one proposal per service **and namespace**, never one for several namespaces, and one per object to name in `sources`.
- **Several proposals for one service.** Each carries only what it adds: a namespace's selector, or one object's source. `takecare review` merges it into the service's file, or into the new one, instead of replacing the file. The id covers the action, the key, and the namespace or the object. The agent pass enriches the service once, whatever the number of its proposals. The shape in the survey's status is #428's to propose.
- For a validated service without a selector, it proposes one only when an object that no file names would match it.
- **Alerting rules.** A rule that names a workload (spec 10 §4) goes to its `compute` entry, as today; when no `compute` entry names the workload, to the single service whose `sources` names it or that attaches it; with several, to none.
- A volume claim named `<template>-<statefulset>-<number>` after a listed StatefulSet, with a template and a number that are both there, goes where that StatefulSet goes, whatever the claim's own labels. When the name fits StatefulSets of different services (`a-b-c-0` fits `c` and `b-c`), the claim is unattached. In a shared namespace, such a claim is listed and not proposed.
- A removal is proposed when three surveys in a row that could list the object did not see it, the last at least two calendar days (UTC) after the first. Before that, `takecare review` says since when it is missing, and its entry still resolves. An attached object leaves the record after the same delay.
- `takecare review` shows one screen per service, one per namespace whose workloads have no usable label, and one per namespace without a service; unattached objects are lines on their namespace's screen. On a service's screen, each namespace, and each object to name in `sources`, is accepted on its own; a namespace is shown with the teams already there. The screen asks for the team of a service that has none.
- `--accept all` leaves out, and names, what needs a person's eye, each to be accepted by its id:
  - the proposals of a service found in several namespaces, or that the Map already has in another namespace;
  - the objects to name in `sources`;
  - what would make a namespace shared where a selector names it, judged with all the proposals together: two new services without a team in one namespace are both left out.
- `takecare review` and `takecare validate` give the same warning when a selector names a shared namespace: the namespace, and the entries that make it shared. It is a warning: the exit code does not change. `review` also offers to name the attached objects in `sources` in the same commit.
- **Replacing old entries** is offered by `takecare review` alone, one service at a time: it adds the selector and deletes, in one commit, the entries of all five attached kinds whose objects the selector would attach to the service once those entries are gone, not the workloads' alone. It shows what a replaced entry declares and the selector does not, such as its relations. After a replacement or a change of selector, the objects concerned are not attached until the next survey, which the Map's new revision starts; `review` says so. A declared entry still comes first in `/resolve`, whatever its kind: `identity/checkout-worker`, left behind, would take the alerts of the attached Deployment `checkout-worker`. So `review` names each entry left of another kind that has the name of a workload attached in its namespace. `validate` reads files alone and does not know the attached names: for each namespace that a selector names, it lists the entries of the other kinds that name an object there. Both are warnings.

### 10.5 Format version and relations

`schemaVersion` is an optional whole number, 1 or more, allowed in every version; absent, the file is version 1, the format of §4. Version 2 adds `attach`, a fault in a version 1 file. Every change of the format takes the next number.

A server reads every version up to its own, in one Map, and refuses a revision holding a newer one, as any invalid revision (§4). It reads `schemaVersion` **before** it validates the file against the schema, so that its error names the version and not an unknown field; a value that is no whole number, or under 1, is an error too. A server released before `schemaVersion` reports a schema fault instead. #596 adds the field and this check, and #428 version 2. Tools write the lowest version that holds the entry.

A relation is declared on the entry it starts from, and never on the other. Only `dependsOn` is transitive. The inverses, which are computed and never written, are `dependencyOf` (`dependsOn`), `runs` (`runsAs`), `answersFor` (`belongsTo`), `hosts` (`deployedIn`), `observes` (`observedBy`) and `documents` (`documentedBy`); `alertedBy` has none.

An attached workload derives one fact, that its service `runsAs` it, shown on the service (`attached`, §10.6). The other kinds are attached without a relation. Where an attached object is and whose it is are its service's to say.

A validated service is also derived as `deployedIn` the environment entry of each namespace that its selectors or sources name, from its file alone. It is only when that environment entry exists and is validated, and when no declared path (`runsAs`, then `deployedIn`) through validated entries links the two. `neighbours`, `blast_radius` and `path` follow it, with `origin: derived`, on existing files too. So `blast_radius` on an environment reaches a service that has no workload entry.

### 10.6 Tools

| Tool | Change |
|---|---|
| `entry` | on a service, `attached` (the first 50: `{source, origin, relation?, rule}`, where `relation` is `runsAs` for a workload and absent for the other kinds), `attachedTotal`, `attachedAsOf`; `relations` and `inbound` hold declared facts only |
| `neighbours`, `blast_radius`, `path` | each item or step gains `origin`; a declared relation read from its other end is still `declared` |
| `map_at` | none: declared facts only, since attachments have no history; a replay does not find the service of an alert that an attachment resolved |
| `entries` (new) | input below; output `{revision, total, entries: [{key, type, teams, hasSelector?, matched: [{source, origin}]}], next}`, sorted by key; `hasSelector`, on a service, comes with `attach` (#428) |

An attached object has no key. `entries` is `read`, not content: the connector then has six read tools (§5, and criterion 1 of §9).

**A changed tool set and the equipment list** (ADR 0029, spec 18). A new tool changes the digest of the Map server's tool set, and so may a change to the other tools' answers when it rewords their descriptions. Under `Enforce`, a person adds the new digest to the equipment list before the upgrade (spec 18 §8); otherwise the roles that bind the Map lose it until the digest is accepted. Meanwhile a Doc with `scope.entities` marks those entities as blind spots, `ConnectorNotReady`, and does not take the alerts that resolve to them (`outside_ground`), even in a namespace of its scope. #596 ships an upgrade note.

The input fields of `entries` are all optional. It returns validated entries only, and matches no other: a `proposed` entry is never in the answer. An entry must pass every field given:

- `type`: one of §2's types.
- `namespace`: the entries with a `kubernetes` source or a selector on it, and its environment entry. `cluster` goes with it, absent for the unnamed cluster.
- `team`: a team key, which must be one of the entry's teams (§10.2). The output's `teams` lists them all: the `owner` alone, else those of `belongsTo`.
- `sources`: 1 to 100 references `[<cluster>/]<namespace>/<Kind>/<name>`, of three or four segments: a caller leaves out the objects that have no namespace. An entry matches when one of its sources is one of them (`declared`) or, for a service, when one of them is attached to it (`derived`). `matched` lists them; a reference that nothing answers for is in none. A declared match hides a derived one for the same object, on whatever entry (§10.3).
- `limit`: 100 by default, 200 at most. `cursor`: the `next` of the answer before; absent on the last page. `total` counts the entries of all the pages.

These are errors that name the value, never an empty answer: an unknown type, an empty `sources`, a reference of another form, a `team` that is no team key, `cluster` without `namespace`, a number out of bounds, and a cursor of another revision, on which the caller starts again. From #428, a cursor is also of the attachments' copy it was given on.

**The Coach** (spec 19 §4.3). Its collector is operator code: it calls the Map server directly with the operator's own client, as the Pisteur's does, with no change at the gateway. A finding uses the entries that `entries` matches to its workload. Its key is the service's; with several services, the first by key; without a service, the first `compute` entry's by key, else the first entry's by key. The dependencies read are the `dependsOn` of all of them together. `scope.entities` narrows a review with `declared` matches only. From #428, when a service of the scope has a selector (`hasSelector`), the review declares a blind spot naming it, with a new reason in the API: workloads that only attach are not reviewed. On a customer's own Map server without `entries`, the review says that it could not read the Map.

**The Pisteur** (spec 17 §6.1) maps a finding's object to an entry as today, by `sources`, and the first key by name. When no entry names the object, it takes the `derived` match of `entries`, so that a finding keeps its `entity` and its owner.

### 10.7 Acceptance criteria

1. Every file of the demo Map, unchanged, loads as version 1, and every alert that resolved before resolves to the same entry.
2. An alert on a workload that only a selector reaches resolves to its service, with `origin: derived`; one on a workload of the same label in another namespace does not.
3. In a shared namespace, a workload labelled for either team's service attaches to neither, and the survey proposes to name it. The namespace is shared in each of these cases: two services of two teams; two services, one or both without a team; one service, and a data store of another team; one service without a team, and an environment entry with one; one entry with two teams in `belongsTo` and no `owner`. The same teams in the same namespace name of two clusters do not make either shared.
4. In a namespace of one team, removing a workload's label leaves its alerts on the same service, and the survey says so. Changing the selector in the file does not keep it.
5. An attachment record altered by hand to name another team's service, or a service without that selector, gives a miss on `/resolve`, and shows in no tool.
6. An object missing from two surveys gives no removal; from three over two days, one; three within a day, none; a survey that could not list it does not count. A namespace put on the ignore list, or taken out of the scope, loses its attachments at the next survey, and no removal is proposed for its entries.
7. A server that knows `schemaVersion` and reads version 1 keeps serving the last valid revision when a version 2 file arrives, and its error names the version. A file with `schemaVersion: 1` loads.
8. `entries` with 100 `sources` answers in one call when the entries fit in `limit`; an empty `sources`, an invalid reference, and a cursor used after the Map has changed, are errors; `total` is the same on every page; a `proposed` entry is in none.
9. On the spike's synthetic estate, the first survey gives at most 120 review screens.
10. A ServiceAccount or a volume claim with an attached workload's name, attached to another service, does not change that workload's alerts.
11. Thousands of labelled objects in one namespace leave every attachment of the other namespaces in the record, and the workloads already attached in that one; the survey says what it left out. When they are ServiceAccounts, a Deployment created after them is still attached. One namespace of 1,000 objects beside 99 small ones keeps them all.
12. A workload labelled for a service in another namespace gives a proposal of its own; accepting the service's first namespace does not add the second, and accepting both keeps both in the file. `--accept all` takes neither, even when the Map already has the first, nor two new services without a team in one namespace.
13. `validate` and `review` print the same warning on a Map where a selector names a shared namespace. After a replacement, no entry of the five kinds is left for the objects that the selector would attach to the service once those entries are gone; one left by hand, of another kind and with an attached workload's name, is named by `review`.
14. The Map server starts without the attachments' ConfigMap, and answers the same while it is being replaced. Two Intendants on one Map both see their attachments resolve; when both survey one namespace, the newest listing is used. A failed survey changes nothing. The operator writes the copy with the admission policy in force, and retention leaves it.
15. On the demo, `entries` with `demo-apps/Deployment/billing-api` returns `compute/billing-api` and `service/billing-api`, and the Coach's finding takes the service's key with the dependencies of both.
16. A label added to or removed from a workload never changes the workloads that a Coach with `scope.entities` reviews.
17. After its workload entries are replaced by a selector, `blast_radius` on the environment still returns the service, and a Pisteur finding on the workload keeps the service as its entity.
18. An alert that has only a `service` label resolves to the service that attaches the Service of that name, even when a Deployment of the same name in the namespace is attached to another service.
19. An alerting rule that names an attached workload gives an `alertedBy` proposal on its service.

## Open questions

- The schema's home: `api/map/` in this repository, or a package of its own.
- The webhook secret's handling.
