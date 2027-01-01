// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/go-logr/logr/funcr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/rope"
)

// firstTask is the task turnEngine's sends open.
const firstTask = "task-1"

// kindRunbook is a runbook source's kind.
const kindRunbook = "Runbook"

// personTurn is a person's full-mode record whose last turn of n is
// queued, the ones before answered.
func personTurn(name string, n int) *v1alpha1.TakeCareConversation {
	c := queuedTurn(name, "")
	c.Spec.Mode, c.Spec.Channel, c.Spec.Caller = v1alpha1.ModeFull, v1alpha1.ChannelCLI, alice
	c.Status.Turns = nil
	for i := range n {
		c.Status.Turns = append(c.Status.Turns, v1alpha1.ConversationTurn{Time: metav1.Now(), Author: alice, Question: "question " + string(rune('1'+i)), Answer: "answer", Outcome: v1alpha1.TurnAnswered})
	}
	last := &c.Status.Turns[n-1]
	last.Question, last.Answer, last.Outcome = "and the next step?", "", ""
	c.Status.TurnCount = int32(n) //nolint:gosec // a test's few turns
	return c
}

// A full-mode turn runs in the conversation's own engine context, the
// record's UID, with the turn's task id as its message id, and keeps the
// Guide's question back; a lead-climber run carries none of it (spec 16
// §6.2).
func TestRunnerFullTurn(t *testing.T) {
	answer := "Step 2 of 3: check the pool.\n\n```json\n" + `{"sources":[],"runbook":{"name":"rb-restart","step":2,"of":3}}` + "\n```"
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answer}, readyGuide(), personTurn("guide-platform-0000000a", 2), queuedTurn("guide-platform-0000000b", "q"))
	c := f.run(t, "guide-platform-0000000a")
	f.run(t, "guide-platform-0000000b")
	if len(f.engine.asked) != 2 {
		t.Fatalf("%d runs", len(f.engine.asked))
	}
	full, lead := f.engine.asked[0], f.engine.asked[1]
	if c.UID == "" || full.ContextID != string(c.UID) || full.ConversationID != c.Name || full.MessageID != rope.TaskID(c.Name, 2) || !full.AskBack || !strings.Contains(full.Message, "A person asks") || !strings.Contains(full.Message, "and the next step?") {
		t.Errorf("the full-mode run = %+v", full)
	}
	// A lead-climber turn opens a context of its own per send, by which a
	// lost send is looked up: never the conversation's, no session kept.
	if lead.ContextID == "" || lead.ContextID == "guide-platform-0000000b" || lead.MessageID != "" || lead.AskBack || !strings.Contains(lead.Message, "A team's assistant asks") {
		t.Errorf("the lead-climber run = %+v: one turn, in a context of its own", lead)
	}
	turn := c.Status.Turns[1]
	if c.Status.Phase != v1alpha1.RunCompleted || turn.Outcome != v1alpha1.TurnAnswered || turn.Runbook == nil || turn.Runbook.Step != 2 || c.Status.Turns[0].Answer != "answer" {
		t.Fatalf("status = %+v", c.Status)
	}
	if c.Status.Engine == nil || c.Status.Engine.TaskID != firstTask {
		t.Errorf("engine = %+v, want the turn's task recorded", c.Status.Engine)
	}
	if got := testutil.ToFloat64(f.metrics.Turns.WithLabelValues(guideName, "full", "cli", "Answered")); got != 1 {
		t.Errorf("full-mode turns %v, want 1", got)
	}
	task := rope.TurnTask(&c, readyGuide(), 2)
	if task.ID != a2a.TaskID(c.Name+".2") || task.ContextID != c.Name || task.Status.State != a2a.TaskStateCompleted || len(task.Artifacts) != 1 {
		t.Errorf("task = %+v", task)
	}
}

