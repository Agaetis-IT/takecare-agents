// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
	"github.com/agaetis-it/takecare-agents/internal/runs"
)

// argRepository is propose_change's repository argument.
const argRepository = "repository"

// fakeGate is the engine's view of the agent's rendering: lagging for
// the first lag reads, then current; sends counts the runs started while
// it still lagged.
type fakeGate struct {
	mu    sync.Mutex
	lag   int
	reads int
	runs  *fakeRuns
	early int
}

func (g *fakeGate) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if g.reads <= g.lag {
		if n, _, _ := g.runs.seen(); n > 0 {
			g.early = n
		}
		return engine.Readiness{Reason: "AgentGenerationPending"}, nil
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady"}, nil
}

func (g *fakeGate) seen() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reads, g.early
}

// A maintenance is sent only once the engine runs the agent's current
// rendering: right after a level change, kagent reports the old rendering
// Ready while the old pod is still on its way out. A gate that catches up
// lets it run; one that never does ends it Failed, sent nowhere, with a
// blind spot naming the agent, never "did not finish".
func TestRunnerWaitsForTheAgentsRendering(t *testing.T) {
	agent := mecanoagent.AgentName(unitMecano(v1alpha1.LevelApprentice, nil))
	for _, tc := range []struct {
		name  string
		lag   int
		phase v1alpha1.RunPhase
		sends int
	}{
		{name: "catches up", lag: 3, phase: v1alpha1.RunCompleted, sends: 1},
		{name: "never current", lag: 1 << 20, phase: v1alpha1.RunFailed, sends: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
			gate := &fakeGate{lag: tc.lag, runs: f.runs}
			f.w.Agents, f.w.AgentWait = gate, 300*time.Millisecond
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			starts, _, _ := f.runs.seen()
			reads, early := gate.seen()
			if st.Phase != tc.phase || starts != tc.sends || early != 0 {
				t.Fatalf("phase %s (%s), %d sends (%d while the agent lagged), want %s and %d", st.Phase, st.Reason, starts, early, tc.phase, tc.sends)
			}
			if reads <= min(tc.lag, 2) {
				t.Errorf("the gate was read %d times", reads)
			}
			if tc.phase != v1alpha1.RunFailed {
				return
			}
			spot := v1alpha1.NotSeen{Ref: agent, Reason: spotAgentNotCurrent}
			if st.Reason != failAgentNotCurrent || !slices.Contains(st.BlindSpots, spot) {
				t.Errorf("reason %q, blind spots %+v; want %q and %+v", st.Reason, st.BlindSpots, failAgentNotCurrent, spot)
			}
		})
	}
}

// A send that gets no task (the old pod of a rollout still routed to) is
// made once more after a bounded wait; a second one without a task ends
// the maintenance with its own reason and a blind spot, never "did not
// finish".
func TestRunnerSendsOnceMoreWithoutATask(t *testing.T) {
	agent := mecanoagent.AgentName(unitMecano(v1alpha1.LevelApprentice, nil))
	for _, tc := range []struct {
		name   string
		noTask int
		phase  v1alpha1.RunPhase
	}{
		{name: "second send takes", noTask: 1, phase: v1alpha1.RunCompleted},
		{name: "no task twice", noTask: 5, phase: v1alpha1.RunFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
			f.runs.noTask = tc.noTask
			f.w.SendRetryWait = 30 * time.Millisecond
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			if starts, _, _ := f.runs.seen(); st.Phase != tc.phase || starts != 2 {
				t.Fatalf("phase %s (%s) after %d sends, want %s after 2", st.Phase, st.Reason, starts, tc.phase)
			}
			if tc.phase == v1alpha1.RunCompleted {
				if st.Engine == nil || st.Engine.TaskID != "t-2" {
					t.Errorf("engine %+v, want task t-2", st.Engine)
				}
				return
			}
			spot := v1alpha1.NotSeen{Ref: agent, Reason: spotNoTask}
			if st.Reason != failNoTask || !slices.Contains(st.BlindSpots, spot) {
				t.Errorf("reason %q, blind spots %+v; want %q and %+v", st.Reason, st.BlindSpots, failNoTask, spot)
			}
		})
	}
}

