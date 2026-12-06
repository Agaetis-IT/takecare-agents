// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	opNS       = "takecare-system"
	engNS      = "kagent"
	gatewayURL = "http://agentgateway-proxy.takecare-system.svc"
	docAgent   = "takecare-doc-doc"
	dummyKey   = "takecare-engine-dummy-key"
	collector  = "http://takecare-otel-collector.takecare-system.svc:4317"
)

// healthy is a TakeCare platform as the demo profile runs it: a Doc's agent
// reaching its model through the gateway with the dummy key, read tools
// only, the engine's agents' egress of lot NP with the collector, the
// Ranger at Practitioner with masking and a cap on the model.
func healthy() *Inventory {
	doc := docRole()
	return &Inventory{
		OperatorNamespace: opNS, EngineNamespace: engNS, DummyKeySecret: dummyKey,
		Platform: &Platform{GatewayURL: gatewayURL, Gateway: "agentgateway-proxy", OTLPEndpoint: collector},
		Ranger: &v1alpha1.TakeCareRanger{Spec: v1alpha1.TakeCareRangerSpec{
			GuardrailCommonSpec: v1alpha1.GuardrailCommonSpec{Level: v1alpha1.LevelPractitioner},
			Masking:             v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"CreditCard", "Email"}},
			Caps:                v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: "default", Budget: v1alpha1.Budget{TokensPerHour: new(int64(2000000))}}}},
		}},
		Agents: []Agent{{
			Ref:         v1alpha1.ObjectReference{Group: "kagent.dev", Kind: "Agent", Namespace: engNS, Name: docAgent},
			ModelConfig: docAgent,
			Tools:       []AgentTools{{Server: docAgent + "-kubernetes", Names: []string{"pods_list", "events_list"}}},
			Role:        doc,
			Pods: []Pod{{
				Name:   docAgent + "-7d9f",
				Labels: map[string]string{"app": "kagent", "kagent": docAgent},
				Env: []EnvName{
					{Container: "spec.containers[kagent]", Name: "OPENAI_API_KEY"},
					{Container: "spec.containers[kagent]", Name: "OTEL_EXPORTER_OTLP_ENDPOINT"},
				},
			}},
		}},
		ModelConfigs: map[NamespacedName]ModelConfig{
			{engNS, docAgent}: {Provider: "OpenAI", BaseURL: gatewayURL + "/roles/doc.doc/models/default/v1", Field: "spec.openAI.baseUrl", APIKeySecret: dummyKey},
		},
		Connectors: map[string]*v1alpha1.TakeCareConnector{"kubernetes": {Status: v1alpha1.TakeCareConnectorStatus{Tools: []v1alpha1.ToolStatus{
			{Name: "pods_list", Class: v1alpha1.ToolRead}, {Name: "events_list", Class: v1alpha1.ToolRead}, {Name: "pods_delete", Class: v1alpha1.ToolAct},
		}}}},
		AllowLists: map[string][]string{
			routes.MCPPolicyName(routes.Role{Kind: "doc", Name: "doc", Namespace: opNS}, "kubernetes"): {"events_list", "pods_list"},
		},
		NetworkPolicies: []networkingv1.NetworkPolicy{agentsEgress(true)},
		ServicePorts:    map[string]map[int32]int32{"takecare-otel-collector": {4317: 4317}, "agentgateway-proxy": {80: 80}},
	}
}

func docRole() *Role {
	return &Role{Kind: "doc", Name: "doc", Namespace: opNS, Level: v1alpha1.LevelApprentice}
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
		return &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": name}}
	}
	np := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "takecare-engine-agents-egress", Namespace: engNS},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "kagent"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: ns("kube-system"), PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}}}},
					Ports: []networkingv1.NetworkPolicyPort{p(udp, 53), p(tcp, 53)}},
				{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: ns(opNS), PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"gateway.networking.k8s.io/gateway-name": "agentgateway-proxy"}}}},
					Ports: []networkingv1.NetworkPolicyPort{p(tcp, 80)}},
				{To: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "kagent", "app.kubernetes.io/component": "controller"}}}},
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
