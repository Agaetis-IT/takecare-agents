# The Pisteur's findings

The Pisteur ([spec 17](../specs/17-pisteur.md)) checks the agent platform the way an attacker would look at it, and says where it gives way. At `Apprentice` it calls no model and changes nothing: it reads, and reports in its status, its ConfigMap, its events and its metrics. This page says how to run it and how to close each finding. Each check has an anchor here, which a finding's `remedy` points at.

This release carries the agent and gateway checks: AGT-01 to AGT-04, GW-01 and GW-02. The MCP, Kubernetes rights, supply chain and trace checks follow; until then `status.checks[]` lists them as `NotImplemented`, never as passed. `K8S-04` (escalation rights) is a known gap, planned for 1.1.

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
  schedule: "0 */6 * * *"           # UTC; the default
  checks:
    disabled: []                    # check ids switched off, listed as Disabled
    severityFloor: Low              # findings below it are counted, not listed
```

It sweeps on its schedule, when its spec changes, and a minute after a change to what it reads (the connectors, the platform, the Ranger, the engine's agents and ModelConfigs, the gateway's policies, the NetworkPolicies, the agents' pods). Read the result:

```bash
kubectl get takecarepisteur main
kubectl get takecarepisteur main -o jsonpath='{.status.findings}'
kubectl -n takecare-system get configmap takecare-pisteur-findings -o yaml   # every finding, one key per id
```

A finding holds keys and references only: its check, severity, the object, and evidence as an object, a field path and a fixed reason. It never holds a value read from a Secret or a variable: the operator drops every variable's value, and kubectl's last-applied annotation that repeats them, as it reads a pod; it keeps a variable's name and, for one taken from a Secret key, the Secret's name. `status.proposedMarkers` holds the Ranger changes that would close findings, as patches on the Ranger's spec: review one, then change the Ranger's resource yourself. The Pisteur never applies them.

Blind spots are said, never counted as passes: `AGT-02` is one (`BibNotAvailable`) until TakeCare's agents carry a Bib. A namespace of the scope beyond TakeCare's is one too (`ConnectorMissing`): it is not read through a `kubernetes` connector yet. So is `AGT-03` when an agent's pod takes variables from a whole Secret (`EnvFromNotInspected`, see below). The `Degraded` condition names the namespaces.

The Pisteur checks Kubernetes NetworkPolicies as objects. It cannot tell whether your CNI enforces them, as the platform cannot. It does not see a pod on the host's network (`hostNetwork: true`), which NetworkPolicies do not apply to, nor a CNI's own policy kinds (Cilium's or Calico's, for example).

## AGT-01

**No budget or call cap** (Medium). No token budget and no request limit applies to the agent's model route. Reasons:

- `RangerAbsent`: there is no Ranger. Create `TakeCareRanger` `main` at `Practitioner` ([spec 09](../specs/09-ranger.md)).
- `RangerBelowPractitioner`: the Ranger audits (`Apprentice`) or is suspended: nothing is capped. Set it to `Practitioner`.
- `NoCap`: set `caps.gateway`, or a `caps.models` entry for the agent's model.

The proposed Marker `m-budgets` does both: it raises the level, and adds a gateway cap of 60 requests a minute. That figure is a starting point: tune it before you apply it.

## AGT-02

**No Bib** (High). The agent's routes carry no Identity Marker. Until TakeCare's agents carry a Bib, this check is a blind spot, never a finding.

## AGT-03

**Model reached directly** (Critical). Reasons:

- `NotGateway`: the agent's `ModelConfig` names a base URL that is not the gateway's, or a provider with no base URL. Point it at the gateway's model route, as TakeCare's own roles do ([ADR 0004](../adr/0004-llm-through-the-gateway.md)), and keep the egress policy of GW-01.
- `ProviderKeyVariable`: a pod of the agent carries a provider's key variable (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `AZURE_OPENAI_API_KEY`, `GOOGLE_API_KEY`, `MISTRAL_API_KEY`), named by the evidence's field. Remove it: the gateway holds the provider's key. The one variable kagent sets, in the agent's own container `kagent`, from a `ModelConfig` aimed at the gateway with the engine's dummy key Secret is not a finding; the same variable in an init container, a sidecar or an ephemeral container is.

AGT-03 reads the variables a pod spec names, in every kind of container. A container with `envFrom` from a Secret takes the Secret's keys as variables, and the Pisteur never reads a Secret: AGT-03 reports the blind spot `EnvFromNotInspected` in `status.checks[]`, with or without findings. Name the variables the agent needs one by one (`env` with `valueFrom.secretKeyRef`), and keep provider keys out of its pods.

## AGT-04

**Tools wider than its level allows** (Critical), on TakeCare's roles only. Reasons:

- `ClassAboveLevel`: the role's agent is given a `propose` tool below `Practitioner`, or an `act` tool below `Expert` or outside `actTools` ([ADR 0008](../adr/0008-everything-is-an-mcp-connector.md)). The operator never renders one: the agent was changed by hand. Let the role's controller render it again.
- `AllowListWider`: the role's MCP route admits tools the agent is not given, or its authorization policy is not the allow-list the operator writes. The policy was changed by hand: let the operator render it again.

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
