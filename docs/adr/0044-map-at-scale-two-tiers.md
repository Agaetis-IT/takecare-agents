# ADR 0044 — The Map at scale: people review services, objects attach to them by a selector, and a label never decides which team gets an alert (amends ADR 0015's decisions 1 and 2)

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-30 |
| Amends | ADR 0015 (decision 1: a sixth read tool; decision 2: a derived index, rebuilt from the files and the cluster, may live in the cluster) |
| Relates to | ADR 0014, 0016, 0021; specs 08, 10, 13, 19; spike 003; issues #427, #428, #596, #496 |

## Context

The Map is a set of files in the customer's Git, one per entity, reviewed by pull request (ADR 0015). The Intendant's survey proposes them. Spike 003 counted the first survey at **459 to 775 proposals per 100 applications**, one per namespace, workload, Service, Ingress, ServiceAccount and volume claim. Nobody reviews that well.

Four facts shape the answer:

- **Alerts are routed by workload entries.** The Map server's `/resolve` finds the validated entry whose `kubernetes` source names the alert's workload (spec 08 §7). A Map without workload files would lose that.
- **The Map server never sees the cluster.** It reads Git. The survey is what lists objects, through the `kubernetes` add-on.
- **The survey sees names and labels only.** The pinned add-on (kubernetes-mcp-server v0.0.67) answers a list with the table's columns and the labels: no annotations, no `ownerReferences`.
- **Labels alone attach only part of the objects.** With every filter on, 100 of 262 objects stay unattached on the synthetic estate, 124 of 193 on k8s.io, and all 219 on Wikimedia (spike 003 §5).

Terms used below:

- **Entry**: a file of the Map, with a key such as `service/checkout`.
- **Selector**: a line of a service's file that names a namespace and, usually, labels.
- **Attached object**: an object linked to a service by a selector, with no file of its own.
- **Declared / derived**: written in a reviewed file / computed from one by a rule.

## Decision

### 1. Two tiers

**A person reviews** services, teams, environments, data stores, external dependencies, runbooks, and the relations and alerts they carry. **Five kinds of objects attach by a selector**: workloads (Deployment, StatefulSet, DaemonSet, CronJob), Services, Ingresses and HTTPRoutes, ServiceAccounts, volume claims. The survey no longer proposes a file for each of them. A person may still write one for an object that matters, as the demo does for its database proxy.

A service entry gains one optional field, `attach`:

```yaml
schemaVersion: 2
key: service/checkout
provenance: declared
status: validated
created: 2026-12-30
owner: team/shop
attach:
  - kubernetes: shop            # [<cluster>/]<namespace>, required
    labels: { app.kubernetes.io/instance: checkout }
relations:
  dependsOn: [datastore/orders-db]
```

- **A selector always names one namespace.** An object elsewhere never matches, whatever its labels. One namespace per line; several lines are allowed.
- **Labels are exact pairs, zero to four, all required.** No pattern, no expression. No label means the whole namespace, for charts that do not use the recommended labels. Any label key is allowed, since many in-house charts use their own.

**When several match**, the order is:

1. a file whose `sources` names the object always wins over a selector;
2. then the selector with the most label pairs, so the whole namespace comes last;
3. a tie between two services attaches the object to neither. It is listed for a person, never guessed.

**When none matches**, the object is "unattached". It is listed under its namespace in the review, and its alerts are handled as today for an unknown workload, by namespace and workload name.

**What the survey proposes as a selector** is the first label, in the order below, that all the service's workloads in that namespace carry and no other service's workload there carries: `app.kubernetes.io/instance`, Flux's `HelmRelease` label, Flux's `Kustomization` label, `app.kubernetes.io/part-of`, `app.kubernetes.io/name`. Without one, it proposes the whole namespace when a single service lives there, else the workloads by name in `sources`. The instance label comes first because it attached the most objects in the spike.

### 2. How an alert finds its service

The survey computes the attachments: it is the only part that sees both the files and the labels. It records them in its own ConfigMap and gives the Map server a copy as a mounted file. The Map server still has no access to any cluster.

`/resolve` runs **today's rule first, unchanged**. Only when that finds no entry does it look for the alert's workload, then its `service` label, among the attached objects of the alert's cluster and namespace. One service is a hit. With several, the one whose `alertedBy` lists the alert is the hit, as today; otherwise it is a miss.

