Fixed

- The Kubernetes add-on is no longer restarted every 5 minutes after a declared resource's CRD is removed: the connector says `ResourcesListable=False`, reason `CRDNotInstalled`.
- A declared resource (`extraResources`, `readNodePools`) that the add-on's server answers with an error is no longer reported as listable: `ResourcesListable=False`, with the new reason `NotListable`, and the connector is not `Ready`. Give the add-on's ServiceAccount the right through the chart, or remove the resource from the values. An error that passes has the same effect until the next check, at least 30 seconds later; an investigation started meanwhile is marked degraded.
- When the API server's discovery of a declared resource cannot be read, the connector says `ResourcesListable=False`, reason `ProbeFailed`, and the rest of its status is still written, the read-only guard's finding included.
