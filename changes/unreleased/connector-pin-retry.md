Fixed

- A Ready connector whose tool set got no digest because the second `tools/list` of the discovery round failed is read again after 30 seconds, then after as long as the failures have lasted, up to the normal ten minutes; before, one failed call left `status.toolsDigest` empty for ten minutes, and an equipment list in `Enforce` refused the server meanwhile. When the two answers differed (`ToolsVary`), as during a server's rollout, the connector is read again once after 30 seconds. A digest is still published only when two sessions give the same one.
- The message of a connector's `ToolsPinned` condition puts a server's own text (the second session's error, a tool's name) on one line, without control characters and cut at 512 bytes, as its `Reachable` condition already did.