// A send that got no answer may still have opened a task: the runner
// looks it up by the send's context and follows it, never sending again
// while the engine holds it; a lookup that fails ends the maintenance
// with its own reason and a blind spot, sent once only.
func TestRunnerLooksUpATaskBeforeSendingAgain(t *testing.T) {
	agent := mecanoagent.AgentName(unitMecano(v1alpha1.LevelApprentice, nil))
	for _, tc := range []struct {
		name       string
		notSent    int
		lostAnswer int
		noTask     int
		findErr    error
		phase      v1alpha1.RunPhase
		sends      int
		task       string
		reason     string
		spot       string
	}{
		{name: "task taken, answer lost", lostAnswer: 1, phase: v1alpha1.RunCompleted, sends: 1, task: "t-1"},
		{name: "lookup fails", lostAnswer: 1, findErr: errors.New("the read of the task failed (500)"), phase: v1alpha1.RunFailed, sends: 1, reason: failSendUnknown, spot: spotSendUnknown},
		{name: "no task, then lost answer", noTask: 1, lostAnswer: 1, phase: v1alpha1.RunCompleted, sends: 2, task: "t-2"},
		{name: "no task twice", noTask: 5, phase: v1alpha1.RunFailed, sends: 2, reason: failNoTask, spot: spotNoTask},
		// Refused at connect right after the agent rolls (spec 12 §9): the
		// Mécano does not send it again, it looks it up through the same
		// refused path, and ends Failed with its blind spot.
		{name: "refused at connect", notSent: 5, findErr: errors.New("dial tcp 10.43.0.1:8080: connect: connection refused"), phase: v1alpha1.RunFailed, sends: 1, reason: failSendUnknown, spot: spotSendUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
			f.runs.notSent, f.runs.lostAnswer, f.runs.noTask, f.runs.findErr = tc.notSent, tc.lostAnswer, tc.noTask, tc.findErr
			f.w.SendRetryWait = 30 * time.Millisecond
			f.start(t, mt)
			st := f.wait(t, mtName, "ended", isEnded).Status
			starts, polled, _ := f.runs.seen()
			if st.Phase != tc.phase || starts != tc.sends {
				t.Fatalf("phase %s (%s) after %d sends, want %s after %d", st.Phase, st.Reason, starts, tc.phase, tc.sends)
			}
			f.runs.mu.Lock()
			contexts, finds := slices.Clone(f.runs.contexts), f.runs.finds
			f.runs.mu.Unlock()
			if finds != tc.sends {
				t.Errorf("%d lookups after %d sends without an answer", finds, tc.sends)
			}
			if slices.Contains(contexts, "") || len(slices.Compact(slices.Sorted(slices.Values(contexts)))) != len(contexts) {
				t.Errorf("contexts %q: each send needs one of its own", contexts)
			}
			if tc.task != "" {
				if st.Engine == nil || st.Engine.TaskID != tc.task || !slices.Contains(polled, tc.task) {
					t.Errorf("engine %+v, polled %q: want task %s recorded and followed", st.Engine, polled, tc.task)
				}
				return
			}
			want := v1alpha1.NotSeen{Ref: agent, Reason: tc.spot}
			if st.Reason != tc.reason || !slices.Contains(st.BlindSpots, want) {
				t.Errorf("reason %q, blind spots %+v; want %q and %+v", st.Reason, st.BlindSpots, tc.reason, want)
			}
		})
	}
}

// jumpClock is the wall clock moved forward by every wait, which it
// does not spend: a test reaches a deadline in the runner's time without
// waiting for it, while the collector keeps its real time.
type jumpClock struct {
	mu     sync.Mutex
	offset time.Duration
	waits  []time.Duration
}

func (c *jumpClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *jumpClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
	c.waits = append(c.waits, d)
	ch := make(chan time.Time, 1)
	ch <- time.Now().Add(c.offset)
	return ch
}

