Upgrade note

- Label each Secret a url connector names in `headersFrom` with its connector's name. Set the label BEFORE upgrading: the previous version ignores it, so the connector keeps working through the upgrade. Until it is set, the new version leaves the connector `Ready=False`, reason `SecretNotAllowed`, with no gateway backend. List the connectors concerned, then label each of their Secrets:

  ```bash
  kubectl -n <release namespace> get takecareconnector -o jsonpath='{range .items[?(@.spec.mcp.headersFrom)]}{.metadata.name}{": "}{.spec.mcp.headersFrom[*].secretKeyRef.name}{"\n"}{end}'
  kubectl -n <release namespace> label secret <name> takecare.agaetis.fr/connector-credential=<connector>
  ```

  A Secret the platform uses itself (a provider key, an add-on's token, the alert intake's token, a Gateway's TLS certificate), or one whose type is not `Opaque`, cannot be a header: give the connector an `Opaque` Secret of its own.
- A url connector with `headersFrom` over plain `http` is `Ready=False`, reason `SecretNotAllowed`, and must move to an `https://` url: the API refuses any change to its spec until it does. Upgrade the `takecare-crds` chart first, as usual.
- A cluster connector whose `alertTokenSecretRef` is a platform Secret or a connector's header credential, or holds a value the intake or an older connector already holds, goes `Ready=False`, reason `AlertTokenNotAllowed`, and its cluster is no longer read: give that cluster a token of its own. The generated RBAC is unchanged.
