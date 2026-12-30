// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	aggregateToActions = "takecare.agaetis.fr/aggregate-to-actions"
	takecareGroup      = "takecare.agaetis.fr"
	verbCreate         = "create"
	verbPatchRule      = "patch"
	profileProd        = "prod"
	actionsRole        = "takecare-actions"
)

// roleKinds are the role kinds a person may pause (ADR 0023): never the
// Ranger.
var roleKinds = []string{"takecaredocs", "takecareintendants", "takecarekines", "takecaremecanos", "takecarecoaches"}

// People's ClusterRoles (ADR 0023), in both profiles: exactly their rules,
// bound by no one, aggregated into neither edit, admin nor view, and
// takecare-pause always with the policy that limits its patch.
func TestPersonActionRoles(t *testing.T) {
	want := map[string][]rbacv1.PolicyRule{
		"takecare-verdict": {{APIGroups: []string{takecareGroup}, Resources: []string{"takecareverdicts"}, Verbs: []string{verbCreate, verbGet, verbList}}},
		"takecare-pause":   {{APIGroups: []string{takecareGroup}, Resources: roleKinds, Verbs: []string{verbGet, verbList, verbPatchRule}}},
		actionsRole:        nil,
	}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			got := map[string]*rbacv1.ClusterRole{}
			for _, o := range ofKind(objs, kindClusterRole) {
				if _, ok := want[o.GetName()]; !ok {
					continue
				}
				// The aggregated role's rules are the control plane's: a
				// rules field in the template would be the chart's too,
				// and Helm's server-side apply then conflicts with the
				// aggregation controller at every upgrade.
				if _, ok := o.Object["rules"]; ok && o.GetName() == actionsRole {
					t.Error("takecare-actions renders a rules field: Helm would fight the aggregation controller over it on upgrade")
				}
				var cr rbacv1.ClusterRole
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &cr); err != nil {
					t.Fatal(err)
				}
				got[cr.Name] = &cr
			}
			for name, rules := range want {
				cr, ok := got[name]
				if !ok {
					t.Errorf("ClusterRole %s is not rendered", name)
					continue
				}
				if d := cmp.Diff(rules, cr.Rules); len(rules) > 0 && d != "" {
					t.Errorf("%s rules (-want +got):\n%s", name, d)
				}
				for k := range cr.Labels {
					if strings.HasPrefix(k, "rbac.authorization.k8s.io/aggregate-to-") {
						t.Errorf("%s is aggregated into Kubernetes' roles (%s): a TakeCare action is the team's explicit choice", name, k)
					}
				}
				aggregated := cr.Labels[aggregateToActions] == valueTrue
				if aggregated == (name == actionsRole) {
					t.Errorf("%s: label %s=%q", name, aggregateToActions, cr.Labels[aggregateToActions])
				}
			}
			if a := got[actionsRole]; a != nil {
				if a.AggregationRule == nil || len(a.AggregationRule.ClusterRoleSelectors) != 1 ||
					!cmp.Equal(a.AggregationRule.ClusterRoleSelectors[0].MatchLabels, map[string]string{aggregateToActions: valueTrue}) || len(a.Rules) != 0 {
					t.Errorf("takecare-actions: aggregation %+v, rules %v", a.AggregationRule, a.Rules)
				}
			}
			for _, kind := range []string{kindRoleBinding, kindClusterBinding} {
				for _, o := range ofKind(objs, kind) {
					ref, _, _ := unstructured.NestedString(o.Object, "roleRef", "name")
					if _, ok := want[ref]; ok {
						t.Errorf("%s %s binds %s: the chart binds no person's role", kind, o.GetName(), ref)
					}
				}
			}
			policies := map[string]bool{}
			for _, o := range ofKind(objs, "ValidatingAdmissionPolicyBinding") {
				name, _, _ := unstructured.NestedString(o.Object, "spec", "policyName")
				policies[name] = true
			}
			for _, o := range ofKind(objs, "ValidatingAdmissionPolicy") {
				if !policies[o.GetName()] {
					t.Errorf("policy %s has no binding: it would not apply", o.GetName())
				}
			}
			if got["takecare-pause"] != nil && !policies["takecare-pause-only"] {
				t.Error("takecare-pause is rendered without takecare-pause-only: its patch would reach the whole spec")
			}
			for _, p := range []string{"takecare-verdict-actor", "takecare-ranger-never-paused", "takecare-pisteur-never-paused", peakReviewPolicy} {
				if !policies[p] {
					t.Errorf("policy %s is not rendered", p)
				}
			}
		})
	}
}

