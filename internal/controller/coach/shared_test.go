// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// reviewsOf asks the cache for its own objects, not copies: neither what
// reads them nor a later write into the Coach's status, which the API
// client decodes an answer into, may change one.
func TestTheCachesReviewsAreNotModified(t *testing.T) {
	const workload = "checkout-api"
	w := ahead(winter, 60)
	d := newDesk(t, w, ahead(spring, 90))
	cached := []v1alpha1.TakeCarePeakReview{
		*ended0("covering", -1, []v1alpha1.Peak{w}, 2, func(rv *v1alpha1.TakeCarePeakReview) {
			plan := rv.Status.Plan
			plan.Floor[0].MinPods = new(int32(3))
			plan.Floor[0].Containers = []v1alpha1.FloorContainer{{Name: workload}}
			plan.FloorIncomplete = []v1alpha1.FloorIncomplete{{Peak: winter, Reason: v1alpha1.FloorProjectionBlind,
				Workload: &v1alpha1.WorkloadRef{Namespace: shop, Kind: v1alpha1.WorkloadDeployment, Name: workload}}}
			rv.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: v1alpha1.PeakAtRisk}}
			rv.Status.Findings = []v1alpha1.PeakFinding{{ID: "f1", Peak: winter}}
		}),
		*unitReview("waits", func(rv *v1alpha1.TakeCarePeakReview) { rv.CreationTimestamp = metav1.NewTime(clock0.Add(-2 * day)) }),
	}
	before := make([]v1alpha1.TakeCarePeakReview, 0, len(cached))
	for i := range cached {
		before = append(before, *cached[i].DeepCopy())
	}
	asked := false
	shared := interceptor.NewClient(d.c, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		l, ok := list.(*v1alpha1.TakeCarePeakReviewList)
		if !ok {
			return c.List(ctx, list, opts...)
		}
		var o client.ListOptions
		o.ApplyOptions(opts)
		asked = o.UnsafeDisableDeepCopy != nil && *o.UnsafeDisableDeepCopy
		// As the cache does: the items are copied, not what they point to.
		l.Items = append([]v1alpha1.TakeCarePeakReview(nil), cached...)
		return nil
	}})
	d.r.Client = shared
	c := d.at(0)
	if !asked || len(c.Status.Floor) != 2 || c.Status.LastReviewTime == nil {
		t.Fatalf("not the cache's objects (%t), or nothing read from them: %+v", asked, c.Status)
	}
	h, err := reviewsOf(t.Context(), shared, c)
	if err != nil {
		t.Fatal(err)
	}
	now := unitReview("now", func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Peaks = []v1alpha1.ReviewedPeak{{Name: winter}} })
	if got := previous(h, now, c.Spec.Scope.Namespaces); len(got) != 1 {
		t.Fatalf("previous %+v", got)
	}
	_ = unfinished(h, now)
	_, _ = h.runningUntil(defaultTimeout)
	q := d.queuer(holder(false))
	q.Client, q.Reader = shared, d.c
	if _, err := q.enqueue(t.Context(), h[1], c); err != nil && client.IgnoreNotFound(err) != nil {
		t.Fatal(err)
	}
	// The API server's answer to the status, decoded into what was written.
	p, err := d.r.plan(t.Context(), c, &status{now: d.now, level: v1alpha1.LevelApprentice})
	if err != nil {
		t.Fatal(err)
	}
	p.write(c)
	answer, err := json.Marshal(c.Status)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.NewReplacer(workload, "another", instant(c.Status.LastReviewTime.Time), instant(clock0.Add(time.Hour)), `"minPods":3`, `"minPods":4`).Replace(string(answer))
	if err := json.Unmarshal([]byte(other), &c.Status); err != nil || c.Status.FloorIncomplete[0].Workload.Name != "another" {
		t.Fatalf("%v: %+v", err, c.Status.FloorIncomplete)
	}
	if diff := cmp.Diff(before, cached); diff != "" {
		t.Errorf("the cache's reviews changed (-before +after):\n%s", diff)
	}
}
