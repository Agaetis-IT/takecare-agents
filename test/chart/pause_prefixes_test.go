// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	pauseRole         = "takecare-pause"
	pauseOnlyPolicy   = "takecare-pause-only"
	agentsPolicy      = "takecare-operator-declarative-agents"
	reservedPolicy    = "takecare-engine-reserved-names"
	validationDenying = "Deny"
)

// The kinds a person may pause are exactly the kinds whose patch the
// policy takecare-pause-only limits to the pause annotation (ADR 0023), in
// both profiles: a kind added to takecare-pause alone would give its whole
// spec to whoever may pause. The policy fails closed and its binding
// denies.
func TestPauseRoleAndPolicyCoverTheSameKinds(t *testing.T) {
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			var granted []string
			for _, o := range ofKind(objs, kindClusterRole) {
				if o.GetName() != pauseRole {
					continue
				}
				rules, _, _ := unstructured.NestedSlice(o.Object, "rules")
				for _, r := range rules {
					res, _, _ := unstructured.NestedStringSlice(r.(map[string]any), "resources")
					granted = append(granted, res...)
				}
			}
			var limited []string
			found := false
			for _, o := range ofKind(objs, kindVAP) {
				if o.GetName() != pauseOnlyPolicy {
					continue
				}
				found = true
				var p admissionv1.ValidatingAdmissionPolicy
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &p); err != nil {
					t.Fatal(err)
				}
				if p.Spec.FailurePolicy == nil || *p.Spec.FailurePolicy != admissionv1.Fail {
					t.Errorf("failurePolicy %v, want Fail", p.Spec.FailurePolicy)
				}
				for _, r := range p.Spec.MatchConstraints.ResourceRules {
					limited = append(limited, r.Resources...)
				}
			}
			if !found {
				t.Fatal("takecare-pause-only is not rendered")
			}
			bound := false
			for _, o := range ofKind(objs, kindVAP+"Binding") {
				if name, _, _ := unstructured.NestedString(o.Object, "spec", "policyName"); name != pauseOnlyPolicy {
					continue
				}
				actions, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "validationActions")
				bound = slices.Equal(actions, []string{validationDenying})
			}
			if !bound {
				t.Error("takecare-pause-only has no binding that denies")
			}
			slices.Sort(granted)
			slices.Sort(limited)
			if len(granted) < len(roleKinds) || !slices.Equal(granted, limited) {
				t.Errorf("takecare-pause grants %v, takecare-pause-only limits %v: want the same kinds", granted, limited)
			}
		})
	}
}

// The agent-name prefixes of the two engine policies, the names the
// operator may write and those it reserves, are every role's
// <Role>AgentPrefix constant of api/v1alpha1, read from its source: a new
// role's prefix cannot be forgotten in the chart.
func TestEnginePoliciesNameEveryRolePrefix(t *testing.T) {
	want := agentPrefixes(t)
	if len(want) < 6 {
		t.Fatalf("found %d agent prefixes in api/v1alpha1 (%v): the scan no longer sees them", len(want), want)
	}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			args := profileArgs(profile)
			if profile == profileProd {
				args = append(args, prodSets...)
			}
			objs := render(t, releaseName, args...)
			seen := 0
			for _, o := range ofKind(objs, kindVAP) {
				if o.GetName() != agentsPolicy && o.GetName() != reservedPolicy {
					continue
				}
				seen++
				vars, _, _ := unstructured.NestedSlice(o.Object, "spec", "variables")
				var got []string
				for _, v := range vars {
					m := v.(map[string]any)
					if m["name"] != "prefixes" {
						continue
					}
					// A CEL list of dyn('<prefix>').
					expr := m["expression"].(string)
					for _, s := range celString.FindAllStringSubmatch(expr, -1) {
						got = append(got, s[1])
					}
					if len(got) != strings.Count(expr, ",")+1 {
						t.Fatalf("%s: prefixes %q: not a list of strings", o.GetName(), expr)
					}
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("%s: prefixes %v, want %v", o.GetName(), got, want)
				}
				// Each refusal names every prefix.
				validations, _, _ := unstructured.NestedSlice(o.Object, "spec", "validations")
				msg, _ := validations[0].(map[string]any)["message"].(string)
				for _, p := range want {
					if !strings.Contains(msg, p) {
						t.Errorf("%s: the refusal does not name %s: %s", o.GetName(), p, msg)
					}
				}
			}
			if seen != 2 {
				t.Errorf("found %d of the two engine policies", seen)
			}
		})
	}
}

// celString is a single-quoted CEL string of a prefix.
var celString = regexp.MustCompile(`'([a-z-]+)'`)

// agentPrefixes reads the values of the constants named *AgentPrefix in
// api/v1alpha1, sorted.
func agentPrefixes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "api", "v1alpha1", "*_types.go"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if !strings.HasSuffix(n.Name, "AgentPrefix") || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: %s is not a string literal", path, n.Name)
					}
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, v)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}
