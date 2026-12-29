// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// rangerLabel is the Ranger's label on its policies (its labelRanger), and
// rangerOwner the name of the Ranger and of its owner in the tests.
const (
	rangerLabel = "takecare.agaetis.fr/ranger"
	rangerOwner = "ranger"
	// engineHost is the engine's A2A host in the tests.
	engineHost       = "kagent-controller.kagent.svc.cluster.local"
	actionRequire    = "Require"
	keyAuthorization = "authorization"
	keyTargetRefs    = "targetRefs"
	keyTraffic       = "traffic"
	keyMCP           = "mcp"
	keyMessage       = "message"
	keyReason        = "reason"
	keyStatus        = "status"
	keyType          = "type"
	keyObserved      = "observedGeneration"
)

// renamed is one route of a role across the rename: its 0.8 name, its
// name now, and the policies named after it that must target it while it
// stands, as prefix and suffix of its name.
type renamed struct {
	legacy, name string
	policies     [][2]string
}

// TestLegacyRoutesCarriedOver seeds a role rendered with the names of 0.8
// (an MCP route with its allow-list, argument rule and Bib policy, the
// A2A route and backend, a model route with its Bib policy and the
// Ranger's cap and refusal), then renders and prunes it as an upgraded
// operator does. After every write, each route standing, legacy or new,
// has every policy named after it, targeting it: whichever route the
// gateway picks for the shared path, the same checks apply. Then only the
// new objects are left, and the Ranger's legacy policies, which the
// Ranger prunes itself.
func TestLegacyRoutesCarriedOver(t *testing.T) {
	ctx := context.Background()
	raw, r := intendantRole(t)
	gw := Gateway{Name: gatewayName}
	const callRule = `!has(mcp.tool) || mcp.tool.arguments.type == "alert"`
	keys := bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`}
	subject := bib.Subject("kagent", "takecare-intendant-main")
	ep := engine.Endpoint{Host: engineHost, Port: 8083, Path: "/api/a2a/kagent/takecare-intendant-main"}
	mcp := MCP{Connector: promConn, Backend: "mcp-" + promConn, Tools: []string{"query"}, CallRule: callRule}
	routesOf := []renamed{
		{legacyMCPName(r, promConn), mcpName(r, promConn), [][2]string{{"", ""}, {"", "-calls"}, {"", BibSuffix}}},
		{legacyModelName(r, testModel), modelName(r, testModel), [][2]string{{"", BibSuffix}, {rangerCapPrefix, ""}, {rangerDenyPrefix, ""}}},
		{legacyA2AName(r), a2aName(r), nil},
	}
	seedLegacy(ctx, t, raw, gw, r, mcp, keys, subject, ep)

	target := func(gvk schema.GroupVersionKind, name string) (string, bool) {
		o := &unstructured.Unstructured{}
		o.SetGroupVersionKind(gvk)
		if err := raw.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, o); err != nil {
			if !apierrors.IsNotFound(err) {
				t.Fatal(err)
			}
			return "", false
		}
		refs, _, _ := unstructured.NestedSlice(o.Object, "spec", keyTargetRefs)
		if len(refs) != 1 {
			return "", true
		}
		n, _ := refs[0].(map[string]any)[keyName].(string)
		return n, true
	}
	step, writes := "", 0
	check := func() {
		writes++
		for _, rt := range routesOf {
			for _, route := range []string{rt.legacy, rt.name} {
				if _, ok := target(HTTPRouteGVK, route); !ok {
					continue
				}
				for _, p := range rt.policies {
					name := p[0] + route + p[1]
					if got, ok := target(PolicyGVK, name); !ok || got != route {
						t.Errorf("%s, write %d: the route %s stands without its policy %s (found %t, target %q)", step, writes, route, name, ok, got)
					}
				}
			}
		}
	}
	c := interceptor.NewClient(raw, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			err := c.Patch(ctx, obj, patch, opts...)
			check()
			return err
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			err := c.Delete(ctx, obj, opts...)
			check()
			return err
		},
	})

	step = "the upgraded operator's render"
	if err := EnsureMCP(ctx, c, gw, r, mcp); err != nil {
		t.Fatal(err)
	}
	if err := EnsureA2A(ctx, c, gw, r, ep); err != nil {
		t.Fatal(err)
	}
	if err := EnsureModel(ctx, c, gw, r, testModel); err != nil {
		t.Fatal(err)
	}
	step = "the legacy objects pruned"
	if err := Prune(ctx, c, r, map[string]bool{promConn: true}, []string{testModel}, true); err != nil {
		t.Fatal(err)
	}
	if writes == 0 {
		t.Fatal("no write was observed: the check did not bite")
	}

	want := map[schema.GroupVersionKind][]string{
		HTTPRouteGVK: {a2aName(r), mcpName(r, promConn), modelName(r, testModel)},
		BackendGVK:   {a2aName(r)},
		PolicyGVK:    {mcpName(r, promConn), CallsPolicyName(r, promConn), mcpName(r, promConn) + BibSuffix, modelName(r, testModel) + BibSuffix},
	}
	for gvk, w := range want {
		got := names(t, raw, gvk, r)
		if len(got) != len(w) {
			t.Errorf("%s after the upgrade = %v, want %v", gvk.Kind, got, w)
			continue
		}
		for _, n := range w {
			if _, ok := target(gvk, n); !ok {
				t.Errorf("%s %s missing after the upgrade (have %v)", gvk.Kind, n, got)
			}
		}
	}
	// The Ranger's copies are its own: its label and owner, for its prune.
	for _, prefix := range []string{rangerCapPrefix, rangerDenyPrefix} {
		p := get(t, raw, PolicyGVK, prefix+modelName(r, testModel))
		if p.GetLabels()[rangerLabel] != rangerOwner || p.GetLabels()[RoleLabel] != "" || len(p.GetOwnerReferences()) != 1 || p.GetOwnerReferences()[0].Name != rangerOwner {
			t.Errorf("%s: labels %v, owners %v: not the Ranger's", p.GetName(), p.GetLabels(), p.GetOwnerReferences())
		}
	}
	// A copy never overwrites what its writer rendered since.
	bibName := modelName(r, testModel) + BibSuffix
	if err := ApplyBib(ctx, raw, r, bib.AgentPolicy(ns, modelName(r, testModel), keys, []string{subject, "system:serviceaccount:kagent:other"})); err != nil {
		t.Fatal(err)
	}
	seedLegacy(ctx, t, raw, gw, r, mcp, keys, subject, ep)
	if err := EnsureModel(ctx, raw, gw, r, testModel); err != nil {
		t.Fatal(err)
	}
	exprs, _, _ := unstructured.NestedStringSlice(get(t, raw, PolicyGVK, bibName).Object, "spec", keyTraffic, keyAuthorization, "policy", "matchExpressions")
	if len(exprs) != 1 || exprs[0] != bib.AgentExpression(keys.Issuer, []string{subject, "system:serviceaccount:kagent:other"}) {
		t.Errorf("the Bib policy %s was overwritten by the legacy one's copy: %v", bibName, exprs)
	}
}

// seedLegacy writes a role's objects as an operator of 0.8 named them.
func seedLegacy(ctx context.Context, t *testing.T, c client.Client, gw Gateway, r Role, m MCP, keys bib.Keys, subject string, ep engine.Endpoint) {
	t.Helper()
	ref := func(route string) []any {
		return []any{map[string]any{keyGroup: gatewayAPIGroup, keyKind: HTTPRouteGVK.Kind, keyName: route}}
	}
	require := func(expr string) map[string]any {
		return map[string]any{keyAction: actionRequire, keyPolicy: map[string]any{keyExpressions: []any{expr}}}
	}
	mcpRoute, modelRoute, a2a := legacyMCPName(r, m.Connector), legacyModelName(r, testModel), legacyA2AName(r)
	objs := make([]*unstructured.Unstructured, 0, 10)
	calls := r.object(PolicyGVK, mcpRoute+"-calls")
	calls.Object["spec"] = map[string]any{keyTargetRefs: ref(mcpRoute), keyTraffic: map[string]any{keyAuthorization: require(CallsExpression(m.CallRule))}}
	allow := r.object(PolicyGVK, mcpRoute)
	allow.Object["spec"] = map[string]any{keyTargetRefs: ref(mcpRoute), "backend": map[string]any{keyMCP: map[string]any{keyAuthorization: require(Expression(m.Tools))}}}
	objs = append(objs, calls, allow)
	for _, route := range []string{mcpRoute, modelRoute} {
		p := bib.AgentPolicy(ns, route, keys, []string{subject})
		o := r.object(PolicyGVK, p.GetName())
		o.Object["spec"] = p.Object["spec"]
		objs = append(objs, o)
	}
	for _, prefix := range []string{rangerCapPrefix, rangerDenyPrefix} {
		o := &unstructured.Unstructured{}
		o.SetGroupVersionKind(PolicyGVK)
		o.SetName(prefix + modelRoute)
		o.SetNamespace(ns)
		o.SetLabels(map[string]string{"app.kubernetes.io/part-of": "takecare", rangerLabel: rangerOwner})
		o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: kindConfigMap, Name: rangerOwner, UID: r.Owner.UID}})
		o.Object["spec"] = map[string]any{keyTargetRefs: ref(modelRoute), keyTraffic: map[string]any{keyAuthorization: require(prefix + "marker")}}
		objs = append(objs, o)
	}
	backend := r.object(BackendGVK, a2a)
	backend.Object["spec"] = map[string]any{"a2a": map[string]any{"host": ep.Host, "port": ep.Port}}
	objs = append(objs, backend)
	for _, rt := range []struct{ name, path, match, backend string }{
		{mcpRoute, MCPPath(r, m.Connector), pathExact, m.Backend},
		{a2a, ep.Path, pathPrefix, a2a},
		{modelRoute, ModelPath(r, testModel), pathPrefix, ModelBackend(testModel)},
	} {
		o := r.object(HTTPRouteGVK, rt.name)
		if rt.name == modelRoute {
			l := o.GetLabels()
			l[ModelLabel] = testModel
			o.SetLabels(l)
		}
		o.Object["spec"] = gw.routeSpec(rt.path, rt.match, rt.backend)
		objs = append(objs, o)
	}
	for _, o := range objs {
		if err := apply.Strict(ctx, c, o); err != nil {
			t.Fatal(err)
		}
	}
}
