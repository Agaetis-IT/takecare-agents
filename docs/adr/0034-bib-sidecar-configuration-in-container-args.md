# ADR 0034 — The Bib sidecar's configuration is carried inline in its container arguments, not in a ConfigMap

| | |
|---|---|
| Status | Accepted (by the product owner) |
| Date | 2026-12-09 |
| Amends | ADR 0030 (the carrier of its decision 2's configuration, and what its decision 9's AGT-03 rule reads) |

## Context

ADR 0030's decision 2 puts the Bib sidecar's configuration in "one `ConfigMap` the operator renders in the engine namespace", and its AGT-03 rule (decision 9) has the Pisteur read that `ConfigMap` "from the operator's cache" to check that the sidecar's one upstream is the gateway's Service.

The operator's Role in the engine namespace grants `create`, `delete` and `patch` on ConfigMaps, and no `get`, `list` or `watch`: it writes the agents' instructions there and never reads them back. Reading the sidecar's `ConfigMap` would add a right to the generated RBAC, against ADR 0030's decision 7 ("No new Kubernetes right").

agentgateway v1.7.0 takes its configuration as bytes on its command line (`-c`/`--config`, "Use config from bytes", `crates/agentgateway-app/src/lib.rs` at the tag), as well as from a file (`-f`/`--file`). A configuration given as bytes is a static source: agentgateway does not try to write a generated session key back into it.

## Decision

1. The operator renders the Bib sidecar's configuration as JSON in the sidecar container's arguments (`--config <json>`), in the kagent `Agent`'s `deployment.extraContainers`. No `ConfigMap` is rendered for it, and no volume mounts one.
2. The configuration's content is ADR 0030 decision 2's, unchanged.
3. The render hash of the `Agent` covers the configuration with the rest of the container, so a change of it rolls the pod like any other render change.
4. AGT-03 reads the sidecar's configuration from the `Agent`, which the Pisteur already reads: a loopback base URL is accepted only when the `Agent` has exactly one extra container, named `takecare-bib`, with the pinned image, whose inline configuration has the gateway's Service as its one upstream.
5. The generated RBAC is unchanged.

## Consequences

- No new right, and one object fewer to render, prune and keep in step with the `Agent`.
- The configuration is readable by anyone who may read the `Agent`. It holds no secret: the token path, the gateway's Service address, the loopback ports.
- The configuration is bounded by the size of a container argument. At about 600 bytes, it is far below that bound.
- The session-key write-back that ADR 0030 decision 9 described as a harmless startup warning does not happen with a static source. With `config.session.key: disabled`, chosen by the product owner for lot B1, neither warning shows.
- Specs that change: spec 16 §17.1 (lot B1's carrier) and spec 17 AGT-03 (what the rule reads). ADR 0030 stays as accepted; this ADR amends its decision 2's carrier and decision 9's AGT-03 sentence.

## Rejected alternatives

- **Keep the `ConfigMap` and add one scoped read right** (`get` on `configmaps`, `resourceNames: [takecare-bib-sidecar]`, in the engine namespace): a generated-RBAC change for a check that the `Agent` alone can carry.
- **Keep the `ConfigMap`, and have AGT-03 check only the `Agent`** (the pinned image and a volume naming the operator's `ConfigMap`): weaker than ADR 0030's rule. An upstream edited by hand in the `ConfigMap` would go unseen.
