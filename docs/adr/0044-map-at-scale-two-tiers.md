# ADR 0044 — The Map at scale: people review services, objects attach to them by a selector, and a label never decides which team gets an alert (amends ADR 0015's decisions 1 and 2)

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-30 |
| Amends | ADR 0015 (decision 1: a sixth read tool; decision 2: the survey's record holds two things the files do not, see decision 3 below) |
| Relates to | ADR 0014, 0016, 0021; specs 08, 10, 13, 17, 19; spike 003; issues #427, #428, #596, #496 |

## Context

The Map is a set of files in the customer's Git, one per entity, reviewed by pull request (ADR 0015). The Intendant's survey proposes them, one per namespace, workload, Service, Ingress, ServiceAccount and volume claim: **459 to 775 per 100 applications** at first (spike 003). Nobody reviews that well.

Four facts:

- **Alerts are routed by the entries that name a workload** in a `kubernetes` source (spec 08 §7): mostly workload entries, some service entries.
- **The Map server never sees the cluster.** It reads Git. The survey lists the objects.
- **The survey sees names and labels only.** The pinned add-on (kubernetes-mcp-server v0.0.67) lists no annotations and no `ownerReferences`.
- **Labels alone attach only part of the objects.** At best, 100 of 262 stay unattached on the synthetic estate, 124 of 193 on k8s.io, all 219 on Wikimedia (spike 003 §5).

Terms:

- **Entry**: a file of the Map, with a key such as `service/checkout`.
- **Selector**: a line of a service's file that names a namespace and, usually, labels.
- **Attached object**: one linked to a service by a selector, with no file.
- **Declared / derived**: written in a reviewed file / computed from one by a rule.
- **Team of an entry**: its `owner`, else its single `belongsTo`.

## Decision

### 1. Two tiers

**A person reviews** services, teams, environments, data stores, external dependencies, runbooks and observability sources, with their relations and alerts. **Five kinds of objects attach by a selector**: workloads (Deployment, StatefulSet, DaemonSet, CronJob), Services, Ingresses and HTTPRoutes, ServiceAccounts, volume claims. The survey no longer proposes a file for each of them, and no setting brings that back. A person may still write one. Azure entries (spec 10 §4.1) do not change.

A service entry gains one optional field, `attach`:

```yaml
schemaVersion: 2
key: service/checkout
# provenance, status and dates as today
owner: team/shop
attach:
  - kubernetes: shop            # [<cluster>/]<namespace>, required
    labels: { app.kubernetes.io/instance: checkout }
```

- **A selector always names one namespace.** An object elsewhere never matches, whatever its labels. Several lines are allowed. A named cluster needs its `environment/<cluster>` entry, as in a source.
- **Labels are exact pairs, zero to four, all required**, with any key. No label means the whole namespace, for charts without the recommended labels.

**When several match**: a file whose `sources` names the object wins over any selector; then the selector with the most pairs wins; a tie between two services attaches the object to neither. **When none matches**, the object is "unattached": listed under its namespace, its alerts handled by namespace and workload name, as today.

**The survey proposes as a selector** the first label, in this order, that all the service's workloads in the namespace carry and no other service's workload there carries: `app.kubernetes.io/instance`, Flux's `HelmRelease` label, Flux's `Kustomization` label, `app.kubernetes.io/part-of`, `app.kubernetes.io/name`. Without one, it proposes the whole namespace when a single service lives there, else the workloads by name in `sources`. A validated service without a selector gets a proposal only when an object that no file names would match.

### 2. How an alert finds its service

The survey computes the attachments: only it sees both the files and the labels. The Map server reads a mounted copy.

`/resolve` runs **today's rule first, unchanged**. Only when that finds no entry does it look among the objects attached in the alert's cluster and namespace: the alert's workload **among the four workload kinds only**, then its `service` label **among Services only**. One service is a hit. With several, the one whose `alertedBy` lists the alert is the hit, as today; otherwise it is a miss. When several Map servers are asked, a declared hit on any of them comes before a derived one.

With the file above, and `payments` holding another team's services:

| Alert | What happens | Entry |
|---|---|---|
| `deployment=checkout-worker`, `namespace=shop`; the workload has the label | no file names it; the attachment does | `service/checkout` |
| `pod=checkout-worker-7d9f8b6c5-x2x4z`, same namespace | the pod's suffix is removed as today, then as above | `service/checkout` |
| the same, and a ServiceAccount or volume claim named `checkout-worker` is attached to another service | only workloads are looked at | `service/checkout` |
| only `service=checkout`, `namespace=shop` | the Service `checkout` is attached | `service/checkout` |
| a Deployment newer than the last survey | a miss, not an error: a Doc covering the namespace takes it | none |
| `deployment=x`, `namespace=payments`, `x` labelled `instance=checkout` | the selector names `shop`, not `payments` | none |

A Doc scoped by `scope.entities` alone does not take an alert without an entry (`out_of_scope`), as today.

### 3. What a wrong or hostile label can do

Whoever may write a workload sets its labels.

**A label never gives access.** What a role may read or change comes from its connectors' namespaces, their Kubernetes rights, the gateway's allow-lists and its scope; an attachment feeds none of them. Where an entry's place matters (coverage, `ScopeOverlap`), it is the namespace **written in the reviewed selector**. A tool that acts takes its target from a declared source.

**A label never changes the team by itself.** Attachments work only in a namespace that is one team's. A namespace is **shared** when the validated entries that name it in `sources` or `attach`, of any type, and its environment entry, show one of these:

- two different teams;
- two services or more, one of them without a team;
- a service without a team beside an entry that has one.

An entry of another type without a team does not count.

| Namespace | New object that matches | Object whose labels now match another service | Object whose labels match nothing any more, or tie |
|---|---|---|---|
| One team's | attaches, and the survey shows it | follows its label, and the survey shows it | keeps its last service, and the survey asks |
| Shared | waits: the survey proposes to name it in a service's `sources` | the same | the same |

An object keeps its last service only while the selector that attached it is still in the file, unchanged: when a person narrows a selector, the object leaves at once.

**The Map server checks again when it answers.** It ignores an attachment whose service no longer has that selector, or whose namespace is shared in the Map it serves. A wrong or stale record gives a miss, never another team.

**A person in haste.** Today one proposal can join workloads of several namespaces under one label value. From now on:

- the survey makes one proposal per service **and namespace**. A service found in several is one screen, where each namespace is accepted on its own, with the teams already there;
- in a shared namespace, objects are named in `sources` one by one, each its own choice;
- `--accept all` leaves both of these for later and says so;
- `takecare validate` and `takecare review` both warn when a selector names a shared namespace, with the entries that make it so: merging such a file stops the attachments there at once. `review` offers to name the attached objects in `sources` in the same commit;
- `review` asks for the team of a service that has none.

**The record.** Each survey writes its attachments in a ConfigMap of its own, like its proposals. **It holds two things the files do not**: the last service of an object that lost its label, and the counts of surveys that missed an object. ADR 0015's decision 2 says "No Map data lives only in the cluster"; this ADR adds "**except these two, whose loss only makes things later or gives a miss**": a removal is proposed later, an alert goes by namespace and workload name.

The Map server mounts **one copy**, of a fixed name, owned by the chart's Map connector. The mount is optional: without the copy, the server starts and works from its files alone. The copy is rebuilt from the newest completed survey of each Intendant bound to that Map, so two Intendants each bring their part, and a failed survey changes nothing. What a survey could not list is carried over. The operator's present rights are enough. Spec 08 §10.3 has the details.

**A flood harms its own namespace only.** Each namespace with a selector has an equal share of the record's 900 KiB: with 100 namespaces, about 150 objects each (at some 60 bytes an object), where the spike's estates average 4 to 18. In its share, attachments already there come first, then workloads, then the other kinds. The survey says what it left out. The proposals' ConfigMap is shared out the same way.

**What remains**, visible in the survey's list of new and moved attachments:

- In one team's namespace, a label can move an object between that team's services. Its alerts are then grouped with the other service's incident, and can go to another Doc when the two services are in two Docs' scopes.
- There too, a second workload of the same name and another kind, labelled for another service, makes the alert a miss, unless `alertedBy` settles it.
- A team whose workloads sit in another team's namespace, with nothing in the Map to say so, is not protected.

### 4. Noise, and removal after three surveys

- **Volume claims made by a StatefulSet** follow its service, recognised by their name (`<template>-<statefulset>-<number>`). When StatefulSets of different services fit the name, the claim is unattached.
- **Preview namespaces**: a list of namespaces to ignore on the Intendant, empty by default; an API change, for #428.
- **No other filter of the spike.** A ServiceAccount's cloud role is an annotation that changes: filtering on it created 39 false removals in a week. Real parts live in `-system` namespaces. Headless Services attach like others. Reading `ownerReferences` would expose each object's content.

**A removal is proposed after three surveys in a row without the object, over at least two days**: the third comes at least two calendar days (UTC) after the first. Surveys also run when the Map or a connector changes, several times an hour at worst. A survey that could not list the object does not count, and seeing it once resets the count. This applies to a deleted namespace too.

Until then the review and the digest say "missing since 2026-12-28, 2 surveys of 3", and the entry keeps routing. An attached object leaves the record after the same delay.

### 5. One review per service

`takecare review` shows one screen per service: its selectors, what attaches to it, its relations and alerts, and its namespace's environment entry when no earlier screen showed it. Workloads without any usable label are one screen per namespace, to accept as one service or several. A namespace without a service is one screen.

From spike 003 (§3), with no filter:

| Estate | Applications | Proposals in the spike | Per 100 | Reviews after, at most | Per 100 |
|---|---|---|---|---|---|
| Synthetic | 100 | 558 | **558** | 87 services + 25 namespaces = 112 | **112** |
| Wikimedia | 61 | 280 | **459** | 61 namespaces, no usable label | **100** |
| k8s.io | 44 | 341 | **775** | 7 services + 46 namespaces = 53 | **120** |

So about **100 to 120 reviews instead of 460 to 775**. These are computed, not measured: the spike counted objects that carry a label, not objects whose label matches a service. Not counted: one review per team, and in a shared namespace the objects to name, as lines on a service's screen.

### 6. GitOps tools: their labels only

- **Flux** labels every object it applies with the name and namespace of its `Kustomization` or `HelmRelease`. The survey already receives them: **no new right**.
- **Argo CD** (v3.6) tracks objects by an **annotation** by default, which the add-on's list does not show. With its `label` or `annotation+label` mode, the application's name is in `app.kubernetes.io/instance` and works at once. Otherwise the chart's own labels or the whole namespace do.

Listing the tools' own objects would need new read rights, a later go of the product owner; it would not say which objects an application holds. **Sync history is not Map data**: it says what happened, not what exists, and belongs to a `changes` connector.

### 7. A version in each file

A file may carry `schemaVersion`, a whole number. **Without it, a file is version 1, today's format.** Version 2 adds `attach`.

- The schema refuses unknown fields and stays strict, so **every change of the format takes the next number**.
- A Map may mix versions. A server reads every version up to its own, and `takecare review` writes the lowest version that can hold the entry.
- A file newer than the server makes that revision invalid; the last valid one keeps serving, as today. So **upgrade the server first, then the files**. The error names the version from the first server that knows `schemaVersion`, which ships with #596; an older one reports a schema fault.
- A new version may add. Removing a field or changing its meaning needs an ADR, and a version stays readable for the whole major version of TakeCare.

### 8. What the seven relations mean

**Only `dependsOn` is transitive**: if A needs B and B needs C, A needs C. The six others are not. The inverses are `dependencyOf` (`dependsOn`), `runs` (`runsAs`), `answersFor` (`belongsTo`), `hosts` (`deployedIn`), `observes` (`observedBy`) and `documents` (`documentedBy`). `alertedBy` has none: its target is an alert's name.

- **Declared on one side only**, the one it starts from (spec 08 §2); the other is computed. This closes spec 08's open question: written twice, they could disagree.
- A loop of `dependsOn` is allowed.
- **`owner` decides the team** for decision 3 and for a finding's owner; alerts go by scope, never by `owner`. If `belongsTo` names another team, `owner` wins and the survey says so.

For an attached **workload**, a selector derives three facts: the service `runsAs` it, it is `deployedIn` its namespace's environment, it `belongsTo` the service's team. The other kinds are attached without a relation: their service already says where and whose they are.

**A service is also derived as `deployedIn` the environment of each namespace its selectors or sources name**, from its file alone, when no declared path links the two. So `blast_radius` on an environment still reaches a service once its workload entries are gone.

### 9. Declared or derived, said in every answer

- Each item of `neighbours`, `blast_radius` and `path`, and each hit of `/resolve`, carries `origin`: `declared` or `derived`. A declared relation read from its other end is still `declared`.
- `entry` keeps `relations` and `inbound` for declared facts. On a service it gains `attached`: the first 50 objects, their total, the survey's time, and the `rule` that attached each (`selector`). A later inference engine (#496) adds other rules; files and tools stay the same.
- **An attached object has no key**, so it can never clash with a file.
- `map_at` returns declared facts only, since attachments have no history. A replay therefore does not find the service of an alert that an attachment resolved.

### 10. Reading a large Map without loading it

The Map server gains **one read tool, `entries`**. It needs neither `attach` nor version 2, and ships with the Coach (#596, 0.11.0).

It filters by type, namespace (in sources and selectors alike), team, or up to 100 `kubernetes` object references, page by page, and says which references each entry answers for, `declared` or `derived`. **An invalid reference is an error**, never an empty answer; so is a cursor once the Map has changed, so that a role never mixes two revisions. Spec 08 §10.6 has the fields.

A role asks for what its scope needs, then reads `neighbours` on the keys it got. On a customer's own Map server without this tool, it says it could not read the Map.

**The Coach.** Several validated entries often name one workload: in the demo, `service/billing-api` and `compute/billing-api`.

- **The finding takes the service's key**; with several services, the first by key; without one, the `compute` entry's. **Its dependencies** are the `dependsOn` of all those entries together.
- **`scope.entities` uses declared matches only.** A derived match may name a finding, never move a workload in or out of a review. When a service in the scope has a selector, the review declares a blind spot: a workload that only attaches is not reviewed until `sources` names it.

## What changes for existing files and tools

**No existing file has to change, and every alert that resolves today resolves to the same entry.**

| | Change |
|---|---|
| The five tools and `/resolve` | fields added, none removed or renamed; `blast_radius` on an environment may return more services |
| A role that binds the Map | one more read tool in its allow-list, so its agent restarts once |
| The survey | still matches and updates the entries of the five kinds; proposes a removal later than today |
| The Pisteur (spec 17) | maps a finding to an entry by `sources` today, so an object that only attaches would lose its `entity` and its owner. It keeps that rule first, then asks `entries` for the derived match |
| **An older Map server on a version 2 file** | **refuses that revision and serves the last valid one** |

**Old workload entries stay, and replacing them is a choice.** `takecare review` offers, service by service, to add the selector and delete the entries it replaces, in one commit: an entry left beside a selector still wins. The command warns that a role's `scope.entities` may name a deleted key (blind spot `NotInMap`), and that a Coach's scope does not follow a selector.

## Consequences

- **Spec 08** gains §10 in the same pull request; its §1 to §9 describe what is built until #428.
- **#428** builds decisions 1 to 9, with the **Pisteur's** mapping and `blast_radius` **on an environment**, both before `review` offers any replacement. It amends spec 10 (§4, §7, criteria 1 and 4 of §11), spec 13 (§3.4, §3.5), spec 17 (§6.1) and the coverage rule, which must read an entry's selectors as places. The survey keeps the labels of decision 1 and those the selectors use, no longer two.
- **#596** builds `entries` for declared entries and the check of `schemaVersion`, and amends spec 19 §4.3. #428 adds the derived matches.
- **Needing the product owner's go when built**: the list of ignored namespaces (API), the new tool in the operator's MCP client, any change to the ConfigMap admission policy if one proves necessary, and the mount in the Map server's chart template.
- Without an Intendant, or while it is suspended, no attachment is computed or refreshed; the files work as today. Between two surveys, up to a day by default, a new workload is not attached.

## Rejected alternatives

- **Workload entries for all, validated in bulk.** A file nobody read would be marked "validated", and 500 files go stale together.
- **The Map server reads the cluster.** It would give a server that holds the customer's Git credential an access to every cluster.
- **The operator reads the workload's labels when the alert arrives.** Always fresh, but the label would then decide the team, unseen.
- **Selectors without a namespace.** Any namespace could then claim any service.
- **Attachments written to Git by the operator.** Nothing would live only in the cluster. But the operator would write the Map, which ADR 0015 forbids.

## Sources

- Kubernetes, [Recommended Labels](https://kubernetes.io/docs/concepts/overview/working-with-objects/common-labels/) and [Labels and Selectors](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/): the recommended labels are not required, and labels "do not provide uniqueness".
- Kubernetes, [Configure a Pod to Use a ConfigMap](https://kubernetes.io/docs/tasks/configure-pod-container/configure-pod-configmap/): an optional ConfigMap that does not exist gives an empty volume; a mounted one is refreshed within the kubelet's sync period plus its cache's lifetime, one minute each by default.
- Helm, [Labels and Annotations](https://helm.sh/docs/chart_best_practices/labels/): `instance` should be the release's name.
- Argo CD v3.6.7, [Resource Tracking](https://github.com/argoproj/argo-cd/blob/v3.6.7/docs/user-guide/resource_tracking.md): the `annotation` method is the default; `label` and `annotation+label` write `app.kubernetes.io/instance`.
- Flux v2.10, [migration guide](https://fluxcd.io/flux/migration/flux-v1-migration/): the labels `kustomize.toolkit.fluxcd.io/name` and `/namespace`; helm-controller v1.7.3, [changelog](https://github.com/fluxcd/helm-controller/blob/v1.7.3/CHANGELOG.md): the same for `helm.toolkit.fluxcd.io`.
- kubernetes-mcp-server v0.0.67, [`pkg/output/output.go`](https://github.com/containers/kubernetes-mcp-server/blob/v0.0.67/pkg/output/output.go): what a list answers.
