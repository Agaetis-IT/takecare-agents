// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// The values of the role labels the agents below carry.
const (
	tCoachRole = "coach"
	tDocRole   = "doc"
	tPeaks     = "peaks"
	tForeignNS = "elsewhere"
	tGhost     = "ghost"
	tLongOwner = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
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

// recordingClient records the namespace of every Get and List made
// through it.
type recordingClient struct {
	client.Client
	mu         sync.Mutex
	namespaces []string
}

func (c *recordingClient) record(ns string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.namespaces = append(c.namespaces, ns)
}

func (c *recordingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.record(key.Namespace)
	return c.Client.Get(ctx, key, obj, opts...)
}

func (c *recordingClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	o := &client.ListOptions{}
	o.ApplyOptions(opts)
	c.record(o.Namespace)
	return c.Client.List(ctx, list, opts...)
}

// An engine object is trusted as a role's only when its name and owner
// namespace match and its role exists. Agents carrying a role's labels
// with another owner namespace, none, the operator's naming a real role
// but not named after it, or named after a role that does not exist are
// not that role's: each Agent gets the role its labels claim, Unverified
// at Apprentice, with no route read for it. The sweep
// completes and records their findings, under the operator's cache as
// the manager runs it, and nothing is read outside TakeCare's two
// namespaces.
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
		// Named as the role names its Agent, so that only the owner
		// namespace keeps them out: another namespace, or none.
		roleAgent(AgentGVK, v1alpha1.CoachAgentPrefix+tPeaks, tCoachRole, tPeaks, tForeignNS),
		roleAgent(AgentGVK, v1alpha1.DocAgentPrefix+tGhost, tDocRole, tGhost, tForeignNS),
		roleAgent(AgentGVK, v1alpha1.DocAgentPrefix+"d", tDocRole, "d", ""),
		roleAgent(SandboxAgentGVK, v1alpha1.CoachAgentPrefix+tPeaks, tCoachRole, tPeaks, operatorNS),
		roleAgent(SandboxAgentGVK, "sandboxed-doc", tDocRole, "d", tForeignNS),
		// In the operator namespace, owners of 63 characters, a valid
		// label value whose role key no label may hold: named as the
		// Intendant names its Agent, and not named after the Doc.
		roleAgent(AgentGVK, v1alpha1.IntendantAgentPrefix+tLongOwner, "intendant", tLongOwner, operatorNS),
		roleAgent(AgentGVK, "long-doc", tDocRole, tLongOwner, operatorNS),
		// Named as the Doc names its Agent, in the operator namespace,
		// for a Doc that does not exist.
		roleAgent(AgentGVK, v1alpha1.DocAgentPrefix+"gone", tDocRole, "gone", operatorNS),
	}
	// Under the engine reserve, an Agent named after a role is the
	// operator's or was there before the upgrade that brought the
	// reserve: those are planted with it unbound; the others anyone may
	// create.
	var reserved []client.Object
	for _, a := range agents {
		if strings.HasPrefix(a.GetName(), "takecare-") {
			reserved = append(reserved, a)
			continue
		}
		h.must(h.c.Create(h.ctx, a))
	}
	testenv.PlantBeforeReserve(t, h.env, reserved...)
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

	// None of them is a role's, read from the operator's cache: each
	// Agent claims its labels' role, Unverified at Apprentice; a
	// SandboxAgent has none.
	rec := &recordingClient{Client: h.r.Client}
	r := &Reconciler{Client: rec, Reader: h.r.Reader, OperatorNamespace: h.r.OperatorNamespace, EngineNamespace: h.r.EngineNamespace}
	inv := &pisteur.Inventory{}
	h.eventually("every agent in the cache", func() (bool, string) {
		inv = &pisteur.Inventory{}
		if err := r.collectAgents(h.ctx, inv); err != nil {
			return false, err.Error()
		}
		return len(inv.Agents) == len(agents), fmt.Sprintf("%d agents", len(inv.Agents))
	})
	if err := r.collectRoleRoutes(h.ctx, inv); err != nil {
		t.Fatalf("collect the role routes: %v", err)
	}
	for _, a := range inv.Agents {
		var want *pisteur.Role
		if a.Ref.Kind == AgentGVK.Kind {
			src := slices.IndexFunc(agents, func(o *unstructured.Unstructured) bool {
				return o.GetKind() == a.Ref.Kind && o.GetName() == a.Ref.Name
			})
			l := agents[src].GetLabels()
			want = &pisteur.Role{Kind: l[v1alpha1.LabelRole], Name: l["takecare.agaetis.fr/owner"], Namespace: l["takecare.agaetis.fr/owner-ns"],
				Level: v1alpha1.LevelApprentice, Unverified: true}
		}
		if diff := cmp.Diff(want, a.Role); diff != "" {
			t.Errorf("%s/%s role (-want +got):\n%s", a.Ref.Kind, a.Ref.Name, diff)
		}
	}
	// An Unverified role has no route read, in any namespace: AGT-02
	// names the agent's labels, never the routes of the role it claims.
	for key, rs := range inv.RoleRoutes {
		t.Errorf("routes read for %s: %+v; want none for an Unverified role", key, rs)
	}
	// No List is built from a key no label may hold.
	if rs, err := r.roleRoutes(h.ctx, routes.Role{Kind: "intendant", Name: tLongOwner, Namespace: operatorNS}); err != nil || rs != nil {
		t.Errorf("routes of a role keyed past a label's bound = %+v, %v; want none, no error", rs, err)
	}
	for _, ns := range rec.namespaces {
		if ns != operatorNS && ns != engineNS {
			t.Errorf("read in namespace %q; want TakeCare's two only (all reads: %q)", ns, rec.namespaces)
		}
	}
}
