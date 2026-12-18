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

// The values of the role labels the agents below carry.
const (
	tCoachRole = "coach"
	tDocRole   = "doc"
	tPeaks     = "peaks"
	tForeignNS = "elsewhere"
)

// directModelConfig creates the engine's model configuration tDirect,
// which calls the provider itself with a key of its own.
func (h *harness) directModelConfig() {
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(modelConfigGVK)
	mc.SetName(tDirect)
	mc.SetNamespace(engineNS)
	mc.Object[tSpec] = map[string]any{tProvider: tOpenAI, "model": "m", "apiKeySecret": "real-key", "apiKeySecretKey": "k",
		tOpenAIField: map[string]any{tBaseURL: tOpenAIURL}}
	h.must(h.c.Create(h.ctx, mc))
}

// engineAgent is an agent of kind gvk in the engine namespace, on the
// model configuration tDirect, with the labels l.
func engineAgent(gvk schema.GroupVersionKind, name string, l map[string]string) *unstructured.Unstructured {
	a := &unstructured.Unstructured{}
	a.SetGroupVersionKind(gvk)
	a.SetName(name)
	a.SetNamespace(engineNS)
	a.SetLabels(l)
	a.Object[tSpec] = map[string]any{"type": "Declarative", "description": name,
		tDeclarative: map[string]any{tModelConfig: tDirect, "systemMessage": "s"}}
	return a
}

// roleAgent is an engine agent of kind gvk carrying a role's labels:
// role, owner and, when not empty, ownerNS.
func roleAgent(gvk schema.GroupVersionKind, name, role, owner, ownerNS string) *unstructured.Unstructured {
	l := map[string]string{v1alpha1.LabelRole: role, "takecare.agaetis.fr/owner": owner}
	if ownerNS != "" {
		l["takecare.agaetis.fr/owner-ns"] = ownerNS
	}
	return engineAgent(gvk, name, l)
}

// An engine object is trusted as a role's only when its name and owner
// namespace match. Third-party agents carrying a role's labels with
// another owner namespace, none, or the operator's naming a real role but
// not named after it are swept as unowned agents: the sweep completes
// and records their findings, under the operator's cache as the manager
// runs it.
func TestLabelledAgentsAreNotRoles(t *testing.T) {
	h := start(t)
	c := &v1alpha1.TakeCareCoach{Name: tPeaks, Namespace: operatorNS}
	c.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"shop"}}
	c.Spec.Connectors.Cluster = []string{connKube}
	c.Spec.Connectors.Metrics = "prometheus"
	h.must(h.c.Create(h.ctx, c))
	h.directModelConfig()
	agents := []*unstructured.Unstructured{
		roleAgent(AgentGVK, "foreign-coach", tCoachRole, tPeaks, tForeignNS),
		roleAgent(AgentGVK, "foreign-doc", tDocRole, "d", tForeignNS),
		roleAgent(AgentGVK, "no-ns-coach", tCoachRole, tPeaks, ""),
		roleAgent(AgentGVK, "no-ns-doc", tDocRole, "d", ""),
		roleAgent(AgentGVK, "unprefixed-coach", tCoachRole, tPeaks, operatorNS),
		roleAgent(SandboxAgentGVK, v1alpha1.CoachAgentPrefix+tPeaks, tCoachRole, tPeaks, operatorNS),
		roleAgent(SandboxAgentGVK, "sandboxed-doc", tDocRole, "d", tForeignNS),
	}
	for _, a := range agents {
		h.must(h.c.Create(h.ctx, a))
	}
	h.pisteur(nil)
	h.eventually("a completed sweep with every agent's findings", func() (bool, string) {
		p := h.get()
		named := make([]string, 0, len(p.Status.Findings))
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
