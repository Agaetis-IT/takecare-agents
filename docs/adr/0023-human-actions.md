# ADR 0023 — A human action is a Kubernetes record the person creates with their own identity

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

- RBAC decides who may create which kind;
- a `ValidatingAdmissionPolicy` (stable since Kubernetes 1.30, `admissionregistration.k8s.io/v1`) runs CEL in the API server on the request, with `object`, `oldObject` and `request`, whose `userInfo.username` is the authenticated user making the request; it applies to custom resources and needs a `ValidatingAdmissionPolicyBinding` to take effect;
- CRD validation rules (`x-kubernetes-validations`, stable since 1.29) make a field immutable with a transition rule (`self == oldSelf`), evaluated on every update;
- the API server's audit log records every request with its user.

The charts already require Kubernetes 1.33 or later (`kubeVersion: ">=1.33.0-0"`).

## Decision

### Principle

1. **A human action is a Kubernetes record**, created by the person, with their own Kubernetes identity, through any client (`kubectl`, `takecare`, later Headlamp). Never with a shared account, never through the operator, never through an agent or one of its tools. The operator reads the record and applies its effect; it never creates one.
2. **Lasting changes stay pull requests.** Level, scope, Markers, Map, connectors and `suspend` change only through the resource's reviewed pull request (spec 06 §5). An action record never changes a role's spec.
3. **One small kind per action.** Each action has its own kind, its own short spec and its own rights. Two kinds in 0.6.0: `TakeCareVerdict` and `TakeCarePause`. Starting a run keeps its existing kinds (`TakeCareSurvey`, `TakeCareReview`, `TakeCareMaintenance`). A later action (the Doc's re-run, 0.7.0) is a new kind or a new trigger, decided with its lot.

### The actions per role

| Role | Run on demand | Verdict | Pause | Other |
|---|---|---|---|---|
| Doc | no (re-run of an investigation: 0.7.0) | on a `TakeCareInvestigation`: right, partly, wrong, with a note | yes | |
| Intendant | a `TakeCareSurvey` (exists) | no: the person's decision is the Map pull request | yes | `takecare review` turns proposals into a Map pull request (exists) |
| Kiné | a `TakeCareReview` (exists) | on a `TakeCareReview`, and on each of its actions | yes | |
| Mécano | a `TakeCareMaintenance` (exists) | on a `TakeCareMaintenance`'s plan, and on each of its steps | yes | `takecare review --maintenance` shows the plan (lot M4, spec 12 §19) |
| Ranger | no | no | **no** | read only: a guardrail is never paused by a person; its lasting changes are pull requests |

The Ranger is the safety net of every other role: a pause would remove the net when it matters most, so no action record targets it, and the admission policy refuses a pause that names it.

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

### `TakeCarePause`

Namespaced, in the operator's namespace. Short name `tcpause`.

- `spec.roleRef`: `{kind, name}`, one of `TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine`, `TakeCareMecano`, in the same namespace. Never a guardrail kind.
- `spec.duration`: at most **24h**, required. CRD rules cannot read the creation time, and CEL has no clock, so the bound is on a duration; the operator writes `status.until` = creation time + duration.
- `spec.reason`: required, at most 512 characters, printable.
- `spec.actor`: as the verdict's.
- The `spec` is immutable. **Resume = delete** the record; **extend = create** a new one. People get `create`, `get`, `list` and `delete`, never `update` or `patch`. The operator deletes a pause once its `until` has passed and keeps nothing of it but the events and the trace.
- Effect, while at least one pause of a role is active:
  - no new run starts. The Doc records each new incident as an investigation `Dropped` with reason `Paused`, never published, so that the incident stays visible and the Kiné does not review it (spec 11 §3). The Intendant, the Kiné and the Mécano skip a due schedule (the next one is planned as usual) and keep an on-demand record `Queued` with reason `Paused`, started when the pause ends;
  - a run already started is not cut: it ends and publishes as it would have;
  - the role's status carries a condition `Paused` (True, with the newest `until` and the actor), and `Ready` is unchanged: a paused role is configured, not broken.
- A pause is not `suspend`: it ends by itself, it needs no pull request, and it changes nothing in the role's spec.

### Who: RBAC per kind, person ClusterRoles in the chart

- The chart ships **aggregable ClusterRoles for people**, bound by no one: `takecare-verdict` (`create`, `get`, `list` on `takecareverdicts`) and `takecare-pause` (`create`, `get`, `list`, `delete` on `takecarepauses`), each labelled `takecare.agaetis.fr/aggregate-to-actions: "true"`, and `takecare-actions`, which aggregates them. The team binds them, with a RoleBinding in the operator's namespace, to its own users or groups.
- They are not aggregated into Kubernetes' `edit` or `admin`: giving a person a TakeCare action is the team's explicit choice.
- The operator's own rights on the two kinds: `get`, `list`, `watch`, and `update` on `status`; `delete` on `takecarepauses` for the expired ones and on `takecareverdicts` for retention. No `create` on either kind.

### The actor: a ValidatingAdmissionPolicy

The chart ships one `ValidatingAdmissionPolicy` and its binding (`validationActions: [Deny]`, `failurePolicy: Fail`), on `CREATE` of `takecareverdicts` and `takecarepauses`:

- `object.spec.actor == request.userInfo.username`: the record says who created it, and nobody writes another person's name;
- `!request.userInfo.username.startsWith('system:serviceaccount:')`: no ServiceAccount creates an action record, so neither the operator, an agent, an MCP server nor a shared bot account can act for a person;
- for a pause, `object.spec.roleRef.kind` is not a guardrail kind.

A client fills `spec.actor` from the API's own answer (`SelfSubjectReview`, `authentication.k8s.io/v1`, what `kubectl auth whoami` reads), never from a local setting. Under impersonation, the user the API server admits is the impersonated one: the policy checks that one, and the API audit log keeps both.

### Audit

Each action leaves, besides the record itself:

- **an event on the target** (the investigation, review or maintenance for a verdict; the role for a pause), written by the operator: `VerdictRecorded`, `Paused`, `PauseEnded`, with the actor and the value or duration, never the note;
- **a span on the run's trace** (ADR 0006): a short span `takecare.human_action` whose parent is the judged run's root span (its `traceID` in status), or a span of its own for a pause, with the action, the value and the target. The actor is not a trace attribute: traces leave the cluster, and a person's name is the record's and the audit log's. The note follows `captureContent`;
- **the API audit log** of the cluster, which records the request, its user and, for a resume, who deleted the pause (the operator cannot know it).

### Surfaces

- **The `takecare` command** (spec 13) gets a write client restricted to these records: create `TakeCareVerdict`, create and delete `TakeCarePause`, create `SelfSubjectReview`. No other verb or kind is reachable from it, and a test over its method set proves it, as for the read-only client. The training ground's own cluster (spec 13 §13) is the one other write, through Helm and k3d, never through this client.
- **Slack**: the posts of the Doc, the Kiné and the Mécano show the command to type (`takecare verdict investigation/<name> right`), **without buttons**. Interactive buttons need a public HTTPS endpoint for Slack's callbacks, or Socket Mode with an app token, and in both cases a map from a Slack user to a Kubernetes identity that the cluster does not hold; both would make a TakeCare component act for a person. Kept for later, with its own ADR.
- **Headlamp**, later: a plugin creates the same records, as the person logged in with their own OIDC identity, never a shared ServiceAccount. Nothing in this ADR changes for it.

## Consequences

- Two new kinds, a `ValidatingAdmissionPolicy` and its binding, three person ClusterRoles in the chart, and new operator rights on the two kinds (get, list, watch, status, delete): all of them are changes to the API, the chart's templates and the generated RBAC, each shown with its exact rules at its lot (H1).
- The read-only guard test (spec 04) stays green: the operator gains no write verb on the customer's resources and no `create` on the action kinds; the person ClusterRoles are not the operator's and the guard lists them as such.
- The `takecare` command is no longer read-only toward the cluster: spec 13 §1, §2 and §6 change (its amendment, §13 and §14), and `AGENTS.md`'s line on the command changes with the product owner's own approval.
- The Doc's, the Intendant's, the Kiné's and the Mécano's controllers read active pauses before starting a run, with the reasons above; the Doc's dropped investigations gain the reason `Paused`.
- Verdicts become the first human signal a bench or the Psy can read. Their shape is a contract: a field renamed or removed is noted in the CHANGELOG and here.
- A cluster without an audit log still keeps the record, the event and the span, but not who resumed a pause.
- A team that does not bind the ClusterRoles has no action: the default is the conservative one.
- Specs changed by this ADR: 13 (amended in the same pull request), 02 (the `Paused` drop reason), 06 §5 (invariant 3: "a human can pause any role" through `TakeCarePause` or `suspend`), 11 and 12 (the pause effect, the verdicts on reviews and plans), with lots H1 and M4.
- Lots: **H1** the two kinds, the policy, the ClusterRoles, the pause in the four controllers, events and spans (~1,000 / ~1,100); **H2** `takecare verdict|pause|resume` (~450 / ~450); **M4** `takecare review --maintenance` (~400 / ~450). The Doc's re-run comes in 0.7.0.

## Open questions

1. **Per-role rights.** RBAC cannot tell a verdict on the Doc from one on the Kiné: both are a `create` on one kind. The policy could ask the `authorizer` whether the person holds a custom verb (`pause`, `verdict`) on the target role's kind and name, so that a team grants "may pause the Doc" alone. Left out of 0.6.0 for simplicity; added if a team asks.
2. **Who resumed.** A delete carries no actor the operator sees. Resuming by creating a record (a `TakeCarePause` of zero duration that ends the others) would give it one, at the cost of a less obvious gesture.
3. **Runs on demand from `takecare`.** The command prints the record that starts a survey (spec 13 §3.3) rather than creating it. Whether `takecare` creates on-demand surveys, reviews and maintenances itself, under the same write client and policy, is decided with H2.
4. **The note's content.** A note is free text in the cluster, kept a year. The client refuses credential shapes; the API only caps the length. Whether the operator also refuses a note that matches the Ranger's content patterns (ADR 0020) is open.

## Rejected alternatives

- **One generic `TakeCareAction` kind** with an `action` field. One `create` right would cover every action, so a team could not give the verdict without the pause; its spec would be a union whose rules grow with every action.
- **Annotations on the target** (`takecare.agaetis.fr/verdict: wrong`). They need `patch` on the target, which is the operator's record; they carry no actor the API checks, are overwritten by the next writer, and leave no record of their own.
- **The actor from the API audit log only**, no `spec.actor`. Audit logs are off or out of reach on many clusters, and the record would not say who made it.
- **A validating webhook** to check the actor. It is a server of ours, with its TLS, its availability on the API's path and its failure policy, for a check CEL expresses in the API server.
- **A pause through a pull request only** (`suspend`). Too slow during an incident, and a pause that ends by itself is safer than a `suspend` someone forgets to revert.
- **Slack buttons now.** They need a public endpoint or an app token and an identity map, so a TakeCare component would act for a person.
- **A TakeCare web application with its own login.** Rejected by the product owner's rule on web views: no publicly exposed TakeCare application, no authentication of our own.
