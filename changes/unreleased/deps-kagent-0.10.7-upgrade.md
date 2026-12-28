Upgrade note

- With kagent 0.10.7, an agent's MCP client follows a redirect only on the same scheme, host and port, or from `http` to `https` on the same host; any other redirect fails the call. This matters for a kagent `RemoteMCPServer` of your own whose server redirects elsewhere: give its `url` the redirect's target. A `TakeCareConnector` needs no change: the operator already follows no redirect when it checks one, so a connector whose server redirects is `Ready=False` (`Unreachable`) until its `url` is the final one.
