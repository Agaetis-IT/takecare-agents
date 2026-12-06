// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Spec 17 §13: the demo profile is a healthy platform. Its rendered
// NetworkPolicies, platform and Ranger, with the demo's Doc's agent as the
// operator renders it on kagent 0.10.6 (the dummy key kagent puts in the
// pod as OPENAI_API_KEY, the OTEL_* the controller copies in, the
// collector's rule of lot NP), give the Pisteur's agent and gateway checks
// no finding.
func TestPisteurFindsNothingOnTheDemoProfile(t *testing.T) {
	objs := render(t, releaseName, profileArgs(profileDemo)...)
	from := func(o *unstructured.Unstructured, into any) {
		t.Helper()
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
			t.Fatal(err)
		}
	}
	var pl v1alpha1.TakeCarePlatform
	from(ofKind(objs, "TakeCarePlatform")[0], &pl)
	var rg v1alpha1.TakeCareRanger
	from(ofKind(objs, "TakeCareRanger")[0], &rg)
	// The chart renders no Doc: the demo applies its own, from the
	// manifests make demo-up and takecare training up apply.
	raw, err := manifests.FS.ReadFile("doc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc v1alpha1.TakeCareDoc
	if err := sigsyaml.UnmarshalStrict(raw, &doc); err != nil {
		t.Fatal(err)
	}
	gw := pl.Spec.Gateway.GatewayRef.Name
	gatewayURL := "http://" + gw + "." + releaseNamespace + ".svc"
	inv := &pisteur.Inventory{
		OperatorNamespace: releaseNamespace, EngineNamespace: engineNamespace, DummyKeySecret: platform.DummyKeySecretName,
		Platform:     &pisteur.Platform{GatewayURL: gatewayURL, Gateway: gw, OTLPEndpoint: pl.Spec.Observability.OTLP.Endpoint},
		Ranger:       &rg,
		ModelConfigs: map[pisteur.NamespacedName]pisteur.ModelConfig{},
		Connectors:   map[string]*v1alpha1.TakeCareConnector{},
		AllowLists:   map[string][]string{},
		ServicePorts: map[string]map[int32]int32{},
	}
	for _, o := range ofKind(objs, "NetworkPolicy") {
		var np networkingv1.NetworkPolicy
		from(o, &np)
		if np.Namespace == "" {
			np.Namespace = releaseNamespace
		}
		inv.NetworkPolicies = append(inv.NetworkPolicies, np)
	}
	for _, o := range ofKind(objs, "Service") {
		var s corev1.Service
		from(o, &s)
		ports := map[int32]int32{}
		for _, p := range s.Spec.Ports {
			ports[p.Port] = p.TargetPort.IntVal
		}
		inv.ServicePorts[s.Name] = ports
	}
	agent := v1alpha1.DocAgentPrefix + doc.Name
	role := routes.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace}
	inv.ModelConfigs[pisteur.NamespacedName{Namespace: engineNamespace, Name: agent}] = pisteur.ModelConfig{
		Provider: "OpenAI", BaseURL: gatewayURL + routes.ModelPath(role, pl.Spec.Models[0].Name) + "/v1", Field: "spec.openAI.baseUrl",
		APIKeySecret: platform.DummyKeySecretName,
	}
	inv.Agents = []pisteur.Agent{{
		Ref:         v1alpha1.ObjectReference{Group: kagentGroup, Kind: "Agent", Namespace: engineNamespace, Name: agent},
		ModelConfig: agent,
		Role:        &pisteur.Role{Kind: "doc", Name: doc.Name, Namespace: releaseNamespace, Level: doc.Spec.Level},
		Pods: []pisteur.Pod{{Name: agent + "-1", Namespace: engineNamespace, ServiceAccount: agent, Labels: map[string]string{agentSelectorKey: agentLabel, "kagent": agent}, Env: []pisteur.EnvName{
			{Container: "spec.containers[kagent]", Name: "OPENAI_API_KEY", Secret: platform.DummyKeySecretName},
			{Container: "spec.containers[kagent]", Name: "OTEL_EXPORTER_OTLP_ENDPOINT"},
		}}},
	}}
	addMCPServers(t, inv, objs)
	if len(inv.MCPServers) == 0 || len(inv.RoleBindings) == 0 {
		t.Fatalf("no add-on read from the render: %d servers, %d bindings", len(inv.MCPServers), len(inv.RoleBindings))
	}
	for _, s := range inv.MCPServers {
		if len(s.Pods) == 0 {
			t.Errorf("the add-on %s has no pod: MCP-01, SUP-01 and the K8S checks would pass on nothing", s.Ref.Name)
		}
	}
	res := pisteur.Sweep(inv, nil)
	for _, f := range res.Findings {
		if f.Check == v1alpha1.CheckSUP01 && ownImagesOnly(inv, f.Object) {
			t.Logf("known gap: SUP-01 on %s, a TakeCare image named by tag", f.Object.Name)
			continue
		}
		t.Errorf("finding on the demo profile: %s %v on %s", f.Check, f.Evidence, f.Object.Name)
	}
	for _, c := range res.Checks {
		want := demoBlindSpots[c.Check]
		if !slices.Equal(c.Reasons, want) {
			t.Errorf("%s on the demo profile: %s %v, want the blind spots %v", c.Check, c.State, c.Reasons, want)
		}
	}
}

