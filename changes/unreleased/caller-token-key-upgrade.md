Upgrade note

- A log query or an alert that read `takecare.caller` in the Rope Gateway's journal (its access log) must read `takecare.caller_identity` instead: the caller's token issuer and subject moved to that key, and the journal's lines no longer carry `takecare.caller`.