func (c *jumpClock) seen() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.waits)
}

// The send is never made again once the engine's deadline passed: the
// lookup still runs, the second send does not. The deadline passes on the
// runner's clock, never on the runner's speed: the maintenance keeps its
// default timeout, so the collector has its real half of it.
func TestRunnerSendsNoMoreAfterTheDeadline(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	m := unitMecano(v1alpha1.LevelApprentice, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m, mt)
	f.runs.noTask = 5
	clock := &jumpClock{}
	f.w.Clock, f.w.Now = clock, clock.Now
	f.w.SendRetryWait = time.Hour // past the deadline: the wait ends there
	f.start(t, mt)
	st := f.wait(t, mtName, "ended", isEnded).Status
	if starts, _, _ := f.runs.seen(); st.Phase != v1alpha1.RunFailed || starts != 1 || st.Reason != failNoTask {
		t.Fatalf("phase %s (%s) after %d sends, want Failed (%s) after 1", st.Phase, st.Reason, starts, failNoTask)
	}
	f.runs.mu.Lock()
	finds := f.runs.finds
	f.runs.mu.Unlock()
	engineShare := time.Duration(float64(defaultTimeout) * runs.EngineShare)
	if waits := clock.seen(); finds != 1 || len(waits) != 1 || waits[0] <= 0 || waits[0] > engineShare {
		t.Errorf("%d lookups after waits %v; want 1 after one wait ending at the deadline (at most %s)", finds, waits, engineShare)
	}
}

// The Mécano gets a warning event when a propose refusal's reason
// changes from its previous completed maintenance (spec 12 §6.3.3), once
// per change, naming the code and no repository. Refusals count by
// repository and reason: a repository may carry two, and their order is
// no change.
func TestRunnerWarnsOnARefusalChange(t *testing.T) {
	const (
		unprotected = "DefaultBranchUnprotected"
		unknown     = "ProtectionUnknown"
		ciUnknown   = "CIConfigUnknown"
		noDraft     = "DraftUnavailable"
	)
	refused := func(codes ...string) []engine.ToolCall {
		calls := make([]engine.ToolCall, 0, len(codes))
		for _, code := range codes {
			calls = append(calls, engine.ToolCall{Name: mecanoagent.ProposeTool, Arguments: map[string]string{argRepository: repoDeploy}, Text: code + ": refused", IsError: true})
		}
		return calls
	}
	// spotsOf keeps the order given: a record written in another order
	// than the runner's sort holds the same refusals.
	spotsOf := func(codes ...string) []v1alpha1.NotSeen {
		return mecanoagent.Refusals(refused(codes...), []string{repoDeploy}, "")
	}
	m := unitMecano(v1alpha1.LevelPractitioner, practitionerSlots)
	for _, tc := range []struct {
		name   string
		before []v1alpha1.NotSeen
		now    []string
		event  string
	}{
		{name: "first refusal", now: []string{unprotected}, event: unprotected},
		{name: "reason changed", before: spotsOf(unknown), now: []string{unprotected}, event: unprotected},
		{name: "same reason", before: spotsOf(unprotected), now: []string{unprotected}},
		{name: "no refusal now", before: spotsOf(unprotected)},
		{name: "two reasons, one changes", before: spotsOf(ciUnknown, unknown), now: []string{noDraft, unknown}, event: noDraft},
		{name: "two reasons, another order", before: spotsOf(unknown, ciUnknown), now: []string{ciUnknown, unknown}},
		{name: "one of two reasons clears", before: spotsOf(ciUnknown, unknown), now: []string{unknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := unitMaintenance("maintenance-previous", v1alpha1.RunCompleted, func(o *v1alpha1.TakeCareMaintenance) {
				done := metav1.NewTime(unitStart)
				o.Status.CompletedAt, o.Status.BlindSpots = &done, tc.before
			})
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m.DeepCopy(), prev, mt, readyProposeConnector(nil), enforcedPolicy(RoleOf(m), repoDeploy))
			f.runs.calls = refused(tc.now...)
			f.start(t, mt)
			if st := f.wait(t, mtName, "ended", isEnded).Status; st.Phase != v1alpha1.RunCompleted {
				t.Fatalf("phase %s (%s)", st.Phase, st.Reason)
			}
			// The event follows the outcome's write: read once the run is over.
			eventually(t, "the run over", func() (bool, string) {
				return !f.w.Holds(client.ObjectKeyFromObject(mt)), "held"
			})
			var warnings []string
			for len(f.rec.Events) > 0 {
				if e := <-f.rec.Events; strings.Contains(e, ReasonProposeRefusalChanged) {
					warnings = append(warnings, e)
				}
			}
			if (tc.event != "") != (len(warnings) == 1) || len(warnings) > 1 {
				t.Fatalf("events %q, want one: %v", warnings, tc.event != "")
			}
			if tc.event == "" {
				return
			}
			if w := warnings[0]; !strings.Contains(w, "now "+tc.event+";") || strings.Contains(w, repoDeploy) || !strings.HasPrefix(w, "Warning") {
				t.Errorf("event %q: want a warning naming %s alone and no repository", w, tc.event)
			}
		})
	}
}

