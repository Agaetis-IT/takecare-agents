// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const kindVAP = "ValidatingAdmissionPolicy"

// The policies on the operator's own writes (spec 02 section 3), in both
// profiles: each matches the operator's ServiceAccount only, so that no
// person, controller or other ServiceAccount is affected, fails closed and
// denies; the ConfigMaps' policy names the release and engine namespaces
// and, with the demo only, the corpus' ConfigMaps. The last reserves the
// names of the operator's kagent objects and of its agents' instructions
// (TestEngineReserveRules): it matches everyone but the operator, in the
// engine namespace only.
func TestOperatorAdmission(t *testing.T) {
	operator := admissionv1.MatchCondition{Name: "the-operator", Expression: "request.userInfo.username == 'system:serviceaccount:" + releaseNamespace + ":" + operatorName + "'"}
	policies := map[string][]admissionv1.MatchCondition{
		configMapsPolicy:                       {operator},
		"takecare-operator-restart-only":       {operator, {Name: "release-namespace", Expression: "request.namespace == '" + releaseNamespace + "'"}},
		"takecare-operator-declarative-agents": {operator},
		"takecare-operator-model-configs":      {operator},
		"takecare-operator-mcp-servers":        {operator},
		"takecare-engine-reserved-names": {
			{Name: "not-the-operator", Expression: "request.userInfo.username != 'system:serviceaccount:" + releaseNamespace + ":" + operatorName + "'"},
			{Name: "engine-namespace", Expression: "request.namespace == '" + engineNamespace + "'"},
		},
	}
	// The validations of each policy, every one with reason Forbidden: the
	// engine objects' policies bound one level or part of what the
	// operator renders per validation (test/admission proves each bites).
	validations := map[string]int{
		configMapsPolicy:                       1,
		"takecare-operator-restart-only":       1,
		"takecare-operator-declarative-agents": 11,
		"takecare-operator-model-configs":      4,
		"takecare-operator-mcp-servers":        2,
		"takecare-engine-reserved-names":       1,
	}
	corpus := map[string][]string{
		profileProd: {},
		profileDemo: {"takecare-demo-corpus-incidents", "takecare-demo-corpus-runbooks", "takecare-demo-corpus-deployments", "takecare-demo-corpus-vendor", "takecare-demo-corpus-support"},
	}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			seen, bound := map[string]bool{}, map[string]bool{}
			for _, o := range ofKind(objs, kindVAP) {
				conditions, ok := policies[o.GetName()]
				if !ok {
					continue
				}
				seen[o.GetName()] = true
				var p admissionv1.ValidatingAdmissionPolicy
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &p); err != nil {
					t.Fatal(err)
				}
				if p.Spec.FailurePolicy == nil || *p.Spec.FailurePolicy != admissionv1.Fail {
					t.Errorf("%s: failurePolicy %v, want Fail", p.Name, p.Spec.FailurePolicy)
				}
				if d := cmp.Diff(conditions, p.Spec.MatchConditions); d != "" {
					t.Errorf("%s: matchConditions (-want +got):\n%s", p.Name, d)
				}
				if len(p.Spec.Validations) != validations[p.Name] {
					t.Errorf("%s: %d validations, want %d", p.Name, len(p.Spec.Validations), validations[p.Name])
				}
				for i, v := range p.Spec.Validations {
					if v.Reason == nil || *v.Reason != metav1.StatusReasonForbidden {
						t.Errorf("%s: validation %d reason %v, want Forbidden", p.Name, i, v.Reason)
					}
				}
				if p.Name != configMapsPolicy {
					continue
				}
				vars := map[string]string{}
				for _, v := range p.Spec.Variables {
					vars[v.Name] = v.Expression
				}
				if vars["release"] != "'"+releaseNamespace+"'" || vars["engine"] != "'"+engineNamespace+"'" {
					t.Errorf("namespaces: release %s, engine %s", vars["release"], vars["engine"])
				}
				var names []string
				if err := json.Unmarshal([]byte(vars["corpus"]), &names); err != nil {
					t.Fatalf("corpus %q: %v", vars["corpus"], err)
				}
				if d := cmp.Diff(corpus[profile], names); d != "" {
					t.Errorf("corpus names (-want +got):\n%s", d)
				}
			}
			for _, o := range ofKind(objs, kindVAP+"Binding") {
				name, _, _ := unstructured.NestedString(o.Object, "spec", "policyName")
				if _, ok := policies[name]; !ok {
					continue
				}
				actions, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "validationActions")
				spec, _, _ := unstructured.NestedMap(o.Object, "spec")
				if !slices.Equal(actions, []string{"Deny"}) || len(spec) != 2 || o.GetName() != name {
					t.Errorf("binding %s: spec %v, want the policy of its name and Deny alone", o.GetName(), spec)
				}
				bound[name] = true
			}
			for name := range policies {
				if !seen[name] || !bound[name] {
					t.Errorf("%s: policy %v, binding %v", name, seen[name], bound[name])
				}
			}
		})
	}
}

