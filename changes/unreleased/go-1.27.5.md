Security

- The operator, the `takecare` command and our MCP servers are built with Go 1.27.5 (was 1.27.4) and `golang.org/x/net` v0.64.0 (was v0.63.0), which fix GO-2026-7051 (CVE-2026-97044, excessive CPU in IDNA processing, `net/http` and `golang.org/x/net/idna`) and GO-2026-7052 (CVE-2026-97047, excessive CPU when `ReverseProxy` forwards many trailers, `net/http/httputil` and `golang.org/x/net/http2`), both found reachable from our code by govulncheck.
