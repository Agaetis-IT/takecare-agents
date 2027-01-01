// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// The rule's policy holds every namespace admitted since the last proof,
// the newest scope's first, and at most what the canaries can try.
func TestNamespacesAdmittedSinceTheProof(t *testing.T) {
	many := make([]string, 0, 300)
	for i := range 300 {
		many = append(many, fmt.Sprintf("ns-%03d", i))
	}
	for name, tc := range map[string]struct {
		scope, before []string
		want          []string
	}{
		"a first scope":        {[]string{"a", "b"}, nil, []string{"a", "b"}},
		"narrowed":             {[]string{"a"}, []string{"a", "b"}, []string{"a", "b"}},
		"narrowed, then moved": {[]string{"c"}, []string{"a", "b"}, []string{"c", "a", "b"}},
		"moved again":          {[]string{"d"}, []string{"c", "a", "b"}, []string{"d", "c", "a", "b"}},
		"widened back":         {[]string{"a", "b"}, []string{"a", "b"}, []string{"a", "b"}},
		"written twice":        {[]string{"a"}, []string{"b", "b"}, []string{"a", "b"}},
		"past the bound":       {[]string{"a"}, many, append([]string{"a"}, many[:callrule.MaxGone]...)},
	} {
		if got := admittedSince(tc.scope, tc.before); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// The metrics route admits the namespaces of the scope that the cluster
// connectors declare, Ready or not, and no other; with none, there is no
// route (spec 19 §11).
func TestTheMetricsRouteAdmitsTheCoveredNamespaces(t *testing.T) {
	for name, tc := range map[string]struct {
		declared []v1alpha1.Namespace
		want     []string
	}{
		"all of the scope, and more": {[]v1alpha1.Namespace{elsewhere, shop, billing}, []string{string(billing), string(shop)}},
		"a part of it":               {[]v1alpha1.Namespace{shop, elsewhere}, []string{string(shop)}},
		"none of it":                 {[]v1alpha1.Namespace{elsewhere}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns}
			c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, billing}
			places := reads(c, tc.declared...)
			c.Spec.Connectors.Cluster = append(c.Spec.Connectors.Cluster, "missing", connProm)
			conn := &v1alpha1.TakeCareConnector{Name: connProm, Namespace: ns}
			conn.Status.Tools = tools([]string{collect.QueryTool})
			r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(policyScheme(t)).WithObjects(operatorAlone(c), places, conn.DeepCopy()).Build(), Bib: testBib()}
			m, state, err := r.metricsRoute(t.Context(), c, conn)
			switch {
			case err != nil:
				t.Fatal(err)
			case tc.want == nil:
				if m != nil || !strings.Contains(state.Problem, "no cluster connector of the Coach declares a namespace of its scope") {
					t.Errorf("route %+v, problem %q", m, state.Problem)
				}
				return
			}
			rule, err := collect.CallRule(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if m == nil || m.CallRule != rule.CEL() || !slices.Equal(m.CallNamespaces, tc.want) {
				t.Errorf("route %+v, want the rule of %v", m, tc.want)
			}
		})
	}
}