// The Guide's question back ends a full-mode turn Asked, its text kept
// masked (spec 16 §6.2, D7); the task is input-required with it.
func TestRunnerFullAsked(t *testing.T) {
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeAsked, Text: "Which namespace? Or mail oncall.corpus@example.com."}, readyGuide(), personTurn("guide-platform-0000000c", 1))
	c := f.run(t, "guide-platform-0000000c")
	turn := c.Status.Turns[0]
	if c.Status.Phase != v1alpha1.RunCompleted || c.Status.Outcome != v1alpha1.TurnAsked || turn.Outcome != v1alpha1.TurnAsked {
		t.Fatalf("status = %+v", c.Status)
	}
	if !strings.HasPrefix(turn.Answer, "Which namespace?") || strings.Contains(turn.Answer, "oncall.corpus") || !strings.Contains(turn.Answer, "<EMAIL_ADDRESS>") {
		t.Errorf("the question back = %q, want it kept masked", turn.Answer)
	}
	task := rope.TurnTask(&c, readyGuide(), 1)
	if task.Status.State != a2a.TaskStateInputRequired || task.Status.Message == nil || task.Status.Message.Parts[0].Text() != turn.Answer {
		t.Errorf("task = %+v, want input-required with the masked question", task.Status)
	}
	if strings.Contains(f.logged(), "Which namespace") {
		t.Error("a log line carries the question back")
	}
	if got := testutil.ToFloat64(f.metrics.Turns.WithLabelValues(guideName, "full", "cli", "Asked")); got != 1 {
		t.Errorf("asked turns %v, want 1", got)
	}
}

// lostEngine loses the answer of its sends and finds their tasks by
// context and message id.
type lostEngine struct {
	turnEngine
	lose    bool
	found   string
	findErr error
	finds   []engine.Run
}

func (e *lostEngine) Start(ctx context.Context, r engine.Run) (string, error) {
	if _, err := e.turnEngine.Start(ctx, r); err != nil || e.lose {
		return "", errors.New("the send's answer was lost")
	}
	return firstTask, nil
}

func (e *lostEngine) FindTask(_ context.Context, r engine.Run) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.finds = append(e.finds, r)
	return e.found, e.findErr
}

// A full-mode send whose answer was lost, or which a stopped leader made
// without recording its task, is found again by the conversation's
// context and the turn's message id, never sent twice while the engine
// holds its task; one the engine holds no task for is sent once more,
// never a third time; a lookup that cannot tell ends the turn (spec 16
// §6.2).
func TestRunnerFullLostSend(t *testing.T) {
	answered := engine.Result{Outcome: engine.OutcomeCompleted, Text: "Done reading.\n\n```json\n{\"sources\":[]}\n```"}
	cases := []struct {
		name      string
		lose      bool
		sent      bool // a send was recorded before a restart
		found     string
		findErr   error
		starts    int
		outcome   v1alpha1.TurnOutcome
		taskAfter string
	}{
		{"the answer lost, the task found", true, false, "task-9", nil, 1, v1alpha1.TurnAnswered, "task-9"},
		{"the answer lost, no task: sent once more", true, false, "", nil, 2, v1alpha1.TurnFailed, ""},
		{"the answer lost, the lookup failed", true, false, "", errors.New("the engine's text"), 1, v1alpha1.TurnFailed, ""},
		{"sent before a restart, the task found", false, true, "task-7", nil, 0, v1alpha1.TurnAnswered, "task-7"},
		{"sent before a restart, no task", false, true, "", nil, 1, v1alpha1.TurnAnswered, firstTask},
		{"sent before a restart, the lookup failed", false, true, "", errors.New("the engine's text"), 0, v1alpha1.TurnFailed, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conv := personTurn("guide-platform-0000000d", 1)
			if tc.sent {
				conv.Status.Engine = &v1alpha1.EngineRun{Kind: engineKagent, Agent: "takecare-guide-" + guideName}
			}
			f := newRunner(t, answered, readyGuide(), conv)
			e := &lostEngine{result: answered, lose: tc.lose, found: tc.found, findErr: tc.findErr}
			f.runner.Runs = e
			c := f.run(t, conv.Name)
			if len(e.asked) != tc.starts {
				t.Errorf("%d sends, want %d", len(e.asked), tc.starts)
			}
			finds := 1 // one per send that got no answer, or the restart's
			if tc.lose && tc.found == "" && tc.findErr == nil {
				finds = 2
			}
			if len(e.finds) != finds {
				t.Errorf("%d lookups, want %d", len(e.finds), finds)
			}
			for _, r := range e.finds {
				if r.ContextID != string(conv.UID) || r.MessageID != rope.TaskID(conv.Name, 1) {
					t.Errorf("lookup %+v, want it by the context and the turn's message id", r)
				}
			}
			if c.Status.Turns[0].Outcome != tc.outcome {
				t.Errorf("outcome %s, want %s (%s)", c.Status.Turns[0].Outcome, tc.outcome, c.Status.Reason)
			}
			logged := f.logged()
			if strings.Contains(logged, "the engine's text") || strings.Contains(logged, "answer was lost") || (tc.outcome == v1alpha1.TurnFailed && !strings.Contains(logged, "the run failed")) {
				t.Errorf("logs %q, want a failure named by its class", logged)
			}
			if tc.taskAfter != "" && (c.Status.Engine == nil || c.Status.Engine.TaskID != tc.taskAfter) {
				t.Errorf("engine = %+v, want task %s", c.Status.Engine, tc.taskAfter)
			}
		})
	}
}

