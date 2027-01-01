Changed

- The Prometheus add-on runs mcp-prometheus v0.17.0 (was v0.11.11), which serves MCP without sessions. Its nineteen read-only tools keep their names; `get_alertmanager_alerts` gains a `limit` argument, `find_series` and `list_label_values` follow the `limit` they are given, and a query option the server cannot parse is refused instead of ignored. The server follows no redirect from Prometheus. Its readiness probe is now on its MCP port (8080), and port 9091 is gone with the metrics it served. Its tools' descriptions and hints change, and so does its tool-set digest.
