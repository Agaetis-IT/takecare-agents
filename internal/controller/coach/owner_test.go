// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// An engine object is trusted as a Coach's only when its owner namespace
// is the operator's. Agents of the engine namespace carrying the Coach's
// labels with another owner namespace, or none, enqueue nothing, and a
// request for a Coach outside the operator namespace ends at once instead
// of failing on the operator's cache, which holds that namespace alone.
func TestLabelledAgentsAreNotCoaches(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	const owner, ownerNS = "takecare.agaetis.fr/owner", "takecare.agaetis.fr/owner-ns"
	agent := func(name string, l map[string]string) *unstructured.Unstructured {
		a := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"type": "Declarative", "description": name,
			"declarative": map[string]any{"systemMessage": "s"}}}}
		a.SetGroupVersionKind(agentGVK)
		a.SetNamespace(engineNS)
		a.SetName(name)
		a.SetLabels(l)
		return a
	}
	for _, a := range []*unstructured.Unstructured{
		agent("foreign-coach", map[string]string{v1alpha1.LabelRole: Kind, owner: "peaks", ownerNS: "elsewhere"}),
		agent("no-ns-coach", map[string]string{v1alpha1.LabelRole: Kind, owner: "peaks"}),
		agent("foreign-doc", map[string]string{v1alpha1.LabelRole: "doc", owner: "peaks", ownerNS: "elsewhere"}),
	} {
		if err := f.c.Create(context.Background(), a); err != nil {
			t.Fatal(err)
		}
		if got := f.r.owner(context.Background(), a); len(got) != 0 {
			t.Errorf("%s enqueues %v", a.GetName(), got)
		}
	}
	// The operator namespace's Coach is the one an agent naming it
	// enqueues, whatever the agent's name: its reconcile renders its own.
	own := agent("unprefixed-coach", map[string]string{v1alpha1.LabelRole: Kind, owner: "peaks", ownerNS: ns})
	if got := f.r.owner(context.Background(), own); len(got) != 1 || got[0].Namespace != ns || got[0].Name != "peaks" {
		t.Errorf("an agent naming the operator namespace's Coach enqueues %v", got)
	}
	for _, namespace := range []string{"elsewhere", ""} {
		req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: namespace, Name: "peaks"}}
		if res, err := f.r.Reconcile(context.Background(), req); err != nil || !res.IsZero() {
			t.Errorf("a Coach in %q: %+v, %v; want nothing to do", namespace, res, err)
		}
	}
}
