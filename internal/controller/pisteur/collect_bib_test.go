// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// The collector reads each role's routes by its role label, and each
// route's own <route>-bib (ADR 0030, decision 9): the kind from the route,
// the targets, the JWT mode, the issuers and audiences and a Require
// rule's expressions from the policy, and the
// gateway's verdict; a rule that is not a Require reads as none.
func TestCollectRoleRoutes(t *testing.T) {
	s := runtime.NewScheme()
	for _, gvk := range []schema.GroupVersionKind{routes.HTTPRouteGVK, routes.PolicyGVK} {
		s.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		s.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
	}
	role := routes.Role{Kind: "doc", Name: "d", Namespace: operatorNS}
	other := routes.Role{Kind: "kine", Name: "d", Namespace: operatorNS}
	keys := bib.Keys{Issuer: "https://issuer.example", JWKS: `{"keys":[]}`}
	operator := bib.Subject(operatorNS, "takecare-operator")
	agent := bib.Subject(engineNS, "takecare-doc-d")
	route := func(r routes.Role, name string, labels map[string]string) client.Object {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(routes.HTTPRouteGVK)
		u.SetNamespace(operatorNS)
		u.SetName(name)
		l := map[string]string{routes.RoleLabel: r.Key()}
		maps.Copy(l, labels)
		u.SetLabels(l)
		return u
	}
	policy := func(r routes.Role, routeName string, subjects ...string) *unstructured.Unstructured {
		u := bib.AgentPolicy(operatorNS, routeName, keys, subjects)
		u.SetLabels(map[string]string{routes.RoleLabel: r.Key()})
		return u
	}
	a2a, mcpRoute, model := routes.A2ARouteName(role), routes.MCPRouteName(role, "k"), routes.ModelRouteName(role, "m")
	accepted := policy(role, a2a, operator)
	accepted.SetGeneration(1)
	cond, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&metav1.Condition{
		Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", ObservedGeneration: 1, LastTransitionTime: metav1.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	accepted.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": []any{cond}}}}
	allow := policy(role, mcpRoute, agent)
	_ = unstructured.SetNestedField(allow.Object, "Allow", "spec", "traffic", "authorization", "action")
	// Retargeted by hand and its mode loosened: read as they stand.
	_ = unstructured.SetNestedField(allow.Object, "Optional", "spec", "traffic", "jwtAuthentication", "mode")
	var gatewayTarget []any
	if err := json.Unmarshal([]byte(`[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"`+orderGateway+`"}]`), &gatewayTarget); err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedSlice(allow.Object, gatewayTarget, "spec", "targetRefs")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(
		route(role, a2a, nil), route(role, mcpRoute, nil), route(role, model, map[string]string{routes.ModelLabel: "m"}),
		accepted, allow,
		route(other, routes.A2ARouteName(other), nil), policy(other, routes.A2ARouteName(other), operator),
	).Build()
	r := &Reconciler{Client: c, OperatorNamespace: operatorNS, Bib: &roleagent.Bib{Keys: func() bib.Keys { return keys }, Operator: operator}}
	inv := &pisteur.Inventory{Agents: []pisteur.Agent{
		{Role: &pisteur.Role{Kind: role.Kind, Name: role.Name, Namespace: role.Namespace}},
		{Role: &pisteur.Role{Kind: role.Kind, Name: role.Name, Namespace: role.Namespace}},
		{},
	}}
	if err := r.collectRoleRoutes(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	verdict, _ := roleagent.Verdict(allow)
	want := map[string][]pisteur.RoleRoute{"takecare-system/doc.d": {
		{Name: a2a, Kind: pisteur.RouteA2A, Bib: &pisteur.BibPolicy{
			Name: a2a + routes.BibSuffix, Targets: []string{a2a}, Mode: "Strict", Audiences: []string{bib.Audience},
			Issuers: []string{keys.Issuer}, Expressions: []string{bib.AgentExpression(keys.Issuer, []string{operator})},
		}},
		{Name: mcpRoute, Kind: pisteur.RouteMCP, Bib: &pisteur.BibPolicy{
			Name: mcpRoute + routes.BibSuffix, Verdict: verdict, Targets: []string{"Gateway/" + orderGateway},
			Mode: "Optional", Audiences: []string{bib.Audience}, Issuers: []string{keys.Issuer},
		}},
		{Name: model, Kind: pisteur.RouteModel},
	}}
	if diff := cmp.Diff(want, inv.RoleRoutes); diff != "" {
		t.Errorf("role routes (-want +got):\n%s", diff)
	}
	if inv.BibIssuer != keys.Issuer || inv.OperatorSubject != operator {
		t.Errorf("issuer %q, operator %q", inv.BibIssuer, inv.OperatorSubject)
	}
}

