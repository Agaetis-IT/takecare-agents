// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// passTimeout is the tests' bound on the agent pass.
const passTimeout = 3 * time.Second

// firstTask is the fake engine's first task.
const firstTask = "t-1"

// offsetClock starts at base and moves with the wall clock: the runner's
// dates stay the fixture's, its deadlines pass in real time.
type offsetClock struct {
	base, t0 time.Time
	// jumped moves the clock forward (jump), for records a test orders.
	jumped atomic.Int64
}

func (c *offsetClock) Now() time.Time {
	return c.base.Add(time.Since(c.t0) + time.Duration(c.jumped.Load()))
}

// jump moves the clock forward by d.
func (c *offsetClock) jump(d time.Duration)                   { c.jumped.Add(int64(d)) }
func (c *offsetClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// fakeRuns plays the engine's run half: every task behaves as mode says.
type fakeRuns struct {
	mu        sync.Mutex
	mode      string // complete, fail, never
	answer    string
	lostFirst bool
	starts    int
	cancels   []string
	// refusals are returned by the next Starts, in order, before any task.
	refusals []error
	// finds counts the lookups of a send without an answer.
	finds int
}

func (r *fakeRuns) set(mode, answer string, lostFirst bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode, r.answer, r.lostFirst = mode, answer, lostFirst
}

// refuse makes the next Starts fail with errs, in order.
func (r *fakeRuns) refuse(errs ...error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refusals = errs
}

func (r *fakeRuns) Start(context.Context, engine.Run) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	if len(r.refusals) > 0 {
		err := r.refusals[0]
		r.refusals = r.refusals[1:]
		return "", err
	}
	return fmt.Sprintf("t-%d", r.starts), nil
}

// FindTask answers that the engine holds no task for the send
// (runs.TaskFinder), and counts the lookup.
func (r *fakeRuns) FindTask(context.Context, engine.Run) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finds++
	return "", nil
}

func (r *fakeRuns) lookups() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.finds
}

func (r *fakeRuns) Poll(_ context.Context, _ engine.Run, taskID string) (engine.Result, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.lostFirst && taskID == firstTask:
		return engine.Result{Outcome: engine.OutcomeLost}, true, engine.ErrTaskUnknown
	case r.mode == "complete":
		return engine.Result{Outcome: engine.OutcomeCompleted, Text: r.answer}, true, nil
	case r.mode == "question": // as the engine reports a question since #216: the state only
		return engine.Result{Outcome: engine.OutcomeFailed, Text: r.answer, Reason: engine.ReasonQuestionAsked}, true, nil
	case r.mode == "fail": // as the engine reports a task stopped for an input
		return engine.Result{Outcome: engine.OutcomeFailed, Text: r.answer, Reason: "the task stopped in state TASK_STATE_INPUT_REQUIRED"}, true, nil
	}
	return engine.Result{}, false, nil
}

func (r *fakeRuns) Cancel(_ context.Context, _ engine.Run, taskID string) (engine.CancelResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancels = append(r.cancels, taskID)
	return engine.CancelUnsupported, nil
}

func (r *fakeRuns) counts() (int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts, append([]string(nil), r.cancels...)
}

// passReady sets up an Intendant whose agent the engine runs: its first
// survey, before the agent is ready, ran the import only.
func (f *fixture) passReady(t *testing.T, name string) {
	t.Helper()
	f.grounded(t)
	f.surveyed(t, name, mapServer(t, nil), nil)
	f.waitPhase(t, name, 1, v1alpha1.RunCompleted)
	agent := surveyagent.AgentName(&v1alpha1.TakeCareIntendant{Name: name})
	for _, gvk := range []schema.GroupVersionKind{modelConfigGVK, agentGVK} {
		// The operator creates the object: wait for it, then set its status.
		_, err := f.engineObject(gvk, agent)
		for deadline := time.Now().Add(waitFor); err != nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			_, err = f.engineObject(gvk, agent)
		}
		if err != nil {
			t.Fatal(err)
		}
		f.engineStatus(t, gvk, agent, map[string]any{keyConditions: []any{condition("Accepted", condTrue), condition("Ready", condTrue)}})
	}
	f.poke(t, name)
	f.wait(t, name, func(in *v1alpha1.TakeCareIntendant) bool {
		return isStatus(in, v1alpha1.ConditionEngineReady, metav1.ConditionTrue)
	})
}

