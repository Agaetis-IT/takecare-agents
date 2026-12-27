// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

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
)

// maxToolServers is the most tool servers kagent 0.10.7 takes on an agent:
// its Agent CRD bounds spec.declarative.tools with maxItems 20. A Coach
// may bind up to 50 connectors to its agent; past the bound the engine
// would refuse the agent.
const maxToolServers = 20

// renderAgent writes the Coach's model configuration and its agent in the
// engine, its routes being rendered (spec 19 §9). It sets EngineReady, and
// ModelResolved False when the engine refuses the model configuration; it
// returns when to look again, zero for never. No review runs before lot
// CO1b2, so a new rendering is applied at once.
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
	if err := roleagent.Apply(ctx, r.Engine, r.Models, desired, modelConfig); err != nil {
		return 0, err
	}
	var wait time.Duration
	agent, err := r.Engine.AgentReadiness(ctx, r.EngineNamespace, desired.Name)
	if err != nil {
		return 0, err
	}
	if agent.Ready {
		st.set(v1alpha1.ConditionEngineReady, true, ReasonReady, "the agent "+desired.Name+" is ready in the engine")
	} else {
		st.set(v1alpha1.ConditionEngineReady, false, agent.Reason, agent.Message)
		wait = requeueNotReady
	}
	readiness, err := r.Models.ModelReadiness(ctx, r.EngineNamespace, name)
	if err != nil {
		return 0, err
	}
	if !readiness.Ready {
		st.set(v1alpha1.ConditionModelResolved, false, readiness.Reason, fmt.Sprintf("model %s: the engine's configuration %s: %s", model, name, readiness.Message))
	}
	if r.Bib != nil {
		state, err := r.Bib.Declare(ctx, r.Client, r.Engine, role, desired, bibRoutesOf(r.Bib, role, bibRoutes, roleagent.AgentSubject(desired), b.metricsRoute))
		if err != nil {
			return 0, err
		}
		state.CarryEngineReady(st.isTrue(v1alpha1.ConditionEngineReady), st.reason(v1alpha1.ConditionEngineReady), st.set)
		wait = roleagent.Requeue(st.reason(v1alpha1.ConditionEngineReady), wait)
	}
	return wait, nil
}

// bibRoutesOf gives the subjects of the Coach's routes: its model and MCP
// routes admit its agent alone; its A2A route and its metrics route, the
// collector's, admit the operator alone (ADR 0030, decision 5).
func bibRoutesOf(b *roleagent.Bib, role routes.Role, names []string, agent string, metrics *routes.MCP) []roleagent.Route {
	out := append(roleagent.Routes(names, agent), b.A2A(role))
	if metrics != nil {
		out = append(out, roleagent.Route{Name: routes.MCPRouteName(role, metrics.Connector), Subjects: []string{b.Operator}, OperatorOnly: true})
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
