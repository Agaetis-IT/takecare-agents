// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Names of the Ranger's legacy tests: a Doc named doc, its role label, its
// route to the default model as 0.8 named it and as it is named now, and
// the key of a route's rules.
const (
	legacyKind     = "doc"
	legacyRole     = legacyKind + "." + legacyKind
	legacyDefault  = "role-doc-doc-model-default"
	renamedDefault = "role-doc-3-doc-model-7-default"
	keyRules       = "rules"
)

func TestRenamedRoute(t *testing.T) {
	route := func(name, role string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetName(name)
		labels := map[string]string{}
		if role != "" {
			labels[routes.RoleLabel] = role
		}
		u.SetLabels(labels)
		return u
	}
	for _, tc := range []struct {
		name, role, model, want string
	}{
		{legacyDefault, legacyRole, modelDefault, renamedDefault},
		// A role name may hold dots; the kind never does.
		{"role-doc-doc.a-model-default", "doc.doc.a", modelDefault, "role-doc-5-doc.a-model-7-default"},
		{renamedDefault, legacyRole, modelDefault, ""},
		{legacyDefault, "", modelDefault, ""},
		{legacyDefault, legacyRole, "", ""},
		// Another role's legacy name is not this role's.
		{"role-doc-x-model-default", legacyRole, modelDefault, ""},
	} {
		got, ok := renamedRoute(route(tc.name, tc.role), tc.model)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("renamedRoute(%s, %s, %s) = %q, %t, want %q", tc.name, tc.role, tc.model, got, ok, tc.want)
		}
	}
}

// While a role's model route still has its 0.8 name, the Ranger renders
// its per-model Markers on the route's new name as well, so that the
// copies the role's operator makes before the new route are kept; once
// the legacy route is gone, only the new name's remain.
func TestLegacyModelRouteMarkers(t *testing.T) {
	h := start(t)
	role := routes.Role{Kind: legacyKind, Name: legacyKind}
	legacy, renamed := routes.LegacyModelRouteName(role, modelBig), routes.ModelRouteName(role, modelBig)
	create := func(name string) {
		h.t.Helper()
		r := &unstructured.Unstructured{}
		r.SetGroupVersionKind(routes.HTTPRouteGVK)
		r.SetName(name)
		r.SetNamespace(operatorNS)
		r.SetLabels(map[string]string{routes.ModelLabel: modelBig, routes.RoleLabel: role.Key()})
		r.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(&metav1.ObjectMeta{Name: legacyKind, UID: "uid-doc"}, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareDoc))})
		r.Object["spec"] = map[string]any{
			"parentRefs": []any{map[string]any{keyName: gatewayNm}},
			keyRules: []any{map[string]any{"backendRefs": []any{map[string]any{
				keyGroup: "agentgateway.dev", keyKind: "AgentgatewayBackend", keyName: "model-" + modelBig,
			}}}},
		}
		h.must(h.c.Create(h.ctx, r))
	}
	create(legacy)
	tokens := int64(1000)
	h.must(h.c.Create(h.ctx, &v1alpha1.TakeCareRanger{Name: Name, Spec: v1alpha1.TakeCareRangerSpec{
		Level:  v1alpha1.LevelPractitioner,
		Caps:   v1alpha1.Caps{Models: []v1alpha1.ModelCap{{Name: modelBig, TokensPerHour: &tokens}}},
		Models: []v1alpha1.RoleModels{{Kind: v1alpha1.KindTakeCareDoc, Allowed: []string{modelDefault}}},
	}}))
	both := []string{policyCapPrefix + legacy, policyCapPrefix + renamed, policyDenyPrefix + legacy, policyDenyPrefix + renamed, policyGuards, policyJournal}
	slices.Sort(both)
	h.eventually("the Markers on both names", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, both), strings.Join(got, ",")
	})
	deny, err := h.policy(policyDenyPrefix + renamed)
	h.must(err)
	if refs, _, _ := unstructured.NestedSlice(deny.Object, "spec", "targetRefs"); len(refs) != 1 || refs[0].(map[string]any)[keyName] != renamed {
		t.Errorf("the refusal on the new name targets %v, want %s", refs, renamed)
	}

	create(renamed)
	r := &unstructured.Unstructured{}
	r.SetGroupVersionKind(routes.HTTPRouteGVK)
	r.SetName(legacy)
	r.SetNamespace(operatorNS)
	h.must(h.c.Delete(h.ctx, r))
	only := []string{policyCapPrefix + renamed, policyDenyPrefix + renamed, policyGuards, policyJournal}
	slices.Sort(only)
	h.eventually("the Markers on the new name only", func() (bool, string) {
		got := h.policies()
		return slices.Equal(got, only), strings.Join(got, ",")
	})
}
