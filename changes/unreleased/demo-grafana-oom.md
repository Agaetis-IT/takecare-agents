Fixed

- `make demo-up` no longer times out on the demo's Grafana: it was limited to 256 MiB of memory, under Grafana's documented minimum of 512 MB, and was killed out of memory at start. Its limit is now 512 MiB and its request 256 MiB.
