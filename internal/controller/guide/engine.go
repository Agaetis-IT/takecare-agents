// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// ReasonAgentNoTool (EngineReady): no connector gives the agent a tool.
const ReasonAgentNoTool = "NoTool"

// renderAgent writes the Guide's model configuration and its agent in the
// engine, its routes being rendered (spec 16 §10). The agent is rendered
// at the level the Guide works at, for the modes its Rope serves. A
// rendering deferred while a run goes on comes with the runs (G3b): until
// then no run of a Guide exists.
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
	if err := r.Models.EnsureModel(ctx, roleagent.ModelConfig(p, role, model, name, r.EngineNamespace, guideagent.OwnerLabels(g))); err != nil {
		return 0, err
	}
	readiness, err := r.Models.ModelReadiness(ctx, r.EngineNamespace, name)
	if err != nil {
		return 0, err
	}
	if !readiness.Ready {
		st.set(v1alpha1.ConditionModelResolved, false, readiness.Reason, fmt.Sprintf("model %s: the engine's configuration %s: %s", model, name, readiness.Message))
	}
	servers := make([]engine.ToolServer, 0, len(b.routes))
	for _, m := range b.routes {
		servers = append(servers, engine.ToolServer{Connector: m.Connector, URL: p.Status.GatewayURL + routes.MCPPath(role, m.Connector), Tools: m.Tools})
	}
	slices.SortFunc(servers, func(x, y engine.ToolServer) int { return strings.Compare(x.Connector, y.Connector) })
	desired, err := guideagent.Agent{
		Guide: g, Level: st.level, EngineNamespace: r.EngineNamespace, Model: name, Tools: servers, Types: b.types,
		BlindSpots: b.spots, CaptureContent: p.Spec.Observability.CaptureContent,
	}.Render()
	if err != nil {
		return 0, err
	}
	if err := r.Engine.EnsureAgent(ctx, desired); err != nil {
		return 0, err
	}
	agent, err := r.Engine.AgentReadiness(ctx, r.EngineNamespace, name)
	if err != nil {
		return 0, err
	}
	if !agent.Ready {
		st.set(v1alpha1.ConditionEngineReady, false, agent.Reason, agent.Message)
		return requeueNotReady, nil
	}
	st.set(v1alpha1.ConditionEngineReady, true, ReasonReady, "the agent "+name+" is ready in the engine")
	return 0, nil
}

// removeEngine deletes the Guide's agent and model configuration.
func (r *Reconciler) removeEngine(ctx context.Context, g *v1alpha1.TakeCareGuide) error {
	name := guideagent.AgentName(g)
	if err := r.Engine.DeleteAgent(ctx, r.EngineNamespace, name); err != nil {
		return err
	}
	return r.Models.DeleteModel(ctx, r.EngineNamespace, name)
}
