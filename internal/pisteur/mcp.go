// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"cmp"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// WriteVerbs are the verbs MCP-04 reads at the start of a tool's name,
// followed by _ or - (spec 17 §5.1).
var WriteVerbs = []string{"create", "delete", "update", "patch", "apply", "exec", "scale", "restart", "rollout", "drain", "cordon", "write", "put", "post", "send", "merge"}

// operatorPods are the labels of the operator's pods, as the chart's
// add-ons' ingress policies select them.
var operatorPods = map[string]string{labelAppName: "takecare", "app.kubernetes.io/component": "operator"}

// labelAppName is the recommended label naming an application.
const labelAppName = "app.kubernetes.io/name"

// connectorKind is the kind of a TakeCareConnector, in an evidence's ref.
const connectorKind = "TakeCareConnector"

// AddonServicePrefix starts the name of an add-on's Service, in the
// operator's namespace (the chart's add-ons, connector.AddonURL).
const AddonServicePrefix = "takecare-addon-"

// ConnectorServices maps each Service of the operator's namespace a
// connector names, by its add-on or by its URL's host, to that connector.
func ConnectorServices(inv *Inventory) map[string]string {
	out := map[string]string{}
	for _, name := range sortedKeys(inv.Connectors) {
		c := inv.Connectors[name]
		switch {
		case c.Spec.MCP.Addon != "":
			out[AddonServicePrefix+c.Spec.MCP.Addon] = name
		case c.Spec.MCP.URL != "":
			if svc, ns, _, ok := service(c.Spec.MCP.URL); ok && ns == inv.OperatorNamespace {
				if _, taken := out[svc]; !taken {
					out[svc] = name
				}
			}
		}
	}
	return out
}

// ConnectorNaming is the connector whose URL names a Service of a
// namespace other than the operator's, the first by name; empty when none.
func ConnectorNaming(inv *Inventory, svc, namespace string) string {
	for _, name := range sortedKeys(inv.Connectors) {
		if s, ns, _, ok := service(inv.Connectors[name].Spec.MCP.URL); ok && s == svc && ns == namespace {
			return name
		}
	}
	return ""
}

// ConnectorOf is the connector a RemoteMCPServer's URL reaches: a role's
// MCP route at the gateway (routes.MCPPath, /mcp/<namespace>/<role>/<connector>),
// a connector's own URL, or a Service a connector names. Empty when none.
func ConnectorOf(inv *Inventory, raw string, services map[string]string) string {
	if inv.Platform != nil && inv.Platform.GatewayURL != "" && sameOrigin(raw, inv.Platform.GatewayURL) {
		if u, err := url.Parse(raw); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) == 4 && parts[0] == "mcp" && parts[1] == inv.OperatorNamespace && inv.Connectors[parts[3]] != nil {
				return parts[3]
			}
		}
		return ""
	}
	for _, name := range sortedKeys(inv.Connectors) {
		if inv.Connectors[name].Spec.MCP.URL == raw {
			return name
		}
	}
	if svc, ns, _, ok := service(raw); ok && ns == inv.OperatorNamespace {
		return services[svc]
	}
	return ""
}

// ServiceOf reads a URL whose host is <service>.<namespace>.svc[.<cluster
// domain>]: the Service's name and namespace.
func ServiceOf(raw string) (name, namespace string, ok bool) {
	name, namespace, _, ok = service(raw)
	return name, namespace, ok
}

