// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/callrule"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// metricsRouteClosed checks the metrics route as rendered before any
// review: the rule of the Coach's scope, rewritten when the scope changes,
// no tool, and nothing of it given to the agent.
func (f *fixture) metricsRouteClosed(t *testing.T, c *v1alpha1.TakeCareCoach) {
	t.Helper()
	carries := func(scope ...string) {
		t.Helper()
		rule, err := collect.CallRule(scope)
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "the metrics route carries the scope's rule and admits no tool", func() (bool, string) {
			p, err := f.get(routes.PolicyGVK, ns, routes.CallsPolicyName(roleOf(c), connProm))
			if err != nil {
				return false, err.Error()
			}
			e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
			action, _, _ := unstructured.NestedString(p.Object, "spec", "traffic", "authorization", "action")
			list := f.expression(t, routes.MCPRouteName(roleOf(c), connProm))
			return slices.Equal(e, []string{routes.CallsExpression(rule.CEL())}) && action == "Require" && list == "false", fmt.Sprint(action, " ", list, " ", e)
		})
	}
	carries(string(shop))
	if msg := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionConnectorsReady).Message; !strings.Contains(msg, "metrics connector prometheus is not queried: ") {
		t.Errorf("ConnectorsReady message = %q", msg)
	}
	if got := f.agentTools(t); strings.Contains(got, connProm) || strings.Contains(got, collect.QueryTool) {
		t.Errorf("the agent is given the metrics connector: %s", got)
	}
	f.update(t, c.Name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, billing} })
	carries(string(shop), string(billing))
}

// The metrics route always carries the rule of the Coach's scope, and
// admits the query tool only while the gateway enforces that very rule and
// a review has proven it (spec 19 §11).
func TestMetricsRoute(t *testing.T) {
	const review = "review r"
	c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns}
	c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, billing}
	rule, err := collect.CallRule([]string{string(billing), string(shop)})
	if err != nil {
		t.Fatal(err)
	}
	older, err := collect.CallRule([]string{string(shop)})
	if err != nil {
		t.Fatal(err)
	}
	// policy is the rule on the gateway, with its verdict.
	policy := func(rule, accepted, attached string, observed int64) *unstructured.Unstructured {
		condition := func(kind, status string) any {
			o, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&metav1.Condition{Type: kind, Status: metav1.ConditionStatus(status), ObservedGeneration: observed})
			if err != nil {
				t.Fatal(err)
			}
			return o
		}
		conditions := []any{condition(conditionAccepted, accepted), condition("Attached", attached)}
		p := &unstructured.Unstructured{Object: map[string]any{
			"spec":      map[string]any{"traffic": map[string]any{"authorization": map[string]any{"policy": map[string]any{"matchExpressions": []any{routes.CallsExpression(rule)}}}}},
			statusField: map[string]any{"ancestors": []any{map[string]any{"conditions": conditions}}},
		}}
		p.SetGroupVersionKind(routes.PolicyGVK)
		p.SetNamespace(ns)
		p.SetName(routes.CallsPolicyName(roleOf(c), connProm))
		p.SetGeneration(2)
		return p
	}
	good := policy(rule.CEL(), "True", "True", 2)
	proven := callrule.Record{Run: review, Proven: true}
	query := tools([]string{collect.QueryTool, queryRange})
	const noTool = "has no read tool execute_query"
	for _, tc := range []struct {
		name    string
		tools   []v1alpha1.ToolStatus
		policy  *unstructured.Unstructured
		last    *callrule.Record
		route   bool
		problem string
	}{
		{"enforced and proven", query, good, &proven, true, ""},
		{"nothing proves it", query, good, nil, true, "is not proven yet"},
		{"no review yet", query, good, &callrule.Record{}, true, "is not proven yet"},
		{"a canary let through", query, good, &callrule.Record{Run: review, Reason: callrule.LetThrough}, true, review + ": " + callrule.LetThrough},
		{"a canary unanswered", query, good, &callrule.Record{Run: review, Reason: callrule.NotChecked}, true, callrule.NotChecked},
		{"a canary refused by the tool list", query, good, &callrule.Record{Run: review, Reason: callrule.CanaryClosed}, true, callrule.CanaryClosed},
		{"no rule on the gateway", query, nil, &proven, true, "is not enforced yet"},
		{"not accepted", query, policy(rule.CEL(), "False", "True", 2), &proven, true, "does not enforce"},
		{"not attached", query, policy(rule.CEL(), "True", "False", 2), &proven, true, "does not enforce"},
		{"a verdict on an older generation", query, policy(rule.CEL(), "True", "True", 1), &proven, true, "not enforce"},
		{"the rule of an older scope", query, policy(older.CEL(), "True", "True", 2), &proven, true, "is not enforced yet"},
		{"never discovered", nil, good, &proven, false, "never discovered"},
		{"no query tool", tools([]string{queryRange}), good, &proven, false, noTool},
		{"a query tool that returns content", tools([]string{collect.QueryTool}, collect.QueryTool), good, &proven, false, noTool},
		{"a query tool classed act", []v1alpha1.ToolStatus{{Name: collect.QueryTool, Class: v1alpha1.ToolAct}}, good, &proven, false, noTool},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(runtime.NewScheme())
			if tc.policy != nil {
				b = b.WithObjects(tc.policy.DeepCopy())
			}
			r := &Reconciler{Client: b.Build()}
			if tc.last != nil {
				r.MetricsProof = func(_ context.Context, _ *v1alpha1.TakeCareCoach, connector, asked string) (callrule.Record, error) {
					if connector != connProm || asked != rule.CEL() {
						t.Errorf("the proof asked for %s is of another rule", connector)
					}
					return *tc.last, nil
				}
			}
			conn := &v1alpha1.TakeCareConnector{Name: connProm, Namespace: ns}
			conn.Status.Tools = tc.tools
			m, problem, err := r.metricsRoute(t.Context(), c, conn)
			if err != nil {
				t.Fatal(err)
			}
			if (problem == "") != (tc.problem == "") || !strings.Contains(problem, tc.problem) {
				t.Errorf("problem %q, want %q", problem, tc.problem)
			}
			if (m != nil) != tc.route {
				t.Fatalf("route %+v, want one: %t", m, tc.route)
			}
			if m == nil {
				return
			}
			var want []string
			if tc.problem == "" {
				want = []string{collect.QueryTool}
			}
			if m.CallRule != rule.CEL() || !slices.Equal(m.Tools, want) {
				t.Errorf("tools %v under the scope's rule: %t; want %v", m.Tools, m.CallRule == rule.CEL(), want)
			}
		})
	}
}
