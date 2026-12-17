// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const checkout = v1alpha1.EntityKey("compute/checkout-api")

// The overlap of two Coaches' scopes (spec 19 §3.1, ADR 0015 §5).
func TestSharedScope(t *testing.T) {
	inShop := map[v1alpha1.EntityKey][]coverage.Place{checkout: {{Namespace: shop}}}
	for _, tc := range []struct {
		name string
		a, b coachScope
		want []string
	}{
		{"a shared namespace", coachScope{namespaces: []v1alpha1.Namespace{shop, billing}}, coachScope{namespaces: []v1alpha1.Namespace{billing}}, []string{"namespace billing"}},
		{"a shared entity", coachScope{entities: []v1alpha1.EntityKey{checkout}}, coachScope{entities: []v1alpha1.EntityKey{checkout, "compute/other"}}, []string{"entity compute/checkout-api"}},
		{"an entity in the other's namespace", coachScope{entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inShop}, coachScope{namespaces: []v1alpha1.Namespace{shop}}, []string{"entity compute/checkout-api in namespace shop"}},
		{"disjoint", coachScope{namespaces: []v1alpha1.Namespace{billing}, entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inShop}, coachScope{namespaces: []v1alpha1.Namespace{"ops"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sharedScope(tc.a, tc.b)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("shared (-want +got):\n%s", diff)
			}
			if back := sharedScope(tc.b, tc.a); !cmp.Equal(back, got) {
				t.Errorf("not symmetric: %v", back)
			}
		})
	}
}

// The Coach's model and MCP routes admit its agent alone, the operator
// calling none of them in this lot; its A2A route the operator alone,
// applied at once (ADR 0030, decision 5).
func TestBibRoutes(t *testing.T) {
	c := &v1alpha1.TakeCareCoach{Name: "c", Namespace: ns}
	role := roleOf(c)
	const agent, op = "AGENT", "OP"
	names := []string{routes.ModelRouteName(role, "default"), routes.MCPRouteName(role, "kubernetes")}
	got := bibRoutesOf(&roleagent.Bib{Operator: op}, role, names, agent)
	want := []roleagent.Route{
		{Name: "role-coach-1-c-model-7-default", Subjects: []string{agent}},
		{Name: "role-coach-1-c-mcp-10-kubernetes", Subjects: []string{agent}},
		{Name: "role-coach-1-c-a2a", Subjects: []string{op}, OperatorOnly: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("routes and subjects (-want +got):\n%s", diff)
	}
}
