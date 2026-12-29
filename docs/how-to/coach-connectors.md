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

## What the nodes can add

The Coach checks that the cluster's nodes hold what a peak adds ([spec 19](../specs/19-coach.md) §5.5). The nodes' size and what is placed on them come from kube-state-metrics, through the `metrics` connector. What node autoscaling can add comes from one of the two sources below. Without either, a peak that lacks room on the nodes is reported with the blind spot `NodeAutoscalingUnknown`: autoscaling may cover it, and the review says it does not know.

**Bind one `cluster` connector.** Kube-state-metrics does not say which cluster a node is of, so a Coach with several cluster connectors has no node checks and its peaks are `Unknown` at best. For the same reason, the Prometheus behind its `metrics` connector must scrape that one cluster only: the Coach cannot tell another cluster's nodes from its own.

**These figures are as trustworthy as what your Prometheus scrapes.** Whoever can have a pod scraped can expose a series with one of these names, and change a peak's verdict. Keep who may add a scrape target, or annotate a pod for it, as closed as who may change the cluster.

**At most 166 nodes.** A larger cluster, or one a little smaller whose nodes have long names, gives the blind spot `AnswerCut` on `Q-NALLOC`: its peaks have no node checks and are `Unknown` at best.

**Nodes that take no ordinary pod** (control planes, a tainted pool, a cordoned node, one that is not ready) are not counted on. When a peak needs their room, it is `Unknown`, since the Coach does not read which pods tolerate a taint. Kube-state-metrics must expose `kube_node_spec_taint` and `kube_node_spec_unschedulable`, and for the sidecars and the pod overhead `kube_pod_init_container_info`, `kube_pod_init_container_resource_requests` and `kube_pod_overhead_*`: keep them if you filter its metrics.

### Karpenter

Let the Kubernetes connector read the NodePools:

```yaml
# chart takecare, the central cluster
addons:
  kubernetes:
    readNodePools: true
```

In a workload cluster, the `takecare-cluster` chart has the same value as `cluster.readNodePools`. It grants `get`, `list` and `watch` on `nodepools` of `karpenter.sh`, and nothing else.

Turn it on only where Karpenter is installed. Without Karpenter's CRD, the connector is not `Ready`, with the reason `CRDNotInstalled`, and every role that uses it is told so: install Karpenter, or turn the value off.

A NodePool counts for its `spec.limits` less what it uses, and only when its `Ready` condition is `True`. One without a limit on CPU or memory has no bound the cluster shows: the peak then relies on the cloud, and its verdict is `Unknown`. Set limits that match what you can really get. A limit on anything else than `cpu`, `memory` and `nodes` is not compared, and makes the peaks that need the pool `Unknown`.

### The cluster autoscaler

Nothing to turn on in TakeCare: your Prometheus must scrape the cluster autoscaler's own metrics (`cluster_autoscaler_*`, on its port 8085 by default). Two of its flags change what the Coach can say:

- `--emit-per-nodegroup-metrics` gives each node group's room. Without it, the Coach has one figure for the whole cluster, which nodes outside the groups make too low.
- `--cores-total` and `--memory-total` are the bounds the Coach compares a peak with. At their defaults they bound nothing, and a peak that needs new nodes is `Unknown`.