// contextEngine keeps its tasks by context and message id, as the engine
// does, and loses the answer of its sends after the first.
type contextEngine struct {
	turnEngine
	tasks map[string]string
}

func (e *contextEngine) Start(ctx context.Context, r engine.Run) (string, error) {
	if _, err := e.turnEngine.Start(ctx, r); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.tasks) > 0 {
		return "", errors.New("the send's answer was lost")
	}
	e.tasks[r.ContextID+" "+r.MessageID] = firstTask
	return firstTask, nil
}

func (e *contextEngine) FindTask(_ context.Context, r engine.Run) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tasks[r.ContextID+" "+r.MessageID], nil
}

// A record created under the name of one deleted before it is another
// conversation: its turn runs in an engine context of its own, and a send
// of it that got no answer never finds the first one's task (spec 16 §6.2).
func TestRunnerSameNameAnotherContext(t *testing.T) {
	const name = "guide-platform-0000000e"
	answered := engine.Result{Outcome: engine.OutcomeCompleted, Text: "Done reading.\n\n```json\n{\"sources\":[]}\n```"}
	f := newRunner(t, answered, readyGuide(), personTurn(name, 1))
	e := &contextEngine{result: answered, tasks: map[string]string{}}
	f.runner.Runs = e
	first := f.run(t, name)
	if first.Status.Turns[0].Outcome != v1alpha1.TurnAnswered {
		t.Fatalf("the first conversation: %+v", first.Status)
	}
	if err := f.c.Delete(t.Context(), &first); err != nil {
		t.Fatal(err)
	}
	again := personTurn(name, 1)
	again.UID = anotherUID
	if err := f.c.Create(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	second := f.run(t, name)
	if turn := second.Status.Turns[0]; turn.Outcome != v1alpha1.TurnFailed || turn.Answer != "" {
		t.Errorf("the second conversation's lost send found a task: %+v", turn)
	}
	for i, r := range e.asked {
		if (r.ContextID == e.asked[0].ContextID) != (i == 0) {
			t.Errorf("send %d ran in context %q, the first conversation's %q", i, r.ContextID, e.asked[0].ContextID)
		}
	}
	if len(e.asked) != 3 {
		t.Errorf("%d sends, want the first's one and the second's two", len(e.asked))
	}
}

// The queuer ends no record whose question was written since it read it.
func TestUnwrittenEndsNoWrittenTurn(t *testing.T) {
	end := fail("", reasonUnwritten, metav1.Now(), 1)
	for _, phase := range []v1alpha1.RunPhase{v1alpha1.RunQueued, ""} {
		st := personTurn("guide-platform-0000000f", 1).Status
		st.Phase = phase
		if end(&st) || st.Phase != phase {
			t.Errorf("a written turn in phase %q was ended: %+v", phase, st)
		}
	}
	if st := (v1alpha1.TakeCareConversationStatus{}); !end(&st) || st.Phase != v1alpha1.RunFailed {
		t.Errorf("a record with no question was not ended: %+v", st)
	}
}

// The queuer ends a conversation at its Guide's maxTurns or after
// idleHours without a turn, never while a turn runs, and reads it again
// at its idle end (spec 16 §6.3).
func TestQueuerEndsConversations(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	g := readyGuide()
	g.Spec.Rope.Conversation = v1alpha1.GuideConversation{MaxTurns: 3, IdleHours: 24}
	ended := func(name string, n int, last time.Time) *v1alpha1.TakeCareConversation {
		c := personTurn(name, n)
		c.Status.Phase, c.Status.Turns[n-1].Outcome, c.Status.Reason = v1alpha1.RunCompleted, v1alpha1.TurnAnswered, lastTurnReason
		c.Status.LastTurnTime = &metav1.Time{Time: last}
		return c
	}
	full := ended("guide-platform-full", 3, now.Add(-time.Minute))
	idle := ended("guide-platform-idle", 1, now.Add(-25*time.Hour))
	open := ended("guide-platform-open", 2, now.Add(-time.Hour))
	running := personTurn("guide-platform-running", 3)
	running.Status.Phase, running.Status.StartedAt = v1alpha1.RunRunning, &metav1.Time{Time: now}
	lead := queuedTurn("guide-platform-lead", "q")
	lead.Status.Phase, lead.Status.LastTurnTime = v1alpha1.RunCompleted, &metav1.Time{Time: now.Add(-100 * time.Hour)}
	f := newRunner(t, engine.Result{}, g, full, idle, open, running, lead)
	f.runner.Turns.resumed = true
	f.runner.Turns.held[types.NamespacedName{Namespace: ns, Name: running.Name}] = guideName
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
	want := map[string]v1alpha1.RunPhase{
		full.Name: v1alpha1.ConversationEnded, idle.Name: v1alpha1.ConversationEnded,
		open.Name: v1alpha1.RunCompleted, running.Name: v1alpha1.RunRunning, lead.Name: v1alpha1.RunCompleted,
	}
	why := map[string]string{full.Name: v1alpha1.ReasonEndMaxTurns, idle.Name: v1alpha1.ReasonEndIdle}
	for name, phase := range want {
		res, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		var c v1alpha1.TakeCareConversation
		if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &c); err != nil {
			t.Fatal(err)
		}
		if c.Status.Phase != phase {
			t.Errorf("%s: phase %s, want %s", name, c.Status.Phase, phase)
		}
		checkEndCause(t, &c, why[name])
		if name == open.Name && res.RequeueAfter != 23*time.Hour {
			t.Errorf("the open conversation is read again in %s, want at its idle end (23h)", res.RequeueAfter)
		}
	}
}

