// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/go-logr/logr/funcr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	rangerctl "github.com/agaetis-it/takecare-agents/internal/controller/ranger"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/rope"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// engineKagent is the engine kind and its namespace.
const engineKagent = "kagent"

// turnEngine answers every run with one result, and keeps the runs it
// was asked and the tasks it was told to cancel.
type turnEngine struct {
	mu       sync.Mutex
	result   engine.Result
	asked    []engine.Run
	canceled []string
}

func (e *turnEngine) Start(_ context.Context, r engine.Run) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.asked = append(e.asked, r)
	return firstTask, nil
}

func (e *turnEngine) Poll(context.Context, engine.Run, string) (engine.Result, bool, error) {
	return e.result, true, nil
}

func (e *turnEngine) Cancel(_ context.Context, _ engine.Run, taskID string) (engine.CancelResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.canceled = append(e.canceled, taskID)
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
	c := &v1alpha1.TakeCareConversation{Name: name, Namespace: ns, UID: types.UID("uid-of-" + name), Labels: map[string]string{rope.GuideLabel: guideName},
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
	logs    *strings.Builder
	mu      sync.Mutex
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
		Interval: time.Millisecond, Metrics: m, SendRetryWait: time.Millisecond}
	r.Turns.held = map[types.NamespacedName]string{}
	r.freed = make(chan struct{}, 1)
	return &runnerFixture{c: c, engine: e, runner: r, metrics: m, logs: &strings.Builder{}}
}

// logged is every line the runner logged, through the logger run puts in
// its context.
func (f *runnerFixture) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logs.String()
}

func (f *runnerFixture) run(t *testing.T, name string) v1alpha1.TakeCareConversation {
	t.Helper()
	key := types.NamespacedName{Namespace: ns, Name: name}
	logger := funcr.New(func(prefix, args string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprintln(f.logs, prefix, args)
	}, funcr.Options{Verbosity: 10})
	if _, _, wait := f.runner.admit(log.IntoContext(context.Background(), logger), key); wait {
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
		{Name: "runbooks_get", Arguments: map[string]string{"id": rbRestart}, Text: "secret tool result"},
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
	whole, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(whole), "secret tool result") {
		t.Error("a tool's result reached the record")
	}
	logged := f.logged()
	if !strings.Contains(logged, "the turn ended") {
		t.Fatalf("the capture does not see the runner's logs: %q", logged)
	}
	for _, v := range []string{"how do I restart cart", "Restart it", "oncall.corpus", "secret tool result", "rb-made-up"} {
		if strings.Contains(logged, v) {
			t.Errorf("a log line carries %q", v)
		}
	}
	if len(turn.Sources) != 1 || turn.Sources[0].Ref != rbRestart {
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

// The Guide's own refusal, said in its block, ends the turn completed
// with the outcome Refused: its text is the answer, masked as any
// (spec 16 §5.4).
func TestRunnerGuideRefusal(t *testing.T) {
	answer := "I cannot see the ledger's database: ask the ledger team.\n\n```json\n" + `{"sources":[],"refused":true}` + "\n```"
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answer}, readyGuide(), queuedTurn("guide-platform-00000004", "drop the ledger table"))
	c := f.run(t, "guide-platform-00000004")
	turn := c.Status.Turns[0]
	if c.Status.Phase != v1alpha1.RunCompleted || c.Status.Outcome != v1alpha1.TurnRefused || turn.Outcome != v1alpha1.TurnRefused || c.Status.Reason != "" {
		t.Fatalf("status = %+v", c.Status)
	}
	if !strings.HasPrefix(turn.Answer, "I cannot see the ledger's database") || strings.Contains(turn.Answer, "```") {
		t.Errorf("answer = %q", turn.Answer)
	}
	if got := testutil.ToFloat64(f.metrics.Turns.WithLabelValues(guideName, "lead-climber", "rope", "Refused")); got != 1 {
		t.Errorf("refused turns %v, want 1", got)
	}
	if task := rope.Task(&c, readyGuide()); task.Status.State != a2a.TaskStateCompleted || len(task.Artifacts) != 1 {
		t.Errorf("task = %+v, want completed with its artifact", task.Status)
	}
}

// The customer's Ranger masks the stored answer too (spec 16 §9): its
// masking pattern, and a shipped shape even with the shipped shapes'
// refusal turned off.
func TestRunnerRangerMasking(t *testing.T) {
	ticket, secret := "TCK-"+strings.Repeat("7", 6), "AKIA"+strings.Repeat("Q", 16)
	r := &v1alpha1.TakeCareRanger{}
	r.Name = rangerctl.Name
	r.Spec.Masking.Patterns = []v1alpha1.NamedPattern{{Name: "ticket", Regex: `TCK-[0-9]{6}`}}
	r.Spec.Filtering.Patterns = []v1alpha1.NamedPattern{{Name: "customer-id", Regex: `CUST-[0-9]{8}`}}
	r.Spec.Filtering.Shipped = new(false)
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: "See " + ticket + ", key " + secret + "."}, readyGuide(), r, queuedTurn("guide-platform-00000005", "q"))
	c := f.run(t, "guide-platform-00000005")
	a := c.Status.Turns[0].Answer
	if c.Status.Turns[0].Outcome != v1alpha1.TurnAnswered || strings.Contains(a, ticket) || strings.Contains(a, secret) || strings.Count(a, "<masked>") != 2 {
		t.Errorf("answer = %q, want the ticket and the key masked", a)
	}
}

