// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// A review that is being deleted, kept by a finalizer, is ended: before it
// started at once, while it runs at its bound. It is never adopted, and
// holds no trigger back.
func TestADeletedReviewHoldsNothing(t *testing.T) {
	for _, phase := range []v1alpha1.RunPhase{"", v1alpha1.RunQueued, v1alpha1.RunRunning} {
		t.Run("phase "+string(phase), func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			d.at(0)
			d.add("going", func(rv *v1alpha1.TakeCarePeakReview) {
				if phase == "" {
					byHand(rv)
				}
				rv.Status.Phase, rv.Finalizers = phase, []string{"example.com/hold"}
				rv.CreationTimestamp = metav1.NewTime(clock0)
			})
			rv := d.reviews()[0]
			owners := len(rv.OwnerReferences)
			if err := d.c.Delete(context.Background(), &rv); err != nil {
				t.Fatal(err)
			}
			d.now = clock0.Add(time.Hour)
			got := d.queue(d.queuer(holder(false)), "going")
			if got.DeletionTimestamp.IsZero() || got.Status.Phase != v1alpha1.RunFailed || got.Status.Reason == "" || len(got.OwnerReferences) != owners {
				t.Errorf("%+v, owners %v", got.Status.RunStatus, got.OwnerReferences)
			}
			d.at(time.Hour)
			if n := len(d.reviews()); n != 2 {
				t.Errorf("%d reviews: the immediate one is held back", n)
			}
		})
	}
}

// The backstop's bound is counted from a start it can trust, with a timeout
// the API takes, and with a Coach's timeout for its own reviews only.
func TestTheBackstopsBound(t *testing.T) {
	const wait = backstopGrace
	started := func(after time.Duration) func(*v1alpha1.TakeCarePeakReview) {
		return func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.StartedAt = new(metav1.NewTime(clock0.Add(after))) }
	}
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		change  func(*v1alpha1.TakeCarePeakReview)
		// bound is from the creation.
		bound time.Duration
	}{
		{"no start", 20 * time.Minute, nil, 20*time.Minute + wait},
		{"a start years ahead", 20 * time.Minute, started(4000 * day), 20*time.Minute + wait},
		{"a start within the clocks' drift", 20 * time.Minute, started(24 * time.Minute), 44*time.Minute + wait},
		{"a timeout past the API's", 5000 * time.Hour, nil, 2*time.Hour + wait},
		{"another Coach's review", 20 * time.Minute, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].UID = uidOther }, defaultTimeout + wait},
		{"a reference the operator does not write", 20 * time.Minute, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences[0].BlockOwnerDeletion = nil }, defaultTimeout + wait},
		{"nobody's review", 20 * time.Minute, func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil }, defaultTimeout + wait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = &metav1.Duration{Duration: tc.timeout} })
			d.add("running", func(rv *v1alpha1.TakeCarePeakReview) {
				rv.Status.Phase, rv.CreationTimestamp = v1alpha1.RunRunning, metav1.NewTime(clock0)
				if tc.change != nil {
					tc.change(rv)
				}
			})
			q := d.queuer(holder(false))
			// At 21 minutes the start within the drift is still ahead.
			for _, at := range []time.Duration{min(21*time.Minute, tc.bound-time.Second), tc.bound - time.Second} {
				d.now = clock0.Add(at)
				if rv := d.queue(q, "running"); rv.Status.Phase != v1alpha1.RunRunning {
					t.Errorf("ended at %v, before %v", at, tc.bound)
				}
			}
			d.now = clock0.Add(tc.bound)
			if rv := d.queue(q, "running"); rv.Status.Phase != v1alpha1.RunFailed {
				t.Errorf("not ended at %v", tc.bound)
			}
		})
	}
}

// A coachRef.name that no Coach can have fails the review at once, with no
// read: the client refuses some of them itself, each time.
func TestANameNoCoachCanHave(t *testing.T) {
	for _, name := range []string{"a/b", "..", "%", "Coach", "a b"} {
		d := newDesk(t, ahead(winter, 60))
		d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) { byHand(rv); rv.Spec.CoachRef.Name = name })
		q := d.queuer(holder(false))
		q.Reader = interceptor.NewClient(d.c, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*v1alpha1.TakeCareCoach); ok {
				t.Errorf("%q was read", name)
			}
			return c.Get(ctx, key, obj, opts...)
		}})
		if rv := d.queue(q, "by-hand"); rv.Status.Phase != v1alpha1.RunFailed || rv.Status.Reason != reasonBadCoachName {
			t.Errorf("%q: %+v", name, rv.Status.RunStatus)
		}
	}
}

// The full queue is said once per episode: a review already in it, looked
// at again, is no room.
func TestQueueFullIsSaidOncePerEpisode(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.add("first", nil)
	d.add("second", nil)
	q := d.queuer(holder(true))
	for range 3 {
		d.queue(q, "first")
		d.queue(q, "second")
	}
	if e := d.events(); len(e) != 1 {
		t.Errorf("one episode: %v", e)
	}
	q.Queue.Remove(client.ObjectKey{Namespace: ns, Name: "first"})
	for range 2 {
		d.queue(q, "second")
		d.queue(q, "first")
	}
	if e := d.events(); len(e) != 1 || !strings.Contains(e[0], "review first waits") {
		t.Errorf("the next episode: %v", e)
	}
}

