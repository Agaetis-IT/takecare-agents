# 08 — The Map

| | |
|---|---|
| Status | Proposed |
| Date | 2026-11-05 |
| Related decisions | ADR 0008, 0014, 0015, 0044 (Proposed, §10); specs 02, 05, 06 (§5 invariant 4, §11), 07 (§01 Intendant), 10, 13 |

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

Proposed with ADR 0044, which gives the reasons. **Not built yet**: §1 to §9 describe what runs until issue #428, except `entries` (§10.6), which comes with issue #596. Where this section differs from §1 to §9, it replaces them once built.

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

- `kubernetes`, required: `[<cluster>/]<namespace>`, the namespace forms of §3's `kubernetes` source.
- `labels`, optional: one to four exact pairs, all required. Absent: every object of the five kinds in the namespace.
- Any other type of entry with `attach` is a fault. Only validated services attach objects.

An object goes to, in order: the entry whose `sources` names it; the service whose matching selector has the most label pairs; nothing, when two services tie or none matches. An object that goes to nothing is **unattached**, and listed in the survey.

### 10.2 Teams and attachments

The team of an entry is its `owner`, else its single `belongsTo`. A namespace is **shared** when the validated services that name it in `attach` or `sources`, and its environment entry when it has a team, do not all have the same team; no team differs from any team.

- **In a namespace that is not shared**, a new object attaches; an object whose match changes follows it; an object that matches nothing any more, or ties, keeps its last service while it exists, and the survey proposes to name it in `sources`. The survey lists each of the three.
- **In a shared namespace**, nothing attaches. The survey proposes to name each matching object in a service's `sources`.
- At most 500 objects attach to one service. The survey counts the others.

An attachment gives no right: it is no input to a connector's namespaces, a Kubernetes right, a gateway rule or an allow-list, and never the target of a tool that acts. Coverage (§7) and `ScopeOverlap` read the namespaces written in the selectors, as they read those of the sources.

### 10.3 Resolution

The survey records the attachments, and the Map server reads a copy as a mounted file; it still reaches no cluster. `/resolve` applies §7's rule first. On `none` only, it looks for the attached objects named after the alert's workload, else after its `service`, in the alert's cluster and namespace: one service is a hit; with several, the one whose `alertedBy` lists the alert is; otherwise `ambiguous`. The server ignores an attachment whose service, in the revision served, is not validated or has no selector on the namespace, or whose namespace is shared. A hit says its `origin`, `declared` or `derived`.

### 10.4 Survey and review

- The survey proposes no new entry for the five kinds. It still matches, updates and proposes to remove the existing ones.
- A volume claim named `<template>-<statefulset>-<number>` after a listed StatefulSet goes with it.
- A removal is proposed when three surveys in a row that could list the object did not see it, over at least two days. Before that, the review says since when it is missing, and its entry still resolves. An attached object leaves after the same delay.
- `takecare review` shows one screen per service, one per namespace whose workloads have no usable label, and one per namespace without a service.

### 10.5 Format version and relations

`schemaVersion` is optional: absent, the file is version 1, the format of §4. Version 2 adds `schemaVersion` and `attach`. Every change of the format takes the next number. A server reads every version up to its own, in one Map, and refuses a revision holding a newer one, as any invalid revision (§4). Tools write the lowest version that holds the entry.

A relation is declared on the entry it starts from, and never on the other. Only `dependsOn` is transitive. The inverses, which are computed and never written, are `dependencyOf` (`dependsOn`), `runs` (`runsAs`), `answersFor` (`belongsTo`), `hosts` (`deployedIn`), `observes` (`observedBy`) and `documents` (`documentedBy`); `alertedBy` has none.

An attached workload derives three facts: its service `runsAs` it, it is `deployedIn` its namespace's environment, it `belongsTo` its service's team. The other kinds are attached without a relation.

### 10.6 Tools

| Tool | Change |
|---|---|
| `entry` | on a service, `attached` (the first 50: `{source, origin, relation?, rule}`), `attachedTotal`, `attachedAsOf`; `relations` and `inbound` hold declared facts only |
| `neighbours`, `blast_radius`, `path` | each item or step gains `origin` |
| `map_at` | none: declared facts only, since attachments have no history |
| `entries` (new) | input, all optional: `type`, `namespace`, `cluster`, `owner`, `sources` (100 at most), `limit` (100 by default, 200 at most), `cursor`; output `{revision, total, entries: [{key, type, status, owner, matched: [{source, origin}]}], next}`; a cursor of another revision is an error |

`entries` is `read`, not content. An attached object has no key.

### 10.7 Acceptance criteria

1. Every file of the demo Map, unchanged, loads as version 1, and every alert that resolved before resolves to the same entry.
2. An alert on a workload that only a selector reaches resolves to its service, with `origin: derived`; one on a workload of the same label in another namespace does not.
3. In a shared namespace, a workload labelled for either team's service attaches to neither, and the survey proposes to name it.
4. In a namespace of one team, removing a workload's label leaves its alerts on the same service, and the survey says so.
5. An attachment record altered by hand to name another team's service, or a service without a selector on the namespace, gives a miss.
6. An object missing from two surveys gives no removal; from three over two days, one; a survey that could not list it does not count.
7. A server that reads version 1 keeps serving the last valid revision when a version 2 file arrives, and its error names the version.
8. `entries` with 100 `sources` answers in one call; a cursor used after the Map has changed is an error.
9. On the spike's synthetic estate, the first survey gives at most 120 review screens.

## Open questions

- The schema's home: `api/map/` in this repository, or a package of its own.
- The webhook secret's handling.
