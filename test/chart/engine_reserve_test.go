// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

const reservePolicy = "takecare-engine-reserved-names"

// reservedKagentKinds are the kagent kinds the reserve judges: the
// operator's Agents, the kinds kagent 0.10.6 keys like an Agent (by
// namespace and name, whatever the kind: a SandboxAgent or an
// AgentHarness of an Agent's name shares its database row), and the
// ModelConfigs and RemoteMCPServers the operator's Agents name.
var reservedKagentKinds = []string{"agents", "sandboxagents", "agentharnesses", "modelconfigs", "remotemcpservers"}

// exemptKagentKinds are the kagent kinds the pinned chart serves that the
// reserve leaves, each with its reason: none is an agent, and the
// operator's Agents name none of them.
var exemptKagentKinds = map[string]string{
	"memories":             "a memory store's configuration, which no operator's Agent names",
	"modelproviderconfigs": "a model provider's discovery, which no operator's Agent names (they name ModelConfigs)",
	"toolservers":          "the v1alpha1 tool servers, which no operator's Agent names (they name RemoteMCPServers)",
}

// reserve is the reserve policy of the chart's render in profile.
func reserve(t *testing.T, profile string) admissionv1.ValidatingAdmissionPolicy {
	t.Helper()
	args := profileArgs(profile)
	if profile == profileProd {
		args = append(args, prodSets...)
	}
	for _, o := range ofKind(render(t, releaseName, args...), kindVAP) {
		if o.GetName() != reservePolicy {
			continue
		}
		var p admissionv1.ValidatingAdmissionPolicy
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Fatalf("%s: no %s", profile, reservePolicy)
	return admissionv1.ValidatingAdmissionPolicy{}
}

// The reserve judges creations and updates, never deletions, of the
// reserved kagent kinds at any version and of ConfigMaps (the agents'
// instructions), in both profiles.
func TestEngineReserveRules(t *testing.T) {
	write := []admissionv1.OperationType{admissionv1.Create, admissionv1.Update}
	want := []admissionv1.NamedRuleWithOperations{
		{RuleWithOperations: admissionv1.RuleWithOperations{Operations: write, Rule: admissionv1.Rule{
			APIGroups: []string{"kagent.dev"}, APIVersions: []string{"*"}, Resources: reservedKagentKinds,
		}}},
		{RuleWithOperations: admissionv1.RuleWithOperations{Operations: write, Rule: admissionv1.Rule{
			APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"configmaps"},
		}}},
	}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			p := reserve(t, profile)
			if p.Spec.MatchConstraints == nil {
				t.Fatal("no matchConstraints")
			}
			if d := cmp.Diff(want, p.Spec.MatchConstraints.ResourceRules); d != "" {
				t.Errorf("resource rules (-want +got):\n%s", d)
			}
		})
	}
}

// Every kagent kind the pinned CRD chart serves is either reserved or
// exempt with its reason: a kind a kagent bump adds fails here until the
// reserve names it or this test exempts it, and a reserved or exempt kind
// the chart no longer serves fails too.
func TestReservedKagentKinds(t *testing.T) {
	var served []string
	for _, c := range ofKind(render(t, "takecare-crds"), "CustomResourceDefinition") {
		if group, _, _ := unstructured.NestedString(c.Object, "spec", "group"); group != "kagent.dev" {
			continue
		}
		plural, _, _ := unstructured.NestedString(c.Object, "spec", "names", "plural")
		served = append(served, plural)
	}
	if len(served) == 0 {
		t.Fatal("the CRD chart serves no kagent kind: the check did not run")
	}
	for _, kind := range served {
		if !slices.Contains(reservedKagentKinds, kind) && exemptKagentKinds[kind] == "" {
			t.Errorf("the kagent kind %s is neither reserved nor exempt", kind)
		}
	}
	for _, kind := range reservedKagentKinds {
		if !slices.Contains(served, kind) {
			t.Errorf("the reserved kind %s is not served by the pinned chart", kind)
		}
	}
	for kind := range exemptKagentKinds {
		if !slices.Contains(served, kind) {
			t.Errorf("the exempt kind %s is not served by the pinned chart", kind)
		}
		if slices.Contains(reservedKagentKinds, kind) {
			t.Errorf("the kind %s is both reserved and exempt", kind)
		}
	}
	rule := reserve(t, profileProd).Spec.MatchConstraints.ResourceRules[0]
	if !slices.Equal(rule.Resources, reservedKagentKinds) {
		t.Errorf("the reserve's kagent kinds %v, want %v", rule.Resources, reservedKagentKinds)
	}
}
