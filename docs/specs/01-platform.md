# 01 — `TakeCarePlatform` (core)

| | |
|---|---|
| Status | Proposed |
| Date | 2026-10-16 |
| Related decisions | ADR 0002, 0003, 0004, 0006, 0007, 0008 |

## Purpose

The `TakeCarePlatform` is the **core**: what every role needs, whatever it does. Models, the gateway, and telemetry. Nothing else (ADR 0008): what agents read and where they report are **connectors** (spec 05); how a role is triggered belongs to the role (spec 02 for the Doc).

The platform is the same in production and in the demo. The differences live in the chart values (deployment concerns) and in the connectors that are enabled.

## Resource

Cluster-scoped, exactly one instance, named `main`, **rendered by the chart** from `.Values.platform` (the customer fills `values-prod.yaml`; `values-demo.yaml` is complete). Secrets it references live in the operator namespace, `takecare-system`.

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePlatform
metadata:
  name: main
spec:
  models:
    - name: default
      provider: openai-compatible
      baseURL: https://openrouter.ai/api/v1
      model: google/gemini-3.7-flash
      apiKeySecretRef: { name: takecare-model, key: apiKey }
      pricing: { inputPerMTok: "0.30", cachedInputPerMTok: "0.03", outputPerMTok: "2.50", currency: USD }   # decimal strings, illustrative values

  gateway:
    # Gateway API Gateway served by agentgateway; the chart creates it unless an existing one is referenced.
    gatewayRef: { name: agentgateway-proxy, namespace: takecare-system }

  engine:
    namespace: kagent           # where the engine (kagent today) runs and where the operator writes Agents, ModelConfigs, RemoteMCPServers

  observability:
    metrics:
      prometheusURL: http://prometheus-server.monitoring.svc   # a Prometheus that scrapes the gateway (usage and cost)
    otlp:
      endpoint: http://otel-collector.takecare-system.svc:4317
      protocol: grpc            # grpc | http
    captureContent: false       # ADR 0006: off by default
    samplingPerMille: 1000      # 0 to 1000 (1000 = every trace)
```

## What is required, in production and in the demo

| Block | Production (provided by the customer) | Demo (provided by `values-demo.yaml`) |
|---|---|---|
| Model | **Required**: their provider or their vLLM, and its key | OpenRouter, key from an environment variable |
| Gateway | **Required**: the chart's agentgateway, or theirs | The chart's |
| Engine | **Required**: the chart's kagent, or theirs (`engine.namespace`) | The chart's |
| Prometheus scraping the gateway | **Required for usage and cost**: theirs | The demo Prometheus |
| Telemetry (OTLP) | Recommended: their backend | OpenTelemetry Collector and Jaeger |
| Message content capture | Off | On (fake data; prompts visible in Jaeger) |

Deployment concerns are **chart values**, not API fields, because they are about how TakeCare runs, not what it does:

| Chart value | Purpose | Default (prod) | Demo |
|---|---|---|---|
| `global.egressProxy` (`httpsProxy`, `noProxy`) | Reach the model provider and external MCP servers through a corporate proxy | unset | unset |
| `global.caBundle` (Secret or ConfigMap) | Trust an internal CA for TLS to the provider, MCP servers, Slack | unset | unset |
| `global.imageRegistry`, `global.imagePullSecrets` | Private registry or mirror | ghcr.io | ghcr.io |
| `operator.replicas` | High availability (leader election) | 2 | 1 |
| `networkPolicies.enabled` | Restrict traffic between TakeCare, the gateway, kagent and the MCP servers (ADR 0007 requires it in both profiles) | true | true |
| `networkPolicies.engineAgentsEgress` (`enabled`, `otlp`) | The engine's agent pods (kagent's `app: kagent`) reach DNS, the gateway, the kagent controller (8083) and the collector named by `otlp` only, nothing outside the cluster: an agent cannot bypass the gateway (ADR 0004, 0008). `otlp` is required when `kagent.otel.tracing` has an endpoint, and once set needs both `podSelector` and `port`: the chart refuses to render otherwise | on, no collector | on, the demo collector |
| `prometheusOperator.enabled` | Create a `ServiceMonitor` for the gateway (cost attribution needs its metrics) | auto-detected | false |
| `addons.*` | MCP servers packaged with TakeCare (spec 05) | as chosen by the customer | demo set |

`values-prod.yaml` is a commented template: every value the customer must set is marked `# REQUIRED`.