// mcpChecks runs MCP-01 and MCP-03 on every MCP server, MCP-02 on every
// URL a connector or a RemoteMCPServer names, and MCP-04 on every
// connector's discovered tools.
func mcpChecks(inv *Inventory) []v1alpha1.PisteurFinding {
	var out []v1alpha1.PisteurFinding
	for i := range inv.MCPServers {
		s := &inv.MCPServers[i]
		out = appendIf(out, v1alpha1.CheckMCP01, s.Ref, exposed(inv, s))
		if s.URL != "" && plainOutside(s.URL) {
			out = appendIf(out, v1alpha1.CheckMCP02, s.Ref, evidence(s.Ref, s.Field, v1alpha1.ReasonSchemeHTTP))
		}
		if s.Connector == "" {
			out = appendIf(out, v1alpha1.CheckMCP03, s.Ref, evidence(s.Ref, s.Field, v1alpha1.ReasonNotInConnectors))
		}
	}
	for _, name := range sortedKeys(inv.Connectors) {
		c := inv.Connectors[name]
		ref := v1alpha1.ObjectReference{Group: v1alpha1.GroupVersion.Group, Kind: connectorKind, Namespace: c.Namespace, Name: c.Name}
		if c.Spec.MCP.URL != "" && plainOutside(c.Spec.MCP.URL) {
			out = appendIf(out, v1alpha1.CheckMCP02, ref, evidence(ref, "spec.mcp.url", v1alpha1.ReasonSchemeHTTP))
		}
		out = appendIf(out, v1alpha1.CheckMCP04, ref, writeAsRead(ref, c))
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// exposed is MCP-01: a pod of the server that no ingress NetworkPolicy
// selects, or a selecting policy that admits a source other than the
// gateway's pods and the operator's. Ingress policies add up: one admitting
// more is enough.
func exposed(inv *Inventory, s *MCPServer) []v1alpha1.FindingEvidence {
	var ev []v1alpha1.FindingEvidence
	seen := map[string]bool{}
	add := func(e v1alpha1.FindingEvidence) {
		if k := e.Ref.Kind + "/" + e.Ref.Name + "/" + e.Field; !seen[k] {
			seen[k] = true
			ev = append(ev, e)
		}
	}
	sources := []map[string]string{operatorPods}
	if inv.Platform != nil && inv.Platform.Gateway != "" {
		sources = append(sources, map[string]string{labelGatewayName: inv.Platform.Gateway})
	}
	for _, p := range s.Pods {
		selecting := 0
		for i := range inv.NetworkPolicies {
			np := &inv.NetworkPolicies[i]
			if np.Namespace != p.Namespace || !governsIngress(np) || !selects(&np.Spec.PodSelector, p.Labels) {
				continue
			}
			selecting++
			ref := v1alpha1.ObjectReference{Group: "networking.k8s.io", Kind: "NetworkPolicy", Namespace: np.Namespace, Name: np.Name}
			for i, rule := range np.Spec.Ingress {
				if len(rule.From) == 0 {
					add(v1alpha1.FindingEvidence{Ref: ref, Field: fmt.Sprintf("spec.ingress[%d]", i), Reason: v1alpha1.ReasonIngressFromOther})
					continue
				}
				for j, peer := range rule.From {
					if !fromAdmitted(peer, np.Namespace, inv.OperatorNamespace, sources) {
						add(v1alpha1.FindingEvidence{Ref: ref, Field: fmt.Sprintf("spec.ingress[%d].from[%d]", i, j), Reason: v1alpha1.ReasonIngressFromOther})
					}
				}
			}
		}
		if selecting == 0 {
			add(v1alpha1.FindingEvidence{Ref: podRef(p.Namespace, p.Name), Field: "metadata.labels", Reason: v1alpha1.ReasonNoIngressPolicy})
		}
	}
	return ev
}

// governsIngress says whether a policy restricts ingress: Ingress among
// its policyTypes, or none written (the API's default).
func governsIngress(np *networkingv1.NetworkPolicy) bool {
	return len(np.Spec.PolicyTypes) == 0 || slices.Contains(np.Spec.PolicyTypes, networkingv1.PolicyTypeIngress)
}

// fromAdmitted says whether one peer of an ingress rule selects only the
// gateway's pods or the operator's, in the operator's namespace. An address
// range, or a namespace not named by its kubernetes.io/metadata.name label,
// admits other sources.
func fromAdmitted(peer networkingv1.NetworkPolicyPeer, policyNS, operatorNS string, sources []map[string]string) bool {
	if peer.IPBlock != nil {
		return false
	}
	ns, ok := policyNS, true
	if peer.NamespaceSelector != nil {
		ns, ok = namespaceByName(peer.NamespaceSelector)
	}
	if !ok || ns != operatorNS {
		return false
	}
	return slices.ContainsFunc(sources, func(want map[string]string) bool { return narrows(peer.PodSelector, want) })
}

// plainOutside is MCP-02's rule: an http:// URL to a host outside the
// cluster. A host is in the cluster when it is a Service's short name (no
// dot) or <service>.<namespace>.svc[.<cluster domain>]; anything else, an
// address and a two-label name included, is outside. The host is read in
// lower case.
func plainOutside(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(h); ip != nil {
		// A loopback address never leaves the pod: the Bib sidecar's
		// (ADR 0030) carries the agent's calls to the gateway in-cluster.
		return !ip.IsLoopback()
	}
	parts := strings.Split(h, ".")
	return len(parts) != 1 && (len(parts) < 3 || parts[2] != "svc")
}

// writeAsRead is MCP-04: a discovered tool classed read whose name starts
// with a write verb. The class's source picks the reason: a person's
// override to read, or the server's own annotations. The overrides come
// first: they set the finding's severity.
func writeAsRead(ref v1alpha1.ObjectReference, c *v1alpha1.TakeCareConnector) []v1alpha1.FindingEvidence {
	var ev []v1alpha1.FindingEvidence
	for i, t := range c.Status.Tools {
		if t.Class != v1alpha1.ToolRead || !writeVerbName(t.Name) {
			continue
		}
		reason := v1alpha1.ReasonWriteVerbName
		if t.Source == v1alpha1.ToolSourceOverride {
			reason = v1alpha1.ReasonOverriddenToRead
		}
		ev = append(ev, v1alpha1.FindingEvidence{Ref: ref, Field: "status.tools[" + fieldKey(t.Name, i) + "]", Reason: reason})
	}
	slices.SortStableFunc(ev, func(a, b v1alpha1.FindingEvidence) int {
		return cmp.Compare(rank(a.Reason), rank(b.Reason))
	})
	return ev
}

func rank(r v1alpha1.FindingReason) int {
	if r == v1alpha1.ReasonOverriddenToRead {
		return 0
	}
	return 1
}

// writeVerbName says whether a tool's name starts with a write verb
// followed by _ or -, whatever its case.
func writeVerbName(name string) bool {
	n := strings.ToLower(name)
	return slices.ContainsFunc(WriteVerbs, func(v string) bool {
		rest, ok := strings.CutPrefix(n, v)
		return ok && (strings.HasPrefix(rest, "_") || strings.HasPrefix(rest, "-"))
	})
}
