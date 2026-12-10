// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	guideagent "github.com/agaetis-it/takecare-agents/internal/guide"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// ConnectorsReady reasons.
const (
	// ReasonKnowledgeMissing: no knowledge connector given to the agent.
	ReasonKnowledgeMissing = "KnowledgeConnectorMissing"
	// ReasonConnectorMissing: a connector does not exist or declares none
	// of the Guide's types.
	ReasonConnectorMissing = "ConnectorMissing"
)

// instructions is the digest of the Guide's instruction set this operator
// carries, which the equipment list must hold (spec 18 §3.3).
var instructions = sync.OnceValue(func() string { return equipment.InstructionSetDigest(guideagent.InstructionSet()) })

// binding is what the Guide's connectors give: the routes with their read
// allow-lists, the types they are bound as, and the coverage of the ground.
type binding struct {
	routes      []routes.MCP
	types       map[v1alpha1.ConnectorType]bool
	declared    []coverage.Declared
	maps        []*v1alpha1.TakeCareConnector
	problems    []string
	unavailable []string
	spots       []string
}

// connectors checks each named connector, binds it as the types it
// declares among the Guide's, and sets ConnectorsReady and Degraded. A
// connector gets a route once its read tools are known: its read tools,
// content tools only when spec.contentTools lists them (ADR 0014 §5).
// No propose or act tool is ever given, at any level (spec 16 §4). A
// connector the equipment list leaves out under Enforce is treated as not
// bound: no tool, no route (spec 18 §5.3).
func (r *Reconciler) connectors(ctx context.Context, g *v1alpha1.TakeCareGuide, res equipment.Resolution, st *status) (binding, error) {
	b := binding{types: map[v1alpha1.ConnectorType]bool{}}
	for _, ref := range g.Spec.Connectors {
		if why := res.LeftOutWhy(ref.Name); why != "" {
			b.unavailable = append(b.unavailable, why+": it is not given to the agent")
			continue
		}
		if err := r.inspect(ctx, g, ref.Name, &b); err != nil {
			return b, err
		}
	}
	r.cover(ctx, g, &b, st)
	switch {
	case len(b.problems) > 0:
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonConnectorMissing, strings.Join(b.problems, "; "))
	case !b.types[v1alpha1.ConnectorKnowledge]:
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonKnowledgeMissing, "no knowledge connector is given to the agent: the Guide answers from the team's runbooks and documentation")
	default:
		st.set(v1alpha1.ConditionConnectorsReady, true, ReasonReady, fmt.Sprintf("%d connector(s) routed on the gateway", len(b.routes)))
	}
	if degraded := slices.Concat(b.spots, b.unavailable); len(degraded) > 0 {
		st.set(v1alpha1.ConditionDegraded, true, v1alpha1.ReasonBlindSpots, strings.Join(degraded, "; "))
	} else {
		st.set(v1alpha1.ConditionDegraded, false, ReasonComplete, "the ground is covered and every connector is available")
	}
	return b, nil
}

// inspect checks one named connector.
func (r *Reconciler) inspect(ctx context.Context, g *v1alpha1.TakeCareGuide, name string, b *binding) error {
	var c v1alpha1.TakeCareConnector
	switch err := r.Get(ctx, client.ObjectKey{Namespace: g.Namespace, Name: name}, &c); {
	case apierrors.IsNotFound(err):
		b.problems = append(b.problems, fmt.Sprintf("connector %s does not exist", name))
		return nil
	case err != nil:
		return fmt.Errorf("get connector %s: %w", name, err)
	}
	var types []v1alpha1.ConnectorType
	for _, t := range guideagent.Types {
		if slices.Contains(c.Spec.Types, t) {
			types = append(types, t)
		}
	}
	if len(types) == 0 {
		b.problems = append(b.problems, fmt.Sprintf("connector %s declares none of the Guide's types (knowledge, cluster, map, history)", name))
		return nil
	}
	// Declared even when not given: its namespaces are then blind spots
	// saying why (ConnectorNotReady), not NoAccess.
	if slices.Contains(types, v1alpha1.ConnectorCluster) && c.Spec.Kubernetes != nil {
		b.declared = append(b.declared, coverage.Declared{Connector: name, Cluster: connector.ClusterOf(&c), Namespaces: c.Spec.Kubernetes.Namespaces})
	}
	read, _ := roleagent.Tools(&c, g.Spec.ContentTools)
	switch {
	case len(c.Status.Tools) == 0:
		b.unavailable = append(b.unavailable, fmt.Sprintf("connector %s was never discovered: it is not given to the agent", name))
		return nil
	case len(read) == 0:
		b.unavailable = append(b.unavailable, fmt.Sprintf("connector %s has no read tool: it is not given to the agent", name))
		return nil
	}
	b.routes = append(b.routes, routes.MCP{Connector: name, Backend: "mcp-" + name, Tools: read})
	for _, t := range types {
		b.types[t] = true
	}
	if slices.Contains(types, v1alpha1.ConnectorMap) {
		b.maps = append(b.maps, &c)
	}
	if !meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady) {
		b.unavailable = append(b.unavailable, fmt.Sprintf("connector %s is not Ready: given to the agent, which says so", name))
	}
	return nil
}

// cover reads the ground against the cluster connectors given to the agent
// and the Map's places of its entities (ADR 0014): what nothing reads is a
// blind spot, told to the agent and reported in status.
func (r *Reconciler) cover(ctx context.Context, g *v1alpha1.TakeCareGuide, b *binding, st *status) {
	given := map[string]bool{}
	for _, m := range b.routes {
		given[m.Connector] = true
	}
	var ground []v1alpha1.EntityKey
	for _, e := range g.Spec.Scope.Entities {
		if t, _ := coverage.TypeName(e); coverage.OnGround(t) {
			ground = append(ground, e)
		}
	}
	entries := map[v1alpha1.EntityKey]coverage.Entry{}
	var problem coverage.MapProblem
	switch {
	case len(ground) == 0:
	case len(b.maps) == 0 || r.Lookup == nil:
		problem = coverage.MapProblem{Reason: v1alpha1.BlindSpotNoAccess, Why: coverage.WhyNoMapGiven}
	default:
		c := b.maps[0]
		ep, err := connector.MapEndpoint(ctx, r.Client, c)
		if err != nil {
			problem = coverage.MapProblem{Reason: v1alpha1.BlindSpotConnectorNotReady, Why: err.Error()}
			break
		}
		for _, k := range ground {
			entry, down := r.Lookup.Entry(ctx, ep, c.Name, c.Status.MapRevision, k)
			if down {
				problem = coverage.MapProblem{Reason: v1alpha1.BlindSpotConnectorNotReady, Why: fmt.Sprintf(coverage.WhyMapNotAnswers, c.Name)}
				break
			}
			entries[k] = entry
		}
	}
	res := coverage.Cover(g.Spec.Scope, b.declared, nil, given, entries, problem)
	st.blindSpots = res.BlindSpots
	for _, s := range res.BlindSpots {
		b.spots = append(b.spots, s.Message)
	}
}