// The queuer ends a conversation whose stored turns reached the bound,
// under maxTurns, and logs why with no content (spec 16 §6.3).
func TestQueuerEndsAtStoredSize(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	g := readyGuide()
	g.Spec.Rope.Conversation = v1alpha1.GuideConversation{MaxTurns: v1alpha1.MaxTurns, IdleHours: 24}
	sources := make([]v1alpha1.ConversationSource, v1alpha1.MaxSources)
	for i := range sources {
		sources[i] = v1alpha1.ConversationSource{Kind: kindRunbook, Ref: fmt.Sprintf("rb-%03d-", i) + strings.Repeat("r", 504)}
	}
	big := personTurn("guide-platform-big", 30)
	for i := range big.Status.Turns {
		big.Status.Turns[i] = v1alpha1.ConversationTurn{Author: alice, Question: strings.Repeat("q", 4096), Answer: strings.Repeat("a", 16384), Sources: sources, Outcome: v1alpha1.TurnAnswered}
	}
	big.Status.Phase, big.Status.LastTurnTime = v1alpha1.RunCompleted, &metav1.Time{Time: now.Add(-time.Minute)}
	big.Status.Reason = lastTurnReason
	f := newRunner(t, engine.Result{}, g, big)
	var logs strings.Builder
	logger := funcr.New(func(prefix, args string) { fmt.Fprintln(&logs, prefix, args) }, funcr.Options{})
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
	if _, err := q.Reconcile(log.IntoContext(context.Background(), logger), ctrl.Request{Namespace: ns, Name: big.Name}); err != nil {
		t.Fatal(err)
	}
	var c v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: big.Name}, &c); err != nil {
		t.Fatal(err)
	}
	if c.Status.Phase != v1alpha1.ConversationEnded || len(c.Status.Turns) != 30 {
		t.Errorf("phase %s with %d turns, want Ended with 30", c.Status.Phase, len(c.Status.Turns))
	}
	checkEndCause(t, &c, v1alpha1.ReasonEndStoredSize)
	if l := logs.String(); !strings.Contains(l, `"cause"="stored-size"`) || !strings.Contains(l, `"conversation"="guide-platform-big"`) || strings.Contains(l, "qqqq") || strings.Contains(l, "rb-000") {
		t.Errorf("the end's log line = %q, want its cause and no content", l)
	}
}

// checkEndCause checks the Ended condition that keeps why a conversation
// ended: True with the cause as its reason, or absent when reason is "".
// The record's own reason stays its last turn's (spec 16 §6.3).
func checkEndCause(t *testing.T, c *v1alpha1.TakeCareConversation, reason string) {
	t.Helper()
	cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionEnded)
	switch {
	case reason == "" && cond != nil:
		t.Errorf("%s: Ended condition %+v on a conversation not ended", c.Name, *cond)
	case reason == "":
	case cond == nil:
		t.Errorf("%s: no Ended condition, want reason %s", c.Name, reason)
	case cond.Status != metav1.ConditionTrue || cond.Reason != reason || cond.Message == "" || cond.ObservedGeneration != c.Generation:
		t.Errorf("%s: Ended condition %+v, want True with reason %s, a message and generation %d", c.Name, *cond, reason, c.Generation)
	}
	if reason != "" && c.Status.Reason != lastTurnReason {
		t.Errorf("%s: the record's reason is %q, want its last turn's %q", c.Name, c.Status.Reason, lastTurnReason)
	}
}

