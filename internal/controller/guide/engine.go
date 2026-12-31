// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/rope"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// EngineReady reasons.
const (
	// ReasonAgentNoTool: no connector gives the agent a tool.
	ReasonAgentNoTool = "NoTool"
	// ReasonRenderPending: a new rendering of the agent waits for the
	// Guide's turns in flight to end.
	ReasonRenderPending = "RenderPending"
)

// renderAgent writes the Guide's model configuration and its agent in the
// engine, its routes being rendered (spec 16 §10). The agent is rendered
// at the level the Guide works at, for the modes its Rope serves. A new
// rendering waits while a turn of the Guide is in flight (hold).
func (r *Reconciler) renderAgent(ctx context.Context, g *v1alpha1.TakeCareGuide, p *v1alpha1.TakeCarePlatform, role routes.Role, b binding, model string, st *status) (time.Duration, error) {
	switch {
	case model == "":
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: the Guide's model is not resolved")
		return 0, r.removeEngine(ctx, g)
	case len(b.routes) == 0:
		st.set(v1alpha1.ConditionEngineReady, false, ReasonAgentNoTool, "no connector gives the agent a tool")
		return 0, r.removeEngine(ctx, g)
	}
	name := guideagent.AgentName(g)
	sidecar, base, err := r.Bib.Render(p.Status.GatewayURL)
	if err != nil {
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: "+err.Error())
		return requeueNotReady, nil
	}
	// The model configuration is applied with the agent's render, never
	// ahead of it: its base URL names the sidecar (ADR 0030, decision 8).
	modelConfig := roleagent.ModelConfigAt(p, role, model, name, r.EngineNamespace, guideagent.OwnerLabels(g), base)
	servers := make([]engine.ToolServer, 0, len(b.routes))
	bibRoutes := []string{routes.ModelRouteName(role, model)}
	for _, m := range b.routes {
		servers = append(servers, engine.ToolServer{Connector: m.Connector, URL: base + routes.MCPPath(role, m.Connector), Tools: m.Tools})
		bibRoutes = append(bibRoutes, routes.MCPRouteName(role, m.Connector))
	}
	slices.SortFunc(servers, func(x, y engine.ToolServer) int { return strings.Compare(x.Connector, y.Connector) })
	desired, err := guideagent.Agent{
		Guide: g, Level: st.level, EngineNamespace: r.EngineNamespace, Model: name, Tools: servers, Types: b.types,
		BlindSpots: b.spots, CaptureContent: p.Spec.Observability.CaptureContent,
	}.Render()
	if err != nil {
		return 0, err
	}
	desired.Sidecar = sidecar
	wait, err := r.apply(ctx, g, desired, modelConfig, st)
	if err != nil {
		return 0, err
	}
	readiness, err := r.Models.ModelReadiness(ctx, r.EngineNamespace, name)
	if err != nil {
		return 0, err
	}
	if !readiness.Ready {
		st.set(v1alpha1.ConditionModelResolved, false, readiness.Reason, fmt.Sprintf("model %s: the engine's configuration %s: %s", model, name, readiness.Message))
		wait = roleagent.RequeueModel(readiness, wait)
	}
	if r.Bib != nil {
		// The Guide's model and MCP routes are its agent's alone: the
		// operator calls none of them; its A2A route is the operator's
		// alone (ADR 0030, decision 5).
		rs := append(roleagent.Routes(bibRoutes, roleagent.AgentSubject(desired)), r.Bib.A2A(role))
		state, err := r.Bib.Declare(ctx, r.Client, r.Engine, role, desired, rs)
		if err != nil {
			return 0, err
		}
		state.CarryEngineReady(st.isTrue(v1alpha1.ConditionEngineReady), st.reason(v1alpha1.ConditionEngineReady), st.set)
		wait = roleagent.Requeue(st.reason(v1alpha1.ConditionEngineReady), wait)
	}
	return wait, nil
}