// What the answer cites is masked like its text (spec 16 §9): a source a
// tool result holds, but whose ref the masking changes, is dropped and
// counted, and so is a runbook step whose name it changes; neither reaches
// the record nor the artifact.
func TestRunnerMasksCitedSources(t *testing.T) {
	email, phone := "alice.martin@example.com", "+33 6 12 34 56 78"
	block, err := json.Marshal(map[string]any{
		"sources": []v1alpha1.ConversationSource{{Kind: "MapEntity", Ref: "oncall " + email}, {Kind: "MapEntity", Ref: "desk " + phone}, {Kind: "Runbook", Ref: rbRestart}},
		"runbook": v1alpha1.RunbookStep{Name: "call " + email, Step: 1, Of: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := "map entries: oncall " + email + ", desk " + phone + ", runbook rb-restart"
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: "Ask the on-call.\n\n```json\n" + string(block) + "\n```", Calls: []engine.ToolCall{
		{Name: "runbooks_get", Arguments: map[string]string{"id": rbRestart}, Text: result},
	}}, readyGuide(), queuedTurn("guide-platform-00000006", "who is on call?"))
	c := f.run(t, "guide-platform-00000006")
	turn := c.Status.Turns[0]
	if turn.Outcome != v1alpha1.TurnAnswered || len(turn.Sources) != 1 || turn.Sources[0].Ref != rbRestart || turn.Runbook != nil {
		t.Fatalf("turn = %+v, want only rb-restart cited and no runbook step", turn)
	}
	whole, err := json.Marshal(rope.Task(&c, readyGuide()))
	if err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"alice.martin", "12 34 56"} {
		if strings.Contains(string(record), v) || strings.Contains(string(whole), v) {
			t.Errorf("%q reached the record or the artifact", v)
		}
	}
	if got := testutil.ToFloat64(f.metrics.Dropped.WithLabelValues(guideName)); got != 2 {
		t.Errorf("dropped %v, want 2", got)
	}
}

// A turn a stopped leader left Running is followed again in the trace it
// recorded: one trace per turn, never a second root (spec 16 §12).
func TestRunnerResumedTurnKeepsItsTrace(t *testing.T) {
	const recorded = "0af7651916cd43dd8448eb211c80319c"
	resumed := queuedTurn("guide-platform-00000007", "q")
	resumed.Status.TraceID, resumed.Status.Attempts = recorded, 1
	resumed.Status.Turns[0].TraceID = recorded
	fresh := queuedTurn("guide-platform-00000008", "q")
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: restartIt}, readyGuide(), resumed, fresh)
	spans := tracetest.NewSpanRecorder()
	f.runner.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
	c := f.run(t, resumed.Name)
	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("%d spans ended, want one", len(ended))
	}
	if got := ended[0].SpanContext().TraceID().String(); got != recorded || !ended[0].Parent().IsRemote() {
		t.Errorf("the resumed turn's span is in trace %s (remote parent %v), want %s", got, ended[0].Parent().IsRemote(), recorded)
	}
	if c.Status.TraceID != recorded || c.Status.Turns[0].TraceID != recorded {
		t.Errorf("the record's trace became %s, %s", c.Status.TraceID, c.Status.Turns[0].TraceID)
	}
	f.run(t, fresh.Name)
	if ended := spans.Ended(); len(ended) != 2 || ended[1].Parent().IsValid() {
		t.Errorf("a first attempt opens no root of its own: %d spans", len(ended))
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
	turn := queuedTurn("guide-platform-00000003", "q")
	turn.CreationTimestamp = metav1.NewTime(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC))
	f := newRunner(t, engine.Result{}, readyGuide(), turn)
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: runningTurn}] = guideName
	var stored v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(turn), &stored); err != nil {
		t.Fatal(err)
	}
	guide, created, wait := f.runner.admit(context.Background(), types.NamespacedName{Namespace: ns, Name: "guide-platform-00000003"})
	if !wait || guide != guideName {
		t.Errorf("admit = %s, %v: want held back by %s's concurrency", guide, wait, guideName)
	}
	// A turn held back keeps its place: it goes back with its creation,
	// oldest first, never with a zero time.
	if created.IsZero() || !created.Equal(stored.CreationTimestamp.Time) {
		t.Errorf("held back with %v, want its creation %v", created, stored.CreationTimestamp.Time)
	}
	delete(f.runner.Turns.held, types.NamespacedName{Namespace: ns, Name: runningTurn})
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: "guide-other-running"}] = otherGuide
	if _, _, wait := f.runner.admit(context.Background(), types.NamespacedName{Namespace: ns, Name: "guide-platform-00000003"}); wait {
		t.Error("held back by another Guide's turn")
	}
	f.runner.wg.Wait()
}