// lastTurnReason is the reason the records the end tests start from keep
// from their last turn.
const lastTurnReason = "the last turn's reason"

// The queuer ends a conversation whose Guide was deleted, once its turn
// has ended, and keeps that cause on the record (spec 16 §6.3).
func TestQueuerEndsWithGuideGone(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	c := personTurn("guide-platform-orphan", 1)
	c.Status.Phase, c.Status.Turns[0].Outcome, c.Status.Reason = v1alpha1.RunCompleted, v1alpha1.TurnAnswered, lastTurnReason
	c.Status.LastTurnTime = &metav1.Time{Time: now.Add(-time.Minute)}
	f := newRunner(t, engine.Result{}, c) // no Guide
	var logs strings.Builder
	logger := funcr.New(func(prefix, args string) { fmt.Fprintln(&logs, prefix, args) }, funcr.Options{})
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return now }}
	if _, err := q.Reconcile(log.IntoContext(context.Background(), logger), ctrl.Request{Namespace: ns, Name: c.Name}); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: c.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != v1alpha1.ConversationEnded {
		t.Errorf("phase %s, want Ended", got.Status.Phase)
	}
	checkEndCause(t, &got, v1alpha1.ReasonEndGuideGone)
	if l := logs.String(); !strings.Contains(l, `"cause"="guide-gone"`) {
		t.Errorf("the end's log line = %q, want its cause", l)
	}
	// The cause is written once: a later reconcile of the ended record
	// changes nothing.
	if _, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: c.Name}); err != nil {
		t.Fatal(err)
	}
	var again v1alpha1.TakeCareConversation
	if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: c.Name}, &again); err != nil {
		t.Fatal(err)
	}
	if again.ResourceVersion != got.ResourceVersion {
		t.Errorf("an ended record was written again: resourceVersion %s, then %s", got.ResourceVersion, again.ResourceVersion)
	}
}

// A conversation whose last turn failed ends like one whose last turn
// answered, its cause kept; a later reconcile, the clock past its idle
// end, does not write the record again nor change the cause (spec 16
// §6.3, the cause written once).
func TestQueuerEndsFailedTurnOnce(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g := readyGuide()
	g.Spec.Rope.Conversation = v1alpha1.GuideConversation{MaxTurns: 2, IdleHours: 24}
	c := personTurn("guide-platform-failed", 2)
	c.Status.Phase, c.Status.Turns[1].Outcome, c.Status.Reason = v1alpha1.RunFailed, v1alpha1.TurnFailed, lastTurnReason
	c.Status.LastTurnTime = &metav1.Time{Time: now.Add(-time.Minute)}
	f := newRunner(t, engine.Result{}, g, c)
	clock := now
	q := &Queuer{Client: f.c, Reader: f.c, Turns: f.runner.Turns, Metrics: f.metrics, Now: func() time.Time { return clock }}
	read := func() v1alpha1.TakeCareConversation {
		t.Helper()
		if _, err := q.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: c.Name}); err != nil {
			t.Fatal(err)
		}
		var got v1alpha1.TakeCareConversation
		if err := f.c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: c.Name}, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := read()
	if first.Status.Phase != v1alpha1.ConversationEnded {
		t.Fatalf("phase %s, want Ended", first.Status.Phase)
	}
	checkEndCause(t, &first, v1alpha1.ReasonEndMaxTurns)
	// The clock past the idle end, then the Guide deleted too: each would
	// give another cause to a record written again.
	clock = now.Add(48 * time.Hour)
	for _, step := range []string{"clock moved", "guide deleted"} {
		if step == "guide deleted" {
			if err := f.c.Delete(context.Background(), g); err != nil {
				t.Fatal(err)
			}
		}
		again := read()
		if again.ResourceVersion != first.ResourceVersion {
			t.Errorf("%s: an ended record was written again: resourceVersion %s, then %s", step, first.ResourceVersion, again.ResourceVersion)
		}
		checkEndCause(t, &again, v1alpha1.ReasonEndMaxTurns)
	}
}

