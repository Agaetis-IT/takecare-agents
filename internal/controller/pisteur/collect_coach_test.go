// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// The collector knows a Coach's agent as a TakeCare role's, with the level
// its Coach works at: AGT-02 and AGT-04 read it as they read the other
// roles' agents (spec 17 §5).
func TestCollectCoachAgent(t *testing.T) {
	c := &v1alpha1.TakeCareCoach{Name: "peaks", Namespace: operatorNS}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}
	c.Spec.Connectors = v1alpha1.CoachConnectors{Cluster: []string{"kubernetes"}, Metrics: "prometheus", Map: "map"}
	c.Status.Level = v1alpha1.LevelApprentice
	rendered, err := coach.Agent{Coach: c, EngineNamespace: engineNS, Model: coach.AgentName(c)}.Render()
	if err != nil {
		t.Fatal(err)
	}
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(AgentGVK)
	agent.SetNamespace(rendered.Namespace)
	agent.SetName(rendered.Name)
	agent.SetLabels(rendered.Labels)
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	s.AddKnownTypeWithName(AgentGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(AgentGVK.GroupVersion().WithKind(AgentGVK.Kind+"List"), &unstructured.UnstructuredList{})
	r := &Reconciler{
		Client:            fake.NewClientBuilder().WithScheme(s).WithObjects(c, agent).Build(),
		Reader:            stubReader{missing: true},
		OperatorNamespace: operatorNS, EngineNamespace: engineNS,
	}
	inv := &pisteur.Inventory{}
	if err := r.collectAgents(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	if len(inv.Agents) != 1 {
		t.Fatalf("agents: %+v", inv.Agents)
	}
	want := &pisteur.Role{
		Kind: coach.Kind, Name: "peaks", Namespace: operatorNS, Level: v1alpha1.LevelApprentice,
		Beside: map[string]bool{"role-coach-5-peaks-mcp-10-kubernetes": true}, Alone: "role-coach-5-peaks-mcp-10-prometheus",
	}
	if diff := cmp.Diff(want, inv.Agents[0].Role); diff != "" {
		t.Errorf("the Coach agent's role (-want +got):\n%s", diff)
	}
}
