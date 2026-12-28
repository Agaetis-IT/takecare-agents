// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
)

// mapTools are the map connector's tools the survey reads the Map with:
// map_at alone, the list and each entry at one revision.
var mapTools = []string{mcp.MapListTool}

// ReasonContentToolUnknown says that spec.contentTools lists a content tool
// no bound connector offers (the Doc's reason, spec 02).
const ReasonContentToolUnknown = "ContentToolUnknown"

// binding is what the Intendant's connectors give: the routes to render,
// and what is missing.
type binding struct {
	routes []routes.MCP
	// mapProblem says why the map connector cannot be read: the Intendant
	// is not ready without its Map.
	mapProblem string
	// problems name every optional connector that cannot be read.
	problems []string
	// mapRevision is the revision the map connector serves (its status).
	mapRevision string
	// agent are the connectors given to the agent (spec 10 §5), each with
	// the agent's own tools: never the operator's get_rules.
	agent []agentTools
	// rules is, per metrics connector, whether its route admits get_rules
	// and why not (callrule.State).
	rules map[string]callrule.Route
	// content are the content tools the connectors given to the agent
	// expose; contentUnknown is set when a cluster or knowledge connector
	// could not be read, so that its tools cannot be known.
	content        map[string]bool
	contentUnknown bool
	// res is the equipment list's resolution (spec 18): a connector it
	// leaves out gives the agent no tool.
	res equipment.Resolution
}

// instructions is the digest of the Intendant's instruction set this
// operator carries, which the equipment list must hold (spec 18 §3.3).
var instructions = sync.OnceValue(func() string { return equipment.InstructionSetDigest(surveyagent.InstructionSet()) })

// agentTools is a connector given to the agent, the types it is given
// for, and its tools.
type agentTools struct {
	name  string
	types []v1alpha1.ConnectorType
	tools []string
}

// addRoute adds a slot's route to the binding. A connector named in
// several slots (spec 05 gives a connector several types) has one route:
// the union of what each slot allows, and the argument rule of any of
// them. Two routes of one name would be written in turn at every
// reconcile, each write undoing the other.
func (b *binding) addRoute(m routes.MCP) {
	for i := range b.routes {
		if b.routes[i].Connector != m.Connector {
			continue
		}
		b.routes[i].Tools = union(b.routes[i].Tools, m.Tools)
		if b.routes[i].CallRule == "" {
			b.routes[i].CallRule = m.CallRule
		}
		return
	}
	b.routes = append(b.routes, m)
}

// union is the sorted union of two tool lists.
func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// route is a connector's route: the operator's tools and the agent's, the
// gateway's allow-list for both (spec 10 §8).
func route(name string, operator, agent []string) routes.MCP {
	return routes.MCP{Connector: name, Backend: "mcp-" + name, Tools: union(operator, agent)}
}

// giveAgent records a connector's tools the agent is given, the read tools
// and the content tools the Intendant lists; none of a connector the
// equipment list leaves out under Enforce (spec 18 §5.3).
func (b *binding) giveAgent(in *v1alpha1.TakeCareIntendant, conn *v1alpha1.TakeCareConnector, typ v1alpha1.ConnectorType) []string {
	if why := b.res.LeftOutWhy(conn.Name); why != "" {
		// The import still reads it through its route, with the
		// operator's tools only (spec 18 §5.2).
		if msg := why + ": the agent gets none of its tools, the survey's import still reads it"; !slices.Contains(b.problems, msg) {
			b.problems = append(b.problems, msg)
		}
		return nil
	}
	read, _ := roleagent.Tools(conn, in.Spec.ContentTools)
	for _, t := range conn.Status.Tools {
		if t.Class == v1alpha1.ToolRead && t.Content {
			if b.content == nil {
				b.content = map[string]bool{}
			}
			b.content[t.Name] = true
		}
	}
	// get_rules is the operator's tool (spec 10 §5), whatever slot gives
	// the connector: never the agent's.
	read = slices.DeleteFunc(read, func(t string) bool { return t == mcp.RulesTool })
	if len(read) == 0 {
		return read
	}
	for i := range b.agent {
		if b.agent[i].name == conn.Name {
			b.agent[i].tools = union(b.agent[i].tools, read)
			if !slices.Contains(b.agent[i].types, typ) {
				b.agent[i].types = append(b.agent[i].types, typ)
			}
			return read
		}
	}
	b.agent = append(b.agent, agentTools{name: conn.Name, types: []v1alpha1.ConnectorType{typ}, tools: read})
	return read
}

