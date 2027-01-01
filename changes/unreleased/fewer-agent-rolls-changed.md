Changed

- The Pisteur's AGT-04 places a role's tool server only by its URL, when that URL is the role's own MCP route exactly as the operator writes it, never by its name. It now fails closed on every other server and on a tool entry that names no server: their tools are each counted as `act` and reported as `ClassAboveLevel` below `Expert`, where it skipped them before. An empty `toolNames`, which gives the agent every tool of the server, is reported whatever the server.
