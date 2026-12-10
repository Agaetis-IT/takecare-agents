// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// lagGate reports the previous rendering for its first lag reads, or
// fails them with err, then the current one.
type lagGate struct {
	lag   int
	err   error
	reads int
}

func (g *lagGate) AgentCurrent(context.Context, string, string) (engine.Readiness, error) {
	g.reads++
	if g.reads <= g.lag {
		return engine.Readiness{Reason: "AgentGenerationPending"}, g.err
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady"}, nil
}

// The wait ends as soon as the engine runs the agent's current rendering;
// it gives up at its own bound or at the run's deadline, whichever comes
// first, naming the last reason read; a nil gate checks nothing.
func TestAgentAwait(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	broken := errors.New("connection refused")
	for _, tc := range []struct {
		name     string
		gate     *lagGate
		wait     time.Duration
		deadline time.Duration
		err      string
		reads    int
		waited   time.Duration
	}{
		{name: "current at once", gate: &lagGate{}, deadline: time.Hour, reads: 1},
		{name: "catches up", gate: &lagGate{lag: 3}, deadline: time.Hour, reads: 4, waited: 3 * time.Second},
		{name: "never current, own bound", gate: &lagGate{lag: 1 << 20}, wait: 10 * time.Second, deadline: time.Hour,
			err: "the engine does not run the agent's current rendering: AgentGenerationPending", reads: 11, waited: 10 * time.Second},
		{name: "never current, deadline first", gate: &lagGate{lag: 1 << 20}, wait: time.Hour, deadline: 5 * time.Second,
			err: "AgentGenerationPending", reads: 6, waited: 5 * time.Second},
		{name: "unreadable", gate: &lagGate{lag: 1 << 20, err: broken}, wait: 2 * time.Second, deadline: time.Hour,
			err: "connection refused", reads: 3, waited: 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &stepClock{now: start}
			a := AgentAwait{Gate: tc.gate, Wait: tc.wait, Interval: time.Second, Clock: clock}
			err := a.Await(context.Background(), "kagent", "agent", start.Add(tc.deadline))
			switch {
			case tc.err == "" && err != nil:
				t.Fatalf("error %v, want none", err)
			case tc.err != "" && (!errors.Is(err, ErrAgentNotCurrent) || !strings.Contains(err.Error(), tc.err)):
				t.Fatalf("error %v, want ErrAgentNotCurrent with %q", err, tc.err)
			}
			if tc.gate.err != nil && !errors.Is(err, tc.gate.err) {
				t.Errorf("error %v does not wrap the read's", err)
			}
			if waited := clock.Now().Sub(start); tc.gate.reads != tc.reads || waited != tc.waited {
				t.Errorf("%d reads over %s, want %d over %s", tc.gate.reads, waited, tc.reads, tc.waited)
			}
		})
	}
	if err := (AgentAwait{}).Await(context.Background(), "kagent", "agent", start); err != nil {
		t.Errorf("a nil gate: %v", err)
	}
}

// A context that ends during the wait ends it with the context's error.
func TestAgentAwaitCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := AgentAwait{Gate: &lagGate{lag: 1 << 20}, Interval: time.Hour}
	if err := a.Await(ctx, "kagent", "agent", time.Now().Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
}
