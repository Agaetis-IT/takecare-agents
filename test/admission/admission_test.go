// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package admission runs the chart's admission policies and people's
// ClusterRoles (ADR 0023) in an API server with RBAC on, each request made
// as an impersonated person: what an installation admits and refuses.
package admission

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	ns          = testenv.OperatorNamespace
	alice       = "alice@example.com"
	maintainer  = "maintainer@example.com"
	carol       = "carol@example.com"
	botSA       = "system:serviceaccount:" + ns + ":bot"
	policyActor = "takecare-verdict-actor"
	policyPause = "takecare-pause-only"
	policyRange = "takecare-ranger-never-paused"
	policyPist  = "takecare-pisteur-never-paused"
	policyPeak  = "takecare-peak-review-on-demand"
	until       = "2026-12-01T18:00:00Z"
	settle      = 30 * time.Second
	keyPause    = v1alpha1.AnnotationPausedUntil
)

var scheme = func() *runtime.Scheme {
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(s); err != nil {
			panic(err)
		}
	}
	return s
}()

type fixture struct {
	admin, alice, maintainer, bot client.Client
	carol                         client.Client // takecare-pause and delete, not update
	kine                          *v1alpha1.TakeCareKine
	doc                           *v1alpha1.TakeCareDoc
	coach                         *v1alpha1.TakeCareCoach
}

func newClient(t *testing.T, cfg *rest.Config) client.Client {
	t.Helper()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// setup starts the API server with the rendered policies, the roles of a
// Kiné and a Doc, and binds: alice to takecare-verdict and takecare-pause,
// the bot ServiceAccount to takecare-verdict, the maintainer to update on
// the Kinés. It waits until RBAC and every policy apply.
func setup(t *testing.T) *fixture {
	t.Helper()
	env := testenv.StartActions(t)
	ctx := context.Background()
	f := &fixture{
		admin: newClient(t, env.Admin), alice: newClient(t, env.As(alice)), maintainer: newClient(t, env.As(maintainer)),
		bot:   newClient(t, env.As(botSA, "system:serviceaccounts", "system:serviceaccounts:"+ns)),
		carol: newClient(t, env.As(carol)),
	}
	maint := &rbacv1.Role{
		Name: "maintainer", Namespace: ns,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"takecarekines"}, Verbs: []string{"get", "update", "patch"}}},
	}
	deleter := &rbacv1.Role{
		Name: "deleter", Namespace: ns,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"takecarekines"}, Verbs: []string{"delete"}}},
	}
	objs := make([]client.Object, 0, 11)
	objs = append(objs,
		maint, deleter,
		binding("carol-pause", "ClusterRole", "takecare-pause", rbacv1.Subject{Kind: rbacv1.UserKind, Name: carol}),
		binding("carol-delete", "Role", "deleter", rbacv1.Subject{Kind: rbacv1.UserKind, Name: carol}),
		binding("alice-verdict", "ClusterRole", "takecare-verdict", rbacv1.Subject{Kind: rbacv1.UserKind, Name: alice}),
		binding("alice-pause", "ClusterRole", "takecare-pause", rbacv1.Subject{Kind: rbacv1.UserKind, Name: alice}),
		binding("bot-verdict", "ClusterRole", "takecare-verdict", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "bot", Namespace: ns}),
		binding("maintainer", "Role", "maintainer", rbacv1.Subject{Kind: rbacv1.UserKind, Name: maintainer}),
	)
	f.kine = &v1alpha1.TakeCareKine{
		Name: "kine", Namespace: ns, Labels: map[string]string{"team": "sre"}, Annotations: map[string]string{"owner": "sre"},
		Spec: v1alpha1.TakeCareKineSpec{
			RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"demo-apps"}}},
			Connectors:     v1alpha1.KineConnectors{History: []string{"history"}},
		},
	}
	f.doc = &v1alpha1.TakeCareDoc{
		Name: "doc", Namespace: ns,
		Spec: v1alpha1.TakeCareDocSpec{RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{"demo-apps"}}}},
	}
	f.coach = &v1alpha1.TakeCareCoach{
		Name: "coach", Namespace: ns,
		Spec: v1alpha1.TakeCareCoachSpec{
			RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{demoApps}}},
			Connectors:     v1alpha1.CoachConnectors{Cluster: []string{"cluster"}, Metrics: "prometheus"},
		},
	}
	objs = append(objs, f.kine, f.doc, f.coach)
	for _, o := range objs {
		if err := f.admin.Create(ctx, o); err != nil {
			t.Fatalf("create %T %s: %v", o, o.GetName(), err)
		}
	}
	// RBAC first: alice's own verdict is admitted once her binding is
	// seen; then each policy, once it refuses what it is for. Dry runs go
	// through authorization and admission and store nothing, so a probe
	// admitted before a policy applies changes nothing.
	dry := client.DryRunAll
	eventually(t, "alice may create her verdict", func() error { return f.alice.Create(ctx, verdict(alice), dry) })
	eventually(t, "the actor policy applies", func() error { return refusedBy(f.alice.Create(ctx, verdict("bob@example.com"), dry), policyActor) })
	eventually(t, "the pause policy applies", func() error {
		return refusedBy(f.alice.Patch(ctx, f.kine.DeepCopy(), mergePatch(`{"spec":{"suspend":true}}`), dry), policyPause)
	})
	eventually(t, "the Ranger policy applies", func() error {
		return refusedBy(f.admin.Create(ctx, ranger(map[string]string{keyPause: until}), dry), policyRange)
	})
	eventually(t, "the Pisteur policy applies", func() error {
		return refusedBy(f.admin.Create(ctx, pisteur(map[string]string{keyPause: until}), dry), policyPist)
	})
	return f
}

