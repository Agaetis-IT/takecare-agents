// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package training

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// personCluster is a proven cluster whose kubeconfig's user is person.
func personCluster(cfg *rest.Config, person string) *Cluster {
	c := provenCluster(cfg)
	c.rest.Impersonate = rest.ImpersonationConfig{UserName: person, Groups: []string{"system:authenticated"}}
	return c
}

// checkView reads, through the view's fence, the demo, the incident's
// investigations (not another namespace's) and the Doc's nickname.
func checkView(t *testing.T, cfg *rest.Config) {
	t.Helper()
	ctx := t.Context()
	v, err := NewView(provenCluster(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Demo(ctx); err != nil {
		t.Errorf("demo: %v", err)
	}
	invs, err := v.Investigations(ctx, testAppNS)
	if err != nil || len(invs) != 1 || invs[0].Name != testInv {
		t.Errorf("investigations: %d, %v", len(invs), err)
	}
	if b := v.Byline(ctx, docRef); b != "Doctor House · TakeCareDoc/doc" {
		t.Errorf("byline %q", b)
	}
	if posts, err := v.Posts(ctx, time.Now()); err != nil || len(posts) != 0 {
		t.Errorf("posts without a report server: %v, %v", posts, err)
	}
}

// checkStarters creates one maintenance and one survey through their
// starters, exactly the on-demand records make demo-maintenance creates,
// and reads them back: the maintenance through the view, the survey and
// its proposals' ConfigMap through the survey's view, which refuses any
// other ConfigMap.
func checkStarters(t *testing.T, cfg *rest.Config, admin client.Client) {
	t.Helper()
	ctx := t.Context()
	started := map[Run]string{}
	for _, run := range []Run{RunMaintenance, RunSurvey} {
		s, err := NewStarter(provenCluster(cfg), run)
		if err != nil {
			t.Fatal(err)
		}
		name, err := s.Start(ctx)
		if err != nil || !strings.HasPrefix(name, "demo-") {
			t.Fatalf("start %s: %q, %v", run, name, err)
		}
		started[run] = name
	}
	v, err := NewView(provenCluster(cfg))
	if err != nil {
		t.Fatal(err)
	}
	var ms v1alpha1.TakeCareMaintenanceList
	if err := v.List(ctx, &ms, client.InNamespace(Namespace)); err != nil || len(ms.Items) != 1 {
		t.Fatalf("maintenances: %d, %v", len(ms.Items), err)
	}
	if d := cmp.Diff(v1alpha1.TakeCareMaintenanceSpec{MecanoRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: "mecano"},
		Trigger: v1alpha1.MaintenanceTriggerOnDemand}, ms.Items[0].Spec); d != "" || ms.Items[0].Name != started[RunMaintenance] {
		t.Errorf("maintenance %s (-want +got):\n%s", ms.Items[0].Name, d)
	}

	sv, err := NewSurveyView(provenCluster(cfg))
	if err != nil {
		t.Fatal(err)
	}
	var s v1alpha1.TakeCareSurvey
	if err := sv.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: started[RunSurvey]}, &s); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(v1alpha1.TakeCareSurveySpec{IntendantRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: "intendant"},
		Trigger: v1alpha1.TriggerOnDemand}, s.Spec); d != "" {
		t.Errorf("survey (-want +got):\n%s", d)
	}
	for name, allowed := range map[string]bool{"survey-" + s.Name + "-proposals": true, "survey-" + s.Name + "-equipment": true, "takecare-map": false} {
		cm := &corev1.ConfigMap{Name: name, Namespace: Namespace, Data: map[string]string{"a": "b"}}
		if err := admin.Create(ctx, cm); err != nil {
			t.Fatal(err)
		}
		var got corev1.ConfigMap
		err := sv.Get(ctx, client.ObjectKeyFromObject(cm), &got)
		if allowed && (err != nil || got.Data["a"] != "b") || !allowed && (err == nil || !strings.Contains(err.Error(), "only reads its own cluster's surveys")) {
			t.Errorf("%s: %v, %v", name, got.Data, err)
		}
	}
	if err := sv.List(ctx, &ms, client.InNamespace(Namespace)); err == nil {
		t.Error("the survey's view listed the maintenances")
	}
}

