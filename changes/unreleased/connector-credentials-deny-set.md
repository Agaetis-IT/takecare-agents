Changed

- A url connector's header Secret is also refused, with its label or not, when a Gateway of the operator namespace names it as TLS material (the Rope's certificate, for one) or when its type is not `Opaque` (TLS keys, service account tokens, Helm releases, registry credentials) (ADR 0037).
- A url connector stored with `headersFrom` over plain `http` before the API refused it sends none of its headers: `Ready=False`, reason `SecretNotAllowed`, no gateway backend. It keeps the `connector-credential-in-clear-text` production gap.
- A cluster connector's `alertTokenSecretRef` is refused when it is a connector's header credential, named in `headersFrom` or carrying the `takecare.agaetis.fr/connector-credential` label: `Ready=False`, reason `AlertTokenNotAllowed`.
- A connector that sends a credential is checked again at once when the platform's models, a Deployment's Secrets or a Gateway of the operator namespace change, not at its next discovery.
