// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"fmt"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	ns       = "takecare-system"
	podsList = "pods_list"
	denyAll  = "false"
)

func TestExpression(t *testing.T) {
	for _, tc := range []struct {
		tools []string
		want  string
	}{
		{nil, denyAll},
		{[]string{}, denyAll},
		{[]string{podsList}, `mcp.tool.name in ["pods_list"]`},
		{[]string{podsList, "pods_log"}, `mcp.tool.name in ["pods_list", "pods_log"]`},
	} {
		if got := Expression(tc.tools); got != tc.want {
			t.Errorf("Expression(%q) = %s, want %s", tc.tools, got, tc.want)
		}
	}
}

func get(t *testing.T, c client.Client, gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
	t.Helper()
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, obj); err != nil {
		t.Fatalf("get %s %s: %v", gvk.Kind, name, err)
	}
	return obj
}

func names(t *testing.T, c client.Client, gvk schema.GroupVersionKind, r Role) []string {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := c.List(context.Background(), list, client.InNamespace(ns), client.MatchingLabels{RoleLabel: r.Key()}); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(list.Items))
	for _, o := range list.Items {
		out = append(out, o.GetName())
	}
	slices.Sort(out)
	return out
}

// Written to an API server holding the Gateway API and agentgateway CRDs.
func TestRoutes(t *testing.T) {
	cfg := testenv.Start(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	owner := &corev1.ConfigMap{Name: "owner", Namespace: ns}
	if err := c.Create(ctx, &corev1.Namespace{Name: ns}); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	gw := Gateway{Name: "agentgateway-proxy"}
	r := Role{
		Kind: "doc", Name: "doc", Namespace: ns,
		Owner: metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "owner", UID: owner.UID},
	}

	if err := EnsureMCP(ctx, c, gw, r, MCP{Connector: "kubernetes", Backend: "mcp-kubernetes", Tools: []string{podsList, "pods_log"}}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureMCP(ctx, c, gw, r, MCP{Connector: "prometheus", Backend: "mcp-prometheus", Tools: nil}); err != nil {
		t.Fatal(err)
	}
	route := get(t, c, HTTPRouteGVK, "role-doc-3-doc-mcp-10-kubernetes")
	path, _, _ := unstructured.NestedString(route.Object["spec"].(map[string]any)["rules"].([]any)[0].(map[string]any)["matches"].([]any)[0].(map[string]any), "path", "value")
	// An MCP route matches its exact path (spec 05); the A2A and model
	// routes keep a prefix, their clients use paths below them.
	if typ := matchType(route); typ != pathExact {
		t.Errorf("MCP route match type = %q, want Exact", typ)
	}
	if path != "/mcp/takecare-system/doc.doc/kubernetes" {
		t.Errorf("route path = %s", path)
	}
	expr := func(name string) string {
		policy := get(t, c, PolicyGVK, name)
		list, _, _ := unstructured.NestedSlice(policy.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		action, _, _ := unstructured.NestedString(policy.Object, "spec", "backend", "mcp", "authorization", "action")
		if action != actionRequire || len(list) != 1 {
			t.Errorf("policy %s: action %s, %d expressions", name, action, len(list))
		}
		s, _ := list[0].(string)
		return s
	}
	if got := expr("role-doc-3-doc-mcp-10-kubernetes"); got != `mcp.tool.name in ["pods_list", "pods_log"]` {
		t.Errorf("kubernetes policy = %s", got)
	}
	if got := expr("role-doc-3-doc-mcp-10-prometheus"); got != denyAll {
		t.Errorf("an empty allow-list must allow nothing, got %s", got)
	}

	ep := engine.Endpoint{Host: engineHost, Port: 8083, Path: "/api/a2a/kagent/takecare-doc"}
	if err := EnsureA2A(ctx, c, gw, r, ep); err != nil {
		t.Fatal(err)
	}
	a2a := get(t, c, HTTPRouteGVK, "role-doc-3-doc-a2a")
	path, _, _ = unstructured.NestedString(a2a.Object["spec"].(map[string]any)["rules"].([]any)[0].(map[string]any)["matches"].([]any)[0].(map[string]any), "path", "value")
	if typ := matchType(a2a); typ != pathPrefix {
		t.Errorf("A2A route match type = %q, want PathPrefix", typ)
	}
	if path != "/api/a2a/kagent/takecare-doc" {
		t.Errorf("the A2A route must match the agent's path only, got %s", path)
	}
	if host, _, _ := unstructured.NestedString(get(t, c, BackendGVK, "role-doc-3-doc-a2a").Object, "spec", "a2a", "host"); host != ep.Host {
		t.Errorf("A2A backend host = %s", host)
	}

	for _, m := range []string{testModel, "old"} {
		if err := EnsureModel(ctx, c, gw, r, m); err != nil {
			t.Fatal(err)
		}
	}
	checkModelRoute(t, get(t, c, HTTPRouteGVK, ModelRouteName(r, testModel)))
	checkBibPruned(t, c, r)
	if err := Prune(ctx, c, r, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, gvk := range Kinds() {
		if got := names(t, c, gvk, r); len(got) != 0 {
			t.Errorf("%s left after a full prune: %v", gvk.Kind, got)
		}
	}
}

const testModel = "default"

// checkBibPruned: the Bib's policies (ADR 0030, decision 8) go with their
// routes only; the A2A route's (lot B3) stays while the A2A route does.
func checkBibPruned(t *testing.T, c client.Client, r Role) {
	t.Helper()
	ctx := context.Background()
	keys := bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	for _, route := range []string{MCPRouteName(r, kubeConn), MCPRouteName(r, "prometheus"), ModelRouteName(r, testModel), ModelRouteName(r, "old"), A2ARouteName(r)} {
		if err := ApplyBib(ctx, c, r, bib.AgentPolicy(ns, route, keys, []string{bib.Subject("kagent", "takecare-doc-doc")})); err != nil {
			t.Fatal(err)
		}
	}
	kube := MCPRouteName(r, kubeConn)
	if err := Prune(ctx, c, r, map[string]bool{kubeConn: true}, []string{testModel}, true); err != nil {
		t.Fatal(err)
	}
	if got, want := names(t, c, HTTPRouteGVK, r), []string{A2ARouteName(r), kube, ModelRouteName(r, testModel)}; !slices.Equal(got, want) {
		t.Errorf("routes after pruning prometheus and the old model = %v, want %v", got, want)
	}
	if got, want := names(t, c, PolicyGVK, r), []string{"role-doc-3-doc-a2a-bib", kube, kube + "-bib", "role-doc-3-doc-model-7-default-bib"}; !slices.Equal(got, want) {
		t.Errorf("policies after pruning = %v, want %v", got, want)
	}
	// Without its A2A route, the role's A2A policy goes with it.
	if err := Prune(ctx, c, r, map[string]bool{kubeConn: true}, []string{testModel}, false); err != nil {
		t.Fatal(err)
	}
	if got, want := names(t, c, PolicyGVK, r), []string{kube, kube + "-bib", "role-doc-3-doc-model-7-default-bib"}; !slices.Equal(got, want) {
		t.Errorf("policies after pruning the A2A route = %v, want %v", got, want)
	}
}

// matchType is a route's path match type.
func matchType(route *unstructured.Unstructured) string {
	typ, _, _ := unstructured.NestedString(route.Object["spec"].(map[string]any)["rules"].([]any)[0].(map[string]any)["matches"].([]any)[0].(map[string]any), "path", "type")
	return typ
}

// checkModelRoute checks a role's route to the test model: its prefix with
// the role's namespace, the 0.8 prefix in the same rule until 1.0.0-rc.1
// (so the same Bib and caps hold on both), its model label, and the
// platform's backend it leads to.
func checkModelRoute(t *testing.T, model *unstructured.Unstructured) {
	t.Helper()
	rules := model.Object["spec"].(map[string]any)["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("model route rules = %v, want one", rules)
	}
	rule := rules[0].(map[string]any)
	var got []string
	for _, m := range rule["matches"].([]any) {
		path, _, _ := unstructured.NestedMap(m.(map[string]any), "path")
		got = append(got, fmt.Sprint(path["type"], " ", path["value"]))
	}
	want := []string{"PathPrefix /roles/" + ns + "/doc.doc/models/" + testModel, "PathPrefix /roles/doc.doc/models/" + testModel}
	if !slices.Equal(got, want) {
		t.Errorf("model route matches = %q, want %q", got, want)
	}
	if got := model.GetLabels()[ModelLabel]; got != testModel {
		t.Errorf("model route label %s = %q", ModelLabel, got)
	}
	if ref := rule["backendRefs"].([]any)[0].(map[string]any); ref["kind"] != "AgentgatewayBackend" || ref["name"] != "model-"+testModel {
		t.Errorf("the model route must lead to the platform's backend, got %v", ref)
	}
}

// A route's call rule is a route-level traffic policy of its own, beside
// the MCP allow-list; it goes when the route no longer carries one, and
// with the route.
const (
	promConn  = "prometheus"
	ownerName = "owner"
)

func TestCallRule(t *testing.T) {
	cfg := testenv.Start(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	owner := &corev1.ConfigMap{Name: ownerName, Namespace: ns}
	if err := c.Create(ctx, &corev1.Namespace{Name: ns}); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	gw := Gateway{Name: "agentgateway-proxy"}
	r := Role{Kind: "intendant", Name: "main", Namespace: ns, Owner: metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: ownerName, UID: owner.UID}}
	const rule = `!has(mcp.tool) || mcp.tool.name != "get_rules" || mcp.tool.arguments.type == "alert"`
	m := MCP{Connector: promConn, Backend: "mcp-prometheus", Tools: []string{"get_rules"}, CallRule: rule}
	if err := EnsureMCP(ctx, c, gw, r, m); err != nil {
		t.Fatal(err)
	}
	calls := get(t, c, PolicyGVK, CallsPolicyName(r, promConn))
	target, _, _ := unstructured.NestedSlice(calls.Object, "spec", "targetRefs")
	action, _, _ := unstructured.NestedString(calls.Object, "spec", "traffic", "authorization", "action")
	exprs, _, _ := unstructured.NestedStringSlice(calls.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	if len(target) != 1 || target[0].(map[string]any)["name"] != "role-intendant-4-main-mcp-10-prometheus" || action != actionRequire || len(exprs) != 1 || exprs[0] != `(request.method in ["GET", "DELETE"] || has(mcp.methodName)) && (`+rule+`)` {
		t.Errorf("calls policy: target %v, action %s, expressions %v", target, action, exprs)
	}
	if _, found, _ := unstructured.NestedMap(calls.Object, "spec", "backend"); found {
		t.Error("the calls policy sets a backend field: one field per policy per target")
	}
	if _, found, _ := unstructured.NestedMap(get(t, c, PolicyGVK, "role-intendant-4-main-mcp-10-prometheus").Object, "spec", "traffic"); found {
		t.Error("the MCP policy sets a traffic field: one field per policy per target")
	}
	if err := Prune(ctx, c, r, map[string]bool{promConn: true}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := names(t, c, PolicyGVK, r); len(got) != 2 {
		t.Errorf("policies kept with their route: %v", got)
	}
	m.CallRule = ""
	if err := EnsureMCP(ctx, c, gw, r, m); err != nil {
		t.Fatal(err)
	}
	if got := names(t, c, PolicyGVK, r); len(got) != 1 || got[0] != "role-intendant-4-main-mcp-10-prometheus" {
		t.Errorf("policies once the rule is gone: %v", got)
	}
	m.CallRule = rule
	if err := EnsureMCP(ctx, c, gw, r, m); err != nil {
		t.Fatal(err)
	}
	if err := Prune(ctx, c, r, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := names(t, c, PolicyGVK, r); len(got) != 0 {
		t.Errorf("policies after the route is pruned: %v", got)
	}
}

// TestMCPPathPerKind gives three roles of different kinds and the same
// name, in one namespace, an MCP path each: the route is the role's
// identity at the gateway (ADR 0008), so two roles never share a path,
// whose routes would conflict and leave one of them served with the
// other's allow-list.
func TestMCPPathPerKind(t *testing.T) {
	const doc, intendant, kine, name = "doc", "intendant", "kine", "main"
	seen := map[string]string{}
	for _, kind := range []string{doc, intendant, kine} {
		r := Role{Kind: kind, Name: name, Namespace: ns}
		got := MCPPath(r, "prometheus")
		if want := "/mcp/" + ns + "/" + kind + "." + name + "/prometheus"; got != want {
			t.Errorf("%s: MCPPath = %s, want %s", kind, got, want)
		}
		if other, ok := seen[got]; ok {
			t.Errorf("%s and %s share the MCP path %s", other, kind, got)
		}
		seen[got] = kind
	}
}
