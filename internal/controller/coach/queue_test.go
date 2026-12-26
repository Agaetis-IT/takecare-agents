// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

type holder bool

func (h holder) Holds(types.NamespacedName) bool { return bool(h) }

func (d *desk) queuer(runner Holder) *ReviewQueuer {
	return &ReviewQueuer{Client: d.c, Queue: runs.NewQueue(1), Recorder: d.rec, Runs: runner, Now: func() time.Time { return d.now }}
}

// queue reconciles one review and reads it back.
func (d *desk) queue(q *ReviewQueuer, name string) *v1alpha1.TakeCarePeakReview {
	d.t.Helper()
	key := client.ObjectKey{Namespace: ns, Name: name}
	if _, err := q.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		d.t.Fatal(err)
	}
	var rv v1alpha1.TakeCarePeakReview
	if err := d.c.Get(context.Background(), key, &rv); err != nil {
		d.t.Fatal(err)
	}
	return &rv
}

// A review made by hand has no phase and no owner.
func byHand(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase, rv.OwnerReferences = "", nil }

// With no runner, as in this version, a review stays Queued and says so,
// owned by its Coach, and nothing enters the queue.
func TestReviewsWaitForARunner(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.add("by-hand", byHand)
	q := d.queuer(nil)
	for range 2 {
		rv := d.queue(q, "by-hand")
		owner := metav1.GetControllerOf(rv)
		if rv.Status.Phase != v1alpha1.RunQueued || !strings.Contains(rv.Status.Reason, "does not run peak reviews yet") || owner == nil || owner.UID != uidCoach || len(rv.OwnerReferences) != 1 {
			t.Errorf("review %+v, owners %v", rv.Status.RunStatus, rv.OwnerReferences)
		}
	}
	if q.Queue.Len() != 0 {
		t.Error("the review entered a queue nobody serves")
	}
}

// With a runner: a review enters the queue; one whose Coach runs another
// says CoachBusy; the full queue says QueueFull, once on the Coach, and
// the review stays Queued.
func TestQueuedReviewsSayWhyTheyWait(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	for _, name := range []string{"first", "second"} {
		d.add(name, byHand)
	}
	q := d.queuer(holder(true))
	if rv := d.queue(q, "first"); rv.Status.Phase != v1alpha1.RunQueued || rv.Status.Reason != "" || !q.Queue.Contains(client.ObjectKeyFromObject(rv)) {
		t.Errorf("first %+v", rv.Status.RunStatus)
	}
	for range 2 {
		if rv := d.queue(q, "second"); rv.Status.Phase != v1alpha1.RunQueued || !strings.HasPrefix(rv.Status.Reason, ReasonQueueFull+": ") {
			t.Errorf("second %+v", rv.Status.RunStatus)
		}
	}
	if e := d.events(); len(e) != 1 || !strings.HasPrefix(e[0], "Warning "+ReasonQueueFull) {
		t.Errorf("events %v", e)
	}
	d.add("running", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
	if rv := d.queue(q, "first"); rv.Status.Reason != ReasonCoachBusy+": the Coach coach runs review running" {
		t.Errorf("first, while another runs: %q", rv.Status.Reason)
	}
}

// A review made by hand is adopted by the Coach it names and no other: one
// that belongs to another object, another Coach's review included, keeps
// its owner and ends Failed, saying why; so does one whose Coach does not
// exist or goes.
func TestAdoption(t *testing.T) {
	const uidPlain = types.UID("uid-cm")
	other := metav1.OwnerReference{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach, Name: otherCoach, UID: uidOther, Controller: new(true)}
	plain := metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", UID: uidPlain}
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.TakeCarePeakReview)
		going  bool
		// owners are the UIDs after; failed the reason's phrase.
		owners []types.UID
		failed string
	}{
		{"no owner", nil, false, []types.UID{uidCoach}, ""},
		{"an owner that is not its controller", func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{plain} }, false, []types.UID{uidPlain, uidCoach}, ""},
		{"another Coach's review", func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{other} }, false, []types.UID{uidOther}, `belongs to another object, "TakeCareCoach" "` + otherCoach + `"`},
		{"a plain reference to its Coach", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.OwnerReferences = []metav1.OwnerReference{plain, {APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach, Name: coachName, UID: uidCoach}}
		}, false, []types.UID{uidPlain, uidCoach}, ""},
		{"a controller reference the operator does not write", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach, Name: coachName, UID: uidCoach, Controller: new(true)}}
		}, false, []types.UID{uidCoach}, reasonNotOurs},
		{"no owner, already queued", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunQueued }, false, nil, reasonNoOwner},
		{"no owner, a planned trigger", func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Spec.Trigger, rv.Spec.Peaks = beforeBy, []v1alpha1.PeakName{winter}
		}, false, nil, reasonNoOwner},
		{"another level than its Coach's", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Level = v1alpha1.LevelExpert }, false, nil, "asks for the Expert level"},
		{"its Coach's level", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.Level = v1alpha1.LevelApprentice }, false, []types.UID{uidCoach}, ""},
		{"no such Coach", func(rv *v1alpha1.TakeCarePeakReview) { rv.Spec.CoachRef.Name = otherCoach }, false, nil, "the Coach peaks does not exist"},
		{"its Coach goes", nil, true, nil, "the Coach coach is being deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			if tc.going {
				d.edit(func(c *v1alpha1.TakeCareCoach) { c.Finalizers = []string{Finalizer} })
				if err := d.c.Delete(context.Background(), d.coach()); err != nil {
					t.Fatal(err)
				}
			}
			d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) {
				byHand(rv)
				if tc.change != nil {
					tc.change(rv)
				}
			})
			rv := d.queue(d.queuer(nil), "by-hand")
			owners := make([]types.UID, 0, len(rv.OwnerReferences))
			for _, o := range rv.OwnerReferences {
				owners = append(owners, o.UID)
			}
			if !slices.Equal(owners, tc.owners) {
				t.Errorf("owners %v, want %v", owners, tc.owners)
			}
			if tc.failed == "" {
				if rv.Status.Phase != v1alpha1.RunQueued || !metav1.IsControlledBy(rv, d.coach()) {
					t.Errorf("%+v", rv.Status.RunStatus)
				}
				return
			}
			if rv.Status.Phase != v1alpha1.RunFailed || !strings.Contains(rv.Status.Reason, tc.failed) || rv.Status.CompletedAt == nil {
				t.Errorf("%+v, want Failed saying %q", rv.Status.RunStatus, tc.failed)
			}
		})
	}
}

