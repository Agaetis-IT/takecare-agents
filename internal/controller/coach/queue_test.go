// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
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

func (holder) Stop(types.NamespacedName, types.UID) {}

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

// At most 4 on-demand reviews of a Coach are in the queue, the oldest; the
// others say why they wait, and take the room of one that ended. The
// automatic ones go before them all, whenever they were created, and
// another Coach's limit is its own (spec 19 §7).
func TestOnDemandReviewsWaitBehindTheAutomaticOnes(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	names := []string{"d0", "d1", "d2", "d3", "d4", "d5"}
	at := func(i int) metav1.Time { return metav1.NewTime(clock0.Add(time.Duration(i) * time.Minute)) }
	for i, name := range names {
		d.add(name, func(rv *v1alpha1.TakeCarePeakReview) { rv.CreationTimestamp = at(i) })
	}
	d.add("automatic", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Spec.Trigger, rv.CreationTimestamp = beforeBy, at(len(names))
	})
	q := d.queuer(holder(false))
	q.Queue = runs.NewQueue(16)
	// The latest is looked at first: the oldest go in all the same.
	for _, name := range []string{"d5", "d4", "d3", "d2", "d1", "d0", "automatic"} {
		rv := d.queue(q, name)
		if in, late := q.Queue.Contains(client.ObjectKeyFromObject(rv)), name == "d4" || name == "d5"; in == late || strings.HasPrefix(rv.Status.Reason, ReasonOnDemandLimit+": ") != late {
			t.Errorf("%s: in the queue %t, %q", name, in, rv.Status.Reason)
		}
	}
	next := func() string {
		key, _, err := q.Queue.NextExcept(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return key.Name
	}
	if a, b := next(), next(); a != "automatic" || b != "d0" {
		t.Errorf("served %s, then %s", a, b)
	}
	var rv v1alpha1.TakeCarePeakReview
	if err := d.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "d0"}, &rv); err != nil {
		t.Fatal(err)
	}
	rv.Status.Phase = v1alpha1.RunRunning
	if err := d.c.Status().Update(context.Background(), &rv); err != nil {
		t.Fatal(err)
	}
	if a, b := d.queue(q, "d4"), d.queue(q, "d5"); strings.HasPrefix(a.Status.Reason, ReasonOnDemandLimit) || !strings.HasPrefix(b.Status.Reason, ReasonOnDemandLimit) {
		t.Errorf("once d0 runs: d4 %q, d5 %q", a.Status.Reason, b.Status.Reason)
	}
}

// stopped records the runs the queuer stops, as "<name> but <UID>".
type stopped struct {
	holder
	said []string
}

func (s *stopped) Stop(key types.NamespacedName, but types.UID) {
	s.said = append(s.said, key.Name+" but "+string(but))
}

// The run of a review that is gone, or goes, is stopped, and it leaves the
// queue; the run of one that stays is not, whatever had its name before.
func TestAReviewThatGoesStopsItsRun(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	runner := &stopped{holder: true}
	q := d.queuer(runner)
	d.add("stays", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning })
	d.add("goes", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Phase, rv.Finalizers = v1alpha1.RunRunning, []string{"example.com/hold"}
	})
	if err := d.c.Delete(context.Background(), unitReview("goes", nil)); err != nil {
		t.Fatal(err)
	}
	d.queue(q, "stays")
	d.queue(q, "goes")
	gone := client.ObjectKey{Namespace: ns, Name: "went"}
	q.Queue.Add(gone, clock0)
	if _, err := q.Reconcile(context.Background(), ctrl.Request{NamespacedName: gone}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"stays but uid-stays", "goes but ", "went but "}; !slices.Equal(runner.said, want) || q.Queue.Contains(gone) {
		t.Errorf("stopped %q, want %q", runner.said, want)
	}
}

// The backstop ends the attempt it looked at: a review taken up again since
// stays the other run's.
func TestTheBackstopEndsItsOwnAttempt(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	start := metav1.NewTime(clock0)
	const name = "taken-up-again"
	d.add(name, func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Phase, rv.Status.Attempts, rv.Status.StartedAt = v1alpha1.RunRunning, 2, &start
	})
	q := d.queuer(holder(false))
	q.Now = func() time.Time { return clock0.Add(24 * time.Hour) }
	key := client.ObjectKey{Namespace: ns, Name: name}
	// In this order: the attempt before, then the review's own.
	for i, want := range []v1alpha1.RunPhase{v1alpha1.RunRunning, v1alpha1.RunFailed} {
		var seen, rv v1alpha1.TakeCarePeakReview
		if err := d.c.Get(t.Context(), key, &seen); err != nil {
			t.Fatal(err)
		}
		seen.Status.Attempts = int32(i + 1)
		if _, err := q.backstop(t.Context(), &seen); err != nil {
			t.Fatal(err)
		}
		if err := d.c.Get(t.Context(), key, &rv); err != nil || rv.Status.Phase != want {
			t.Errorf("seen at attempt %d: phase %s, want %s (%v)", i+1, rv.Status.Phase, want, err)
		}
	}
}

// A review enters the queue; one whose Coach runs another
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
			rv := d.queue(d.queuer(holder(false)), "by-hand")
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
			q.ScrapeWait, q.Metrics = 30*time.Second, testMetrics(t)
			rv := d.queue(q, "running")
			if n := testutil.CollectAndCount(q.Metrics.Ended); (n == 1) != tc.ended {
				t.Errorf("%d results counted, want ended %t", n, tc.ended)
			}
			abandoned := rv.Status.Phase == v1alpha1.RunFailed && strings.HasPrefix(rv.Status.Reason, v1alpha1.ReasonAbandoned) &&
				meta.IsStatusConditionFalse(rv.Status.Conditions, v1alpha1.ConditionUsageAttributed)
			if abandoned != tc.ended || (len(d.events()) == 1) != tc.ended {
				t.Errorf("%+v, want ended %t", rv.Status.RunStatus, tc.ended)
			}
		})
	}
}
