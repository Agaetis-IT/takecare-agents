// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"errors"
	"slices"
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

// done is an answer, and anotherUID the UID of another record of a name.
const (
	done       = "Done."
	anotherUID = "uid-of-another"
)

// moveOn changes a conversation's status as another writer does.
func moveOn(ctx context.Context, c client.Client, key client.ObjectKey, change func(*v1alpha1.TakeCareConversationStatus)) error {
	var cur v1alpha1.TakeCareConversation
	if err := c.Get(ctx, key, &cur); err != nil {
		return err
	}
	change(&cur.Status)
	return c.Status().Update(ctx, &cur)
}

// nextTurn queues a conversation's next turn, as the endpoint does.
func nextTurn(st *v1alpha1.TakeCareConversationStatus) {
	st.Phase, st.StartedAt, st.Engine, st.Attempts = v1alpha1.RunQueued, nil, nil, 0
	st.Turns = append(st.Turns, v1alpha1.ConversationTurn{Time: metav1.NewTime(time.Unix(1796500000, 0)), Author: alice, Question: "and then?"})
}

// createAgain deletes a record and creates another of its name, with a
// question of its own.
func createAgain(ctx context.Context, c client.Client, name string) error {
	if err := c.Delete(ctx, &v1alpha1.TakeCareConversation{Name: name, Namespace: ns}); err != nil {
		return err
	}
	again := personTurn(name, 1)
	again.UID, again.Status.Turns[0].Question = anotherUID, "another question"
	return c.Create(ctx, again)
}

// hookedEngine calls start once its send is made and before its answer,
// and poll before the task's.
type hookedEngine struct {
	turnEngine
	start, poll func()
}

func (e *hookedEngine) Start(ctx context.Context, r engine.Run) (string, error) {
	if e.start != nil {
		e.start()
	}
	return e.turnEngine.Start(ctx, r)
}

func (e *hookedEngine) Poll(ctx context.Context, r engine.Run, taskID string) (engine.Result, bool, error) {
	if e.poll != nil {
		e.poll()
	}
	return e.turnEngine.Poll(ctx, r, taskID)
}

// atRead calls hook just before its read number n of the conversation.
type atRead struct {
	client.Reader
	n    int
	hook func()
}

func (r *atRead) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v1alpha1.TakeCareConversation); ok {
		if r.n--; r.n == 0 {
			r.hook()
		}
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// A run writes on the turn it was started for only: on another record of
// the name, or on the conversation's next turn, it writes neither that it
// is taken, nor its send, its task, its answer or its usage, and it sends
// nothing for them.
func TestARunWritesOnItsOwnTurnOnly(t *testing.T) {
	t.Parallel()
	const name = "guide-platform-moved"
	// The runner reads the record outside the cache to admit the turn (1),
	// to mark it Running (2), to run it (3), to record its send (4).
	for when, tc := range map[string]struct{ read, sends int }{
		"before it is marked Running":   {read: 2},
		"once it is marked Running":     {read: 3},
		"before its send is recorded":   {read: 4},
		"during the send":               {sends: 1},
		"while its task is followed":    {sends: 1},
		"between the task and its end ": {read: 6, sends: 1},
	} {
		for what, move := range map[string]func(context.Context, client.Client) error{
			"created again": func(ctx context.Context, c client.Client) error { return createAgain(ctx, c, name) },
			"the next turn": func(ctx context.Context, c client.Client) error {
				return moveOn(ctx, c, client.ObjectKey{Namespace: ns, Name: name}, nextTurn)
			},
		} {
			t.Run(when+", "+what, func(t *testing.T) {
				t.Parallel()
				f := newRunner(t, engine.Result{}, readyGuide(), personTurn(name, 1))
				var stored v1alpha1.TakeCareConversation
				hook := func() {
					if err := move(t.Context(), f.c); err != nil {
						t.Error(err)
					}
					if err := f.c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, &stored); err != nil {
						t.Error(err)
					}
				}
				e := &hookedEngine{result: engine.Result{Outcome: engine.OutcomeCompleted, Text: done}}
				f.runner.Runs = e
				switch {
				case tc.read > 0:
					f.runner.Reader = &atRead{Reader: f.c, n: tc.read, hook: hook}
				case when == "during the send":
					e.start = hook
				default:
					e.poll = hook
				}
				got := f.run(t, name)
				if stored.Name == "" {
					t.Fatal("the conversation never moved on")
				}
				if diff := cmp.Diff(stored, got); diff != "" {
					t.Errorf("the run wrote on what is not its turn (-stored +got):\n%s", diff)
				}
				if len(e.asked) != tc.sends {
					t.Errorf("%d sends, want %d", len(e.asked), tc.sends)
				}
				if n := testutil.CollectAndCount(f.metrics.Turns); n != 0 {
					t.Errorf("%d turns counted, want none", n)
				}
			})
		}
	}
}

