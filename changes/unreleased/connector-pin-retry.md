Fixed

- A Ready connector whose tool set got no digest because one call of its discovery failed, or because two answers differed during a server's rollout (`ToolsVary`), is read again after 30 seconds. Before, `status.toolsDigest` stayed empty for ten minutes, and an equipment list in `Enforce` refused the server meanwhile.
- The message of a connector's `ToolsPinned` condition puts a server's own text on one line, without control characters and cut at 512 bytes, as its `Reachable` condition already did.
