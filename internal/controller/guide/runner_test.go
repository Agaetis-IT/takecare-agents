// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/rope"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// engineKagent is the engine kind and its namespace.
const engineKagent = "kagent"

// turnEngine answers every run with one result, and keeps the runs it
// was asked.
type turnEngine struct {
	mu     sync.Mutex
	result engine.Result
	asked  []engine.Run
}

func (e *turnEngine) Start(_ context.Context, r engine.Run) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.asked = append(e.asked, r)
	return "task-1", nil
}

func (e *turnEngine) Poll(context.Context, engine.Run, string) (engine.Result, bool, error) {
	return e.result, true, nil
}

func (e *turnEngine) Cancel(context.Context, engine.Run, string) (engine.CancelResult, error) {
	return engine.CancelUnsupported, nil
}

func readyGuide() *v1alpha1.TakeCareGuide {
	g := guideFixture()
	g.Spec.Rope.Concurrency, g.Spec.Rope.TimeoutSeconds = 1, 120
	g.Status.Level = v1alpha1.LevelPractitioner
	g.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionEngineReady, Status: metav1.ConditionTrue, Reason: ReasonReady, LastTransitionTime: metav1.Now()}}
	return g
}

func queuedTurn(name, question string) *v1alpha1.TakeCareConversation {
	c := &v1alpha1.TakeCareConversation{Name: name, Namespace: ns, Labels: map[string]string{rope.GuideLabel: guideName},
		Spec: v1alpha1.TakeCareConversationSpec{Guide: guideName, Mode: v1alpha1.ModeLeadClimber, Channel: v1alpha1.ChannelRope, Caller: shopBot, Level: v1alpha1.LevelPractitioner}}
	c.Status.Phase = v1alpha1.RunQueued
	c.Status.Turns = []v1alpha1.ConversationTurn{{Time: metav1.Now(), Author: shopBot, Question: question}}
	return c
}

type runnerFixture struct {
	c       client.Client
	engine  *turnEngine
	runner  *Runner
	metrics *rope.Metrics
}

func newRunner(t *testing.T, result engine.Result, objs ...client.Object) *runnerFixture {
	t.Helper()
	runbooks := readConnector(connRunbook, []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge}, tool("runbooks_get", v1alpha1.ToolRead))
	objs = append(objs, platformFixture(), runbooks, kube())
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(objs...).WithStatusSubresource(&v1alpha1.TakeCareConversation{}).Build()
	m, err := rope.NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	e := &turnEngine{result: result}
	r := &Runner{Client: c, Reader: c, Turns: &Turns{Queue: runs.NewQueue(8)}, Runs: e, EngineKind: engineKagent, EngineNamespace: engineKagent,
		Interval: time.Millisecond, Metrics: m}
	r.Turns.held = map[types.NamespacedName]string{}
	r.freed = make(chan struct{}, 1)
	return &runnerFixture{c: c, engine: e, runner: r, metrics: m}
}

func (f *runnerFixture) run(t *testing.T, name string) v1alpha1.TakeCareConversation {
	t.Helper()
	key := types.NamespacedName{Namespace: ns, Name: name}
	if _, wait := f.runner.admit(context.Background(), key); wait {
		t.Fatal("the turn was held back")
	}
	f.runner.wg.Wait()
	var c v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), key, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// One turn is one run: the masked question only, the Guide's read tools
// for the source check; the answer masked, its sources checked, the
// record's turn ended (spec 16 §5.4, §9).
func TestRunnerAnswers(t *testing.T) {
	answer := "Restart it, then tell oncall.corpus@example.com.\n\n```json\n" +
		`{"sources":[{"kind":"Runbook","ref":"rb-restart"},{"kind":"Runbook","ref":"rb-made-up"}],"edge":true}` + "\n```"
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answer, Calls: []engine.ToolCall{
		{Name: "runbooks_get", Arguments: map[string]string{"id": "rb-restart"}, Text: "secret tool result"},
	}}, readyGuide(), queuedTurn("guide-platform-00000001", "how do I restart cart?"))
	c := f.run(t, "guide-platform-00000001")
	if len(f.engine.asked) != 1 {
		t.Fatalf("%d runs", len(f.engine.asked))
	}
	run := f.engine.asked[0]
	if !strings.Contains(run.Message, "how do I restart cart?") || run.ConversationID != c.Name || run.Agent != "takecare-guide-"+guideName {
		t.Errorf("run = %+v", run)
	}
	if !slices.Contains(run.ToolResults, "runbooks_get") || !slices.Contains(run.ToolResults, "get_resource") || slices.Contains(run.ToolResults, "delete_resource") {
		t.Errorf("ToolResults = %v, want the Guide's read tools", run.ToolResults)
	}
	turn := c.Status.Turns[0]
	if c.Status.Phase != v1alpha1.RunCompleted || turn.Outcome != v1alpha1.TurnAnswered || c.Status.LastTurnTime == nil {
		t.Fatalf("status = %+v", c.Status)
	}
	if strings.Contains(turn.Answer, "oncall.corpus") || !strings.Contains(turn.Answer, "<EMAIL_ADDRESS>") || strings.Contains(turn.Answer, "```") {
		t.Errorf("answer = %q: want masked, without its block", turn.Answer)
	}
	if strings.Contains(turn.Answer+c.Status.Reason, "secret tool result") {
		t.Error("a tool's result reached the record")
	}
	if len(turn.Sources) != 1 || turn.Sources[0].Ref != "rb-restart" {
		t.Errorf("sources = %v", turn.Sources)
	}
	if turn.TraceID == "" && c.Status.TraceID == "" {
		t.Log("no tracer: no trace id (noop)")
	}
	if c.Status.Degraded == nil || c.Status.Degraded.Reason != rope.EdgeReason {
		t.Errorf("degraded = %+v, want the edge", c.Status.Degraded)
	}
	if got := testutil.ToFloat64(f.metrics.Dropped.WithLabelValues(guideName)); got != 1 {
		t.Errorf("dropped %v, want 1", got)
	}
	if got := testutil.ToFloat64(f.metrics.Turns.WithLabelValues(guideName, "lead-climber", "rope", "Answered")); got != 1 {
		t.Errorf("turns %v", got)
	}
}

