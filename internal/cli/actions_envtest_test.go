// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	person      = "alice@example.com"
	personBot   = "system:serviceaccount:" + testenv.OperatorNamespace + ":bot"
	actionsNS   = testenv.OperatorNamespace
	docNickname = "Pip"
	coachName   = "peaks"
	coachNick   = "Sky"
	coachKube   = "kubernetes"
	ownerTeam   = "sre"
)

// Spec 13 §14: each action command runs as a person holding only the
// chart's people's ClusterRoles, under the chart's admission policies.
// Their success with those rights alone proves no other write is
// attempted: any other request would be refused and fail the command.
func TestActionsAsPerson(t *testing.T) {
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
	bind := func(name, role string, s rbacv1.Subject) client.Object {
		return &rbacv1.RoleBinding{Name: name, Namespace: actionsNS,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}, Subjects: []rbacv1.Subject{s}}
	}
	alice := rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: person}
	doc := &v1alpha1.TakeCareDoc{Name: docName, Namespace: actionsNS, Annotations: map[string]string{"owner": ownerTeam},
		Spec: v1alpha1.TakeCareDocSpec{RoleCommonSpec: v1alpha1.RoleCommonSpec{DisplayName: docNickname,
			Scope: v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsApps}}}}}
	ranger := &v1alpha1.TakeCareRanger{Name: rangerName}
	coach := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: actionsNS}
	coach.Spec.DisplayName = coachNick
	coach.Spec.Scope = v1alpha1.Scope{Namespaces: []v1alpha1.Namespace{nsApps}}
	coach.Spec.Connectors.Cluster = []string{coachKube}
	coach.Spec.Connectors.Metrics = "prometheus"
	for _, obj := range []client.Object{
		bind("alice-verdict", "takecare-verdict", alice),
		bind("alice-pause", "takecare-pause", alice),
		bind("bot-verdict", "takecare-verdict", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "bot", Namespace: actionsNS}),
		doc, ranger, coach,
	} {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
		}
	}
	alicePath := kubeconfigAs(t, env.Admin, person)
	awaitPolicies(ctx, t, env, scheme, doc)
	t.Run("verdict", func(t *testing.T) { checkVerdicts(ctx, t, admin, alicePath, kubeconfigAs(t, env.Admin, personBot)) })
	t.Run("pause and resume", func(t *testing.T) { checkPause(ctx, t, admin, alicePath, doc, ranger) })
	t.Run("pause and resume a Coach", func(t *testing.T) { checkPauseCoach(ctx, t, admin, alicePath, coach) })
	t.Run("without rights", func(t *testing.T) { checkNoRights(ctx, t, kubeconfigAs(t, env.Admin, "nobody@example.com")) })
	t.Run("version skew", func(t *testing.T) { checkActionSkew(ctx, t, admin, alicePath) })
}

