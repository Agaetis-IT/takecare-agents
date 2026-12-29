# Answers of the kubernetes add-on, as pinned, for the Coach's collector

These files are the `result` of real `tools/call` answers of
containers/kubernetes-mcp-server **v0.0.67**, built from its module source
at the tag, run with the add-on's settings (`read_only`,
`disable_destructive`, `toolsets = ["core"]`, `list_output` left at its
default, `table`, the denied Secret kind). They were captured on 2026-12-26
against an envtest API server (Kubernetes 1.37.0) holding the CRD of the
Vertical Pod Autoscaler 1.8.1 (`deploy/vpa-v1-crd-gen.yaml` at the tag
`vertical-pod-autoscaler-1.8.1`) and the objects of `objects.yaml`, whose
statuses are written by hand: no controller ran.

| File | Call | Shape |
|---|---|---|
| `list-<Kind>.json` | `resources_list` of each of the collector's seven kinds in `demo-apps` | a text table and `structuredContent.items`: the printer's columns, no spec field |
| `get-<Kind>-<name>.json` | `resources_get` of each object | the whole object as YAML text and `structuredContent`, a workload's literal environment values included |
| `empty.json` | `resources_list` of a kind with no object | empty text, no `structuredContent` |
| `not-found-Deployment.json` | `resources_get` of an object that is not there | `isError`, "… not found" |
| `forbidden-list-PodDisruptionBudget.json`, `forbidden-get-PodDisruptionBudget.json` | the same calls by a user with no rule | `isError`, "… is forbidden: …" |
| `not-served-VerticalPodAutoscaler.json` | `resources_list` before the CRD is installed | `isError`, "no matches for kind" |

The answers on NodePools, `list-NodePool.json` and `get-NodePool-<name>.json`,
were captured the same way on 2026-12-29, without a namespace, on an API
server holding the NodePool CRD of Karpenter's AWS provider v1.15.4
(`karpenter.sh/v1`) and the objects of `nodepools.yaml`, whose statuses are
written by hand too: no Karpenter ran.

`objects.yaml` also feeds the case runner (`collecttest`), whose derived
answers must give the same review as these files.

When the add-on's pin (`KUBERNETES_MCP_SERVER_IMAGE` in `hack/versions.env`)
changes, recapture these files the same way.
