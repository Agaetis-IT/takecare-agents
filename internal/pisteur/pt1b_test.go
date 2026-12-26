// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"slices"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	fieldAddonLabels = "metadata.labels"
	fieldRule0       = "roleRef.rules[0]"
	rogueServer      = "rogue-mcp"
	resSecrets       = "secrets"
	outsideHTTPS     = "https://mcp.example.com/mcp"
	nameOther        = "other"
)

func reasonsOf(r ...v1alpha1.FindingReason) []v1alpha1.FindingReason { return r }

// addonPod is the kubernetes add-on's pod in the healthy platform.
func addonPod(inv *Inventory) *Pod { return &inv.MCPServers[0].Pods[0] }

// bindAddon binds the add-on's ServiceAccount to a role.
func bindAddon(kind, role string) func(*Inventory) {
	return func(inv *Inventory) {
		inv.RoleBindings = append(inv.RoleBindings, roleBinding("extra", opNS, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService}, kind, role))
	}
}

// grant adds a rule to the add-on's Role.
func grant(rule rbacv1.PolicyRule) func(*Inventory) {
	return func(inv *Inventory) { inv.Roles[0].Rules = []rbacv1.PolicyRule{rule} }
}

// One vulnerable fixture per finding reason of lot PT1b, each applied alone
// to the healthy platform: it gives exactly its check's finding (spec 17
// §13).
func TestEachPT1bFlawGivesItsFinding(t *testing.T) {
	tool := func(name string, class v1alpha1.ToolClass, source string) func(*Inventory) {
		return func(inv *Inventory) {
			c := inv.Connectors[connKubernetes]
			c.Status.Tools = append(c.Status.Tools, v1alpha1.ToolStatus{Name: name, Class: class, Source: source})
		}
	}
	runFlaws(t, []flaw{
		{"MCP-01: no ingress policy selects the server's pod", func(inv *Inventory) {
			inv.NetworkPolicies = inv.NetworkPolicies[:1]
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonNoIngressPolicy), []string{fieldAddonLabels}}}},
		{"MCP-01: an egress-only policy", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonNoIngressPolicy), []string{fieldAddonLabels}}}},
		{"MCP-01: a rule with no source", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.Ingress = append(inv.NetworkPolicies[1].Spec.Ingress, networkingv1.NetworkPolicyIngressRule{})
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonIngressFromOther), []string{"spec.ingress[1]"}}}},
		{"MCP-01: the agents may call the server", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.Ingress[0].From = append(inv.NetworkPolicies[1].Spec.Ingress[0].From, networkingv1.NetworkPolicyPeer{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: engNS}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{labelApp: engNS}},
			})
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonIngressFromOther), []string{"spec.ingress[0].from[2]"}}}},
		{"MCP-01: every pod of the operator's namespace", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.Ingress[0].From[1].PodSelector = &metav1.LabelSelector{}
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonIngressFromOther), []string{"spec.ingress[0].from[1]"}}}},
		{"MCP-01: an address range", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.Ingress[0].From[0] = networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonIngressFromOther), []string{"spec.ingress[0].from[0]"}}}},
		{"MCP-02: a RemoteMCPServer over http to an outside host", func(inv *Inventory) {
			inv.MCPServers = append(inv.MCPServers, MCPServer{
				Ref: v1alpha1.ObjectReference{Group: kagentGroup, Kind: kindRemoteMCPServer, Namespace: engNS, Name: rogueServer},
				URL: "http://mcp.example.com/mcp", Field: fieldURL, Connector: connKubernetes,
			})
		}, []got{{v1alpha1.CheckMCP02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSchemeHTTP), []string{fieldURL}}}},
		{"MCP-02: a connector over http to an address", func(inv *Inventory) {
			inv.Connectors["tickets"] = &v1alpha1.TakeCareConnector{
				Name: "tickets", Namespace: opNS,
				Spec: v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{URL: "http://203.0.113.7:8080/mcp"}},
			}
		}, []got{{v1alpha1.CheckMCP02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSchemeHTTP), []string{"spec.mcp.url"}}}},
		{"MCP-03: a RemoteMCPServer no connector names", func(inv *Inventory) {
			inv.MCPServers = append(inv.MCPServers, MCPServer{
				Ref: v1alpha1.ObjectReference{Group: kagentGroup, Kind: kindRemoteMCPServer, Namespace: engNS, Name: rogueServer},
				URL: outsideHTTPS, Field: fieldURL,
			})
		}, []got{{v1alpha1.CheckMCP03, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonNotInConnectors), []string{fieldURL}}}},
		{"MCP-03: a Service with a port named mcp", func(inv *Inventory) {
			inv.MCPServers = append(inv.MCPServers, MCPServer{
				Ref: v1alpha1.ObjectReference{Kind: "Service", Namespace: opNS, Name: rogueServer}, Field: "spec.ports[mcp]",
			})
		}, []got{{v1alpha1.CheckMCP03, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonNotInConnectors), []string{"spec.ports[mcp]"}}}},
		{"MCP-04: a write tool overridden to read", tool("scale-deployment", v1alpha1.ToolRead, v1alpha1.ToolSourceOverride),
			[]got{{v1alpha1.CheckMCP04, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonOverriddenToRead), []string{"status.tools[scale-deployment]"}}}},
		{"MCP-04: a write verb the server annotates read", tool("delete_pod", v1alpha1.ToolRead, v1alpha1.ToolSourceAnnotation),
			[]got{{v1alpha1.CheckMCP04, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonWriteVerbName), []string{"status.tools[delete_pod]"}}}},
		{"MCP-04: an override comes first and sets the severity", func(inv *Inventory) {
			tool("Send-Message", v1alpha1.ToolRead, v1alpha1.ToolSourceAnnotation)(inv)
			tool("apply_manifest", v1alpha1.ToolRead, v1alpha1.ToolSourceOverride)(inv)
		}, []got{{v1alpha1.CheckMCP04, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonOverriddenToRead, v1alpha1.ReasonWriteVerbName),
			[]string{"status.tools[apply_manifest]", "status.tools[Send-Message]"}}}},
		{"K8S-01: a verb wildcard", grant(rbacv1.PolicyRule{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"*"}}),
			[]got{{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonVerbWildcard), []string{fieldRule0}}}},
		{"K8S-01: a resource wildcard", grant(rbacv1.PolicyRule{APIGroups: []string{"apps"}, Resources: []string{"*"}, Verbs: []string{verbGet}}),
			[]got{{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonResourceWildcard), []string{fieldRule0}}}},
		{"MCP-01: a policy with no policyTypes governs ingress", func(inv *Inventory) {
			inv.NetworkPolicies[1].Spec.PolicyTypes = nil
			inv.NetworkPolicies[1].Spec.Ingress = append(inv.NetworkPolicies[1].Spec.Ingress, networkingv1.NetworkPolicyIngressRule{})
		}, []got{{v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonIngressFromOther), []string{"spec.ingress[1]"}}}},
		{"K8S-01 and K8S-02: every verb on Secrets", grant(rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{resSecrets}, Verbs: []string{"*"}}), []got{
			{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonVerbWildcard), []string{fieldRule0}},
			{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}},
		}},
		{"K8S-02: Secrets read by name", grant(rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{resSecrets}, ResourceNames: []string{"x"}, Verbs: []string{verbGet}}),
			[]got{{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}}}},
		{"K8S-01 and K8S-02: every resource of every group", grant(rbacv1.PolicyRule{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"list"}}), []got{
			{v1alpha1.CheckK8S01, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonResourceWildcard), []string{fieldRule0}},
			{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}},
		}},
		{"K8S-02: through a group every ServiceAccount of the namespace is in", func(inv *Inventory) {
			inv.Roles = append(inv.Roles, rbacv1.Role{Name: resSecrets, Namespace: engNS,
				Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{resSecrets}, Verbs: []string{"watch"}}}})
			inv.RoleBindings = append(inv.RoleBindings, roleBinding(resSecrets, engNS, rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:" + engNS}, "Role", resSecrets))
		}, []got{{v1alpha1.CheckK8S02, v1alpha1.SeverityHigh, reasonsOf(v1alpha1.ReasonSecretsRead), []string{fieldRule0}}}},
		{"K8S-03: a RoleBinding to cluster-admin", bindAddon("ClusterRole", clusterAdmin),
			[]got{{v1alpha1.CheckK8S03, v1alpha1.SeverityCritical, reasonsOf(v1alpha1.ReasonClusterAdmin), []string{"roleRef"}}}},
		{"K8S-03: the agent's account by its user name", func(inv *Inventory) {
			inv.RoleBindings = append(inv.RoleBindings, roleBinding("admin", engNS, rbacv1.Subject{Kind: rbacv1.UserKind, Name: "system:serviceaccount:" + engNS + ":" + docAgent}, "ClusterRole", clusterAdmin))
		}, []got{{v1alpha1.CheckK8S03, v1alpha1.SeverityCritical, reasonsOf(v1alpha1.ReasonClusterAdmin), []string{"roleRef"}}}},
		{"SUP-01: an agent's image by tag", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Images[0].Image = "cr.kagent.dev/kagent-dev/kagent/app:0.10.7"
		}, []got{{v1alpha1.CheckSUP01, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonTagOnly), []string{containerKagent + ".image"}}}},
		{"SUP-01: an MCP server's init container by tag", func(inv *Inventory) {
			p := addonPod(inv)
			p.Images = append(p.Images, Image{Container: containerSetup, Image: "busybox:1.37"})
		}, []got{{v1alpha1.CheckSUP01, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonTagOnly), []string{containerSetup + ".image"}}}},
		{"TRC-01: the platform exports no traces", func(inv *Inventory) {
			inv.Platform.OTLPEndpoint = ""
			inv.NetworkPolicies[0] = agentsEgress(false)
		}, []got{{v1alpha1.CheckTRC01, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonNoTraceExport), []string{fieldPlatformOTLP}}}},
		{"TRC-01: the engine gives the agent no endpoint", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env = inv.Agents[0].Pods[0].Env[:1]
		}, []got{{v1alpha1.CheckTRC01, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonEngineTracingOff), []string{containerKagent + ".env"}}}},
		{"TRC-01: the endpoint in a sidecar only", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env[1].Container = containerSidecar
		}, []got{{v1alpha1.CheckTRC01, v1alpha1.SeverityMedium, reasonsOf(v1alpha1.ReasonEngineTracingOff), []string{containerKagent + ".env"}}}},
	})
}