// A reason of the runner's stays while the review is in its queue; the
// queuer clears and replaces its own.
func TestTheQueuerKeepsTheRunnersReasons(t *testing.T) {
	const paused, busy, full = "Paused: the Coach coach is paused", ReasonCoachBusy + ": x", ReasonQueueFull + ": x"
	const demanded, slot = ReasonOnDemandLimit + ": x", ReasonWaitingForSlot + ": x"
	for _, tc := range []struct{ held, reason, want string }{
		{paused, demanded, demanded},
		{demanded, "", ""},
		{slot, "", slot},
		{paused, "", paused},
		{"Equipped: the list left a tool out", "", "Equipped: the list left a tool out"},
		{paused, busy, paused},
		{paused, full, full},
		{busy, "", ""},
		{full, "", ""},
		{full, busy, busy},
		{"", busy, busy},
	} {
		st := &v1alpha1.TakeCarePeakReviewStatus{}
		st.Phase, st.Reason = v1alpha1.RunQueued, tc.held
		if waitingFor(tc.reason)(st); st.Reason != tc.want {
			t.Errorf("%q over %q: %q, want %q", tc.reason, tc.held, st.Reason, tc.want)
		}
	}
}

// A reason is cut on a character boundary, and an owner's kind and name,
// which can be any text, are quoted and bounded in it.
func TestReasonsAreCleanAndBounded(t *testing.T) {
	at := metav1.NewTime(clock0)
	long := "x" + strings.Repeat("é", maxReason)
	for name, write := range map[string]func(*v1alpha1.TakeCarePeakReviewStatus) bool{
		"waitingFor": waitingFor(ReasonQueueFull + ": " + long), "fail": fail(long, at), "abandon": abandon(long, at),
	} {
		st := &v1alpha1.TakeCarePeakReviewStatus{}
		if st.Phase = v1alpha1.RunQueued; name == "abandon" {
			st.Phase = v1alpha1.RunRunning
		}
		if !write(st) || !utf8.ValidString(st.Reason) || len(st.Reason) > maxReason || len(st.Reason) < maxReason-1 {
			t.Errorf("%s: %d bytes, %q", name, len(st.Reason), st.Reason)
		}
	}
	d := newDesk(t, ahead(winter, 60))
	d.add("by-hand", func(rv *v1alpha1.TakeCarePeakReview) {
		byHand(rv)
		rv.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Kind\x1b[31m\n", Name: "\u202e" + strings.Repeat("n", 5000), UID: uidOther, Controller: new(true)}}
	})
	reason := d.queue(d.queuer(holder(false)), "by-hand").Status.Reason
	if !strings.HasSuffix(reason, "names the Coach coach") || strings.ContainsFunc(reason, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		t.Errorf("reason %q", reason)
	}
}

// fail and setQueued write nothing on a review that moved past their state.
func TestAStartedReviewIsNotFailed(t *testing.T) {
	for _, phase := range []v1alpha1.RunPhase{v1alpha1.RunRunning, v1alpha1.RunCompleted, v1alpha1.RunFailed, v1alpha1.RunDropped} {
		st := &v1alpha1.TakeCarePeakReviewStatus{}
		st.Phase = phase
		if fail("x", metav1.NewTime(clock0))(st) || setQueued(st) || st.Phase != phase || st.Reason != "" {
			t.Errorf("%s: %+v", phase, st.RunStatus)
		}
	}
}

// Both writes hold against one in between: an owner set meanwhile is kept,
// and an outcome written meanwhile stands.
func TestAWriteInBetweenIsKept(t *testing.T) {
	d := newDesk(t, ahead(winter, 60))
	d.add("by-hand", byHand)
	q := d.queuer(holder(false))
	q.Client = interceptor.NewClient(d.c, interceptor.Funcs{Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
		var cur v1alpha1.TakeCarePeakReview
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), &cur); err != nil {
			t.Error(err)
		}
		cur.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", UID: uidOther, Controller: new(true)}}
		if err := c.Update(ctx, &cur); err != nil {
			t.Error(err)
		}
		return c.Patch(ctx, obj, patch, opts...)
	}})
	_, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: "by-hand"})
	if rv := d.reviews()[0]; !apierrors.IsConflict(err) || len(rv.OwnerReferences) != 1 || rv.OwnerReferences[0].UID != uidOther {
		t.Errorf("err %v, owners %v", err, rv.OwnerReferences)
	}

	d = newDesk(t, ahead(winter, 60))
	d.add("running", func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Phase, rv.CreationTimestamp = v1alpha1.RunRunning, metav1.NewTime(clock0)
	})
	d.now = clock0.Add(time.Hour)
	q = d.queuer(holder(false))
	wrote := false
	q.Client = interceptor.NewClient(d.c, interceptor.Funcs{SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
		if !wrote {
			wrote = true
			var cur v1alpha1.TakeCarePeakReview
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), &cur); err != nil {
				t.Error(err)
			}
			complete(&cur, v1alpha1.RunCompleted, d.now, nil, 0)
			if err := c.Status().Update(ctx, &cur); err != nil {
				t.Error(err)
			}
		}
		return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
	}})
	if rv := d.queue(q, "running"); rv.Status.Phase != v1alpha1.RunCompleted || rv.Status.Reason != "" || len(d.events()) != 0 {
		t.Errorf("%+v", rv.Status.RunStatus)
	}
}
