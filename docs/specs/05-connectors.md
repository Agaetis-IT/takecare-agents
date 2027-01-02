# 05 — `TakeCareConnector` and add-ons

| | |
|---|---|
| Status | Proposed |
| Date | 2026-10-16 |
| Related decisions | ADR 0002, 0006, 0008, 0009 |

## Purpose

Everything an agent reads or writes goes through a **connector**: one MCP server, exposed through agentgateway, typed by what it gives access to, with each of its tools classified as `read`, `propose` or `act` (ADR 0008). Roles bind connectors; the level decides which tools they may use.

## Resource

Namespaced, in `takecare-system`. Roles reference connectors by name. A slot gives the agent the read tools of the connector named in it, whatever their type (tools carry no type); a content tool still needs `spec.contentTools`. A connector's name is at most 63 characters unless its only type is `report`, refused beyond at creation: its gateway backend carries the name as a label value. A report-only connector has no backend and keeps longer names. A connector stored past 63 characters with another type (before the rule, or a report connector whose type was replaced since) gets no backend and says so in `BackendAccepted` (reason `NameTooLong`).

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareConnector
metadata:
  name: kubernetes
  namespace: takecare-system
spec:
  types: [cluster, logs]        # one or more of: cluster | metrics | logs | knowledge | changes | tickets | report | map | cloud | cost
  description: Kubernetes state, events and pod logs (read-only)
  mcp:
    addon: kubernetes           # an add-on deployed by the chart, or:
    # url: https://mcp.example.com/mcp
    # headersFrom:
    #   - name: Authorization
    #     secretKeyRef: { name: example-mcp, key: token }
  kubernetes:                   # type cluster only: what the server's ServiceAccount may read
    namespaces: [demo-apps, ack-system]
    extraResources:
      - { group: rds.services.k8s.aws, resource: dbproxies }
  tools:                        # optional overrides of the default classification
    - { name: pods_log, class: read }   # a class, a content mark (content: true, below), or both
```

The `map` type is the Map's connector (spec 08, ADR 0015): read tools only.

**A customer's server by `url`.** The operator reaches it directly, for discovery, with the `headersFrom` values read from their Secrets and the chart's CA bundle (`global.caBundle`) as its trust, or the system's roots without one. The agents reach it through the gateway, and the backend the operator renders carries the same two things **by reference**, never a value:

- each `headersFrom` entry becomes a credential of the backend's target (`policies.auth.credentials`: the Secret's name and key, the header's name). The gateway reads the Secret in the backend's namespace, which is the connector's, and sends the value as stored. The API takes at most eight headers, with names of the HTTP token form: those are the gateway's limits. A connector stored before these limits and beyond them gets no backend, and `BackendAccepted=False` with reason `HeadersUnsupported`, never a backend holding part of its credentials.
- an `https` URL gets TLS to the URL's host (`policies.tls`: its SNI, and the chart's CA bundle as `caCertificateRefs`, or the system's roots without one). The certificate must be a leaf signed by a CA in that trust: the gateway refuses a self-signed certificate used as the server's own.
- an `http` URL gets no TLS, and no header: the API refuses `headersFrom` with a URL that is not `https://` (ADR 0037). A connector stored before that rule keeps spec 01's `connector-credential-in-clear-text` gap.

**An address is read the same way by the operator and the gateway.** `mcp.url` is read once, with Go's `net/url`, for the operator's own calls and for the backend's host, port and path. It is `http://` or `https://`, a host, a port from 1 to 65535 if any (80 or 443 without one) and a path. The host is a DNS name, an IPv4 address or an IPv6 address in brackets, without a zone; a name that ends in a number, which resolvers do not all read alike, is not taken. The host is put in lower case and keeps its final dot if it has one, for the operator and the gateway alike: the dot makes the name absolute, so that no search domain is tried. The server name that TLS sends and compares has no final dot. An underscore is taken, but over `https` the gateway's API refuses it as a server name to send (`BackendRefused`, below). The gateway gets an IPv6 address without its brackets, and no server name to send for an IP address; it gets an escaped path as the operator itself asks for it. An address with a user or a password, a query or a fragment, even empty, or with a host or a port that is not valid, is refused before any call: no backend is kept, `Reachable` and `BackendAccepted` are False with the reason `AddressNotValid`, no tool set is accepted, and the message says what an address is without repeating this one. The operator's other calls through the connector (a report, the Map, the Pisteur's reads) fail with the same message. A credential goes in `headersFrom`, never in the address.