// byHand runs a survey created by hand and returns it once it has ended.
func (f *fixture) byHand(t *testing.T, name, intendant string) *v1alpha1.TakeCareSurvey {
	t.Helper()
	s := &v1alpha1.TakeCareSurvey{Name: name, Namespace: ns}
	s.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: intendant}
	if err := f.c.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	return f.ended(t, name)
}

func (f *fixture) ended(t *testing.T, name string) *v1alpha1.TakeCareSurvey {
	t.Helper()
	var s v1alpha1.TakeCareSurvey
	for deadline := time.Now().Add(waitFor); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &s); err == nil && endedPhase(s.Status.Phase) {
			return &s
		}
	}
	t.Fatalf("survey %s: %+v", name, s.Status.RunStatus)
	return nil
}

// agentLine returns the agent layer's not-seen reasons.
func agentLine(s *v1alpha1.TakeCareSurvey) []string {
	for _, l := range s.Status.Layers {
		if l.Name == surveyagent.Layer {
			var out []string
			for _, n := range l.NotSeen {
				out = append(out, n.Reason)
			}
			return out
		}
	}
	return nil
}

const goodAnswer = "Here is what I found.\n```json\n{\"proposals\": [{\"key\": \"compute/billing-api\", \"relations\": {\"documentedBy\": [\"runbook/proxy-timeout\"]}, \"evidence\": [\"resources_list\"]}]}\n```\n"

// A completed pass joins its proposals to the import's: in the ConfigMap
// and the status, with the source Agent; the trace has the pass.
func TestPassMerged(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "merged")
	f.runs.set("complete", goodAnswer, false)
	s := f.byHand(t, "merged-pass", "merged")
	if s.Status.Phase != v1alpha1.RunCompleted || s.Status.Engine == nil || s.Status.Engine.TaskID != firstTask {
		t.Fatalf("survey %+v", s.Status.RunStatus)
	}
	if reasons := agentLine(s); len(reasons) != 0 {
		t.Errorf("agent layer %v", reasons)
	}
	data := f.configMapData(t, s.Status.ProposalsConfigMap)
	found := false
	for _, v := range data {
		if strings.Contains(v, "key: compute/billing-api") && strings.Contains(v, "runbook/proxy-timeout") && strings.Contains(v, "source: Agent") {
			found = true
		}
	}
	if !found {
		t.Errorf("no agent proposal for compute/billing-api in %v", data)
	}
	var pass, root bool
	for deadline := time.Now().Add(waitFor); (!pass || !root) && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		spans := f.spansOf(s.Status.TraceID)
		if p := spans["agent pass"]; len(p) == 1 {
			id, outcome := "", ""
			for _, a := range p[0].Attributes {
				switch string(a.Key) {
				case semconv.RunTaskID:
					id = a.Value.AsString()
				case semconv.RunOutcome:
					outcome = a.Value.AsString()
				}
			}
			pass = id == firstTask && outcome == "completed"
		}
		if r := spans[semconv.OperationInvokeAgent+" "+Kind]; len(r) == 1 {
			for _, a := range r[0].Attributes {
				root = root || (string(a.Key) == semconv.GenAIConversationID && a.Value.AsString() == "merged-pass")
			}
		}
	}
	if !pass || !root {
		t.Errorf("trace: agent pass %v, root conversation id %v", pass, root)
	}
}