func binding(name, kind, role string, s rbacv1.Subject) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		Name: name, Namespace: ns,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: role},
		Subjects: []rbacv1.Subject{s},
	}
}

func verdict(actor string) *v1alpha1.TakeCareVerdict {
	return &v1alpha1.TakeCareVerdict{
		GenerateName: "verdict-", Namespace: ns,
		Spec: v1alpha1.TakeCareVerdictSpec{
			TargetRef: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: "inv-1"},
			Value:     v1alpha1.VerdictWrong, Actor: actor,
		},
	}
}

func ranger(annotations map[string]string) client.Object {
	return &v1alpha1.TakeCareRanger{Name: "main", Annotations: annotations}
}

func pisteur(annotations map[string]string) client.Object {
	return &v1alpha1.TakeCarePisteur{
		Name: "main", Annotations: annotations,
		Spec: v1alpha1.TakeCarePisteurSpec{RoleCommonSpec: v1alpha1.RoleCommonSpec{Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{ns}}}},
	}
}

// guardrails are the roles no one pauses, each with its policy.
var guardrails = []struct {
	role, policy string
	new          func(annotations map[string]string) client.Object
}{
	{"Ranger", policyRange, ranger},
	{"Pisteur", policyPist, pisteur},
}

func mergePatch(s string) client.Patch { return client.RawPatch(types.MergePatchType, []byte(s)) }

func pausePatch(v string) client.Patch {
	return mergePatch(fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, keyPause, v))
}

// refusedBy is nil when err is the named policy's refusal.
func refusedBy(err error, policy string) error {
	switch {
	case err == nil:
		return errors.New("admitted")
	case !strings.Contains(err.Error(), "ValidatingAdmissionPolicy '"+policy+"'"):
		return fmt.Errorf("not refused by %s: %w", policy, err)
	}
	return nil
}

func eventually(t *testing.T, what string, try func() error) {
	t.Helper()
	var last error
	if err := wait.PollUntilContextTimeout(context.Background(), 100*time.Millisecond, settle, true, func(context.Context) (bool, error) {
		last = try()
		return last == nil, nil
	}); err != nil {
		t.Fatalf("%s: not within %s: %v", what, settle, last)
	}
}

