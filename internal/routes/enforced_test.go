// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// onRoute is the target of a policy on a connector's route.
func onRoute(role Role, connector string) map[string]any {
	return map[string]any{keyGroup: gatewayAPIGroup, keyKind: HTTPRouteGVK.Kind, keyName: MCPRouteName(role, connector)}
}

// A policy the gateway enforces protects the route only when it requires
// its expression there and nowhere else, whether it is the argument rule
// or the tool list. The rule's digest names one policy, generation and
// expression.
func TestPolicyOnItsRoute(t *testing.T) {
	const connector, rule, generation = "prometheus", "mcp.tool.name == \"q\"", int64(3)
	role := Role{Kind: "coach", Name: "coach", Namespace: ns}
	calls := func(p *unstructured.Unstructured) (bool, string, error) {
		return CallRuleEnforced(t.Context(), fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(p).Build(), role, connector, rule)
	}
	list := func(tools ...string) func(p *unstructured.Unstructured) (bool, string, error) {
		return func(p *unstructured.Unstructured) (bool, string, error) {
			return ToolListEnforced(t.Context(), fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(p).Build(), role, connector, tools)
		}
	}
	authorization := map[string][]string{
		CallsPolicyName(role, connector): {"spec", "traffic", "authorization"},
		MCPPolicyName(role, connector):   {"spec", "backend", "mcp", "authorization"},
	}
	policy := func(name, expression string) *unstructured.Unstructured {
		p := role.object(PolicyGVK, name)
		p.SetUID("uid-1")
		p.SetGeneration(generation)
		p.Object["spec"] = map[string]any{"targetRefs": []any{onRoute(role, connector)}}
		if err := unstructured.SetNestedMap(p.Object, map[string]any{
			"action": actionRequire, "policy": map[string]any{"matchExpressions": []any{expression}},
		}, authorization[name]...); err != nil {
			t.Fatal(err)
		}
		var conditions []any
		for _, typ := range []string{"Accepted", "Attached"} {
			conditions = append(conditions, map[string]any{"type": typ, "status": "True", "reason": typ, "message": "", "observedGeneration": generation})
		}
		p.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": conditions}}}
		return p
	}
	set := func(value any, field ...string) func(*unstructured.Unstructured) {
		return func(p *unstructured.Unstructured) {
			if err := unstructured.SetNestedField(p.Object, value, field...); err != nil {
				t.Fatal(err)
			}
		}
	}
	other := onRoute(role, "other")
	for _, on := range []struct {
		name, policy, expression string
		enforced                 func(*unstructured.Unstructured) (bool, string, error)
	}{
		{"the rule", CallsPolicyName(role, connector), CallsExpression(rule), calls},
		{"the tool list", MCPPolicyName(role, connector), Expression([]string{"q"}), list("q")},
		{"the closed tool list", MCPPolicyName(role, connector), Expression(nil), list()},
	} {
		field := authorization[on.policy]
		for name, tc := range map[string]struct {
			change func(*unstructured.Unstructured)
			want   bool
		}{
			"as rendered":      {func(*unstructured.Unstructured) {}, true},
			"on another route": {set([]any{other}, "spec", "targetRefs"), false},
			"on two routes":    {set([]any{onRoute(role, connector), other}, "spec", "targetRefs"), false},
			"on no route":      {func(p *unstructured.Unstructured) { unstructured.RemoveNestedField(p.Object, "spec", "targetRefs") }, false},
			"allowed":          {set("Allow", append(field[:len(field):len(field)], "action")...), false},
			"without action": {func(p *unstructured.Unstructured) {
				unstructured.RemoveNestedField(p.Object, append(field[:len(field):len(field)], "action")...)
			}, false},
			"one of two":         {set([]any{on.expression, "true"}, append(field[:len(field):len(field)], "policy", "matchExpressions")...), false},
			"another expression": {set([]any{"true"}, append(field[:len(field):len(field)], "policy", "matchExpressions")...), false},
			"never attached":     {set([]any{}, "status", "ancestors"), false},
		} {
			t.Run(on.name+" "+name, func(t *testing.T) {
				p := policy(on.policy, on.expression)
				tc.change(p)
				if ok, problem, err := on.enforced(p); err != nil || ok != tc.want || (problem == "") != tc.want {
					t.Errorf("enforced = %t, %q, %v; want %t", ok, problem, err, tc.want)
				}
			})
		}
	}

	digest := func(rule string, change func(*unstructured.Unstructured)) string {
		p := policy(CallsPolicyName(role, connector), CallsExpression(rule))
		change(p)
		st, _, err := ReadCallRule(t.Context(), fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(p).Build(), role, connector, rule)
		if err != nil {
			t.Fatal(err)
		}
		return st.Digest
	}
	same := func(*unstructured.Unstructured) {}
	seen := map[string]bool{
		digest(rule, same): true,
		digest(rule, func(p *unstructured.Unstructured) { p.SetUID("uid-2") }):               true,
		digest(rule, func(p *unstructured.Unstructured) { p.SetGeneration(generation + 1) }): true,
		digest("true", same): true,
	}
	if len(seen) != 4 || seen[""] || digest(rule, same) != digest(rule, func(p *unstructured.Unstructured) {
		p.SetAnnotations(map[string]string{CallNamespacesAnnotation: "a,b"})
	}) {
		t.Errorf("digests %v: want one per UID, generation and expression, whatever the annotation", seen)
	}
}

