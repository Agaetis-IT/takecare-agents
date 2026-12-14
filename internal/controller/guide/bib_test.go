// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// A gateway policy's Accepted condition, in its status's ancestors.
const condAccepted, keyConds = "Accepted", "conditions"

// The Guide's agent on B1's render (spec 16 §17.1, lot B2): the sidecar
// and loopback URLs in one render; a -bib on its model and MCP routes once
// it is Ready, admitting its agent alone, never the operator, and never on
// the Rope's or the A2A route; EngineReady BibPending until the gateway
// accepts them, then Ready.
func TestGuideBib(t *testing.T) {
	keys := bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[]}`}
	f := start(t, guideFixture())
	f.r.Bib = &roleagent.Bib{
		Sidecar: bib.Sidecar{Image: "agentgateway:test@sha256:0", ReadinessPort: 15021},
		Keys:    func() bib.Keys { return keys }, Operator: bib.Subject(ns, "takecare-operator"),
	}
	g := f.reconcile(t)
	name := guideagent.AgentName(g)
	a := f.eng.agents[name]
	if a.Sidecar == nil || len(a.Tools) == 0 || !strings.HasPrefix(a.Tools[0].URL, bib.LoopbackURL()+"/mcp/") {
		t.Fatalf("agent: sidecar %v, tools %+v; want the sidecar and loopback URLs", a.Sidecar != nil, a.Tools)
	}
	if m := f.eng.models[name]; !strings.HasPrefix(m.GatewayURL, bib.LoopbackURL()+"/roles/") {
		t.Errorf("model configuration base URL %q, want the sidecar's loopback", m.GatewayURL)
	}
	policies := f.bibPolicies(t)
	want := bib.AgentExpression(keys.Issuer, []string{bib.Subject("kagent", name)})
	operator := bib.AgentExpression(keys.Issuer, []string{bib.Subject(ns, "takecare-operator")})
	model, mcps, a2a := 0, 0, 0
	for n, rule := range policies {
		switch {
		case strings.Contains(n, "-model-") && rule == want:
			model++
		case strings.Contains(n, "-mcp-") && rule == want:
			mcps++
		case strings.HasSuffix(n, "-a2a"+bib.PolicySuffix) && rule == operator:
			a2a++
		case n == ropePolicy:
		default:
			t.Errorf("%s: %s", n, rule)
		}
	}
	if model != 1 || mcps != len(a.Tools) || a2a != 1 {
		t.Errorf("%d model, %d MCP and %d A2A policies, want 1, %d and 1", model, mcps, a2a, len(a.Tools))
	}
	if c := meta.FindStatusCondition(g.Status.Conditions, v1alpha1.ConditionEngineReady); c == nil || c.Reason != v1alpha1.ReasonBibPending {
		t.Errorf("EngineReady %+v, want BibPending", c)
	}
	for n := range policies {
		if n == ropePolicy {
			continue
		}
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(bib.PolicyGVK)
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: n}, u); err != nil {
			t.Fatal(err)
		}
		accepted := map[string]any{fieldType: condAccepted, fieldStatus: string(metav1.ConditionTrue), fieldObserved: u.GetGeneration()}
		u.Object["status"] = map[string]any{"ancestors": []any{map[string]any{keyConds: []any{accepted}}}}
		if err := f.c.Update(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	g = f.reconcile(t)
	if c := meta.FindStatusCondition(g.Status.Conditions, v1alpha1.ConditionEngineReady); c == nil || c.Reason != ReasonReady {
		t.Errorf("EngineReady %+v, want Ready once accepted", c)
	}
}

// bibPolicies is each -bib policy of the namespace and its Require.
func (f *fixture) bibPolicies(t *testing.T) map[string]string {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.PolicyGVK.GroupVersion().WithKind(routes.PolicyGVK.Kind + "List"))
	if err := f.c.List(context.Background(), list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range list.Items {
		if strings.HasSuffix(p.GetName(), bib.PolicySuffix) {
			expr, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
			out[p.GetName()] = strings.Join(expr, " ")
		}
	}
	return out
}
