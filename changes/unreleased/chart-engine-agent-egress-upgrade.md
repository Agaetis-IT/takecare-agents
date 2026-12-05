Upgrade note

- If `kagent.otel.tracing` sends the engine's spans to your collector, set `networkPolicies.engineAgentsEgress.otlp` (`namespace`, `podSelector`, `port`) to your collector's pods before upgrading: the chart refuses to render without it, since the agent pods' new egress NetworkPolicy would drop their spans. A collector outside the cluster is not reachable from the agent pods: run one in the cluster, or turn the policy off with `networkPolicies.engineAgentsEgress.enabled=false`.