// An answer that cannot be read leaves the import's proposals and the
// fixed phrase: never the answer, in the status, the ConfigMap or a log.
func TestPassUnreadable(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "unread")
	const secret = "SECRET-ANSWER-7731"
	f.runs.set("complete", "I looked around and "+secret+" is all I can say.", false)
	s := f.byHand(t, "unread-pass", "unread")
	if s.Status.Phase != v1alpha1.RunCompleted || strings.Join(agentLine(s), "|") != surveyagent.ErrUnreadable.Error() {
		t.Fatalf("survey %+v, agent layer %v", s.Status.RunStatus, agentLine(s))
	}
	status, _ := json.Marshal(s.Status)
	data, _ := json.Marshal(f.configMapData(t, s.Status.ProposalsConfigMap))
	for where, text := range map[string]string{"the status": string(status), "the ConfigMap": string(data), "the log": logged()} {
		if strings.Contains(text, secret) {
			t.Errorf("%s holds the answer", where)
		}
	}
}

// A task stopped for an input it will never get, or failed, ends the
// pass at once, and is canceled; the survey is Completed.
func TestPassInterrupted(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "interrupted")
	f.runs.set("fail", "half an answer", false)
	start := time.Now()
	s := f.byHand(t, "interrupted-pass", "interrupted")
	if s.Status.Phase != v1alpha1.RunCompleted || strings.Join(agentLine(s), "|") != passNotFinished {
		t.Fatalf("survey %+v, agent layer %v", s.Status.RunStatus, agentLine(s))
	}
	if took := time.Since(start); took > passTimeout {
		t.Errorf("took %s, past the pass's deadline: not ended at once", took)
	}
	if _, cancels := f.runs.counts(); len(cancels) != 1 || cancels[0] != firstTask {
		t.Errorf("cancels %v", cancels)
	}
}

// A pass that never ends is bounded by its deadline: canceled, and the
// survey Completed with the import's proposals.
func TestPassNeverEnds(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "never")
	f.runs.set("never", "", false)
	s := f.byHand(t, "never-pass", "never")
	if s.Status.Phase != v1alpha1.RunCompleted || !timedOutPass(agentLine(s)) {
		t.Fatalf("survey %+v, agent layer %v", s.Status.RunStatus, agentLine(s))
	}
	if _, cancels := f.runs.counts(); len(cancels) != 1 {
		t.Errorf("cancels %v", cancels)
	}
}

// A task the engine never kept is started once more.
func TestPassLostOnce(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "lost")
	f.runs.set("complete", goodAnswer, true)
	s := f.byHand(t, "lost-pass", "lost")
	if starts, _ := f.runs.counts(); starts != 2 || s.Status.Engine == nil || s.Status.Engine.TaskID != "t-2" {
		t.Fatalf("starts %d, survey %+v", starts, s.Status.RunStatus)
	}
	if reasons := agentLine(s); len(reasons) != 0 {
		t.Errorf("agent layer %v", reasons)
	}
}

// A pass's send refused at connect (the agent's Service with no serving
// pod yet, right after its agent rolls) reached no agent: it is sent once
// more, without a lookup. Any other send without an answer is looked up
// first, and sent once more only when the engine holds no task for it.
// Never more than runs.MaxSends sends: a pass refused every time did not
// finish.
func TestPassResendsASendRefusedAtConnect(t *testing.T) {
	t.Parallel()
	refused := fmt.Errorf("start the run: dial tcp: connection refused: %w", engine.ErrNotSent)
	reset := errors.New("start the run: read: connection reset by peer")
	for _, tc := range []struct {
		name          string
		refusals      []error
		starts, finds int
		line          string
	}{
		{name: "refused-once", refusals: []error{refused}, starts: 2},
		{name: "no-answer", refusals: []error{reset}, starts: 2, finds: 1},
		{name: "refused-always", refusals: []error{refused, refused, refused}, starts: runs.MaxSends, line: passNotFinished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := startRunner(t)
			f.passReady(t, tc.name)
			f.runs.set("complete", goodAnswer, false)
			f.runs.refuse(tc.refusals...)
			s := f.byHand(t, tc.name+"-pass", tc.name)
			starts, _ := f.runs.counts()
			if s.Status.Phase != v1alpha1.RunCompleted || starts != tc.starts || f.runs.lookups() != tc.finds || strings.Join(agentLine(s), "|") != tc.line {
				t.Fatalf("phase %s, %d starts, %d lookups, agent layer %v; want %d starts, %d lookups, %q",
					s.Status.Phase, starts, f.runs.lookups(), agentLine(s), tc.starts, tc.finds, tc.line)
			}
		})
	}
}

