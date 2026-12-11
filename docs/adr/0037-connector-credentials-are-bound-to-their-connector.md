# ADR 0037 — Connector credentials are bound to their connector

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-11 |
| Relates to | ADR 0001, ADR 0004, ADR 0008, ADR 0016 (§5), ADR 0036; specs 01, 02 (§1), 05 |

## Context

A connector by `url` names its headers' Secrets in `spec.mcp.headersFrom` (spec 05). Two parties read those Secrets by name, in the connector's namespace, which is the operator's: the operator, for discovery and for its own calls (report, Map, Pisteur), and the gateway, through the credentials of the backend the operator renders (`policies.auth.credentials`). In agentgateway v1.7.0, a credential's `secretRef` is a local reference (a name, a key, an optional group and kind, no namespace): the gateway reads it in the backend's namespace.

The operator's namespace also holds the platform's own Secrets: the models' provider keys (ADR 0004), the alert intake's token, the add-ons' tokens (Slack, the Map's Git, the forges' write tokens, the version watch), the CA bundle, the workload clusters' TLS material. Until now, any Secret of that namespace named in `headersFrom` was read and sent to the connector's server, whatever it held. Writing a `TakeCareConnector` was therefore as strong as reading every Secret of the operator's namespace, which nothing in spec 05 said, and which is not what a person granting that write expects.

Two more gaps sit next to it:

- `headersFrom` was accepted over plain `http`, where the header crosses the network in clear text; spec 01's `connector-credential-in-clear-text` gap only reported it.
- A cluster connector's `cluster.alertTokenSecretRef` (ADR 0016 §5) could name any Secret, the intake's own token included, and a token value held by two candidates made the intake refuse that value for every source: a new connector could stop an existing cluster's alerts, or the operator's own.

## Decision

1. **A header's Secret is bound to its connector.** The operator reads a `headersFrom` Secret only when it carries the label `takecare.agaetis.fr/connector-credential` set to the connector's name. Labelling a Secret needs the right to change it, and the API returns a Secret's content to whoever changes it: the label gives nobody a value they could not already obtain. Writing a connector alone no longer gives anyone the value of a Secret that is not labelled for it. A Secret labelled for a connector goes wherever that connector's `url` points: whoever can write that connector, or create one under the same name, still decides where it is sent. Until connector hosts are limited (a separate change), writing a `TakeCareConnector` stays a privileged right, to be granted like the right to write Secrets in the operator's namespace.
2. **The platform's own Secrets are never a header.** Even with the label, a Secret is refused when it is one of the platform's. That set is derived at every check from the cluster and never kept. It holds:
   - the intake's token (its default name, and the one the operator's `--alerts-token-secret` flag names);
   - every model's provider key on the `TakeCarePlatform`;
   - every Secret a Deployment of the namespace mounts or reads (volumes, projected volumes, environment, image pull Secrets: the add-ons' tokens, the gateway's, the CA bundle);
   - the TLS material the namespace's Gateways name (a listener's `certificateRefs`, the backend client certificate): the Rope's certificate, which the gateway's controller reads and no Deployment mounts;
   - every Secret a connector names other than as a header (a propose token, a cluster's TLS material, an alert token).

   A Secret whose type is not `Opaque` is refused too, with the label or not: TLS keys (`kubernetes.io/tls`), service account tokens, Helm release Secrets, registry credentials. The Bib holds no Secret here: its sidecar's configuration is in its container arguments (ADR 0034) and its token is the agent's projected service account token, in the engine's namespace. The set is a second check, not a complete one: an `Opaque` Secret used only by another kind of workload (a StatefulSet, a Job, a bare Pod) is outside it, and the label alone protects it.
3. **A refused Secret leaves no trace of its value and no backend.** The connector is `Reachable=False`, `BackendAccepted=False` and `Ready=False`, reason `SecretNotAllowed`, with a message naming the Secret and the label to set, never a value; its gateway backend is deleted, since the gateway would read the Secret itself. The operator's other calls through the connector (report, Map, Pisteur) apply the same check and fail with the same message. A Warning event says it once.
4. **A credential needs `https`.** The API refuses `headersFrom` with a URL that is not `https://`. A connector stored before the rule keeps raising spec 01's `connector-credential-in-clear-text` gap, and the operator refuses its headers at run time like a refused Secret (decision 3): nothing is sent in clear text.
5. **An alert token is the cluster's own.** A cluster connector's `alertTokenSecretRef` is refused when it names one of the platform's Secrets (decision 2; another connector's alert token is judged by value, below), a Secret a connector names in `headersFrom`, or a Secret labelled for a connector: a header's value goes to that connector's server and never also identifies a cluster. It is refused too when its value is the intake's own token or an older connector's (by creation time, then name). The first holder keeps the value: a newer connector never takes alerts away from an existing cluster or from the operator. The refused connector is `Ready=False`, reason `AlertTokenNotAllowed`, with a Warning event; the intake and the connector controller apply one rule, from one function.

## Consequences

- **Two rights are privileged in the operator's namespace**: writing a `TakeCareConnector`, and writing Secrets (labels included). Whoever holds the first decides where a labelled Secret is sent (decision 1); grant it like the second.
- **Upgrade.** Every url connector with `headersFrom` needs the label on its Secrets; set it before the upgrade, which the older version ignores (`kubectl -n <release namespace> label secret <name> takecare.agaetis.fr/connector-credential=<connector>`). Until then the connector is not Ready and has no backend. A url connector with `headersFrom` over `http` is not Ready either, and must move to `https` before any change to its spec is accepted. A cluster connector whose alert token is a platform Secret or a header credential, or holds a value the intake or an older connector holds, is not Ready after the upgrade, and its cluster is no longer read until it gets a token of its own.
- The deny set follows the cluster: an add-on enabled later, a model added or a Gateway's certificate changed is in it at once, since the operator checks its connectors again when the platform, a Deployment's Secrets or a Gateway change, with no configuration to keep in step. A Secret another connector starts naming is seen at the next check of the connector that sends it, its discovery interval at the latest.
- The intake no longer answers 401 to every source when two connectors share a value: the oldest keeps it.
- The generated RBAC is unchanged: the operator already reads Secrets, Deployments, Gateways, connectors and the platform in its namespace.
- Not covered here, and left to their own changes: limiting which hosts a connector's `url` may name, and narrowing the operator's and the gateway's own rights on Secrets.

## Rejected alternatives

- **A fixed list of platform Secret names in the operator**: the add-ons' Secrets are the chart user's choice (`existingSecret`, `tokenSecret`), and a list drifts from the chart; derived from the Deployments, the set cannot.
- **Only the deny set, no label**: a Secret the platform does not use (another team's token in the same namespace) would still be readable by whoever writes a connector.
- **An admission policy requiring the label**: it would see the connector, not the Secret's labels at the time of each call, and a label removed later would go unnoticed; the operator checks at every read.
- **Keeping the intake's refusal of a shared value for every source**: it lets any new connector stop an existing cluster's alerts; the first holder keeping the value has the same safety for the newer one and none of the harm.
