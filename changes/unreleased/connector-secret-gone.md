Fixed

- A connector whose header Secret or cluster TLS Secret is deleted, or loses its key, no longer keeps its gateway backend: `BackendAccepted` turns False with the reason `SecretMissing` or `TLSMaterialMissing`, and the agents' calls to its tools fail until the Secret is back, which the operator sees within 30 seconds. An error of the API server removes nothing. To rotate a Secret without a gap, update it in place rather than deleting it first.
