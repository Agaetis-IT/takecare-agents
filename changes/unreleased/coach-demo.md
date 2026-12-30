Added

- The demo plays a peak for the Coach (spec 19 §13): `make demo-scenario SCENARIO=peak-ceiling`, then `make demo-incident`. While that scenario is selected, the demo's namespace also holds `checkout-api` with its autoscaler, two disruption budgets and a quota; the incident lowers the autoscaler's maximum and the quota, and `checkout-api` plays a peak of 15 minutes. The other scenarios do not change, and `takecare training` does not offer this one. The demo's Kubernetes connector now also reads PodDisruptionBudgets.
- `make demo-bench-coach N=5` scores the Coach's peak reviews with a real model on `peak-ceiling`, or, with `BENCH_SCENARIO`, on `peak-ready` (the same peak, with room for it) and `peak-mute-metrics` (metrics the Coach cannot read). A pass costs two model runs; `BENCH_MAX_COST` caps the series.
- The scenario format (spec 14 §3.7) takes the Coach's blind spots, written without a Map key and matched by their reason.
