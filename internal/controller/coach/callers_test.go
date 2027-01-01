// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

var (
	testOperator = bib.Subject(ns, "takecare-operator")
	testAgent    = bib.Subject(engineNS, coachAgent)
	testKeys     = bib.Keys{Issuer: "https://kubernetes.default.svc.cluster.local", JWKS: `{"keys":[]}`}
)

func testBib() *roleagent.Bib {
	return &roleagent.Bib{Keys: func() bib.Keys { return testKeys }, Operator: testOperator}
}

// callersPolicy is the policy on who calls the Coach's metrics route.
func callersPolicy(c *v1alpha1.TakeCareCoach, subjects ...string) *unstructured.Unstructured {
	return bib.AgentPolicy(ns, routes.MCPRouteName(roleOf(c), connProm), testKeys, subjects)
}

// onRoute is a policy's target: the route of that name.
func onRoute(name string) map[string]any {
	return map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", nameField: name}
}

// callsPolicy is the policy with the argument rule on that route.
func callsPolicy(c *v1alpha1.TakeCareCoach, rule string) *unstructured.Unstructured {
	target := onRoute(routes.MCPRouteName(roleOf(c), connProm))
	p := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"targetRefs": []any{target}, "traffic": map[string]any{"authorization": map[string]any{
		"action": "Require", "policy": map[string]any{"matchExpressions": []any{routes.CallsExpression(rule)}},
	}}}}}
	p.SetGroupVersionKind(routes.PolicyGVK)
	p.SetNamespace(ns)
	p.SetName(routes.CallsPolicyName(roleOf(c), connProm))
	p.SetUID("uid-rule")
	return p
}

// sortedScope are the names of the Coach's namespaces, sorted.
func sortedScope(c *v1alpha1.TakeCareCoach) []string {
	out := make([]string, 0, len(c.Spec.Scope.Namespaces))
	for _, ns := range c.Spec.Scope.Namespaces {
		out = append(out, string(ns))
	}
	slices.Sort(out)
	return out
}

// reads binds a cluster connector to the Coach, which declares these
// namespaces and was never Ready.
func reads(c *v1alpha1.TakeCareCoach, namespaces ...v1alpha1.Namespace) *v1alpha1.TakeCareConnector {
	c.Spec.Connectors.Cluster = []string{connK8s}
	conn := &v1alpha1.TakeCareConnector{Name: connK8s, Namespace: ns}
	conn.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}
	conn.Spec.Kubernetes = &v1alpha1.KubernetesSpec{Namespaces: namespaces}
	return conn
}

// digestOf is the digest of the rule on the Coach's metrics route.
func digestOf(t *testing.T, r client.Reader, c *v1alpha1.TakeCareCoach, connector string) string {
	t.Helper()
	rule, err := collect.CallRule(sortedScope(c))
	if err != nil {
		t.Fatal(err)
	}
	st, _, err := routes.ReadCallRule(t.Context(), r, roleOf(c), connector, rule.CEL())
	if err != nil {
		t.Fatal(err)
	}
	return st.Digest
}

// checked is an ended review of the Coach whose canaries met the rule of a
// digest, at a time.
func checked(c *v1alpha1.TakeCareCoach, name, connector, digest string, v v1alpha1.MetricsRouteVerdict, at time.Time) *v1alpha1.TakeCarePeakReview {
	rv := &v1alpha1.TakeCarePeakReview{Name: name, Namespace: ns, UID: types.UID("uid-" + name), OwnerReferences: []metav1.OwnerReference{*ownerRef(c)}}
	rv.Spec.CoachRef = v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: c.Name}
	rv.Status.Phase = v1alpha1.RunCompleted
	rv.Status.MetricsRoute = &v1alpha1.MetricsRouteProof{Connector: connector, RuleDigest: digest, Verdict: v, CheckedAt: metav1.NewTime(at)}
	return rv
}

// policyScheme is the scheme of a fake API server with the Coach's kinds,
// the gateway's policies left unstructured.
func policyScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// A condition's status.
const yes, no = string(metav1.ConditionTrue), string(metav1.ConditionFalse)

