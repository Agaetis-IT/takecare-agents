Upgrade note

- Every role's `spec.contentTools` entry is now at most 128 characters, MCP's longest tool name. Shorten any longer entry before upgrading: the API server may refuse a later change of a role stored with one.