With the file above, and `payments` holding another team's services:

| Alert | What happens | Entry |
|---|---|---|
| `deployment=checkout-worker`, `namespace=shop`; the workload has the label | no file names it; the attachment does | `service/checkout` |
| `pod=checkout-worker-7d9f8b6c5-x2x4z`, same namespace | the pod's suffix is removed as today, then as above | `service/checkout` |
| only `service=checkout`, `namespace=shop` | the Service `checkout` is attached | `service/checkout` |
| the demo's `HighErrorRate` on `billing-api` | files name it: today's rule, today's answer | `service/billing-api` |
| a Deployment created an hour ago, before the next survey | a miss, not an error: a Doc covering the namespace takes it, keyed by namespace and workload | none |
| `deployment=x`, `namespace=payments`, `x` labelled `instance=checkout` | the selector names `shop`, not `payments` | none |
| two selectors tie on a new object | attached to neither | none |

A Doc scoped by `scope.entities` alone does not take an alert that resolves to no entry; it is counted `out_of_scope`, as today.

### 3. What a wrong or hostile label can do

Whoever may write a workload sets its labels. Two rules bound that.

**A label never gives access.** What a role may read or change comes from its connectors' namespaces, their Kubernetes rights, the gateway's allow-lists and its scope. An attachment feeds none of them. Where an entry's place matters (coverage, `ScopeOverlap`, the namespaces of a review), it is the namespace **written in the reviewed selector**, never the place an object was found. A tool that acts takes its target from a declared source, never from an attachment.

**A label never changes the team by itself.** A namespace is **shared** when the validated services that name it, by `attach` or `sources`, and its environment entry when it states an owner, do not all have the same `owner`. A service without an owner differs from one with an owner.

| Namespace | New object that matches | Object whose match changes | Object that matches nothing any more |
|---|---|---|---|
| One team's | attaches, and the survey shows it | follows its label to the team's other service, and the survey shows it | keeps its last service, and the survey asks |
| Shared | waits: the survey proposes to name it in a service's `sources` | the same | the same |

So in a shared namespace every object is named in a reviewed file, as today. The Map server checks this again when it answers: it ignores an attachment whose service no longer has a selector on that namespace, or whose namespace is shared in the Map it serves. A wrong or stale record therefore gives a miss, never another team.

This has a cost: merging a file that makes a namespace shared stops its attachments at once, and those alerts go back to namespace and workload name. `takecare review` warns before writing such a file, and offers to name the attached objects in `sources` in the same commit.

| Attempt | Result |
|---|---|
| Label a workload with another team's service, from another namespace | no match |
| The same, in a shared namespace | waits for a person; alerts unchanged |
| Delete a workload and create it again under a new name and label, in a shared namespace | the new name waits too |
| Remove the label so that alerts no longer reach the service | the last service is kept, and the survey asks |
| Add a second label to cause a tie | the same |
| Label thousands of objects | at most 500 objects per service; the rest is counted as not attached |

**What remains.** In one team's namespace, a label can move an object between that team's own services. Its alerts are then grouped with that service's incident, so an alert can hide among others of the same team. And a team whose workloads sit in another team's namespace, with nothing in the Map to say so, is not protected: the Map does not know it. Both show in the survey's list of new and moved attachments.

### 4. Noise, and removal after three surveys

Most of the noise goes with decision 1. For what is left:

| Filter of the spike | Decision |
|---|---|
| Volume claims made by a StatefulSet | they follow their StatefulSet's service, recognised by their name (`<template>-<statefulset>-<number>`) |
| Headless Services | no filter: they attach like others |
| ServiceAccounts without a cloud role | no filter: the annotation changes, and the spike saw it create 39 false removals in a week |
| Objects made by a controller (`ownerReferences`) | not now: the add-on's list does not show it, and reading each object would expose its content |
| Namespaces ending in `-system` | no filter: real parts live there, and it saved 5 proposals of 558 |
| Preview namespaces | a list of namespaces to ignore on the Intendant, empty by default; an API change, for #428 |