// A review that belongs to another Coach neither holds this one's triggers
// back nor gives it a floor, whatever Coach it names.
func TestAnotherCoachsReviewIsNotThisOnes(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.at(0)
	d.add(planted, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.OwnerReferences = []metav1.OwnerReference{{Name: otherCoach, UID: uidOther, Controller: new(true)}}
		rv.CreationTimestamp = metav1.NewTime(clock0.Add(-time.Hour))
	})
	d.at(coalesceLast)
	d.want("5 minutes after", "OnDemand [], PeakDeclared [winter]")
	if c := d.coach(); c.Status.LastReview == planted {
		t.Error("the planted review is the Coach's last")
	}
}

// The backstop ends a Running review nobody holds past its bound, Failed
// Abandoned with its usage not measured; a held one, or one within its
// bound, is left.
func TestBackstop(t *testing.T) {
	const timeout = 20 * time.Minute
	bound := timeout + 30*time.Second + backstopGrace
	for _, tc := range []struct {
		name  string
		after time.Duration
		runs  Holder
		ended bool
	}{
		{"past its bound, held by nobody", bound, holder(false), true},
		{"past its bound, no runner", bound, nil, true},
		{"held", bound, holder(true), false},
		{"within its bound", bound - time.Second, holder(false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = &metav1.Duration{Duration: timeout} })
			d.add("running", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Status.Phase, rv.Status.StartedAt = v1alpha1.RunRunning, new(metav1.NewTime(clock0))
			})
			d.now = clock0.Add(tc.after)
			q := d.queuer(tc.runs)
			q.ScrapeWait = 30 * time.Second
			rv := d.queue(q, "running")
			abandoned := rv.Status.Phase == v1alpha1.RunFailed && strings.HasPrefix(rv.Status.Reason, v1alpha1.ReasonAbandoned) &&
				meta.IsStatusConditionFalse(rv.Status.Conditions, v1alpha1.ConditionUsageAttributed)
			if abandoned != tc.ended || (len(d.events()) == 1) != tc.ended {
				t.Errorf("%+v, want ended %t", rv.Status.RunStatus, tc.ended)
			}
		})
	}
}
