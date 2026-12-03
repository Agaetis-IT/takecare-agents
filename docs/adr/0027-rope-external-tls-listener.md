# ADR 0027 — The Rope is exposed on a Gateway of its own, with one external TLS listener for the Rope's host only

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-03 |
| Relates to | ADR 0001, ADR 0002, ADR 0008, ADR 0009, ADR 0011, ADR 0016, ADR 0023, ADR 0026; specs 01, 09 (§4, §7, §8), 16 |

## Context

Everything in TakeCare reaches the gateway from inside the administration cluster (ADR 0011): the operator, the engine and its agents, the connectors. The chart's one Gateway has one plain HTTP listener, takes routes from the release namespace only, and is reachable only through NetworkPolicies. Spec 09 §8 named the missing piece, "an exposure of the gateway outside the administration cluster (TLS) and an identity per external agent", as a row of its own: X1.

The Guide's lead-climber mode (spec 16) needs a part of X1 now: the teams' assistants run outside the administration cluster (on the teams' laptops, in their own clusters, at third parties) and must reach the Rope. Their identity is ADR 0026. This ADR is the network path.

Facts that bound the answer:

- agentgateway 1.7.0 runs one proxy per Gateway and generates its Service from the Gateway's listeners; the Service is shaped per Gateway through `AgentgatewayParameters` (its `service` overlay), referenced from the Gateway's infrastructure. A Service exposed outside the cluster publishes every port of its Gateway's listeners.
- The internal Gateway carries the model routes (the provider key is behind them, ADR 0004), the MCP routes to the connectors and the engine's A2A routes. Their protection is the network: the routes identify agents by path (ADR 0008).
- A2A 1.0 §7.1 requires encrypted transport in production.
- A `traffic` policy (the Bib's JWT check, authorization, limits) can target a Gateway, a ListenerSet or an HTTPRoute (agentgateway 1.7.0); `frontend` policies target a Gateway only.
- ADR 0023 records the product owner's rule "no publicly exposed TakeCare application, no authentication of our own", and rejects Slack buttons because a TakeCare component would act for a person.
- ADR 0016 already exposes one endpoint per workload cluster, as a LoadBalancer or behind the customer's ingress in TLS passthrough, with the customer's certificates.

## Decision

1. **The Rope has a Gateway of its own**, `takecare-rope`, created by the chart when `rope.enabled` is set (off by default). It has one listener: `HTTPS` on 443, its `hostname` the Rope's host from the chart's values, TLS terminated with the customer's certificate from a Secret the chart names and never generates (cert-manager is the documented way). No plain HTTP listener, no other hostname.

2. **Only the Rope's routes attach to it.** It takes HTTPRoutes from the release namespace only, and the operator renders exactly one route per Guide with a Rope (`/rope/<guide>/`) whose parent is this Gateway, to the operator's Rope Service. No other route of TakeCare names it: a render test fails on any other parent reference to it, and the Guide's controller reports a foreign route attached to it as a condition. The model, MCP and engine routes stay on the internal Gateway, unreachable through this one.

3. **The internal Gateway is not exposed.** Its listener, its Service and its NetworkPolicies do not change. A request through the Rope Gateway never reaches a route of the internal Gateway: the Rope's backend is the operator, which calls the Guide's agent through the internal Gateway like any role.

4. **The exposure is the customer's choice of two**, as for the workload-cluster front (ADR 0016): the Rope Gateway's Service of type `LoadBalancer` through `AgentgatewayParameters`, or `ClusterIP` behind the customer's ingress in TLS passthrough. The chart documents both; it creates no Ingress.

5. **The Rope's backend accepts the Rope Gateway only.** The operator serves the Rope on a port of its own, separate from its alert intake and its metrics; a NetworkPolicy admits only the Rope Gateway's proxy pods to that port.

6. **The Ranger covers the Rope Gateway too.** Its journal Marker (with the caller in each line) and its gateway request limit target this Gateway as well as the internal one; its model Markers do not apply, since no model route is on it. The Bib's check is the route's own (ADR 0026), at every level of the Ranger.

7. **Nothing else of X1 is opened.** The customer's own agents' model and MCP calls through the gateway (spec 09 §8) stay out; opening them later is a new listener or a new Gateway under a new ADR, with the same rules: TLS, one host, only its routes, an identity checked on every call.

## Consequences

- This is TakeCare's first publicly reachable endpoint, and it fits ADR 0023's rule: the Rope is an A2A API for the teams' assistants, not a web application for people; it holds no login of its own, since the caller's identity is the customer's identity provider (ADR 0026); it performs no write for anyone, only an answer; and the exposure is the one the product owner decided as D9 (spec 16).

- One more proxy Deployment and Service when the Rope is on (agentgateway's proxy per Gateway); nothing when it is off, so the demo and existing installations are unchanged.
- A new qualification criterion when the Rope is on: the administration cluster accepts one inbound TLS endpoint for the Rope's host, the customer issues its certificate and publishes its DNS name, and the gateway reaches the customer's JWKS URL.
- The chart smoke proves the isolation on k3d: through the Rope Gateway, the Rope's route answers behind the Bib, and the internal Gateway's model, MCP and A2A paths answer 404 (spec 16 §14).
- Specs change: spec 01 (a second Gateway when the Rope is on), spec 09 (§4 and §7: the journal and the gateway request limit also target the Rope Gateway; §8: the Rope's host is the first and only part of X1 opened), spec 16 (§5, §11).

## Rejected alternatives

- **A second listener on the internal Gateway.** One proxy and one Service would then publish the internal listener's port with the Rope's: exposing the Service exposes the model, MCP and A2A routes, whose only protection is the network.
- **In-cluster callers only** (D9's option b). Simple, nothing exposed, but the teams' assistants run outside the administration cluster: the lead-climber mode would reach almost none of them.
- **The operator's Rope endpoint exposed directly**, without a gateway. The Bib's check, the per-caller limits and the journal would move into our code, which ADR 0008 and ADR 0026 put in the gateway: one enforcement point.
- **A reverse tunnel from the teams' side.** A component and a trust model of its own, outside the pinned building blocks, as for workload clusters (ADR 0016).
- **An Ingress created by the chart.** The customer's ingress controller, class and annotations are theirs; TLS passthrough to the Rope Gateway is documented instead.
