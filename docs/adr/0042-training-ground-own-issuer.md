# ADR 0042 — The training ground's own issuer: a key per training cluster on the person's machine, public keys only in that cluster, nothing a real install can render; the planted flaw under the same rules (amends ADR 0026's decision 1 for the training ground only)

| | |
|---|---|
| Status | Proposed |
| Date | 2026-12-16 |
| Relates to | ADR 0001, ADR 0019, ADR 0023, ADR 0026, ADR 0027, ADR 0028; specs 13 (§2, §13.1, §13.6), 16 (§6.1, §7, §8), 17 (§12) |

## Context

The training ground (spec 13 §13) gets a command per role in 0.10.0 (spec 13 §13.6). Two of them need something a real install must never hold:

- **`takecare training guide`** holds a conversation with a Guide in the training cluster. A Guide serves a person only with a token of an issuer its approved list names (ADR 0026, spec 16 §6.1): on a real install, the customer's identity provider issues it, and the command runs the person's own token command. A laptop's training cluster has no identity provider, and ADR 0026's decision 1 says TakeCare mints no token and stores no signing key.
- **`takecare training pisteur --plant <check>`** puts a flaw in the demo's application namespace, for the Pisteur to find and for the person to see it found (spec 17 §12).

The product owner's requirements, on 0.10.0's issue #552: every `training` command must act only on the demo training cluster the command created itself; and neither the Pisteur's planted flaw nor the Guide's training token may put a production environment at risk. Each must be impossible to put into a real install, not merely off by default.

**Why "off by default" is not enough.** A feature that is off by default still ships: its template is in every chart, its code path in every operator, and one value turns it on. Values travel. The demo profile is written to be a starting point (`values-demo.yaml`: "The product is the same as in production; only these values differ"), teams copy a working values file from one environment to the next, and a GitOps repository merges what a reviewer did not read line by line. A switch that is false today is one copied line from true. So the boundary must be absence: nothing that ships in a real install, a chart, a value, a template, a CRD or the operator's code, can render the training issuer or the planted flaw.

**What a person who copies the demo's values must get.** Nothing of either. The cases, with what each yields once this ADR is built:

| What is copied into a real install | What it brings of the issuer or the flaw |
|---|---|
| `charts/takecare/values-demo.yaml`, whole | nothing: the demo profile names neither (criteria 31 and 34 render it and check) |
| `helm get values takecare` of a training cluster where `training guide` ran | the Rope's ordinary values (`rope.enabled`, a host under `.training.invalid`, which resolves nowhere, and a TLS Secret name the install does not hold): a Rope that does not come up, and no issuer, since no value names one |
| `demo/manifests`, whole | the demo's roles, the Pisteur among them, read-only: no flaw, no issuer |
| the training cluster's objects, exported by hand (`kubectl get -o yaml`): its approved list, the issuer's Deployment and ConfigMaps | an issuer serving a public key whose private half is on one laptop, in its training state directory, behind a certificate that expires within 24 hours; an audience that names the training cluster; and the approved list must still be merged into the customer's Git through its reviewed pull request (ADR 0019). This is the only path left, and it is a deliberate hand copy of objects, not a copied value |

## Decision

Decisions 1 to 6 are the training issuer's, 7 and 8 the planted flaw's, 9 their proofs, 10 the alignment with ADR 0023.

