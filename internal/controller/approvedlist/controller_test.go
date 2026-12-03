// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package approvedlist

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const listName = "main"

func list(generation int64) *v1alpha1.TakeCareApprovedList {
	base := "https://idp.example.com/realms/teams"
	return &v1alpha1.TakeCareApprovedList{
		ObjectMeta: metav1.ObjectMeta{Name: listName, Generation: generation},
		Spec: v1alpha1.TakeCareApprovedListSpec{
			Issuers: []v1alpha1.ApprovedIssuer{{
				Name: "corp-idp", Issuer: base, JWKSURL: base + "/certs",
				DiscoveryURL: base + "/.well-known/openid-configuration", Audience: "takecare-rope",
			}},
			Callers: []v1alpha1.ApprovedCaller{
				{Name: "team-shop-assistant", Kind: v1alpha1.CallerAssistant, Issuer: "corp-idp", Subject: "shop"},
				{Name: "alice", Kind: v1alpha1.CallerPerson, Issuer: "corp-idp", Subject: "alice"},
			},
		},
	}
}

// Spec 16 §8: Ready, the counts and the generation read.
func TestReport(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*v1alpha1.TakeCareApprovedList)
		status  metav1.ConditionStatus
		reason  string
		message string
		issuers int32
		callers int32
	}{
		{"a valid list", func(*v1alpha1.TakeCareApprovedList) {}, metav1.ConditionTrue, v1alpha1.ReasonListAccepted, "1 issuers and 2 callers approved", 1, 2},
		{"an empty list", func(l *v1alpha1.TakeCareApprovedList) { l.Spec = v1alpha1.TakeCareApprovedListSpec{} }, metav1.ConditionTrue, v1alpha1.ReasonListAccepted, "0 issuers and 0 callers approved", 0, 0},
		{"a list stored before a rule", func(l *v1alpha1.TakeCareApprovedList) { l.Spec.Callers[1].Issuer = "gone-idp" },
			metav1.ConditionFalse, v1alpha1.ReasonListInvalid, "caller alice: issuer gone-idp is not listed", 1, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := list(3)
			tt.mutate(l)
			Report(l)
			c := meta.FindStatusCondition(l.Status.Conditions, v1alpha1.ConditionReady)
			if c == nil {
				t.Fatal("no Ready condition")
			}
			if c.Status != tt.status || c.Reason != tt.reason || c.Message != tt.message || c.ObservedGeneration != 3 {
				t.Errorf("Ready %s %s %q gen %d", c.Status, c.Reason, c.Message, c.ObservedGeneration)
			}
			if l.Status.ObservedGeneration != 3 || l.Status.Issuers != tt.issuers || l.Status.Callers != tt.callers {
				t.Errorf("status %+v", l.Status)
			}
		})
	}
}

func newClient(t *testing.T, patches *int, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.TakeCareApprovedList{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
				*patches++
				return c.SubResource(sub).Patch(ctx, obj, p, opts...)
			},
			// The operator never writes the list itself.
			Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				t.Error("the reconciler updated the list")
				return nil
			},
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				t.Error("the reconciler patched the list")
				return nil
			},
		}).Build()
}

// The status is written once, then left alone while nothing changes; a
// missing list is not an error.
func TestReconcile(t *testing.T) {
	ctx := context.Background()
	var patches int
	c := newClient(t, &patches, list(1))
	r := &Reconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: listName}}
	for range 2 {
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if patches != 1 {
		t.Errorf("%d status patches, want 1", patches)
	}
	var got v1alpha1.TakeCareApprovedList
	if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if !meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionReady) || got.Status.Callers != 2 {
		t.Errorf("status %+v", got.Status)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: "absent"}}); err != nil {
		t.Errorf("a missing list: %v", err)
	}
}