// The guardrails are never paused (ADR 0023), in both profiles: the Ranger
// and the Pisteur each have a policy that matches every creation and update
// of their kind, whoever asks, fails closed, denies, and names the role in
// its refusal.
func TestGuardrailsNeverPaused(t *testing.T) {
	guardrails := map[string]struct{ resource, role string }{
		"takecare-ranger-never-paused":  {"takecarerangers", "the Ranger"},
		"takecare-pisteur-never-paused": {"takecarepisteurs", "the Pisteur"},
	}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			seen, bound := map[string]bool{}, map[string]bool{}
			var expressions []string
			for _, o := range ofKind(objs, "ValidatingAdmissionPolicy") {
				g, ok := guardrails[o.GetName()]
				if !ok {
					continue
				}
				seen[o.GetName()] = true
				if fp, _, _ := unstructured.NestedString(o.Object, "spec", "failurePolicy"); fp != "Fail" {
					t.Errorf("%s: failurePolicy %q, want Fail", o.GetName(), fp)
				}
				rules, _, _ := unstructured.NestedSlice(o.Object, "spec", "matchConstraints", "resourceRules")
				want := []any{map[string]any{
					"apiGroups": []any{takecareGroup}, "apiVersions": []any{"*"},
					"operations": []any{"CREATE", "UPDATE"}, "resources": []any{g.resource},
				}}
				if diff := cmp.Diff(want, rules); diff != "" {
					t.Errorf("%s: resourceRules (-want +got):\n%s", o.GetName(), diff)
				}
				// No selector and no match condition: a cluster admin and
				// the operator are refused as a person is.
				mc, _, _ := unstructured.NestedMap(o.Object, "spec", "matchConstraints")
				if len(mc) != 1 {
					t.Errorf("%s: matchConstraints %v narrows the policy beyond its resource rule", o.GetName(), mc)
				}
				if _, narrowed, _ := unstructured.NestedSlice(o.Object, "spec", "matchConditions"); narrowed {
					t.Errorf("%s: a match condition lets some requesters pause a guardrail", o.GetName())
				}
				validations, _, _ := unstructured.NestedSlice(o.Object, "spec", "validations")
				if len(validations) != 1 {
					t.Fatalf("%s: %d validations, want 1", o.GetName(), len(validations))
				}
				v := validations[0].(map[string]any)
				wantMessage := "a guardrail is never paused by a person: " + g.role + " takes no takecare.agaetis.fr/paused-until"
				if v["message"] != wantMessage || v["reason"] != "Forbidden" {
					t.Errorf("%s: message %q, reason %v; want %q, Forbidden", o.GetName(), v["message"], v["reason"], wantMessage)
				}
				expressions = append(expressions, v["expression"].(string))
			}
			for _, o := range ofKind(objs, "ValidatingAdmissionPolicyBinding") {
				name, _, _ := unstructured.NestedString(o.Object, "spec", "policyName")
				if _, ok := guardrails[name]; !ok {
					continue
				}
				actions, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "validationActions")
				spec, _, _ := unstructured.NestedMap(o.Object, "spec")
				if !slices.Equal(actions, []string{"Deny"}) || len(spec) != 2 {
					t.Errorf("binding %s: spec %v, want the policy and Deny alone, on every object", o.GetName(), spec)
				}
				bound[name] = true
			}
			for name := range guardrails {
				if !seen[name] || !bound[name] {
					t.Errorf("%s: policy %v, binding %v", name, seen[name], bound[name])
				}
			}
			// One rule for both guardrails: the Pisteur's terms are the
			// Ranger's, a value set before the policy included.
			if len(expressions) == 2 && expressions[0] != expressions[1] {
				t.Errorf("the two guardrails' expressions differ:\n%s\n%s", expressions[0], expressions[1])
			}
		})
	}
}

