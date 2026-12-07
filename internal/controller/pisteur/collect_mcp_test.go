// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// mcpStub serves the operator's namespace's pods and the engine's
// RemoteMCPServers.
type mcpStub struct {
	client.Client
	pods    []corev1.Pod
	servers []unstructured.Unstructured
}

func (s mcpStub) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	switch l := list.(type) {
	case *corev1.PodList:
		l.Items = append(l.Items, s.pods...)
	case *unstructured.UnstructuredList:
		if l.GetKind() == remoteMCPServerGVK.Kind+"List" {
			l.Items = append(l.Items, s.servers...)
		}
	}
	return nil
}

// The collector finds the MCP servers of TakeCare's namespaces: a Service a
// connector names (an add-on's) with the pods it selects, a Service that
// says it serves MCP, not the other Services, and every RemoteMCPServer
// with the connector it reaches; a RemoteMCPServer through the gateway
// gets no pod, one straight at a Service gets that Service's pods.
func TestCollectMCPServers(t *testing.T) {
	const (
		addon      = "takecare-addon-kubernetes"
		gatewayURL = "http://agentgateway-proxy." + operatorNS + ".svc"
		kube       = "kubernetes"
		marked     = "marked"
		straight   = "straight"
		tier       = "tier"
	)
	svc := func(name string, selector map[string]string, labels map[string]string, port string) corev1.Service {
		return corev1.Service{Name: name, Namespace: operatorNS, Labels: labels,
			Spec: corev1.ServiceSpec{Selector: selector, Ports: []corev1.ServicePort{{Name: port, Port: 8080}}}}
	}
	server := func(name, url string) unstructured.Unstructured {
		u := unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"url": url}}}
		u.SetGroupVersionKind(remoteMCPServerGVK)
		u.SetName(name)
		u.SetNamespace(engineNS)
		return u
	}
	pod := func(name string, labels map[string]string) corev1.Pod {
		return corev1.Pod{Name: name, Namespace: operatorNS, Labels: labels,
			Spec: corev1.PodSpec{ServiceAccountName: name, Containers: []corev1.Container{{Name: "server", Image: "s:1"}}}}
	}
	r := &Reconciler{
		Client: mcpStub{
			pods: []corev1.Pod{pod("addon-1", map[string]string{"addon": "k"}), pod("marked-1", map[string]string{tier: "l"}), pod("gw-1", map[string]string{"gw": "y"})},
			servers: []unstructured.Unstructured{
				server("takecare-doc-doc-kubernetes", gatewayURL+"/mcp/"+operatorNS+"/doc.doc/"+kube),
				server(straight, "http://marked."+operatorNS+".svc:8080/mcp"),
			},
		},
		OperatorNamespace: operatorNS, EngineNamespace: engineNS,
	}
	inv := &pisteur.Inventory{
		OperatorNamespace: operatorNS, EngineNamespace: engineNS,
		Platform: &pisteur.Platform{GatewayURL: gatewayURL, Gateway: "agentgateway-proxy"},
		Connectors: map[string]*v1alpha1.TakeCareConnector{kube: {
			Spec: v1alpha1.TakeCareConnectorSpec{MCP: v1alpha1.MCPSpec{Addon: kube}},
		}},
	}
	services := []corev1.Service{
		svc(addon, map[string]string{"addon": "k"}, nil, "http"),
		svc(marked, map[string]string{tier: "l"}, map[string]string{labelMCPServer: "true"}, "http"),
		svc("named-port", nil, nil, portMCP),
		svc("agentgateway-proxy", map[string]string{"gw": "y"}, nil, "http"),
		svc("unmarked", map[string]string{tier: "l"}, nil, "http"),
	}
	if err := r.collectMCPServers(t.Context(), inv, services); err != nil {
		t.Fatal(err)
	}
	type server2 struct{ Kind, Name, Field, Connector string }
	got := make([]server2, 0, len(inv.MCPServers))
	pods := map[string][]string{}
	for _, s := range inv.MCPServers {
		got = append(got, server2{s.Ref.Kind, s.Ref.Name, s.Field, s.Connector})
		for _, p := range s.Pods {
			pods[s.Ref.Name] = append(pods[s.Ref.Name], p.Name+"/"+p.ServiceAccount)
		}
	}
	want := []server2{
		{kindService, addon, "", kube},
		{kindService, marked, "metadata.labels[" + labelMCPServer + "]", ""},
		{kindService, "named-port", "spec.ports[mcp]", ""},
		{"RemoteMCPServer", "takecare-doc-doc-kubernetes", "spec.url", kube},
		{"RemoteMCPServer", straight, "spec.url", ""},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("servers (-want +got):\n%s", diff)
	}
	wantPods := map[string][]string{addon: {"addon-1/addon-1"}, marked: {"marked-1/marked-1"}, straight: {"marked-1/marked-1"}}
	if diff := cmp.Diff(wantPods, pods); diff != "" {
		t.Errorf("pods (-want +got):\n%s", diff)
	}
}
