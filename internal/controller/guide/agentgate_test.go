// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/rope"
)

// lagGate is the engine's view of the agent's rendering: lagging for the
// first lag reads, then current; early counts the runs started while it
// still lagged.
type lagGate struct {
	mu     sync.Mutex
	lag    int
	reads  int
	engine *turnEngine
	early  int
}

func (g *lagGate) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if g.reads <= g.lag {
		g.engine.mu.Lock()
		g.early += len(g.engine.asked)
		g.engine.mu.Unlock()
		return engine.Readiness{Reason: "AgentGenerationPending"}, nil
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady"}, nil
}

// A turn is sent only once the engine runs the agent's current rendering:
// right after a level change or an equipping, kagent reports the old
// rendering Ready while the old pod is still on its way out. A gate that
// catches up lets the turn run; one that never does ends it not ready,
// sent nowhere, its usage that of a turn that never ran.
func TestRunnerWaitsForTheAgentsRendering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lag    int
		phase  v1alpha1.RunPhase
		reason string
		runs   int
	}{
		{name: "catches up", lag: 3, phase: v1alpha1.RunCompleted, runs: 1},
		{name: "never current", lag: 1 << 20, phase: v1alpha1.RunFailed, reason: rope.PhraseNotReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunner(t, engine.Result{Outcome: engine.OutcomeCompleted, Text: "Restart it."}, readyGuide(), queuedTurn("guide-platform-00000009", "q"))
			gate := &lagGate{lag: tc.lag, engine: f.engine}
			f.runner.Agents, f.runner.AgentWait = gate, 100*time.Millisecond
			c := f.run(t, "guide-platform-00000009")
			if c.Status.Phase != tc.phase || c.Status.Reason != tc.reason || len(f.engine.asked) != tc.runs || gate.early != 0 {
				t.Fatalf("phase %s (%q), %d runs (%d while the agent lagged), want %s (%q) and %d",
					c.Status.Phase, c.Status.Reason, len(f.engine.asked), gate.early, tc.phase, tc.reason, tc.runs)
			}
			if gate.reads <= min(tc.lag, 2) {
				t.Errorf("the gate was read %d times", gate.reads)
			}
			if tc.phase != v1alpha1.RunFailed {
				return
			}
			if cond := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionUsageAttributed); cond == nil || cond.Message != usageNotRun {
				t.Errorf("UsageAttributed %+v, want %q", cond, usageNotRun)
			}
		})
	}
}
