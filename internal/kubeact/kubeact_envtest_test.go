// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kubeact

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const alice = "alice@example.com"

// Under the chart's admission policies, as a person holding the people's
// ClusterRoles: a forged actor and a change beyond the annotation are
// refused, each with the policy's own words and a hint; the writer's own
// requests are admitted.
func TestWriterUnderPolicies(t *testing.T) {
	env := testenv.StartActions(t)
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := client.New(env.Admin, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	subject := rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: alice}
	kine := &v1alpha1.TakeCareKine{Name: "kine", Namespace: ns,
		Spec: v1alpha1.TakeCareKineSpec{
			RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"apps"}}},
			Connectors:     v1alpha1.KineConnectors{History: []string{"history"}},
		}}
	objs := make([]client.Object, 0, 3)
	objs = append(objs, kine)
	for _, role := range []string{RoleVerdict, RolePause} {
		objs = append(objs, &rbacv1.RoleBinding{Name: "alice-" + role, Namespace: ns,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}, Subjects: []rbacv1.Subject{subject}})
	}
	for _, o := range objs {
		if err := admin.Create(ctx, o); err != nil {
			t.Fatalf("create %T %s: %v", o, o.GetName(), err)
		}
	}
	w, err := New(env.As(alice))
	if err != nil {
		t.Fatal(err)
	}
	role := Role{Kind: v1alpha1.KindTakeCareKine, Namespace: ns, Name: kine.Name}
	verdict := Verdict{Namespace: ns, Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnReview, Name: "kine-1"}, Value: v1alpha1.VerdictRight}

	// A forged actor: the policy may take a moment to apply.
	var err1 error
	_ = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		_, err1 = w.createVerdict(ctx, verdict, "bob@example.com")
		return err1 != nil && strings.Contains(err1.Error(), "takecare-verdict-actor"), nil
	})
	var refused *RefusedError
	if !errors.As(err1, &refused) || !apierrors.IsForbidden(err1) ||
		!strings.Contains(err1.Error(), "spec.actor must be your own Kubernetes username") || !strings.Contains(err1.Error(), "admission policy") {
		t.Errorf("a forged actor: %v", err1)
	}
	// A spec change through the pause's patch. Admitted before the policy
	// applies, it is undone: the next try must change the spec again, or
	// the policy would see no change and admit it.
	var err2 error
	_ = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		err2 = w.patch(ctx, role, []byte(`{"spec":{"suspend":true}}`))
		if err2 == nil {
			undo := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"suspend":false}}`))
			if err := admin.Patch(ctx, kine.DeepCopy(), undo); err != nil {
				return false, err
			}
		}
		return err2 != nil && strings.Contains(err2.Error(), "takecare-pause-only"), nil
	})
	if !errors.As(err2, &refused) || !strings.Contains(err2.Error(), "the spec changes through its pull request") {
		t.Errorf("a spec change: %v", err2)
	}

	// The writer's own requests pass.
	got, err := w.CreateVerdict(ctx, verdict)
	if err != nil || got.Spec.Actor != alice {
		t.Fatalf("CreateVerdict: %v, %+v", err, got)
	}
	if err := w.SetPause(ctx, role, time.Now().Add(time.Hour), time.Now()); err != nil {
		t.Errorf("SetPause: %v", err)
	}
	if err := w.RemovePause(ctx, role); err != nil {
		t.Errorf("RemovePause: %v", err)
	}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(kine), kine); err != nil || kine.Spec.Suspend || len(kine.Annotations) > 0 {
		t.Errorf("the Kiné after the writer: %v, suspend %t, annotations %v", err, kine.Spec.Suspend, kine.Annotations)
	}
}
