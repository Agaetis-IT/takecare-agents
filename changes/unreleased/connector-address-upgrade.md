Upgrade note

- Check the `mcp.url` of your `TakeCareConnector`s before upgrading. An address with a user or a password, a query (`?`) or a fragment (`#`), or whose host or port is not valid, is now refused: a connector that works today with such an address stops at the upgrade, with `Reachable` and `BackendAccepted` False, reason `AddressNotValid`, and the agents no longer reach its server. Give the address without them, and put a credential in a Secret that `headersFrom` names.
