// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kevents "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// waitReview waits for a review of the API server, by name.
func (f *fixture) waitReview(t *testing.T, name, what string, cond func(*v1alpha1.TakeCarePeakReview) bool) *v1alpha1.TakeCarePeakReview {
	t.Helper()
	var rv v1alpha1.TakeCarePeakReview
	eventually(t, name+" "+what, func() (bool, string) {
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &rv); err != nil {
			return false, err.Error()
		}
		return cond(&rv), fmt.Sprintf("%+v, owners %v", rv.Status.RunStatus, rv.OwnerReferences)
	})
	return &rv
}

// The Coach's reviews under the operator's own Roles (spec 19 §7, §8, §14,
// §16): a declared peak's immediate review is created and stays Queued,
// saying that nothing runs it yet; completed, it gives the Coach's floor; a
// review made by hand is adopted by the Coach it names, and one that
// belongs to another object is not; the retention deletes what is past it.
// Then a status the API server really refuses for its size.
func TestReviewsUnderTheOperatorsRoles(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{queryRange}), true)
	begin := time.Now().UTC().Truncate(time.Second).Add(60 * day)
	peak := peakAt(winter, begin, begin.Add(8*time.Hour))
	f.coach(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Peaks = []v1alpha1.Peak{peak} })
	f.agentReady(t)
	f.waitCondition(t, coachName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	eventually(t, "the change recorded", func() (bool, string) {
		c := f.getCoach(t, coachName)
		return c.Status.PeaksChange != nil && entries(c) == unread && c.Status.ObservedGeneration == c.Generation, fmt.Sprintf("%+v", c.Status)
	})

	f.clock.Store(int64(coalesceLast + time.Minute))
	// The injected clock wakes nobody: a change of its metadata does.
	f.update(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Labels = map[string]string{"touched": "yes"} })
	name := ""
	eventually(t, "the immediate review", func() (bool, string) {
		c := f.getCoach(t, coachName)
		name = c.Status.LastReview
		return name != "", fmt.Sprintf("%+v", c.Status)
	})
	c := f.getCoach(t, coachName)
	held := func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Status.Phase == v1alpha1.RunQueued && rv.Status.Reason == messageNoRunner && metav1.IsControlledBy(rv, c)
	}
	rv := f.waitReview(t, name, "held", held)
	if rv.Spec.Trigger != declaredBy || len(rv.Spec.Peaks) != 1 {
		t.Errorf("review %+v", rv.Spec)
	}

	// Two reviews made by hand: one with no owner, one that is another
	// object's.
	for n, owner := range map[string][]metav1.OwnerReference{
		"by-hand": nil,
		planted:   {{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTakeCareCoach, Name: otherCoach, UID: uidOther, Controller: new(true)}},
	} {
		byHand := &v1alpha1.TakeCarePeakReview{Name: n, Namespace: ns, OwnerReferences: owner}
		byHand.Spec.CoachRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareCoach, Name: coachName}
		if err := f.c.Create(context.Background(), byHand); err != nil {
			t.Fatal(err)
		}
	}
	f.waitReview(t, "by-hand", "adopted and held", held)
	f.waitReview(t, planted, "failed, its owner kept", func(rv *v1alpha1.TakeCarePeakReview) bool {
		return rv.Status.Phase == v1alpha1.RunFailed && len(rv.OwnerReferences) == 1 && rv.OwnerReferences[0].UID == uidOther
	})

	complete(rv, v1alpha1.RunCompleted, time.Now(), []v1alpha1.Peak{peak}, 3)
	if err := f.c.Status().Update(context.Background(), rv); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the floor", func() (bool, string) {
		c := f.getCoach(t, coachName)
		return len(c.Status.Floor) == 3 && entries(c) == "", fmt.Sprintf("%+v", c.Status)
	})

	// Two years on: the review the floor comes from stays, the planted one
	// goes.
	s := &Sweeper{Client: f.r.Client, Namespace: ns, Clock: fixedClock(time.Now().Add(2 * 365 * day))}
	eventually(t, "the sweep", func() (bool, string) {
		_, err := s.Sweep(context.Background())
		if err != nil {
			return false, err.Error()
		}
		err = f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: planted}, &v1alpha1.TakeCarePeakReview{})
		return apierrors.IsNotFound(err), fmt.Sprint(err)
	})
	f.waitReview(t, name, "kept", func(*v1alpha1.TakeCarePeakReview) bool { return true })

	// Past what etcd holds, which the byte cap never lets happen: the real
	// refusal is recognized, and the write is made again without the lines.
	f.stop()
	rec := kevents.NewFakeRecorder(10)
	r := &Reconciler{Client: f.c, Recorder: rec, OperatorNamespace: ns}
	big := floor{kept: []peakLines{{peak: winter, window: v1alpha1.PeakWindow{From: peak.Start, To: peak.End}, lines: v1alpha1.MaxFloorLines}}}
	for i := range v1alpha1.MaxFloorLines {
		l := lineOf(peak, fmt.Sprintf("%s-%04d", strings.Repeat("w", 240), i))
		for k := range v1alpha1.MaxFloorContainers {
			l.Containers = append(l.Containers, v1alpha1.FloorContainer{Name: fmt.Sprintf("c%02d-%s", k, strings.Repeat("y", 59)), Memory: resource.MustParse("410Mi")})
		}
		big.lines = append(big.lines, l)
	}
	eventually(t, "the write without the lines", func() (bool, string) {
		c := f.getCoach(t, coachName)
		raw := c.DeepCopy()
		raw.Status.Floor = big.lines
		err := f.c.Status().Update(context.Background(), raw)
		if err == nil {
			t.Fatal("the API server took an object past etcd's limit")
		}
		if apierrors.IsConflict(err) {
			// A last write of the operator that stops.
			return false, err.Error()
		}
		t.Logf("the refusal: %d %s: %v", err.(apierrors.APIStatus).Status().Code, apierrors.ReasonForError(err), err) //nolint:errorlint // the API server's own answer, not wrapped
		if !tooLarge(err) {
			t.Fatalf("not recognized as too large: %v", err)
		}
		err = r.writeStatus(context.Background(), c, &status{level: c.Status.Level, plan: &planned{floor: big}})
		return err == nil, fmt.Sprint(err)
	})
	c = f.getCoach(t, coachName)
	if len(c.Status.Floor) != 0 || entries(c) != "winter FloorTooLarge" || len(rec.Events) != 1 {
		t.Errorf("%d lines, entries %q, %d events", len(c.Status.Floor), entries(c), len(rec.Events))
	}
}
