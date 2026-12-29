Added

- `addons.kubernetes.readNodePools` in the `takecare` chart, `cluster.readNodePools` in `takecare-cluster`: off by default, it lets the Kubernetes connector read Karpenter's NodePools (`get`, `list` and `watch` on `nodepools` of `karpenter.sh`, nothing else), for the Coach's node checks (spec 19 §5.5). The connector says so in its new field `spec.kubernetes.readNodePools`, which grants nothing by itself. Turn it on only where Karpenter is installed: without its CRD, the connector is not `Ready`, with the reason `CRDNotInstalled`.
