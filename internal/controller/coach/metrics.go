// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// MetricsProof reads what the canaries of a Coach's last completed review
// left on its metrics connector, for the rule given, as its route carries
// it: a proof of another rule, one of an older scope, is none.
type MetricsProof func(ctx context.Context, c *v1alpha1.TakeCareCoach, connector, rule string) (callrule.Record, error)

// metricsRoute is the Coach's route to its metrics connector (spec 19
// §11): the collector's alone, never the agent's. It always carries the
// argument rule of the Coach's scope, and admits the one query tool only
// while the gateway enforces that rule, a review's canaries have proven
// it, and the gateway admits the operator alone on the route. It returns
// no route, and why, when the connector's tools give none. The problem
// says why the collector cannot query, empty when it can.
func (r *Reconciler) metricsRoute(ctx context.Context, c *v1alpha1.TakeCareCoach, conn *v1alpha1.TakeCareConnector) (*routes.MCP, string, error) {
	switch {
	case len(conn.Status.Tools) == 0:
		return nil, "was never discovered: what it exposes is unknown", nil
	case !slices.ContainsFunc(conn.Status.Tools, func(t v1alpha1.ToolStatus) bool {
		return t.Name == collect.QueryTool && t.Class == v1alpha1.ToolRead && !t.Content
	}):
		return nil, fmt.Sprintf("has no read tool %s that returns no content", collect.QueryTool), nil
	}
	scope := make([]string, 0, len(c.Spec.Scope.Namespaces))
	for _, ns := range c.Spec.Scope.Namespaces {
		scope = append(scope, string(ns))
	}
	rule, err := collect.CallRule(scope)
	if err != nil {
		return nil, "gets no route: " + err.Error(), nil
	}
	ok, problem, err := routes.CallRuleEnforced(ctx, r.Client, roleOf(c), conn.Name, rule.CEL())
	if err != nil {
		return nil, "", err
	}
	var last callrule.Record
	if r.MetricsProof != nil {
		if last, err = r.MetricsProof(ctx, c, conn.Name, rule.CEL()); err != nil {
			return nil, "", err
		}
	}
	state := callrule.ProvenState(ok, problem, last)
	m := &routes.MCP{Connector: conn.Name, Backend: "mcp-" + conn.Name, CallRule: rule.CEL()}
	if !state.Open {
		return m, "is not queried: " + state.Problem, nil
	}
	callers, err := r.Bib.OperatorAlone(ctx, r.Client, c.Namespace, routes.MCPRouteName(roleOf(c), conn.Name))
	if err != nil {
		return nil, "", err
	}
	if callers != "" {
		return m, "is not queried: " + callers, nil
	}
	m.Tools = []string{collect.QueryTool}
	return m, "", nil
}
