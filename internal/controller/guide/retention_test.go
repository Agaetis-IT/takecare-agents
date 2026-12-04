// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                       { return c.now }
func (c fixedClock) After(time.Duration) <-chan time.Time { return make(chan time.Time) }

func conversation(name, guide string, phase v1alpha1.RunPhase, created time.Time) *v1alpha1.TakeCareConversation {
	c := &v1alpha1.TakeCareConversation{Name: name, Namespace: ns, CreationTimestamp: metav1.NewTime(created)}
	c.Spec = v1alpha1.TakeCareConversationSpec{Guide: guide, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: shopBot}
	c.Status.Phase = phase
	return c
}

func at(t time.Time) *metav1.Time { m := metav1.NewTime(t); return &m }

func remaining(t *testing.T, c client.Client) []string {
	t.Helper()
	var list v1alpha1.TakeCareConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(list.Items))
	for _, x := range list.Items {
		out = append(out, x.Name)
	}
	slices.Sort(out)
	return out
}

// Spec 16 §9, §14: by age, 30 days after the last turn, whatever the
// creation; a conversation whose turn runs is kept.
func TestSweepByAge(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	month := DefaultConversationRetention
	lastTurnOld := conversation("last-turn-old", guideName, v1alpha1.RunCompleted, now.Add(-2*month))
	lastTurnOld.Status.LastTurnTime = at(now.Add(-month - time.Minute))
	lastTurnRecent := conversation("last-turn-recent", guideName, v1alpha1.RunCompleted, now.Add(-2*month))
	lastTurnRecent.Status.LastTurnTime = at(now.Add(-month + time.Minute))
	turnsOnly := conversation("turns-only", guideName, v1alpha1.RunCompleted, now.Add(-2*month))
	turnsOnly.Status.Turns = []v1alpha1.ConversationTurn{{Time: metav1.NewTime(now.Add(-2 * month))}, {Time: metav1.NewTime(now.Add(-time.Hour))}}
	running := conversation("running", guideName, v1alpha1.RunRunning, now.Add(-2*month))
	queued := conversation("queued", guideName, v1alpha1.RunQueued, now.Add(-2*month))
	noTurn := conversation("no-turn", guideName, v1alpha1.RunFailed, now.Add(-month-time.Hour))
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).
		WithObjects(lastTurnOld, lastTurnRecent, turnsOnly, running, queued, noTurn).Build()
	s := &Sweeper{Client: c, Namespace: ns, Clock: fixedClock{now}}
	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"last-turn-recent", "queued", "running", "turns-only"}
	if got := remaining(t, c); n != 2 || !slices.Equal(got, want) {
		t.Errorf("deleted %d, left %v, want 2 and %v", n, got, want)
	}
}

// By count, per Guide: past the cap the oldest go, each Guide its own cap.
func TestSweepByCount(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	objs := make([]client.Object, 0, 7)
	for i := range 5 {
		x := conversation(fmt.Sprintf("a-%d", i), "a", v1alpha1.RunCompleted, now.Add(-time.Duration(i)*time.Hour))
		x.Status.LastTurnTime = at(now.Add(-time.Duration(i) * time.Hour))
		objs = append(objs, x)
	}
	for i := range 2 {
		objs = append(objs, conversation(fmt.Sprintf("b-%d", i), "b", v1alpha1.RunCompleted, now.Add(-time.Duration(i)*time.Hour)))
	}
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(objs...).Build()
	s := &Sweeper{Client: c, Namespace: ns, MaxKept: 3, Clock: fixedClock{now}}
	if _, err := s.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"a-0", "a-1", "a-2", "b-0", "b-1"}
	if got := remaining(t, c); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// The sweep keeps to the operator's namespace: an old conversation of the
// same Guide name elsewhere is not its to delete, nor counted in its cap.
func TestSweepKeepsOtherNamespaces(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	month := DefaultConversationRetention
	mine := conversation("mine-old", guideName, v1alpha1.RunCompleted, now.Add(-2*month))
	theirs := conversation("theirs-old", guideName, v1alpha1.RunCompleted, now.Add(-2*month))
	theirs.Namespace = "team-shop"
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(mine, theirs).Build()
	s := &Sweeper{Client: c, Namespace: ns, MaxKept: 1, Clock: fixedClock{now}}
	n, err := s.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := remaining(t, c); n != 1 || !slices.Equal(got, []string{"theirs-old"}) {
		t.Errorf("deleted %d, left %v, want 1 and [theirs-old]", n, got)
	}
}
