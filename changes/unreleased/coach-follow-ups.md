Fixed

- The Coach's review resumed after a restart waits for its metrics route to open, within the time of its proof, so that the record of a past peak keeps its load. A review whose record the API server refused says so, in its reason and in its condition `RecordKept`.
- The Coach shares the 64 MiB of answers a review reads between the namespaces of its scope, an equal part each, and what the small ones leave goes to the larger ones. One call to a connector reads at most 8 MiB over all its responses, then ends, and its answer is said cut.
- The operator's MCP client no longer opens the optional event stream for server notifications, which it does not use: a call to a connector takes one request less, and does not wait for that stream.
- The Coach reads a request of zero that a `VerticalPodAutoscaler` replaces as the request it recommends, and a recommendation of zero as none. It refuses a connector whose name is not a DNS name.