The network policies have a limit that is the network plugin's, not the chart's: a pod created before the plugin has handled a new policy may start unprotected, and a plugin that is not conformant may let any starting pod reach out for a short moment (Kubernetes documentation, [Network Policies, "Pod lifecycle"](https://kubernetes.io/docs/concepts/services-networking/network-policies/#pod-lifecycle)).

## What the operator generates

| Generated resource | From | Notes |
|---|---|---|
| `AgentgatewayBackend` (`agentgateway.dev/v1alpha1`) `model-<name>`, one per model | `spec.models[]` | An OpenAI-compatible AI backend: host, port and path from `baseURL` (`<path>/chat/completions`, TLS with its SNI over `https`), the model fixed, the provider key read by the gateway from the Secret in its namespace |
| `AgentgatewayModel`s and kagent `ModelConfig`s carrying the platform's label | the previous model wiring | Deleted (retired on upgrade), with the backend of a model no longer declared |
| `AgentgatewayPolicy` for tracing | `spec.observability` | Targets the gateway, `spec.frontend.tracing` to the OTLP endpoint |
| Telemetry settings for kagent and the operator | `spec.observability` | OTLP endpoint, sampling (`samplingPerMille`), content capture flag |

**One model route per role.** The platform renders no route to a model. Each role renders its own: an `HTTPRoute` `/roles/<namespace>/<kind>.<name>/models/<model>` (path prefix, the role's labels and owner, pruned with its MCP routes; since 0.9 the path names the role's namespace, as the MCP paths do, and the route also matches the path of 0.8, `/roles/<kind>.<name>/models/<model>`, until 1.0.0-rc.1, for an agent still on its previous render) to the model's backend, and its own kagent `ModelConfig`, named after its agent, with the OpenAI provider, `baseUrl` = the gateway + that prefix + `/v1` and the dummy key: kagent never sees the provider key (ADR 0004, 0007). A role's model traffic is thus a route of its own, which a gateway policy can target (an `AgentgatewayModel` cannot be one, spec 09 §10). The role's `ModelResolved` adds the engine's `Accepted` on its `ModelConfig`.

The gateway's Service is the one agentgateway creates for the Gateway; the controller finds it by the `gateway.networking.k8s.io/gateway-name` label agentgateway sets rather than assuming a name, and falls back to the Gateway's status addresses. The chart names its Gateway `agentgateway-proxy`.

The chart's Gateway lets routes attach from its own namespace only (its listener's `allowedRoutes.namespaces.from: Same`): every route of ours lives there, since the operator's rights on HTTPRoutes are namespaced to it. A route from another namespace is refused, its status `Accepted=False` with the reason `NotAllowedByListeners`. A customer's agents reach the gateway by an exposure and an identity of their own (spec 09 §8), never by attaching a route to this Gateway. With `gateway.create: false` the Gateway is the customer's: its listener must let the release namespace's routes attach, and should not use `from: All`.

**A second Gateway when the Rope is on** ([ADR 0027](../adr/0027-rope-external-tls-listener.md), spec 16 §5). With `rope.enabled`, the chart adds the Gateway `takecare-rope`, served by the same agentgateway: one HTTPS listener on 443 for the Rope's host only, TLS terminated with the customer's certificate, the Guide's routes only, from the release namespace. It is TakeCare's only endpoint reachable from outside the administration cluster; the Gateway above keeps its listener, Service and NetworkPolicies and is never exposed. The platform's `gatewayRef` still names the internal Gateway: the Rope Gateway carries no model, MCP or engine route. The Rope needs `networkPolicies.enabled` (spec 16 §11).

> **Limitation (PR 3')**: the Gateway must live in the operator namespace, `takecare-system`. The model backends the operator generates sit in the Gateway's namespace and reference the provider key Secret from the same namespace; the operator never copies that Secret elsewhere (it has no right to write Secrets outside its namespace). A `gatewayRef` in another namespace gives `Ready=False`, reason `GatewayOutsideOperatorNamespace`. The engine namespace is likewise fixed at install time (`platform.engine.namespace` must equal the chart's `kagent.namespaceOverride`); another value gives `ModelsReady=False`, reason `EngineNamespaceForbidden`.

## Validation

- Name must be `main` (CEL rule). A second instance is rejected at admission.
- Model names are unique DNS-1123 labels; at least one model; the first is the default.
- `baseURL` and `endpoint` are absolute `http` or `https` URLs.
- Referenced Secrets and keys must exist; a missing one gives `Ready=False` naming the Secret and key, not an error loop.

## Status

```yaml
status:
  observedGeneration: 3
  conditions:
    - type: Ready               # GatewayReady, ModelsReady, ObservabilityReady are True
    - type: GatewayReady
    - type: ModelsReady
    - type: ObservabilityReady
    - type: ProductionReady     # advisory, see below
      status: "False"
      reason: GapsFound
      message: "3 gaps: content capture is on; operator runs 1 replica; gateway metrics are not scraped (cost unknown)"
  productionGaps:
    - { id: content-capture-on, detail: "observability.captureContent is true" }
    - { id: single-replica, detail: "operator.replicas is 1" }
    - { id: gateway-metrics-not-scraped, detail: "no scrape of agentgateway metrics found; usage and cost will be unknown" }
  models:
    - name: default
      route: model-default        # the model's backend; each role routes to it
```

**Addresses in a status.** A condition, an event or a log names a server (the metrics server, the OTLP endpoint, a connector's MCP server) by its scheme, host and path. A user, a password, a query and a fragment are never shown, and an address that can be read in two ways is not shown at all. The path is shown as it is: put no credential in the path of `prometheusURL`, of the OTLP endpoint or of a connector's `url`.

### `ProductionReady`

`Ready` says the platform works. `ProductionReady` says what is missing for a real production, without blocking anything. The operator never knows whether it runs a demo; it only reports gaps. Checks in milestone 1:

| Gap id | Detected when |
|---|---|
| `no-telemetry-export` | no OTLP endpoint |
| `content-capture-on` | `captureContent: true` |
| `single-replica` | the operator Deployment has 1 replica |
| `gateway-metrics-not-scraped` | no `observability.metrics.prometheusURL`, or that Prometheus is unreachable, or it has no `up` series for the platform's Gateway (labels `namespace` and `gateway_networking_k8s_io_gateway_name`, which the demo relabeling and agentgateway's PodMonitor set), or its last answer is older than 3 minutes. The query runs outside the reconciliation, every 60 s with a 5 s timeout; the detail says which of the three it is |
| `no-network-policies` | no NetworkPolicy of TakeCare's in the engine namespace. Presence, not enforcement: whether the CNI applies them is not checked |
| `role-without-report` | a role at the `Practitioner` level has no `report` connector (spec 02; implemented with the Doc, PR 4) |
| `connector-not-ready` | any bound connector is not `Ready` (spec 05; implemented with the connectors, PR 3b) |
| `report-log-enabled` | a `report` connector uses the `log` adapter: diagnoses and digests go to the server's log, not to people (demo only) |
| `gateway-accepts-foreign-routes` | the platform's Gateway, once `Accepted` and `Programmed`, has its listener `http` (the one every role's route attaches to) with `allowedRoutes.namespaces.from: All`, so an HTTPRoute created in any namespace is served through it. Read from the Gateway as it is, whoever created it: the chart's own Gateway (`from: Same`) never raises it, but raises it if edited to `All`. An absent `allowedRoutes` means `Same`. A `Selector` is the customer's choice of namespaces and is not reported. |
| `connector-credential-in-clear-text` | a connector by `url` with `headersFrom` and an `http://` URL: its credential crosses the network in clear text between the gateway and the MCP server. Computed from the connector's spec alone, no Secret read; the detail lists the connectors by name, sorted, never a header's name or value. |

In the demo, `ProductionReady` stays `False` with its list: useful in a meeting or at the start of a pilot to show the path to production.

### `BibReady`

`BibReady` reports the cluster's service-account issuer and its keys (JWKS), which the Bib policies of TakeCare's agents render (ADR 0030, decision 4; spec 16 §17.1). The operator reads `/.well-known/openid-configuration` and `/openid/v1/jwks` from the API server with its own identity, through Kubernetes' default `system:service-account-issuer-discovery` binding: at start, then every 5 minutes. It keeps the last keys read whole.

| Status | Reason | When |
|---|---|---|
| `True` | `Ready` | the issuer and its keys were read at the last attempt; the message names the issuer and the time |
| `False` | `IssuerUnknown` | no read has succeeded yet: every Bib policy renders `Require: false` and refuses all calls |
| `False` | `DiscoveryUnreadable` | the last read failed: the message names the document and the HTTP status (never its body), and says the keys of the last good read are kept |

`BibReady` does not gate `Ready`, since the routes keep working on the kept keys. Each change of its status or reason emits one event, `Normal` when it turns `True` and `Warning` otherwise.

## Behaviour

- Changes are picked up by roles and connectors without restart; their controllers watch the platform.
- Deleting the platform suspends every role (`Ready=False`, reason `PlatformMissing`); nothing else is deleted.

## Acceptance criteria

1. With the chart installed and the example values, the platform reaches `Ready=True` within 60 s, with one model backend per model, and a tracing `AgentgatewayPolicy`; a Doc gets its own model route and `ModelConfig`.
2. A request through a role's model route with a dummy key reaches the provider of `status.models[0].route` (checked against the fake provider in CI: the Doc's runs).
3. A second `TakeCarePlatform`, or one not named `main`, is rejected at admission.
4. Removing the provider key Secret flips `ModelsReady` and `Ready` to `False`, naming the missing Secret; restoring it brings `Ready=True` back without manual action.
5. No generated resource contains a provider key in clear text outside a `Secret`; each role's kagent `ModelConfig` holds only the dummy key.
6. With `values-demo.yaml`, `ProductionReady` is `False` and lists at least `content-capture-on` and `single-replica` (`gateway-metrics-not-scraped` is transient there: the demo Prometheus scrapes the gateway; NetworkPolicies are on in the demo since ADR 0007); with a complete `values-prod.yaml` and the gateway scraped, it is `True`.
7. envtest covers: validation rules, generated resources for one and two models, condition transitions on missing Secrets, each `ProductionReady` check.
