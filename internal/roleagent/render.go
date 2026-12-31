// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package roleagent

import (
	"context"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Apply applies a role agent's whole render in one pass: its template and
// its model configuration, in the order that rolls the agent once (ADR
// 0030, decision 8). A new agent gets its model configuration first, which
// it needs to exist; an agent already running gets its new template first
// and its model configuration right after: kagent rolls the Deployment on
// a changed model configuration too, and the other order would roll the
// old template once, without the sidecar the new base URL names. With the
// render already held, the model configuration is applied again and the
// tool servers of earlier renders still left are removed (serverPruner),
// and the agent's instructions, which the operator may not read, are
// applied again (instructionsEnsurer). An agent whose objects drifted
// from its render has no held render (RenderedHash): it is applied again
// at once, whatever runs; kagent rolls it only when that apply changes
// what it compiles. A caller that defers a render defers its model
// configuration with it. A new agent whose model configuration the
// operator's own admission policies refused is not written at that pass:
// the role reports the model configuration (EngineObjectDrifted), and the
// next pass tries again.
func Apply(ctx context.Context, agents engine.Agents, models engine.Models, desired engine.Agent, model engine.Model) error {
	current, err := agents.RenderedHash(ctx, desired)
	if err != nil {
		return err
	}
	if current == agents.Hash(desired) {
		if err := models.EnsureModel(ctx, model); err != nil {
			return err
		}
		if i, ok := agents.(instructionsEnsurer); ok {
			if err := i.EnsureInstructions(ctx, desired); err != nil {
				return err
			}
		}
		if p, ok := agents.(serverPruner); ok {
			return p.PruneServers(ctx, desired)
		}
		return nil
	}
	if current != "" {
		if err := agents.EnsureAgent(ctx, desired); err != nil {
			return err
		}
		return models.EnsureModel(ctx, model)
	}
	if err := models.EnsureModel(ctx, model); err != nil {
		return err
	}
	// A model configuration the operator's own admission policies refused
	// holds what the operator does not render: the agent, which needs it,
	// is not written on it at this pass, and the role reports it.
	if m, ok := models.(modelRefusals); ok && m.ModelRefused(model.Namespace, model.Name) {
		if r, ok := agents.(modelRefusalRecorder); ok {
			r.ModelRefused(desired, model)
		}
		return nil
	}
	return agents.EnsureAgent(ctx, desired)
}

// modelRefusals tells a model configuration whose last apply the
// operator's own admission policies refused
// (kagent0103.Models.ModelRefused).
type modelRefusals interface {
	ModelRefused(namespace, name string) bool
}

// modelRefusalRecorder records that refusal for the agent's readiness
// (kagent0103.Agents.ModelRefused).
type modelRefusalRecorder interface {
	ModelRefused(desired engine.Agent, model engine.Model)
}

// serverPruner finishes a render the engine already holds: it removes the
// tool servers of earlier renders that no agent names any more
// (kagent0103.Agents.PruneServers, issue #549).
type serverPruner interface {
	PruneServers(ctx context.Context, desired engine.Agent) error
}

// instructionsEnsurer applies the instructions of a render the engine
// already holds (kagent0103.Agents.EnsureInstructions).
type instructionsEnsurer interface {
	EnsureInstructions(ctx context.Context, desired engine.Agent) error
}

// currentAgents is the engine's verdict on an agent at its latest
// rendering (kagent0103.Agents.AgentCurrent).
type currentAgents interface {
	AgentCurrent(ctx context.Context, namespace, name string) (engine.Readiness, error)
}

// CurrentReady says whether the engine holds desired's render, has
// reconciled it, calls the agent Ready and has replaced its old pod: for
// a render carrying the sidecar, the proof that the sidecar serves, after
// which the agent's Bib policies are applied (ADR 0030, decision 8).
func CurrentReady(ctx context.Context, agents engine.Agents, desired engine.Agent) (bool, error) {
	readiness, err := current(ctx, agents, desired)
	return readiness.Ready, err
}

// current is the engine's verdict on desired's render (CurrentReady).
func current(ctx context.Context, agents engine.Agents, desired engine.Agent) (engine.Readiness, error) {
	held, err := agents.RenderedHash(ctx, desired)
	if err != nil || held != agents.Hash(desired) {
		return engine.Readiness{}, err
	}
	if c, ok := agents.(currentAgents); ok {
		return c.AgentCurrent(ctx, desired.Namespace, desired.Name)
	}
	return agents.AgentReadiness(ctx, desired.Namespace, desired.Name)
}

// Declare declares the Bib of a role's agent on its routes (spec 16
// §17.1): each route's policy, first applied once the agent is Ready at
// desired's render (CurrentReady), then at every call; and their state,
// for the role's EngineReady (BibState.CarryEngineReady). A pending Bib
// whose agent the operator may not read says so.
func (b *Bib) Declare(ctx context.Context, c client.Client, agents engine.Agents, role routes.Role, desired engine.Agent, rs []Route) (BibState, error) {
	readiness, err := current(ctx, agents, desired)
	if err != nil {
		return BibState{}, err
	}
	state, err := b.Policies(ctx, c, role, rs, readiness.Ready)
	if err == nil && !state.InForce && !state.Rejected && readiness.Reason == engine.ReasonAgentUnreadable {
		state.Message = readiness.Message
	}
	return state, err
}

// requeuePending is how soon a role looks again while its Bib is pending,
// or its model configuration refused.
const requeuePending = 10 * time.Second

// Requeue is when a role looks again, given its EngineReady's reason: wait
// (zero for never), and at most requeuePending while its Bib is pending.
// Nothing else wakes the role as its agent's rollout ends: the engine's
// Agent stays Ready through it.
func Requeue(engineReason string, wait time.Duration) time.Duration {
	if engineReason != v1alpha1.ReasonBibPending || (wait > 0 && wait < requeuePending) {
		return wait
	}
	return requeuePending
}

// RequeueModel is when a role looks again, given its model configuration's
// readiness: wait (zero for never), and at most requeuePending while the
// operator's own admission policies refuse that write. Nothing else wakes
// a role whose agent is Ready once they admit it: at an upgrade, the
// operator may write before the new release's policies are in force.
func RequeueModel(model engine.Readiness, wait time.Duration) time.Duration {
	if model.Reason != engine.ReasonObjectDrifted || (wait > 0 && wait < requeuePending) {
		return wait
	}
	return requeuePending
}

// WatchKeys wakes every resource of a role (all) when the cluster's
// issuer or keys change (bib.Reader.Subscribe), so that its policies are
// rendered again; no channel adds no watch.
func WatchKeys(b *builder.Builder, events <-chan event.TypedGenericEvent[struct{}], all func(context.Context) []reconcile.Request) *builder.Builder {
	if events == nil {
		return b
	}
	return b.WatchesRawSource(source.TypedChannel(events, handler.TypedEnqueueRequestsFromMapFunc(
		func(ctx context.Context, _ struct{}) []reconcile.Request { return all(ctx) })))
}

// AgentSubject is the Bib subject of a role's agent: the ServiceAccount
// kagent creates for its Agent, named after it, in the engine namespace.
func AgentSubject(desired engine.Agent) string { return bib.Subject(desired.Namespace, desired.Name) }
