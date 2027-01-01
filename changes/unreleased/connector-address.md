Fixed

- A connector's `mcp.url` is read the same way by the operator and the gateway: one host, one port and one path for both. An IPv6 address in brackets now works, and an escaped path reaches the server as written. An address that is not valid is refused before any call, with a message that does not repeat it.