// notPausedYet are the role kinds that are neither paused by a person nor
// guardrails: ADR 0023 came before them and did not decide. Each is an
// open question, never a default for a new kind.
var notPausedYet = map[string]string{
	"takecareguides": "the Guide answers people on request; ADR 0023 predates it",
	// Decided: a person may pause the Coach (spec 19 §19). The right comes
	// with its controller, lot CO1b1, which takes it out of this list.
	"takecarecoaches": "the Coach's API ships before its controller and its pause right",
}

// plural is a kind's resource name, as controller-gen derives it.
func plural(kind string) string {
	k := strings.ToLower(kind)
	if strings.HasSuffix(k, "ch") {
		return k + "es"
	}
	return k + "s"
}

// Every role or guardrail kind is either one a person may pause or one
// with its own never-paused policy (ADR 0039): a new kind cannot ship
// without one of the two.
func TestEveryRoleKindPausedOrNeverPaused(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	role := reflect.TypeFor[v1alpha1.RoleCommonSpec]()
	guardrail := reflect.TypeFor[v1alpha1.GuardrailCommonSpec]()
	var kinds []string
	for kind, typ := range scheme.KnownTypes(v1alpha1.GroupVersion) {
		spec, ok := typ.FieldByName("Spec")
		if !ok || spec.Type.Kind() != reflect.Struct {
			continue
		}
		for f := range spec.Type.Fields() {
			if f.Anonymous && (f.Type == role || f.Type == guardrail) {
				kinds = append(kinds, kind)
			}
		}
	}
	if len(kinds) < 7 {
		t.Fatalf("found %d role and guardrail kinds (%v): the scan no longer sees them", len(kinds), kinds)
	}
	objs := render(t, releaseName, profileArgs(profileDemo)...)
	var pausable []string
	for _, o := range ofKind(objs, kindClusterRole) {
		if o.GetName() != "takecare-pause" {
			continue
		}
		rules, _, _ := unstructured.NestedSlice(o.Object, "rules")
		for _, r := range rules {
			res, _, _ := unstructured.NestedStringSlice(r.(map[string]any), "resources")
			pausable = append(pausable, res...)
		}
	}
	neverPaused := map[string]string{}
	for _, o := range ofKind(objs, kindVAP) {
		if !strings.HasSuffix(o.GetName(), "-never-paused") {
			continue
		}
		rules, _, _ := unstructured.NestedSlice(o.Object, "spec", "matchConstraints", "resourceRules")
		for _, r := range rules {
			res, _, _ := unstructured.NestedStringSlice(r.(map[string]any), "resources")
			for _, k := range res {
				neverPaused[k] = o.GetName()
			}
		}
	}
	for _, kind := range kinds {
		k := plural(kind)
		paused, policy := slices.Contains(pausable, k), neverPaused[k]
		role := strings.TrimPrefix(strings.ToLower(kind), "takecare")
		switch {
		case paused && policy != "":
			t.Errorf("%s: a person may pause it, and %s refuses the pause", k, policy)
		case policy != "" && policy != "takecare-"+role+"-never-paused":
			t.Errorf("%s: never paused by %s, want takecare-%s-never-paused", k, policy, role)
		case !paused && policy == "" && notPausedYet[k] == "":
			t.Errorf("%s: neither in takecare-pause nor refused the pause by takecare-%s-never-paused (ADR 0039)", k, role)
		case (paused || policy != "") && notPausedYet[k] != "":
			t.Errorf("%s is decided now: take it out of notPausedYet", k)
		}
	}
}
