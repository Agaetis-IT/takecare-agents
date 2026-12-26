// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// The chart's admission policy on peak reviews (spec 19 §7), on a real API
// server. The operator is not held by it: it creates a planned review,
// adopts one made by hand, writes its status and deletes it. A person
// creates an on-demand review, whoever they are, and is refused an owner
// reference, a planned trigger and a planned review's name. The garbage
// collector takes an owner reference off, and no one else changes one.
func TestReviewsUnderTheAdmissionPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := testenv.StartActions(t)
	f := startOn(t, env)
	as := func(cfg *rest.Config) client.Client {
		c, err := client.New(cfg, client.Options{Scheme: f.c.Scheme()})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	const (
		alice  = "alice@example.com"
		rights = "peak-reviews"
	)
	person := as(env.As(alice))
	gc := as(env.As("system:serviceaccount:kube-system:generic-garbage-collector", "system:serviceaccounts", "system:serviceaccounts:kube-system"))
	manager := as(env.As("system:kube-controller-manager"))
	for _, o := range []client.Object{
		&rbacv1.Role{Name: rights, Namespace: ns, Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"takecarepeakreviews"}, Verbs: []string{"create", "get", "patch", "delete"},
		}, {
			// The right blockOwnerDeletion asks for: what is refused then is
			// refused by the policy.
			APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"takecarecoaches/finalizers"}, Verbs: []string{"update"},
		}}},
		&rbacv1.RoleBinding{Name: rights, Namespace: ns, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: rights},
			Subjects: []rbacv1.Subject{
				{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: alice},
				{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: "system:kube-controller-manager"},
			}},
	} {
		if err := f.c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{queryRange}), true)
	begin := time.Now().UTC().Truncate(time.Second).Add(60 * day)
	peak := peakAt(winter, begin, begin.Add(8*time.Hour))
	f.coach(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{peak} })
	c := f.getCoach(t, coachName)

	review := func(change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
		rv := &v1alpha1.TakeCarePeakReview{Name: "review-winter", Namespace: ns}
		rv.Spec.CoachRef = v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: coachName}
		change(rv)
		return rv
	}
	refused := func(err error, words string) (bool, string) {
		return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "'takecare-peak-review-on-demand'") && strings.Contains(err.Error(), words), fmt.Sprint(err)
	}
	owned := func(rv *v1alpha1.TakeCarePeakReview) {
		rv.OwnerReferences = newReview(c, "", "", due{}).OwnerReferences
	}
	planned := func(trigger v1alpha1.PeakReviewTrigger) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = trigger, []v1alpha1.PeakName{winter}
		}
	}
	named := func(name string) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) { rv.Name = name }
	}
	generated := func(prefix string) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) { rv.Name, rv.GenerateName = "", prefix }
	}
	const owner, trigger, name = "with no owner reference", "has the trigger OnDemand", "neither peak- nor peakdecl-"
	// Dry runs: one let through before the policy applies stores nothing.
	eventually(t, "the policy applies", func() (bool, string) { return refused(person.Create(ctx, review(owned), client.DryRunAll), owner) })
	for _, tc := range []struct {
		what   string
		change func(*v1alpha1.TakeCarePeakReview)
		words  string
	}{
		{"its Coach's owner reference", owned, owner},
		{"a plain owner reference", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Secret", Name: "other", UID: uidOther}}
		}, owner},
		{"the trigger PeakDeclared", planned(declaredBy), trigger},
		{"the trigger BeforePeak", planned(beforeBy), trigger},
		{"the trigger AfterPeak", planned(afterBy), trigger},
		{"an immediate review's name", named(declared([]v1alpha1.Peak{peak}, time.Time{}).name(c.UID, 0)), name},
		{"an offset's name", named(offsets(c, time.Now())[0].name(c.UID, 0)), name},
		{"a generated name of theirs", generated("peak-"), name},
		{"another generated name of theirs", generated("peakdecl-"), name},
		{"nothing of the operator's", func(*v1alpha1.TakeCarePeakReview) {}, ""},
		{"the trigger OnDemand", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Trigger = demandBy }, ""},
		{"a generated name", generated("review-"), ""},
		{"a name with peak in it", named("winter-peak-1"), ""},
	} {
		// The administrator is held as a person is.
		for who, cl := range map[string]client.Client{"a person": person, "the administrator": f.c} {
			err := cl.Create(ctx, review(tc.change), client.DryRunAll)
			if tc.words == "" && err != nil {
				t.Errorf("%s, %s: %v", who, tc.what, err)
			} else if ok, got := refused(err, tc.words); tc.words != "" && !ok {
				t.Errorf("%s, %s: want refused saying %q, got %s", who, tc.what, tc.words, got)
			}
		}
	}

	// The operator's own writes, under the same policy.
	f.agentReady(t)
	f.waitCondition(t, coachName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	f.clock.Store(int64(coalesceLast + time.Minute))
	f.update(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Labels = map[string]string{"touched": "yes"} })
	held := func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Status.Phase == v1alpha1.RunQueued && controls(c.UID, rv)
	}
	f.waitReview(t, declared([]v1alpha1.Peak{peak}, time.Time{}).name(c.UID, 0), "created by the operator", held)
	hand := []string{"by-hand-1", "by-hand-2"}
	for _, n := range hand {
		if err := person.Create(ctx, review(named(n))); err != nil {
			t.Fatalf("a person's review: %v", err)
		}
		f.waitReview(t, n, "adopted and written", held)
	}

	// Updates: a person changes a label, no owner reference.
	patch := func(cl client.Client, change func(*v1alpha1.TakeCarePeakReview)) error {
		var rv v1alpha1.TakeCarePeakReview
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: hand[0]}, &rv); err != nil {
			t.Fatal(err)
		}
		before := rv.DeepCopy()
		change(&rv)
		return cl.Patch(ctx, &rv, client.MergeFrom(before))
	}
	if err := patch(person, func(rv *v1alpha1.TakeCarePeakReview) { rv.Labels = map[string]string{"team": "sre"} }); err != nil {
		t.Errorf("a person's label: %v", err)
	}
	unowned := func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil }
	unblocked := func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].BlockOwnerDeletion = new(false) }
	for what, change := range map[string]func(*v1alpha1.TakeCarePeakReview){"taken off": unowned, "changed": unblocked} {
		if ok, got := refused(patch(person, change), "they do not change"); !ok {
			t.Errorf("a person's owner reference %s: %s", what, got)
		}
	}
	// Ended first: a queued review would get its owner back at once.
	rv := f.waitReview(t, hand[0], "read", held)
	before := rv.DeepCopy()
	rv.Status.Phase, rv.Status.CompletedAt = v1alpha1.RunFailed, new(metav1.Now())
	if err := f.c.Status().Patch(ctx, rv, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	// The garbage collector, under each identity it has: it lets the owner
	// go first, then takes the reference off.
	if err := patch(manager, unblocked); err != nil {
		t.Errorf("the controller manager's change: %v", err)
	}
	if err := patch(gc, unowned); err != nil {
		t.Errorf("the garbage collector's change: %v", err)
	}
	f.waitReview(t, hand[0], "without its owner", func(rv *v1alpha1.TakeCarePeakReview) bool { return len(rv.OwnerReferences) == 0 })

	// The retention deletes as the operator, and a person deletes too.
	s := &Sweeper{Client: f.r.Client, Namespace: ns, Clock: fixedClock(time.Now().Add(2 * 365 * day))}
	eventually(t, "the sweep", func() (bool, string) {
		n, err := s.Sweep(ctx)
		return n == 1 && err == nil, fmt.Sprint(n, err)
	})
	if err := person.Delete(ctx, review(named(hand[1]))); err != nil {
		t.Errorf("a person's deletion: %v", err)
	}
	// The fixture fails on any request refused to the operator.
}
