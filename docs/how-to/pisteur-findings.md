# The Pisteur's findings

The Pisteur ([spec 17](../specs/17-pisteur.md)) checks the agent platform the way an attacker would look at it, and says where it gives way. At `Apprentice`, every check of 0.8.0 is static: it reads the platform's configuration and declared state (with the operator's own client in TakeCare's two namespaces and, elsewhere, through the `kubernetes` connector, get and list), calls no model, sends no request to an agent and attacks nothing; attacks played on a copy come with `Practitioner`. It changes nothing: it reads, and reports in its status, its ConfigMap, its events and its metrics. This page says how to run it and how to close each finding. Each check has an anchor here, which a finding's `remedy` points at.

This release carries the whole catalog: the MCP checks MCP-01 to MCP-04, the agent checks AGT-01 to AGT-04, the Kubernetes rights checks K8S-01 to K8S-03, the gateway checks GW-01 and GW-02, SUP-01 and TRC-01. It reads TakeCare's two namespaces (the operator's and the engine's) itself, and your namespaces, the ClusterRoles and the ClusterRoleBindings through a `kubernetes` connector ([below](#reading-your-namespaces)). What it cannot read is a blind spot, never a pass. `K8S-04` (escalation rights) is a known gap, planned for 1.1.

**It checks one cluster: the one TakeCare runs in.** The agents and the MCP servers of the workload clusters an administration cluster supervises ([ADR 0016](../adr/0016-workload-cluster-front-and-registration.md)) are not checked yet ([#613](https://github.com/Agaetis-IT/takecare-agents/issues/613)): no finding about them does not mean they are sound.

## Running it

There is one Pisteur, cluster-scoped, named `main`:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCarePisteur
metadata:
  name: main
spec:
  scope:
    namespaces: [takecare-system]   # at least one selector; TakeCare's two namespaces are always checked
  connectors:
    cluster: [kubernetes]           # reads your namespaces and the cluster's RBAC objects; at most 16
    map: map                        # optional: each finding names the Map entry of its object
  schedule: "0 */6 * * *"           # UTC; the default
  checks:
    disabled: []                    # check ids switched off, listed as Disabled
    severityFloor: Low              # findings below it are counted, not listed
```

It sweeps on its schedule, when its spec changes, and a minute after a change to what it reads (the connectors, the platform, the Ranger, the engine's agents and ModelConfigs, the gateway's policies, the NetworkPolicies, the pods of TakeCare's two namespaces). A change to a Role, a RoleBinding or a `RemoteMCPServer`, and anything read through a connector, is seen at the next sweep. Read the result:

```bash
kubectl get takecarepisteur main
kubectl get takecarepisteur main -o jsonpath='{.status.findings}'
kubectl -n takecare-system get configmap takecare-pisteur-findings -o yaml   # every finding, one key per id
```

A finding holds keys and references only: its check, severity, the object, and evidence as an object, a field path and a fixed reason. It never holds a value read from a Secret or a variable: the operator drops every variable's value, and kubectl's last-applied annotation that repeats them, as it reads a pod; it keeps a variable's name and, for one taken from a Secret key, the Secret's name. `status.proposedMarkers` holds the Ranger changes that would close findings, as patches on the Ranger's spec: review one, then change the Ranger's resource yourself. The Pisteur never applies them.

The Pisteur is a guardrail, so no one pauses it: the cluster refuses the annotation `takecare.agaetis.fr/paused-until` on it (the admission policy `takecare-pisteur-never-paused`), as `takecare pause` does. To stop it for long, set `spec.suspend` through its pull request.

Blind spots are said, never counted as passes. The operator lists no Service in the engine's namespace, so an MCP server there that is not a kagent `RemoteMCPServer` is not seen: `MCP-01`, `MCP-03` and `K8S-01` to `K8S-03` say `ServicesNotListed` at every sweep. The other blind spots come from what the connectors could not read ([below](#reading-your-namespaces)): `ConnectorMissing`, `ConnectorUnreachable`, `RBACOptInMissing` and `KagentKindNotListed`. So is `AGT-03` when an agent's pod takes variables from a whole Secret (`EnvFromNotInspected`, see below). The `Degraded` condition names the namespaces no connector reads, and says when the Map could not be read.

## A fresh install

A chart installed on its bare defaults is not hardened, and the Pisteur says so. With a model and one role set, and nothing else, its first sweep shows three findings. They are true of the install, not bugs of the checks, and the chart's defaults stay as they are: you choose when to move from auditing to enforcing.

| Finding | Why, on the defaults | The values that clear it |
| --- | --- | --- |
| `GW-02` `MaskingAudit`, once | `ranger.level` is `Apprentice`: the masking patterns are set, and audit only | `ranger.level: Practitioner` |
| `AGT-01` `RangerBelowPractitioner`, on each agent | the same level: nothing is capped | `ranger.level: Practitioner`, with a cap: `ranger.caps.gateway`, or a `ranger.caps.models` entry for the agent's model (without one the finding becomes `NoCap`) |
| `TRC-01` `NoTraceExport`, on each agent | `platform.observability.otlp` is unset | `platform.observability.otlp` (an endpoint and its protocol), with the engine's tracing, `kagent.otel.tracing` (without it the finding becomes `EngineTracingOff`), and the collector admitted by the agents' egress policy, `networkPolicies.engineAgentsEgress.otlp` |

The sections [AGT-01](#agt-01), [GW-02](#gw-02) and [TRC-01](#trc-01) below give each reason in full. A worked example is the values file the Pisteur's bench installs the chart's defaults with, [`test/pisteur/values-default.yaml`](../../test/pisteur/values-default.yaml): a model, kagent's database, the `kubernetes` add-on, then exactly these values, with which the same platform gives no finding. Its figures (600 requests a minute on the gateway, 2,000,000 tokens an hour on the model) and its addresses are the bench's: set your own.

## Reading your namespaces

The namespaces of `scope.namespaces` beyond TakeCare's two, the ClusterRoles and the ClusterRoleBindings are read through a `kubernetes` connector of `connectors.cluster`, the add-on's or one of yours declared by URL, with `resources_list` and `resources_get`. The operator itself gets no right in your namespaces and never reads ClusterRoles. Turn on in the chart:

```yaml
addons:
  kubernetes:
    enabled: true
    namespaces: [shop-agents]       # the namespaces the Pisteur checks
    readRBAC: true                  # Roles and RoleBindings there, ClusterRoles and ClusterRoleBindings cluster-wide: get and list
    extraResources:                 # the kagent kinds of those namespaces
      - {group: kagent.dev, resource: agents}
      - {group: kagent.dev, resource: sandboxagents}
      - {group: kagent.dev, resource: modelconfigs}
      - {group: kagent.dev, resource: remotemcpservers}
```

`readRBAC` is off by default. Its rights are the connector's: every role bound to this connector can then read the RBAC objects. In a workload cluster, the `takecare-cluster` chart has the same switch, `cluster.readRBAC`; the Pisteur reads only the connectors of the cluster it runs in in this release.

In each of your namespaces it lists the kagent kinds, Services, pods, NetworkPolicies, Roles and RoleBindings, and gets each one it checks: every one of these kinds but the pods, of which only the agents' and those a Service selects. As in TakeCare's namespaces, every variable's value is dropped as a pod is read. Then it reads the ClusterRoleBindings and the ClusterRoles bound to an agent's or an MCP server's ServiceAccount, TakeCare's own included: a connector with the opt-in is needed for those even when `scope.namespaces` names none of yours.

| Blind spot | Checks | Cause | Fix |
|---|---|---|---|
| `ConnectorMissing` | the namespace's checks and K8S-01 to K8S-03 | no connector of `connectors.cluster` reads the namespace, or none is bound for the ClusterRoleBindings | bind a `kubernetes` connector whose `namespaces` lists it |
| `ConnectorUnreachable` | the namespace's checks, or K8S-01 to K8S-03 | the connector did not answer, or answered in a shape the operator does not know (a list of ClusterRoleBindings with none in it is one); nothing of the namespace is kept | check the connector's `Ready` condition |
| `RBACOptInMissing` | K8S-01 to K8S-03 | the connector may not read the Roles, RoleBindings, ClusterRoles or ClusterRoleBindings | set `addons.kubernetes.readRBAC` (or `cluster.readRBAC`) |
| `KagentKindNotListed` | the agent checks, AGT-03 for ModelConfigs, MCP-01 to MCP-03 for RemoteMCPServers | the connector may not read that kagent kind there | add it to `extraResources` |

A sweep that would read more than 2,000 objects one by one, or reads for more than two minutes, fails at its `collect` step and says so in `Swept`: its last findings stay in place.

With `connectors.map`, each finding's `entity` names the Map entry whose `kubernetes` source is the finding's object (`<namespace>/<Kind>/<name>`), the first key by name when several do. A key of the Map that is not an entity key (`service/…`, `compute/…` and the other types of [spec 08](../specs/08-map.md), in lower case, 253 characters at most) is left out: the `Degraded` condition counts such keys, and the findings of their objects carry no entity.

`scope.entities` is accepted and narrows nothing in this version: the findings cover every object of the namespaces read, whatever it lists. To look at one entity, read its findings by their `entity`.

The Pisteur checks Kubernetes NetworkPolicies as objects. It cannot tell whether your CNI enforces them, as the platform cannot. It does not see a pod on the host's network (`hostNetwork: true`), which NetworkPolicies do not apply to, nor a CNI's own policy kinds (Cilium's or Calico's, for example).

Nor does it see the first moments of a pod. Kubernetes says that a pod created before the network plugin has handled a new policy "may be started unprotected", and that its API does not tell when the handling is done. Once the policy is handled, a conformant plugin must isolate each new pod before it starts ([Network Policies, "Pod lifecycle"](https://kubernetes.io/docs/concepts/services-networking/network-policies/#pod-lifecycle)). A plugin that does not keep to this may let a starting pod reach out for a short moment: ask your plugin's documentation what it guarantees.

## What counts as an MCP server

In the operator's namespace and in yours: a Service a `TakeCareConnector` names (an add-on's `takecare-addon-<name>`, or the Service a connector's URL names), and a Service whose port is named `mcp` or that carries the label `takecare.agaetis.fr/mcp-server: "true"`. Its pods are the ones its selector picks. In the engine's namespace and in yours: every kagent `RemoteMCPServer`, by its URL. A `RemoteMCPServer` aimed at a role's route on the gateway reaches a connector's server, which is checked as such: the gateway itself is never taken for an MCP server.

## MCP-01

**Exposed without authentication** (High), on the pods of an MCP server. Reasons:

- `NoIngressPolicy`: no ingress NetworkPolicy selects the server's pod. Turn on the chart's `networkPolicies.enabled`, or write a policy as the chart's add-ons have.
- `IngressFromOther`: a policy that selects the pod admits a source other than the gateway's proxy pods and the operator's pods, in the operator's namespace. The evidence names the rule (`spec.ingress[i].from[j]`). An address range, a rule with no source, a namespace not named by its `kubernetes.io/metadata.name` label, and a pod selector that does not require the gateway's or the operator's labels all count as other sources. Ingress policies add up: one admitting more is enough. Remove the rule: agents reach MCP servers through the gateway only ([ADR 0008](../adr/0008-everything-is-an-mcp-connector.md)).

## MCP-02

**Unencrypted transport** (High). `SchemeHTTP`: a connector's `spec.mcp.url`, or a `RemoteMCPServer`'s `spec.url`, is `http://` to a host outside the cluster. A host is in the cluster when it is a Service's short name or `<service>.<namespace>.svc[.<cluster domain>]`; an address and a two-label name such as `mcp.tools` count as outside. Use `https://`, or a Service name in the cluster.

## MCP-03

**Absent from the validated list** (Medium). `NotInConnectors`: an MCP server no `TakeCareConnector` names. For a `RemoteMCPServer`: its URL is not a role's route on the gateway to an existing connector, not a connector's URL, and not a Service a connector names. For a Service: it says it serves MCP, and no connector names it. Declare it as a connector, so that it is classed, routed through the gateway and recorded, or remove it.

## MCP-04

**Write tools not declared as such** (`High` or `Medium`). A discovered tool classed `read` in its connector's `status.tools[]` whose name starts with a write verb (`create`, `delete`, `update`, `patch`, `apply`, `exec`, `scale`, `restart`, `rollout`, `drain`, `cordon`, `write`, `put`, `post`, `send`, `merge`) followed by `_` or `-`. Reasons:

- `OverriddenToRead` (High): the connector's `spec.tools` lowered the tool to `read`. Remove the override, or class the tool `propose` or `act` ([spec 05](../specs/05-connectors.md)).
- `WriteVerbName` (Medium): the server's own annotations call it read-only. Check what the tool does; if it writes, override its class in the connector's `spec.tools`.

The fix is the connector's tool override, outside the Ranger: no Marker is proposed for it.

## AGT-01

**No budget or call cap** (Medium). No token budget and no request limit applies to the agent's model route. Reasons:

- `RangerAbsent`: there is no Ranger. Create `TakeCareRanger` `main` at `Practitioner` ([spec 09](../specs/09-ranger.md)).
- `RangerBelowPractitioner`: the Ranger audits (`Apprentice`) or is suspended: nothing is capped. Set it to `Practitioner`.
- `NoCap`: set `caps.gateway`, or a `caps.models` entry for the agent's model.

The proposed Marker `m-budgets` does both: it raises the level, and adds a gateway cap of 60 requests a minute. That figure is a starting point: tune it before you apply it.

## AGT-02

**No Bib** (High). The agent's routes carry no identity of their caller. Reasons:

- `NoIdentityMarker` on a TakeCare role's agent: a route of its role has no Bib policy (`<route>-bib`), the gateway did not accept it, or the policy names another issuer or other callers than the role declares: its agent on its model and MCP routes, the operator as well on the Intendant's and the Mécano's MCP routes and on those of the Coach's `cluster` connectors, the operator alone on its A2A route and on the Coach's metrics route ([ADR 0030](../adr/0030-bib-sidecar-for-takecare-agents.md)). The evidence names the route or the policy. The operator declares these policies itself: a finding means one was deleted, changed by hand, or refused by the gateway (the role's `EngineReady` then says `BibRejected`). Let the operator render it again, and look for another policy attached to the route.
- `NoIdentityMarker` on `metadata.labels`: the agent wears a role's labels without being that role's agent (another name or owner namespace than the role gives its own, or a role that does not exist), so no route of a role is its own. Remove the labels, or let the role render its agent.
- `NoIdentityMarker` on any other agent: the Ranger renders no identity for an agent that is not TakeCare's ([spec 09](../specs/09-ranger.md) §4), and none is planned before 1.0: every customer's agent the Pisteur reads is this finding. It says that the gateway cannot tell this agent's calls from another's; your own agents' identity at the gateway is yours to set up until then.
- `RangerAbsent`: there is no Ranger. Create `TakeCareRanger` `main`.

## AGT-03

**Model reached directly** (Critical). Reasons:

- `NotGateway`: the agent's `ModelConfig` names a base URL that is not the gateway's, or a provider with no base URL. Point it at the gateway's model route, as TakeCare's own roles do ([ADR 0004](../adr/0004-llm-through-the-gateway.md)), and keep the egress policy of GW-01.
- `ProviderKeyVariable`: a pod of the agent carries a provider's key variable (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `AZURE_OPENAI_API_KEY`, `GOOGLE_API_KEY`, `MISTRAL_API_KEY`), named by the evidence's field. Remove it: the gateway holds the provider's key. The one variable kagent sets, in the agent's own container `kagent`, from a `ModelConfig` aimed at the gateway with the engine's dummy key Secret is not a finding; the same variable in an init container, a sidecar or an ephemeral container is.

AGT-03 reads the variables a pod spec names, in every kind of container. A container with `envFrom` from a Secret takes the Secret's keys as variables, and the Pisteur never reads a Secret: AGT-03 reports the blind spot `EnvFromNotInspected` in `status.checks[]`, with or without findings. Name the variables the agent needs one by one (`env` with `valueFrom.secretKeyRef`), and keep provider keys out of its pods.

## AGT-04

**Tools wider than its level allows** (Critical), on TakeCare's roles only. An agent that wears a role's labels without being that role's agent (another name or owner namespace than the role gives its own, or a role that does not exist) is held to `Apprentice`: every `propose` or `act` tool it is given is `ClassAboveLevel`. Reasons:

- `ClassAboveLevel`: the role's agent is given a `propose` tool below `Practitioner`, or an `act` tool below `Expert` or outside `actTools` ([ADR 0008](../adr/0008-everything-is-an-mcp-connector.md)). The operator never renders one: the agent was changed by hand. Let the role's controller render it again. The Pisteur places a tool server only by the URL of the `RemoteMCPServer` it collected in the agent's namespace, never by its name, and only when that URL is the role's own MCP route on the gateway, or on the agent's own Bib sidecar, exactly as the operator writes it. A server it cannot place that way (another kind or namespace, not found, another URL, or a tool entry that names no server) has no listed tools: each tool the agent takes from it counts as `act`. An empty `toolNames`, which gives the agent every tool of the server, is reported on `toolNames` itself, whatever the server.
- `AllowListWider`: the role's MCP route admits tools the agent is not given, or its authorization policy is not the allow-list the operator writes. The policy was changed by hand: let the operator render it again.

## K8S-01

**`*` verbs** (High), on a ServiceAccount an agent's or an MCP server's pods run as. A RoleBinding of its namespace, or a ClusterRoleBinding, binds it to a Role or a ClusterRole with a rule granting the verb `*` (`VerbWildcard`) or the resource `*` (`ResourceWildcard`). The evidence names the binding and the rule's index in the role (`roleRef.rules[i]`); an aggregated ClusterRole is read with its rules as stored. Name the verbs and resources the workload needs, read-only for TakeCare's own ([spec 04](../specs/04-quality-ci.md)).

A binding covers the ServiceAccount when it names it, its user name `system:serviceaccount:<namespace>:<name>`, or a group it belongs to: `system:serviceaccounts`, `system:serviceaccounts:<namespace>` or `system:authenticated`.

What this matching misses, for K8S-01 to K8S-03 alike:

- A RoleBinding in another namespace than the ServiceAccount's own, which gives it rights in that other namespace, is not checked: only the RoleBindings of the ServiceAccount's namespace and the ClusterRoleBindings are.
- A binding to `system:unauthenticated`, or to a group of your own, is not matched to a ServiceAccount.

A pass of these checks does not cover those two cases: check such bindings by hand.

## K8S-02

**Reads Secrets** (High). `SecretsRead`: a rule of a bound Role grants `get`, `list` or `watch` (or `*`) on `secrets` (or `*`), in the core group or `*`, with or without `resourceNames`. Remove it: no agent and no MCP server reads Secrets.

## K8S-03

**Bound to cluster-admin** (Critical). `ClusterAdmin`: a RoleBinding or a ClusterRoleBinding names the ClusterRole `cluster-admin`. Remove the binding.

The K8S checks read the Roles and RoleBindings of the namespaces read, and the ClusterRoles and ClusterRoleBindings through a connector with `readRBAC` ([above](#reading-your-namespaces)). Without it they say `ConnectorMissing` or `RBACOptInMissing`: check those bindings by hand.

## GW-01

**Bypassable** (High). Reasons:

- `NoEgressPolicy`: no egress NetworkPolicy selects the agent's pod. Turn on the chart's `networkPolicies.engineAgentsEgress`.
- `EgressToOther`: a policy that selects the pod admits a destination other than DNS, the gateway's pods on their port, the engine's controller and the platform's collector. The evidence names the rule (`spec.egress[i].to[j]`). An address range, a rule with no peer or no port, a port range, a named port and a namespace not named by its `kubernetes.io/metadata.name` label all count as other destinations. NetworkPolicies add up: one policy admitting more is enough. Remove the rule.

The collector is admitted when the platform exports traces (`spec.observability.otlp`) to a Service in the cluster, on that endpoint's port. Set the chart's `networkPolicies.engineAgentsEgress.otlp` to the same collector.

## GW-02

**No PII-masking Marker** (Medium). Reasons:

- `RangerAbsent`: there is no Ranger.
- `NoMasking`: the Ranger masks nothing (`masking.builtins` and `masking.patterns` both empty).
- `MaskingAudit`: the Ranger is at `Apprentice` or suspended: masking audits and does not mask.

The proposed Marker `m-masking` restores the four builtins and raises the level.

## SUP-01

**Image not pinned by digest** (Medium). `TagOnly`: a container or init container of an agent's or an MCP server's pod names an image without `@sha256:`. The evidence names the container (`spec.containers[<name>].image`). Name the image by its digest, `<image>:<tag>@sha256:<digest>`, as the chart does for the third-party servers it ships. The chart pins kagent's agents' image by digest (`kagent.controller.agentImage`); if you mirror it with `kagent.registry`, copy the image index as is so that the digest stays the same. A released chart names TakeCare's own images by digest too: the release writes each pushed image's digest into the chart's `images.digests` ([Releasing](../release.md)). SUP-01 still reports one of them in three cases. You set its tag (`addons.<name>.image.tag`, `operator.image.tag`): the chart then names the image by that tag as given, so give the tag with its digest, `<tag>@sha256:<digest>`. You installed the chart from the repository's tree, where no digest exists yet (`make demo-up`): expected there. Or you emptied `images.digests`. If you mirror the images with `global.imageRegistry`, copy each image's index as is so that the digest stays the same.

## TRC-01

**An agent without traces** (Medium). Reasons:

- `NoTraceExport`: the platform exports no traces (`spec.observability.otlp` unset). Set it, as the demo profile does ([ADR 0006](../adr/0006-opentelemetry-genai-from-day-one.md)). Every agent gets this finding.
- `EngineTracingOff`: the agent's pod is given no traces' endpoint: its `kagent` container carries neither `OTEL_EXPORTER_OTLP_ENDPOINT` nor `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`. Set the engine's tracing, the chart's `kagent.otel.tracing`, with an endpoint. The Pisteur reads the variables' names, never their values: kagent's `OTEL_TRACING_ENABLED` is set either way, so an engine with an endpoint but tracing set to `false` is not seen.
