# ADR 0023 — A human action is a Kubernetes write the person makes with their own identity

| | |
|---|---|
| Status | Proposed |
| Date | 2026-11-30 |
| Relates to | ADR 0001, ADR 0006, ADR 0008, ADR 0022; spec 02, spec 06 §3, §5, spec 10 §7, spec 11 §2, spec 12 §2, §19, spec 13 |

## Context

People already act on the roles, each time in its own way:

- they start a run on demand by creating a record with `kubectl` (`TakeCareSurvey`, `TakeCareReview`, `TakeCareMaintenance`, specs 10, 11 and 12);
- they turn an Intendant's proposals into Map files with `takecare review` and a pull request (spec 13 §3.4);
- they change a role lastingly (level, scope, Markers, Map, `suspend`) through a reviewed pull request (spec 06 §5).

What is missing has no place to live:

- **a verdict**: whether the Doc's diagnosis, the Kiné's review or the Mécano's plan was right. Nothing records it today, so neither the team, the benches nor a later evaluation (the Psy, spec 06) can count it;
- **a temporary pause**: a role that misbehaves during an incident can only be stopped with `suspend`, which is a lasting change and goes through a pull request, too slow for the hour it is needed.

These actions will come from several surfaces: the `takecare` command (spec 13), Slack, where the roles post, and later a Headlamp plugin. If each surface carried its own way of acting, there would be as many rights models and audit trails as surfaces. TakeCare also has no web application and no authentication of its own (web views stay in-cluster, read through a Service), so it holds no identity to act with.

The operator must stay thin and read-only toward people's choices (ADR 0001, spec 00 principle 1): it never acts on a person's behalf, and an agent never decides a human's verdict.

Kubernetes gives what is needed without a server of ours:

- RBAC decides who may create which kind, or patch which object;
- a `ValidatingAdmissionPolicy` (stable since Kubernetes 1.30, `admissionregistration.k8s.io/v1`) runs CEL in the API server on the request, with `object`, `oldObject` and `request`, whose `userInfo.username` is the authenticated user making the request, and an `authorizer` that checks the requester's own rights; it applies to custom resources and needs a `ValidatingAdmissionPolicyBinding` to take effect;
- CRD validation rules (`x-kubernetes-validations`, stable since 1.29) make a field immutable with a transition rule (`self == oldSelf`), evaluated on every update;
- the API server's audit log records every request with its user.

The charts already require Kubernetes 1.33 or later (`kubeVersion: ">=1.33.0-0"`).

## Decision

### Principle