// lagGate reports the agent's previous rendering for its first lag reads,
// then the current one; early counts the passes started while it lagged.
type lagGate struct {
	lag   int
	reads atomic.Int64
	runs  *fakeRuns
	early atomic.Int64
}

func (g *lagGate) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	if g.reads.Add(1) <= int64(g.lag) {
		if starts, _ := g.runs.counts(); starts > 0 {
			g.early.Store(int64(starts))
		}
		return engine.Readiness{Reason: "AgentGenerationPending"}, nil
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady"}, nil
}

// The pass is sent only once the engine runs the agent's current
// rendering: kagent reports the old rendering Ready while its pod is
// replaced. A gate that catches up lets the pass run; one that never does
// leaves the pass unsent and not finished, the survey still Completed.
func TestPassWaitsForTheAgentsRendering(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		lag    int
		starts int
		line   string
	}{
		{name: "catches-up", lag: 2, starts: 1},
		{name: "never-current", lag: 1 << 20, line: passNotFinished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			er := &fakeRuns{}
			gate := &lagGate{lag: tc.lag, runs: er}
			f := startWith(t, true, func(f *fixture) { f.runs, f.gate = er, gate })
			f.passReady(t, tc.name)
			f.runs.set("complete", goodAnswer, false)
			s := f.byHand(t, tc.name+"-pass", tc.name)
			starts, _ := f.runs.counts()
			if s.Status.Phase != v1alpha1.RunCompleted || starts != tc.starts || gate.early.Load() != 0 || strings.Join(agentLine(s), "|") != tc.line {
				t.Fatalf("phase %s, %d starts (%d while the agent lagged), agent layer %v; want %d starts, %q",
					s.Status.Phase, starts, gate.early.Load(), agentLine(s), tc.starts, tc.line)
			}
			if gate.reads.Load() <= int64(min(tc.lag, 1)) {
				t.Errorf("the gate was read %d times", gate.reads.Load())
			}
		})
	}
}

// The engine never runs a pass for an agent that is not ready.
func TestPassNotReady(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.grounded(t)
	f.surveyed(t, "notready", mapServer(t, nil), nil)
	s := f.waitPhase(t, "notready", 1, v1alpha1.RunCompleted)[0]
	if starts, _ := f.runs.counts(); starts != 0 || strings.Join(agentLine(&s), "|") != passNotReady {
		t.Errorf("starts %d, agent layer %v", starts, agentLine(&s))
	}
}

// A survey resumed with its pass's task follows that task, with the
// deadline counted from its first start: no fresh ten minutes.
const resumedName = "resumed-pass"

func TestPassResumedKeepsDeadline(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, resumedName)
	f.runs.set("never", "", false)
	f.stop()
	ctx := context.Background()
	s := &v1alpha1.TakeCareSurvey{Name: "resumed-pass-1", Namespace: ns}
	s.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: resumedName}
	if err := f.c.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	// Started a while ago: a few hundred milliseconds of the engine's share
	// remain.
	started := metav1.NewTime(f.passClock.Now().Add(-passTimeout * 8 / 10).Truncate(time.Second))
	s.Status = v1alpha1.TakeCareSurveyStatus{
		Phase: v1alpha1.RunRunning, StartedAt: &started, Attempts: 1,
		Engine: &v1alpha1.EngineRun{Kind: "kagent", Agent: surveyagent.AgentName(&v1alpha1.TakeCareIntendant{Name: resumedName}), TaskID: "t-old"},
	}
	if err := f.c.Status().Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	route := routes.ModelRoute(roleOf(&v1alpha1.TakeCareIntendant{Name: resumedName, Namespace: ns}), "default")
	f.usageURL.Store(promOnRoute(t, route, f.runs))
	f.startManager(t)
	got := f.ended(t, "resumed-pass-1")
	if got.Status.Usage != nil {
		t.Errorf("a resumed pass recorded a usage measured from its restart: %+v", got.Status.Usage)
	}
	wantUsageCondition(t, got, metav1.ConditionFalse, "the operator restarted during the pass: its start was not measured")
	if starts, cancels := f.runs.counts(); starts != 0 || len(cancels) != 1 || cancels[0] != "t-old" {
		t.Errorf("starts %d, cancels %v: the recorded task was not the one followed", starts, cancels)
	}
	if got.Status.Phase != v1alpha1.RunCompleted || !got.Status.StartedAt.Equal(&started) || !timedOutPass(agentLine(got)) {
		t.Errorf("survey %+v, agent layer %v", got.Status.RunStatus, agentLine(got))
	}
}

