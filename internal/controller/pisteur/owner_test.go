// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"fmt"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// labelled is an engine agent of kind gvk carrying the role labels l.
func labelled(gvk schema.GroupVersionKind, name string, l map[string]string) *unstructured.Unstructured {
	a := &unstructured.Unstructured{}
	a.SetGroupVersionKind(gvk)
	a.SetName(name)
	a.SetNamespace(engineNS)
	a.SetLabels(l)
	a.Object["spec"] = map[string]any{"type": "Declarative", "description": name,
		"declarative": map[string]any{"modelConfig": "direct", "systemMessage": "s"}}
	return a
}

// An engine object is trusted as a role's only when its name and owner
// namespace match. Third-party agents carrying a role's labels with
// another owner namespace, none, or the operator's naming a real role but
// not named after it are swept as unowned agents: the sweep completes
// and records their findings, under the operator's cache as the manager
// runs it.
func TestLabelledAgentsAreNotRoles(t *testing.T) {
	h := start(t)
	c := &v1alpha1.TakeCareCoach{Name: "peaks", Namespace: operatorNS}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}
	c.Spec.Connectors.Cluster = []string{"kubernetes"}
	c.Spec.Connectors.Metrics = "prometheus"
	h.must(h.c.Create(h.ctx, c))
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(modelConfigGVK)
	mc.SetName("direct")
	mc.SetNamespace(engineNS)
	mc.Object["spec"] = map[string]any{"provider": "OpenAI", "model": "m", "apiKeySecret": "real-key", "apiKeySecretKey": "k",
		"openAI": map[string]any{"baseUrl": "https://api.openai.com/v1"}}
	h.must(h.c.Create(h.ctx, mc))
	const owner, ownerNS = "takecare.agaetis.fr/owner", "takecare.agaetis.fr/owner-ns"
	agents := []*unstructured.Unstructured{
		labelled(AgentGVK, "foreign-coach", map[string]string{v1alpha1.LabelRole: "coach", owner: "peaks", ownerNS: "elsewhere"}),
		labelled(AgentGVK, "foreign-doc", map[string]string{v1alpha1.LabelRole: "doc", owner: "d", ownerNS: "elsewhere"}),
		labelled(AgentGVK, "no-ns-coach", map[string]string{v1alpha1.LabelRole: "coach", owner: "peaks"}),
		labelled(AgentGVK, "no-ns-doc", map[string]string{v1alpha1.LabelRole: "doc", owner: "d"}),
		labelled(AgentGVK, "unprefixed-coach", map[string]string{v1alpha1.LabelRole: "coach", owner: "peaks", ownerNS: operatorNS}),
		labelled(SandboxAgentGVK, v1alpha1.CoachAgentPrefix+"peaks", map[string]string{v1alpha1.LabelRole: "coach", owner: "peaks", ownerNS: operatorNS}),
		labelled(SandboxAgentGVK, "sandboxed-doc", map[string]string{v1alpha1.LabelRole: "doc", owner: "d", ownerNS: "elsewhere"}),
	}
	for _, a := range agents {
		h.must(h.c.Create(h.ctx, a))
	}
	h.pisteur(nil)
	h.eventually("a completed sweep with every agent's findings", func() (bool, string) {
		p := h.get()
		var named []string
		for _, f := range p.Status.Findings {
			named = append(named, f.Object.Kind+"/"+f.Object.Name)
		}
		for _, a := range agents {
			if !slices.Contains(named, a.GetKind()+"/"+a.GetName()) {
				return false, fmt.Sprintf("last sweep %+v, no finding on %s/%s in %v", p.Status.LastSweep, a.GetKind(), a.GetName(), named)
			}
		}
		return p.Status.LastSweep != nil && p.Status.LastSweep.Outcome == v1alpha1.SweepCompleted, fmt.Sprintf("last sweep %+v", p.Status.LastSweep)
	})

	// None of them is a role's, read from the operator's cache.
	inv := &pisteur.Inventory{}
	h.eventually("every agent in the cache", func() (bool, string) {
		inv = &pisteur.Inventory{}
		if err := h.r.collectAgents(h.ctx, inv); err != nil {
			return false, err.Error()
		}
		return len(inv.Agents) == len(agents), fmt.Sprintf("%d agents", len(inv.Agents))
	})
	for _, a := range inv.Agents {
		if a.Role != nil {
			t.Errorf("%s/%s is read as %+v's", a.Ref.Kind, a.Ref.Name, a.Role)
		}
	}
}
