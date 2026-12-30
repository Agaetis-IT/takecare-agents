# Architecture Decision Records

One decision per file, numbered, never rewritten: a decision that changes gives a new ADR that supersedes the old one (status "Superseded by ADR NNNN").

| # | Decision | Status |
|---|---|---|
| [0001](0001-kubernetes-operator-in-go.md) | A Kubernetes operator in Go, deliberately "thin" | Accepted |
| [0002](0002-dependencies-installed-by-the-chart.md) | Third-party building blocks are installed by the chart, configured by the operator | Accepted |
| [0003](0003-api-naming-versioning-language.md) | TakeCare API: group, naming, versioning and language | Superseded by 0013 for the level values |
| [0004](0004-llm-through-the-gateway.md) | LLM: OpenAI-compatible, always through the gateway | Accepted |
| [0005](0005-doc-engine-holmesgpt.md) | The Doc's investigation engine is HolmesGPT | Superseded by 0007 |
| [0006](0006-opentelemetry-genai-from-day-one.md) | OpenTelemetry with the GenAI semantic conventions, from day one | Accepted |
| [0007](0007-agent-engine-kagent.md) | The agent engine is kagent (0.10.3, `python` runtime), confirmed by spike 001 | Accepted |
| [0008](0008-everything-is-an-mcp-connector.md) | Everything an agent touches is an MCP connector, behind the gateway | Accepted |
| [0009](0009-agents-talk-over-a2a.md) | Agents talk over A2A; hand-offs are published findings | Accepted |
| [0010](0010-kagent-1-0-line.md) | The agent engine targets the kagent 1.0 line, pinned at v1.0.0-alpha14 | Proposed |
| [0011](0011-separate-administration-cluster.md) | TakeCare runs on a separate administration cluster; connectors stay with the data | Accepted |
| [0012](0012-public-repository-of-record.md) | The public repository is the source of truth; a private workspace holds what does not ship | Accepted |
| [0013](0013-level-names-apprentice-practitioner-expert.md) | The levels are Apprentice, Practitioner and Expert, in the API too | Accepted |
| [0014](0014-ready-when-the-ground-is-covered.md) | A role is ready when its ground is covered, not when mandatory access types are bound | Accepted |
| [0015](0015-map-connector-and-alert-format.md) | The Map is a connector; alerts are one internal format keyed by Map entity | Accepted |
| [0016](0016-workload-cluster-front-and-registration.md) | A workload cluster is read through its own mTLS front and registered as a cluster connector by URL | Accepted |
| [0017](0017-embedded-observability-stack.md) | An observability stack ships with TakeCare and watches TakeCare only | Accepted |
| [0018](0018-grounds-beyond-kubernetes.md) | Grounds beyond Kubernetes: coverage by access type, alerts resolved by source, the Talkie | Accepted |
| [0019](0019-bag-packed-from-git.md) | An agent's Bag is packed from Git, at configuration time | Accepted |
| [0020](0020-guard-content-patterns-are-ours.md) | The content patterns of the Ranger's guards are ours; the gateway is the engine | Accepted |
| [0021](0021-connectors-for-grounds-without-kubernetes.md) | On a ground without Kubernetes, the connector runs in the administration cluster; an azure reach is a list of subscriptions and resource groups | Accepted |
| [0022](0022-kine-watches-investigations.md) | The Kiné watches the Doc's investigations; findings wait for the Mécano | Accepted |
| [0023](0023-human-actions.md) | A human action is a Kubernetes write the person makes with their own identity | Accepted |
| [0024](0024-judge-engine.md) | The Psy's judge is our own Go code calling the model through the gateway; agentevals stays out of the product | Accepted |
| [0025](0025-demo-grafana-interim.md) | The demo's Grafana is interim; its dashboards are the ones the embedded stack will load | Proposed |
| [0026](0026-bib-customer-oidc-jwt.md) | The Bib of a caller is the customer's OIDC JWT, checked by the gateway at every call (the rule of its decision 3 amended by ADR 0030; its decision 1 amended for the training ground by ADR 0042) | Accepted |
| [0027](0027-rope-external-tls-listener.md) | The Rope is exposed on a Gateway of its own, with one external TLS listener for the Rope's host only | Accepted |
| [0028](0028-pisteur-role.md) | The Pisteur is a guardrail role that tests the agents' security, model-free at Apprentice and only ever on a copy | Accepted |
| [0029](0029-equipment-list-kind-and-tool-set-digest.md) | The equipment list is a kind of its own, and an MCP server is pinned by the digest of its tool set (amends ADR 0019) | Accepted |
| [0030](0030-bib-sidecar-for-takecare-agents.md) | The Bib of TakeCare's own agents is a projected ServiceAccount token, presented by an agentgateway sidecar and checked by the gateway at every call (amends ADR 0026) | Accepted |
| [0031](0031-coach-role.md) | The Coach is an agent role whose numbers come from a deterministic collector reading Prometheus in place, Apprentice first, with no recording rules in 1.0 (amends ADR 0017) | Accepted |
| [0032](0032-nutri-role.md) | The Nutri weighs Kubernetes waste from the cluster's metrics, priced by OpenCost, with figures the operator computes, Apprentice first; the cloud bill waits for 1.x (decisions 5 and 6 amended by ADR 0043) | Accepted |
| [0033](0033-psy-judge-call-from-the-operator.md) | The `TakeCarePsy` kind's judge call is made by the operator, through the gateway and the judge library: a narrow exception to ADR 0001 (amends ADR 0030's decision 5, reads ADR 0006 item 4) | Accepted |
| [0034](0034-bib-sidecar-configuration-in-container-args.md) | The Bib sidecar's configuration is carried inline in its container arguments, not in a ConfigMap (amends ADR 0030's decisions 2 and 9) | Accepted |
| [0035](0035-coach-vertical-and-node-autoscaling.md) | The Coach models vertical autoscaling in 1.0, and reads node autoscaling's bounds, pods per node and pod addresses where the cluster shows them (amends ADR 0031 decisions 4 and 7, and ADR 0032 decision 7's copy of the floor contract) | Accepted |
| [0036](0036-a-roles-namespace-is-its-boundary.md) | A role's namespace is its boundary: every reference between TakeCare objects resolves in the holder's namespace, and 1.0 serves the operator's namespace only | Accepted |
| [0037](0037-connector-credentials-are-bound-to-their-connector.md) | Connector credentials are bound to their connector: a header's Secret carries the connector's label and is never one of the platform's own, `headersFrom` needs `https`, and a cluster's alert token is its own | Accepted |
| [0038](0038-third-party-rights-the-pins-cannot-narrow.md) | The third-party charts' rights are frozen by a golden test; agentgateway deploys in the release namespace only, and the rights the pinned versions cannot narrow (agentgateway's cluster-wide reads and its writes that deploy nothing, kagent's wildcards in its namespace, the demo's monitoring reads) are accepted as stated | Accepted |
| [0039](0039-every-guardrail-kind-is-never-paused.md) | Every guardrail kind gets its own never-paused admission policy, named after its role, with the guards that count them in the same pull request; a test keeps every role kind either pausable or never paused | Accepted |
| [0040](0040-pisteur-vulnerability-management.md) | The Pisteur manages vulnerabilities: it watches the advisories against the agent platform's components by exact package identity, triages them by KEV and EPSS, routes each one by code from the Map, and never fixes (amends ADR 0028) | Accepted |
| [0041](0041-operator-gets-agent-deployments-by-name.md) | The operator gets its agents' Deployments by name, live, in the engine namespace, so that a role's Bib and its runs wait for the agent's rollout (amends ADR 0030's decision 7) | Accepted |
| [0042](0042-training-ground-own-issuer.md) | The training ground's own issuer: a signing key per session, held by the command only, an issuer bound to its training cluster, no signing key in that cluster, nothing a real install can render; the planted flaw under the same rules (amends ADR 0026's decision 1 for the training ground only) | Accepted |
| [0043](0043-nutri-opencost-optional-ration-in-resources.md) | The Nutri works without OpenCost: savings in quantities always, priced when a cost source is bound, and a Ration in resources (amends ADR 0032's decisions 5 and 6) | Accepted |
| [0044](0044-map-at-scale-two-tiers.md) | The Map at scale: people review services, objects attach to them by a selector, and a label never decides which team gets an alert (amends ADR 0015's decisions 1 and 2) | Proposed |

Format: Context, Decision, Consequences, Rejected alternatives. Statuses: Proposed, Accepted, Superseded.
