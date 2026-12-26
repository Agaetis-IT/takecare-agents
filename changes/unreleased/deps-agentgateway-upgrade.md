Upgrade note

- agentgateway v1.8 has no `agentgatewayModels.enabled` setting any more: its `AgentgatewayModel` API is always on. The chart no longer sets it, and a value you set under `agentgateway.agentgatewayModels` does nothing. TakeCare's Gateways take `HTTPRoute`s only, so no `AgentgatewayModel` attaches to them.
- agentgateway v1.8 logs a request refused by a policy with a precise `reason` (`Authorization`, `ExtAuth`, …) where v1.7 wrote `DirectResponse`: update your own alerts and dashboards that filter on `DirectResponse`. TakeCare's dashboards and alerts read `Guardrail` and `RateLimit`, which do not change.
