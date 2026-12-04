Added

- A Guide's `RopeReady` is False with reason `PolicyPartiallyValid` when the gateway accepts the Rope's Bib policy only in part (agentgateway's reason `PartiallyValid`), for example while an issuer's keys are not fetched yet or cannot be fetched, or its CA does not sign its host: the gateway then refuses that issuer's callers, the others stay served. The condition carries the gateway's message on one printable line, bounded.