func TestRunnerFailures(t *testing.T) {
	notReady := readyGuide()
	notReady.Status.Conditions = nil
	cases := []struct {
		name   string
		guide  *v1alpha1.TakeCareGuide
		result engine.Result
		phrase string
		runs   int
	}{
		{"engine not ready", notReady, engine.Result{}, rope.PhraseNotReady, 0},
		{"a question back", readyGuide(), engine.Result{Outcome: engine.OutcomeFailed, Reason: engine.ReasonQuestionAsked}, rope.PhraseAsked, 1},
		{"the engine's failure", readyGuide(), engine.Result{Outcome: engine.OutcomeFailed, Reason: "Traceback: engine internals"}, rope.PhraseFailed, 1},
		{"an answer after a failure", readyGuide(), engine.Result{Outcome: engine.OutcomeFailedAfterAnswer, Text: "half an answer"}, rope.PhraseFailed, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunner(t, tc.result, tc.guide, queuedTurn("guide-platform-00000002", "q"))
			c := f.run(t, "guide-platform-00000002")
			if c.Status.Phase != v1alpha1.RunFailed || c.Status.Reason != tc.phrase || c.Status.Turns[0].Outcome != v1alpha1.TurnFailed || c.Status.Turns[0].Answer != "" {
				t.Errorf("status = %+v", c.Status)
			}
			if len(f.engine.asked) != tc.runs {
				t.Errorf("%d runs, want %d", len(f.engine.asked), tc.runs)
			}
		})
	}
}

// A Guide runs at most its concurrency at a time; another Guide's turn
// is not held back by it.
func TestRunnerConcurrency(t *testing.T) {
	f := newRunner(t, engine.Result{}, readyGuide(), queuedTurn("guide-platform-00000003", "q"))
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: "guide-platform-running"}] = guideName
	guide, wait := f.runner.admit(context.Background(), types.NamespacedName{Namespace: ns, Name: "guide-platform-00000003"})
	if !wait || guide != guideName {
		t.Errorf("admit = %s, %v: want held back by %s's concurrency", guide, wait, guideName)
	}
	delete(f.runner.Turns.held, types.NamespacedName{Namespace: ns, Name: "guide-platform-running"})
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: "guide-other-running"}] = "other"
	if _, wait := f.runner.admit(context.Background(), types.NamespacedName{Namespace: ns, Name: "guide-platform-00000003"}); wait {
		t.Error("held back by another Guide's turn")
	}
	f.runner.wg.Wait()
}

// The queuer queues what the endpoint recorded, ends a record left
// without its question, and a Running turn past its bound that no runner
// holds.
func TestQueuer(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	queued := queuedTurn("guide-platform-q", "q")
	unwritten := queuedTurn("guide-platform-u", "")
	unwritten.Status = v1alpha1.TakeCareConversationStatus{}
	unwritten.CreationTimestamp = metav1.NewTime(now.Add(-time.Minute))
	stuck := queuedTurn("guide-platform-s", "q")
	stuck.Status.Phase = v1alpha1.RunRunning
	stuck.Status.StartedAt = &metav1.Time{Time: now.Add(-time.Hour)}
	f := newRunner(t, engine.Result{}, readyGuide(), queued, unwritten, stuck)
	f.runner.Turns.resumed = true
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
	for _, n := range []string{"guide-platform-q", "guide-platform-u", "guide-platform-s"} {
		if _, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	if !f.runner.Turns.Queue.Contains(types.NamespacedName{Namespace: ns, Name: "guide-platform-q"}) {
		t.Error("the queued turn is not in the run queue")
	}
	for _, n := range []string{"guide-platform-u", "guide-platform-s"} {
		var c v1alpha1.TakeCareConversation
		if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: n}, &c); err != nil {
			t.Fatal(err)
		}
		if c.Status.Phase != v1alpha1.RunFailed {
			t.Errorf("%s: phase %s, want Failed", n, c.Status.Phase)
		}
	}
	if got := testutil.ToFloat64(f.metrics.Queue.WithLabelValues(guideName)); got != 1 {
		t.Errorf("queue depth %v, want 1", got)
	}
}
