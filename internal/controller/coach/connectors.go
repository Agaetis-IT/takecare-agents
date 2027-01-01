// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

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
	coachagent "github.com/agaetis-it/takecare-agents/internal/coach"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// ConnectorsReady reasons.
const (
	// ReasonClusterMissing: no usable cluster connector, so the Coach
	// cannot read the workloads it reviews (spec 19 §3.1).
	ReasonClusterMissing = "ClusterConnectorMissing"
	// ReasonMetricsMissing: the metrics connector is not bound: it does not
	// exist, or does not declare the metrics type. A bound one that is not
	// ready only degrades the reviews.
	ReasonMetricsMissing = "MetricsConnectorMissing"
	// ReasonConnectorMissing: the report connector is misconfigured.
	ReasonConnectorMissing = "ConnectorMissing"
	// ReasonConnectorsDegraded: an optional connector, or the metrics one,
	// cannot be read, and the Coach still runs. A review's blind spots say
	// what a cluster or the metrics connector does not give, and do not name
	// the others.
	ReasonConnectorsDegraded = "ConnectorsDegraded"
	// ReasonContentToolUnknown: spec.contentTools lists a content tool no
	// bound connector exposes (the Doc's warning, spec 02).
	ReasonContentToolUnknown = "ContentToolUnknown"
)

// instructions is the digest of the Coach's instruction set this operator
// carries, which the equipment list must hold (spec 18 §3.3).
var instructions = sync.OnceValue(func() string { return equipment.InstructionSetDigest(coachagent.InstructionSet()) })

// binding is what the Coach's connectors give: the routes to render with
// the types they are bound as, and what is missing.
type binding struct {
	// routes are the agent's; metricsRoute is the collector's, nil with
	// none, and never given to the agent; metricsState is its state.
	routes       []routes.MCP
	metricsRoute *routes.MCP
	metricsState callrule.Route
	types        map[v1alpha1.ConnectorType]bool
	// cluster says why no cluster connector can be read, metrics why the
	// metrics connector is not bound; problems why the report connector
	// cannot be published to; unavailable names each connector that
	// cannot be read, the metrics one included.
	cluster, metrics      string
	problems, unavailable []string
	// content are the content tools the agent's connectors expose; unknown
	// is set when one of them is missing or was never discovered.
	content map[string]bool
	unknown bool
}

// slot is one of the Coach's connector slots whose tools the agent is
// given (spec 19 §9).
type slot struct {
	name  string
	t     v1alpha1.ConnectorType
	names []string
}

// one is a single-connector slot's names.
func one(name string) []string {
	if name == "" {
		return nil
	}
	return []string{name}
}

// slots lists the slots the agent reads, cluster first. The metrics
// connector is the collector's and the report connector the operator's:
// neither is given to the agent.
func slots(c *v1alpha1.TakeCareCoach) []slot {
	s := c.Spec.Connectors
	return []slot{
		{"cluster", v1alpha1.ConnectorCluster, s.Cluster},
		{"map", v1alpha1.ConnectorMap, one(s.Map)},
		{"changes", v1alpha1.ConnectorChanges, s.Changes},
		{"history", v1alpha1.ConnectorHistory, one(s.History)},
		{"knowledge", v1alpha1.ConnectorKnowledge, s.Knowledge},
	}
}

// agentNames are the connectors the agent may be given, which the
// equipment list gates (spec 18 §5.2, §7.1): neither the metrics connector,
// the collector's, nor the report connector, the operator's.
func agentNames(c *v1alpha1.TakeCareCoach) []string {
	var names []string
	for _, s := range slots(c) {
		names = append(names, s.names...)
	}
	return names
}