// A task this run's send opened, but that it may not record, is canceled,
// unless the record already holds it: the next leader took the turn again,
// found that task and follows it. The run writes nothing either way.
func TestARefusedTaskIsCanceledUnlessFollowed(t *testing.T) {
	t.Parallel()
	const name = "guide-platform-leaders"
	holds := func(taskID string) *v1alpha1.EngineRun {
		return &v1alpha1.EngineRun{Kind: engineKagent, Agent: "another-rendering", TaskID: taskID}
	}
	for what, tc := range map[string]struct {
		again    bool // another record of the name
		change   func(*v1alpha1.TakeCareConversationStatus)
		canceled []string
	}{
		"taken again, its task recorded":      {change: func(st *v1alpha1.TakeCareConversationStatus) { st.Attempts++; st.Engine = holds(firstTask) }},
		"taken again, no task recorded yet":   {change: func(st *v1alpha1.TakeCareConversationStatus) { st.Attempts++ }, canceled: []string{firstTask}},
		"taken again, another task recorded":  {change: func(st *v1alpha1.TakeCareConversationStatus) { st.Attempts++; st.Engine = holds("task-other") }, canceled: []string{firstTask}},
		"another record that names its task":  {again: true, change: func(st *v1alpha1.TakeCareConversationStatus) { st.Engine = holds(firstTask) }, canceled: []string{firstTask}},
		"the same attempt, failed meanwhile":  {change: func(st *v1alpha1.TakeCareConversationStatus) { st.Phase = v1alpha1.RunFailed }, canceled: []string{firstTask}},
		"the same attempt, back in the queue": {change: func(st *v1alpha1.TakeCareConversationStatus) { st.Phase = v1alpha1.RunQueued }, canceled: []string{firstTask}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			f := newRunner(t, engine.Result{}, readyGuide(), personTurn(name, 1))
			key := client.ObjectKey{Namespace: ns, Name: name}
			var stored v1alpha1.TakeCareConversation
			e := &hookedEngine{result: engine.Result{Outcome: engine.OutcomeCompleted, Text: done}}
			e.start = func() {
				if tc.again {
					if err := createAgain(t.Context(), f.c, name); err != nil {
						t.Error(err)
					}
				}
				if err := errors.Join(moveOn(t.Context(), f.c, key, tc.change), f.c.Get(t.Context(), key, &stored)); err != nil {
					t.Error(err)
				}
			}
			f.runner.Runs = e
			got := f.run(t, name)
			if len(e.asked) != 1 || !slices.Equal(e.canceled, tc.canceled) {
				t.Errorf("%d sends, canceled %q, want 1 and %q", len(e.asked), e.canceled, tc.canceled)
			}
			if diff := cmp.Diff(stored, got); diff != "" {
				t.Errorf("the run wrote on what is not its turn (-stored +got):\n%s", diff)
			}
		})
	}
}

// A turn taken again before this run recorded its send is not sent, though
// the record already holds the next leader's own send, no task known yet.
func TestATurnTakenAgainIsNotSent(t *testing.T) {
	t.Parallel()
	const name = "guide-platform-taken"
	f := newRunner(t, engine.Result{}, readyGuide(), personTurn(name, 1))
	f.runner.Reader = &atRead{Reader: f.c, n: 4, hook: func() {
		if err := moveOn(t.Context(), f.c, client.ObjectKey{Namespace: ns, Name: name}, func(st *v1alpha1.TakeCareConversationStatus) {
			st.Attempts++
			st.Engine = &v1alpha1.EngineRun{Kind: engineKagent, Agent: "another-rendering"}
		}); err != nil {
			t.Error(err)
		}
	}}
	if got := f.run(t, name); got.Status.Attempts != 2 || len(f.engine.asked) != 0 {
		t.Errorf("attempt %d, %d sends, want the attempt 2 and none", got.Status.Attempts, len(f.engine.asked))
	}
}

// The queuer fails an abandoned turn only as it read it: the next turn,
// the same one taken again or another record, Running too, stand.
func TestTheBackstopFailsOnlyTheTurnItRead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for name, change := range map[string]func(*v1alpha1.TakeCareConversation){
		"the next turn":  func(c *v1alpha1.TakeCareConversation) { nextTurn(&c.Status); c.Status.Phase = v1alpha1.RunRunning },
		"taken again":    func(c *v1alpha1.TakeCareConversation) { c.Status.Attempts++ },
		"another record": func(c *v1alpha1.TakeCareConversation) { c.UID = anotherUID },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cached := personTurn("guide-platform-fresh", 1)
			cached.Status.Phase, cached.Status.StartedAt, cached.Status.Attempts = v1alpha1.RunRunning, &metav1.Time{Time: now.Add(-time.Hour)}, 1
			live := cached.DeepCopy()
			change(live)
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
			if got.Status.Phase != v1alpha1.RunRunning || got.Status.Reason != "" || got.Status.CompletedAt != nil {
				t.Errorf("status %+v, want it still Running", got.Status.RunStatus)
			}
			if n := testutil.CollectAndCount(f.metrics.Turns); n != 0 {
				t.Errorf("%d turns counted, want none", n)
			}
		})
	}
}

// listing is a client whose lists come from another one, or fail with err,
// and whose status writes of the conversation refused fail.
type listing struct {
	client.Client
	from    client.Reader
	err     error
	refused string
}

