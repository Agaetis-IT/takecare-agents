// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// AgentGate says whether the engine runs the agent's current rendering:
// the engine has reconciled its latest generation, calls it Ready and has
// finished its rollout (kagent0103.Agents.AgentCurrent).
type AgentGate interface {
	AgentCurrent(ctx context.Context, namespace, name string) (engine.Readiness, error)
}

// DefaultAgentWait bounds the wait for the agent's current rendering
// before a send: the engine rolls the agent's Deployment on a new
// rendering (a level change, an equipping), and until the new pod runs,
// the old one, on its way out, still reports Ready. An upgrade rolls every
// agent at once and pulls the sidecar's image: about two and a half
// minutes measured on k3d, so twice that.
const DefaultAgentWait = 5 * time.Minute

// ErrAgentNotCurrent is why a run was not sent: the engine did not run the
// agent's current rendering within the wait.
var ErrAgentNotCurrent = errors.New("the engine does not run the agent's current rendering")

// AgentAwait waits, before a send, until the engine runs the agent's
// current rendering. A nil Gate checks nothing.
type AgentAwait struct {
	Gate AgentGate
	// Wait bounds the wait (DefaultAgentWait when zero); Interval is the
	// time between two reads (DefaultInterval when zero); Clock is
	// WallClock when nil.
	Wait     time.Duration
	Interval time.Duration
	Clock    Clock
}

// Await waits until the engine runs the agent's current rendering, at most
// Wait and never past deadline: ErrAgentNotCurrent, wrapped with the last
// reason read, when it does not in time; ctx's error when it ends first.
func (a AgentAwait) Await(ctx context.Context, namespace, agent string, deadline time.Time) error {
	if a.Gate == nil {
		return nil
	}
	clock := a.Clock
	if clock == nil {
		clock = WallClock
	}
	wait := a.Wait
	if wait <= 0 {
		wait = DefaultAgentWait
	}
	interval := a.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	limit := clock.Now().Add(wait)
	if deadline.Before(limit) {
		limit = deadline
	}
	for {
		r, err := a.Gate.AgentCurrent(ctx, namespace, agent)
		if err == nil && r.Ready {
			return nil
		}
		left := limit.Sub(clock.Now())
		if left <= 0 {
			if err != nil {
				return fmt.Errorf("%w: %w", ErrAgentNotCurrent, err)
			}
			return fmt.Errorf("%w: %s", ErrAgentNotCurrent, r.Reason)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-clock.After(min(interval, left)):
		}
	}
}
