# Binding a Coach's connectors

A Coach ([spec 19](../specs/19-coach.md)) names its connectors, `TakeCareConnector` resources of its namespace, in `spec.connectors`:

```yaml
spec:
  connectors:
    cluster: [kubernetes]    # required
    metrics: prometheus      # required, exactly one
    changes: [deployments]   # optional
```

The Coach is still being built. It runs its reviews on the cluster's objects and publishes none: read them with `kubectl get takecarepeakreviews`. Its metrics route stays closed until a review has proven the route's rule. Until then `ConnectorsReady` is `False` with reason `ConnectorsDegraded`, the Coach stays `Ready`, and each review names the checks it could not make without the series (`MetricsRouteUnproven` in `status.blindSpots`).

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

## What the nodes can add

The Coach checks that the cluster's nodes hold what a peak adds ([spec 19](../specs/19-coach.md) §5.5). The nodes' size and what is placed on them come from kube-state-metrics, through the `metrics` connector. What node autoscaling can add comes from one of the two sources below. Without either, a peak that lacks room on the nodes is reported with the blind spot `NodeAutoscalingUnknown`: autoscaling may cover it, and the review says it does not know. While the metrics route stays closed (above), no node is checked and no NodePool is read, whatever you turn on here.

**Bind one `cluster` connector.** Kube-state-metrics does not say which cluster a node is of, so a Coach with several cluster connectors has no node checks and its peaks are `Unknown` at best. For the same reason, the Prometheus behind its `metrics` connector must scrape that one cluster only: the Coach cannot tell another cluster's nodes from its own.

**These figures are as trustworthy as what your Prometheus scrapes.** Whoever can have a pod scraped can expose a series with one of these names, and change a peak's verdict. Keep who may add a scrape target, or annotate a pod for it, as closed as who may change the cluster.

**At most 166 nodes.** A larger cluster, or one a little smaller whose nodes have long names, gives the blind spot `AnswerCut` on `Q-NALLOC`: its peaks have no node checks and are `Unknown` at best.

**Nodes that take no ordinary pod** (control planes, a tainted pool, a cordoned node, one that is not ready) are not counted on. When a peak needs their room, and node autoscaling shows none for it, it is `Unknown`, since the Coach does not read which pods tolerate a taint. Kube-state-metrics must expose `kube_node_spec_taint` and `kube_node_spec_unschedulable`, and for the sidecars and the pod overhead `kube_pod_init_container_info`, `kube_pod_init_container_resource_requests` and `kube_pod_overhead_*`: keep them if you filter its metrics.

**"A place for 2 of 6 pods".** The cluster has enough free room in all, but in pieces: the Coach put the peak's pods on the nodes one by one, and four found none with their CPU, their memory and a pod slot free. The peak is `Unknown`. Add a node, or let node autoscaling add one and show its bounds (below); smaller requests, or fewer and larger nodes, leave fewer pieces. "Running pods to replace" are those a vertical autoscaler makes larger: the Coach looks for a place for each new one beside the one it replaces, all at once, so a cluster that replaces them one at a time may need less.

**What a place does not say.** The Coach compares CPU, memory and pod slots only. Required anti-affinity, node selectors and affinity, topology spread, host ports and the zones of volumes are not modelled: a peak that is `Ready` may still have pods that one of them keeps `Pending`. The room that DaemonSets take on a new node is not counted either.

**Requests that no metric shows.** Two kinds of pods take room on a node that the Coach does not see, and a peak can then be `Ready` with less room than it says:

- pods whose requests are set for the whole pod (`spec.resources`), which kube-state-metrics does not expose;
- pods with an ordinary init container that asks for more than their other containers together, while it runs.

The Coach accounts for them in the workloads of its own scope, and says so. For the pods of other namespaces it cannot: leave a margin if you use them.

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

A NodePool counts for its `spec.limits` less what it uses, and only when its `Ready` condition is `True`. One without a limit on CPU or memory has no bound the cluster shows: the peak then relies on the cloud, and its verdict is `Unknown`. Set limits that match what you can really get, and set both: a NodePool with only `limits.cpu` gives `Unknown` each time memory is what lacks, and the finding then says `memoryRoom` is `unbounded`.

```yaml
# a Karpenter NodePool
spec:
  limits:
    cpu: "200"
    memory: 800Gi
```

A limit pays for whole nodes, of the size of those you have: 15 cores left are three nodes of 4 cores. Read a limit close to the need with care: it pays for a machine's full capacity, and the Coach divides it by what a node can allocate, which is less, so it may count more nodes than the limit pays for, and say `Ready`. With machines of 4 GiB that have 3.3 allocatable, 20 GiB left pay for five nodes, and the Coach counts six. A limit on anything else than `cpu`, `memory` and `nodes` is not compared, and makes the peaks that need the pool `Unknown`.

### The cluster autoscaler

Nothing to turn on in TakeCare: your Prometheus must scrape the cluster autoscaler's own metrics (`cluster_autoscaler_*`, on its port 8085 by default). Two of its flags change what the Coach can say:

- `--emit-per-nodegroup-metrics` gives each node group's room. Without it, the Coach has one figure for the whole cluster, which nodes outside the groups make too low.
- `--cores-total` and `--memory-total` are the bounds the Coach compares a peak with. At their defaults they bound nothing, and a peak that needs new nodes is `Unknown`.