**A header's Secret is bound to its connector** (ADR 0037). The operator reads a `headersFrom` Secret only when it carries the label `takecare.agaetis.fr/connector-credential` set to the connector's name, and never when it is one of the platform's own Secrets, with the label or not: the intake's token, a model's provider key, a Secret a Deployment of the namespace mounts or reads (the add-ons', the gateway's, the CA bundle), the TLS material a Gateway of the namespace names (the Rope's certificate), a Secret another field of a connector names (a propose token, a cluster's TLS material, an alert token). That set is derived from the cluster at every check, and checked again when the platform, a Deployment's Secrets or a Gateway change; it is a second check, not a complete one, and the label alone protects a Secret used only by another kind of workload. A Secret whose type is not `Opaque` (TLS keys, service account tokens, Helm releases, registry credentials) is never a header either, and neither is any header of a connector stored over plain `http` before the API required `https`. A refused Secret gives `Reachable=False`, `BackendAccepted=False` and `Ready=False`, reason `SecretNotAllowed`, naming the Secret and the label to set, never a value, and the connector's gateway backend is deleted; the operator's own calls through the connector fail with the same message.

```bash
kubectl -n <release namespace> label secret <name> takecare.agaetis.fr/connector-credential=<connector>
```

The label binds a Secret to a connector's name, not to a destination: a Secret labelled for a connector goes wherever that connector's `url` points. Whoever may write a `TakeCareConnector` in the operator's namespace, or create one under the name a label holds, therefore decides where such a Secret is sent. Until connector hosts are limited (a separate change), writing connectors there is a privileged right, granted like the right to write Secrets there (ADR 0037).

A rotated header Secret reaches the gateway without a restart. agentgateway 1.6's documentation does not say so; the chart smoke measures it: on 2026-11-17 the first call through the gateway after the Secret's update already carried the new value (under a second), the gateway's pod unchanged.

The operator needs no right for this: the gateway's controller reads the Secrets it is pointed at. A `cluster` connector keeps its own backend TLS (ADR 0016) and no credential: its front strips them.

**A connector's backend goes with its Secret.** When the API server answers that a header's Secret, or one of a cluster's TLS Secrets, does not exist, or when the Secret no longer holds the key, the connector's gateway backend is deleted, and `Reachable` and `BackendAccepted` are False with the reason `SecretMissing` or `TLSMaterialMissing`. Any other answer (a timeout, an API server that starts, a missing right) says nothing of the Secret: the backend and the last status stay, and the check is tried again. The operator reads each Secret from the API server, never from a cache, so its restart removes nothing. TLS material that is there but is not a certificate or its key gives `Reachable=False` and keeps the backend.

**No backend stays on an address the spec has left.** A connector that cannot be called for now (unusable TLS material, an add-on not deployed or with no ready endpoint) keeps its backend only while that backend holds the spec's host, port and path: changed in the meantime, the backend is deleted, and `BackendAccepted` is False with the reason `Reachable` gives. So is the last backend of a connector whose new one the API server refuses.

Meanwhile the agents have the connector's tools in their list and every call to one fails: the gateway has no backend behind the route. The roles report a connector that is not `Ready`, and an investigation started then is marked degraded. Secrets are not watched, so a Ready connector sees the change at its next check, 10 minutes later at most, and one that lost its Secret is checked every 30 seconds: the backend comes back by itself once the Secret does. A Secret that a rotation deletes and creates again is seen missing only if a check falls between the two; the connector is then back after about 30 seconds. To rotate without that gap, update the Secret in place.

A `report` connector also declares its **adapter** and **destinations**:

```yaml
spec:
  types: [report]
  mcp: { addon: report-slack }
  report:
    adapter: slack              # slack | log (milestone 1); teams, email later
    destinations:
      - { name: on-call, target: "#on-call" }
      - { name: review,  target: "#takecare-review" }
```

## Tool classification

1. The operator lists the server's tools (`tools/list`) when the connector is created or changed, then every 10 minutes. It reaches the server **directly** (an add-on's Service, or the declared `url`), not through the gateway: the NetworkPolicies admit the operator's pods next to the gateway's, and no discovery or publication route exists on the gateway for an agent to misuse. ADR 0008's rule stands for agents, which only ever reach a server through their own gateway route. The operator's MCP client refuses `tools/call` on anything but a `report` connector (publishing) and the read probe `resources_list` on a `cluster` connector (below); the operator never runs a customer's tool.
2. Default class from the MCP annotations, for the servers TakeCare ships (an add-on, a `cluster` connector's front): `readOnlyHint: true` → `read`; that trust rests on the connector's declaration, `spec.mcp.addon` naming a Service of the chart in the release namespace or `spec.cluster` naming the takecare-cluster chart's front behind mTLS, so it is the trust in whoever may write a connector in that namespace; anything else → `act`. A tool with no annotation is `act`. A customer's server by `url` is not one of them: the MCP specification (2025-11-25, server/tools) says "For trust & safety and security, clients **MUST** consider tool annotations to be untrusted unless they come from trusted servers", so every tool of such a server is `act` (`status.tools[].source: untrusted`) until `spec.tools` lists it as `read` (rule 3: an override, recorded and warned). A tool whose class changes from what the status showed, other than by an override, gets one `ToolClassChanged` event; a customer's tool turned `act` names the way back in it.
3. `spec.tools[]` overrides a tool's class. **Relaxing** a class (for example `act` → `read`) is allowed but recorded with a warning event and listed in `status.overrides`, so that it is visible in review.
4. Tools of `report` connectors are **never given to agents**: only the operator calls them, to publish (spec 02). They are not classified.
5. **Content** is a second mark, independent of the class (ADR 0014 §5): a content tool returns payload (logs, object contents, ConfigMap data), not only state. Add-ons ship the mark for their tools; `spec.tools[].content` overrides it, and `status.tools[].content` shows it. A content tool enters a role's allow-list only when the role lists it in `spec.contentTools`, at every level, enforced on the agent and at the gateway alike. The chart ships the marks through `addons.<name>.contentTools`: the `kubernetes` add-on's `pods_log` (`nodes_log` is disabled on the server, below); manifests (`resources_get`, `resources_list`), metric values and the corpus documents are state, not content. An override may set the content mark alone; its class is then the discovered one.

**Bounds.** One `tools/list`, its handshake and all its pages included, is read within the bounds below. Past one of them it fails, no part of the list is used, and the connector says so (`Reachable`, `ToolsDiscovered` and `ToolsPinned` False, no digest). The largest list TakeCare ships is the `kubernetes` add-on's: 19 tools and 24 KB for the server's `core` toolset at the pinned version, four of them disabled by the charts. That server's toolsets all together are 46 tools and 65 KB, with names of 30 characters at most.

| Bound | Value | Why |
|---|---|---|
| Bytes, over all the responses | 512 KiB | Twenty times the largest list shipped. A discovery round reads two lists and holds one at a time: at this bound, over four successive rounds, the process held up to 157 MiB with the schema that takes the most memory of those tried, for a memory limit of 512 MiB. Rounds do not overlap: the controller has one worker |
| Tools | 512 | Ten times the 46 above; the status holds an entry for each, well under etcd's 1.5 MiB for an object |
| A tool's name | 128 bytes | The length the MCP specification sets |
| Pages | 100 | MCP sets no limit |
| Time | 1 minute | The two lists of a round then end well before the next one |

A list that names a tool twice is not used either: the status then holds no tool and no digest, and `ToolsDiscovered` and `ToolsPinned` are False with the reason `DuplicateToolName`.

When the API server still refuses the connector's status, for its size or as invalid, the operator writes a short one instead of leaving the last: no tool, no digest, and `Ready`, `ToolsDiscovered` and `ToolsPinned` False with the reason `StatusRefused`. The message says what to repair. While it lasts, these conditions keep the time they turned False, and the warning of rule 3 is not repeated for an unchanged spec.

A connector whose spec can never work as written keeps no accepted tool set either: when a `headersFrom` or `cluster.tls` entry names what no Secret can be named (`Reachable` False, `SecretMissing` or `TLSMaterialMissing`), or when the API server refuses the connector's gateway backend as invalid, malformed or too large (`Reachable` and `BackendAccepted` False, `BackendRefused`), the status is written with no digest; in the second case the connector's last backend is deleted first, and a delete that fails is tried again. Its message names the field and what is wrong with it, never the value, which may hold a credential. An error that may pass, a missing right included, is tried again and leaves the last status.

A `tools/call` of the operator, and a canary, is bounded too: 256 KiB for a post, whose answer is a short text and its outcome, and for one entry of the Map as it is now (`entry`), 4 MiB for one entry at a date (`map_at` with a key), whose answer names every entry that points to it, 8 MiB for the others, which read objects, lists of them, rules or the Map's index, and one minute when the caller sets no deadline of its own. What the report server writes in a refusal is kept on one line, cut at 512 bytes.

Tools that appear later are classified the same way; a new `act` tool is never usable until a role lists it explicitly (Expert level only).

## What the operator generates

| Generated resource | Purpose |
|---|---|
| agentgateway MCP backend for the connector | Federation: the server is reachable only through the gateway |
| For `cluster` add-ons: the **chart** renders the `Role`s and bindings of the add-on's ServiceAccount from the same values as the connector | `get`, `list`, `watch` only, in the declared namespaces, plus `extraResources`; never `secrets`, `pods/exec`, `pods/attach`, `pods/portforward`, write verbs or `*` (read-only guard, spec 04). The operator writes no RBAC (it would need `escalate` or the rights themselves): it checks, with `SubjectAccessReview`s on the add-on's ServiceAccount in each namespace and at the cluster scope, that nothing forbidden is allowed and that pods are listable (`ReadOnlyGuard`; a sampled detection of drift, the proof is the chart's render test). **ConfigMaps are not read by default**: customers keep credentials in them, which would reach the model's prompts and the traces. Reading them is an explicit choice per connector (`extraResources: [{resource: configmaps}]`), made in the demo profile, never in `values-prod.yaml`'s defaults (issue #8). The API and both charts refuse `secrets`, `pods/exec`, `pods/attach`, `pods/portforward`, `serviceaccounts/token` and `nodes/proxy` in `extraResources`. An entry is one resource name, lower case, with an optional subresource (`pods/log`), and one API group name or none: the API and both charts refuse anything else (a list, a wildcard, upper case), and the charts write each value quoted. A namespace of the add-on's or the workload-cluster chart's values is a DNS label, checked before it is written. |
| For every other add-on (history, map, code, code-propose, releases, report, the demo corpus): the **chart** renders its ServiceAccount, and its `Role` when it has one (the history add-on's, spec 11 §10) | The same `ReadOnlyGuard`: `SubjectAccessReview`s on the add-on's ServiceAccount in the release namespace and at the cluster scope find nothing the read-only guard forbids; no read is required of it, as it reads no workload |
| For `cluster` add-ons: a read probe per `extraResources` entry, and one for Karpenter's NodePools with `readNodePools` (spec 19 §4.1) | `kubernetes-mcp-server` caches its API discovery at startup (spike 001): the operator lists each declared kind through the server; a CRD that is not installed gives `ResourcesListable=False` (`CRDNotInstalled`) without a restart, a CRD the server does not see restarts the add-on, at most once per 5 minutes (issue #7). Whenever the server answers with an error, the operator first asks the API server's discovery again, so that a CRD removed since is `CRDNotInstalled` too; any other error answer (a list that is refused, for one) gives `ResourcesListable=False`, reason `NotListable`. When that discovery cannot be read, before the list or after it, the reason is `ProbeFailed`, nothing is restarted and the rest of the status is still written. Only the `kubernetes` add-on is restarted: the operator patches the one Deployment `takecare-addon-kubernetes`, by name (spec 02 §3); another add-on in that state gets `ResourcesListable=False`, reason `StaleDiscovery`, naming its Deployment to restart |

Per-role gateway routes, their tool authorization policies and the kagent `RemoteMCPServer`s pointing at them are generated by the **role** controllers (spec 02), since they depend on the role's level.

## Add-ons (chart values)

| Add-on | Server | Type | Notes |
|---|---|---|---|
| `kubernetes` | `containers/kubernetes-mcp-server` (Go, Apache-2.0) | one connector `kubernetes`, types `cluster`, `logs` | `read_only`, `disable_destructive`, core toolsets only, OTel on, and the server's own locks below |
| `prometheus` | `giantswarm/mcp-prometheus` (Go, Apache-2.0) | one connector `prometheus`, type `metrics` | read-only by design; Prometheus URL in the add-on values |
| `report-slack` | `takecare-agents-mcp-report-slack` (ours, Go, small) | one connector `report`, type `report`, adapter `slack` | One tool, `post_message(destination, blocks, text, idempotencyKey)` (see "Publishing once" below), Slack Web API with a configurable `apiURL` (default `https://slack.com/api`) so tests use a fake Slack; token read from a file mounted from a Secret at every call (a replaced Secret needs no restart); `auth.test` on start and every 30 min, and at once after an authentication error on a post. An inconclusive `auth.test` at start (no answer, a 5xx) is retried every 10 s until the token's first verdict, so that a network not yet ready when the pod starts does not keep the connector not ready for half an hour. **Only an authentication error** (`invalid_auth`, `token_revoked`, `account_inactive`…) makes the pod not ready; a 5xx, a timeout or a 429 keeps the last state, so that an outage of Slack does not flap the connector. The operator watches the Service's EndpointSlices: a pod gone not ready is `Reachable=False` at once, reason `NoReadyEndpoint`, with a message pointing at the pod's readiness (the token). The server posts only to the destinations its connector declares (a file rendered by the chart from the same values; channel IDs recommended over names), makes one attempt per call and answers a rate limit at once with Slack's `Retry-After` for the operator to wait (below), and reads nothing from the workspace. Every post sets `unfurl_links` and `unfurl_media` to `false` (Slack previews links by default) and never sends `link_names`; the text the operator passes is escaped mrkdwn in text objects marked `verbatim`, so that a mention the model wrote (`<!channel>`, `<!here>`, `<@U…>`) stays text, and a link the model wrote shows as `text (url)`, not as a link: the only links are those the report builds. Its NetworkPolicy admits the operator only: no gateway backend, no agent. Egress: a NetworkPolicy cannot name `slack.com`, so DNS plus TCP 443 to addresses outside the cluster (private ranges excluded), or the declared proxy pods only |
| `report-log` | `takecare-agents-mcp-report-slack` in log mode | one connector `report`, type `report`, adapter `log` (exclusive with `report-slack`) | **Demo only**: same tool, writes the message to its log, which in production would carry a real incident's diagnosis into the customer's log aggregation; the platform reports the gap `report-log-enabled`; `make demo-verdict` reads the investigation status |
| `map` | `takecare-agents-mcp-map` (ours, Go: `cmd/mcp-map`, `internal/mapserver`) | one connector `map`, type `map` | The Map (spec 08): five read tools, none content, over one branch of the customer's Git, polled, with an HTTPS token or an SSH deploy key (and its `known_hosts`, required) mounted from a Secret; in the demo, the chart's demo Map from a ConfigMap (`demo: true`). The connector's `MapCurrent` condition is read from the server's `/statusz`: the served revision, or the invalid one reported while the last valid one serves (not part of `Ready`). Egress: DNS plus TCP 443 (and 22 for an SSH URL) outside the cluster, or the proxy pods; none in the demo |
| `history` | `takecare-agents-mcp-history` (ours, Go: `cmd/mcp-history`, `internal/historyserver`) | one connector `history`, type `history` | TakeCare's own investigations, reviews and maintenances of the release namespace (spec 11 §4, spec 12 §3): six read tools, `investigation_get`, `review_get` and `maintenance_get` content. Its ServiceAccount has one Role in the release namespace, `get`, `list`, `watch` on `takecareinvestigations`, `takecarereviews` and `takecaremaintenances`, and no ClusterRole; the token is mounted on the pod only. Egress: the API server only, TCP 443 and 6443, no DNS. On in the demo profile |
| `code` | `takecare-agents-mcp-code` (ours, Go: `cmd/mcp-code`, `internal/codeserver`) | one connector `code`, type `code` | The customer's Git (spec 12 §5): one to sixteen repositories, each one branch, cloned and polled with an HTTPS token or an SSH deploy key (and its `known_hosts`, required) mounted from a Secret, read-only. Four read tools: `repositories_list`, `manifests_index` (what the manifests and charts declare, never a value), `files_list` and `file_get` (content, 256 KiB at most). No path outside the repositories it serves; symbolic links and submodules are never read. Ready once a repository is loaded; a repository that is not loaded is an error of its tools. Its ServiceAccount has no Role and no token. Egress: DNS plus TCP 443 (and 22 when a repository is SSH) outside the cluster, or the proxy pods |
| `codePropose` | `takecare-agents-mcp-code` in propose mode (ours, Go: `cmd/mcp-code --mode=propose`, `internal/proposeserver`) | one connector `code-propose`, type `code`, with `spec.propose` and the override `{name: propose_change, class: propose}` | The first write, outside Kubernetes (spec 12 §6): one tool, `propose_change`, which opens a draft pull request on GitHub or a draft merge request on GitLab, on a listed repository, on a branch under `takecare/mecano/`, with one commit; refused when the default branch is not protected or its protection cannot be read, on a CI configuration file, on a build or CI file of its built-in list, on a file that is not a manifest (`.yaml`, `.yml`, `.json`, `.jsonnet`, `.libsonnet`, `.cue`, `.tpl`, `.md`, `.txt`), on an existing executable file, on a file outside the repository's `paths` (its allow-list of globs, required by the chart, checked again by the propose route; a repository without `paths` gets nothing), and on a branch that exists without the pull request the server opened from it; the pull request's text is the server's, the model's description fenced as code. One write token per repository, mounted from one Secret on its pod only. Its ServiceAccount has no Role and no token. Egress: DNS plus TCP 443 outside the cluster, or the proxy pods |
| `releases` | `takecare-agents-mcp-releases` (ours, Go: `cmd/mcp-releases`, `internal/releasesserver`) | one connector `releases`, type `releases` | The version watch (spec 12 §7.1): one to thirty-two sources, each `oci` (a registry's tags), `helm` (a repository's `index.yaml`), `github` or `gitlab` (a project's releases) or `endoflife` (endoflife.date's release cycles). Three read tools, none content: `sources_list`, `versions_list` (at most 200 semantic versions, newest first, pre-releases flagged) and `cycles_get`. It calls only its sources' hosts (and an `oci` source's declared `authHost`), refuses a redirect to another, and calls each name at most once a day after an answer, a failed call retried after a growing wait of at most an hour, from a cache that keeps a failed refresh's answer, stale, for 7 days. `versions_list` keeps full `MAJOR.MINOR.PATCH` versions only (floating tags such as `1.27` are left out). A private source's read token is mounted from a Secret on its pod only. Read by the Mécano's collector, never given to an agent. Its ServiceAccount has no Role and no token. Egress: DNS plus TCP 443 only, to `egressCIDRs`, or the proxy pods, or outside the cluster, the private ranges excluded |
| `opencost` | none: the customer's OpenCost (spec 20 §6.1) | one connector `opencost`, type `cost` | A connector preset: it deploys nothing. `mcp.url` is the OpenCost's MCP server, from the chart's values; `get_allocation_costs` and `get_asset_costs` are declared `read` in `spec.tools`, since OpenCost annotates no tool, and its others stay `act`. Read by the Nutri's collector, never given to an agent. No token: an OpenCost behind one needs a `TakeCareConnector` of the customer's own, with an `https://` URL and `headersFrom` |
| `demo-corpus` | `takecare-agents-mcp-corpus` (ours, Go: `cmd/mcp-corpus`, `internal/corpus`; the POC's FastMCP server rewritten) | five connectors: `incidents` (knowledge), `runbooks` (knowledge), `deployments` (changes), `vendor` (knowledge), `support` (tickets) | Demo only: five servers (incidents, runbooks, deployments, vendor, support), tools `<source>_search`, `<source>_get`, `<source>_recent` |

The `kubernetes` add-on's read-only guarantee is its ServiceAccount's RBAC plus the server's own locks, whatever a caller sends; both charts (`takecare` and `takecare-cluster`) render the same locks (kubernetes-mcp-server v0.0.67, docs/configuration.md):

- `cluster_auth_mode = "kubeconfig"`: the server always calls the API server with its own account. Its default, `passthrough`, forwards a caller's `Authorization` or `kubernetes-authorization` bearer, so a caller holding a wider token could read what the add-on's account cannot (measured on k3d, through the gateway, straight at the server and through the mTLS front). The front also strips both headers, but the guarantee does not rest on it.
- `disabled_tools = ["nodes_log", "nodes_stats_summary", "nodes_top", "projects_list"]`: the tools our RBAC can never serve (cluster-scoped `nodes/proxy` and node metrics, OpenShift projects) are not offered, so a model never spends a turn on them.
- `[[denied_resources]]` for v1 `Secret`: the server refuses Secrets itself, "resource not allowed", even where an RBAC grant would allow them; a second lock under the RBAC, which already denies them and which the read-only guard test still checks.

A role's route to a connector on the gateway (`/mcp/<namespace>/<kind>.<role>/<connector>`) matches its **exact** path; the role's kind is part of the path, so roles of different kinds and the same name (a Doc and an Intendant both named `main`) never share one: every MCP client of ours (kagent's `RemoteMCPServer`, the operator's client, the call-rule canary) uses the URL exactly as rendered, with POST, GET and DELETE on that one path. A trailing slash or any path below the route gets the gateway's 404 (no route), so nothing below it reaches the server. The A2A and model routes keep a path prefix: their clients use paths below them (the agent card, the provider's API). The operator's MCP client follows no redirect, the same host's included: the endpoint's headers, a Secret's among them, are added on every request, and a redirect fails the call with its status. The MCP servers TakeCare ships (Map, corpus, report) refuse a cross-origin browser request with a 403 (a foreign `Origin`, or `Sec-Fetch-Site: cross-site`), as the MCP specification requires; a caller that is not a browser sends no `Origin`.

A role's gateway objects are named `role-<kind>-<n>-<role>-mcp-<m>-<connector>`, `role-<kind>-<n>-<role>-model-<m>-<model>` and `role-<kind>-<n>-<role>-a2a`, where n and m are the lengths of the role's, the connector's and the model's names, and the kind is a constant without `-`. The policies named after a route add `-calls` (the argument rule), `-bib` (the Bib, ADR 0030) or the Ranger's `ranger-cap-` and `ranger-deny-` (spec 09). The length says where each free name ends, so no role, connector or model name can produce another object's name or a policy suffix: a Doc `x` with a connector `y-mcp-z` and a Doc `x-mcp-y` with a connector `z` get two routes, and a connector named `c-calls` or `c-bib` never takes the argument rule or the Bib policy of connector `c`. No CRD rule on these names is needed. The names stay under the 253 characters of an object name and of a policy's target (Gateway API `ObjectName`, agentgateway v1.7.0). Operators upgraded from 0.8, whose names joined the free names with `-` alone, see every role route renamed once: the new route and every policy on it, the Bib's and the Ranger's copied from the legacy route's, exist before the legacy route is removed, and the Ranger keeps its policies on the new name while the legacy route stands. That carry-over is removed at 1.0.0-rc.1.

Enabling an add-on deploys the server and creates its `TakeCareConnector`. A customer declares connectors for their own MCP servers (Confluence, Jira, GitLab…) with `spec.mcp.url`.

**Publishing once.** A call that fails on the operator's side may still have posted: Slack can receive the message after the operator's deadline, and the MCP specification says a disconnection is not a cancellation (2025-11-25, basic/transports). So every publication carries an `idempotencyKey`, its identity: `investigation/<uid>` for a diagnosis, `survey/<uid>` for a digest, `review/<uid>` for a review, `maintenance/<uid>` for a maintenance, `peakreview/<uid>` for a peak review, the same on every attempt and after a restart of the operator. The report server delivers a key once per destination: a repeated key returns the first successful delivery's result and posts nothing, and one that arrives while the first delivery runs waits for it. A delivery outlives the call that started it (bounded by 20 s), so a timed-out call still records its result for the retry. A failure is not remembered, so a retry delivers. That includes a Slack call that got no answer (`no_answer`: a timeout, a 5xx): Slack may still have posted it, and the retry may post it a second time. The server remembers up to 1,000 keys for one hour, in memory: an hour covers the operator's retries of one publication (minutes) and its resume after a restart, with a wide margin, and a thousand keys outlast any retry at Slack's pace of one message per second per channel. It holds no state on disk, as it holds no other: a restarted server has forgotten every key, and a retry that reaches it posts again (at least once, as before the key; the chart runs one replica). A call without a key delivers every time. The log adapter remembers keys the same way.

**Slack's answers.** `post_message` makes one `chat.postMessage` attempt and, on failure, returns its outcome as structured content: `{error, retry, retryAfterSeconds}`, the error being Slack's code (docs.slack.dev, chat.postMessage) or the server's own (`unknown_destination`, `invalid_blocks`, `no_answer`…). A rate limit (`ratelimited` with HTTP 429, `rate_limited`, `message_limit_exceeded`) is retryable after `Retry-After` seconds (5 when absent); Slack's transient failures (`internal_error`, `fatal_error`, `service_unavailable`, `request_timeout`, `team_added_to_org`, `org_login_required`), no answer (a timeout, a 5xx) and an unreadable token file are retryable; every other code Slack answers (`channel_not_found`, `not_in_channel`, `is_archived`, `invalid_blocks`, `missing_scope`, an authentication error…) is the same on a retry and is not retryable. The operator waits the backoff or the `Retry-After` (at most 5 minutes), whichever is longer, and does not retry what is not retryable. A publication is bounded (3 minutes for a diagnosis, a review or a maintenance, and for a digest from its Intendant's digest lock): a wait that would end past the bound is not waited, and the publication fails at once, naming the last attempt's error (a rate limit), as a failure the record keeps; the operator stopping during a wait records nothing, and the next leader publishes. The record's reason and the `PublicationFailed` event name the error, never the token or the message. The operator also retries every failure of a server that sends no outcome (an older one).

Why our own Slack server: MCP does not standardize "post a message", and the adapter needs Block Kit, a fake-Slack-friendly endpoint and a minimal surface (one tool, no read access to the workspace). Existing Slack MCP servers expose far more (reading channels, users), which a reporter does not need.

## The workload-cluster package

A cluster that a TakeCare administration cluster supervises (ADR 0011, ADR 0016) runs the `takecare-cluster` chart, and nothing else of TakeCare: no operator, no CRD.

- **What it installs**: one pod with two containers, the `kubernetes` MCP server (the `kubernetes` add-on's image and configuration: read-only, destructive tools disabled, core toolset) bound to the loopback, and the front `takecare-agents-mcp-front` (ours, Go: `cmd/mcp-front`, `internal/front`), the cluster's one inbound endpoint; a ServiceAccount with the add-on's read-only rules in each declared namespace (one template, `_kubernetes-rules.tpl`, kept in sync by `make chart-sync`) and the namespaces list cluster-wide; a Service on the front's port only (`LoadBalancer`, or `ClusterIP` behind an ingress in TLS passthrough); NetworkPolicies admitting the front's port only, egress to DNS and the API server's port.
- **Values**: the cluster's name (a DNS label, under which the administration cluster registers it), the namespaces the ServiceAccount reads and extra resources (the read-only guard's refusals apply), the Secret of the front's server certificate, the Secret of the CA bundle the client certificate must chain to, the accepted client names, the Service's type and port, the API server's port, the probe port. The chart refuses to render without the required ones.
- **The front**: TLS 1.3, a client certificate required and verified against the bundle, the accepted identities by name (a DNS name of the certificate, or its common name), certificates read again when they change. `/mcp` is forwarded to the server without the client's `Authorization` header; `/guardz` answers the read-only guard's check of the pod's own ServiceAccount (`SelfSubjectAccessReview`s, the probes of the operator's `ReadOnlyGuard`): `200` with the verdict (violations, namespaces where pods cannot be listed), `503` only when no verdict could be computed; `/healthz` and `/readyz` (the server answers) are also served in plain HTTP on the probe port for the kubelet, which is never in the Service.
- **Registration**: the chart prints the `TakeCareConnector` to apply on the administration cluster: type `cluster`, `mcp.url` on the front, the `cluster` block (name, TLS references), `kubernetes.namespaces` (ADR 0016 §3; the operator side is the next step).
- **The guard is proven at the data** (ADR 0016 §4): by the chart's render test (every rule passes the read-only guard) and by `/guardz` at run time.

## Remote cluster connectors

A workload cluster runs the `takecare-cluster` chart (above) and is registered on the administration cluster as a connector of type `cluster` by `mcp.url` (`https://` only, no add-on) with a `cluster` block (ADR 0016 §3):

```yaml
spec:
  types: [cluster]
  mcp:
    url: https://east.example.internal:8443/mcp
  cluster:
    name: east                                  # a DNS label
    tls:
      caSecretRef: { name: east-ca }            # ca.crt: the CA the front's certificate chains to
      clientCertSecretRef: { name: east-client } # tls.crt and tls.key: the administration cluster's identity
      serverName: east.example.internal         # optional: the SNI and the name verified; the URL's host by default
  kubernetes:
    namespaces: [apps, billing]
```

- **The material**: the two Secrets live in the connector's namespace and are read by name at each check, never watched (spec 02 §3): a change is taken at the next one, 30 seconds while the connector is not Ready, its discovery interval otherwise; a missing Secret or key, or a name no Secret can have, gives `Reachable=False`, reason `TLSMaterialMissing`, naming the Secret and the key, never a value, and removes the connector's backend until it is back ("A connector's backend goes with its Secret", above).
- **The operator** calls the front (discovery, the read probe) with one client per connector: the connector's CA as its only trust, its client certificate, the server name; the client is built again when a Secret changes.
- **The gateway** gets the same material on the connector's `AgentgatewayBackend`: `spec.policies.tls` with `mtlsCertificateRef` (the client Secret), `caCertificateRefs` (the CA Secret), `sni` and `verifySubjectAltNames` (the server name). The agentgateway controller reads them with the Secret rights its chart already grants. Agents reach the cluster only through the gateway and their routes; the tool allow-list stays enforced there (ADR 0008).
- **The guard** is read from the front's `/guardz` on the URL's origin, with the connector's client, 5 s (ADR 0016 §4): a verdict with violations is `ReadOnlyGuard=False`, `ReadOnlyGuardViolated`; namespaces where pods cannot be listed, or a set of checked namespaces that differs from `spec.kubernetes.namespaces` (drift between the chart and the connector), `RBACMissing`; a clean verdict `ReadOnlyGuard=True`. A `503`, a body that is not a verdict or no answer is `GuardUnavailable`. `ReadOnlyGuard` is part of `Ready`: without the proof, the cluster is not read.
- **Alerts**: `cluster.alertTokenSecretRef` names the Secret (key `token`) holding the bearer token the cluster's Alertmanager presents to the intake, which tells the alert's cluster (spec 02 §1). The token is the cluster's own (ADR 0037): one of the platform's Secrets, a connector's header credential (named in its `headersFrom`, or labelled for a connector), or a value the intake or an older connector (by creation time, then name) already holds, is refused, and the connector is `Ready=False`, reason `AlertTokenNotAllowed`, with a Warning event. The first holder keeps the value: a newer connector never takes alerts away from an existing cluster. A name that no Secret can have (Kubernetes takes a DNS subdomain name) is refused in the same way, for that connector only: it then holds no value, as with a Secret that does not exist, and the other clusters' alerts and the operator's own go on. A Secret that cannot be read for another reason (a timeout, an unavailable API server, a missing right) refuses no connector: the read fails as a whole and is tried again, so that no newer connector takes the value meanwhile. A missing alert token Secret leaves its connector `Ready`, and that cluster's alerts are refused (`401`) until the Secret exists.
- **Namespaces**: the cluster's name qualifies its namespaces in a Doc's coverage and overlap (spec 02, ADR 0016 §5).
- **One name, one cluster**: two connectors with the same `cluster.name` leave the later one (creation time, then name) `Ready=False`, reason `ClusterNameTaken`, naming the earlier one.
- **Egress**: the main chart restricts neither the operator's egress nor the gateway's; a customer's own egress policy on the administration cluster must admit the fronts' addresses and port.

## Cloud connectors

A ground without Kubernetes is read by a connector of type `cloud` (ADR 0014 §3, ADR 0021). Its server runs in the administration cluster, as an add-on next to the Map; agents reach it only through the gateway and their own route, with the allow-list enforced there (ADR 0008). Nothing enters the ground: the server's pod has egress only, to the provider's endpoints (DNS and TCP 443, or the configured proxy), set by a NetworkPolicy like the Map's. The authorization decision stays at the data, made by the provider's own control plane. No add-on ships yet; this section fixes the API and the rules the add-on will follow. The `cloud` type is a first step: coverage by reach works today, and no TakeCare server for it ships before a 1.x release, which will also wire the Resource Graph importer (spec 10 §4.1).

```yaml
spec:
  types: [cloud]
  mcp:
    url: https://cloud-mcp.example.internal/mcp
  reach:
    azure:
      tenantID: 00000000-0000-0000-0000-000000000000
      subscriptions:
        - id: 11111111-1111-1111-1111-111111111111      # the whole subscription
        - id: 22222222-2222-2222-2222-222222222222
          resourceGroups: [rg-billing, rg-shared]          # only these groups
```

- **Reach**: `spec.reach` is required on a `cloud` connector and refused on any other; `reach.azure` is required inside it, the only provider so far. `tenantID` and each subscription `id` are GUIDs. `subscriptions` takes 1 to 64 entries, unique regardless of case. `resourceGroups` is optional: left out, the reach is the whole subscription; written, it takes 1 to 32 names, unique regardless of ASCII case, each 1 to 90 characters of Unicode letters and digits (`Lu`, `Ll`, `Lt`, `Lm`, `Lo`, `Nd`), `_`, `-`, `.`, `(` and `)`, not ending with a period (Azure's naming rule). The API stores what was written; coverage folds case (spec 08 §7). The uniqueness rules fold ASCII case only (CEL `lowerAscii`): two group names that differ only in the case of a non-ASCII letter both pass the API, and are one group for Azure and for coverage, which is harmless. No sovereign-cloud field and no management group.
- **Why 32 groups**: the case-folded uniqueness rule compares every pair of groups, and the API server counts that cost once for each of the 64 subscriptions. With 64 groups the estimated cost of the rule is 2.9 times the budget of one CEL rule (Kubernetes 1.37), and the CRD does not install. 32 groups fit. A reach that needs more groups in one subscription takes the whole subscription, or a second connector.
- **Identity**: one identity per connector; agents given the same connector share it. One connector per agent gives per-agent attribution in the provider's own logs, or a narrower reach for one agent (ADR 0021 §2).
- **Credential**: Microsoft Entra workload identity federation from the server's ServiceAccount token, the default: nothing long-lived is stored. When the administration cluster's issuer cannot be reachable by Entra, a client certificate of an app registration, its key in a Secret, a stated exception to ADR 0011 §2 with a short validity and its rotation documented. A client secret is never accepted (ADR 0021 §3).
- **Role**: the built-in Reader at exactly the scopes of the reach, nothing else; never Monitoring Reader. Reader can read logs and resource settings, so the content boundary is the server's tool list: no log-query tool, and a tool whose result carries payload is marked `content` (ADR 0021 §4, ADR 0014 §5).
- **Guard**: the server serves `/guardz`, read into `ReadOnlyGuard` as for a remote cluster. For each scope of the reach it lists the identity's role assignments (`assignedTo`, groups included) and their definitions, and for a resource group also reads `Microsoft.Authorization/permissions`. Any data action, write, delete or `*/action` outside the add-on's reviewed list violates it; a scope the identity cannot read is `RBACMissing`; no answer, or an answer that did not check every scope, is `GuardUnavailable` and the connector is not `Ready`. What the guard does not prove (reads outside the reach, Lighthouse delegations, log content) is written in the add-on's documentation (ADR 0021 §7).
- **Roles**: a Doc binds cloud connectors in `spec.connectors.cloud` (at most 16). They are given to its agent like any slot, and their reaches cover the scope's entities through their `azure` sources (spec 08 §7).

## Status

```yaml
status:
  conditions:
    - type: Ready            # every condition below
    - type: Reachable        # tools/list succeeds (operator to server)
    - type: ToolsDiscovered
    - type: BackendAccepted  # the gateway accepted the generated MCP backend (cluster, metrics, … connectors; not report)
    - type: ReadOnlyGuard    # add-ons: SubjectAccessReviews find nothing forbidden
    - type: ResourcesListable # cluster add-ons: every extraResources kind is seen by the server
  tools:
    - { name: pods_list, class: read, source: annotation }
    - { name: pods_log, class: read, source: override }
    - { name: resources_delete, class: act, source: annotation }
  overrides:
    - { name: pods_log, from: act, to: read }
  lastDiscovery: "2026-10-16T08:00:00Z"
```

Printer columns: `TYPES`, `TOOLS`, `READY`, `AGE`. Category `takecare`.

## Acceptance criteria

1. Enabling the `kubernetes` add-on creates a `TakeCareConnector` of type `cluster` that reaches `Ready=True`, lists its tools with classes, and is reachable only through the gateway (a direct call from a test pod is refused by NetworkPolicy when policies are enabled).
2. A tool annotated `readOnlyHint: true` is classed `read`; a tool without annotations is classed `act`; an override is applied and appears in `status.overrides` with a warning event.
3. The RBAC generated for a `cluster` connector contains only `get`, `list`, `watch` on the declared namespaces and extra resources, and never the forbidden resources (read-only guard).
4. The MCP server of a connector is reachable only through the gateway's backend generated for it (direct calls refused when NetworkPolicies are enabled).
5. The `report-slack` server posts a Block Kit message to the fake Slack in tests, and to Slack in the demo; with a revoked token, the connector becomes `Ready=False` within 30 minutes.
6. A connector whose server is down becomes `Ready=False` (`Reachable=False`) and the roles bound to it report it (spec 02).