// On an API server with the chart's admission policies (ADR 0023): the
// view reads the demo, the incident's investigations and the Doc's
// nickname through its fence; the verdict writer creates the person's
// verdict with the kubeconfig's identity as its actor, in the demo's
// namespace only, and a person without the verdict's ClusterRole gets the
// API's refusal.
func TestViewAndVerdictWriter(t *testing.T) {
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
	g, err := NewGround(provenCluster(env.Admin))
	if err != nil {
		t.Fatal(err)
	}
	if err := applyAll(ctx, g); err != nil {
		t.Fatalf("apply the demo's manifests: %v", err)
	}
	var doc v1alpha1.TakeCareDoc
	if err := admin.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: "doc"}, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Spec.DisplayName = "Doctor House"
	if err := admin.Update(ctx, &doc); err != nil {
		t.Fatal(err)
	}
	inv := investigation(testInv, time.Now(), "", nil)
	inv.CreationTimestamp = metav1.Time{}
	inv.Labels = map[string]string{v1alpha1.LabelAlertNamespace: testAppNS}
	inv.Spec.Level = v1alpha1.LevelApprentice
	other := investigation("other-1", time.Now(), "", nil)
	other.CreationTimestamp = metav1.Time{}
	other.Labels = map[string]string{v1alpha1.LabelAlertNamespace: "elsewhere"}
	other.Spec.Level = v1alpha1.LevelApprentice
	for _, o := range []*v1alpha1.TakeCareInvestigation{&inv, &other} {
		if err := admin.Create(ctx, o); err != nil {
			t.Fatalf("create %s: %v", o.Name, err)
		}
	}

	checkView(t, env.Admin)
	checkStarters(t, env.Admin, admin)

	const alice, bob = "alice@example.com", "bob@example.com"
	binding := &rbacv1.RoleBinding{Name: "alice-verdict", Namespace: Namespace,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: kubeact.RoleVerdict},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: alice}}}
	if err := admin.Create(ctx, binding); err != nil {
		t.Fatal(err)
	}
	w, err := NewVerdictWriter(personCluster(env.Admin, alice))
	if err != nil {
		t.Fatal(err)
	}
	verdict := kubeact.Verdict{Namespace: Namespace, Value: v1alpha1.VerdictRight, Note: "found it",
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: testInv}}
	var got *v1alpha1.TakeCareVerdict
	// The binding and the policies may take a moment to apply.
	_ = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		got, err = w.CreateVerdict(ctx, verdict)
		return err == nil, nil
	})
	if err != nil {
		t.Fatalf("alice's verdict: %v", err)
	}
	if got.Spec.Actor != alice || got.Namespace != Namespace || got.Spec.Value != v1alpha1.VerdictRight {
		t.Errorf("verdict %s/%s by %q: %s", got.Namespace, got.Name, got.Spec.Actor, got.Spec.Value)
	}

	// Another namespace: refused before it leaves the process.
	verdict.Namespace = "default"
	if _, err := w.CreateVerdict(ctx, verdict); err == nil || !strings.Contains(err.Error(), "writes only your verdict") {
		t.Errorf("a verdict in another namespace: %v", err)
	}
	// A person without the ClusterRole: the API's refusal, with the hint.
	wb, err := NewVerdictWriter(personCluster(env.Admin, bob))
	if err != nil {
		t.Fatal(err)
	}
	verdict.Namespace = Namespace
	_, err = wb.CreateVerdict(ctx, verdict)
	var refused *kubeact.RefusedError
	if !errors.As(err, &refused) || !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), kubeact.RoleVerdict) {
		t.Errorf("bob's verdict: %v", err)
	}
	var verdicts v1alpha1.TakeCareVerdictList
	if err := admin.List(ctx, &verdicts); err != nil || len(verdicts.Items) != 1 {
		t.Errorf("verdicts stored: %d, %v", len(verdicts.Items), err)
	}
}
