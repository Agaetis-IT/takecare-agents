Fixed

- `takecare training` writes no file outside its state directory any more: Helm's cache, configuration and data homes and cosign's TUF cache, under your home by default, are set under the training cluster's state directory for the binaries it runs, and `down` removes them with it.
- A Ctrl-C during `takecare training up` no longer leaves a Helm release pending, which made the next `up` fail: the interrupt is forwarded to `helm`, which records its release as failed and ends, and it is killed only after a grace period of 30 seconds. On a release still pending (a `helm` killed before it ended), `up` stops before installing and names the `helm uninstall` or `helm rollback` command, with the training cluster's own kubeconfig, that clears it.
- A Ctrl-C while `takecare training verdict` or `up` waits now says "interrupted" instead of "not Ready after 10m", and a Ctrl-C at the `training verdict`, `training down`, `verdict` or `pause` prompt ends it at once, with nothing written or deleted.
- The `takecare` screens drop the Unicode format characters (bidirectional overrides and isolates, zero-width characters) of the text the cluster holds, besides its control characters, so that a diagnosis cannot be shown reordered.
- `takecare training`'s client may patch only the `TakeCareDemo` besides the server-side applies of `up`, which may reach only the demo's namespace, its Secrets and ConfigMap and the demo's four kinds.
- The `takecare` usage and the how-to list the `training incident`, `follow` and `verdict` commands and the `training down` and `verdict` prompts.
