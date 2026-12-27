# Answers of the prometheus add-on, as pinned, for the Coach's collector

`answers.yaml` holds the text of real `execute_query` answers of
giantswarm/mcp-prometheus **0.17.0** (`MCP_PROMETHEUS_IMAGE` in
`hack/versions.env`) in front of Prometheus **v3.15.0**, the version of the
chart `PROMETHEUS_CHART_VERSION` pins. Each key is a namespace and a query of
the catalogue (`queries.yaml`), over two hours of synthetic samples, one a
minute, that `prometheus_data_test.go` writes with the staleness markers a
scrape leaves. The rows are sorted here: Prometheus gives them in no order.

What the answers show, and `TestCoachQueriesOnPrometheus` checks:

| Case | Answer |
|---|---|
| no series | `Result:` and nothing after it, not an error |
| two kube-state-metrics at one minute of the window (`twin`, its own rollout) or all along (`pair`) | an error, "found duplicate series for the match group", from every query that joins a pod to its Deployment there |
| one kube-state-metrics after another (`heir`) | `Q-HPA` and `Q-QUO` keep the `instance` label: one row each, the steps shared between them |
| more series than `limit` | exactly `limit` rows and no mark: the add-on logs Prometheus' warnings and does not return them |
| more than 50,000 characters | whole rows, then a notice that starts with `RESULT TRUNCATED` (`long's end`) |
| samples in a part of the window only | the same shape as for the whole of it |
| a quota whose `hard` is zero | `NaN` when nothing is used, `+Inf` when something is |

The test needs Docker and is not part of `make test`. To check the queries
again, or to record the answers with `-update` when either version or the
catalogue changes:

```bash
PROMETHEUS_IMAGE=prom/prometheus:v3.15.0 go test -count=1 -tags guardcorpus \
  -run TestCoachQueriesOnPrometheus ./internal/coach/collect/
```