// connectors checks the bound connectors and sets ConnectorsReady. A
// connector given to the agent gets a route once its tools are known,
// ready or not (a review degrades and says so, a blip does not remove the
// route): its read tools, content tools only when spec.contentTools lists
// them (ADR 0014 §5). A connector the equipment list leaves out under
// Enforce is treated as not bound: it is given no tool and no route, and
// is named among the connectors that cannot be read (spec 18 §5.3). The
// metrics connector's route is the collector's (metricsRoute).
func (r *Reconciler) connectors(ctx context.Context, c *v1alpha1.TakeCareCoach, res equipment.Resolution, st *status) (binding, error) {
	b := binding{content: map[string]bool{}, types: map[v1alpha1.ConnectorType]bool{}}
	for _, s := range slots(c) {
		var failed []string
		usable := 0
		for _, name := range s.names {
			// A connector the equipment list leaves out is treated as not
			// bound: it is not inspected, so it gets no tool and no route.
			problem := res.LeftOutWhy(name)
			if problem == "" {
				var err error
				if problem, err = r.inspect(ctx, c, s.t, name, &b); err != nil {
					return b, err
				}
			}
			if problem == "" {
				usable++
			} else {
				failed = append(failed, problem)
			}
		}
		if s.t == v1alpha1.ConnectorCluster && usable == 0 {
			// The API requires one; stored before it, none may be given.
			b.cluster = "no cluster connector is given"
			if len(failed) > 0 {
				b.cluster = strings.Join(failed, "; ")
			}
			continue
		}
		b.unavailable = append(b.unavailable, failed...)
	}
	if err := r.inspectMetrics(ctx, c, &b); err != nil {
		return b, err
	}
	if err := r.inspectReport(ctx, c, &b); err != nil {
		return b, err
	}
	unknown := r.contentToolsUnknown(c, b)
	switch {
	case b.cluster != "":
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonClusterMissing,
			strings.Join(slices.Concat([]string{b.cluster + ": the Coach cannot read the workloads it reviews"}, b.problems, b.unavailable, unknown), "; "))
	case b.metrics != "":
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonMetricsMissing,
			strings.Join(slices.Concat([]string{b.metrics + ": the Coach cannot read what gave at past peaks"}, b.problems, b.unavailable, unknown), "; "))
	case len(b.problems) > 0:
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonConnectorMissing, strings.Join(slices.Concat(b.problems, b.unavailable, unknown), "; "))
	case len(b.unavailable) > 0:
		st.set(v1alpha1.ConditionConnectorsReady, false, ReasonConnectorsDegraded,
			strings.Join(slices.Concat(b.unavailable, []string{"what a cluster or metrics connector does not give is a blind spot of each review; the reviews do not name the others"}, unknown), "; "))
	default:
		st.set(v1alpha1.ConditionConnectorsReady, true, ReasonReady,
			strings.Join(slices.Concat([]string{fmt.Sprintf("%d connector(s) routed on the gateway", len(b.all()))}, unknown), "; "))
	}
	return b, nil
}

// inspect checks one connector given to the agent and routes it when its
// read tools are known; it returns why it cannot be read, empty when it
// can.
func (r *Reconciler) inspect(ctx context.Context, c *v1alpha1.TakeCareCoach, t v1alpha1.ConnectorType, name string, b *binding) (string, error) {
	conn, err := r.connector(ctx, c.Namespace, name)
	switch {
	case err != nil:
		return "", err
	case conn == nil:
		b.unknown = true
		return fmt.Sprintf("connector %s does not exist", name), nil
	case !slices.Contains(conn.Spec.Types, t):
		return fmt.Sprintf("connector %s is bound as %s but does not declare that type", name, t), nil
	case name == c.Spec.Connectors.Metrics && slices.Contains(conn.Spec.Types, v1alpha1.ConnectorMetrics):
		// A connector has one route per Coach, and one rule on it.
		return fmt.Sprintf("connector %s is the metrics connector too, whose route is the collector's alone: bind another connector as %s", name, t), nil
	}
	for _, tool := range conn.Status.Tools {
		if tool.Content {
			b.content[tool.Name] = true
		}
	}
	read, _ := roleagent.Tools(conn, c.Spec.ContentTools)
	switch {
	case len(conn.Status.Tools) == 0:
		b.unknown = true
		return fmt.Sprintf("connector %s was never discovered: what it exposes is unknown", name), nil
	case len(read) == 0:
		why := ""
		if slices.ContainsFunc(conn.Status.Tools, func(t v1alpha1.ToolStatus) bool { return t.Source == v1alpha1.ToolSourceUntrusted }) {
			why = " (a customer's server: its tools are act until its spec.tools lists them as read)"
		}
		return fmt.Sprintf("connector %s has no read tool%s", name, why), nil
	}
	b.addRoute(routes.MCP{Connector: name, Backend: "mcp-" + name, Tools: read})
	b.types[t] = true
	if !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady) {
		return fmt.Sprintf("connector %s is not Ready", name), nil
	}
	return "", nil
}

// all are the MCP routes to render: the agent's, then the collector's.
func (b *binding) all() []routes.MCP {
	if b.metricsRoute == nil {
		return b.routes
	}
	return append(slices.Clone(b.routes), *b.metricsRoute)
}

// addRoute adds a connector's route. A connector named in several slots
// has one route, whose tools are the same whatever the slot.
func (b *binding) addRoute(m routes.MCP) {
	if !slices.ContainsFunc(b.routes, func(x routes.MCP) bool { return x.Connector == m.Connector }) {
		b.routes = append(b.routes, m)
	}
}

// inspectMetrics checks the metrics connector, which the agent never
// gets, and which the equipment list does not gate (spec 18 §5.2, §7.1):
// required to be bound (it exists and declares the metrics type); one that
// is not ready is a blind spot of every check that needs it, and the
// review runs on objects alone (spec 19 §3.1).
func (r *Reconciler) inspectMetrics(ctx context.Context, c *v1alpha1.TakeCareCoach, b *binding) error {
	name := c.Spec.Connectors.Metrics
	if name == "" {
		// The API requires it; stored before it, none may be given.
		b.metrics = "no metrics connector is given"
		return nil
	}
	conn, err := r.connector(ctx, c.Namespace, name)
	switch {
	case err != nil:
		return err
	case conn == nil:
		b.metrics = fmt.Sprintf("metrics connector %s does not exist", name)
	case !slices.Contains(conn.Spec.Types, v1alpha1.ConnectorMetrics):
		b.metrics = fmt.Sprintf("connector %s is bound as metrics but does not declare that type", name)
	default:
		if b.metricsRoute, b.metricsState, err = r.metricsRoute(ctx, c, conn); err != nil {
			return err
		}
		problem := b.metricsState.Problem
		if b.metricsRoute != nil && problem != "" {
			problem = "is not queried: " + problem
		}
		if !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady) {
			problem = "is not Ready"
		}
		if problem != "" {
			b.unavailable = append(b.unavailable, fmt.Sprintf("metrics connector %s %s", name, problem))
		}
	}
	return nil
}

