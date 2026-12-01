# ADR 0025 — The demo's Grafana is interim; its dashboards are the ones the embedded stack will load

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-01 |
| Relates to | ADR 0002, ADR 0017, spec 03, spec 04 |

## Context

ADR 0017 (Accepted) decides that the `takecare` chart carries kube-prometheus-stack, on by default, watching TakeCare only, with Grafana and TakeCare's dashboards, and that the demo moves to that stack. It is not built yet: the demo still runs prometheus-community/prometheus.

The staff's six dashboards (fleet health, investigations, Kiné reviews, Mécano maintenances, cost and tokens, guardrails) shipped before that stack, in the `takecare` chart, off by default (`dashboards.enabled`): one ConfigMap each, labelled for a Grafana dashboard sidecar. To show them, the demo profile runs Grafana on its own (grafana-community/grafana, pinned in `hack/versions.env`), in the namespace `takecare-grafana`, read-only, anonymous Viewer, its sidecar reading that namespace only, opened by `make demo-screens`. It adds a working set of about 200 MiB to the demo, 355 MiB at its peak, within the 5 GiB of Docker memory the demo needs (spec 04).

Nothing records whether this Grafana is the demo's for good, or how it relates to the Grafana of ADR 0017. ADR 0017 cannot be edited.

## Decision

1. **The demo's Grafana is interim.** The demo profile runs grafana-community/grafana until the embedded stack of ADR 0017 is built. When the demo moves to that stack (ADR 0017 §6), this Grafana, its `takecare-grafana` namespace and its pins are removed in the same change, and the stack's Grafana takes its place.
2. **Its dashboards are the embedded stack's.** The demo loads the dashboards the `takecare` chart renders (`dashboards.enabled`), unchanged: the same ConfigMaps, labels and folder annotation that the embedded stack's Grafana sidecar will read. The demo adds no dashboard of its own and changes none.
3. **No product feature depends on it.** It is in the demo profile only. The operator never reads or writes it (ADR 0002 §2), and no role, check or condition reads Grafana.

## Consequences

- The dashboards keep one source, `charts/takecare/files/dashboards/`, tested once (`test/chart`), whichever Grafana loads them.
- The implementing change of ADR 0017's stack removes the demo's Grafana values, the `takecare-grafana` namespace, the Grafana and sidecar pins in `hack/versions.env` and their preloaded images, points `dashboards.namespace` and `make demo-screens` at the stack's Grafana, and measures the demo's memory again (spec 04).
- Spec 03 describes the demo's Grafana, its namespace and `make demo-screens` as they are now.

## Rejected alternatives

- **No Grafana in the demo until the embedded stack:** the dashboards would ship with nothing in the demo to show them.
- **The embedded stack first:** a larger change (kube-prometheus-stack, its CRDs in `takecare-crds`, the demo's rules as PrometheusRules, a bench) that the dashboards do not need.
- **Dashboards specific to the demo:** two sets to keep in step, against "no demo-specific code in the roles".
