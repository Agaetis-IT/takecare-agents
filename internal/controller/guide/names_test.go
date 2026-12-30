// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// A Guide stored with a dot in its name, or a name past the bound, before
// the rule: its conditions say why with the rule's sentence, nothing is
// rendered, no finalizer is taken, and it can still be edited and deleted.
func TestStoredGuideNameRefused(t *testing.T) {
	cfg := testenv.Start(t)
	c, err := client.New(cfg, client.Options{Scheme: newScheme(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := c.Create(ctx, &corev1.Namespace{Name: ns}); err != nil {
		t.Fatal(err)
	}
	stored := func(name string) *v1alpha1.TakeCareGuide {
		g := guideFixture()
		g.Name, g.Generation = name, 0
		return g
	}
	long := strings.Repeat("g", v1alpha1.MaxGuideName+1)
	names := map[string]string{"team.platform": v1alpha1.ReasonNameInvalid, long: v1alpha1.ReasonNameTooLong}
	testenv.StoreUnvalidated(t, cfg, "takecareguides.takecare.agaetis.fr",
		func() error {
			for name := range names {
				if err := c.Create(ctx, stored(name)); err != nil && !apierrors.IsAlreadyExists(err) {
					return err
				}
			}
			return nil
		},
		func() error { return c.Create(ctx, stored("probe.platform"), client.DryRunAll) })
	eng := &fakeEngine{agents: map[string]engine.Agent{}, models: map[string]engine.Model{}, ready: true}
	r := &Reconciler{Client: c, OperatorNamespace: ns, EngineNamespace: "kagent", Engine: eng, Models: eng}
	for name, reason := range names {
		t.Run(reason, func(t *testing.T) {
			key := client.ObjectKey{Namespace: ns, Name: name}
			var g v1alpha1.TakeCareGuide
			reconcile := func() {
				t.Helper()
				if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
					t.Fatal(err)
				}
				if err := c.Get(ctx, key, &g); err != nil {
					t.Fatal(err)
				}
			}
			reconcile()
			for _, typ := range []string{v1alpha1.ConditionEngineReady, v1alpha1.ConditionRopeReady, v1alpha1.ConditionReady} {
				if got := cond(&g, typ); got.Status != metav1.ConditionFalse || got.Reason != reason || got.Message != v1alpha1.MessageGuideName {
					t.Errorf("%s %+v, want False %s", typ, got, reason)
				}
			}
			if len(g.Finalizers) != 0 || len(eng.agents) != 0 || len(eng.models) != 0 {
				t.Errorf("finalizers %v, agents %v, models %v: want none", g.Finalizers, eng.agents, eng.models)
			}
			g.Spec.Suspend = true
			if err := c.Update(ctx, &g); err != nil {
				t.Errorf("an edit: %v", err)
			}
			reconcile()
			if err := c.Delete(ctx, &g); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &g); !apierrors.IsNotFound(err) {
				t.Errorf("the Guide after its deletion: %v", err)
			}
		})
	}
}
