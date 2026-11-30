// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// pausedName names the paused Intendant of these tests.
const pausedName = "paused"

// A person's pause on the role (ADR 0023): its Paused condition, its
// status.pause and its events through a pause, ignored values and an end;
// the operator, under its own Roles, never writes the annotation.
func TestPauseCycle(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.intendant(t, pausedName, nil)
	testenv.PauseCycle(t, f.c, intendantClock{f.clock}, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareIntendant), client.ObjectKey{Namespace: ns, Name: pausedName})
}

// intendantClock moves the fixture's clock for testenv.PauseCycle.
type intendantClock struct{ *clock }

func (c intendantClock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

// A paused Intendant starts no survey: the trigger waits in
// pendingTrigger; a survey made by hand waits Queued, saying so. Once the
// pause is removed, both run (ADR 0023).
func TestPausedIntendantStartsNothing(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.grounded(t)
	f.surveyed(t, pausedName, mapServer(t, nil), func(in *v1alpha1.TakeCareIntendant) {
		in.Annotations = map[string]string{v1alpha1.AnnotationPausedUntil: f.clock.Now().UTC().Add(time.Hour).Truncate(time.Second).Format(time.RFC3339)}
	})
	ctx := context.Background()
	key := client.ObjectKey{Namespace: ns, Name: pausedName}
	deadline := time.Now().Add(waitFor)
	for {
		var in v1alpha1.TakeCareIntendant
		if err := f.c.Get(ctx, key, &in); err != nil {
			t.Fatal(err)
		}
		if meta.IsStatusConditionTrue(in.Status.Conditions, v1alpha1.ConditionPaused) && in.Status.PendingTrigger != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Paused %+v, pendingTrigger %q", meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionPaused), in.Status.PendingTrigger)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := f.surveys(t, pausedName); len(got) != 0 {
		t.Fatalf("a paused Intendant started %v", phases(got))
	}
	byHand := &v1alpha1.TakeCareSurvey{Name: "by-hand", Namespace: ns}
	byHand.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: pausedName}
	if err := f.c.Create(ctx, byHand); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, ok func(*v1alpha1.TakeCareSurvey) bool) {
		t.Helper()
		deadline := time.Now().Add(waitFor)
		for {
			var s v1alpha1.TakeCareSurvey
			if err := f.c.Get(ctx, client.ObjectKeyFromObject(byHand), &s); err != nil {
				t.Fatal(err)
			}
			if ok(&s) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("by-hand %s: %s %q", what, s.Status.Phase, s.Status.Reason)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait("waits for the pause", func(s *v1alpha1.TakeCareSurvey) bool {
		return s.Status.Phase == v1alpha1.RunQueued && strings.HasPrefix(s.Status.Reason, "Paused: the Intendant "+pausedName+" is paused until ")
	})
	var in v1alpha1.TakeCareIntendant
	if err := f.c.Get(ctx, key, &in); err != nil {
		t.Fatal(err)
	}
	in.Annotations = nil
	if err := f.c.Update(ctx, &in); err != nil {
		t.Fatal(err)
	}
	wait("runs after the pause", func(s *v1alpha1.TakeCareSurvey) bool { return s.Status.Phase == v1alpha1.RunCompleted })
}
