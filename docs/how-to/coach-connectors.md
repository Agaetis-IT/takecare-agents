# Binding a Coach's connectors

A Coach ([spec 19](../specs/19-coach.md)) names its connectors, `TakeCareConnector` resources of its namespace, in `spec.connectors`:

```yaml
spec:
  connectors:
    cluster: [kubernetes]    # required
    metrics: prometheus      # required, exactly one
    changes: [deployments]   # optional
    report: slack            # optional, where the reviews are posted
  report:
    apprentice: peaks-team   # a destination of the report connector
```

## How the metrics route opens

The Coach's metrics route is closed until a review has proven that the gateway enforces its argument rule. Each review proves it at its start, then reads the series: nothing is to be done by hand. Until the first one has, `ConnectorsReady` is `False` with reason `ConnectorsDegraded`, and the Coach stays `Ready`. A change of `scope.namespaces` closes the route until the next review.

A review that could not prove it runs without the series, names the checks it could not make (`MetricsRouteUnproven` in `status.blindSpots`) and says what its canaries met in `status.metricsRoute.verdict`:

- `Proven`, beside the blind spot: the rule holds, but the route did not open in time, or the metrics server did not answer the first query. The next review finds the route open. If it says the same, check that the metrics server answers.
- `LetThrough`: the gateway let a refused call through. The route closes, with a `MetricsRouteClosed` event on the Coach. Look for another policy on the route that admits it.
- `ToolListRefused`: the gateway does not enforce the rule. Read the status of the `AgentgatewayPolicy` whose name ends with `-calls`.
- `NotChecked`: the gateway did not answer in time, or a policy changed meanwhile. The next review tries again.
- No `status.metricsRoute`: a policy of the route is not accepted and attached yet, so no canary was sent.

Give nobody `patch` or `update` on `takecarepeakreviews/status`: the route opens on the proof written there. The charts grant it to the operator alone.

## Where the reviews are posted

The operator posts each completed review through the connector bound as `report`, to `spec.report.apprentice` at the `Apprentice` level and to `spec.report.practitioner` above it. Without a destination at its level the review stays in its status, and `status.published.reason` says so; an `Apprentice` never posts to the `practitioner` destination. The review after a peak is posted only when something gave. A post that failed for good gives a `PublicationFailed` event and is not tried again: read the review with `kubectl get takecarepeakreview <name> -o yaml`.

In the message, the verdicts, figures and changes are computed by the operator; what the agent wrote is quoted, after `the agent:`. A past peak has no verdict: what the review could not see of it is listed by name, and "No finding that the review could see" is not an all-clear. When the usage is unknown, the message says why in a few words; the detail is in the review's `UsageAttributed` condition.

## What the `cluster` connector must list

The Coach reads VerticalPodAutoscalers only where the connector lists them. On a cluster that uses them, add `{group: autoscaling.k8s.io, resource: verticalpodautoscalers}` to its `extraResources`; without it, a review cannot tell whether a request moves at the peak, and says so (`VPANotListed`). On a cluster without their CRD, leave them out: the connector would not be `Ready`.

## How many peaks to declare

The floor holds one line per future peak and workload, about 1,000 at most in all: keep the future peaks under 1,000 divided by the workloads of the scope, 10 peaks for 100 workloads. A peak that does not fit has no line, and `status.floorIncomplete` says so for the whole scope (`FloorTooLarge`). A peak that is not valid (`PeaksValid` is `False`) is not reviewed, and stays there as `NotReviewed`, for the whole scope too.

Such an entry says that nothing is known of the capacity the peak needs: the Nutri, once it is there, proposes no saving on any workload of the scope until it is gone. Correct the peak or remove it.

## One connector for `metrics`, another for the other slots

A connector bound as `metrics` serves the metrics route only: the operator queries it, never the Coach's agent. Named in another slot too, `changes` for example, it is reported there as a connector that cannot be read. The same connector bound as `cluster` and as `metrics` without `metrics` in its `spec.types` also makes the Intendant's attestation and the Pisteur's `AGT-02` report a drift on its route: the binding causes it, and correcting the binding ends it. When one MCP server serves both, declare a second `TakeCareConnector` on the same server and bind that one in the other slot:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata:
  name: observability-metrics
  namespace: takecare-system
spec:
  types: [metrics]
  mcp:
    url: https://observability.example.com/mcp
  tools:
    - { name: execute_query, class: read }   # the one tool the operator calls
---
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata:
  name: observability-changes
  namespace: takecare-system
spec:
  types: [changes]
  mcp:
    url: https://observability.example.com/mcp   # the same server
  tools:
    - { name: list_deployments, class: read }    # what the agent may call: your server's own names
```

The Coach then binds `metrics: observability-metrics` and `changes: [observability-changes]`.

`spec.tools` is needed on both. TakeCare does not trust what a server given by `url` says of its own tools: each is classed `act` until `spec.tools` classes it ([spec 05](../specs/05-connectors.md), "Tool classification"). Without it a connector gives no read tool, and `ConnectorsReady` says so. Each tool you class `read` is also recorded in the connector's `status.overrides`.

**Never list a query tool on the connector given to the agent**: not `execute_query`, nor `execute_range_query`, nor any tool that takes a query as free text. The agent would run queries of its own on every namespace the server reads: the argument rule that holds a query to the Coach's namespaces is on the metrics route only.