// peakReviewPolicy bounds the peak reviews a person creates (spec 19 §7).
const peakReviewPolicy = "takecare-peak-review-on-demand"

// The policy on people's peak reviews, in both profiles: it matches every
// creation and update of the kind, but the requests of the operator's own
// ServiceAccount in the release's namespace, fails closed and denies.
func TestPeakReviewPolicy(t *testing.T) {
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			var spec map[string]any
			for _, o := range ofKind(objs, kindVAP) {
				if o.GetName() == peakReviewPolicy {
					spec, _, _ = unstructured.NestedMap(o.Object, "spec")
				}
			}
			if spec == nil {
				t.Fatalf("policy %s is not rendered", peakReviewPolicy)
			}
			if spec["failurePolicy"] != "Fail" {
				t.Errorf("failurePolicy %v, want Fail", spec["failurePolicy"])
			}
			want := map[string]any{"resourceRules": []any{map[string]any{
				"apiGroups": []any{takecareGroup}, "apiVersions": []any{"*"},
				"operations": []any{"CREATE", "UPDATE"}, "resources": []any{"takecarepeakreviews"},
			}}}
			if diff := cmp.Diff(want, spec["matchConstraints"]); diff != "" {
				t.Errorf("matchConstraints (-want +got):\n%s", diff)
			}
			account := ""
			for _, o := range ofKind(objs, "Deployment") {
				if o.GetName() == operatorName {
					account, _, _ = unstructured.NestedString(o.Object, "spec", "template", "spec", "serviceAccountName")
				}
			}
			conditions, _ := spec["matchConditions"].([]any)
			wantCondition := "request.userInfo.username != 'system:serviceaccount:" + releaseNamespace + ":" + account + "'"
			if len(conditions) != 1 || account == "" || conditions[0].(map[string]any)["expression"] != wantCondition {
				t.Errorf("matchConditions %v, want only %s", conditions, wantCondition)
			}
			for _, o := range ofKind(objs, "ValidatingAdmissionPolicyBinding") {
				if o.GetName() != peakReviewPolicy {
					continue
				}
				got, _, _ := unstructured.NestedMap(o.Object, "spec")
				if diff := cmp.Diff(map[string]any{"policyName": peakReviewPolicy, "validationActions": []any{validationDenying}}, got); diff != "" {
					t.Errorf("binding (-want +got):\n%s", diff)
				}
				return
			}
			t.Error("the policy has no binding")
		})
	}
}

// The operator's own rights on the people's records (ADR 0023): it reads,
// links and deletes verdicts, never creates one, and gains nothing on the
// role kinds but what it held (update for its finalizer, patch on status).
func TestOperatorCreatesNoHumanAction(t *testing.T) {
	objs := render(t, releaseName, profileArgs("demo")...)
	for _, kind := range []string{kindRole, kindClusterRole} {
		for _, o := range ofKind(objs, kind) {
			if o.GetName() != operatorName {
				continue
			}
			raw, _, _ := unstructured.NestedSlice(o.Object, "rules")
			for _, r := range raw {
				var rule rbacv1.PolicyRule
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(r.(map[string]any), &rule); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(rule.APIGroups, takecareGroup) {
					continue
				}
				if slices.Contains(rule.Resources, "takecareverdicts") && slices.ContainsFunc(rule.Verbs, func(v string) bool { return v != verbGet && v != verbList && v != verbWatch && v != "delete" }) {
					t.Errorf("%s %s/%s may %v verdicts: read, link and retention only", kind, o.GetNamespace(), o.GetName(), rule.Verbs)
				}
				if slices.Contains(rule.Resources, "takecareverdicts/status") && !slices.Equal(rule.Verbs, []string{verbPatchRule}) {
					t.Errorf("%s %s may %v verdicts' status, want patch", kind, o.GetName(), rule.Verbs)
				}
				for _, res := range roleKinds {
					if slices.Contains(rule.Resources, res) && slices.Contains(rule.Verbs, verbPatchRule) {
						t.Errorf("%s %s/%s may patch %s: the operator never writes a person's pause", kind, o.GetNamespace(), o.GetName(), res)
					}
				}
			}
		}
	}
}
