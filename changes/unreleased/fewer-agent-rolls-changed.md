Changed

- The Pisteur's AGT-04 reads the connector of a role's tool server from the `RemoteMCPServer`'s URL. A server it cannot find is read from its name, in the new form `<agent>-<hash>-<connector>` or in 0.9.0's `<agent>-<connector>`; a server whose name names no known connector now counts every tool on it as `act`, reported as `ClassAboveLevel` below `Expert`, where it was skipped before.