func (f *fixture) configMapData(t *testing.T, name string) map[string]string {
	t.Helper()
	var cm corev1.ConfigMap
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &cm); err != nil {
		t.Fatal(err)
	}
	return cm.Data
}

// The operator stopping while the pass follows its task leaves the survey
// Running with that task, never "did not finish"; the next runner follows
// the same task to its end.
func TestPassStoppedResumes(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "stopped")
	f.runs.set("never", "", false)
	ctx := context.Background()
	s := &v1alpha1.TakeCareSurvey{Name: "stopped-pass", Namespace: ns}
	s.Spec.IntendantRef = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareIntendant, Name: "stopped"}
	if err := f.c.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	var got v1alpha1.TakeCareSurvey
	for deadline := time.Now().Add(waitFor); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := f.c.Get(ctx, client.ObjectKeyFromObject(s), &got); err == nil && got.Status.Engine != nil && got.Status.Engine.TaskID == firstTask {
			break
		}
	}
	if got.Status.Engine == nil {
		t.Fatalf("the pass never recorded its task: %+v", got.Status.RunStatus)
	}
	f.stop()
	f.runs.set("complete", goodAnswer, false)
	f.startManager(t)
	end := f.ended(t, "stopped-pass")
	if end.Status.Phase != v1alpha1.RunCompleted || end.Status.Engine == nil || end.Status.Engine.TaskID != firstTask || end.Status.Engine.Kind != kagent0103.Kind {
		t.Fatalf("survey %+v", end.Status.RunStatus)
	}
	if reasons := agentLine(end); len(reasons) != 0 {
		t.Errorf("agent layer %v: the stop became an end", reasons)
	}
	if starts, _ := f.runs.counts(); starts != 1 {
		t.Errorf("%d starts: the next runner did not follow the recorded task", starts)
	}
	for line := range strings.SplitSeq(logged(), "\n") {
		if strings.Contains(line, passNotFinished) && strings.Contains(line, `"stopped-pass"`) {
			t.Errorf("the stop was logged as an end: %s", line)
		}
	}
}

// promOnRoute answers the usage queries as a Prometheus would for the
// gateway's token counters: only a query naming route counts, and its
// tokens grow with the engine's tasks.
func promOnRoute(t *testing.T, route string, er *fakeRuns) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		starts, _ := er.counts()
		n := 0
		if strings.Contains(q, `route="`+route+`"`) {
			n = starts
		}
		if strings.Contains(q, "sum by (gen_ai_token_type)") {
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"gen_ai_token_type":"input"},"value":[1,"%d"]},
				{"metric":{"gen_ai_token_type":"output"},"value":[1,"%d"]}]}}`, 1000*n, 50*n)
			return
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"%d"]}]}}`, 3*n)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A pass's usage is measured on the Intendant's own model route, and
// recorded in the survey.
func TestPassUsage(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "metered")
	f.runs.set("complete", goodAnswer, false)
	route := routes.ModelRoute(roleOf(&v1alpha1.TakeCareIntendant{Name: "metered", Namespace: ns}), "default")
	f.usageURL.Store(promOnRoute(t, route, f.runs))
	s := f.byHand(t, "metered-pass", "metered")
	u := s.Status.Usage
	if u == nil || u.ModelCalls != 3 || u.InputTokens != 1000 || u.OutputTokens != 50 || u.Approximate {
		t.Fatalf("usage %+v", u)
	}
	wantUsageCondition(t, s, metav1.ConditionTrue, "usage from the gateway's metrics")
	// The recorded usage is counted once, on the Intendant's series. The
	// runner counts right after the end write the test saw, so the test
	// waits for the count.
	waitUntil(t, "the usage counted once: input 1000, output 50", func() bool {
		in := testutil.ToFloat64(f.counted.Tokens.WithLabelValues(v1alpha1.KindTakeCareIntendant, "metered", usage.TokensInput))
		out := testutil.ToFloat64(f.counted.Tokens.WithLabelValues(v1alpha1.KindTakeCareIntendant, "metered", usage.TokensOutput))
		return in == 1000 && out == 50
	})
}