func (l listing) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if l.err != nil {
		return l.err
	}
	return l.from.List(ctx, list, opts...)
}

func (l listing) Status() client.SubResourceWriter {
	return refusing{SubResourceWriter: l.Client.Status(), name: l.refused}
}

type refusing struct {
	client.SubResourceWriter
	name string
}

func (r refusing) Patch(ctx context.Context, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
	if obj.GetName() == r.name {
		return errors.New("the write is refused")
	}
	return r.SubResourceWriter.Patch(ctx, obj, p, opts...)
}

// The turns to resume are the API server's, in the operator's namespace,
// and the cache's when its list fails; one that is gone, or cannot be
// written, does not hold the others back.
func TestResumeReadsTheTurnsAfresh(t *testing.T) {
	t.Parallel()
	turn := func(name, namespace string, phase v1alpha1.RunPhase) *v1alpha1.TakeCareConversation {
		c := queuedTurn(name, "q")
		c.Namespace, c.Status.Phase, c.Status.Attempts = namespace, phase, 1
		return c
	}
	running, stale := turn("guide-platform-b", ns, v1alpha1.RunRunning), turn("guide-platform-b", ns, v1alpha1.RunQueued)
	gone, refused := turn("guide-platform-a", ns, v1alpha1.RunRunning), turn("guide-platform-a", ns, v1alpha1.RunRunning)
	other := turn("guide-platform-c", "team-shop", v1alpha1.RunRunning)
	unanswered := errors.New("the API server does not answer")
	for name, tc := range map[string]struct {
		stored, listed, cached []client.Object
		listErr                error
		refused                string
		resumed                []string
	}{
		"the cache is late":        {stored: []client.Object{running}, cached: []client.Object{stale}, resumed: []string{running.Name}},
		"the list fails":           {stored: []client.Object{running}, cached: []client.Object{running}, listErr: unanswered, resumed: []string{running.Name}},
		"one is gone":              {stored: []client.Object{running}, listed: []client.Object{gone, running}, resumed: []string{running.Name}},
		"one cannot be written":    {stored: []client.Object{refused, running}, refused: refused.Name, resumed: []string{running.Name}},
		"one in another namespace": {stored: []client.Object{other, running}, cached: []client.Object{other, running}, resumed: []string{running.Name}},
		"the cache's in another":   {stored: []client.Object{other, running}, cached: []client.Object{other, running}, listErr: unanswered, resumed: []string{running.Name}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			of := func(objs []client.Object) client.Client {
				return fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(objs...).Build()
			}
			f := newRunner(t, engine.Result{}, tc.stored...)
			reads := listing{Client: f.c, from: f.c, err: tc.listErr}
			if tc.listed != nil {
				reads.from = of(tc.listed)
			}
			f.runner.Reader, f.runner.Namespace = reads, ns
			f.runner.Client = listing{Client: f.c, from: of(tc.cached), refused: tc.refused}
			if err := f.runner.resume(t.Context()); err != nil {
				t.Fatal(err)
			}
			var all v1alpha1.TakeCareConversationList
			if err := f.c.List(t.Context(), &all); err != nil {
				t.Fatal(err)
			}
			for _, c := range all.Items {
				want := slices.Contains(tc.resumed, c.Name)
				if queued := f.runner.Turns.Queue.Contains(client.ObjectKeyFromObject(&c)); queued != want || (c.Status.Phase == v1alpha1.RunQueued) != want {
					t.Errorf("%s/%s: %s, in the queue %t, want resumed %t", c.Namespace, c.Name, c.Status.Phase, queued, want)
				}
			}
		})
	}
}

// A turn added since the sweep listed the conversation keeps its record.
func TestSweepKeepsATurnJustAdded(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	old := personTurn("guide-platform-old", 1)
	old.Status.Phase, old.Status.LastTurnTime = v1alpha1.RunCompleted, at(now.Add(-2*DefaultConversationRetention))
	f := newRunner(t, engine.Result{}, old)
	var listed v1alpha1.TakeCareConversation
	key := client.ObjectKeyFromObject(old)
	if err := f.c.Get(t.Context(), key, &listed); err != nil {
		t.Fatal(err)
	}
	if err := moveOn(t.Context(), f.c, key, nextTurn); err != nil {
		t.Fatal(err)
	}
	cache := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(&listed).Build()
	s := &Sweeper{Client: listing{Client: f.c, from: cache}, Namespace: ns, Clock: fixedClock{now}}
	if n, err := s.Sweep(t.Context()); n != 0 || err != nil {
		t.Errorf("%d deleted, %v; want none", n, err)
	}
	if got := remaining(t, f.c); !slices.Equal(got, []string{old.Name}) {
		t.Errorf("left %v, want the conversation and its new turn", got)
	}
	s.Client = f.c
	if err := moveOn(t.Context(), f.c, key, func(st *v1alpha1.TakeCareConversationStatus) { st.Phase = v1alpha1.RunCompleted }); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Sweep(t.Context()); n != 1 || err != nil {
		t.Errorf("%d deleted, %v; want it once listed as it is", n, err)
	}
}
