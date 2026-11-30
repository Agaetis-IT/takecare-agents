// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"


	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	mecanoagent "github.com/agaetis-it/takecare-agents/internal/mecano"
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
