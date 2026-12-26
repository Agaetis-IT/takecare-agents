Upgrade note

- With kagent 0.10.7, an agent's MCP client follows a redirect only on the same scheme, host and port, or from `http` to `https` on the same host; any other redirect fails the call. TakeCare's own agents call their connectors through the gateway and are not affected unless a customer's MCP server answers with a redirect: give the connector's `url` the redirect's target. A kagent `RemoteMCPServer` of your own that redirects elsewhere needs the same change.
