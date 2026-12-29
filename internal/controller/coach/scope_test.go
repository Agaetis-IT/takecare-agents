// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const checkout = v1alpha1.EntityKey("compute/checkout-api")

// Two named clusters, each read by a cluster connector of its name.
const eastCluster, westCluster = "east", "west"

// The overlap of two Coaches' scopes (spec 19 §3.1, ADR 0015 §5).
// On named clusters (ADR 0016 §5) a place is a namespace of one cluster:
// the same namespace on two clusters is not shared.
func TestSharedScope(t *testing.T) {
	local := func(ns v1alpha1.Namespace) coverage.Place { return coverage.Place{Namespace: ns} }
	east := func(ns v1alpha1.Namespace) coverage.Place { return coverage.Place{Cluster: eastCluster, Namespace: ns} }
	west := func(ns v1alpha1.Namespace) coverage.Place { return coverage.Place{Cluster: westCluster, Namespace: ns} }
	inShop := map[v1alpha1.EntityKey][]coverage.Place{checkout: {local(shop)}}
	inEastShop := map[v1alpha1.EntityKey][]coverage.Place{checkout: {east(shop)}}
	for _, tc := range []struct {
		name string
		a, b coachScope
		want []string
	}{
		{"a shared namespace", coachScope{places: []coverage.Place{local(shop), local(billing)}}, coachScope{places: []coverage.Place{local(billing)}}, []string{"namespace billing"}},
		{"a shared entity", coachScope{entities: []v1alpha1.EntityKey{checkout}}, coachScope{entities: []v1alpha1.EntityKey{checkout, "compute/other"}}, []string{"entity compute/checkout-api"}},
		{"an entity in the other's namespace", coachScope{entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inShop}, coachScope{places: []coverage.Place{local(shop)}}, []string{"entity compute/checkout-api in namespace shop"}},
		{"disjoint", coachScope{places: []coverage.Place{local(billing)}, entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inShop}, coachScope{places: []coverage.Place{local("ops")}}, nil},
		{"one namespace, two named clusters", coachScope{places: []coverage.Place{east(shop)}}, coachScope{places: []coverage.Place{west(shop)}}, nil},
		{"one namespace, one named cluster", coachScope{places: []coverage.Place{east(shop), east(billing)}}, coachScope{places: []coverage.Place{east(shop)}}, []string{"namespace east/shop"}},
		{"an entity on a named cluster, the namespace on another", coachScope{entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inEastShop}, coachScope{places: []coverage.Place{west(shop), local(shop)}}, nil},
		{"an entity on a named cluster, the namespace on it", coachScope{entities: []v1alpha1.EntityKey{checkout}, entityPlaces: inEastShop}, coachScope{places: []coverage.Place{east(shop)}}, []string{"entity compute/checkout-api in namespace east/shop"}},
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

// A Coach's places are its namespaces on each cluster its cluster
// connectors read, the local one when they name none (spec 19 §3.1, ADR
// 0016 §5).
func TestScopeOfPlaces(t *testing.T) {
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	named := func(name, cluster string) *v1alpha1.TakeCareConnector {
		c := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
		if cluster != "" {
			c.Spec.Cluster = &v1alpha1.ClusterSpec{Name: cluster}
		}
		return c
	}
	r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(s).WithObjects(named(eastCluster, eastCluster), named(westCluster, westCluster), named("local", "")).Build()}
	for _, tc := range []struct {
		name     string
		clusters []string
		want     []coverage.Place
	}{
		{"no cluster connector", nil, []coverage.Place{{Namespace: shop}}},
		{"the local cluster", []string{"local"}, []coverage.Place{{Namespace: shop}}},
		{"two named clusters", []string{eastCluster, westCluster, eastCluster}, []coverage.Place{{Cluster: eastCluster, Namespace: shop}, {Cluster: westCluster, Namespace: shop}}},
		{"a connector gone", []string{"gone"}, []coverage.Place{{Namespace: shop}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &v1alpha1.TakeCareCoach{Name: "c", Namespace: ns}
			c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop}
			c.Spec.Connectors.Cluster = tc.clusters
			got, err := r.scopeOf(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, got.places); diff != "" {
				t.Errorf("places (-want +got):\n%s", diff)
			}
		})
	}
}

// The Coach's model and MCP routes admit its agent alone, but those of its
// cluster connectors, which admit the operator besides, bound to another
// slot too or not; its A2A route and its metrics route admit the operator
// alone, applied at once (ADR 0030, decision 5).
func TestBibRoutes(t *testing.T) {
	const both = "both"
	c := &v1alpha1.TakeCareCoach{Name: "c", Namespace: ns}
	c.Spec.Connectors = v1alpha1.CoachConnectors{
		Cluster: []string{connK8s, both}, Metrics: connProm, Map: connMap,
		Changes: []string{connDep, both}, History: "past", Knowledge: []string{"docs"},
	}
	role := roleOf(c)
	const agent, op = "AGENT", "OP"
	names := []string{
		routes.ModelRouteName(role, "default"),
		routes.MCPRouteName(role, connK8s), routes.MCPRouteName(role, both), routes.MCPRouteName(role, connMap),
		routes.MCPRouteName(role, connDep), routes.MCPRouteName(role, "past"), routes.MCPRouteName(role, "docs"),
	}
	got := bibRoutesOf(&roleagent.Bib{Operator: op}, c, names, agent, &routes.MCP{Connector: connProm})
	want := []roleagent.Route{
		{Name: "role-coach-1-c-model-7-default", Subjects: []string{agent}},
		{Name: "role-coach-1-c-mcp-10-kubernetes", Subjects: []string{op, agent}},
		{Name: "role-coach-1-c-mcp-4-both", Subjects: []string{op, agent}},
		{Name: "role-coach-1-c-mcp-3-map", Subjects: []string{agent}},
		{Name: "role-coach-1-c-mcp-11-deployments", Subjects: []string{agent}},
		{Name: "role-coach-1-c-mcp-4-past", Subjects: []string{agent}},
		{Name: "role-coach-1-c-mcp-4-docs", Subjects: []string{agent}},
		{Name: "role-coach-1-c-a2a", Subjects: []string{op}, OperatorOnly: true},
		{Name: "role-coach-1-c-mcp-10-prometheus", Subjects: []string{op}, OperatorOnly: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("routes and subjects (-want +got):\n%s", diff)
	}
	if got := bibRoutesOf(&roleagent.Bib{Operator: op}, c, names, agent, nil); !cmp.Equal(want[:len(want)-1], got) {
		t.Errorf("without a metrics route: %v", got)
	}
	// The rule the gateway is given, its subjects in alphabetical order.
	const rule = `jwt.iss == "ISS" && jwt.sub in ["AGENT", "OP"]`
	if got := bib.AgentExpression("ISS", want[1].Subjects); got != rule {
		t.Errorf("the cluster route's rule is %s, want %s", got, rule)
	}
}
