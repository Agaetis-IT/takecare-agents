// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	opNS       = "takecare-system"
	engNS      = "kagent"
	gatewayURL = "http://agentgateway-proxy.takecare-system.svc"
	docAgent   = "takecare-doc-doc"
	// docServer is the Doc's kubernetes tool server, named after its
	// render (issue #549): the connector is read from its URL, never
	// from its name.
	docServer = docAgent + "-0123456789abcdef-kubernetes"
	dummyKey  = "takecare-engine-dummy-key"
	collector = "http://takecare-otel-collector.takecare-system.svc:4317"

	gwName             = "agentgateway-proxy"
	roleDoc            = "doc"
	labelApp           = "app"
	toolPodsList       = "pods_list"
	toolEventsList     = "events_list"
	toolPodsDelete     = "pods_delete"
	envOpenAIKey       = "OPENAI_API_KEY"
	envFromSecret      = "FROM_SECRET"
	fieldOpenAIBaseURL = "spec.openAI.baseUrl"
	fieldLabels        = "metadata.labels"
	fieldCaps          = "spec.caps"
	fieldEgress3       = "spec.egress[3].to[0]"
	fieldEgress4       = "spec.egress[4].to[0]"
	containerKagent    = "spec.containers[kagent]"
	containerSetup     = "spec.initContainers[setup]"
	containerSidecar   = "spec.containers[proxy]"
	containerDebug     = "spec.ephemeralContainers[debug]"
)

// healthy is a TakeCare platform as the demo profile runs it: a Doc's agent
// reaching its model through the gateway with the dummy key, read tools
// only, the engine's agents' egress of lot NP with the collector, the
// Ranger at Practitioner with masking and a cap on the model.
func healthy() *Inventory {
	doc := docRole()
	return &Inventory{
		OperatorNamespace: opNS, EngineNamespace: engNS, DummyKeySecret: dummyKey,
		Platform: &Platform{GatewayURL: gatewayURL, Gateway: gwName, OTLPEndpoint: collector},
		Ranger: &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
			GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
			Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"CreditCard", "Email"}},
			Caps:                v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: "default", TokensPerHour: new(int64(2000000))}}},
		}},
		Agents: []Agent{{
			Ref:         v1alpha1.ObjectReference{Group: kagentGroup, Kind: kindAgent, Namespace: engNS, Name: docAgent},
			ModelConfig: docAgent,
			Tools:       []AgentTools{{Server: docServer, Group: kagentGroup, Kind: kindRemoteMCPServer, Names: []string{toolPodsList, toolEventsList}}},
			Role:        doc,
			Pods: []Pod{{
				Name: docAgent + "-7d9f", Namespace: engNS, ServiceAccount: docAgent,
				Labels: map[string]string{labelApp: engNS, engNS: docAgent},
				Images: []Image{{Container: containerKagent, Image: pinned("cr.kagent.dev/kagent-dev/kagent/app:0.10.7")}},
				Env: []EnvName{
					{Container: containerKagent, Name: envOpenAIKey, Secret: dummyKey},
					{Container: containerKagent, Name: "OTEL_EXPORTER_OTLP_ENDPOINT"},
				},
			}},
		}},
		ModelConfigs: map[NamespacedName]ModelConfig{
			{engNS, docAgent}: {Provider: "OpenAI", BaseURL: gatewayURL + docModelPath + "/v1", Field: fieldOpenAIBaseURL, APIKeySecret: dummyKey},
		},
		BibIssuer: bibIssuer, OperatorSubject: operatorSubject,
		RoleRoutes: map[string][]RoleRoute{doc.Key(): docRoutes()},
		Connectors: map[string]*v1alpha1.TakeCareConnector{connKubernetes: {
			ObjectMeta: metav1.ObjectMeta{Name: connKubernetes, Namespace: opNS},
			Spec:       v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{Addon: connKubernetes}},
			Status: v1alpha1.TakeCareConnectorStatus{Tools: []v1alpha1.ToolStatus{
				{Name: toolPodsList, Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation},
				{Name: toolEventsList, Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation},
				{Name: toolPodsDelete, Class: v1alpha1.ToolAct, Source: v1alpha1.ToolSourceAnnotation},
			}},
		}},
		AllowLists: map[string][]string{
			routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}, connKubernetes): {toolEventsList, toolPodsList},
		},
		NetworkPolicies: []networkingv1.NetworkPolicy{agentsEgress(true), addonIngress()},
		ServicePorts:    map[string]map[int32]int32{"takecare-otel-collector": {4317: 4317}, gwName: {80: 80}},
		MCPServers: []MCPServer{
			{
				Ref: v1alpha1.ObjectReference{Kind: "Service", Namespace: opNS, Name: addonService}, Connector: connKubernetes,
				Pods: []Pod{{
					Name: addonService + "-5c8b", Namespace: opNS, ServiceAccount: addonService, Labels: addonLabels(),
					Images: []Image{{Container: "spec.containers[server]", Image: pinned("quay.io/containers/kubernetes_mcp_server:v0.0.67")}},
				}},
			},
			{
				Ref: v1alpha1.ObjectReference{Group: kagentGroup, Kind: kindRemoteMCPServer, Namespace: engNS, Name: docServer},
				URL: gatewayURL + routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}, connKubernetes), Field: fieldURL, Connector: connKubernetes,
			},
		},
		// The add-on's read-only Role, as the chart renders it.
		Roles: []rbacv1.Role{{
			Name: addonService, Namespace: opNS,
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods", "events"}, Verbs: []string{verbGet, "list", "watch"}}},
		}},
		RoleBindings: []rbacv1.RoleBinding{roleBinding(addonService, opNS, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: addonService, Namespace: opNS}, "Role", addonService)},
	}
}

