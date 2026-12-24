// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"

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
	// agent is an engine Agent of role, owned by otherCoach of ownerNS
	// when ownerNS is not empty.
	agent := func(name, role, ownerNS string) *unstructured.Unstructured {
		a := &unstructured.Unstructured{}
		a.SetGroupVersionKind(agentGVK)
		a.SetNamespace(engineNS)
		a.SetName(name)
		l := map[string]string{v1alpha1.LabelRole: role, "takecare.agaetis.fr/owner": otherCoach}
		if ownerNS != "" {
			l["takecare.agaetis.fr/owner-ns"] = ownerNS
		}
		a.SetLabels(l)
		const typeField = "type"
		a.Object["spec"] = map[string]any{typeField: "Declarative", "description": name, "declarative": map[string]any{"systemMessage": "s"}}
		return a
	}
	for _, a := range []*unstructured.Unstructured{
		agent("foreign-coach", Kind, elsewhere),
		agent("no-ns-coach", Kind, ""),
		agent("foreign-doc", "doc", elsewhere),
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
	own := agent("unprefixed-coach", Kind, ns)
	if got := f.r.owner(context.Background(), own); len(got) != 1 || got[0].Namespace != ns || got[0].Name != otherCoach {
		t.Errorf("an agent naming the operator namespace's Coach enqueues %v", got)
	}
	// Without an operator namespace, an agent naming none enqueues
	// nothing either.
	if got := (&Reconciler{}).owner(context.Background(), agent("no-ns-coach", Kind, "")); len(got) != 0 {
		t.Errorf("with no operator namespace, an agent naming none enqueues %v", got)
	}
	for _, namespace := range []string{elsewhere, ""} {
		req := ctrl.Request{Namespace: namespace, Name: otherCoach}
		if res, err := f.r.Reconcile(context.Background(), req); err != nil || !res.IsZero() {
			t.Errorf("a Coach in %q: %+v, %v; want nothing to do", namespace, res, err)
		}
	}
}