// In a conversation, a source an earlier turn kept is kept again when a
// later answer cites it with no call of this turn's run; a source no turn
// read is still dropped (spec 16 §6.3, the earlier sources CheckIn gets).
func TestRunnerFullEarlierSources(t *testing.T) {
	answer := "Same runbook, step 3.\n\n```json\n" + `{"sources":[{"kind":"Runbook","ref":"rb-restart"},{"kind":"Runbook","ref":"rb-unread"}]}` + "\n```"
	c := personTurn("guide-platform-0000000e", 2)
	c.Status.Turns[0].Sources = []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rbRestart}}
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: answer}, readyGuide(), c)
	got := f.run(t, c.Name)
	turn := got.Status.Turns[1]
	if got.Status.Phase != v1alpha1.RunCompleted || turn.Outcome != v1alpha1.TurnAnswered {
		t.Fatalf("status = %+v", got.Status)
	}
	if want := []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rbRestart}}; !slices.Equal(turn.Sources, want) {
		t.Errorf("turn 2's sources = %+v, want %+v: the earlier turn's kept, the unread one dropped", turn.Sources, want)
	}
	if len(f.engine.asked) != 1 || len(got.Status.Turns[0].Sources) != 1 {
		t.Errorf("%d runs, turn 1's sources %+v", len(f.engine.asked), got.Status.Turns[0].Sources)
	}
}

// Under an answer whose run read no connector, the operator writes its own
// line, in both modes; another when it could not check. It is written after
// the masking and the cut, inside the record's bound, shown by the Rope's
// artifact, and never sent to the agent in a later turn (spec 16 §5.4).
func TestRunnerSaysWhenNothingWasRead(t *testing.T) {
	const nothing = "\n\nTakeCare: no connector was read for this answer."
	const unchecked = "\n\nTakeCare: the reads behind this answer could not be checked."
	read, refused := engine.ToolCall{Name: "get_runbook"}, engine.ToolCall{Name: "get_runbook", IsError: true}
	long := strings.Repeat("é", v1alpha1.MaxAnswerBytes)
	for i, tc := range []struct {
		name string
		res  engine.Result
		line string
	}{
		{"no call", engine.Result{NoToolCall: true}, nothing},
		{"every call failed", engine.Result{Calls: []engine.ToolCall{refused, refused}}, nothing},
		{"one call succeeded", engine.Result{Calls: []engine.ToolCall{refused, read}}, ""},
		{"unread", engine.Result{CallsUnread: "boom"}, unchecked},
		{"a call may be missing", engine.Result{Calls: []engine.ToolCall{refused}, CallsPartial: true}, unchecked},
		{"a call without a result", engine.Result{Calls: []engine.ToolCall{{Name: read.Name, Unanswered: true}}}, nothing},
		{"a call of a tool not listed", engine.Result{CallsUnlisted: true}, unchecked},
		{"a long answer", engine.Result{Text: long}, nothing},
		{"its refusal", engine.Result{Text: "No.\n\n```json\n{\"sources\":[],\"refused\":true}\n```"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.res.Outcome = engine.OutcomeCompleted
			if tc.res.Text == "" {
				tc.res.Text = "Restart it."
			}
			lead, full := fmt.Sprintf("guide-platform-000000c%d", i), fmt.Sprintf("guide-platform-000000d%d", i)
			f := newRunner(t, tc.res, readyGuide(), queuedTurn(lead, "q"), personTurn(full, 1))
			for _, name := range []string{lead, full} {
				c := f.run(t, name)
				got := c.Status.Turns[0].Answer
				if tc.line != "" && !strings.HasSuffix(got, tc.line) || tc.line == "" && strings.Contains(got, "TakeCare:") || len(got) > v1alpha1.MaxAnswerBytes {
					t.Errorf("%s: %d bytes ending %q, want the line %q", name, len(got), got[max(0, len(got)-90):], tc.line)
				}
				if a := rope.Task(&c, readyGuide()).Artifacts; len(a) != 1 || a[0].Parts[0].Text() != got {
					t.Errorf("%s: the artifact does not show the answer as recorded", name)
				}
			}
		})
	}
	// The next turn's message carries nothing of the line.
	next := personTurn("guide-platform-000000e0", 2)
	next.Status.Turns[0].Answer += nothing
	f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: "Then watch."}, readyGuide(), next)
	f.run(t, next.Name)
	if m := f.engine.asked[0].Message; strings.Contains(m, "TakeCare: no connector") {
		t.Errorf("the next turn's message carries the operator's line: %q", m)
	}
}
