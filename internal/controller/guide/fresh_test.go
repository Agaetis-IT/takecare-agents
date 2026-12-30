// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// behind is a client whose cache may be behind the API server: it gets
// objects from the cache, and writes to the API server.
type behind struct {
	client.Client
	cache client.Reader
}

func (b behind) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return b.cache.Get(ctx, key, obj, opts...)
}

// guideReads counts the reads of a Guide made outside the cache, and fails
// them with err when it is set.
type guideReads struct {
	client.Reader
	n   int
	err error
}

func (r *guideReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v1alpha1.TakeCareGuide); ok {
		r.n++
		if r.err != nil {
			return r.err
		}
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// decoded reads as a real client does: the answer is decoded over the
// object given, and a field it leaves out keeps what the object held.
type decoded struct{ client.Reader }

func (r decoded) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	answer := obj.DeepCopyObject().(client.Object)
	if err := r.Reader.Get(ctx, key, answer, opts...); err != nil {
		return err
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, obj)
}

// A bound the cached Guide sets and the API server's does not is not kept
// from one read to the other: the conversation stays open on the defaults.
func TestTheSecondReadStartsFromAnEmptyGuide(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for name, bounds := range map[string]v1alpha1.GuideConversation{"maxTurns": {MaxTurns: 3}, "idleHours": {IdleHours: 1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := personTurn("guide-platform-fresh", 3)
			c.Status.Phase, c.Status.LastTurnTime = v1alpha1.RunCompleted, &metav1.Time{Time: now.Add(-2 * time.Hour)}
			cached := readyGuide()
			cached.Spec.Rope.Conversation = bounds
			live := readyGuide()
			live.Spec.Rope.Conversation = v1alpha1.GuideConversation{}
			f := newRunner(t, engine.Result{}, live, c)
			cache := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(cached, c).Build()
			q := &Queuer{Client: behind{Client: f.c, cache: cache}, Reader: decoded{f.c}, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
			res, err := q.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(c)})
			if err != nil || res.RequeueAfter != 22*time.Hour {
				t.Errorf("read again in %s, error %v; want the default idle end, 22h", res.RequeueAfter, err)
			}
		})
	}
}

// A turn is ended by the queuer only in the phase it decided on: what the
// endpoint or a runner wrote since the cache's copy stands.
func TestATurnThatMovedOnIsNotFailed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ cached, live v1alpha1.RunPhase }{
		"written since":                 {"", v1alpha1.RunQueued},
		"taken since":                   {"", v1alpha1.RunRunning},
		"the next turn queued since":    {v1alpha1.RunRunning, v1alpha1.RunQueued},
		"ended, and its conversation":   {v1alpha1.RunRunning, v1alpha1.ConversationEnded},
		"ended, answered by its runner": {v1alpha1.RunRunning, v1alpha1.RunCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cached, live := queuedTurn("guide-platform-fresh", "q"), queuedTurn("guide-platform-fresh", "q")
			for c, phase := range map[*v1alpha1.TakeCareConversation]v1alpha1.RunPhase{cached: tc.cached, live: tc.live} {
				c.CreationTimestamp, c.Status.Phase = metav1.NewTime(now.Add(-time.Hour)), phase
			}
			f := newRunner(t, engine.Result{}, readyGuide(), live)
			f.runner.Turns.resumed = true
			cache := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(readyGuide(), cached).Build()
			q := &Queuer{Client: behind{Client: f.c, cache: cache}, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
			key := client.ObjectKeyFromObject(live)
			if _, err := q.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			var got v1alpha1.TakeCareConversation
			if err := f.c.Get(t.Context(), key, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != tc.live || got.Status.Reason != "" || got.Status.CompletedAt != nil {
				t.Errorf("status %+v, want it still %s", got.Status.RunStatus, tc.live)
			}
		})
	}
}

// A conversation a runner holds is not admitted again, whatever its Guide's
// concurrency: its next turn waits, alone, and stays held by the first.
func TestAHeldConversationIsNotAdmittedAgain(t *testing.T) {
	t.Parallel()
	g := readyGuide()
	g.Spec.Rope.Concurrency = 3
	conv := queuedTurn("guide-platform-fresh", "q")
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: "Done."}, g, conv)
	key := client.ObjectKeyFromObject(conv)
	f.runner.Turns.held[key] = guideName
	on, _, wait := f.runner.admit(t.Context(), key)
	f.runner.wg.Wait()
	if !wait || on == guideName || len(f.engine.asked) != 0 || f.runner.Turns.held[key] != guideName {
		t.Errorf("waits %t on %q, %d sends, held %v; want it to wait on itself, not sent and still held", wait, on, len(f.engine.asked), f.runner.Turns.held)
	}
	f.runner.release(key)
	if c := f.run(t, conv.Name); c.Status.Phase != v1alpha1.RunCompleted || len(f.engine.asked) != 1 {
		t.Errorf("once released: phase %s after %d sends", c.Status.Phase, len(f.engine.asked))
	}
}

// movingEngine moves the conversation on just before its turn's answer.
type movingEngine struct {
	turnEngine
	move func()
}

func (e *movingEngine) Poll(ctx context.Context, r engine.Run, taskID string) (engine.Result, bool, error) {
	e.move()
	return e.turnEngine.Poll(ctx, r, taskID)
}