// inspectReport checks the report connector, which the agent never gets.
// It is optional at every level the Coach works at in 1.0: without it, or
// without a destination, a review is kept in its status only.
func (r *Reconciler) inspectReport(ctx context.Context, c *v1alpha1.TakeCareCoach, b *binding) error {
	name := c.Spec.Connectors.Report
	if name == "" {
		return nil
	}
	conn, err := r.connector(ctx, c.Namespace, name)
	switch {
	case err != nil:
		return err
	case conn == nil:
		b.problems = append(b.problems, fmt.Sprintf("report connector %s does not exist", name))
	case !slices.Contains(conn.Spec.Types, v1alpha1.ConnectorReport):
		b.problems = append(b.problems, fmt.Sprintf("connector %s is bound as report but does not declare that type", name))
	case !meta.IsStatusConditionTrue(conn.Status.Conditions, v1alpha1.ConditionReady):
		b.unavailable = append(b.unavailable, fmt.Sprintf("report connector %s is not Ready", name))
	}
	return nil
}

// contentToolsUnknown names the content tools spec.contentTools lists that
// no connector given to the agent exposes, as a phrase for
// ConnectorsReady, and says it in a warning when the phrase is not in the
// condition already and was not said last: once per change of the set, a
// restart included. Nothing is said while a connector that could expose
// one is unknown.
func (r *Reconciler) contentToolsUnknown(c *v1alpha1.TakeCareCoach, b binding) []string {
	if b.unknown {
		return nil
	}
	var names []string
	for _, name := range c.Spec.ContentTools {
		if !b.content[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		r.unsay(c, ReasonContentToolUnknown)
		return nil
	}
	phrase := "spec.contentTools lists " + strings.Join(names, ", ") + ", which no bound connector exposes as a content tool"
	if prev := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady); (prev == nil || !strings.Contains(prev.Message, phrase)) && r.say(c, ReasonContentToolUnknown, phrase) {
		r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonContentToolUnknown, "Reconcile", "%s", phrase)
	}
	return []string{phrase}
}

// connector reads one connector of the Coach's namespace, nil when there
// is none.
func (r *Reconciler) connector(ctx context.Context, namespace, name string) (*v1alpha1.TakeCareConnector, error) {
	return readConnector(ctx, r.Client, namespace, name)
}

// clusterConnectors are the Coach's cluster connectors that exist, in the
// spec's order, Ready or not.
func clusterConnectors(ctx context.Context, r client.Reader, c *v1alpha1.TakeCareCoach) ([]*v1alpha1.TakeCareConnector, error) {
	var out []*v1alpha1.TakeCareConnector
	for _, name := range c.Spec.Connectors.Cluster {
		conn, err := readConnector(ctx, r, c.Namespace, name)
		if err != nil {
			return nil, err
		}
		if conn != nil && conn.Spec.Kubernetes != nil && slices.Contains(conn.Spec.Types, v1alpha1.ConnectorCluster) {
			out = append(out, conn)
		}
	}
	return out, nil
}

// placesOf are the namespaces of the Coach's scope that a cluster connector
// declares in its spec, one reached by URL as any other.
func placesOf(c *v1alpha1.TakeCareCoach, conn *v1alpha1.TakeCareConnector) []string {
	var out []string
	for _, ns := range conn.Spec.Kubernetes.Namespaces {
		if slices.Contains(c.Spec.Scope.Namespaces, ns) {
			out = append(out, string(ns))
		}
	}
	return out
}

// covered are the namespaces the metrics route admits, sorted: those of the
// Coach's scope its cluster connectors declare (collect.Covered).
func covered(ctx context.Context, r client.Reader, c *v1alpha1.TakeCareCoach) ([]string, error) {
	conns, err := clusterConnectors(ctx, r, c)
	if err != nil {
		return nil, err
	}
	clusters := make([]collect.Cluster, 0, len(conns))
	for _, conn := range conns {
		clusters = append(clusters, collect.Cluster{Namespaces: placesOf(c, conn)})
	}
	var out []string
	for _, ns := range collect.Covered(c.Spec.Scope.Namespaces, clusters) {
		out = append(out, string(ns))
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func readConnector(ctx context.Context, r client.Reader, namespace, name string) (*v1alpha1.TakeCareConnector, error) {
	var conn v1alpha1.TakeCareConnector
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &conn); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get connector %s: %w", name, err)
	}
	return &conn, nil
}
