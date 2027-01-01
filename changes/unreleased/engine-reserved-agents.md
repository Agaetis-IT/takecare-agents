Changed

- The admission policy `takecare-engine-reserved-names` keeps every object of a role's agent in the engine namespace to the operator, at every kagent API version and for a name generated from a role's prefix: the `Agent`, `SandboxAgent` and `AgentHarness` and the instructions' ConfigMap, beside the `ModelConfig`s and `RemoteMCPServer`s it judged. It no longer refuses the garbage collector's removal of finalizers from an object being deleted.
