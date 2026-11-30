// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// ADR 0023, lot M4: review --maintenance runs as a person holding get on
// the maintenance and its Mécano, and the chart's takecare-verdict
// ClusterRole, under the chart's admission policies. It shows the plan,
// and its one write is the verdict, with the person as its actor; a
// person without takecare-verdict sees the plan and gets the API's
// refusal, naming the ClusterRole, for the verdict.
func TestPlanReviewAsPerson(t *testing.T) {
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
	const reader, readerOnly = "maintenance-reader", "carol@example.com"
	bind := func(name, kind, role, user string) client.Object {
		return &rbacv1.RoleBinding{Name: name, Namespace: actionsNS,
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: role},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: user}}}
	}
	m := maintenance(v1alpha1.RunCompleted)
	status := m.Status
	m.Namespace, m.Status = actionsNS, v1alpha1.TakeCareMaintenanceStatus{}
	for _, obj := range []client.Object{
		// The rights to show the target (spec 13 §14): get on it and on its Mécano.
		&rbacv1.Role{Name: reader, Namespace: actionsNS, Rules: []rbacv1.PolicyRule{{APIGroups: []string{v1alpha1.GroupVersion.Group},
			Resources: []string{"takecaremaintenances", "takecaremecanos"}, Verbs: []string{verbGet}}}},
		bind("alice-reader", "Role", reader, person),
		bind("alice-verdict", "ClusterRole", "takecare-verdict", person),
		bind("carol-reader", "Role", reader, readerOnly),
		&v1alpha1.TakeCareMecano{Name: mecanoName, Namespace: actionsNS, Spec: v1alpha1.TakeCareMecanoSpec{RoleCommonSpec: v1alpha1.RoleCommonSpec{
			DisplayName: mecanoNick, Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsApps}}},
			Connectors: v1alpha1.MecanoConnectors{Cluster: []string{"cluster"}, Code: []string{"code"}}}},
		m,
	} {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
		}
	}
	m.Status = status
	if err := admin.Status().Update(ctx, m); err != nil {
		t.Fatalf("maintenance status: %v", err)
	}
	// The bindings apply: a dry run as alice, which stores nothing.
	asAlice, err := client.New(env.As(person), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	var last error
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(context.Context) (bool, error) {
		last = asAlice.Create(ctx, &v1alpha1.TakeCareVerdict{GenerateName: "probe-", Namespace: actionsNS, Spec: v1alpha1.TakeCareVerdictSpec{
			TargetRef: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnMaintenance, Name: maintName}, Value: v1alpha1.VerdictRight, Actor: person}},
			client.DryRunAll)
		return last == nil, nil
	}); err != nil {
		t.Fatalf("alice's binding: %v", errors.Join(err, last))
	}

	alice := kubeconfigAs(t, env.Admin, person)
	code, out, stderr := runAction(ctx, alice, cmdReview, flagMaint, maintName, flagVerdict, valPartly,
		flagItem, stepPostgres+"=wrong", flagItem, stepIngress+"=right", flagOutput, outputJSON)
	if code != ExitOK {
		t.Fatalf("review --maintenance as alice: exit %d, stderr %q", code, stderr)
	}
	var res PlanReview
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if res.Verdict == nil || res.Plan == nil || res.Mecano != mecanoNick+" · TakeCareMecano/"+mecanoName {
		t.Fatalf("result = %+v", res)
	}
	var v v1alpha1.TakeCareVerdict
	if err := admin.Get(ctx, client.ObjectKey{Namespace: actionsNS, Name: res.Verdict.Name}, &v); err != nil {
		t.Fatal(err)
	}
	want := v1alpha1.TakeCareVerdictSpec{Actor: person, Value: v1alpha1.VerdictPartly,
		TargetRef: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnMaintenance, Name: maintName},
		Items:     []v1alpha1.VerdictItem{{ID: stepPostgres, Value: v1alpha1.VerdictWrong}, {ID: stepIngress, Value: v1alpha1.VerdictRight}}}
	if v.Spec.Actor != want.Actor || v.Spec.Value != want.Value || v.Spec.TargetRef != want.TargetRef || len(v.Spec.Items) != 2 ||
		v.Spec.Items[0] != want.Items[0] || v.Spec.Items[1] != want.Items[1] {
		t.Errorf("verdict spec = %+v, want %+v", v.Spec, want)
	}

	// Carol reads the plan; her verdict is refused by RBAC, named.
	carol := kubeconfigAs(t, env.Admin, readerOnly)
	code, out, stderr = runAction(ctx, carol, cmdReview, flagMaint, maintName)
	if code != ExitOK || !strings.Contains(out, "Plan, NOT TESTED on a copy:") {
		t.Errorf("show as carol: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	code, _, stderr = runAction(ctx, carol, cmdReview, flagMaint, maintName, flagVerdict, valRight)
	if code != ExitError || !strings.Contains(stderr, "forbidden") || !strings.Contains(stderr, "ClusterRole takecare-verdict") {
		t.Errorf("verdict as carol: exit %d, stderr %q", code, stderr)
	}

	// One verdict in all: the show and the refusal wrote nothing.
	var all v1alpha1.TakeCareVerdictList
	if err := admin.List(ctx, &all, client.InNamespace(actionsNS)); err != nil {
		t.Fatal(err)
	}
	if len(all.Items) != 1 {
		t.Errorf("verdicts = %d, want 1", len(all.Items))
	}
}