const testBibImage = "agw@sha256:1"

func agentWith(extra ...any) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{tSpec: map[string]any{tDeclarative: map[string]any{}}}}
	if extra != nil {
		_ = unstructured.SetNestedSlice(o.Object, extra, tSpec, tDeclarative, "deployment", "extraContainers")
	}
	return o
}

// extraContainer is an Agent's extra container as kagent holds it.
func extraContainer(name, image string, args ...any) map[string]any {
	c := map[string]any{"name": name, "image": image}
	if args != nil {
		c["args"] = args
	}
	return c
}

// The Pisteur reads the Bib sidecar from the Agent alone (ADR 0030,
// decision 9): its one extra container, by name, with the configuration
// that follows --config.
func TestSidecarOf(t *testing.T) {
	bibC := extraContainer("takecare-bib", testBibImage, "--config", `{"routes":[]}`)
	if s := sidecarOf(agentWith(bibC)); s == nil || s.Image != testBibImage || !slices.Equal(s.Args, []string{"--config", `{"routes":[]}`}) || s.Command != nil {
		t.Fatalf("sidecarOf = %+v, want the image and the arguments", s)
	}
	// The command and every argument are kept for the checks to judge, a
	// configuration file among them (internal/pisteur, Sidecar.Config).
	withCommand := extraContainer("takecare-bib", testBibImage, "-c", "{}", "-f", "/etc/x.yaml")
	withCommand["command"] = []any{"/bin/sh"}
	if s := sidecarOf(agentWith(withCommand)); s == nil || len(s.Args) != 4 || !slices.Equal(s.Command, []string{"/bin/sh"}) {
		t.Fatalf("sidecarOf with a command and a file = %+v", s)
	}
	for name, o := range map[string]*unstructured.Unstructured{
		"none":            agentWith(),
		"another name":    agentWith(extraContainer("proxy", testBibImage)),
		"two containers":  agentWith(bibC, extraContainer("proxy", "x")),
		"not a container": agentWith("takecare-bib"),
	} {
		if s := sidecarOf(o); s != nil {
			t.Errorf("%s: sidecarOf = %+v, want nil", name, s)
		}
	}
}

// The collector keeps each tool reference's apiGroup, kind and namespace
// as the Agent writes them: AGT-04 places only a RemoteMCPServer of the
// agent's namespace, so a reference of another kind or namespace named
// like a collected server must reach it as written.
func TestAgentOfKeepsTheToolReference(t *testing.T) {
	o := &unstructured.Unstructured{}
	if err := json.Unmarshal([]byte(`{"spec":{"declarative":{"tools":[
		{"type":"McpServer","mcpServer":{"apiGroup":"kagent.dev","kind":"RemoteMCPServer","name":"s1","toolNames":["pods_list"]}},
		{"type":"McpServer","mcpServer":{"kind":"Service","namespace":"engine","name":"s2"}},
		{"type":"McpServer","mcpServer":{"apiGroup":"kagent.dev","kind":"MCPServer","namespace":"other","name":"s3","toolNames":["a","b"]}},
		{"type":"Agent","agent":{"name":"helper"}},
		{"type":"McpServer","mcpServer":{"kind":"RemoteMCPServer","toolNames":["a"]}}
	]}}}`), &o.Object); err != nil {
		t.Fatal(err)
	}
	// An entry naming no tool server is kept too, under its type: AGT-04
	// places none of them.
	want := []pisteur.AgentTools{
		{Server: "s1", Group: kagentGroup, Kind: remoteMCPServerGVK.Kind, Names: []string{"pods_list"}},
		{Server: "s2", Kind: "Service", Namespace: "engine"},
		{Server: "s3", Group: kagentGroup, Kind: "MCPServer", Namespace: "other", Names: []string{"a", "b"}},
		{Server: "helper", Kind: tAgent},
		{Server: "#4", Kind: "McpServer"},
	}
	if diff := cmp.Diff(want, agentOf(o, tAgent, nil).Tools); diff != "" {
		t.Errorf("tools (-want +got):\n%s", diff)
	}
}