**A removal is proposed after three surveys in a row without the object, over at least two days.** The delay in days matters because surveys also run when the Map or a connector changes, several times an hour at worst. A survey that could not list the object's kind or namespace does not count, and seeing it once resets the count. This applies to a deleted namespace too. If the count is lost, it starts again: a removal comes later, never sooner.

Until then the review and the digest say "missing since 2026-12-28, 2 surveys of 3", and the entry keeps routing. After it, a person sees a removal proposal with that date as evidence. An attached object has no file, so it leaves the list after the same delay, and the survey names it once.

### 5. One review per service

`takecare review` shows one screen per service: the service, its selector, what attaches to it, its dependencies, runbooks and alerts, and its namespace's environment entry when no earlier screen showed it. Workloads without any usable label are one screen per namespace, where a person can accept them as one service or several. A namespace without a service is one screen. Unattached objects are lines on their namespace's screen. Each proposal can still be accepted or skipped alone.

From spike 003 (§3), with no filter, since decision 4 keeps none of those that change these counts:

| Estate | Applications | Proposals today | Per 100 | Reviews after, at most | Per 100 |
|---|---|---|---|---|---|
| Synthetic | 100 | 558 | **558** | 87 services + 25 namespaces = 112 | **112** |
| Wikimedia | 61 | 280 | **459** | 61 namespaces, no usable label | **100** |
| k8s.io | 44 | 341 | **775** | 7 services + 46 namespaces = 53 | **120** |

So about **100 to 120 reviews instead of 460 to 775**, about five to six times fewer. Three limits:

- These are computed, not measured. The spike counted objects that carry a label, not objects whose label matches a service.
- "Today" is a low figure: since #426, a workload without labels also gets a service proposal, which adds at most 122 on Wikimedia and 52 on k8s.io.
- Teams and dependencies are not in the spike; they add lines to a service's screen, plus one review per team.

Weekly, the spike saw 1.4 and 3 proposals on average, with one week of 45, of which 39 were ServiceAccounts, which now attach or are listed and are no longer reviewed one by one.

### 6. GitOps tools: their labels only

- **Flux** puts the name and namespace of the `Kustomization` or `HelmRelease` on every object it applies, as labels. The survey already receives them: a selector can use them with **no new right**.
- **Argo CD** (v3.6) tracks objects by an **annotation** by default, which the add-on's list does not show. With its documented `label` or `annotation+label` mode, the application's name is in `app.kubernetes.io/instance` and works at once. Otherwise the chart's own labels or the whole namespace do.

Listing the tools' own objects would need `get`, `list` and `watch` on `applications.argoproj.io`, `kustomizations.kustomize.toolkit.fluxcd.io` and `helmreleases.helm.toolkit.fluxcd.io` in the namespaces that hold them, through the add-on's `extraResources`, off by default. **This is a later go of the product owner, not asked here.** The list gives columns only: for Argo CD, name, sync state, health, revision and project. It would help suggest a team. It does not say which objects an application holds; that is in the object's status, next to its Helm values, so it stays unread.

**Sync history is not Map data.** The Map says what exists, not what happened. The history belongs to a `changes` connector, by its own decision.

### 7. A version in each file

A file may carry `schemaVersion`, a whole number. **Without it, a file is version 1, today's format.** Version 2 adds `attach` and `schemaVersion`.

- The schema refuses unknown fields and stays strict, so **every change of the format takes the next number**.
- A Map may mix versions. A server reads every version up to its own.
- A file newer than the server makes that revision invalid, with a message naming the version the server reads; the last valid revision keeps serving, as today. So **upgrade the server first, then the files**.
- No file is rewritten for its version. `takecare review` writes the lowest version that can hold the entry.
- A new version may add. Removing a field or changing its meaning needs an ADR, and a version stays readable for the whole major version of TakeCare.

### 8. What the seven relations mean

| Relation | Transitive | Inverse (read only) |
|---|---|---|
| `dependsOn` | **yes**: if A needs B and B needs C, A needs C | `dependencyOf` |
| `runsAs` | no | `runs` |
| `belongsTo` | no | `answersFor` |
| `deployedIn` | no | `hosts` |
| `observedBy` | no | `observes` |
| `documentedBy` | no | `documents` |
| `alertedBy` | no | none: its target is an alert's name, not an entry |