const (
	connKubernetes = "kubernetes"
	addonService   = "takecare-addon-kubernetes"
	fieldURL       = "spec.url"
	verbGet        = "get"
	releaseName    = "takecare"
	labelInstance  = "app.kubernetes.io/instance"
)

// pinned is an image named by a digest.
func pinned(image string) string { return image + "@sha256:" + strings.Repeat("a", 64) }

func addonLabels() map[string]string {
	return map[string]string{labelAppName: releaseName, labelInstance: releaseName, "takecare.agaetis.fr/addon": connKubernetes}
}

// addonIngress is the chart's takecare.addon.ingressPolicy: the gateway's
// pods and the operator's, on the server's port.
func addonIngress() networkingv1.NetworkPolicy {
	tcp := corev1.ProtocolTCP
	port := intstr.FromInt(8080)
	return networkingv1.NetworkPolicy{
		Name: addonService + "-ingress", Namespace: opNS,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: addonLabels()},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{
					{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelGatewayName: gwName}}},
					{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelAppName: releaseName, labelInstance: releaseName, "app.kubernetes.io/component": "operator"}}},
				},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
			}},
		},
	}
}

func roleBinding(name, ns string, s rbacv1.Subject, kind, role string) rbacv1.RoleBinding {
	return rbacv1.RoleBinding{
		Name: name, Namespace: ns,
		Subjects: []rbacv1.Subject{s},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: role},
	}
}

func docRole() *Role {
	return &Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS, Level: v1alpha1.LevelApprentice}
}

// strictMode is the JWT mode of a Bib policy.
const strictMode = "Strict"

// The Doc's routes and the Bib's issuer and subjects (ADR 0030).
var (
	docRouteRole    = routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}
	docModelPath    = routes.ModelPath(docRouteRole, "default")
	bibIssuer       = "https://kubernetes.default.svc.cluster.local"
	operatorSubject = bib.Subject(opNS, "takecare-operator")
)

// docRoutes are the Doc's three routes, each with its Bib policy as the
// operator renders it: the model and MCP routes admit its agent, the A2A
// route the operator alone.
func docRoutes() []RoleRoute {
	agent := bib.Subject(engNS, docAgent)
	route := func(name, kind string, subjects ...string) RoleRoute {
		return RoleRoute{Name: name, Kind: kind, Bib: &BibPolicy{
			Name: name + routes.BibSuffix, Targets: []string{name}, Mode: strictMode,
			Audiences: []string{bib.Audience}, Issuers: []string{bibIssuer},
			Expressions: []string{bib.AgentExpression(bibIssuer, subjects)},
		}}
	}
	return []RoleRoute{
		route(routes.A2ARouteName(docRouteRole), RouteA2A, operatorSubject),
		route(routes.MCPRouteName(docRouteRole, connKubernetes), RouteMCP, agent),
		route(routes.ModelRouteName(docRouteRole, "default"), RouteModel, agent),
	}
}

// agentsEgress is the chart's takecare-engine-agents-egress (lot NP), with
// the collector's rule when withCollector.
func agentsEgress(withCollector bool) networkingv1.NetworkPolicy {
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	p := func(proto corev1.Protocol, n int) networkingv1.NetworkPolicyPort {
		v := intstr.FromInt(n)
		return networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &v}
	}
	ns := func(name string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: name}}
	}
	np := networkingv1.NetworkPolicy{
		Name: "takecare-engine-agents-egress", Namespace: engNS,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelApp: engNS}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: ns("kube-system"), PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}}}},
					Ports: []networkingv1.NetworkPolicyPort{p(udp, 53), p(tcp, 53)}},
				{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: ns(opNS), PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"gateway.networking.k8s.io/gateway-name": gwName}}}},
					Ports: []networkingv1.NetworkPolicyPort{p(tcp, 80)}},
				{To: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": engNS, "app.kubernetes.io/component": "controller"}}}},
					Ports: []networkingv1.NetworkPolicyPort{p(tcp, 8083)}},
			},
		},
	}
	if withCollector {
		np.Spec.Egress = append(np.Spec.Egress, networkingv1.NetworkPolicyEgressRule{
			To:    []networkingv1.NetworkPolicyPeer{{NamespaceSelector: ns(opNS), PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "opentelemetry-collector"}}}},
			Ports: []networkingv1.NetworkPolicyPort{p(tcp, 4317)},
		})
	}
	return np
}
