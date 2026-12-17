Changed

- The Pisteur's AGT-04 places a role's tool server only by the URL of the `RemoteMCPServer` it collected in the agent's namespace, never by its name. It now flags the tools of a server it cannot place by URL (another kind or namespace, not found, or a URL that reaches no connector), each counted as `act` and reported as `ClassAboveLevel` below `Expert`, where it skipped them before, and an empty `toolNames` on such a server, which gives the agent every tool of it.