1. **A human action is a Kubernetes write**, made by the person, with their own Kubernetes identity, through any client (`kubectl`, `takecare`, later Headlamp): a record of its own for a verdict, one annotation on the role for a pause. Never with a shared account, never through the operator, never through an agent or one of its tools. The operator reads it and applies its effect; it never makes one.
2. **Lasting changes stay pull requests.** Level, scope, Markers, Map, connectors and `suspend` change only through the resource's reviewed pull request (spec 06 §5). A human action never changes a role's spec.
3. **The smallest write per action, with its own rights.** A verdict is a record that must outlive its target and say who made it: one new kind, `TakeCareVerdict`. A pause is a state of the role that ends by itself: the annotation `takecare.agaetis.fr/paused-until` on the role, with no kind of its own. Starting a run keeps its existing kinds (`TakeCareSurvey`, `TakeCareReview`, `TakeCareMaintenance`). A later action (the Doc's re-run, 0.7.0) is decided with its lot.

### The actions per role

| Role | Run on demand | Verdict | Pause | Other |
|---|---|---|---|---|
| Doc | no (re-run of an investigation: 0.7.0) | on a `TakeCareInvestigation`: right, partly, wrong, with a note | yes | |
| Intendant | a `TakeCareSurvey` (exists) | no: the person's decision is the Map pull request | yes | `takecare review` turns proposals into a Map pull request (exists) |
| Kiné | a `TakeCareReview` (exists) | on a `TakeCareReview`, and on each of its actions | yes | |
| Mécano | a `TakeCareMaintenance` (exists) | on a `TakeCareMaintenance`'s plan, and on each of its steps | yes | `takecare review --maintenance` shows the plan (lot M4, spec 12 §19) |
| Ranger | no | no | **no** | read only: a guardrail is never paused by a person; its lasting changes are pull requests |

The Ranger is the safety net of every other role: a pause would remove the net when it matters most, so no human action targets it, and an admission policy refuses the pause annotation on it.

### `TakeCareVerdict`

Namespaced, in the operator's namespace. Short name `tcverdict`.

- `spec.targetRef`: `{kind, name}`, the record judged, in the same namespace; `kind` is one of `TakeCareInvestigation`, `TakeCareReview`, `TakeCareMaintenance`.
- `spec.value`: `Right`, `Partly` or `Wrong`.
- `spec.items[]`: optional, at most 20, each `{id, value}`: a verdict on one action of a review (spec 11 §2, action ids) or one step of a plan (spec 12 §2, step ids). Empty for an investigation.
- `spec.note`: optional, at most 1,024 characters, printable, without a credential shape (the same refusal as spec 13 §4.2, applied by the client; the API caps the length only).
- `spec.actor`: the person's Kubernetes username, checked by the admission policy (below).
- **Create-only**: the whole `spec` is immutable (`self == oldSelf` on `spec`); people get `create`, `get` and `list` on the kind, never `update`, `patch` or `delete`. A person who changes their mind creates a new verdict: the newest verdict of an actor on a target is the one that counts, the earlier ones stay as the record.
- Status, written by the operator: `targetUID`, the target's run `traceID`, a condition `Recorded` (False with reason `TargetNotFound` when the target does not exist at creation, or `TargetNotEnded` when its run has not ended; such a verdict counts for nothing and stays as a record).
- No owner reference to its target: a verdict outlives its target. Retention: `verdicts.retention`, **8760h** by default, as reviews (spec 11 §5), swept by the leader every hour.

### The pause: an annotation on the role

A pause is not a record of its own. It is one annotation on the role object, set by the person:

```yaml
metadata:
  annotations:
    takecare.agaetis.fr/paused-until: "2026-12-01T18:00:00Z"   # RFC 3339, UTC
```

The value is an RFC 3339 time in UTC, with the `Z` suffix: the form `takecare pause` writes and the second policy checks for a person. The operator honours that form only, so that a value set by a holder of `update` (who is not under that policy) follows the same rule; any other offset is ignored as unparsable (below).

The pattern is the ecosystem's: Cluster API stops a controller from processing any of its objects that carries the `cluster.x-k8s.io/paused` annotation, "managed by the user", and every controller must check it; Flux stops reconciling a `Kustomization` or a `HelmRelease` while its `spec.suspend` is true. TakeCare takes the annotation form, because a person's pause must not change the role's spec, and adds an end, because a pause somebody forgets must not last.

- **Which roles.** `TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine` and `TakeCareMecano`. Never `TakeCareRanger`: the admission policy refuses the annotation on it (below), and the operator ignores it there and says so.
- **When it is honoured.** The operator reads the annotation at each reconcile and honours it while now < `paused-until` and `paused-until` ≤ the time it first saw that value + **24h**, with five minutes of tolerance for the clocks. CEL has no clock and an annotation carries no creation time, so the operator keeps the first time it saw each value in the role's status (`status.pause`: `until`, `since`); a restart or a leader change reads it back and does not restart the 24 hours. A new value is a new pause, bounded again: extending a pause is setting a new time, at most 24h ahead.
- **Ignored, and said.** A value that does not parse as an RFC 3339 UTC time, a time already past when first seen, or a time more than 24h after it was first seen is ignored: the role runs as if unpaused, its condition `Paused` is False with reason `InvalidPause`, `PastPause` or `PauseTooLong`, and an event `PauseIgnored` says why.
- **Effect, while honoured**:
  - no new run starts. The Doc records each new incident as an investigation `Dropped` with reason `Paused`, never published, so that the incident stays visible and the Kiné does not review it (spec 11 §3). The Intendant, the Kiné and the Mécano skip a due schedule (the next one is planned as usual) and keep an on-demand record `Queued` with reason `Paused`, started when the pause ends;
  - a run already started is not cut: it ends and publishes as it would have;
  - the role's status carries a condition `Paused` (True, with the end in its message), and `Ready` is unchanged: a paused role is configured, not broken.
- **The end.** At `paused-until` the role runs again by itself: the condition `Paused` goes False with reason `PauseEnded`, and an event `PauseEnded` is written. **The operator leaves the expired annotation in place** and only reports it. This is a behaviour rule, not a lack of rights: the operator already holds `update` on the four role kinds, for its finalizer, and uses it for nothing else; it never writes metadata a person set. The conservative choice is kept, and a test of H1 proves that the operator never writes the annotation. `takecare resume` or the next pause replaces the stale value.
- **Resume** is removing the annotation (`takecare resume`, or `kubectl annotate … paused-until-`).
- **A pause is not `suspend`.** `spec.suspend` stays as it is: a lasting stop, written in the role's configuration and changed through its reviewed pull request; a pause is a short human gesture taken during an incident, that changes nothing in the spec and ends by itself within 24 hours.
- **GitOps.** The annotation is not in the role's manifest in Git. A tool that applies with server-side apply (Flux, Helm 4, `kubectl apply --server-side`) keeps the fields another manager owns, so the pause survives a sync; a tool that replaces the whole object drops it and ends the pause early, the safe way to fail.

### Who: RBAC per kind, person ClusterRoles in the chart

- The chart ships **aggregable ClusterRoles for people**, bound by no one: `takecare-verdict` (`create`, `get`, `list` on `takecareverdicts`) and `takecare-pause` (`get`, `list`, `patch` on `takecaredocs`, `takecareintendants`, `takecarekines`, `takecaremecanos`; never `update`, never `takecarerangers`, never `status`), each labelled `takecare.agaetis.fr/aggregate-to-actions: "true"`, and `takecare-actions`, which aggregates them. The team binds them, with a RoleBinding in the operator's namespace, to its own users or groups.
- **`patch` alone would allow far more than a pause**: with it, a person could change the role's spec, its level and its connectors. `takecare-pause` is only safe together with the admission policy below, which limits that `patch` to the one annotation. The policy is therefore required, not optional: the chart installs both or neither, and it needs `ValidatingAdmissionPolicy` (`admissionregistration.k8s.io/v1`, stable since Kubernetes 1.30; the charts already require 1.33).
- They are not aggregated into Kubernetes' `edit` or `admin`: giving a person a TakeCare action is the team's explicit choice.
- The operator's own rights: on `takecareverdicts`, `get`, `list`, `watch`, `update` on `status` and `delete` for retention, no `create`; on the four role kinds, nothing new: it already holds `get`, `list`, `watch` and `update` (the last for its finalizer) on them, and `patch` on their `status`.

### The admission policies

The chart ships three `ValidatingAdmissionPolicy` objects and their bindings, each with `validationActions: [Deny]` and `failurePolicy: Fail`:

1. **The verdict's actor**, on `CREATE` of `takecareverdicts`:
   - `object.spec.actor == request.userInfo.username`: the record says who created it, and nobody writes another person's name;
   - `!request.userInfo.username.startsWith('system:serviceaccount:')`: no ServiceAccount creates a verdict, so neither the operator, an agent, an MCP server nor a shared bot account can judge for a person.
2. **The pause only**, on `UPDATE` (a `PATCH` reaches admission as an `UPDATE`) of the four role kinds, for a requester who does **not** hold `update` on that object, which is the case of a person who holds `takecare-pause` and nothing more (`matchConditions`, with the policy's `authorizer`: `!authorizer.group('takecare.agaetis.fr').resource(request.resource.resource).namespace(request.namespace).name(request.name).check('update').allowed()`). The new object minus the annotation must equal the old object minus the annotation:
   - `object.spec == oldObject.spec`;
   - the labels, the finalizers and the owner references unchanged;
   - every annotation other than `takecare.agaetis.fr/paused-until` unchanged, none added, none removed;
   - the annotation, when present, has the shape of an RFC 3339 UTC time (`matches`); its parse and its 24h bound are the operator's, since CEL has no clock.

   The status is a subresource and is not reachable through this `patch`. Whoever already holds `update` on a role (the team's maintainers, Helm, the GitOps controller) is not constrained by this policy: they could change the spec anyway, and their lasting changes go through the pull request. The operator's own ServiceAccount holds `update` on these kinds (for its finalizer), so this policy does not constrain it either: that is why the operator's rule of never writing the annotation is its own, and is tested (above).
3. **Never on the Ranger**, on `CREATE` and `UPDATE` of `takecarerangers`, for every requester: the object carries no `takecare.agaetis.fr/paused-until`, unless the old object carried the same value (so an annotation set before the policy can still be removed).

A client fills a verdict's `spec.actor` from the API's own answer (`SelfSubjectReview`, `authentication.k8s.io/v1`, what `kubectl auth whoami` reads), never from a local setting. Under impersonation, the user the API server admits is the impersonated one: the policies check that one, and the API audit log keeps both.

### Audit

Each action leaves:

- **an event**, written by the operator: `VerdictRecorded` on the judged run, with the actor and the value, never the note; `Paused`, `PauseEnded` and `PauseIgnored` on the role, with the end time and the reason, **without a name**: the operator does not know who set or removed an annotation;
- **a span** (ADR 0006): `takecare.human_action`, whose parent is the judged run's root span (its `traceID` in status) for a verdict, and a span of its own for a pause's start and end, with the action, the value and the target. The actor is not a trace attribute: traces leave the cluster, and a person's name is the record's and the audit log's. The note follows `captureContent`;
- **the API audit log** of the cluster, which records every request with its user. **Who paused or resumed a role is only there**: the annotation carries no author and nothing else records one. This is the accepted cost of a pause without a kind of its own; a cluster without an audit log knows that a role was paused, when and until when, but not by whom.

### Surfaces

- **The `takecare` command** (spec 13) gets a write client restricted to three operations: create a `TakeCareVerdict`; patch the `takecare.agaetis.fr/paused-until` annotation, and only that key, on a `TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine` or `TakeCareMecano` (a JSON merge patch that sets or removes that one key); create a `SelfSubjectReview`. No other verb, kind or field is reachable from it, and a test over its method set proves it, as for the read-only client. The training ground's own cluster (spec 13 §13) is the one other write, through Helm and k3d, never through this client.
- **Slack**: the posts of the Doc, the Kiné and the Mécano show the command to type (`takecare verdict investigation/<name> right`), **without buttons**. Interactive buttons need a public HTTPS endpoint for Slack's callbacks, or Socket Mode with an app token, and in both cases a map from a Slack user to a Kubernetes identity that the cluster does not hold; both would make a TakeCare component act for a person. Kept for later, with its own ADR.
- **Headlamp**, later: a plugin makes the same writes, as the person logged in with their own OIDC identity, never a shared ServiceAccount. Nothing in this ADR changes for it.

## Consequences

- One new kind (`TakeCareVerdict`), three `ValidatingAdmissionPolicy` objects and their bindings, three person ClusterRoles in the chart, and new operator rights on `takecareverdicts` (get, list, watch, status, delete): all of them are changes to the API, the chart's templates and the generated RBAC, each shown with its exact rules at its lot (H1). The pause adds a `status.pause` field and a `Paused` condition to the four role kinds, and no operator right.
- `takecare-pause` grants `patch` on the role kinds to people. It is safe only with the second policy; the chart never ships one without the other, and a cluster that removes the policy gives that `patch` its full meaning, spec included. The guard tests of H1 check that the ClusterRole and the policy come together and that a patch of the spec by a holder of `takecare-pause` alone is refused.
- The read-only guard test (spec 04) stays green: the operator gains no write verb on the customer's resources, no `create` on the verdict kind and no `patch` on the role kinds; the person ClusterRoles are not the operator's and the guard lists them as such.
- The `takecare` command is no longer read-only toward the cluster: spec 13 §1, §2 and §6 change (its amendment, §13 and §14), and `AGENTS.md`'s line on the command changes with the product owner's own approval.
- The Doc's, the Intendant's, the Kiné's and the Mécano's controllers read the annotation before starting a run, with the effects above; the Doc's dropped investigations gain the reason `Paused`.
- Verdicts become the first human signal a bench or the Psy can read. Their shape is a contract: a field renamed or removed is noted in the CHANGELOG and here. So is the annotation's name and format.
- Who paused or resumed a role is known only from the API audit log; a cluster without one keeps the role's status, the events and the spans, without a name.
- A team that does not bind the ClusterRoles has no action: the default is the conservative one.
- Specs changed by this ADR: 13 (amended in the same pull request), 02 (the `Paused` drop reason), 06 §5 (invariant 3: "a human can pause any role" through the annotation or `suspend`), 11 and 12 (the pause effect, the verdicts on reviews and plans), with lots H1 and M4.
- Lots: **H1** the verdict kind, the three policies, the ClusterRoles, the pause in the four controllers, events and spans (~950 / ~1,100); **H2** `takecare verdict|pause|resume` (~400 / ~450); **M4** `takecare review --maintenance` (~400 / ~450). The Doc's re-run comes in 0.7.0.

## Open questions

1. **Per-role rights.** RBAC cannot tell a verdict on the Doc from one on the Kiné: both are a `create` on one kind. The verdict policy could ask the `authorizer` whether the person holds a custom verb (`verdict`) on the target's kind, so that a team grants "may judge the Doc" alone. The pause has no such gap: `patch` is granted per role kind, and a RoleBinding can name one role with `resourceNames`. Left out of 0.6.0 for simplicity; added if a team asks.
2. **The expired annotation.** The operator leaves it and reports it (above). If teams find the stale value confusing, the operator could remove it with the `update` it already holds on the four role kinds: no new RBAC rule is needed. It is a behaviour decision for H1, the operator's first write to a field a person set, not a gated RBAC point. If H1 keeps "never", a test proves that the operator never writes that annotation.
3. **Runs on demand from `takecare`.** The command prints the record that starts a survey (spec 13 §3.3) rather than creating it. Whether `takecare` creates on-demand surveys, reviews and maintenances itself, under the same write client and policies, is decided with H2.
4. **The note's content.** A note is free text in the cluster, kept a year. The client refuses credential shapes; the API only caps the length. Whether the operator also refuses a note that matches the Ranger's content patterns (ADR 0020) is open.
5. **Who the pause policy constrains.** It constrains a requester without `update` on the role; a person who holds `update` too (a maintainer) is free to change the spec anyway. Constraining every person instead would refuse the team's own `helm upgrade` or `kubectl apply` of a role from a laptop. The narrower scope is proposed; the reviewer may prefer another test.

## Rejected alternatives

- **One generic `TakeCareAction` kind** with an `action` field. One `create` right would cover every action, so a team could not give one action without the others; its spec would be a union whose rules grow with every action.
- **A verdict as an annotation on the judged run** (`takecare.agaetis.fr/verdict: wrong`). They need `patch` on the target, which is the operator's record; they carry no actor the API checks, are overwritten by the next writer, and leave no record of their own.
- **The actor from the API audit log only**, no `spec.actor`. Audit logs are off or out of reach on many clusters, and the record would not say who made it.
- **A validating webhook** to check the actor. It is a server of ours, with its TLS, its availability on the API's path and its failure policy, for a check CEL expresses in the API server.
- **A `TakeCarePause` record** (a kind with `roleRef`, `duration` at most 24h, `reason` and `actor`; resume by deleting it). It would carry its author in the object, checked by the policy, without the audit log; but it is a new kind, with its CRD, its RBAC, its retention and a resume whose author the operator cannot see anyway. Rejected by the product owner for the annotation.
- **A boolean pause annotation without an end**, as Cluster API's `cluster.x-k8s.io/paused`. A pause somebody forgets after the incident would last until someone notices; the end time makes it stop by itself. Rejected by the product owner.
- **A pause as a `spec.pausedUntil` field.** A person's gesture would change the role's spec: either the person gets the right to change all of it, or the spec drifts from Git at each pause. `suspend` stays the lasting stop, through the pull request.
- **A pause through a pull request only** (`suspend`). Too slow during an incident, and a pause that ends by itself is safer than a `suspend` someone forgets to revert.
- **Slack buttons now.** They need a public endpoint or an app token and an identity map, so a TakeCare component would act for a person.
- **A TakeCare web application with its own login.** Rejected by the product owner's rule on web views: no publicly exposed TakeCare application, no authentication of our own.
