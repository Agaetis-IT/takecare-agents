// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CallRuleEnforced reads the gateway's verdict on a route's call rule: it
// is enforced once its policy carries rule, the rule the caller renders,
// required on that very route and no other, and the gateway has both
// Accepted and Attached that policy at its current generation. Otherwise
// the problem says why, in one phrase: an accepted rule that is not
// attached protects nothing, and a verdict on an older generation, or on a
// policy about to carry another rule, is a verdict on another rule: it
// waits (fail closed). agentgateway v1.7.0 sets each ancestor condition's
// observedGeneration to the policy's generation.
func CallRuleEnforced(ctx context.Context, c client.Reader, role Role, connector, rule string) (bool, string, error) {
	_, problem, err := ReadCallRule(ctx, c, role, connector, rule)
	return err == nil && problem == "", problem, err
}

// CallRuleState is the call rule on a route, as the API server holds it.
type CallRuleState struct {
	// Digest names that very rule: its policy's UID and generation, and its
	// expression. A rule changed and changed back, or a policy made again,
	// has another. Empty when the policy does not carry the caller's rule.
	Digest string
	// Namespaces are those CallNamespacesAnnotation holds. Dropped is how
	// many of its entries are no namespace's name: no rule ever admitted
	// one, and a canary on it could not be made.
	Namespaces []string
	Dropped    int
}

// ReadCallRule is CallRuleEnforced, with the state of the rule it judged,
// which is set even when the gateway does not enforce it.
func ReadCallRule(ctx context.Context, c client.Reader, role Role, connector, rule string) (CallRuleState, string, error) {
	what := "the argument rule"
	policy, err := readPolicy(ctx, c, role, CallsPolicyName(role, connector))
	if err != nil {
		return CallRuleState{}, "", fmt.Errorf("get %s of %s: %w", what, connector, err)
	}
	if policy == nil {
		return CallRuleState{}, notYet(what, connector), nil
	}
	var st CallRuleState
	if names := policy.GetAnnotations()[CallNamespacesAnnotation]; names != "" {
		all := strings.Split(names, ",")
		st.Namespaces = slices.DeleteFunc(slices.Clone(all), func(ns string) bool { return len(validation.IsDNS1123Label(ns)) > 0 })
		st.Dropped = len(all) - len(st.Namespaces)
	}
	if !requires(policy, role, connector, CallsExpression(rule), "spec", "traffic", "authorization") {
		return st, notYet(what, connector), nil
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%d\n%s", policy.GetUID(), policy.GetGeneration(), CallsExpression(rule)))
	st.Digest = "sha256:" + hex.EncodeToString(sum[:])
	return st, enforcement(policy, what, connector), nil
}

// ToolListEnforced is CallRuleEnforced for the route's tool list: it is
// enforced once its policy admits exactly the tools, none for a closed
// route.
func ToolListEnforced(ctx context.Context, c client.Reader, role Role, connector string, tools []string) (bool, string, error) {
	what := "the tool list"
	policy, err := readPolicy(ctx, c, role, MCPPolicyName(role, connector))
	if err != nil {
		return false, "", fmt.Errorf("get %s of %s: %w", what, connector, err)
	}
	if policy == nil || !requires(policy, role, connector, Expression(tools), "spec", "backend", "mcp", "authorization") {
		return false, notYet(what, connector), nil
	}
	problem := enforcement(policy, what, connector)
	return problem == "", problem, nil
}

// readPolicy reads one of a route's policies; nil when there is none.
func readPolicy(ctx context.Context, c client.Reader, role Role, name string) (*unstructured.Unstructured, error) {
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(PolicyGVK)
	err := c.Get(ctx, client.ObjectKey{Namespace: role.Namespace, Name: name}, policy)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return policy, err
}

func notYet(what, connector string) string {
	return fmt.Sprintf("%s on %s's route is not enforced yet", what, connector)
}

// requires says whether a policy requires that one expression, at the
// field, on the connector's route alone. An Allow would let through what
// any other policy allows.
func requires(policy *unstructured.Unstructured, role Role, connector, expression string, field ...string) bool {
	targets, _, _ := unstructured.NestedFieldNoCopy(policy.Object, "spec", "targetRefs")
	rule, _, _ := unstructured.NestedFieldNoCopy(policy.Object, field...)
	return equality.Semantic.DeepEqual(targets, any([]any{map[string]any{
		keyGroup: gatewayAPIGroup, keyKind: HTTPRouteGVK.Kind, keyName: mcpName(role, connector),
	}})) && equality.Semantic.DeepEqual(rule, any(map[string]any{
		keyAction: requireAll, keyPolicy: map[string]any{keyExpressions: []any{expression}},
	}))
}

// What EnsureMCP renders, written apart: a policy is compared with what
// protects the route, not with what the operator happens to render.
const (
	keyAction      = "action"
	keyPolicy      = "policy"
	keyExpressions = "matchExpressions"
	requireAll     = "Require"
)

// enforcement says why the gateway does not enforce a policy at its
// generation, empty when it does. A policy accepted in part
// (PartiallyValid) is not: the gateway dropped what it could not read.
func enforcement(policy *unstructured.Unstructured, what, connector string) string {
	ancestors, _, _ := unstructured.NestedSlice(policy.Object, "status", "ancestors")
	accepted, attached := false, false
	var rejected []string
	for _, a := range ancestors {
		ancestor, _ := a.(map[string]any)
		conditions, _, _ := unstructured.NestedSlice(ancestor, "conditions")
		for _, x := range conditions {
			cond, _ := x.(map[string]any)
			typ, _ := cond["type"].(string)
			if (typ != "Accepted" && typ != "Attached") || !observed(cond, policy.GetGeneration()) {
				continue
			}
			if cond["status"] != "True" || cond["reason"] == "PartiallyValid" {
				rejected = append(rejected, strings.TrimSpace(fmt.Sprint(typ, " ", cond["reason"], " ", cond["message"])))
				continue
			}
			accepted, attached = accepted || typ == "Accepted", attached || typ == "Attached"
		}
	}
	switch {
	case len(rejected) > 0:
		return fmt.Sprintf("the gateway does not enforce %s on %s's route: %s", what, connector, strings.Join(rejected, "; "))
	case !accepted || !attached:
		return notYet(what, connector)
	}
	return ""
}

// observed reports whether a condition was set for the policy's
// generation. A condition without observedGeneration was not: it counts
// for no generation.
func observed(cond map[string]any, generation int64) bool {
	switch g := cond["observedGeneration"].(type) {
	case int64:
		return g == generation
	case float64:
		return int64(g) == generation
	}
	return false
}