// The metrics route always carries the rule of the Coach's scope, and
// admits the query tool only while the gateway enforces that very rule and
// a review has proven it (spec 19 §11).
func TestMetricsRoute(t *testing.T) {
	const review = "review r"
	c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns}
	c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop, billing}
	places := reads(c, billing, shop)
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
		p := callsPolicy(c, rule)
		p.SetGeneration(2)
		says(p, accepted, "", attached, observed)
		return p
	}
	good := policy(rule.CEL(), "True", "True", 2)
	at := time.Now().Truncate(time.Second)
	digest := digestOf(t, fake.NewClientBuilder().WithScheme(policyScheme(t)).WithObjects(good.DeepCopy()).Build(), c, connProm)
	met := func(name string, v v1alpha1.MetricsRouteVerdict, after time.Duration) *v1alpha1.TakeCarePeakReview {
		return checked(c, name, connProm, digest, v, at.Add(after))
	}
	one := func(v v1alpha1.MetricsRouteVerdict) []*v1alpha1.TakeCarePeakReview {
		return []*v1alpha1.TakeCarePeakReview{met("r", v, 0)}
	}
	proven := one(v1alpha1.MetricsRouteProven)
	with := func(change func(*v1alpha1.TakeCarePeakReview)) []*v1alpha1.TakeCarePeakReview {
		rv := met("r", v1alpha1.MetricsRouteProven, 0)
		change(rv)
		return []*v1alpha1.TakeCarePeakReview{rv}
	}
	const unproven = "is not proven yet"
	query := tools([]string{collect.QueryTool, queryRange})
	const noTool = "has no read tool execute_query"
	for _, tc := range []struct {
		name    string
		tools   []v1alpha1.ToolStatus
		policy  *unstructured.Unstructured
		reviews []*v1alpha1.TakeCarePeakReview
		route   bool
		problem string
	}{
		{"enforced and proven", query, good, proven, true, ""},
		{"no review yet", query, good, nil, true, unproven},
		{"a canary let through", query, good, one(v1alpha1.MetricsRouteLetThrough), true, review + ": " + callrule.LetThrough},
		{"a canary unanswered", query, good, one(v1alpha1.MetricsRouteNotChecked), true, callrule.NotChecked},
		{"a canary refused by the tool list", query, good, one(v1alpha1.MetricsRouteToolListRefused), true, callrule.CanaryClosed},
		{"a proof while its review runs", query, good, with(func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunRunning }), true, ""},
		{"a proof whose review failed", query, good, with(func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.Phase = v1alpha1.RunFailed }), true, ""},
		{"a proof of another rule", query, good, with(func(rv *v1alpha1.TakeCarePeakReview) {
			rv.Status.MetricsRoute.RuleDigest = "sha256:" + strings.Repeat("0", 64)
		}), true, unproven},
		{"a proof on another connector", query, good, with(func(rv *v1alpha1.TakeCarePeakReview) { rv.Status.MetricsRoute.Connector = connDep }), true, unproven},
		{"the proof of a review nobody controls", query, good, with(func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = nil; rv.Status.Phase = "" }), true, unproven},
		{"let through since its proof", query, good, []*v1alpha1.TakeCarePeakReview{
			met("a", v1alpha1.MetricsRouteProven, 0), met("b", v1alpha1.MetricsRouteLetThrough, time.Second)}, true, callrule.LetThrough},
		{"proven since it was let through", query, good, []*v1alpha1.TakeCarePeakReview{
			met("a", v1alpha1.MetricsRouteProven, time.Second), met("b", v1alpha1.MetricsRouteLetThrough, 0)}, true, ""},
		{"both in one second, the proof first", query, good, []*v1alpha1.TakeCarePeakReview{
			met("a", v1alpha1.MetricsRouteProven, 0), met("b", v1alpha1.MetricsRouteNotChecked, 0)}, true, callrule.NotChecked},
		{"both in one second, the proof last", query, good, []*v1alpha1.TakeCarePeakReview{
			met("a", v1alpha1.MetricsRouteNotChecked, 0), met("b", v1alpha1.MetricsRouteProven, 0)}, true, callrule.NotChecked},
		{"no rule on the gateway", query, nil, proven, true, "is not enforced yet"},
		{"not accepted", query, policy(rule.CEL(), "False", "True", 2), proven, true, "does not enforce"},
		{"not attached", query, policy(rule.CEL(), "True", "False", 2), proven, true, "does not enforce"},
		{"a verdict on an older generation", query, policy(rule.CEL(), "True", "True", 1), proven, true, "not enforce"},
		{"the rule of an older scope", query, policy(older.CEL(), "True", "True", 2), proven, true, "is not enforced yet"},
		{"never discovered", nil, good, proven, false, "never discovered"},
		{"no query tool", tools([]string{queryRange}), good, proven, false, noTool},
		{"a query tool that returns content", tools([]string{collect.QueryTool}, collect.QueryTool), good, proven, false, noTool},
		{"a query tool classed act", []v1alpha1.ToolStatus{{Name: collect.QueryTool, Class: v1alpha1.ToolAct}}, good, proven, false, noTool},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(policyScheme(t)).WithObjects(operatorAlone(c), places.DeepCopy())
			if tc.policy != nil {
				b = b.WithObjects(tc.policy.DeepCopy())
			}
			for _, rv := range tc.reviews {
				b = b.WithObjects(rv.DeepCopy())
			}
			r := &Reconciler{Client: b.Build(), Bib: testBib()}
			conn := &v1alpha1.TakeCareConnector{Name: connProm, Namespace: ns}
			conn.Status.Tools = tc.tools
			m, state, err := r.metricsRoute(t.Context(), c, conn)
			if err != nil {
				t.Fatal(err)
			}
			problem := state.Problem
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