- **Declared on one side only**, the one it starts from (spec 08 §2). The other side is computed. This closes spec 08's open question: writing both sides would allow them to disagree. The schema has no field for an inverse, so no file changes.
- Backstage has the same pairs (`dependsOn`/`dependencyOf`, `ownedBy`/`ownerOf`), and generates both from one field.
- `blast_radius` follows `dependsOn`, `runsAs` and `deployedIn` backwards. It chains three relations; that does not make the last two transitive.
- A loop of `dependsOn` is allowed: real systems have them, and the tools stop on an entry already seen.
- **`owner` decides the team**, for routing and for decision 3. `belongsTo` stays readable. If both name different teams, `owner` wins and the survey says so. Without `owner`, a single `belongsTo` counts as the owner.

A selector is the first inference rule. For an attached **workload** it derives three facts: the service `runsAs` it, it is `deployedIn` its namespace's environment, it `belongsTo` the service's team. The other kinds are listed as attached, without a relation, since none of the seven fits.

### 9. Declared or derived, said in every answer

- Each item of `neighbours`, `blast_radius` and `path` carries `origin`: `declared` or `derived`. In `entry`, `relations` and `inbound` keep their shape and hold declared facts only; derived ones go in fields of their own. A declared relation read from its other end is still `declared`; `direction` says the end. Until #496, every relation between two entries is `declared`.
- `entry` on a service gains `attached`: the first 50 objects, each with its `source`, `origin: derived`, its relation if any, and `rule: selector`; plus `attachedTotal` and `attachedAsOf`, the survey's time.
- `/resolve` gains `origin`.
- **An attached object has no key.** Keys are for reviewed entries, so a computed one can never clash with a file.
- `map_at` returns declared facts only: attachments are not in Git and have no history. It says so in its description.

