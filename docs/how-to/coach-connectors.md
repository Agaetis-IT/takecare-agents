# Binding a Coach's connectors

A Coach ([spec 19](../specs/19-coach.md)) names its connectors, `TakeCareConnector` resources of its namespace, in `spec.connectors`:

```yaml
spec:
  connectors:
    cluster: [kubernetes]    # required
    metrics: prometheus      # required, exactly one
    changes: [deployments]   # optional
```

The Coach is still being built: it runs no review yet, and its metrics route stays closed until a review has proven the route's rule. Until then `ConnectorsReady` is `False` with reason `ConnectorsDegraded`, and the Coach stays `Ready`.

## One connector for `metrics`, another for the other slots

A connector bound as `metrics` serves the metrics route only: the operator queries it, never the Coach's agent. Named in another slot too, `changes` for example, it is reported there as a connector that cannot be read. When one MCP server serves both, declare a second `TakeCareConnector` on the same server and bind that one in the other slot:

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
```

The Coach then binds `metrics: observability-metrics` and `changes: [observability-changes]`.