// A turn's end is written only while the conversation is still Running at
// that turn: the next turn, or the same one taken again, is not ended by it.
func TestATurnEndsOnlyItself(t *testing.T) {
	t.Parallel()
	next := func(phase v1alpha1.RunPhase) func(*v1alpha1.TakeCareConversationStatus) {
		return func(st *v1alpha1.TakeCareConversationStatus) {
			st.Phase, st.Turns = phase, append(st.Turns, v1alpha1.ConversationTurn{Time: metav1.NewTime(time.Unix(1796500000, 0)), Author: alice, Question: "and then?"})
		}
	}
	for name, moved := range map[string]func(*v1alpha1.TakeCareConversationStatus){
		"the next turn queued":  next(v1alpha1.RunQueued),
		"the next turn running": next(v1alpha1.RunRunning),
		"put back in the queue": func(st *v1alpha1.TakeCareConversationStatus) { st.Phase = v1alpha1.RunQueued },
		"taken again":           func(st *v1alpha1.TakeCareConversationStatus) { st.Attempts++ },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conv := personTurn("guide-platform-fresh", 1)
			f := newRunner(t, engine.Result{}, readyGuide(), conv)
			var stored v1alpha1.TakeCareConversation
			f.runner.Runs = &movingEngine{turnEngine: turnEngine{result: engine.Result{Outcome: engine.OutcomeCompleted, Text: "Done."}}, move: func() {
				key := client.ObjectKeyFromObject(conv)
				if _, err := patchConversation(t.Context(), f.c, f.c, key, func(st *v1alpha1.TakeCareConversationStatus) bool { moved(st); return true }); err != nil {
					t.Error(err)
				}
				if err := f.c.Get(t.Context(), key, &stored); err != nil {
					t.Error(err)
				}
			}}
			got := f.run(t, conv.Name)
			if stored.Name == "" {
				t.Fatal("the conversation never moved: its task was not read")
			}
			if diff := cmp.Diff(stored.Status, got.Status); diff != "" {
				t.Errorf("the conversation changed (-stored +got):\n%s", diff)
			}
			if n := testutil.CollectAndCount(f.metrics.Turns); n != 0 {
				t.Errorf("%d turns counted, want none", n)
			}
		})
	}
}

// A conversation's end is final: it is decided on the API server's copy of
// the Guide, its bounds and its absence, never on a cached one that may be
// behind. A read that fails ends nothing, and is retried.
func TestAConversationEndsOnTheGuideAsItIs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	guide := func(maxTurns, idleHours int32) []client.Object {
		g := readyGuide()
		g.Spec.Rope.Conversation = v1alpha1.GuideConversation{MaxTurns: maxTurns, IdleHours: idleHours}
		return []client.Object{g}
	}
	unanswered := errors.New("the API server does not answer")
	// The conversation has 3 turns, the last one 2 h ago.
	for name, tc := range map[string]struct {
		cached, live []client.Object
		err          error
		cause        string // empty: it stays open
		again        time.Duration
		reads        int
	}{
		"maxTurns raised":          {cached: guide(3, 24), live: guide(5, 24), again: 22 * time.Hour, reads: 1},
		"idleHours raised":         {cached: guide(5, 1), live: guide(5, 24), again: 22 * time.Hour, reads: 1},
		"the cache without it":     {live: guide(5, 24), again: 22 * time.Hour, reads: 1},
		"maxTurns reached":         {cached: guide(3, 24), live: guide(3, 24), cause: v1alpha1.ReasonEndMaxTurns, reads: 1},
		"idle":                     {cached: guide(5, 1), live: guide(5, 1), cause: v1alpha1.ReasonEndIdle, reads: 1},
		"not in the cache, at max": {live: guide(3, 24), cause: v1alpha1.ReasonEndMaxTurns, reads: 1},
		"deleted":                  {cause: v1alpha1.ReasonEndGuideGone, reads: 1},
		"deleted, still cached":    {cached: guide(3, 24), cause: v1alpha1.ReasonEndGuideGone, reads: 1},
		"the read fails":           {cached: guide(3, 24), live: guide(3, 24), err: unanswered, reads: 1},
		"open, no reread":          {cached: guide(5, 24), live: guide(5, 24), again: 22 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c := personTurn("guide-platform-fresh", 3)
			c.Status.Phase, c.Status.Reason, c.Status.LastTurnTime = v1alpha1.RunCompleted, lastTurnReason, &metav1.Time{Time: now.Add(-2 * time.Hour)}
			f := newRunner(t, engine.Result{}, append(tc.live, c)...)
			reader := &guideReads{Reader: f.c, err: tc.err}
			cache := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(append(tc.cached, c)...).Build()
			q := &Queuer{Client: behind{Client: f.c, cache: cache}, Reader: reader, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
			key := client.ObjectKeyFromObject(c)
			res, err := q.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if !errors.Is(err, tc.err) || res.RequeueAfter != tc.again {
				t.Errorf("read again in %s, error %v; want %s, %v", res.RequeueAfter, err, tc.again, tc.err)
			}
			var got v1alpha1.TakeCareConversation
			if err := f.c.Get(ctx, key, &got); err != nil {
				t.Fatal(err)
			}
			if ended := got.Status.Phase == v1alpha1.ConversationEnded; ended != (tc.cause != "") {
				t.Errorf("phase %s, want it ended: %t", got.Status.Phase, tc.cause != "")
			}
			checkEndCause(t, &got, tc.cause)
			if reader.n != tc.reads {
				t.Errorf("%d reads of the Guide outside the cache, want %d", reader.n, tc.reads)
			}
		})
	}
}