// A pass whose usage cannot be measured says why in status, not only in
// the operator's log (spec 10 §5).
func TestPassUsageUnknownIsSaid(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "unmetered")
	f.runs.set("complete", goodAnswer, false)
	s := f.byHand(t, "unmetered-pass", "unmetered")
	if s.Status.Usage != nil {
		t.Fatalf("usage %+v without a source", s.Status.Usage)
	}
	wantUsageCondition(t, s, metav1.ConditionFalse, "the platform declares no Prometheus (observability.metrics.prometheusURL)")
	if n := testutil.CollectAndCount(f.counted.Tokens) + testutil.CollectAndCount(f.counted.Cost); n != 0 {
		t.Errorf("%d usage series for a usage not measured", n)
	}
}

func wantUsageCondition(t *testing.T, s *v1alpha1.TakeCareSurvey, status metav1.ConditionStatus, message string) {
	t.Helper()
	c := meta.FindStatusCondition(s.Status.Conditions, v1alpha1.ConditionUsageAttributed)
	if c == nil || c.Status != status || c.Message != message {
		t.Errorf("UsageAttributed = %+v, want %s %q", c, status, message)
	}
}

// The pass after one that did not finish is measured, but approximate:
// kagent may still run the earlier one on the same route.
func TestPassUsageAfterUnfinished(t *testing.T) {
	t.Parallel()
	f := startRunner(t)
	f.passReady(t, "after")
	route := routes.ModelRoute(roleOf(&v1alpha1.TakeCareIntendant{Name: "after", Namespace: ns}), "default")
	f.usageURL.Store(promOnRoute(t, route, f.runs))
	f.runs.set("never", "", false)
	first := f.byHand(t, "after-1", "after")
	if !timedOutPass(agentLine(first)) || first.Status.Usage == nil || first.Status.Usage.Approximate {
		t.Fatalf("first survey: agent layer %v, usage %+v", agentLine(first), first.Status.Usage)
	}
	f.runs.set("complete", goodAnswer, false)
	second := f.byHand(t, "after-2", "after")
	if u := second.Status.Usage; u == nil || !u.Approximate {
		t.Errorf("the pass after an unfinished one: usage %+v, want approximate", u)
	}
}

// N5: a pass that asked a question (kagent's ask_user, input-required)
// says so in the survey's agent layer, never the question: no one answers
// during a survey.
func TestPassAskedAQuestion(t *testing.T) {
	f := startRunner(t)
	f.passReady(t, "asked")
	const marker = "QUESTION-MARKER-5b1c which namespace?"
	f.runs.set("question", marker, false)
	s := f.byHand(t, "asked-pass", "asked")
	if s.Status.Phase != v1alpha1.RunCompleted || strings.Join(agentLine(s), "|") != passQuestionAsked {
		t.Fatalf("survey %+v, agent layer %v", s.Status.RunStatus, agentLine(s))
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "QUESTION-MARKER") {
		t.Errorf("the question reached the survey: %s", raw)
	}
}

// timedOutPass says whether the agent layer holds one line, an unfinished
// pass's ended by its deadline, saying what the follow saw.
func timedOutPass(lines []string) bool {
	return len(lines) == 1 && strings.HasPrefix(lines[0], passNotFinished+": ")
}
