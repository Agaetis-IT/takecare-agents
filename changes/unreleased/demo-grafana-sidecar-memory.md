Fixed

- The demo's Grafana dashboards sidecar (`grafana-sc-dashboard`) was killed out of memory within seconds of every start, under its 96 MiB limit, and looped in back-off: the sidecar is Python and loading its modules alone peaks at about 106 MiB. It now requests 96 MiB with a 192 MiB limit, and the demo's Grafana pod is bounded at 704 MiB instead of 608 MiB. Grafana itself was never killed. The end-to-end run now fails if either container restarts.