1. **A narrow exception to ADR 0026's decision 1, for the training ground only.** In a training cluster that `takecare training up` created, and nowhere else, the `takecare` command makes a signing key and signs short-lived tokens for the training Guide. Everywhere else, ADR 0026's decision 1 stands as written: TakeCare mints no token and stores no signing key, and a real Rope's issuers are the customer's.
2. **The key is per training cluster, on the person's machine.** `training up` makes one RSA key for the cluster it creates and writes it to the cluster's state directory (`issuer.key`, mode `0600`), beside its record. It is never sent to the cluster, never printed, never exported by any command, and `training down` deletes it with the state directory.
3. **The cluster holds public keys only.** `training guide` runs the training issuer, a mode of the `demo-app` image, in the demo's namespace: it serves the key's public half (the JWKS, and the discovery document) over HTTPS, and nothing else. It holds no private key and has no token endpoint: it can sign nothing. Its serving certificate is signed by a CA the command makes at each run of `training guide`, valid 24 hours, whose own key is never written; a copied issuer stops being trusted by the gateway within a day.
4. **The token is short-lived and bound to that cluster.** The command signs one in memory for each turn: its subject `training`, its lifetime 5 minutes (under the approved list's 15), its audience `takecare-training-rope-<id>`, where `<id>` is a digest of the cluster's record token, so that a token of one training cluster never matches another's Rope. It is never written to disk, a log, a process argument, an environment variable or the screen.
5. **Only `training guide` creates it, behind the training guard.** The issuer's objects, the approved list naming it and the `TakeCareGuide` `training` are applied by the command, in the training cluster, after the shared guard of spec 13 §13.6.1 has proved the cluster the command's own and running the demo. No chart value, template or operator path renders the issuer; no `TakeCare*` kind and no field is made for it: the training cluster's approved list names it as any approved list names an issuer, and the Rope is turned on there with the chart's ordinary Rope values, none of which names an issuer.
6. **A production Rope never trusts it.** The operator renders a Rope's issuers from the approved list only (ADR 0026, decision 2), which a person writes and merges; it adds none, and has no code that could. The code that makes the key and signs tokens lives in `internal/training`, which only `cmd/takecare` imports: no in-cluster binary, the operator, an add-on or `demo-app` (whose issuer mode serves public keys), imports it.
7. **The planted flaw, under the same rules.** Only `takecare training pisteur --plant <check>` creates it, behind the training guard, in the demo's application namespace. Its objects are fixed in `internal/training`'s code, one set per plantable check (spec 13 §13.6.5), never read from a chart, a value, a template, a scenario file or a manifest, and no operator path creates them. Each carries the label `takecare.agaetis.fr/training-plant`; `--heal`, `reset` and `down` remove them.
8. **Harmless by construction.** A planted Pod is never scheduled and names an image under the reserved `.invalid` domain: nothing runs and nothing is pulled. Nothing planted grants a right, holds a Secret or a credential, or opens a route. The Pisteur itself stays read-only, as in ADR 0028 and spec 17: it finds the flaw, and changes nothing.
9. **The proofs.** Each boundary is proved by a test that fails when it no longer holds (spec 13 §13.6.8):

   | Boundary | Proof |
   |---|---|
   | Every `training` command acts only on the training cluster the command created, running the demo | the shared guard's table test over every subcommand, and its four refusals (no record, a foreign owner token, an API server not on this machine, no `TakeCareDemo`), criteria 19 to 24 |
   | No chart, value or template renders the issuer | `TestChartRendersNoTrainingIssuer`: the default, production and demo profiles rendered hold no issuer, criterion 34 |
   | No chart, value or template renders the planted flaw | `TestChartRendersNoTrainingPlant`, the same three profiles, criterion 31 |
   | No in-cluster binary can make the key, sign a token or plant the flaw | `TestNoInClusterBinaryImportsTraining`: `go list -deps` of every `cmd/` but `cmd/takecare` holds no `internal/training`, criteria 31 and 35 |
   | The cluster holds public keys only, and the token is bound to it | the issuer mode's routes listed; no private key in any object `guide` applies; the audience derived from the record, criterion 33 |
   | A production Rope trusts only the issuers of its approved list | `TestBibIssuersComeFromTheApprovedListOnly`, criterion 35 |
   | The key and the token leave no trace | the outputs, logs and files outside the state directory searched for test values, criterion 36 |

10. **Alignment with ADR 0023.** ADR 0023 names the training ground's own cluster as the command's one other write, through Helm and k3d. The commands of spec 13 §13.6 also write there through the API, with clients fenced request by request (spec 13 §13.1), opened only from the guard's result. These are the training ground's writes, in its own cluster: the write client of §14 keeps its three operations, and its method-set test is unchanged. A person's verdict in the training cluster keeps ADR 0023's form, a `TakeCareVerdict` whose actor the API names. ADR 0023's open question 3 (whether `takecare` creates on-demand runs itself) is answered for the training cluster only: `training maintenance` and `training survey --new` create one, asking first; on every other cluster the answer stays open. ADR 0023 is not edited.

## Consequences

- `takecare training guide` works on a laptop with no identity provider, and never with the person's own token command or credentials.
- The training ground gains a key per cluster on the person's machine. Who reads the state directory can sign tokens for that one training cluster's Rope until `down`: the directory is the person's, at mode `0700`, as its kubeconfig already is.
- The one path left to a real install is a deliberate hand export of the training cluster's objects, merged into the customer's approved list through its reviewed pull request; even then, the key stays on one laptop and the issuer's certificate expires within a day. Whether agentgateway keeps a fetched key once its issuer stops answering is read in agentgateway 1.7.0's documentation and code at TR4c, and the how-to says what it found.
- Spec 13 is amended in the same pull request (§2, §13.1, §13.6). At TR4c, spec 16 §7's first bullet and its §6.1 point at this ADR for the training ground's exception. Spec 17 §12 is amended in the same pull request for `training pisteur`. `AGENTS.md`'s line on the command's writes already covers the training cluster and does not change.
- `demo-app` gains a mode that serves a JWKS and a discovery document from files: code in an image that real installs run when `demo.enabled` is set, which serves only what it is given and holds no key.
- On acceptance, ADR 0026's row in the index notes that its decision 1 is amended for the training ground by this ADR; ADR 0026 itself is not edited.
- Lots: TR4a (the guard, under every command), TR4b (the planted flaw), TR4c (the issuer, after this ADR is accepted), spec 13 §12.

## Rejected alternatives

- **The issuer off by default in the chart** (a value such as `rope.trainingIssuer.enabled`). It would ship in every chart, one copied value from on; the requirement is absence, not a default.
- **The operator renders an inline JWKS for the training Guide.** agentgateway documents its inline JWKS for testing, and the operator would gain a path that writes a key TakeCare chose into a Rope's policy: exactly the path a real install must not have.
- **The training cluster's own ServiceAccount issuer** (a token from the Kubernetes API, as ADR 0030 does for TakeCare's agents). No new key, but the approved list would then name a Kubernetes API server's issuer, and the same entry copied into a real install would point at a real issuer that exists there. The API server's JWKS is also not anonymous by default (ADR 0030's rejected alternatives).
- **The command serves the JWKS from the person's machine** (a listener on the host, reached from k3d). It opens a port on the person's machine for the cluster to call, and crosses the cluster's boundary for nothing the cluster cannot serve itself.
- **A real identity provider in the training cluster** (Dex, Keycloak). It brings a token endpoint, a client secret and a login into the cluster: more to keep, and a token source a copied manifest would carry.
- **The operator refuses an approved-list issuer whose audience says training unless a `TakeCareDemo` exists.** It would add demo-specific code to the operator (`AGENTS.md`: no demo-specific code in the roles), and an operator path that knows of the training issuer, against decision 5.
- **The planted flaw as a scenario file, a values entry or a manifest of `demo/manifests`.** Each ships in the repository's artifacts and can be applied without the guard.
- **The planted flaw applied by the demo's controller in the operator.** An operator path that creates a flaw, in every operator built with the demo controller.
