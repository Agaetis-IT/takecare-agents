{{/*
The read-only rules of the kubernetes MCP server's ServiceAccount in each
namespace it reads, with the extra resources given (a list of {group,
resource}). Shared by the takecare chart's kubernetes add-on and the
takecare-cluster chart: `make chart-sync` copies this file to
charts/takecare-cluster/templates/ and `--check` fails on drift. Never
Secrets, pods/exec, pods/attach, pods/portforward, a write verb or a
wildcard (read-only guard, spec 04). Each extra resource is checked
before it is written, quoted: a resource name and an optional
subresource, a group name or empty, lower case, nothing a list or a
wildcard could hide in.
*/}}
{{- define "takecare.kubernetes.rules" -}}
{{- range $r := . }}
{{- $group := $r.group | default "" | toString }}
{{- $resource := $r.resource | default "" | toString }}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(/[a-z]+)?$" $resource) }}
{{- fail (printf "extraResources: resource %q is not a resource name (lower case letters, digits and dashes, an optional /subresource)" $resource) }}
{{- end }}
{{- if not (regexMatch "^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*)?$" $group) }}
{{- fail (printf "extraResources: group %q is not an API group name (empty for the core group)" $group) }}
{{- end }}
{{- if has $resource (list "secrets" "pods/exec" "pods/attach" "pods/portforward" "serviceaccounts/token" "nodes/proxy") }}
{{- fail (printf "extraResources: %s/%s is refused by the read-only guard (spec 04)" ($group | default "core") $resource) }}
{{- end }}
{{- end }}
- apiGroups: [""]
  resources: [pods, pods/log, pods/status, events, services, endpoints, persistentvolumeclaims, serviceaccounts, replicationcontrollers, limitranges, resourcequotas]
  verbs: [get, list, watch]
- apiGroups: [apps]
  resources: [deployments, replicasets, statefulsets, daemonsets]
  verbs: [get, list, watch]
- apiGroups: [batch]
  resources: [jobs, cronjobs]
  verbs: [get, list, watch]
- apiGroups: [events.k8s.io]
  resources: [events]
  verbs: [get, list, watch]
- apiGroups: [autoscaling]
  resources: [horizontalpodautoscalers]
  verbs: [get, list, watch]
- apiGroups: [networking.k8s.io]
  resources: [ingresses, networkpolicies]
  verbs: [get, list, watch]
- apiGroups: [metrics.k8s.io]
  resources: [pods]
  verbs: [get, list]
{{- range $r := . }}
- apiGroups: [{{ $r.group | default "" | quote }}]
  resources: [{{ $r.resource | quote }}]
  verbs: [get, list, watch]
{{- end }}
{{- end -}}

{{/*
The nodes opt-in's one rule (readNodes, spec 12 §4), cluster-wide: get,
list and watch on nodes, never a subresource (nodes/proxy, nodes/stats,
nodes/log reach the kubelet's API). Shared by both charts like the rules
above.
*/}}
{{- define "takecare.kubernetes.nodeRules" -}}
- apiGroups: [""]
  resources: [nodes]
  verbs: [get, list, watch]
{{- end -}}

{{/*
The node pools opt-in's one rule (readNodePools, spec 19 §4.1),
cluster-wide: get, list and watch on Karpenter's NodePools, no other kind
of its group and no subresource. Shared by both charts like the rules
above.
*/}}
{{- define "takecare.kubernetes.nodePoolRules" -}}
- apiGroups: [karpenter.sh]
  resources: [nodepools]
  verbs: [get, list, watch]
{{- end -}}

{{/*
The RBAC opt-in (readRBAC, spec 17 §8): the Roles and RoleBindings of each
namespace the server reads, added to its Role there, and, cluster-wide in
a ClusterRole of its own, the ClusterRoles and ClusterRoleBindings. get
and list only, never watch: the server lists and gets, and watches
nothing. Names and rules, never a Secret's content. Shared by both charts
like the rules above.
*/}}
{{- define "takecare.kubernetes.rbacRules" -}}
- apiGroups: [rbac.authorization.k8s.io]
  resources: [roles, rolebindings]
  verbs: [get, list]
{{- end -}}

{{- define "takecare.kubernetes.clusterRBACRules" -}}
- apiGroups: [rbac.authorization.k8s.io]
  resources: [clusterroles, clusterrolebindings]
  verbs: [get, list]
{{- end -}}

{{/*
The values that turn something on or off, by their path, are booleans: a
template takes "false" or 1 for true, and Helm leaves on a subchart whose
condition is not a boolean. "optIns" are read by our templates alone: an
absent one (null, or an upgrade with the values of an older release) is
off. "required" have no safe absence: a subchart's condition, which Helm
then takes as on, and what is on by default. The value is not repeated.
Shared by both charts like the rules above.
*/}}
{{- define "takecare.kubernetes.booleans" -}}
{{- $root := . }}
{{- range $path := concat .optIns .required }}
{{- $value := $root.values }}
{{- range $key := splitList "." $path }}
{{- $value = index ($value | default dict) $key }}
{{- end }}
{{- $absent := kindIs "invalid" $value }}
{{- if not (or (kindIs "bool" $value) (and $absent (not (has $path $root.required)))) }}
{{- fail (printf "%s must be true or false, without quotes (got %s): Helm can read any other value as the opposite" $path ($absent | ternary "no value" (printf "a %s" (kindOf $value)))) }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
The kubernetes-mcp-server's own locks (v0.0.67, docs/configuration.md),
whatever a caller sends (spec 05): kubeconfig always uses the server's own
account, never a caller's Authorization or kubernetes-authorization bearer;
the tools our read-only RBAC can never serve are not offered; Secrets are
refused by the server itself, under the RBAC that already denies them.
*/}}
{{- define "takecare.kubernetes.hardening" -}}
cluster_auth_mode = "kubeconfig"
disabled_tools = ["nodes_log", "nodes_stats_summary", "nodes_top", "projects_list"]
{{- end }}

{{- define "takecare.kubernetes.deniedResources" -}}
[[denied_resources]]
group = ""
version = "v1"
kind = "Secret"
{{- end }}
