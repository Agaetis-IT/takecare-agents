Upgrade note

- In the engine namespace, the objects named `takecare-coach-*` (the kagent `Agent`s and the kinds kagent keys like them, `ModelConfig`s and `RemoteMCPServer`s, and the ConfigMaps of the agents' instructions, `takecare-coach-*-instructions`) are now reserved to the operator, as the other roles' prefixes are: a create or a change of one by anyone else is refused, cluster administrators and GitOps tools included, so an Argo CD or Flux application that holds one fails to sync. Deleting one stays allowed. Move such objects out of your GitOps sources before upgrading.
- Every role's `spec.contentTools` entry is now at most 128 characters, MCP's longest tool name. Shorten any longer entry before upgrading: the API server may refuse a later change of a role stored with one.