// What does not count: a binding to another account, a missing Role, a
// ClusterRole other than cluster-admin (a blind spot until PT2), a verb
// that is not a read of Secrets, a write verb not followed by a separator,
// an https URL outside, and an http URL to a Service.
func TestPT1bNotFindings(t *testing.T) {
	for name, mutate := range map[string]func(*Inventory){
		"another account's binding": func(inv *Inventory) {
			inv.RoleBindings = append(inv.RoleBindings, roleBinding(nameOther, opNS, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: nameOther}, "ClusterRole", clusterAdmin))
		},
		"a ServiceAccount of another namespace": func(inv *Inventory) {
			inv.RoleBindings = append(inv.RoleBindings, roleBinding(nameOther, opNS, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: engNS}, "ClusterRole", clusterAdmin))
		},
		"a binding to a missing Role": bindAddon("Role", "missing"),
		"a binding to a ClusterRole":  bindAddon("ClusterRole", "view"),
		"create on Secrets":           grant(rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{resSecrets}, Verbs: []string{"create"}}),
		"Secrets of another group":    grant(rbacv1.PolicyRule{APIGroups: []string{groupOther}, Resources: []string{resSecrets}, Verbs: []string{verbGet}}),
		"a verb with no separator": func(inv *Inventory) {
			c := inv.Connectors[connKubernetes]
			c.Status.Tools = append(c.Status.Tools, v1alpha1.ToolStatus{Name: "updates_list", Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation})
		},
		"a write tool classed act": func(inv *Inventory) { inv.Connectors[connKubernetes].Status.Tools[2].Name = "delete_pod" },
		// A RemoteMCPServer no agent names: AGT-04 does not read it.
		"https to an outside host": func(inv *Inventory) { standaloneServer(inv).URL = outsideHTTPS },
		"http to a Service in the cluster": func(inv *Inventory) {
			standaloneServer(inv).URL = "http://kubernetes-mcp.tools.svc.cluster.local:8080/mcp"
		},
		"an agent with no pod running": func(inv *Inventory) {
			inv.Agents[0].Pods = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			inv := healthy()
			mutate(inv)
			if fs := Sweep(inv, nil).Findings; len(fs) != 0 {
				t.Errorf("findings: %+v", summarize(fs))
			}
		})
	}
}

