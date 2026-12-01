// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// personKubeconfig is a kubeconfig on the API server whose user acts as
// person, as a training kubeconfig names its own user.
func personKubeconfig(t *testing.T, cfg *rest.Config, person string) string {
	t.Helper()
	kc := clientcmdapi.NewConfig()
	kc.Clusters[envtestName] = &clientcmdapi.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData}
	kc.AuthInfos["person"] = &clientcmdapi.AuthInfo{ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData,
		Impersonate: person, ImpersonateGroups: []string{"system:authenticated"}}
	kc.Contexts[envtestName] = &clientcmdapi.Context{Cluster: envtestName, AuthInfo: "person"}
	kc.CurrentContext = envtestName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*kc, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// checkView reads, through the view's fence, the demo, the incident's
// investigations (not another namespace's) and the Doc's nickname.
func checkView(t *testing.T, cfg *rest.Config) {
	t.Helper()
	ctx := t.Context()
	v, err := NewView(writeKubeconfig(t, cfg))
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
	g, err := NewGround(writeKubeconfig(t, env.Admin))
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

	const alice, bob = "alice@example.com", "bob@example.com"
	binding := &rbacv1.RoleBinding{Name: "alice-verdict", Namespace: Namespace,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: kubeact.RoleVerdict},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: alice}}}
	if err := admin.Create(ctx, binding); err != nil {
		t.Fatal(err)
	}
	w, err := NewVerdictWriter(personKubeconfig(t, env.Admin, alice))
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
	wb, err := NewVerdictWriter(personKubeconfig(t, env.Admin, bob))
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