// connectors inspects the bound connectors and sets ConnectorsReady: the
// map connector is required; the cluster and metrics connectors are
// optional, each one that cannot be read named in the condition.
func (r *Reconciler) connectors(ctx context.Context, in *v1alpha1.TakeCareIntendant, st *status) (binding, error) {
	b := binding{rules: map[string]callrule.Route{}}
	c := in.Spec.Connectors
	// The connectors the agent may be given: the metrics connectors are
	// the import's alone (spec 10 §5).
	res, err := equipment.Equip(ctx, r.Client, v1alpha1.EquipmentRoleIntendant, instructions(), in.Namespace, slices.Concat(c.Map, c.Cluster, c.Knowledge))
	if err != nil {
		return b, err
	}
	b.res = res
	meta.SetStatusCondition(&st.conditions, equipment.Condition(res, in.Generation))
	for _, name := range c.Map {
		tools, problem, conn, err := usable(ctx, r.Client, in.Namespace, name, v1alpha1.ConnectorMap, mapTools, readTools)
		if err != nil {
			return b, err
		}
		if problem != "" {
			b.mapProblem = problem
			continue
		}
		b.mapRevision = conn.Status.MapRevision
		b.addRoute(route(name, tools, b.giveAgent(in, conn, v1alpha1.ConnectorMap)))
	}
	if len(c.Map) == 0 {
		b.mapProblem = "no map connector is given"
	}
	if len(c.Cluster) == 0 {
		b.problems = append(b.problems, "no cluster connector is given: nothing on a cluster is surveyed")
	}
	for _, name := range c.Cluster {
		tools, problem, conn, err := usable(ctx, r.Client, in.Namespace, name, v1alpha1.ConnectorCluster, mcp.DiscoveryTools, stateTools)
		if err != nil {
			return b, err
		}
		if problem != "" {
			b.problems = append(b.problems, problem)
			b.contentUnknown = true
			continue
		}
		b.addRoute(route(name, tools, b.giveAgent(in, conn, v1alpha1.ConnectorCluster)))
	}
	// The knowledge connectors are the agent's alone: the import does not
	// read them (spec 10 §4).
	for _, name := range c.Knowledge {
		if why := res.LeftOutWhy(name); why != "" {
			// The agent's alone: no route (spec 18 §5.3).
			b.problems = append(b.problems, why+": it is not given to the agent")
			continue
		}
		_, problem, conn, err := usable(ctx, r.Client, in.Namespace, name, v1alpha1.ConnectorKnowledge, nil, readTools)
		if err != nil {
			return b, err
		}
		var given []string
		if problem == "" {
			given = b.giveAgent(in, conn, v1alpha1.ConnectorKnowledge)
		}
		if problem == "" && len(given) == 0 {
			problem = fmt.Sprintf("connector %s has no read tool to give the agent", name)
			if slices.ContainsFunc(conn.Status.Tools, func(t v1alpha1.ToolStatus) bool { return t.Source == v1alpha1.ToolSourceUntrusted }) {
				problem += " (a customer's server: its tools are act until its spec.tools lists them as read)"
			}
		}
		if problem != "" {
			b.problems = append(b.problems, problem)
			b.contentUnknown = b.contentUnknown || conn == nil
			continue
		}
		b.addRoute(route(name, nil, given))
	}
	if len(c.Metrics) == 0 {
		b.problems = append(b.problems, "no metrics connector is given: the alerting rules are not surveyed")
	}
	for _, name := range c.Metrics {
		tools, problem, _, err := usable(ctx, r.Client, in.Namespace, name, v1alpha1.ConnectorMetrics, []string{mcp.RulesTool}, stateTools)
		if err != nil {
			return b, err
		}
		if problem != "" {
			b.problems = append(b.problems, problem)
			continue
		}
		// Two layers for get_rules' arguments (spec 10 §8): the route-level
		// rule, which the gateway enforces once it has Accepted and Attached
		// it and the survey has seen it refuse the canary, and the operator's
		// client. The route admits get_rules by name only in the state
		// callrule.State decides: closed while the status refuses the rule,
		// and from a survey whose canary was not refused until one whose
		// canary is. The rule stays on the route either way, so the canary
		// can prove it again.
		state, err := rulesRouteOf(ctx, r.Client, in, name, true)
		if err != nil {
			return b, err
		}
		admitted := tools
		if !state.Open {
			admitted = nil
		}
		m := route(name, admitted, nil)
		m.CallRule = RulesCallCEL
		b.addRoute(m)
		b.rules[name] = state
		if state.Problem != "" {
			b.problems = append(b.problems, state.Problem)
		}
	}
	unknown := r.contentToolsUnknown(in, b)
	switch {
	case b.mapProblem != "":
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonMapMissing, strings.Join(append(append([]string{b.mapProblem}, b.problems...), unknown...), "; "))
	case len(b.problems) > 0:
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonConnectorDegrade, strings.Join(append(b.problems, unknown...), "; "))
	default:
		st.set(v1alpha1.ConditionConnectorsReady, true, ReasonConnectorsReady, strings.Join(append([]string{"the map, cluster, metrics and knowledge connectors given are ready"}, unknown...), "; "))
	}
	return b, nil
}