// says writes the gateway's verdict in a policy's status.
func says(p *unstructured.Unstructured, accepted, reason, attached string, generation int64) {
	verdict := []metav1.Condition{
		{Type: conditionAccepted, Status: metav1.ConditionStatus(accepted), Reason: reason},
		{Type: "Attached", Status: metav1.ConditionStatus(attached), Reason: "Attached"},
	}
	written := make([]any, 0, len(verdict))
	for _, v := range verdict {
		v.ObservedGeneration, v.LastTransitionTime = generation, metav1.Unix(1797768000, 0)
		o, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&v)
		if err != nil {
			panic(err) // a condition always converts
		}
		written = append(written, o)
	}
	p.Object[statusField] = map[string]any{"ancestors": []any{map[string]any{
		"ancestorRef": map[string]any{nameField: gatewayName}, "controllerName": "agentgateway.dev/agentgateway", "conditions": written,
	}}}
}

// operatorAlone is that policy in force for the operator alone.
func operatorAlone(c *v1alpha1.TakeCareCoach) *unstructured.Unstructured {
	p := callersPolicy(c, testOperator)
	p.SetGeneration(1)
	says(p, yes, conditionAccepted, yes, 1)
	return p
}

// A proven rule does not open the metrics route by itself: the gateway
// must admit the operator alone on it, by a policy accepted whole and
// attached at its generation (spec 19 §11).
func TestMetricsRouteCallers(t *testing.T) {
	c := &v1alpha1.TakeCareCoach{Name: coachName, Namespace: ns}
	c.Spec.Scope.Namespaces = []v1alpha1.Namespace{shop}
	places := reads(c, shop)
	rule, err := collect.CallRule([]string{string(shop)})
	if err != nil {
		t.Fatal(err)
	}
	calls := callsPolicy(c, rule.CEL())
	calls.SetGeneration(1)
	says(calls, yes, conditionAccepted, yes, 1)
	with := func(subjects []string, accepted, reason, attached string, generation int64) *unstructured.Unstructured {
		p := callersPolicy(c, subjects...)
		p.SetGeneration(2)
		says(p, accepted, reason, attached, generation)
		return p
	}
	operator := []string{testOperator}
	allow := with(operator, yes, conditionAccepted, yes, 2)
	if err := unstructured.SetNestedField(allow.Object, "Allow", "spec", "traffic", "authorization", "action"); err != nil {
		t.Fatal(err)
	}
	changed := func(value any, field ...string) *unstructured.Unstructured {
		p := with(operator, yes, conditionAccepted, yes, 2)
		if err := unstructured.SetNestedField(p.Object, value, field...); err != nil {
			t.Fatal(err)
		}
		return p
	}
	issuer := with(operator, yes, conditionAccepted, yes, 2)
	providers, _, _ := unstructured.NestedSlice(issuer.Object, "spec", "traffic", "jwtAuthentication", "providers")
	providers[0].(map[string]any)["audiences"] = []any{"elsewhere"}
	rotated := testBib()
	rotated.Keys = func() bib.Keys { return bib.Keys{Issuer: testKeys.Issuer, JWKS: `{"keys":[{}]}`} }
	unknown := testBib()
	unknown.Keys = func() bib.Keys { return bib.Keys{} }
	nobody := testBib()
	nobody.Operator = ""
	const notAlone, notChecked, notYet = "does not admit the operator alone yet", "are not checked", "yet"
	for name, tc := range map[string]struct {
		bib     *roleagent.Bib
		policy  *unstructured.Unstructured
		problem string
	}{
		"the operator alone":              {testBib(), with(operator, yes, conditionAccepted, yes, 2), ""},
		"under keys that changed since":   {rotated, with(operator, yes, conditionAccepted, yes, 2), ""},
		"no policy":                       {testBib(), nil, notAlone},
		"the agent, as in its own slot":   {testBib(), with([]string{testAgent}, yes, conditionAccepted, yes, 2), notAlone},
		"the agent beside the operator":   {testBib(), with([]string{testAgent, testOperator}, yes, conditionAccepted, yes, 2), notAlone},
		"a policy that does not require":  {testBib(), allow, notAlone},
		"on another route":                {testBib(), changed([]any{onRoute("other")}, "spec", "targetRefs"), notAlone},
		"on two routes":                   {testBib(), changed([]any{onRoute(routes.MCPRouteName(roleOf(c), connProm)), onRoute("other")}, "spec", "targetRefs"), notAlone},
		"a token that is optional":        {testBib(), changed("Permissive", "spec", "traffic", "jwtAuthentication", "mode"), notAlone},
		"another audience":                {testBib(), changed(providers, "spec", "traffic", "jwtAuthentication", "providers"), notAlone},
		"nobody, for want of keys":        {testBib(), bib.AgentPolicy(ns, routes.MCPRouteName(roleOf(c), connProm), bib.Keys{}, operator), notAlone},
		"not judged at its generation":    {testBib(), with(operator, yes, conditionAccepted, yes, 1), notYet},
		"refused":                         {testBib(), with(operator, no, "Invalid", yes, 2), "refuses"},
		"accepted in part":                {testBib(), with(operator, yes, "PartiallyValid", yes, 2), "refuses"},
		"on no route":                     {testBib(), with(operator, yes, conditionAccepted, no, 2), "has not attached"},
		"no check of the callers":         {nil, with(operator, yes, conditionAccepted, yes, 2), notChecked},
		"keys not known":                  {unknown, with(operator, yes, conditionAccepted, yes, 2), notChecked},
		"an operator that has no subject": {nobody, with(operator, yes, conditionAccepted, yes, 2), notChecked},
	} {
		t.Run(name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(policyScheme(t)).WithObjects(calls.DeepCopy(), places.DeepCopy())
			if tc.policy != nil {
				b = b.WithObjects(tc.policy)
			}
			r := &Reconciler{Client: b.Build(), Bib: tc.bib}
			if err := r.Create(t.Context(), checked(c, "r", connProm, digestOf(t, r.Client, c, connProm), v1alpha1.MetricsRouteProven, time.Now())); err != nil {
				t.Fatal(err)
			}
			conn := &v1alpha1.TakeCareConnector{Name: connProm, Namespace: ns}
			conn.Status.Tools = tools([]string{collect.QueryTool})
			m, state, err := r.metricsRoute(t.Context(), c, conn)
			if err != nil {
				t.Fatal(err)
			}
			problem := state.Problem
			if (problem == "") != (tc.problem == "") || !strings.Contains(problem, tc.problem) || (len(m.Tools) == 0) != (tc.problem != "") {
				t.Errorf("tools %v, problem %q; want %q", m.Tools, problem, tc.problem)
			}
		})
	}
}