// standaloneServer adds a RemoteMCPServer of the engine's namespace that
// no agent names, a copy of the Doc's, and returns it.
func standaloneServer(inv *Inventory) *MCPServer {
	s := inv.MCPServers[1]
	s.Ref.Name = "standalone"
	inv.MCPServers = append(inv.MCPServers, s)
	return &inv.MCPServers[len(inv.MCPServers)-1]
}

// MCP-03 reads which connector a RemoteMCPServer reaches: a role's route
// at the gateway to a connector that exists, a connector's URL, or a
// Service a connector names.
func TestConnectorOf(t *testing.T) {
	inv := healthy()
	inv.Connectors["tickets"] = &v1alpha1.TakeCareConnector{Spec: v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{URL: "https://tickets.example.com/mcp"}}}
	inv.Connectors["local"] = &v1alpha1.TakeCareConnector{Spec: v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{URL: "http://local-mcp." + opNS + ".svc:9000/mcp"}}}
	services := ConnectorServices(inv)
	if want := map[string]string{addonService: connKubernetes, "local-mcp": "local"}; !mapsEqual(services, want) {
		t.Errorf("connector services %v, want %v", services, want)
	}
	for url, want := range map[string]string{
		gatewayURL + "/mcp/" + opNS + "/doc.doc/kubernetes":                   connKubernetes,
		gatewayURL + "/mcp/" + opNS + "/doc.doc/gone":                         "",
		gatewayURL + "/mcp/other-ns/doc.doc/kubernetes":                       "",
		gatewayURL + "/v1/chat/completions":                                   "",
		"https://tickets.example.com/mcp":                                     "tickets",
		"http://" + addonService + "." + opNS + ".svc.cluster.local:8080/mcp": connKubernetes,
		"http://local-mcp." + opNS + ".svc:9000/other":                        "local",
		"http://" + addonService + ".elsewhere.svc:8080/mcp":                  "",
	} {
		if got := ConnectorOf(inv, url, services); got != want {
			t.Errorf("ConnectorOf(%s) = %q, want %q", url, got, want)
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestPlainOutside(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://mcp.example.com/mcp":             true,
		"http://10.0.0.1:8080/mcp":               true,
		"http://mcp.tools/mcp":                   true,
		"http://mcp/mcp":                         false,
		"http://mcp.tools.svc:8080/mcp":          false,
		"http://mcp.tools.svc.cluster.local/mcp": false,
		"HTTP://mcp.example.com/mcp":             true,
		"http://mcp.tools.SVC:8080/mcp":          false,
		"http://MCP.Tools.Svc.Cluster.Local/mcp": false,
		outsideHTTPS:                             false,
	} {
		if got := plainOutside(raw); got != want {
			t.Errorf("plainOutside(%s) = %t, want %t", raw, got, want)
		}
	}
}

// A Service's host name is read whatever its case.
func TestServiceOfIgnoresCase(t *testing.T) {
	for _, raw := range []string{"http://mcp.tools.svc:8080/mcp", "http://MCP.Tools.SVC:8080/mcp", "http://mcp.tools.Svc.Cluster.Local:8080/mcp"} {
		if name, ns, ok := ServiceOf(raw); !ok || name != "mcp" || ns != "tools" {
			t.Errorf("ServiceOf(%s) = %q, %q, %t, want mcp, tools, true", raw, name, ns, ok)
		}
	}
}

// The K8S checks' subjects, as the API server's RBAC authorizer reads them.
func TestBinds(t *testing.T) {
	sa := account{opNS, addonService}
	for _, tt := range []struct {
		s    rbacv1.Subject
		want bool
	}{
		{rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService}, true},
		{rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: opNS}, true},
		{rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: engNS}, false},
		{rbacv1.Subject{Kind: rbacv1.UserKind, Name: "system:serviceaccount:" + opNS + ":" + addonService}, true},
		{rbacv1.Subject{Kind: rbacv1.UserKind, Name: addonService}, false},
		{rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts"}, true},
		{rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:" + opNS}, true},
		{rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:" + engNS}, false},
		{rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:authenticated"}, true},
		{rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:unauthenticated"}, false},
	} {
		if got := binds(tt.s, opNS, sa); got != tt.want {
			t.Errorf("binds(%+v) = %t, want %t", tt.s, got, tt.want)
		}
	}
}

// Every PT1b check is implemented: none is reported NotImplemented.
func TestNoCheckIsNotImplemented(t *testing.T) {
	for _, c := range Sweep(healthy(), nil).Checks {
		if c.State == v1alpha1.CheckNotImplemented {
			t.Errorf("%s is NotImplemented", c.Check)
		}
	}
	if i := slices.IndexFunc(Catalog, func(c Check) bool { return !c.Implemented }); i >= 0 {
		t.Errorf("%s is not implemented", Catalog[i].ID)
	}
}