// The gateway's verdict counts only on the rule the caller renders, at the
// policy's current generation, Accepted and Attached both (spec 12 §6.4,
// spec 10 §8): anything else fails closed.
func TestCallRuleEnforced(t *testing.T) {
	const (
		rule       = `!has(mcp.tool) || mcp.tool.name == "propose_change"`
		generation = int64(3)
		connector  = "code-propose"
	)
	role := Role{Kind: "mecano", Name: "mecano", Namespace: ns}
	pending := "the argument rule on code-propose's route is not enforced yet"
	cond := func(typ, status string, observed any) map[string]any {
		c := map[string]any{"type": typ, "status": status, "reason": typ, "message": ""}
		if observed != nil {
			c["observedGeneration"] = observed
		}
		return c
	}
	ancestor := func(conds ...map[string]any) map[string]any {
		list := make([]any, 0, len(conds))
		for _, c := range conds {
			list = append(list, c)
		}
		return map[string]any{
			"ancestorRef":    map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gatewayName},
			"controllerName": "agentgateway.dev/agentgateway",
			"conditions":     list,
		}
	}
	for _, tc := range []struct {
		name      string
		rendered  string // the rule the policy carries, "" for no policy
		ancestors []any
		want      bool
		problem   string
	}{
		{"no policy", "", nil, false, pending},
		{"no verdict yet", rule, nil, false, pending},
		{"accepted and attached now", rule,
			[]any{ancestor(cond("Accepted", "True", generation), cond("Attached", "True", generation))}, true, ""},
		{"accepted on one ancestor, attached on another", rule,
			[]any{ancestor(cond("Accepted", "True", generation)), ancestor(cond("Attached", "True", generation))}, true, ""},
		// The verdict on the previous generation is on the previous rule.
		{"accepted and attached at an older generation", rule,
			[]any{ancestor(cond("Accepted", "True", generation-1), cond("Attached", "True", generation-1))}, false, pending},
		{"attached at an older generation", rule,
			[]any{ancestor(cond("Accepted", "True", generation), cond("Attached", "True", generation-1))}, false, pending},
		{"no observedGeneration", rule,
			[]any{ancestor(cond("Accepted", "True", nil), cond("Attached", "True", nil))}, false, pending},
		{"a refusal at an older generation", rule,
			[]any{ancestor(cond("Accepted", "False", generation-1), cond("Attached", "True", generation))}, false, pending},
		// The policy still carries another rule: the caller is about to
		// render its own, which the gateway has not read.
		{"another rule, accepted and attached", `!has(mcp.tool)`,
			[]any{ancestor(cond("Accepted", "True", generation), cond("Attached", "True", generation))}, false, pending},
		// An accepted rule that is not attached protects nothing.
		{"accepted, never attached", rule,
			[]any{ancestor(cond("Accepted", "True", generation))}, false, pending},
		{"attached, never accepted", rule,
			[]any{ancestor(cond("Attached", "True", generation))}, false, pending},
		{"refused now", rule,
			[]any{ancestor(cond("Accepted", "False", generation), cond("Attached", "True", generation))}, false,
			"the gateway does not enforce the argument rule on code-propose's route: Accepted Accepted"},
		{"accepted in part", rule,
			[]any{ancestor(map[string]any{"type": "Accepted", "status": "True", "reason": "PartiallyValid", "message": "", "observedGeneration": generation}, cond("Attached", "True", generation))}, false,
			"the gateway does not enforce the argument rule on code-propose's route: Accepted PartiallyValid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(runtime.NewScheme())
			if tc.rendered != "" {
				policy := role.object(PolicyGVK, CallsPolicyName(role, connector))
				policy.SetGeneration(generation)
				policy.Object["spec"] = map[string]any{"targetRefs": []any{onRoute(role, connector)}, "traffic": map[string]any{"authorization": map[string]any{
					"action": actionRequire, "policy": map[string]any{"matchExpressions": []any{CallsExpression(tc.rendered)}},
				}}}
				if tc.ancestors != nil {
					policy.Object["status"] = map[string]any{"ancestors": tc.ancestors}
				}
				b = b.WithObjects(policy)
			}
			c := b.Build()
			if tc.rendered != "" {
				// The fake client keeps the generation it was given; check it.
				got := &unstructured.Unstructured{}
				got.SetGroupVersionKind(PolicyGVK)
				if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: CallsPolicyName(role, connector)}, got); err != nil || got.GetGeneration() != generation {
					t.Fatalf("fixture: generation %d, %v", got.GetGeneration(), err)
				}
			}
			ok, problem, err := CallRuleEnforced(context.Background(), c, role, connector, rule)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.want || problem != tc.problem {
				t.Errorf("CallRuleEnforced = %v, %q; want %v, %q", ok, problem, tc.want, tc.problem)
			}
		})
	}
}
