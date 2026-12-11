Upgrade note

- Label each Secret a url connector names in `headersFrom` with its connector's name, `kubectl -n <release namespace> label secret <name> takecare.agaetis.fr/connector-credential=<connector>`; until then the connector is `Ready=False`, reason `SecretNotAllowed`, and has no gateway backend. A Secret the platform uses itself (a provider key, an add-on's token, the alert intake's token) cannot be a header: give the connector a Secret of its own.
- A url connector with `headersFrom` over plain `http` must move to an `https://` url: the API refuses any change to its spec until it does. Upgrade the `takecare-crds` chart first, as usual.
- A cluster connector whose `alertTokenSecretRef` is a platform Secret, or holds a value the intake or an older connector already holds, goes `Ready=False`, reason `AlertTokenNotAllowed`: give that cluster a token of its own. The generated RBAC is unchanged.