func TestVerdictActor(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	v := verdict(alice)
	if err := f.alice.Create(ctx, v); err != nil {
		t.Fatalf("alice's own verdict: %v", err)
	}
	for name, tc := range map[string]struct {
		c     client.Client
		actor string
	}{
		"a forged actor":                 {f.alice, "bob@example.com"},
		"an actor with a trailing space": {f.alice, alice + " "},
		"a ServiceAccount, as itself":    {f.bot, botSA},
		"a ServiceAccount, as a person":  {f.bot, alice},
	} {
		t.Run(name, func(t *testing.T) {
			if err := refusedBy(tc.c.Create(ctx, verdict(tc.actor)), policyActor); err != nil {
				t.Error(err)
			}
			if err := tc.c.Create(ctx, verdict(tc.actor)); !apierrors.IsForbidden(err) {
				t.Errorf("refusal = %v, want 403 Forbidden", err)
			}
		})
	}
	// Create-only: a person neither changes nor deletes a verdict.
	v.Spec.Value = v1alpha1.VerdictRight
	if err := f.alice.Update(ctx, v); !apierrors.IsForbidden(err) {
		t.Errorf("alice updates her verdict: %v, want Forbidden", err)
	}
	if err := f.alice.Delete(ctx, v); !apierrors.IsForbidden(err) {
		t.Errorf("alice deletes her verdict: %v, want Forbidden", err)
	}
}

func TestPauseOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		obj   client.Object
		patch client.Patch
	}{
		{"set a pause on the Kiné", f.kine, pausePatch(until)},
		{"extend it", f.kine, pausePatch("2026-12-01T20:00:00Z")},
		{"remove it", f.kine, mergePatch(fmt.Sprintf(`{"metadata":{"annotations":{%q:null}}}`, keyPause))},
		{"set a pause on the Doc", f.doc, pausePatch(until)},
		{"an unparsable date, shape", f.doc, pausePatch("2026-13-45T25:61:61Z")}, // the operator ignores it
	} {
		if err := f.alice.Patch(ctx, tc.obj.DeepCopyObject().(client.Object), tc.patch); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	refused := map[string]struct {
		patch client.Patch
		code  func(error) bool
	}{
		"the spec":              {mergePatch(`{"spec":{"level":"Practitioner"}}`), apierrors.IsForbidden},
		"the spec with a pause": {mergePatch(fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}},"spec":{"suspend":true}}`, keyPause, until)), apierrors.IsForbidden},
		"a label":               {mergePatch(`{"metadata":{"labels":{"team":"other"}}}`), apierrors.IsForbidden},
		"a new label":           {mergePatch(`{"metadata":{"labels":{"extra":"x"}}}`), apierrors.IsForbidden},
		"another annotation":    {mergePatch(`{"metadata":{"annotations":{"owner":"me"}}}`), apierrors.IsForbidden},
		"a new annotation":      {mergePatch(`{"metadata":{"annotations":{"extra":"x"}}}`), apierrors.IsForbidden},
		"an annotation removed": {mergePatch(`{"metadata":{"annotations":{"owner":null}}}`), apierrors.IsForbidden},
		"a finalizer":           {mergePatch(`{"metadata":{"finalizers":["example.com/hold"]}}`), apierrors.IsForbidden},
		"a suffix after Z":      {pausePatch(until + "junk"), apierrors.IsInvalid},
		"a trailing space":      {pausePatch(until + " "), apierrors.IsInvalid},
		"an offset":             {pausePatch("2026-12-01T19:00:00+01:00"), apierrors.IsInvalid},
		"fractional seconds":    {pausePatch("2026-12-01T18:00:00.5Z"), apierrors.IsInvalid},
		"a duration":            {pausePatch("2h"), apierrors.IsInvalid},
		"a lower-case z":        {pausePatch("2026-12-01T18:00:00z"), apierrors.IsInvalid},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			err := f.alice.Patch(ctx, f.kine.DeepCopy(), tc.patch)
			if e := refusedBy(err, policyPause); e != nil {
				t.Fatal(e)
			}
			if !tc.code(err) {
				t.Errorf("refusal %v: wrong status", err)
			}
		})
	}

	// An owner reference. The API server's OwnerReferencesPermissionEnforcement
	// plugin, on in this environment as in OpenShift, refuses it first to
	// whoever may not delete the object; carol may, without update, so her
	// request reaches the policy.
	ref := `{"metadata":{"ownerReferences":[{"apiVersion":"v1","kind":"ConfigMap","name":"owner","uid":"6f1c2b0e-3d4a-4e5f-8a9b-0c1d2e3f4a5b"}]}}`
	eventually(t, "carol may pause", func() error { return f.carol.Patch(ctx, f.kine.DeepCopy(), pausePatch(until), client.DryRunAll) })
	if err := refusedBy(f.carol.Patch(ctx, f.kine.DeepCopy(), mergePatch(ref)), policyPause); err != nil {
		t.Errorf("an owner reference: %v", err)
	}

	// RBAC: takecare-pause reaches neither the status, nor update, nor
	// the Ranger.
	k := f.kine.DeepCopy()
	if err := f.alice.Status().Patch(ctx, k, mergePatch(`{"status":{"level":"Expert"}}`)); !apierrors.IsForbidden(err) {
		t.Errorf("alice patches the status: %v, want Forbidden", err)
	}
	if err := f.alice.Get(ctx, client.ObjectKeyFromObject(k), k); err != nil {
		t.Fatal(err)
	}
	if err := f.alice.Update(ctx, k); !apierrors.IsForbidden(err) {
		t.Errorf("alice updates the Kiné: %v, want Forbidden", err)
	}

	// The Coach, paused as the other roles (spec 19 §19): its pause set
	// and cleared; its spec, its status and an update refused.
	for _, p := range []client.Patch{pausePatch(until), mergePatch(fmt.Sprintf(`{"metadata":{"annotations":{%q:null}}}`, keyPause))} {
		if err := f.alice.Patch(ctx, f.coach.DeepCopy(), p); err != nil {
			t.Errorf("alice pauses the Coach: %v", err)
		}
	}
	if err := refusedBy(f.alice.Patch(ctx, f.coach.DeepCopy(), mergePatch(`{"spec":{"suspend":true}}`)), policyPause); err != nil {
		t.Errorf("alice changes the Coach's spec: %v", err)
	}
	c := f.coach.DeepCopy()
	if err := f.alice.Status().Patch(ctx, c, mergePatch(`{"status":{"level":"Expert"}}`)); !apierrors.IsForbidden(err) {
		t.Errorf("alice patches the Coach's status: %v, want Forbidden", err)
	}
	if err := f.alice.Get(ctx, client.ObjectKeyFromObject(c), c); err != nil {
		t.Fatal(err)
	}
	if err := f.alice.Update(ctx, c); !apierrors.IsForbidden(err) {
		t.Errorf("alice updates the Coach: %v, want Forbidden", err)
	}

	// Whoever holds update is not constrained: their lasting changes go
	// through the pull request.
	if err := f.maintainer.Patch(ctx, f.kine.DeepCopy(), mergePatch(`{"spec":{"suspend":true},"metadata":{"labels":{"team":"platform"}}}`)); err != nil {
		t.Errorf("the maintainer changes the spec: %v", err)
	}
}

// TestGuardrailNeverPaused: no one pauses the Ranger or the Pisteur, at
// its creation or after, a cluster admin included.
func TestGuardrailNeverPaused(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, g := range guardrails {
		t.Run(g.role, func(t *testing.T) {
			if err := refusedBy(f.admin.Create(ctx, g.new(map[string]string{keyPause: until})), g.policy); err != nil {
				t.Errorf("a %s created paused: %v", g.role, err)
			}
			if err := f.admin.Create(ctx, g.new(nil)); err != nil {
				t.Fatal(err)
			}
			err := f.admin.Patch(ctx, g.new(nil), pausePatch(until))
			if refused := refusedBy(err, g.policy); refused != nil {
				t.Errorf("a cluster admin pauses the %s: %v", g.role, refused)
			} else if want := "the " + g.role + " takes no " + keyPause; !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q does not say %q", err, want)
			}
			if err := f.alice.Patch(ctx, g.new(nil), pausePatch(until)); !apierrors.IsForbidden(err) {
				t.Errorf("alice pauses the %s: %v, want Forbidden", g.role, err)
			}
			// Other annotations stay free for its maintainers.
			if err := f.admin.Patch(ctx, g.new(nil), mergePatch(`{"metadata":{"annotations":{"owner":"sre"}}}`)); err != nil {
				t.Errorf("another annotation on the %s: %v", g.role, err)
			}
		})
	}
}

// TestGuardrailAlreadyPaused: a Ranger or a Pisteur that carries the
// annotation from a window without the policy's binding keeps it unchanged
// through other changes and may lose it, but never gets a new value.
func TestGuardrailAlreadyPaused(t *testing.T) {
	f := setup(t)
	for _, g := range guardrails {
		t.Run(g.role, func(t *testing.T) {
			ctx := context.Background()
			b := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
			if err := f.admin.Get(ctx, client.ObjectKey{Name: g.policy}, b); err != nil {
				t.Fatal(err)
			}
			if err := f.admin.Delete(ctx, b.DeepCopy()); err != nil {
				t.Fatal(err)
			}
			paused := map[string]string{keyPause: until}
			eventually(t, "the "+g.role+" policy is unbound", func() error { return f.admin.Create(ctx, g.new(paused), client.DryRunAll) })
			if err := f.admin.Create(ctx, g.new(paused)); err != nil {
				t.Fatal(err)
			}
			again := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
				Name: b.Name, Labels: b.Labels,
				Spec: b.Spec,
			}
			if err := f.admin.Create(ctx, again); err != nil {
				t.Fatal(err)
			}
			later := pausePatch("2026-12-01T20:00:00Z")
			eventually(t, "the "+g.role+" policy applies again", func() error {
				return refusedBy(f.admin.Patch(ctx, g.new(nil), later, client.DryRunAll), g.policy)
			})
			if err := refusedBy(f.admin.Patch(ctx, g.new(nil), pausePatch("2026-12-01T17:00:00Z")), g.policy); err != nil {
				t.Errorf("an earlier value on a paused %s: %v", g.role, err)
			}
			if err := refusedBy(f.admin.Patch(ctx, g.new(nil), pausePatch("not a time")), g.policy); err != nil {
				t.Errorf("another value on a paused %s: %v", g.role, err)
			}
			if err := f.admin.Patch(ctx, g.new(nil), mergePatch(`{"metadata":{"annotations":{"owner":"sre"}}}`)); err != nil {
				t.Errorf("another annotation beside the same value on the %s: %v", g.role, err)
			}
			if err := f.admin.Patch(ctx, g.new(nil), mergePatch(fmt.Sprintf(`{"metadata":{"annotations":{%q:null}}}`, keyPause))); err != nil {
				t.Errorf("the annotation removed from the %s: %v", g.role, err)
			}
		})
	}
}

// TestPolicyObjects: the rendered policies refuse, never warn or audit
// only, and fail closed.
func TestPolicyObjects(t *testing.T) {
	policies, bindings := map[string]bool{}, map[string]bool{}
	for _, o := range testenv.ActionsObjects(t) {
		switch o.GetKind() {
		case "ValidatingAdmissionPolicy":
			if fp, _, _ := unstructured.NestedString(o.Object, "spec", "failurePolicy"); fp != "Fail" {
				t.Errorf("%s: failurePolicy %q, want Fail", o.GetName(), fp)
			}
			policies[o.GetName()] = true
		case "ValidatingAdmissionPolicyBinding":
			actions, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "validationActions")
			name, _, _ := unstructured.NestedString(o.Object, "spec", "policyName")
			if len(actions) != 1 || actions[0] != "Deny" || name != o.GetName() {
				t.Errorf("binding %s: actions %v, policy %s", o.GetName(), actions, name)
			}
			bindings[name] = true
		case "ClusterRole":
		default:
			t.Errorf("unexpected %s %s", o.GetKind(), o.GetName())
		}
	}
	for _, p := range []string{policyActor, policyPause, policyRange, policyPist, policyPeak} {
		if !policies[p] || !bindings[p] {
			t.Errorf("%s: policy %v, binding %v", p, policies[p], bindings[p])
		}
	}
}
