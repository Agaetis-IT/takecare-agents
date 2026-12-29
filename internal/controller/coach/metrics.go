// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Event reasons of the metrics route, for a person (spec 19 §11).
const (
	ReasonMetricsRouteClosed   = "MetricsRouteClosed"
	ReasonMetricsRouteReopened = "MetricsRouteReopened"
)

// metricsRoute is the Coach's route to its metrics connector (spec 19
// §11): the collector's alone, never the agent's. It always carries the
// argument rule of the Coach's scope, and admits the one query tool only
// while the gateway enforces that rule, a review's canaries have proven
// that very one, and the gateway admits the operator alone on the route.
// It returns no route when the connector's tools give none, and the
// route's state, whose problem says why the collector cannot query.
func (r *Reconciler) metricsRoute(ctx context.Context, c *v1alpha1.TakeCareCoach, conn *v1alpha1.TakeCareConnector) (*routes.MCP, callrule.Route, error) {
	switch {
	case len(conn.Status.Tools) == 0:
		return nil, callrule.Route{Problem: "was never discovered: what it exposes is unknown"}, nil
	case !queryable(conn):
		return nil, callrule.Route{Problem: fmt.Sprintf("has no read tool %s that returns no content", collect.QueryTool)}, nil
	}
	scope := scopeOf(c)
	rule, err := collect.CallRule(scope)
	if err != nil {
		return nil, callrule.Route{Problem: "gets no route: " + err.Error()}, nil
	}
	// The API server's copy: the namespaces a cache has not seen yet would
	// be lost to the next proof.
	live, problem, err := routes.ReadCallRule(ctx, r.reader(), roleOf(c), conn.Name, rule.CEL())
	if err != nil {
		return nil, callrule.Route{}, err
	}
	if live.Dropped > 0 {
		// How many, never their text: someone else wrote them.
		log.FromContext(ctx).Info("entries that are no namespace's name on the argument rule's policy are ignored",
			"coach", c.Name, "connector", conn.Name, "entries", live.Dropped)
	}
	h, err := reviewsOf(ctx, r.Client, c)
	if err != nil {
		return nil, callrule.Route{}, err
	}
	last := h.routeRecord(c, conn.Name, live.Digest)
	m := &routes.MCP{Connector: conn.Name, Backend: "mcp-" + conn.Name, CallRule: rule.CEL(), CallNamespaces: scope}
	if !last.Proven {
		m.CallNamespaces = admittedSince(scope, live.Namespaces)
	}
	state := callrule.ProvenState(problem == "", problem, last)
	if state.Open {
		callers, err := r.Bib.OperatorAlone(ctx, r.Client, c.Namespace, routes.MCPRouteName(roleOf(c), conn.Name))
		if err != nil {
			return nil, callrule.Route{}, err
		}
		if callers != "" {
			state = callrule.Route{Problem: callers}
		}
	}
	if state.Open {
		m.Tools = []string{collect.QueryTool}
	}
	return m, state, nil
}

// queryable says whether discovery classed the connector's query tool read
// and without content.
func queryable(conn *v1alpha1.TakeCareConnector) bool {
	return slices.ContainsFunc(conn.Status.Tools, func(t v1alpha1.ToolStatus) bool {
		return t.Name == collect.QueryTool && t.Class == v1alpha1.ToolRead && !t.Content
	})
}

// scopeOf are the names of the Coach's namespaces, sorted.
func scopeOf(c *v1alpha1.TakeCareCoach) []string {
	scope := make([]string, 0, len(c.Spec.Scope.Namespaces))
	for _, ns := range c.Spec.Scope.Namespaces {
		scope = append(scope, string(ns))
	}
	slices.Sort(scope)
	return slices.Compact(scope)
}

// admittedSince are the scope's namespaces, then the others the route has
// admitted since its last proof, those of the newest scope first. Past
// what the canaries can try, the oldest are dropped.
func admittedSince(scope, before []string) []string {
	return slices.Concat(scope, goneFrom(scope, before))
}

// goneFrom are the namespaces admitted before that the scope no longer
// holds, which the next proof must show refused.
func goneFrom(scope, before []string) []string {
	var gone []string
	for _, ns := range before {
		if len(gone) < callrule.MaxGone && !slices.Contains(scope, ns) && !slices.Contains(gone, ns) {
			gone = append(gone, ns)
		}
	}
	return gone
}

// lastProof is the review whose canaries checked the connector's route
// last, whatever its phase; nil when none did. Of two in one second, the
// one that proves nothing counts.
func (h records) lastProof(c *v1alpha1.TakeCareCoach, connector string) *v1alpha1.TakeCarePeakReview {
	var last *v1alpha1.TakeCarePeakReview
	for _, rv := range h {
		p := rv.Status.MetricsRoute
		if p == nil || p.Connector != connector || !controls(c, rv) {
			continue
		}
		if last != nil {
			was := last.Status.MetricsRoute
			if p.CheckedAt.Before(&was.CheckedAt) || p.CheckedAt.Equal(&was.CheckedAt) && p.Verdict == v1alpha1.MetricsRouteProven {
				continue
			}
		}
		last = rv
	}
	return last
}

// routeRecord is what the last canaries on the connector's route say of
// the rule of that digest: nothing when they met another one.
func (h records) routeRecord(c *v1alpha1.TakeCareCoach, connector, digest string) callrule.Record {
	rv := h.lastProof(c, connector)
	if rv == nil || digest == "" || rv.Status.MetricsRoute.RuleDigest != digest {
		return callrule.Record{}
	}
	out := callrule.Record{Run: "review " + rv.Name}
	switch rv.Status.MetricsRoute.Verdict {
	case v1alpha1.MetricsRouteProven:
		out.Proven = true
	case v1alpha1.MetricsRouteLetThrough:
		out.Reason = callrule.LetThrough
	case v1alpha1.MetricsRouteToolListRefused:
		out.Reason = callrule.CanaryClosed
	default:
		out.Reason = callrule.NotChecked
	}
	return out
}

// sayMetricsRoute says that the canaries closed the metrics route or
// opened it, once each: admitted is whether it admitted the query tool
// until now.
func (r *Reconciler) sayMetricsRoute(c *v1alpha1.TakeCareCoach, connector string, admitted bool, state callrule.Route) {
	reason, other := ReasonMetricsRouteReopened, ReasonMetricsRouteClosed
	kind, message := corev1.EventTypeNormal, fmt.Sprintf("the route to %s admits %s: the gateway's argument rule is proven", connector, collect.QueryTool)
	if !state.Open {
		reason, other = other, reason
		kind, message = corev1.EventTypeWarning, fmt.Sprintf("the route to %s no longer admits %s: %s", connector, collect.QueryTool, state.Problem)
	}
	r.unsay(c, other)
	if admitted != state.Open && state.Canary && r.Recorder != nil && r.say(c, reason, message) {
		r.Recorder.Eventf(c, nil, kind, reason, "Reconcile", "%s", message)
	}
}