// checkActionSkew: the action commands warn on a version skew as the
// reading commands do, once the action is done, and never fail on it. A
// person who cannot list the platforms gets no warning and no error.
func checkActionSkew(ctx context.Context, t *testing.T, admin client.Client, alicePath string) {
	const (
		flagYes         = "--yes"
		kindClusterRole = "ClusterRole"
		platformName    = "main" // a singleton
		ahead           = "v0.8.0"
		warning         = "takecare: warning: takecare v0.8.0 and TakeCare 0.6.0 in the cluster are more than one minor version apart"
	)
	platform := &v1alpha1.TakeCarePlatform{Name: platformName, Labels: map[string]string{versionLabel: "0.6.0"},
		Spec: v1alpha1.TakeCarePlatformSpec{Models: []v1alpha1.ModelSpec{{Name: "default", BaseURL: "https://models.example/v1",
			Model: "m", APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "model", Key: "apiKey"}}}}}
	if err := admin.Create(ctx, platform); err != nil {
		t.Fatal(err)
	}

	// Without the right to list takecareplatforms: silent, exit 0.
	code, _, stderr := runActionAt(ctx, ahead, alicePath, cmdResume, docRef)
	if code != ExitOK || stderr != "" {
		t.Errorf("resume without platform rights: exit %d, stderr %q", code, stderr)
	}

	// With the reader's right on the platforms, every action warns.
	for _, obj := range []client.Object{
		&rbacv1.ClusterRole{Name: "platform-reader", Rules: []rbacv1.PolicyRule{{APIGroups: []string{v1alpha1.GroupVersion.Group},
			Resources: []string{"takecareplatforms"}, Verbs: []string{verbGet, verbList}}}},
		&rbacv1.ClusterRoleBinding{Name: "alice-platform-reader",
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindClusterRole, Name: "platform-reader"},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: person}}},
	} {
		if err := admin.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		_, _, stderr := runActionAt(ctx, ahead, alicePath, cmdResume, docRef)
		return strings.Contains(stderr, warning), nil
	}); err != nil {
		t.Fatalf("the platform reader's right never applied: %v", err)
	}
	for _, args := range [][]string{
		{cmdVerdict, invRef, valRight},
		{cmdPause, docRef, flagFor, "1h", flagYes},
		{cmdResume, docRef},
	} {
		code, out, stderr := runActionAt(ctx, ahead, alicePath, args...)
		if code != ExitOK || !strings.HasPrefix(stderr, warning) || strings.Count(stderr, "\n") != 1 || strings.Contains(out, "warning") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 0 and one warning line on stderr", args, code, out, stderr)
		}
		// --output json: stdout is the JSON alone, with the field; stderr stays empty.
		code, out, stderr = runActionAt(ctx, ahead, alicePath, append(args, flagOutput, outputJSON)...)
		var res Action
		if err := json.Unmarshal([]byte(out), &res); err != nil || code != ExitOK || stderr != "" ||
			res.VersionSkew == nil || res.VersionSkew.CLI != ahead || res.VersionSkew.Cluster != "0.6.0" {
			t.Errorf("%v --output json: exit %d, %v, stdout %q, stderr %q", args, code, err, out, stderr)
		}
	}

	// One minor apart, or a dev build: nothing.
	for _, v := range []string{"v0.7.3", "v0.5.9", devel, ""} {
		if code, _, stderr := runActionAt(ctx, v, alicePath, cmdResume, docRef); code != ExitOK || stderr != "" {
			t.Errorf("takecare %q: exit %d, stderr %q", v, code, stderr)
		}
	}
}

// checkVerdicts creates verdicts as alice, and as a ServiceAccount.
func checkVerdicts(ctx context.Context, t *testing.T, admin client.Client, alicePath, botPath string) {
	// A verdict: the actor is the person the API authenticated.
	code, out, stderr := runAction(ctx, alicePath, cmdVerdict, wordInv, invName, valWrong, flagNote, "missed the failover", flagOutput, outputJSON)
	if code != ExitOK {
		t.Fatalf("verdict: exit %d, stderr %q", code, stderr)
	}
	var res Action
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("verdict --output json: %v\n%s", err, out)
	}
	var v v1alpha1.TakeCareVerdict
	if err := admin.Get(ctx, client.ObjectKey{Namespace: actionsNS, Name: res.Verdict}, &v); err != nil {
		t.Fatal(err)
	}
	if v.Spec.Actor != person || v.Spec.Value != v1alpha1.VerdictWrong || v.Spec.Note != "missed the failover" ||
		v.Spec.TargetRef != (v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: invName}) {
		t.Errorf("verdict spec = %+v", v.Spec)
	}
	code, out, stderr = runAction(ctx, alicePath, cmdVerdict, "review/kine-1", "--value", "partly", flagItem, "a1=wrong", flagItem, "a2=right")
	if code != ExitOK || !strings.Contains(out, "Partly on TakeCareReview/kine-1, as "+person) {
		t.Errorf("verdict with items: exit %d, stdout %q, stderr %q", code, out, stderr)
	}

	// A ServiceAccount: the admission policy refuses, and says why.
	code, _, stderr = runAction(ctx, botPath, cmdVerdict, invRef, valRight)
	if code != ExitError || !strings.Contains(stderr, "a ServiceAccount never creates a verdict") || !strings.Contains(stderr, "admission policy") {
		t.Errorf("verdict as a ServiceAccount: exit %d, stderr %q", code, stderr)
	}
}

