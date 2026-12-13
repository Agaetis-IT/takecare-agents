Upgrade note

- The upgrade replaces agentgateway's ClusterRoleBinding `agentgateway-write-role-takecare-system` with a RoleBinding of the same name in the release namespace. A Gateway created in another namespace with TakeCare's agentgateway GatewayClass is no longer provisioned; give it a gateway installation of its own.
- A `values.yaml` whose `extraResources` or `namespaces` hold a malformed entry (a list in one string, a wildcard, upper case) fails to render, naming the value: write one entry per resource. Upgrade the `takecare-crds` chart first, as usual: stored connectors keep validating (CRD validation ratcheting), and a change to one must meet the new patterns.