// Each send's context is written to the maintenance before the send, so
// that an operator restarted before its answer looks that send's task up
// before any new send (spec 12 §9): found, it is followed and the agent
// is not sent the maintenance again; unknown, the maintenance ends Failed
// with its reason and blind spot, never a second send; none, it is sent
// anew, in a context of its own.
func TestRunnerResumesASendWithoutItsTask(t *testing.T) {
	const old = "0f3c2a7e-5b1d-4c8e-9a6f-2d4b8e1c7a90"
	agent := mecanoagent.AgentName(unitMecano(v1alpha1.LevelApprentice, nil))
	for _, tc := range []struct {
		name    string
		task    string
		findErr error
		phase   v1alpha1.RunPhase
		sends   int
		reason  string
	}{
		{name: "the engine took it", task: "t-old", phase: v1alpha1.RunCompleted},
		{name: "the lookup fails", findErr: errors.New("the read of the task failed (500)"), phase: v1alpha1.RunFailed, reason: failSendUnknown},
		{name: "the engine holds none", phase: v1alpha1.RunCompleted, sends: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
			mt := unitMaintenance(mtName, v1alpha1.RunRunning, func(mt *v1alpha1.TakeCareMaintenance) {
				mt.Status.StartedAt, mt.Status.Attempts, mt.Status.SendContextID = &started, 1, old
			})
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
			f.runs.findErr = tc.findErr
			if tc.task != "" {
				f.runs.tasks = map[string]string{old: tc.task}
			}
			f.start(t)
			st := f.wait(t, mtName, "ended", isEnded).Status
			starts, polled, _ := f.runs.seen()
			f.runs.mu.Lock()
			finds, contexts := f.runs.finds, slices.Clone(f.runs.contexts)
			f.runs.mu.Unlock()
			if st.Phase != tc.phase || starts != tc.sends || finds != 1 || slices.Contains(contexts, old) {
				t.Fatalf("phase %s (%s), %d sends in contexts %q, %d lookups; want %s, %d sends, one lookup", st.Phase, st.Reason, starts, contexts, finds, tc.phase, tc.sends)
			}
			if !st.StartedAt.Equal(&started) || st.Attempts != 2 {
				t.Errorf("start %v, attempts %d: want the first start kept", st.StartedAt, st.Attempts)
			}
			switch {
			case tc.task != "":
				if st.Engine == nil || st.Engine.TaskID != tc.task || !slices.Contains(polled, tc.task) {
					t.Errorf("engine %+v, polled %q: want %s recorded and followed", st.Engine, polled, tc.task)
				}
			case tc.reason != "":
				spot := v1alpha1.NotSeen{Ref: agent, Reason: spotSendUnknown}
				if st.Reason != tc.reason || !slices.Contains(st.BlindSpots, spot) {
					t.Errorf("reason %q, blind spots %+v; want %q and %+v", st.Reason, st.BlindSpots, tc.reason, spot)
				}
			default:
				if st.SendContextID != contexts[0] {
					t.Errorf("context recorded %q, want the new send's %q", st.SendContextID, contexts[0])
				}
			}
		})
	}
}