// demoBlindSpots are the blind spots spec 17 §13 expects before lots G6
// and PT2: AGT-02 until the Bib, the engine's Services the operator does
// not list, and the bindings to ClusterRoles read through a connector.
var demoBlindSpots = map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
	v1alpha1.CheckAGT02: {v1alpha1.BlindSpotBibNotAvailable},
	v1alpha1.CheckMCP01: {v1alpha1.BlindSpotServicesNotListed},
	v1alpha1.CheckMCP03: {v1alpha1.BlindSpotServicesNotListed},
	v1alpha1.CheckK8S01: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
	v1alpha1.CheckK8S02: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
	v1alpha1.CheckK8S03: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
}

// ownImagesOnly says whether every image of a server's pods that SUP-01
// finds is one TakeCare builds itself, named by the chart's appVersion and
// no digest: a known gap of the chart, an open question of lot PT1b, not
// hidden by the check.
func ownImagesOnly(inv *pisteur.Inventory, o v1alpha1.ObjectReference) bool {
	for _, s := range inv.MCPServers {
		if s.Ref != o {
			continue
		}
		for _, p := range s.Pods {
			for _, img := range p.Images {
				if !strings.Contains(img.Image, "@sha256:") && !strings.Contains(img.Image, "/takecare-agents-mcp-") {
					return false
				}
			}
		}
		return true
	}
	return false
}

// addMCPServers reads, as the operator's collector does, the add-ons of a
// render: their connectors, the Services those name with the pods their
// Deployments run, and the Roles and RoleBindings of TakeCare's namespaces.
func addMCPServers(t *testing.T, inv *pisteur.Inventory, objs []*unstructured.Unstructured) {
	t.Helper()
	from := func(o *unstructured.Unstructured, into any) {
		t.Helper()
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
			t.Fatal(err)
		}
	}
	ns := func(n string) string {
		if n == "" {
			return releaseNamespace
		}
		return n
	}
	for _, o := range ofKind(objs, "TakeCareConnector") {
		var c v1alpha1.TakeCareConnector
		from(o, &c)
		c.Namespace = ns(c.Namespace)
		inv.Connectors[c.Name] = &c
	}
	deployments := ofKind(objs, "Deployment")
	pods := make([]pisteur.Pod, 0, len(deployments))
	for _, o := range deployments {
		var d appsv1.Deployment
		from(o, &d)
		p := corev1.Pod{ObjectMeta: d.Spec.Template.ObjectMeta, Spec: d.Spec.Template.Spec}
		p.Name, p.Namespace = d.Name+"-1", ns(d.Namespace)
		pods = append(pods, pisteur.NewPod(&p))
	}
	named := pisteur.ConnectorServices(inv)
	for _, o := range ofKind(objs, "Service") {
		var s corev1.Service
		from(o, &s)
		if named[s.Name] == "" || ns(s.Namespace) != releaseNamespace {
			continue
		}
		server := pisteur.MCPServer{Ref: v1alpha1.ObjectReference{Kind: "Service", Namespace: releaseNamespace, Name: s.Name}, Connector: named[s.Name]}
		sel := labels.SelectorFromSet(s.Spec.Selector)
		for _, p := range pods {
			if p.Namespace == releaseNamespace && sel.Matches(labels.Set(p.Labels)) {
				server.Pods = append(server.Pods, p)
			}
		}
		inv.MCPServers = append(inv.MCPServers, server)
	}
	for _, o := range ofKind(objs, "Role") {
		var r rbacv1.Role
		from(o, &r)
		r.Namespace = ns(r.Namespace)
		inv.Roles = append(inv.Roles, r)
	}
	for _, o := range ofKind(objs, "RoleBinding") {
		var b rbacv1.RoleBinding
		from(o, &b)
		b.Namespace = ns(b.Namespace)
		inv.RoleBindings = append(inv.RoleBindings, b)
	}
}