// contentToolsUnknown names the content tools spec.contentTools lists that
// no connector given to the agent exposes (the Doc's rule, spec 02), as a
// phrase for ConnectorsReady, and says it in a warning when the phrase is
// not in the condition already: once per change of the set, a restart
// included, never at every reconcile. Nothing is said while a connector
// that could expose one cannot be read.
func (r *Reconciler) contentToolsUnknown(in *v1alpha1.TakeCareIntendant, b binding) []string {
	if b.contentUnknown {
		return nil
	}
	var names []string
	for _, name := range in.Spec.ContentTools {
		if !b.content[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	phrase := "spec.contentTools lists " + strings.Join(names, ", ") + ", which no bound connector exposes as a content tool"
	if prev := meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionConnectorsReady); r.Recorder != nil && (prev == nil || !strings.Contains(prev.Message, phrase)) {
		r.Recorder.Eventf(in, nil, corev1.EventTypeWarning, ReasonContentToolUnknown, "Reconcile", "%s", phrase)
	}
	return []string{phrase}
}

// toolFilter says whether a discovered tool may be routed.
type toolFilter func(v1alpha1.ToolStatus) bool

func readTools(t v1alpha1.ToolStatus) bool { return t.Class == v1alpha1.ToolRead }

// stateTools are read and not content: what the survey may list without a
// payload (ADR 0014 §5).
func stateTools(t v1alpha1.ToolStatus) bool { return t.Class == v1alpha1.ToolRead && !t.Content }

// usable checks one connector: it exists, has the type, is Ready and
// exposes every wanted tool through the filter. It returns the tools to
// route and the connector, or the problem in one phrase.
func usable(ctx context.Context, c client.Reader, namespace, name string, typ v1alpha1.ConnectorType, want []string, ok toolFilter) ([]string, string, *v1alpha1.TakeCareConnector, error) {
	var conn v1alpha1.TakeCareConnector
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &conn); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("connector %s does not exist", name), nil, nil
		}
		return nil, "", nil, fmt.Errorf("get connector %s: %w", name, err)
	}
	if !slices.Contains(conn.Spec.Types, typ) {
		return nil, fmt.Sprintf("connector %s is not of type %s", name, typ), nil, nil
	}
	if !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady) {
		return nil, fmt.Sprintf("connector %s is not Ready", name), nil, nil
	}
	var missing []string
	for _, w := range want {
		i := slices.IndexFunc(conn.Status.Tools, func(t v1alpha1.ToolStatus) bool { return t.Name == w })
		if i < 0 || !ok(conn.Status.Tools[i]) {
			missing = append(missing, w)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Sprintf("connector %s does not expose %s as a read tool", name, strings.Join(missing, ", ")), nil, nil
	}
	return want, "", &conn, nil
}
