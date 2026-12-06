Security

- The chart closes the engine's agent pods' egress: a NetworkPolicy, `takecare-engine-agents-egress`, lets them reach DNS, the gateway, the kagent controller and the OpenTelemetry Collector only, so an agent can no longer open a connection that bypasses the gateway (ADR 0004, ADR 0008). On by default in both profiles (`networkPolicies.engineAgentsEgress.enabled`).