// apply applies the agent's render, held while a turn is in flight
// (hold), and reads the agent's readiness; it returns when to look again.
func (r *Reconciler) apply(ctx context.Context, g *v1alpha1.TakeCareGuide, desired engine.Agent, model engine.Model, st *status) (time.Duration, error) {
	if wait, err := r.hold(ctx, g, desired, st); err != nil || wait > 0 {
		return wait, err
	}
	if err := roleagent.Apply(ctx, r.Engine, r.Models, desired, model); err != nil {
		return 0, err
	}
	agent, err := r.Engine.AgentReadiness(ctx, r.EngineNamespace, desired.Name)
	if err != nil {
		return 0, err
	}
	if !agent.Ready {
		st.set(v1alpha1.ConditionEngineReady, false, agent.Reason, agent.Message)
		return requeueNotReady, nil
	}
	st.set(v1alpha1.ConditionEngineReady, true, ReasonReady, "the agent "+desired.Name+" is ready in the engine")
	return 0, nil
}

// hold says how long a new rendering of the agent must wait: the engine
// holds another rendering and a turn of the Guide is Queued or Running
// before its deadline. kagent 0.10.7 rolls the agent's Deployment on any
// change of its rendering, and the old pod takes the turn's task with it
// (spec 11 §9, spec 16 §10). EngineReady stays True with RenderPending
// naming the turn and the deadline; the reconcile looks again at the
// deadline, and the turn's end wakes it sooner. Zero means apply now.
func (r *Reconciler) hold(ctx context.Context, g *v1alpha1.TakeCareGuide, desired engine.Agent, st *status) (time.Duration, error) {
	current, err := r.Engine.RenderedHash(ctx, desired)
	if err != nil {
		return 0, err
	}
	if current == "" || current == r.Engine.Hash(desired) {
		return 0, nil
	}
	turn, until, err := r.inFlightUntil(ctx, g)
	if err != nil {
		return 0, err
	}
	if turn == "" || !st.now.Before(until) {
		return 0, nil
	}
	st.set(v1alpha1.ConditionEngineReady, true, ReasonRenderPending, fmt.Sprintf(
		"a new rendering of the agent waits for turn %s to end, at most until %s (its timeout); the gateway's policies already apply it",
		turn, until.UTC().Format(time.RFC3339)))
	return until.Sub(st.now) + time.Second, nil
}

// inFlightUntil returns the Guide's turn in flight, Queued or Running,
// that ends last and its deadline: its start, or its creation while it
// waits, plus the Guide's timeout. None when no turn is in flight.
func (r *Reconciler) inFlightUntil(ctx context.Context, g *v1alpha1.TakeCareGuide) (string, time.Time, error) {
	var list v1alpha1.TakeCareConversationList
	if err := r.List(ctx, &list, client.InNamespace(g.Namespace), client.MatchingLabels{rope.GuideLabel: g.Name}); err != nil {
		return "", time.Time{}, fmt.Errorf("list the conversations of %s: %w", g.Name, err)
	}
	timeout := time.Duration(g.Spec.Rope.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	var name string
	var until time.Time
	for i := range list.Items {
		c := &list.Items[i]
		if c.Spec.Guide != g.Name || (c.Status.Phase != v1alpha1.RunQueued && c.Status.Phase != v1alpha1.RunRunning) {
			continue
		}
		start := c.CreationTimestamp.Time
		if c.Status.StartedAt != nil {
			start = c.Status.StartedAt.Time
		}
		if end := start.Add(timeout); end.After(until) {
			name, until = c.Name, end
		}
	}
	return name, until, nil
}

// removeEngine deletes the Guide's agent and model configuration.
func (r *Reconciler) removeEngine(ctx context.Context, g *v1alpha1.TakeCareGuide) error {
	name := guideagent.AgentName(g)
	if err := r.Engine.DeleteAgent(ctx, r.EngineNamespace, name); err != nil {
		return err
	}
	return r.Models.DeleteModel(ctx, r.EngineNamespace, name)
}
