// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// EngineReady reasons.
const (
	// ReasonAgentNoTool: no bound connector gives the agent a tool.
	ReasonAgentNoTool = "NoTool"
	// ReasonTooManyToolServers: the bound connectors give the agent more
	// tool servers than the engine takes.
	ReasonTooManyToolServers = "TooManyToolServers"
	// ReasonRenderPending: a new rendering of the agent waits for a
	// running review to end.
	ReasonRenderPending = "RenderPending"
)

// maxToolServers is the most tool servers kagent 0.10.7 takes on an agent:
// its Agent CRD bounds spec.declarative.tools with maxItems 20. A Coach
// may bind up to 50 connectors to its agent; past the bound the engine
// would refuse the agent.
const maxToolServers = 20

// renderAgent writes the Coach's model configuration and its agent in the
// engine, its routes being rendered (spec 19 §9). It sets EngineReady, and
// ModelResolved False when the engine refuses the model configuration; it
// returns when to look again, zero for never.
func (r *Reconciler) renderAgent(ctx context.Context, c *v1alpha1.TakeCareCoach, p *v1alpha1.TakeCarePlatform, role routes.Role, b binding, model string, st *status) (time.Duration, error) {
	if model == "" {
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: the Coach's model is not resolved")
		return 0, r.removeEngine(ctx, c)
	}
	if len(b.routes) == 0 {
		st.set(v1alpha1.ConditionEngineReady, false, ReasonAgentNoTool, "no bound connector gives the agent a tool")
		return 0, r.removeEngine(ctx, c)
	}
	if n := len(b.routes); n > maxToolServers {
		st.set(v1alpha1.ConditionEngineReady, false, ReasonTooManyToolServers, fmt.Sprintf(
			"not rendered: the bound connectors give the agent %d tool servers, and the engine takes at most %d; bind fewer cluster, changes or knowledge connectors", n, maxToolServers))
		return 0, r.removeEngine(ctx, c)
	}
	name := coachagent.AgentName(c)
	sidecar, base, err := r.Bib.Render(p.Status.GatewayURL)
	if err != nil {
		st.set(v1alpha1.ConditionEngineReady, false, ReasonNotRendered, "not rendered: "+err.Error())
		return requeueNotReady, nil
	}
	// The model configuration is applied with the agent's render, never
	// ahead of it: its base URL names the sidecar (ADR 0030, decision 8).
	modelConfig := roleagent.ModelConfigAt(p, role, model, name, r.EngineNamespace, coachagent.OwnerLabels(c), base)
	servers := make([]engine.ToolServer, 0, len(b.routes))
	bibRoutes := []string{routes.ModelRouteName(role, model)}
	for _, m := range b.routes {
		servers = append(servers, engine.ToolServer{Connector: m.Connector, URL: base + routes.MCPPath(role, m.Connector), Tools: m.Tools})
		bibRoutes = append(bibRoutes, routes.MCPRouteName(role, m.Connector))
	}
	slices.SortFunc(servers, func(x, y engine.ToolServer) int { return strings.Compare(x.Connector, y.Connector) })
	desired, err := coachagent.Agent{
		Coach: c, EngineNamespace: r.EngineNamespace, Model: name, Tools: servers, Types: b.types,
		CaptureContent: p.Spec.Observability.CaptureContent,
	}.Render()
	if err != nil {
		return 0, err
	}
	desired.Sidecar = sidecar
	wait, err := r.apply(ctx, c, desired, modelConfig, st)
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
		state, err := r.Bib.Declare(ctx, r.Client, r.Engine, role, desired, bibRoutesOf(r.Bib, c, bibRoutes, roleagent.AgentSubject(desired), b.metricsRoute))
		if err != nil {
			return 0, err
		}
		state.CarryEngineReady(st.isTrue(v1alpha1.ConditionEngineReady), st.reason(v1alpha1.ConditionEngineReady), st.set)
		wait = roleagent.Requeue(st.reason(v1alpha1.ConditionEngineReady), wait)
	}
	return wait, nil
}

// apply applies the agent's render, held while a review runs (hold), and
// reads the agent's readiness; it returns when to look again.
func (r *Reconciler) apply(ctx context.Context, c *v1alpha1.TakeCareCoach, desired engine.Agent, model engine.Model, st *status) (time.Duration, error) {
	if wait, err := r.hold(ctx, c, desired, st); err != nil || wait > 0 {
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
// holds another rendering and a review of the Coach is Running before its
// deadline. kagent 0.10.7 rolls the agent's Deployment on any change of its
// rendering, and the old pod takes the review's task with it. EngineReady
// stays True with RenderPending naming the review and the deadline; the
// reconcile looks again at the deadline, and the review's end wakes it
// sooner. Zero means apply now.
func (r *Reconciler) hold(ctx context.Context, c *v1alpha1.TakeCareCoach, desired engine.Agent, st *status) (time.Duration, error) {
	current, err := r.Engine.RenderedHash(ctx, desired)
	if err != nil {
		return 0, err
	}
	if current == "" || current == r.Engine.Hash(desired) {
		return 0, nil
	}
	h, err := reviewsOf(ctx, r.Client, c)
	if err != nil {
		return 0, err
	}
	running, until := h.runningUntil(timeoutOf(c))
	if running == "" || !st.now.Before(until) {
		return 0, nil
	}
	if st.pendingSince = c.Status.RenderPendingSince; st.pendingSince == nil {
		st.pendingSince = &metav1.Time{Time: st.now}
	}
	st.set(v1alpha1.ConditionEngineReady, true, ReasonRenderPending, fmt.Sprintf(
		"a new rendering of the agent waits since %s for review %s to end, at most until %s (its timeout); the gateway's policies already apply it",
		instant(st.pendingSince.Time), running, instant(until)))
	return until.Sub(st.now) + time.Second, nil
}

// bibRoutesOf gives the subjects of the Coach's routes: its model and MCP
// routes admit its agent, and those of its cluster connectors the operator
// besides, whose collector reads them; its A2A route and its metrics route,
// the collector's, admit the operator alone (ADR 0030, decision 5).
func bibRoutesOf(b *roleagent.Bib, c *v1alpha1.TakeCareCoach, names []string, agent string, metrics *routes.MCP) []roleagent.Route {
	role := roleOf(c)
	beside, _ := coachagent.OperatorRoutes(c)
	out := roleagent.Routes(names, agent)
	for i := range out {
		if beside[out[i].Name] {
			out[i].Subjects = []string{b.Operator, agent}
		}
	}
	out = append(out, b.A2A(role))
	if metrics != nil {
		out = append(out, b.OnlyOperator(routes.MCPRouteName(role, metrics.Connector)))
	}
	return out
}

// removeEngine deletes the Coach's agent and model configuration in the
// engine namespace; its routes are pruned by the caller.
func (r *Reconciler) removeEngine(ctx context.Context, c *v1alpha1.TakeCareCoach) error {
	name := coachagent.AgentName(c)
	if err := r.Engine.DeleteAgent(ctx, r.EngineNamespace, name); err != nil {
		return err
	}
	return r.Models.DeleteModel(ctx, r.EngineNamespace, name)
}