// checkPause pauses and resumes the Doc as alice, and refuses the Ranger.
func checkPause(ctx context.Context, t *testing.T, admin client.Client, alicePath string, doc *v1alpha1.TakeCareDoc, ranger *v1alpha1.TakeCareRanger) {

	// A pause, shown with the role's nickname; the annotation alone changes.
	start := time.Now()
	code, out, stderr := runAction(ctx, alicePath, cmdPause, docName, docName, flagFor, "2h")
	if code != ExitOK || !strings.Contains(out, docNickname+" · TakeCareDoc/doc is paused until") {
		t.Fatalf("pause: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	got := &v1alpha1.TakeCareDoc{}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(doc), got); err != nil {
		t.Fatal(err)
	}
	until, err := time.Parse(time.RFC3339, got.Annotations[v1alpha1.AnnotationPausedUntil])
	if err != nil || until.Before(start.Add(2*time.Hour-time.Second)) || until.After(time.Now().Add(2*time.Hour)) {
		t.Errorf("paused-until = %q (%v), want about now + 2h", got.Annotations[v1alpha1.AnnotationPausedUntil], err)
	}
	if got.Annotations["owner"] != ownerTeam || got.Spec.DisplayName != docNickname {
		t.Errorf("the pause changed more than its annotation: %+v", got.ObjectMeta)
	}
	// Already paused: without a terminal, --yes replaces it.
	if code, _, stderr = runAction(ctx, alicePath, cmdPause, docRef, flagFor, "1h"); code != ExitError || !strings.Contains(stderr, "already paused until") {
		t.Errorf("pause over a pause: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr = runAction(ctx, alicePath, cmdPause, docRef, flagFor, "1h", "--yes"); code != ExitOK {
		t.Errorf("pause --yes: exit %d, stderr %q", code, stderr)
	}

	// Resume removes it; a second resume writes nothing.
	code, out, stderr = runAction(ctx, alicePath, cmdResume, docName, docName)
	if code != ExitOK || !strings.Contains(out, "resumed: its pause until") {
		t.Errorf("resume: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(doc), got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Annotations[v1alpha1.AnnotationPausedUntil]; ok || got.Annotations["owner"] != ownerTeam {
		t.Errorf("annotations after resume = %v", got.Annotations)
	}
	code, out, _ = runAction(ctx, alicePath, cmdResume, docRef, flagOutput, outputJSON)
	if code != ExitOK || !strings.Contains(out, `"written": false`) {
		t.Errorf("resume without a pause: exit %d, stdout %q", code, out)
	}

	// The Ranger: refused by the command, nothing reaches the API.
	code, _, stderr = runAction(ctx, alicePath, cmdPause, wordRanger, rangerName, flagFor, "1h")
	if code != ExitError || !strings.Contains(stderr, neverIs) {
		t.Errorf("pause the Ranger: exit %d, stderr %q", code, stderr)
	}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(ranger), ranger); err != nil || len(ranger.Annotations) > 0 {
		t.Errorf("the Ranger: %v, annotations %v", err, ranger.Annotations)
	}

}

// checkPauseCoach pauses and resumes a Coach as alice, by its word and
// its nickname shown; the annotation alone changes.
func checkPauseCoach(ctx context.Context, t *testing.T, admin client.Client, alicePath string, coach *v1alpha1.TakeCareCoach) {
	code, out, stderr := runAction(ctx, alicePath, cmdPause, "coach", coachName, "--for", "30m")
	if code != ExitOK || !strings.Contains(out, coachNick+" · TakeCareCoach/"+coachName+" is paused until") {
		t.Fatalf("pause a Coach: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	got := &v1alpha1.TakeCareCoach{}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(coach), got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[v1alpha1.AnnotationPausedUntil] == "" || got.Spec.DisplayName != coachNick || got.Generation != 1 {
		t.Errorf("the Coach after its pause: annotations %v, generation %d", got.Annotations, got.Generation)
	}
	code, out, stderr = runAction(ctx, alicePath, cmdResume, "coach/"+coachName)
	if code != ExitOK || !strings.Contains(out, "resumed: its pause until") {
		t.Errorf("resume a Coach: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	if err := admin.Get(ctx, client.ObjectKeyFromObject(coach), got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Annotations[v1alpha1.AnnotationPausedUntil]; ok {
		t.Errorf("annotations after resume = %v", got.Annotations)
	}
}

// checkNoRights runs each command as a user without the ClusterRoles: the
// refusal names the one to bind.
func checkNoRights(ctx context.Context, t *testing.T, nobody string) {
	for _, tc := range []struct {
		args []string
		role string
	}{
		{[]string{cmdVerdict, invRef, valRight}, "ClusterRole takecare-verdict (or takecare-actions)"},
		{[]string{cmdPause, docRef, flagFor, "1h"}, "ClusterRole takecare-pause (or takecare-actions)"},
		{[]string{cmdResume, docRef}, "ClusterRole takecare-pause (or takecare-actions)"},
	} {
		code, _, stderr := runAction(ctx, nobody, tc.args...)
		if code != ExitError || !strings.Contains(stderr, "forbidden") || !strings.Contains(stderr, tc.role) {
			t.Errorf("%v without rights: exit %d, stderr %q; want 2 naming %s", tc.args, code, stderr, tc.role)
		}
	}
}

func runAction(ctx context.Context, kubeconfig string, args ...string) (code int, stdout, stderr string) {
	return runActionAt(ctx, "", kubeconfig, args...)
}

// runActionAt runs an action command as a takecare of version cliVersion.
func runActionAt(ctx context.Context, cliVersion, kubeconfig string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: cliVersion}
	code = a.run(ctx, append(args, flagKubecfg, kubeconfig))
	return code, out.String(), errOut.String()
}

// awaitPolicies waits until the person's bindings and the policies apply,
// with dry runs that store nothing.
func awaitPolicies(ctx context.Context, t *testing.T, env testenv.Env, scheme *runtime.Scheme, doc *v1alpha1.TakeCareDoc) {
	t.Helper()
	alice, err := client.New(env.As(person), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	verdict := func(actor string) *v1alpha1.TakeCareVerdict {
		return &v1alpha1.TakeCareVerdict{GenerateName: "probe-", Namespace: actionsNS, Spec: v1alpha1.TakeCareVerdictSpec{
			TargetRef: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: invName}, Value: v1alpha1.VerdictRight, Actor: actor}}
	}
	refused := func(err error, policy string) error {
		if err == nil {
			return errors.New("admitted")
		}
		if !strings.Contains(err.Error(), "ValidatingAdmissionPolicy '"+policy+"'") {
			return fmt.Errorf("not refused by %s: %w", policy, err)
		}
		return nil
	}
	for what, try := range map[string]func() error{
		"alice's verdict": func() error { return alice.Create(ctx, verdict(person), client.DryRunAll) },
		"the actor policy": func() error {
			return refused(alice.Create(ctx, verdict("bob@example.com"), client.DryRunAll), "takecare-verdict-actor")
		},
		"the pause policy": func() error {
			patch := client.RawPatch(types.MergePatchType, []byte(`{"spec":{"suspend":true}}`))
			return refused(alice.Patch(ctx, doc.DeepCopy(), patch, client.DryRunAll), "takecare-pause-only")
		},
	} {
		var last error
		if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(context.Context) (bool, error) {
			last = try()
			return last == nil, nil
		}); err != nil {
			t.Fatalf("%s: %v", what, errors.Join(err, last))
		}
	}
}