// The policy that admits the operator alone comes with the metrics route,
// whatever the agent's state, and the route opens after it only: on a
// Coach without a model, whose agent is never rendered; when it loses its
// route and regains it; and when the connector was one of its agent's,
// whose policy admits the agent.
func TestCallersBeforeTools(t *testing.T) {
	t.Parallel()
	const coachName = "callers"
	f := start(t, func(r *Reconciler) { r.Bib = testBib() })
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	query := tools([]string{collect.QueryTool})
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, query, true)
	f.coach(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Model = &v1alpha1.ModelRef{Name: "gone"} })
	f.waitCondition(t, coachName, v1alpha1.ConditionEngineReady, metav1.ConditionFalse, ReasonNotRendered)
	role := roleOf(f.getCoach(t, coachName))
	route := func(connector string) string { return routes.MCPRouteName(role, connector) }

	// callers are what a route's policy admits.
	callers := func(connector string) string {
		p, err := f.get(routes.PolicyGVK, ns, route(connector)+bib.PolicySuffix)
		if err != nil {
			return err.Error()
		}
		e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
		return strings.Join(e, " && ")
	}
	enforce := func(name string) {
		t.Helper()
		var p *unstructured.Unstructured
		eventually(t, name, func() (bool, string) {
			var err error
			p, err = f.get(routes.PolicyGVK, ns, name)
			return err == nil, name
		})
		if err := testenv.UpdateStatus(context.Background(), f.c, p, func(p *unstructured.Unstructured) {
			says(p, yes, conditionAccepted, yes, p.GetGeneration())
		}); err != nil {
			t.Fatal(err)
		}
	}
	// prove leaves a review whose canaries the rule on the route refused.
	// Each is a second after the one before: the API keeps whole seconds, and of
	// two proofs in one second lastProof cannot tell which came last.
	proofs, proved := 0, time.Now()
	prove := func(connector string) {
		t.Helper()
		proofs++
		c := f.getCoach(t, coachName)
		rv := checked(c, fmt.Sprintf("proof-%d", proofs), connector, digestOf(t, f.c, c, connector), v1alpha1.MetricsRouteProven, proved.Add(time.Duration(proofs)*time.Second))
		done := rv.Status
		rv.UID = ""
		if err := f.c.Create(context.Background(), rv); err != nil {
			t.Fatal(err)
		}
		if err := testenv.UpdateStatus(context.Background(), f.c, rv, func(rv *v1alpha1.TakeCarePeakReview) { rv.Status = done }); err != nil {
			t.Fatal(err)
		}
	}
	// opens checks the way to an open route: the rule enforced, the
	// operator's policy there, and no tool until the gateway enforces it.
	opens := func(connector string) {
		t.Helper()
		enforce(routes.CallsPolicyName(role, connector))
		prove(connector)
		eventually(t, "the operator alone on "+connector, func() (bool, string) {
			got := callers(connector)
			return got == bib.AgentExpression(testKeys.Issuer, []string{testOperator}), got
		})
		f.waitMessage(t, coachName, ReasonConnectorsDegraded, "the gateway has not accepted the Bib policy "+route(connector)+bib.PolicySuffix+" yet")
		if got := f.expression(t, route(connector)); got != routes.Expression(nil) {
			t.Errorf("%s admits %s before its callers are checked", connector, got)
		}
		enforce(route(connector) + bib.PolicySuffix)
		eventually(t, "the open route to "+connector, func() (bool, string) {
			got := f.expression(t, route(connector))
			return got == routes.Expression([]string{collect.QueryTool}), got
		})
	}
	opens(connProm)

	// Its tools gone, the route goes with its policies; back, it is closed
	// until they are enforced again.
	discovered := func(name string, found []v1alpha1.ToolStatus) {
		t.Helper()
		conn := &v1alpha1.TakeCareConnector{Name: name, Namespace: ns}
		if err := testenv.UpdateStatus(context.Background(), f.c, conn, func(c *v1alpha1.TakeCareConnector) { c.Status.Tools = found }); err != nil {
			t.Fatal(err)
		}
	}
	discovered(connProm, nil)
	eventually(t, "no route to prometheus", func() (bool, string) {
		got := f.roleObjects(t, coachName)
		return !slices.ContainsFunc(got, func(o string) bool { return strings.Contains(o, connProm) }), strings.Join(got, " ")
	})
	discovered(connProm, query)
	opens(connProm)

	// A connector of the agent's, whose policy admits the agent, becomes the
	// metrics one while the agent is not rendered.
	f.connector(t, connDep, v1alpha1.ConnectorChanges, append(tools([]string{listDeployments}), query...), true)
	both := &v1alpha1.TakeCareConnector{Name: connDep, Namespace: ns}
	if err := testenv.Update(context.Background(), f.c, both, func(c *v1alpha1.TakeCareConnector) {
		c.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorChanges, v1alpha1.ConnectorMetrics}
	}); err != nil {
		t.Fatal(err)
	}
	f.update(t, coachName, func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Changes = []string{connDep} })
	eventually(t, "the agent's route to "+connDep, func() (bool, string) {
		got := f.expression(t, route(connDep))
		return strings.Contains(got, listDeployments), got
	})
	// Its policy admits the operator too, as when it was bound as cluster:
	// the operator goes, though the agent is not rendered.
	agent := bib.Subject(engineNS, v1alpha1.CoachAgentPrefix+coachName)
	if err := routes.ApplyBib(context.Background(), f.c, role, bib.AgentPolicy(ns, route(connDep), testKeys, []string{testOperator, agent})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the agent alone on "+connDep, func() (bool, string) {
		got := callers(connDep)
		return got == bib.AgentExpression(testKeys.Issuer, []string{agent}), got
	})
	enforce(route(connDep) + bib.PolicySuffix)
	f.update(t, coachName, func(c *v1alpha1.TakeCareCoach) {
		c.Spec.Connectors.Changes, c.Spec.Connectors.Metrics = nil, connDep
	})
	opens(connDep)
}
