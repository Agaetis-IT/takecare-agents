Added

- The Rope (`rope.enabled`) requires the chart's NetworkPolicies: the chart refuses to render it with `networkPolicies.enabled=false`, since the operator's Rope port trusts the caller headers the gateway sets and only the Rope Gateway's proxy may reach it (ADR 0026 §4). It also requires the bundled agentgateway (`agentgateway.enabled`), and refuses a `rope.backendPort` equal to 8080, 8081 or `operator.metrics.port`.
