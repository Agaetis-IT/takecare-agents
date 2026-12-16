Upgrade note

- The roles' kagent `RemoteMCPServer`s change names once, from `<agent>-<connector>` to `<agent>-<hash>-<connector>`: the first render after the upgrade writes the new ones, switches each `Agent` to them and deletes the old ones. A script or a dashboard that reads a role's tool server by its name should select it by its label `takecare.agaetis.fr/agent` and read the connector from its URL instead.
