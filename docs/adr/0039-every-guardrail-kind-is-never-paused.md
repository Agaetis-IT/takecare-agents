# ADR 0039 — Every guardrail kind gets its own never-paused admission policy

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-13 |
| Relates to | ADR 0023 (people's actions), ADR 0028 (the Pisteur is a guardrail role); specs 06 (the role model), 13 (§13–§14) |

## Context

ADR 0023 lets a person pause an agent role for at most 24 hours with the annotation `takecare.agaetis.fr/paused-until`, and says that a guardrail is never paused by a person. It names one guardrail, the Ranger, and ships three admission policies, the third of which, `takecare-ranger-never-paused`, refuses the annotation on `takecarerangers` for every requester.

Spec 06 counts three guardrails: the Ranger, the Psy and the Pisteur. ADR 0028 made the Pisteur one, and its lot added a fourth policy, `takecare-pisteur-never-paused`, a sibling of the Ranger's with the same expression and a refusal that names the Pisteur. The Psy's kind (`TakeCarePsy`) is not built yet.

Nothing records that rule, so the next guardrail kind could ship without its policy, and the places that count the policies (the test environment's loader, the chart smoke, the chart tests) would only be updated by chance. ADR 0023 is accepted and is not edited.

## Decision

1. **Each guardrail kind has its own policy** named `takecare-<role>-never-paused`, with its binding of the same name, `validationActions: [Deny]` and `failurePolicy: Fail`. It matches `CREATE` and `UPDATE` of that kind only, with no match condition and no selector: a cluster administrator, Helm, GitOps and the operator are refused as a person is.
2. **The rule is ADR 0023's, unchanged**: the object carries no `takecare.agaetis.fr/paused-until`, unless the old object carried the same value, so that a value set before the policy existed can still be removed and never gets a new value.
3. **The refusal names the role**: `a guardrail is never paused by a person: <the role> takes no takecare.agaetis.fr/paused-until`, for example `the Ranger`, `the Pisteur`, `the Psy`. One policy per kind, rather than one policy listing every kind, is what lets the message name the role, and lets a reader of the refusal see which policy answered.
4. **The policies live beside the people's actions** in `templates/operator/actions.yaml`, rendered in every profile, never behind a value.
5. **A new guardrail kind's pull request carries its policy** and every guard that counts or names them, in the same pull request: the policy and its binding, the count in `internal/testenv/actions.go`, its entry in `test/chart/actions_test.go` and in `test/admission/admission_test.go`, and its dry-run check in `hack/chart-smoke.sh` (`refused_by takecare-<role>-never-paused`). The kind is never added to `takecare-pause`.
6. **A test keeps every role kind classified**: each kind whose spec carries `RoleCommonSpec` or `GuardrailCommonSpec` is either in `takecare-pause` or refused the pause by its `takecare-<role>-never-paused`, never both (`test/chart`, `TestEveryRoleKindPausedOrNeverPaused`). A kind that is neither is listed in the test by name, with its reason, as an open decision: today the Guide, which came after ADR 0023. A new kind cannot ship unclassified.
7. **Today this changes no policy**: the Ranger's and the Pisteur's policies exist and follow decisions 1 to 4. The Psy's lot applies decision 5 when `TakeCarePsy` is built.

## Consequences

- The rule of ADR 0023 now covers the Pisteur and the Psy in writing, not only the Ranger.
- Adding a guardrail kind costs one policy, one binding and four guard updates, and a reviewer has a list to check them against; the classification test fails if the kind has neither.
- Two policies with the same expression are duplication the chart accepts on purpose: the refusal reads better than a shared message would, and each guardrail's policy can be read, tested and turned off (by deleting its binding) on its own.
- Whether a person may pause the Guide is left open: until it is decided, it is neither pausable nor refused the pause.

## Rejected alternatives

- **One policy for every guardrail kind**, with a `messageExpression` that names the role from `request.resource.resource`. One object fewer, but the refusal names a policy that is not the role's, a resource-to-name table in CEL must follow every new kind, and the policy cannot be read or tested per role.
- **Editing ADR 0023** to list the Pisteur and the Psy: an accepted ADR is not edited.
- **A value to turn the policies off**: a guardrail that a value can make pausable is not one.
