# The Pisteur's bench

Spec 17 §13. A deterministic bench with no model: the Pisteur calls none.

```bash
make pisteur-bench        # both profiles on k3d, about half an hour; needs a fresh cluster
make pisteur-bench-down   # delete the cluster
go test ./test/pisteur/   # the fixtures against the catalogue, no cluster (part of make test)
```

In CI it runs whole at each release candidate's tag, where it gates the final tag (`docs/release.md`), by hand on any ref (`gh workflow run pisteur-bench.yaml --ref <ref>`), and on the pull requests that touch the Pisteur itself; it is not a required check (spec 17 §13).

It shares the demo's k3d cluster name and kubeconfig (`bin/takecare-demo.kubeconfig`), so it does not run beside `make demo-up` or `make e2e`, and never touches your kube context.

## What it asserts

- **A healthy platform gives no finding.** The demo profile and the chart's default profile, each swept twice with `addons.kubernetes.readRBAC` off, then on. The blind spots are those of `healthy.yaml`, check by check and reason by reason; any other blind spot, and any finding, fails. One exception, asserted exactly: the bench installs the chart from the tree, which names TakeCare's own images by tag, so SUP-01 reports the Services `healthy.yaml` lists per profile, and only them. A released chart shows none (`test/chart`).
- **Each fixture gives exactly its finding.** On the demo profile with `readRBAC` on, each case of `fixtures/` is applied alone. The sweep must then be the healthy platform's plus the case's `expected.yaml`: the check, the family, the severity, the object, each piece of evidence (object, field, reason), the marker, the remedy, and the whole table of checks. Once the case is removed, the platform must be healthy again.

## A case

A directory under `fixtures/`, named after its check; two directories under it when the check has reasons the bars must tell apart.

| File | What |
| --- | --- |
| `objects.yaml` | the objects that make the platform vulnerable, applied and then deleted |
| `ranger-patch.json` | a merge patch of `TakeCareRanger` `main`, when the flaw is the Ranger's own spec; its spec is put back after |
| `expected.yaml` | `findings`: the case's check's first, then any other its objects give (a customer's agent is also AGT-02's) |

A result stands only when two sweeps in a row match what is expected and report the same thing (ids, first-seen dates, order, the checks' table): a platform still moving can match once in passing. A check's blind-spot reasons are compared in the order `healthy.yaml` writes them, which is the Pisteur's.

Rules the unit tests hold a case to:

- its directory holds these files and nothing else, and its `expected.yaml`: a file under another name fails the load;
- its objects live in `pisteur-bench`, or in TakeCare's two namespaces under a name that says `bench`;
- no Secret, and no image that can be pulled: an agent's pod names an image under the reserved `.invalid` domain and selects a node that does not exist, since the Pisteur reads objects and nothing has to run;
- its expectation is one the catalogue can produce (family, severity, a reason its check admits, the how-to's anchor);
- every object is one the pinned CRDs admit, with no unknown field (`test/chart`, `TestPisteurBenchObjectsAgainstTheCRDs`).

A check added to the catalogue without its fixture fails `go test ./test/pisteur/`.

## The other files

| File | What |
| --- | --- |
| `healthy.yaml` | the healthy platform's blind spots per `readRBAC` setting, and the tree install's own images per profile |
| `values-demo.yaml`, `values-default.yaml` | the bench's values over each profile, and why |
| `pisteur-demo.yaml`, `pisteur-default.yaml` | the bench's Pisteur (and, on the default profile, one Doc) |
| `base.yaml` | the egress policy every fixture's agent shares |
| `bench.go` | reading the cases and comparing a sweep with them |
| `cluster_test.go` | the run on a cluster (the `pisteurbench` tag; `hack/pisteur-bench.sh` sets it up) |
