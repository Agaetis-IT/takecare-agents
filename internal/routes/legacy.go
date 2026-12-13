// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package routes

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
)

// The carry-over from the names of 0.8 and before, which joined the free
// names with "-" and no length (role-<kind>-<role>-mcp-<connector>,
// -model-<model> and -a2a). An operator upgraded from them renames every
// role route once; the carry-over keeps each route's policies in force
// across the rename. It is removed at 1.0.0-rc.1, with these functions:
// an upgrade to it goes through a release that carries it.
func legacyMCPName(r Role, connector string) string {
	return fmt.Sprintf("role-%s-%s-mcp-%s", r.Kind, r.Name, connector)
}
func legacyA2AName(r Role) string { return fmt.Sprintf("role-%s-%s-a2a", r.Kind, r.Name) }
func legacyModelName(r Role, model string) string {
	return fmt.Sprintf("role-%s-%s-model-%s", r.Kind, r.Name, model)
}

// LegacyModelRouteName names a role's route to a model as 0.8 did, for the
// Ranger's carry-over (removed at 1.0.0-rc.1).
func LegacyModelRouteName(r Role, model string) string { return legacyModelName(r, model) }

// The policies others write on a role's route, named after it: the Bib's
// (bib.PolicySuffix, applied by roleagent.Bib.Policies) and the Ranger's
// per-model Markers (its policyCapPrefix and policyDenyPrefix).
const (
	rangerCapPrefix  = "ranger-cap-"
	rangerDenyPrefix = "ranger-deny-"
)

// carryOver copies, before the route named name is applied, the policies
// others wrote on the route's legacy name: its Bib policy and the Ranger's
// cap and refusal. Its own allow-list and argument rule are applied by
// EnsureMCP before the route, as for any route. Then the legacy route and
// the new one, which match the same path, carry the same checks until
// Prune removes the legacy route, then its policies: whichever of the two
// the gateway picks, nothing relies on route precedence. A copy keeps the
// legacy policy's labels, owner and spec, retargeted to the new route; it
// is made only when the new policy does not exist yet, so that it never
// overwrites what its writer rendered since: the Bib applies its own at
// its next pass, the Ranger re-renders its own as it sees the new route.
func carryOver(ctx context.Context, c client.Client, r Role, legacy, name string) error {
	for _, affix := range [][2]string{{"", BibSuffix}, {rangerCapPrefix, ""}, {rangerDenyPrefix, ""}} {
		from, to := affix[0]+legacy+affix[1], affix[0]+name+affix[1]
		if err := copyPolicy(ctx, c, r.Namespace, from, to, legacy, name); err != nil {
			return err
		}
	}
	return nil
}

// copyPolicy applies policy to as a copy of policy from, its targets on
// the route legacy retargeted to the route name; nothing when to exists or
// from does not.
func copyPolicy(ctx context.Context, c client.Client, namespace, from, to, legacy, name string) error {
	get := func(n string) (*unstructured.Unstructured, error) {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(PolicyGVK)
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: n}, u); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("get policy %s: %w", n, err)
		}
		return u, nil
	}
	if dst, err := get(to); err != nil || dst != nil {
		return err
	}
	src, err := get(from)
	if err != nil || src == nil {
		return err
	}
	spec, _ := src.DeepCopy().Object["spec"].(map[string]any)
	if refs, found, _ := unstructured.NestedSlice(spec, "targetRefs"); found {
		for _, ref := range refs {
			if m, ok := ref.(map[string]any); ok && m[keyKind] == HTTPRouteGVK.Kind && m[keyName] == legacy {
				m[keyName] = name
			}
		}
		spec["targetRefs"] = refs
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(PolicyGVK)
	obj.SetName(to)
	obj.SetNamespace(namespace)
	obj.SetLabels(src.GetLabels())
	obj.SetOwnerReferences(src.GetOwnerReferences())
	obj.Object["spec"] = spec
	if err := apply.Strict(ctx, c, obj); err != nil {
		return fmt.Errorf("carry policy %s over to %s: %w", from, to, err)
	}
	return nil
}
