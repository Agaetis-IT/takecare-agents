// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/rope"
)

// A changed rendering of the Guide's agent waits while one of its turns
// is in flight, Queued or Running: kagent rolls the agent's pod on any
// change, and the turn's task would go with it (spec 16 §10, spec 11 §9).
// EngineReady stays True with RenderPending, the Guide is read again at
// the turn's deadline, and the rendering applies once the turn ended.
func TestRenderWaitsForTheTurnsInFlight(t *testing.T) {
	for _, phase := range []v1alpha1.RunPhase{v1alpha1.RunRunning, v1alpha1.RunQueued} {
		t.Run(string(phase), func(t *testing.T) {
			f := start(t, guideFixture())
			f.reconcile(t)
			name := "takecare-guide-" + guideName
			before := f.eng.agents[name]
			if before.Instructions == "" {
				t.Fatal("no agent rendered")
			}
			now := f.r.now()
			turn := &v1alpha1.TakeCareConversation{Name: "guide-platform-0000000a", Namespace: ns, Labels: map[string]string{rope.GuideLabel: guideName},
				CreationTimestamp: metav1.NewTime(now.Add(-time.Minute)),
				Spec:              v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: shopBot}}
			if err := f.c.Create(context.Background(), turn); err != nil {
				t.Fatal(err)
			}
			turn.Status.Phase = phase
			if phase == v1alpha1.RunRunning {
				started := metav1.NewTime(now.Add(-30 * time.Second))
				turn.Status.StartedAt = &started
			}
			if err := f.c.Update(context.Background(), turn); err != nil {
				t.Fatal(err)
			}
			// Another Guide's turn in flight holds nothing back.
			other := turn.DeepCopy()
			other.ResourceVersion, other.Name, other.Spec.Guide, other.Labels = "", "guide-other-0000000b", otherGuide, map[string]string{rope.GuideLabel: otherGuide}
			if err := f.c.Create(context.Background(), other); err != nil {
				t.Fatal(err)
			}

			var g v1alpha1.TakeCareGuide
			if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: guideName}, &g); err != nil {
				t.Fatal(err)
			}
			g.Spec.Level = v1alpha1.LevelApprentice
			if err := f.c.Update(context.Background(), &g); err != nil {
				t.Fatal(err)
			}
			res, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&g)})
			if err != nil {
				t.Fatal(err)
			}
			if f.eng.agents[name].Instructions != before.Instructions {
				t.Fatal("the agent was rendered again while a turn is in flight")
			}
			held := f.reconcile(t)
			c := cond(held, v1alpha1.ConditionEngineReady)
			if c.Status != metav1.ConditionTrue || c.Reason != ReasonRenderPending || !strings.Contains(c.Message, turn.Name) {
				t.Errorf("EngineReady while held: %+v", c)
			}
			if res.RequeueAfter <= 0 || res.RequeueAfter > defaultTimeout+time.Second {
				t.Errorf("read again after %v, want by the turn's deadline", res.RequeueAfter)
			}

			turn.Status.Phase = v1alpha1.RunCompleted
			if err := f.c.Update(context.Background(), turn); err != nil {
				t.Fatal(err)
			}
			applied := f.reconcile(t)
			if f.eng.agents[name].Instructions == before.Instructions {
				t.Error("the rendering did not apply once the turn ended")
			}
			if c := cond(applied, v1alpha1.ConditionEngineReady); c.Reason != ReasonReady {
				t.Errorf("EngineReady once applied: %+v", c)
			}
		})
	}
}

// A turn's end wakes its Guide; its creation, another update or its
// deletion do not.
func TestTurnEndedPredicate(t *testing.T) {
	at := func(p v1alpha1.RunPhase) *v1alpha1.TakeCareConversation {
		c := &v1alpha1.TakeCareConversation{}
		c.Status.Phase = p
		return c
	}
	p := turnEnded{}
	for _, tc := range []struct {
		from, to v1alpha1.RunPhase
		want     bool
	}{
		{v1alpha1.RunRunning, v1alpha1.RunCompleted, true},
		{v1alpha1.RunQueued, v1alpha1.RunFailed, true},
		{v1alpha1.RunQueued, v1alpha1.RunRunning, false},
		{"", v1alpha1.RunQueued, false},
		{v1alpha1.RunCompleted, v1alpha1.RunCompleted, false},
	} {
		if got := p.Update(event.UpdateEvent{ObjectOld: at(tc.from), ObjectNew: at(tc.to)}); got != tc.want {
			t.Errorf("%s to %s: %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
	if p.Create(event.CreateEvent{Object: at("")}) || p.Delete(event.DeleteEvent{Object: at(v1alpha1.RunRunning)}) {
		t.Error("a creation or a deletion wakes the Guide")
	}
}