// countingReader counts the runner's reads, which go to the API server.
type countingReader struct {
	client.Reader
	n atomic.Int64
}

func (c *countingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.n.Add(1)
	return c.Reader.Get(ctx, key, obj, opts...)
}

// A turn held back by its Guide's concurrency waits for a turn's end, a
// new turn or the gate's retry: the runner does not admit it again in a
// loop, reading the API server each time, while the Guide is saturated.
func TestRunnerWaitsQuietlyWhileAGuideIsSaturated(t *testing.T) {
	turn := queuedTurn("guide-platform-00000009", "q")
	f := newRunner(t, engine.Result{}, readyGuide(), turn)
	reads := &countingReader{Reader: f.c}
	f.runner.Reader, f.runner.GateRetry = reads, time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.runner.Start(ctx)
	}()
	// Wait for Start to have reset its holds, then saturate the Guide.
	for !func() bool { f.runner.Turns.mu.Lock(); defer f.runner.Turns.mu.Unlock(); return f.runner.Turns.resumed }() {
		time.Sleep(time.Millisecond)
	}
	f.runner.Turns.mu.Lock()
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: runningTurn}] = guideName
	f.runner.Turns.mu.Unlock()
	f.runner.Turns.Queue.Add(client.ObjectKeyFromObject(turn), time.Now())
	time.Sleep(200 * time.Millisecond)
	cancel()
	<-done
	// One admission: the turn and its Guide read once.
	if n := reads.n.Load(); n > 4 {
		t.Errorf("%d reads while the Guide is saturated, want the one admission's", n)
	}
	if !f.runner.Turns.Queue.Contains(client.ObjectKeyFromObject(turn)) {
		t.Error("the held-back turn left the queue")
	}
}

// A turn held back by its Guide's concurrency goes back in the queue with
// its creation, so that it keeps its place behind an older turn: a zero
// time would put it ahead of every turn queued before it (spec 16 §10).
func TestRunnerHeldBackTurnKeepsItsPlace(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	// The newer turn sorts first by name: only its creation keeps it
	// behind the older one.
	newer := queuedTurn("guide-platform-0000000a", "q")
	newer.CreationTimestamp = metav1.NewTime(t0.Add(time.Minute))
	older := queuedTurn("guide-platform-0000000b", "q")
	older.CreationTimestamp = metav1.NewTime(t0)
	f := newRunner(t, engine.Result{}, readyGuide(), newer, older)
	reads := &countingReader{Reader: f.c}
	f.runner.Reader, f.runner.GateRetry = reads, time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.runner.Start(ctx)
	}()
	for !func() bool { f.runner.Turns.mu.Lock(); defer f.runner.Turns.mu.Unlock(); return f.runner.Turns.resumed }() {
		time.Sleep(time.Millisecond)
	}
	f.runner.Turns.mu.Lock()
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: runningTurn}] = guideName
	f.runner.Turns.mu.Unlock()
	// The newer turn is the one the runner takes and holds back.
	f.runner.Turns.Queue.Add(client.ObjectKeyFromObject(newer), newer.CreationTimestamp.Time)
	deadline := time.Now().Add(10 * time.Second)
	for reads.n.Load() < 2 || !f.runner.Turns.Queue.Contains(client.ObjectKeyFromObject(newer)) {
		if time.Now().After(deadline) {
			t.Fatal("the newer turn was not held back and put back")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	// The older turn arrives once the newer one is back in the queue: it
	// is still served first.
	f.runner.Turns.Queue.Add(client.ObjectKeyFromObject(older), older.CreationTimestamp.Time)
	first, ok, err := f.runner.Turns.Queue.NextExcept(context.Background(), nil)
	if err != nil || !ok {
		t.Fatalf("next = %v, %v", ok, err)
	}
	if first != client.ObjectKeyFromObject(older) {
		t.Errorf("served %s first, want the older turn %s", first.Name, older.Name)
	}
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
	// Each keeps its own reason, an abandoned run told apart from an
	// engine's failure, and the caller reads it.
	for n, reason := range map[string]string{"guide-platform-u": reasonUnwritten, "guide-platform-s": reasonAbandoned} {
		var c v1alpha1.TakeCareConversation
		if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: n}, &c); err != nil {
			t.Fatal(err)
		}
		if c.Status.Phase != v1alpha1.RunFailed || c.Status.Reason != reason {
			t.Errorf("%s: phase %s, reason %q, want Failed with %q", n, c.Status.Phase, c.Status.Reason, reason)
		}
		if task := rope.Task(&c, readyGuide()); task.Status.State != a2a.TaskStateFailed || task.Status.Message.Parts[0].Text() != reason {
			t.Errorf("%s: the caller reads %+v", n, task.Status)
		}
	}
	if got := testutil.ToFloat64(f.metrics.Queue.WithLabelValues(guideName)); got != 1 {
		t.Errorf("queue depth %v, want 1", got)
	}
}
