// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// renders is an engine that holds one rendering of the agent.
type renders struct {
	engine.Agents
	engine.Models
	holds   string
	applied int
}

func (r *renders) RenderedHash(context.Context, engine.Agent) (string, error) { return r.holds, nil }

func (*renders) Hash(a engine.Agent) string { return a.Instructions }

func (r *renders) EnsureAgent(_ context.Context, a engine.Agent) error {
	r.holds = a.Instructions
	r.applied++
	return nil
}

func (*renders) EnsureModel(context.Context, engine.Model) error { return nil }

func (*renders) AgentReadiness(context.Context, string, string) (engine.Readiness, error) {
	return engine.Readiness{Ready: true}, nil
}

// A new rendering waits for the running review to end, at most until its
// timeout: applied during it, it would take the review's task away (spec 19
// §9). The same rendering, a first one, another Coach's review and one that
// waits hold nothing.
func TestARunningReviewHoldsANewRendering(t *testing.T) {
	const old, changed = "old", "new"
	start := clock0
	running := func(rv *v1alpha1.TakeCarePeakReview) {
		rv.Status.Phase, rv.Status.StartedAt = v1alpha1.RunRunning, &metav1.Time{Time: start}
	}
	for _, tc := range []struct {
		name   string
		holds  string
		review func(*v1alpha1.TakeCarePeakReview)
		after  time.Duration
		held   bool
	}{
		{"a review runs", old, running, time.Minute, true},
		{"to its last second", old, running, 20*time.Minute - time.Second, true},
		{"past its timeout", old, running, 20 * time.Minute, false},
		{"the same rendering", changed, running, time.Minute, false},
		{"a first rendering", "", running, time.Minute, false},
		{"a review that waits to be resumed", old, func(rv *v1alpha1.TakeCarePeakReview) {
			running(rv)
			rv.Status.Phase = v1alpha1.RunQueued
		}, time.Minute, true},
		{"a review that waits", old, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunQueued }, time.Minute, false},
		{"a review of another Coach", old, func(rv *v1alpha1.TakeCarePeakReview) {
			running(rv)
			rv.OwnerReferences[0].UID = uidOther
		}, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesk(t, ahead(winter, 60))
			d.edit(func(c *v1alpha1.TakeCareCoach) { c.Spec.Reviews.Timeout = &metav1.Duration{Duration: 20 * time.Minute} })
			d.add("r", tc.review)
			e := &renders{holds: tc.holds}
			d.r.Engine, d.r.Models = e, e
			c, st := d.coach(), &status{now: start.Add(tc.after)}
			wait, err := d.r.apply(context.Background(), c, engine.Agent{Instructions: changed}, engine.Model{}, st)
			if err != nil {
				t.Fatal(err)
			}
			ready := meta.FindStatusCondition(st.conditions, v1alpha1.ConditionEngineReady)
			if ready == nil || ready.Status != metav1.ConditionTrue {
				t.Fatalf("EngineReady = %+v", ready)
			}
			if !tc.held {
				if wait != 0 || e.holds != changed || st.pendingSince != nil || ready.Reason != ReasonReady {
					t.Errorf("wait %s, applied %d times, pending since %v, %s", wait, e.applied, st.pendingSince, ready.Reason)
				}
				return
			}
			if want := 20*time.Minute - tc.after + time.Second; wait != want || e.applied != 0 {
				t.Errorf("wait %s, want %s; applied %d times", wait, want, e.applied)
			}
			if ready.Reason != ReasonRenderPending || !strings.Contains(ready.Message, "review r ") || !st.pendingSince.Time.Equal(st.now) {
				t.Errorf("%s %q, pending since %v", ready.Reason, ready.Message, st.pendingSince)
			}
			// It waits since it was first seen, and the status says so.
			c.Status.RenderPendingSince = &metav1.Time{Time: start}
			if _, err := d.r.apply(context.Background(), c, engine.Agent{Instructions: changed}, engine.Model{}, st); err != nil || !st.pendingSince.Time.Equal(start) {
				t.Errorf("pending since %v (%v)", st.pendingSince, err)
			}
			c = d.coach()
			if err := d.r.writeStatus(context.Background(), c, st); err != nil || d.coach().Status.RenderPendingSince == nil {
				t.Errorf("status %v (%v)", d.coach().Status.RenderPendingSince, err)
			}
			st.pendingSince = nil
			if err := d.r.writeStatus(context.Background(), c, st); err != nil || d.coach().Status.RenderPendingSince != nil {
				t.Errorf("status still %v (%v)", d.coach().Status.RenderPendingSince, err)
			}
		})
	}
}
