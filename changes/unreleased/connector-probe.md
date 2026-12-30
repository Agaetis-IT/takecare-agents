Fixed

- The Kubernetes add-on is no longer restarted every 5 minutes after a declared resource's CRD is removed: the operator reads the API server's discovery again first, and the connector says `ResourcesListable=False`, reason `CRDNotInstalled`.
- A declared resource (`extraResources`, `readNodePools`) that the add-on's server answers with an error is no longer reported as listable: `ResourcesListable=False`, with the new reason `NotListable`, and the connector is not `Ready`. A list that the add-on's ServiceAccount may not make is one: give it the right through the chart, or remove the resource from the values.