A later inference engine (#496) adds other `rule` values. Files and tools stay the same.

### 10. Reading a large Map without loading it

The Map server gains **one read tool, `entries`**: find entries by filter.

- **Input**, all optional: `type`, `namespace` and `cluster`, `owner`, `sources` (at most 100 `kubernetes` references), `limit` (100 by default, 200 at most), `cursor`.
- **Output**: `{revision, total, entries: [{key, type, status, owner, matched}], next}`. With `sources`, `matched` lists the references the entry answers for, each `{source, origin}`; a reference nothing answers for is in none.
- A `cursor` is tied to a revision. When the Map has changed, the answer is an error that says to start again, never a mix of two revisions.

A role asks for what its scope needs, then reads `entry` or `neighbours` on the keys it got. For the Coach (#596): one call per 100 workloads, then one `neighbours` per service found, instead of one call per entry of the Map. On a customer's own Map server without this tool, the role does not load everything instead: it says it could not read the Map.

The existing tools keep their answers whole: `neighbours` and `blast_radius` return a bare list, which has no place to say it was cut.

`entries` needs neither `attach` nor version 2, so it can ship with #596, before the rest.

## What changes for existing files and tools

**No existing file has to change, and every alert that resolves today resolves to the same entry.** In detail:

| | Change |
|---|---|
| Version 1 files, workload entries included | none; still valid, still used first |
| The five tools and `/resolve` | fields added, none removed or renamed |
| A role that binds the Map | one more read tool in its allow-list, so its agent restarts once |
| The survey | stops proposing new files for the five kinds; still matches and updates the existing ones; proposes a removal later than today |
| An alert that resolves to nothing today | may resolve to a service, only once a person has validated a selector |
| **An older Map server on a version 2 file** | **refuses that revision and serves the last valid one** |

**Replacing old workload entries is a choice.** `takecare review` offers, service by service, to add the selector and delete the entries it replaces, in one commit. Doing half of it has an effect: a workload entry left beside a selector still wins, and its alerts go to `compute/checkout`, not `service/checkout`. The command warns that a role's `scope.entities` may name a deleted key; that role would show the blind spot `NotInMap`.

## Choices left to the product owner

The text above takes the recommended answer to each:

1. a new object joins a service by itself in one team's namespace, and waits for a person in a shared one (decision 3);
2. the survey stops proposing a file per object, with no setting to go back (decision 1);
3. a removal waits for three surveys over two days (decision 4);
4. GitOps labels only, no new right (decision 6);
5. old workload entries stay, and their replacement is offered (above);
6. `entries` ships with the Coach, in 0.11.0 (decision 10).

## Consequences

- **Spec 08** is amended in the same pull request (§10); its §1 to §9 describe what is built until #428.
- **#428** builds decisions 1 to 9: `attach`, the schema, the survey's attachments and counts, `/resolve`, the tools' new fields, the grouped review. It amends spec 10 (§4, §7, §9: the labels kept are those the selectors name, no longer two), spec 13 (§3.4) and the coverage rule, which must read an entry's selectors as places. It fixes the ConfigMap's exact shape; the operator's present rights (create, get, delete on a survey's ConfigMaps) are expected to be enough.
- **#596** builds `entries` for declared entries, and amends spec 19 §4.3: a workload resolves to the entry that `entries` gives, a service included, not only to a `compute` entry. #428 adds the attached objects with no change for the Coach.
- **Needing the product owner's go when built**: the list of ignored namespaces (API), the new tool in the operator's MCP client, any change to the ConfigMap admission policy if one proves necessary, and the mount on the Map server's chart template.
- Without an Intendant, or while it is suspended, no attachment is computed or refreshed. The Map works as today with its files.
- Between two surveys a new workload is not attached: up to a day with the default schedule.

## Rejected alternatives

- **Workload entries for all, validated in bulk.** Same routing, no new concept. But a file nobody read is marked "validated", and 500 files go stale together.
- **The Map server reads the cluster.** Always fresh. It would give a server that holds the customer's Git credential an access to every cluster, and a second path beside the connectors.
- **The operator reads the workload's labels when the alert arrives.** Always fresh too. The label would then decide the team at that very moment, unseen, and an alert would depend on the cluster answering during an incident.
- **Selectors without a namespace.** Shorter files. Any namespace could then claim any service.
- **A fixed order between label keys** (`part-of` before `instance`). It settles more ties, by a rule a reviewer would have to know. Counting the pairs can be read in the file.
- **Attachments written to Git by the operator.** History for free. But the operator would write the Map, which ADR 0015 forbids, and each new object would be a pull request.
- **One version for the whole Map.** One line to read. A Map would have to migrate in one commit, and `takecare review` could not add one new file to an old Map.
- **Relations declared on both sides.** Easier to read in a file. Two files to change for one fact, and a rule for when they disagree.

## Sources

- Kubernetes, [Recommended Labels](https://kubernetes.io/docs/concepts/overview/working-with-objects/common-labels/): `part-of` is "the name of a higher level application this one is part of", `instance` "a unique name identifying the instance"; the labels "aren't required for any core tooling".
- Kubernetes, [Labels and Selectors](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/): labels "do not provide uniqueness".
- Helm, [Labels and Annotations](https://helm.sh/docs/chart_best_practices/labels/): `instance` should be the release's name, and is recommended; `part-of` is optional.
- Argo CD v3.6.7, [Resource Tracking](https://github.com/argoproj/argo-cd/blob/v3.6.7/docs/user-guide/resource_tracking.md): the `annotation` method is the default; the `label` and `annotation+label` methods write `app.kubernetes.io/instance`. The listed columns are those of its `Application` CRD at that tag.
- Flux v2.10, [migration guide](https://fluxcd.io/flux/migration/flux-v1-migration/): objects are listed by the labels `kustomize.toolkit.fluxcd.io/name` and `/namespace`; helm-controller v1.7.3, [changelog](https://github.com/fluxcd/helm-controller/blob/v1.7.3/CHANGELOG.md): `helm.toolkit.fluxcd.io/name` and `/namespace` are set on what a `HelmRelease` creates.
- Backstage v1.58.0, [Well-known Relations](https://github.com/backstage/backstage/blob/v1.58.0/docs/features/software-catalog/well-known-relations.md) and [Descriptor Format](https://github.com/backstage/backstage/blob/v1.58.0/docs/features/software-catalog/descriptor-format.md): relations come in opposite pairs, generated from one field; `apiVersion` is per entity, "used for being able to evolve the format".
- kubernetes-mcp-server v0.0.67, [`pkg/output/output.go`](https://github.com/containers/kubernetes-mcp-server/blob/v0.0.67/pkg/output/output.go): a list's structured answer holds the table's columns and the namespace.