// A failed lookup of the resumed send, logged, is named by its class.
func TestAResumedSendsErrorHoldsNoEngineText(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunRunning, func(mt *v1alpha1.TakeCareMaintenance) { mt.Status.SendContextID = "context" })
	w := &Runner{Runs: &fakeRuns{findErr: errors.New("the engine's text")}}
	_, _, err := w.resumeSend(t.Context(), mt, engine.Run{}, nil)
	if !errors.Is(err, errSendUnknown) || strings.Contains(err.Error(), "the engine's text") || !strings.Contains(err.Error(), "the read of the task failed (other)") {
		t.Errorf("error %v", err)
	}
	// Found and not recorded: the task's ID is not repeated.
	w.Runs = &fakeRuns{tasks: map[string]string{"context": "the engine's text"}}
	_, _, err = w.resumeSend(t.Context(), mt, engine.Run{}, func(context.Context, string) error { return errNotRunning })
	if !errors.Is(err, errNotRunning) || err.Error() != "record the task: "+errNotRunning.Error() {
		t.Errorf("error %v", err)
	}
}

// The context is in the maintenance's status before the engine sees the
// send: a restart at any point after it finds the send.
func TestRunnerRecordsTheContextBeforeTheSend(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, unitMecano(v1alpha1.LevelApprentice, nil), mt)
	seen := make(chan string, 4)
	f.runs.onStart = func(run engine.Run) {
		var cur v1alpha1.TakeCareMaintenance
		if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(mt), &cur); err != nil {
			seen <- err.Error()
			return
		}
		if cur.Status.SendContextID != run.ContextID {
			seen <- "status " + cur.Status.SendContextID + ", send " + run.ContextID
			return
		}
		seen <- ""
	}
	f.start(t, mt)
	f.wait(t, mtName, "ended", isEnded)
	if got := <-seen; got != "" {
		t.Errorf("at the send: %s", got)
	}
}

// ProposeRuleUnproven is emitted once per change, as ProposeRefusalChanged
// is: not again while the Mécano's previous completed maintenance carried
// the same reason, again when the reason changed.
func TestRunnerWarnsOnceOnAnUnprovenRule(t *testing.T) {
	m := unitMecano(v1alpha1.LevelPractitioner, practitionerSlots)
	letThrough := fmt.Sprintf(proposeCanaryFailed, mcp.CanaryLetThrough)
	for _, tc := range []struct {
		name   string
		before []v1alpha1.NotSeen
		event  bool
	}{
		{name: "first time", event: true},
		{name: "same reason", before: []v1alpha1.NotSeen{{Ref: connPropose, Reason: proposeNotEnforced}}},
		{name: "reason changed", before: []v1alpha1.NotSeen{{Ref: connPropose, Reason: letThrough}}, event: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := unitMaintenance("maintenance-previous", v1alpha1.RunCompleted, func(o *v1alpha1.TakeCareMaintenance) {
				done := metav1.NewTime(unitStart)
				o.Status.CompletedAt, o.Status.BlindSpots = &done, tc.before
			})
			mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
			// No policy: the gateway does not enforce the rule.
			f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m.DeepCopy(), prev, mt, readyProposeConnector(nil))
			f.start(t, mt)
			if st := f.wait(t, mtName, "ended", isEnded).Status; st.Phase != v1alpha1.RunCompleted {
				t.Fatalf("phase %s (%s)", st.Phase, st.Reason)
			}
			var warnings []string
			for len(f.rec.Events) > 0 {
				if e := <-f.rec.Events; strings.Contains(e, ReasonProposeUnproven) {
					warnings = append(warnings, e)
				}
			}
			if tc.event != (len(warnings) == 1) || len(warnings) > 1 {
				t.Errorf("events %q, want one: %v", warnings, tc.event)
			}
		})
	}
}
