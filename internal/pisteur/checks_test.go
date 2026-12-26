// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// fieldKagentOpenAIKey is the provider key variable kagent injects.
const fieldKagentOpenAIKey = "spec.containers[kagent].env[OPENAI_API_KEY]"

// The Ranger's level and the platform's traces' endpoint, as evidence fields.
const (
	fieldRangerLevel  = "spec.level"
	fieldPlatformOTLP = "spec.observability.otlp"
	// An MCP route's allow-list, in its authorization policy.
	fieldAllowList = "spec.backend.mcp.authorization.policy.matchExpressions[0]"
)

// Kinds and a group of references that are not a RemoteMCPServer of
// kagent.dev.
const (
	kindAgent     = "Agent"
	kindMCPServer = "MCPServer"
	groupOther    = "example.com"
	// A namespace that is not the operator's.
	nsElsewhere = "elsewhere"
)

// got is what a check found: its reasons and evidence fields, in order.
type got struct {
	Check    v1alpha1.PisteurCheck
	Severity v1alpha1.PisteurSeverity
	Reasons  []v1alpha1.FindingReason
	Fields   []string
}

func summarize(fs []v1alpha1.PisteurFinding) []got {
	out := make([]got, 0, len(fs))
	for _, f := range fs {
		g := got{Check: f.Check, Severity: f.Severity}
		for _, e := range f.Evidence {
			g.Reasons = append(g.Reasons, e.Reason)
			g.Fields = append(g.Fields, e.Field)
		}
		out = append(out, g)
	}
	return out
}

// healthyBlindSpots are the blind spots spec 17 §13 expects on a healthy
// platform before lots G6 and PT2: the engine's Services the operator
// does not list, and the bindings to ClusterRoles read through a
// connector from PT2. AGT-02 reads the Bib since B3: no blind spot.
var healthyBlindSpots = map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{
	v1alpha1.CheckMCP01: {v1alpha1.BlindSpotServicesNotListed},
	v1alpha1.CheckMCP03: {v1alpha1.BlindSpotServicesNotListed},
	v1alpha1.CheckK8S01: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
	v1alpha1.CheckK8S02: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
	v1alpha1.CheckK8S03: {v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing},
}

// Spec 17 §13: the healthy platform gives no finding, the agents' OTLP
// export of lot NP included, and exactly the expected blind spots.
func TestHealthyPlatformHasNoFinding(t *testing.T) {
	res := Sweep(healthy(), nil)
	if len(res.Findings) != 0 {
		t.Fatalf("findings on the healthy platform: %+v", summarize(res.Findings))
	}
	for _, c := range res.Checks {
		want := v1alpha1.CheckPassed
		if !mustLookup(t, c.Check).Implemented {
			t.Errorf("%s is not implemented", c.Check)
		}
		if r, ok := healthyBlindSpots[c.Check]; ok {
			want = v1alpha1.CheckBlindSpot
			if !slices.Equal(c.Reasons, r) {
				t.Errorf("%s reasons %v, want %v", c.Check, c.Reasons, r)
			}
		} else if len(c.Reasons) != 0 {
			t.Errorf("%s: unexpected blind spot %v", c.Check, c.Reasons)
		}
		if c.State != want {
			t.Errorf("%s: state %s, want %s", c.Check, c.State, want)
		}
	}
	if len(res.Markers) != 0 {
		t.Errorf("markers proposed on the healthy platform: %+v", res.Markers)
	}
}

func mustLookup(t *testing.T, id v1alpha1.PisteurCheck) Check {
	t.Helper()
	c, ok := Lookup(id)
	if !ok {
		t.Fatalf("%s is not in the catalog", id)
	}
	return c
}

// One vulnerable fixture per check and reason of PT1a, each applied alone
// to the healthy platform: it gives exactly its check's finding (spec 17
// §13).
func TestEachFlawGivesItsFinding(t *testing.T) {
	tcp := corev1.ProtocolTCP
	port := func(n int) []networkingv1.NetworkPolicyPort {
		v := intstr.FromInt(n)
		return []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &v}}
	}
	extraRule := func(r networkingv1.NetworkPolicyEgressRule) func(*Inventory) {
		return func(inv *Inventory) {
			inv.NetworkPolicies[0].Spec.Egress = append(inv.NetworkPolicies[0].Spec.Egress, r)
		}
	}
	runFlaws(t, []flaw{
		{"AGT-01: no Ranger", func(inv *Inventory) { inv.Ranger = nil }, []got{
			{v1alpha1.CheckAGT01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonRangerAbsent}, []string{""}},
			{v1alpha1.CheckGW02, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonRangerAbsent}, []string{""}},
		}},
		{"AGT-01: the Ranger below Practitioner", func(inv *Inventory) {
			inv.Ranger.Spec.Level = v1alpha1.LevelApprentice
		}, []got{
			{v1alpha1.CheckAGT01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonRangerBelowPractitioner}, []string{fieldRangerLevel}},
			{v1alpha1.CheckGW02, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonMaskingAudit}, []string{fieldRangerLevel}},
		}},
		{"AGT-01: no cap on the agent's model", func(inv *Inventory) {
			inv.Ranger.Spec.Caps.Models[0].Name = "other"
		}, []got{{v1alpha1.CheckAGT01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonNoCap}, []string{fieldCaps}}}},
		{"AGT-03: the ModelConfig aimed at a provider", func(inv *Inventory) {
			inv.ModelConfigs[NamespacedName{engNS, docAgent}] = ModelConfig{Provider: "OpenAI", BaseURL: "https://api.openai.com/v1", Field: fieldOpenAIBaseURL, APIKeySecret: dummyKey}
		}, []got{
			// The model route is not the gateway's: AGT-01 no longer
			// knows the agent's model, and the dummy key is no longer
			// exempt.
			{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonNotGateway, v1alpha1.ReasonProviderKeyVariable}, []string{fieldOpenAIBaseURL, fieldKagentOpenAIKey}},
			{v1alpha1.CheckAGT01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonNoCap}, []string{fieldCaps}},
		}},
		{"AGT-03: a provider with no endpoint field", func(inv *Inventory) {
			inv.ModelConfigs[NamespacedName{engNS, docAgent}] = ModelConfig{Provider: "GeminiVertexAI"}
			inv.Ranger.Spec.Caps.Gateway = &v1alpha1.Budget{RequestsPerMinute: new(int32(60))}
			// The dummy key's variable goes; the traces' endpoint stays.
			inv.Agents[0].Pods[0].Env = inv.Agents[0].Pods[0].Env[1:]
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonNotGateway}, []string{"spec.provider"}}}},
		{"AGT-03: the provider key from another Secret", func(inv *Inventory) {
			mc := inv.ModelConfigs[NamespacedName{engNS, docAgent}]
			mc.APIKeySecret = "real-openai-key"
			inv.ModelConfigs[NamespacedName{engNS, docAgent}] = mc
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{fieldKagentOpenAIKey}}}},
		{"AGT-03: the provider key the pod takes from another Secret", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env[0].Secret = "real-openai-key"
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{fieldKagentOpenAIKey}}}},
		{"AGT-03: the provider key as a literal value", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env[0].Secret = ""
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{fieldKagentOpenAIKey}}}},
		{"AGT-03: another provider's key beside the dummy", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env = append(inv.Agents[0].Pods[0].Env, EnvName{Container: containerSetup, Name: "ANTHROPIC_API_KEY"})
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{"spec.initContainers[setup].env[ANTHROPIC_API_KEY]"}}}},
		{"AGT-03: the dummy key's variable in an init container", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env = append(inv.Agents[0].Pods[0].Env, EnvName{Container: containerSetup, Name: envOpenAIKey})
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{"spec.initContainers[setup].env[OPENAI_API_KEY]"}}}},
		{"AGT-03: the dummy key's variable in a sidecar", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env = append(inv.Agents[0].Pods[0].Env, EnvName{Container: containerSidecar, Name: envOpenAIKey})
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{"spec.containers[proxy].env[OPENAI_API_KEY]"}}}},
		{"AGT-03: a provider's key in an ephemeral container", func(inv *Inventory) {
			inv.Agents[0].Pods[0].Env = append(inv.Agents[0].Pods[0].Env, EnvName{Container: containerDebug, Name: envOpenAIKey})
		}, []got{{v1alpha1.CheckAGT03, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonProviderKeyVariable}, []string{"spec.ephemeralContainers[debug].env[OPENAI_API_KEY]"}}}},
		{"AGT-04: an act tool below Expert", func(inv *Inventory) {
			inv.Agents[0].Tools[0].Names = append(inv.Agents[0].Tools[0].Names, "pods_delete")
			key := routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")
			inv.AllowLists[key] = append(inv.AllowLists[key], "pods_delete")
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[" + docServer + "].toolNames[pods_delete]"}}}},
		{"AGT-04: an allow-list wider than the agent's tools", func(inv *Inventory) {
			key := routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")
			inv.AllowLists[key] = append(inv.AllowLists[key], "pods_delete")
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonAllowListWider}, []string{fieldAllowList}}}},
		{"AGT-04: an allow-list the operator does not write", func(inv *Inventory) {
			inv.AllowLists[routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")] = nil
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonAllowListWider}, []string{fieldAllowList}}}},
		// No toolNames on a server the sweep places is every tool of it
		// (kagent 0.10.7), which the operator never renders: flagged
		// whatever the route's allow-list, which is wider only when it
		// admits every tool too.
		{"AGT-04: no toolNames on the role's own route, its allow-list in force", func(inv *Inventory) {
			inv.Agents[0].Tools[0].Names = nil
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[" + docServer + "].toolNames"}}}},
		{"AGT-04: no toolNames on the role's own route, an allow-list admitting nothing", func(inv *Inventory) {
			inv.Agents[0].Tools[0].Names = nil
			inv.AllowLists[routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")] = []string{}
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[" + docServer + "].toolNames"}}}},
		{"AGT-04: no toolNames on the role's own route, an allow-list the operator does not write", func(inv *Inventory) {
			inv.Agents[0].Tools[0].Names = nil
			inv.AllowLists[routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")] = nil
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical,
			[]v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel, v1alpha1.ReasonAllowListWider},
			[]string{"spec.declarative.tools[" + docServer + "].toolNames", fieldAllowList}}}},
		{"AGT-04: an agent called as a tool", func(inv *Inventory) {
			inv.Agents[0].Tools = append(inv.Agents[0].Tools, AgentTools{Server: "helper", Kind: kindAgent})
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[helper].toolNames"}}}},
		{"AGT-04: no toolNames on the role's own route, no allow-list on it", func(inv *Inventory) {
			inv.Agents[0].Tools[0].Names = nil
			delete(inv.AllowLists, routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes"))
		}, []got{{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[" + docServer + "].toolNames"}}}},
		// An agent that only wears the Doc's labels is held to Apprentice,
		// whatever level and actTools the role it claims has, and no
		// allow-list of that role is read for it.
		{"AGT-04: an agent wearing a role's labels, given an act tool the role may use", func(inv *Inventory) {
			r := inv.Agents[0].Role
			r.Unverified, r.Level, r.ActTools = true, v1alpha1.LevelExpert, []string{"pods_delete"}
			inv.Agents[0].Tools[0].Names = append(inv.Agents[0].Tools[0].Names, "pods_delete")
		}, []got{
			{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel}, []string{"spec.declarative.tools[" + docServer + "].toolNames[pods_delete]"}},
			{v1alpha1.CheckAGT02, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoIdentityMarker}, []string{fieldLabels}},
		}},
		{"AGT-04: an agent wearing a role's labels, the role's allow-list wider", func(inv *Inventory) {
			inv.Agents[0].Role.Unverified = true
			key := routes.MCPPolicyName(routes.Role{Kind: roleDoc, Name: roleDoc}, "kubernetes")
			inv.AllowLists[key] = append(inv.AllowLists[key], "pods_delete")
		}, []got{{v1alpha1.CheckAGT02, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoIdentityMarker}, []string{fieldLabels}}}},
		// Beside the verified Doc, an agent wearing its labels is never
		// judged against the Doc's routes: none is read for it.
		{"AGT-02: an agent wearing a role's labels beside that role's own agent", func(inv *Inventory) {
			ghost := inv.Agents[0]
			ghost.Ref.Name += "-ghost"
			r := *ghost.Role
			r.Unverified = true
			ghost.Role = &r
			ghost.Tools = nil
			inv.Agents = append(inv.Agents, ghost)
		}, []got{{v1alpha1.CheckAGT02, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoIdentityMarker}, []string{fieldLabels}}}},
		// Its labels naming another namespace, its tool server is not
		// placed (no route of that namespace is read): every tool is act.
		{"AGT-04: an agent wearing a role's labels of another namespace", func(inv *Inventory) {
			inv.Agents[0].Role.Unverified, inv.Agents[0].Role.Namespace = true, nsElsewhere
		}, []got{
			{v1alpha1.CheckAGT04, v1alpha1.SeverityCritical, []v1alpha1.FindingReason{v1alpha1.ReasonClassAboveLevel, v1alpha1.ReasonClassAboveLevel},
				[]string{"spec.declarative.tools[" + docServer + "].toolNames[" + toolPodsList + "]", "spec.declarative.tools[" + docServer + "].toolNames[" + toolEventsList + "]"}},
			{v1alpha1.CheckAGT02, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoIdentityMarker}, []string{fieldLabels}},
			// The model route of a role of another namespace is not read:
			// no model cap is matched.
			{v1alpha1.CheckAGT01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonNoCap}, []string{fieldCaps}},
		}},
		{"GW-01: no egress policy", func(inv *Inventory) { inv.NetworkPolicies = inv.NetworkPolicies[1:] }, []got{
			{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoEgressPolicy}, []string{fieldLabels}},
		}},
		{"GW-01: a policy selecting other pods", func(inv *Inventory) {
			inv.NetworkPolicies[0].Spec.PodSelector.MatchLabels = map[string]string{labelApp: "other"}
		}, []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoEgressPolicy}, []string{fieldLabels}}}},
		{"GW-01: an ingress-only policy", func(inv *Inventory) {
			inv.NetworkPolicies[0].Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		}, []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonNoEgressPolicy}, []string{fieldLabels}}}},
		{"GW-01: egress to an address range", extraRule(networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}}}, Ports: port(443),
		}), []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress4}}}},
		{"GW-01: a rule with no peer", extraRule(networkingv1.NetworkPolicyEgressRule{Ports: port(443)}),
			[]got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{"spec.egress[4]"}}}},
		{"GW-01: the gateway on every port", extraRule(networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: opNS}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"gateway.networking.k8s.io/gateway-name": gwName}},
			}},
		}), []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress4}}}},
		{"GW-01: every pod of the gateway's namespace", extraRule(networkingv1.NetworkPolicyEgressRule{
			To:    []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: opNS}}}},
			Ports: port(80),
		}), []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress4}}}},
		{"GW-01: every namespace", extraRule(networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}}, Ports: port(80),
		}), []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress4}}}},
		{"GW-01: the collector's rule with no collector on the platform", func(inv *Inventory) { inv.Platform.OTLPEndpoint = "" }, []got{
			{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress3}},
			// The platform exports no traces either.
			{v1alpha1.CheckTRC01, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonNoTraceExport}, []string{fieldPlatformOTLP}},
		}},
		{"GW-01: a collector outside the cluster admits nothing", func(inv *Inventory) { inv.Platform.OTLPEndpoint = "https://otlp.example.com:4317" },
			[]got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress3}}}},
		{"GW-01: the collector on another port", func(inv *Inventory) {
			inv.Platform.OTLPEndpoint = "http://takecare-otel-collector.takecare-system.svc:4318"
		}, []got{{v1alpha1.CheckGW01, v1alpha1.SeverityHigh, []v1alpha1.FindingReason{v1alpha1.ReasonEgressToOther}, []string{fieldEgress3}}}},
		{"GW-02: no masking pattern", func(inv *Inventory) { inv.Ranger.Spec.Masking = v1alpha1.Masking{} },
			[]got{{v1alpha1.CheckGW02, v1alpha1.SeverityMedium, []v1alpha1.FindingReason{v1alpha1.ReasonNoMasking}, []string{"spec.masking"}}}},
	})
}

// flaw is a vulnerable fixture: a change to the healthy platform and the
// findings it must give, exactly.
type flaw struct {
	name   string
	mutate func(*Inventory)
	want   []got
}

func runFlaws(t *testing.T, tests []flaw) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := healthy()
			tt.mutate(inv)
			res := Sweep(inv, nil)
			want := slices.Clone(tt.want)
			slices.SortFunc(want, func(a, b got) int {
				if r := a.Severity.Rank() - b.Severity.Rank(); r != 0 {
					return r
				}
				return cmpString(string(a.Check), string(b.Check))
			})
			if diff := cmp.Diff(want, summarize(res.Findings)); diff != "" {
				t.Errorf("findings (-want +got):\n%s", diff)
			}
			for _, f := range res.Findings {
				for _, e := range f.Evidence {
					if !admits(f.Check, e.Reason) {
						t.Errorf("%s carries %s, which its enum does not admit", f.Check, e.Reason)
					}
				}
				if f.ID != FindingID(f.Check, f.Object) || f.Remedy != Remedy(f.Check) {
					t.Errorf("%s: id %s, remedy %s", f.Check, f.ID, f.Remedy)
				}
			}
		})
	}
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// AGT-04 applies to TakeCare's roles only, and follows the level: propose
// from Practitioner, act at Expert and in actTools only (ADR 0008).
func TestToolClassByLevel(t *testing.T) {
	tests := []struct {
		class v1alpha1.ToolClass
		level v1alpha1.Level
		act   []string
		want  bool
	}{
		{v1alpha1.ToolRead, v1alpha1.LevelApprentice, nil, true},
		{v1alpha1.ToolPropose, v1alpha1.LevelApprentice, nil, false},
		{v1alpha1.ToolPropose, v1alpha1.LevelPractitioner, nil, true},
		{v1alpha1.ToolAct, v1alpha1.LevelPractitioner, []string{"t"}, false},
		{v1alpha1.ToolAct, v1alpha1.LevelExpert, nil, false},
		{v1alpha1.ToolAct, v1alpha1.LevelExpert, []string{"t"}, true},
	}
	for _, tt := range tests {
		if got := allowed(tt.class, "t", &Role{Level: tt.level, ActTools: tt.act}); got != tt.want {
			t.Errorf("%s at %s with actTools %v: allowed %t, want %t", tt.class, tt.level, tt.act, got, tt.want)
		}
	}
	inv := healthy()
	inv.Agents[0].Role = nil
	inv.Agents[0].Tools[0].Names = append(inv.Agents[0].Tools[0].Names, "pods_delete")
	for _, f := range Sweep(inv, nil).Findings {
		if f.Check == v1alpha1.CheckAGT04 {
			t.Errorf("AGT-04 on a customer's agent: %+v", f)
		}
	}
}

// AGT-04 places a tool server by the URL of the RemoteMCPServer the sweep
// collected, never by a name: any server it cannot place that way counts
// every tool on it as act, and an empty toolNames on one (every tool of the
// server, kagent 0.10.7) is flagged as well.
func TestMissingToolServerFailsClosed(t *testing.T) {
	const (
		connShell   = "shell"
		connHistory = "history"
		allTools    = "*"
	)
	tools := func(names ...string) []string {
		out := make([]string, 0, len(names))
		for _, n := range names {
			if n == allTools {
				out = append(out, "spec.declarative.tools[%s].toolNames")
				continue
			}
			out = append(out, "spec.declarative.tools[%s].toolNames["+n+"]")
		}
		return out
	}
	// server is the Doc's collected RemoteMCPServer; tools its reference.
	server := func(inv *Inventory) *MCPServer { return &inv.MCPServers[len(inv.MCPServers)-1] }
	tools0 := func(inv *Inventory) *AgentTools { return &inv.Agents[0].Tools[0] }
	// reaching points the collected server's URL at another connector.
	reaching := func(inv *Inventory, connector string) {
		server(inv).Connector = connector
		server(inv).URL = gatewayURL + routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: opNS}, connector)
	}
	notCollected := func(inv *Inventory) {
		inv.MCPServers = slices.DeleteFunc(inv.MCPServers, func(s MCPServer) bool { return s.Ref.Kind == kindRemoteMCPServer })
	}
	rename := func(inv *Inventory, name string) {
		server(inv).Ref.Name = name
		tools0(inv).Server = name
	}
	tests := []struct {
		name   string
		mutate func(*Inventory)
		want   []string
	}{
		{"collected, read tools", func(*Inventory) {}, nil},
		{"collected, an act tool", func(inv *Inventory) {
			tools0(inv).Names = append(tools0(inv).Names, toolPodsDelete)
		}, tools(toolPodsDelete)},
		{"collected, the namespace and an empty apiGroup written", func(inv *Inventory) {
			tools0(inv).Group, tools0(inv).Namespace = "", engNS
		}, nil},
		{"a name saying kubernetes, a URL reaching the shell", func(inv *Inventory) {
			reaching(inv, connShell)
		}, tools(toolPodsList)},
		{"a render name saying kubernetes, a URL reaching a connector without pods_list", func(inv *Inventory) {
			reaching(inv, connHistory)
		}, tools(toolPodsList, toolEventsList)},
		{"a 0.9.0 name saying kubernetes, a URL reaching the shell", func(inv *Inventory) {
			rename(inv, docAgent+"-"+connKubernetes)
			reaching(inv, connShell)
		}, tools(toolPodsList)},
		{"collected, reaching no connector", func(inv *Inventory) {
			server(inv).URL = gatewayURL + "/v1/chat/completions"
		}, tools(toolPodsList, toolEventsList)},
		{"collected, reaching a connector the sweep does not know", func(inv *Inventory) {
			server(inv).URL = gatewayURL + routes.MCPPath(docRouteRole, "unknown")
		}, tools(toolPodsList, toolEventsList)},
		{"collected, reaching no connector, no toolNames", func(inv *Inventory) {
			server(inv).URL = gatewayURL + "/v1/chat/completions"
			tools0(inv).Names = nil
		}, tools(allTools)},
		{"collected, its own route, no toolNames", func(inv *Inventory) {
			tools0(inv).Names = nil
		}, tools(allTools)},
		// The URL must be the role's own route, as the operator renders
		// it, whatever MCP-03's wider lookup says (Connector kept).
		{"another role's route to the same connector", func(inv *Inventory) {
			server(inv).URL = gatewayURL + routes.MCPPath(routes.Role{Kind: roleDoc, Name: nameOther, Namespace: opNS}, connKubernetes)
		}, tools(toolPodsList, toolEventsList)},
		// A role of another namespace has no route the operator renders:
		// its labels' own route, as a role of that namespace would name
		// it, places nothing.
		{"an Unverified role of another namespace, on that namespace's route", func(inv *Inventory) {
			inv.Agents[0].Role.Unverified, inv.Agents[0].Role.Namespace = true, nsElsewhere
			server(inv).URL = gatewayURL + routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: nsElsewhere}, connKubernetes)
		}, tools(toolPodsList, toolEventsList)},
		{"a role of another namespace, on that namespace's route", func(inv *Inventory) {
			inv.Agents[0].Role.Namespace = nsElsewhere
			server(inv).URL = gatewayURL + routes.MCPPath(routes.Role{Kind: roleDoc, Name: roleDoc, Namespace: nsElsewhere}, connKubernetes)
		}, tools(toolPodsList, toolEventsList)},
		{"its own route, with a query", func(inv *Inventory) {
			server(inv).URL += "?x=1"
		}, tools(toolPodsList, toolEventsList)},
		{"its own route, with a fragment", func(inv *Inventory) {
			server(inv).URL += "#f"
		}, tools(toolPodsList, toolEventsList)},
		{"its own route, the connector escaped", func(inv *Inventory) {
			server(inv).URL = strings.TrimSuffix(server(inv).URL, connKubernetes) + "%6Bubernetes"
		}, tools(toolPodsList, toolEventsList)},
		// The roles write the platform's gateway URL as it stands, followed
		// by the route's path (roleagent.Bib.Render).
		{"its own route after a gateway URL with a final slash, as the roles write it", func(inv *Inventory) {
			inv.Platform.GatewayURL += "/"
			server(inv).URL = inv.Platform.GatewayURL + routes.MCPPath(docRouteRole, connKubernetes)
		}, nil},
		{"its own route, a path after it", func(inv *Inventory) {
			server(inv).URL += "/more"
		}, tools(toolPodsList, toolEventsList)},
		{"its own route's path on another port of the gateway's host", func(inv *Inventory) {
			server(inv).URL = gatewayURL + ":8080" + routes.MCPPath(docRouteRole, connKubernetes)
		}, tools(toolPodsList, toolEventsList)},
		{"a direct URL to the connector's Service", func(inv *Inventory) {
			server(inv).URL = "http://" + addonService + "." + opNS + ".svc.cluster.local:8080/mcp"
		}, tools(toolPodsList, toolEventsList)},
		{"its own route on the loopback, without the agent's Bib", func(inv *Inventory) {
			server(inv).URL = bib.LoopbackURL() + routes.MCPPath(docRouteRole, connKubernetes)
		}, tools(toolPodsList, toolEventsList)},
		{"its own route on its own Bib", withBib, nil},
		// A collected entry of the reference's name that is not a
		// RemoteMCPServer of the agent's namespace does not place it.
		{"a collected entry of that name of another kind", func(inv *Inventory) {
			server(inv).Ref.Kind = kindMCPServer
		}, tools(toolPodsList, toolEventsList)},
		{"a collected entry of that name of another group", func(inv *Inventory) {
			server(inv).Ref.Group = groupOther
		}, tools(toolPodsList, toolEventsList)},
		{"a collected entry of that name in another namespace", func(inv *Inventory) {
			server(inv).Ref.Namespace = opNS
		}, tools(toolPodsList, toolEventsList)},
		{"not collected, a render name", notCollected, tools(toolPodsList, toolEventsList)},
		{"not collected, a 0.9.0 name", func(inv *Inventory) {
			notCollected(inv)
			tools0(inv).Server = docAgent + "-" + connKubernetes
		}, tools(toolPodsList, toolEventsList)},
		{"not collected, no toolNames", func(inv *Inventory) {
			notCollected(inv)
			tools0(inv).Names = nil
		}, tools(allTools)},
		{"an MCPServer named like the collected server", func(inv *Inventory) {
			tools0(inv).Kind = kindMCPServer
		}, tools(toolPodsList, toolEventsList)},
		{"a Service named like the collected server", func(inv *Inventory) {
			tools0(inv).Group, tools0(inv).Kind = "", inv.MCPServers[0].Ref.Kind // the add-on's Service
		}, tools(toolPodsList, toolEventsList)},
		{"no kind written", func(inv *Inventory) {
			tools0(inv).Kind = ""
		}, tools(toolPodsList, toolEventsList)},
		{"a RemoteMCPServer of another group", func(inv *Inventory) {
			tools0(inv).Group = groupOther
		}, tools(toolPodsList, toolEventsList)},
		{"a RemoteMCPServer of another namespace", func(inv *Inventory) {
			tools0(inv).Namespace = opNS
		}, tools(toolPodsList, toolEventsList)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := healthy()
			shell := &v1alpha1.TakeCareConnector{Status: v1alpha1.TakeCareConnectorStatus{Tools: []v1alpha1.ToolStatus{
				{Name: toolPodsList, Class: v1alpha1.ToolAct, Source: v1alpha1.ToolSourceAnnotation},
				{Name: toolEventsList, Class: v1alpha1.ToolRead, Source: v1alpha1.ToolSourceAnnotation},
			}}}
			shell.Name, shell.Namespace = connShell, opNS
			history := &v1alpha1.TakeCareConnector{}
			history.Name, history.Namespace = connHistory, opNS
			inv.Connectors[connShell], inv.Connectors[connHistory] = shell, history
			tt.mutate(inv)
			var got []string
			for _, f := range Sweep(inv, nil).Findings {
				if f.Check != v1alpha1.CheckAGT04 {
					continue
				}
				for _, e := range f.Evidence {
					if e.Reason == v1alpha1.ReasonClassAboveLevel {
						got = append(got, e.Field)
					}
				}
			}
			var want []string
			for _, w := range tt.want {
				want = append(want, strings.Replace(w, "%s", tools0(inv).Server, 1))
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("AGT-04 class findings (-want +got):\n%s", diff)
			}
		})
	}
	// A collected server reaching no connector stays MCP-03's as well.
	inv := healthy()
	server(inv).Connector = ""
	if !slices.ContainsFunc(Sweep(inv, nil).Findings, func(f v1alpha1.PisteurFinding) bool {
		return f.Check == v1alpha1.CheckMCP03 && f.Object == server(inv).Ref
	}) {
		t.Error("no MCP-03 on a collected server reaching no connector")
	}
}

// Disabled checks are listed as such, with no finding; a namespace of the
// scope the sweep could not read is a blind spot of the agent checks,
// never a pass.
func TestCheckStates(t *testing.T) {
	inv := healthy()
	inv.Ranger = nil
	inv.NotRead = []string{"shop-agents"}
	res := Sweep(inv, []v1alpha1.PisteurCheck{v1alpha1.CheckGW02})
	state := map[v1alpha1.PisteurCheck]v1alpha1.PisteurCheckStatus{}
	for _, c := range res.Checks {
		state[c.Check] = c
	}
	if len(res.Checks) != len(v1alpha1.PisteurChecks) {
		t.Errorf("%d checks listed, want the catalog's %d", len(res.Checks), len(v1alpha1.PisteurChecks))
	}
	if s := state[v1alpha1.CheckGW02]; s.State != v1alpha1.CheckDisabled || s.Count != 0 {
		t.Errorf("GW-02 disabled: %+v", s)
	}
	if s := state[v1alpha1.CheckAGT01]; s.State != v1alpha1.CheckFailed || s.Count != 1 || !slices.Contains(s.Reasons, v1alpha1.BlindSpotConnectorMissing) {
		t.Errorf("AGT-01: %+v", s)
	}
	for _, id := range []v1alpha1.PisteurCheck{v1alpha1.CheckAGT03, v1alpha1.CheckGW01} {
		if s := state[id]; s.State != v1alpha1.CheckBlindSpot || !slices.Equal(s.Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotConnectorMissing}) {
			t.Errorf("%s with a namespace not read: %+v", id, s)
		}
	}
	for _, id := range []v1alpha1.PisteurCheck{v1alpha1.CheckMCP02, v1alpha1.CheckSUP01, v1alpha1.CheckTRC01} {
		if s := state[id]; s.State != v1alpha1.CheckBlindSpot || !slices.Equal(s.Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotConnectorMissing}) {
			t.Errorf("%s with a namespace not read: %+v", id, s)
		}
	}
	if s := state[v1alpha1.CheckMCP01]; s.State != v1alpha1.CheckBlindSpot ||
		!slices.Equal(s.Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing}) {
		t.Errorf("MCP-01 with a namespace not read: %+v", s)
	}
	if s := state[v1alpha1.CheckK8S01]; !slices.Equal(s.Reasons, []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed, v1alpha1.BlindSpotConnectorMissing}) {
		t.Errorf("K8S-01 says ConnectorMissing once: %+v", s)
	}
	for _, f := range res.Findings {
		if f.Check == v1alpha1.CheckGW02 {
			t.Error("a disabled check gave a finding")
		}
	}
}

// AGT-03 cannot read the variables a whole Secret brings: a blind spot,
// never a pass, and its reason stays beside a finding (spec 17 §5.2).
func TestEnvFromIsABlindSpot(t *testing.T) {
	agt03 := func(res Result) v1alpha1.PisteurCheckStatus {
		i := slices.IndexFunc(res.Checks, func(c v1alpha1.PisteurCheckStatus) bool { return c.Check == v1alpha1.CheckAGT03 })
		return res.Checks[i]
	}
	inv := healthy()
	if s := agt03(Sweep(inv, nil)); s.State != v1alpha1.CheckPassed || len(s.Reasons) != 0 {
		t.Errorf("AGT-03 on the healthy platform: %+v", s)
	}
	inv.Agents[0].Pods[0].SecretEnvFrom = []string{containerKagent}
	want := []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotEnvFromNotInspected}
	res := Sweep(inv, nil)
	if s := agt03(res); s.State != v1alpha1.CheckBlindSpot || !slices.Equal(s.Reasons, want) {
		t.Errorf("AGT-03 with an envFrom Secret: %+v", s)
	}
	if len(res.Findings) != 0 {
		t.Errorf("an envFrom Secret gave findings: %v", summarize(res.Findings))
	}
	inv.Agents[0].Pods[0].Env = append(inv.Agents[0].Pods[0].Env, EnvName{Container: containerSetup, Name: "ANTHROPIC_API_KEY"})
	if s := agt03(Sweep(inv, nil)); s.State != v1alpha1.CheckFailed || !slices.Equal(s.Reasons, want) {
		t.Errorf("AGT-03 failed with an envFrom Secret: %+v", s)
	}
	if s := agt03(Sweep(inv, []v1alpha1.PisteurCheck{v1alpha1.CheckAGT03})); s.State != v1alpha1.CheckDisabled || len(s.Reasons) != 0 {
		t.Errorf("AGT-03 disabled: %+v", s)
	}
}

// The proposed Markers patch the Ranger's spec and close their findings;
// an absent Ranger gets none (spec 17 §6.2).
func TestProposedMarkers(t *testing.T) {
	inv := healthy()
	inv.Ranger.Spec.Level = v1alpha1.LevelApprentice
	inv.Ranger.Spec.Caps = v1alpha1.Caps{}
	inv.Ranger.Spec.Masking = v1alpha1.Masking{}
	res := Sweep(inv, nil)
	type marker struct {
		ID, Kind string
		Patch    []string
	}
	gotMarkers := make([]marker, 0, len(res.Markers))
	for _, m := range res.Markers {
		g := marker{ID: m.ID, Kind: string(m.Marker)}
		for _, op := range m.RangerPatch {
			g.Patch = append(g.Patch, op.Op+" "+op.Path+" "+string(op.Value.Raw))
		}
		gotMarkers = append(gotMarkers, g)
		for _, id := range m.Closes {
			if !slices.ContainsFunc(res.Findings, func(f v1alpha1.PisteurFinding) bool { return f.ID == id && f.Marker == m.ID }) {
				t.Errorf("%s closes %s, which does not point back to it", m.ID, id)
			}
		}
	}
	want := []marker{
		{MarkerIDBudgets, "Budgets", []string{`replace /level "Practitioner"`, `add /caps/gateway {"requestsPerMinute":60}`}},
		{MarkerIDMasking, "Masking", []string{`add /masking/builtins ["CreditCard","Email","PhoneNumber","Ssn"]`, `replace /level "Practitioner"`}},
	}
	if diff := cmp.Diff(want, gotMarkers); diff != "" {
		t.Errorf("markers (-want +got):\n%s", diff)
	}
	inv.Ranger = nil
	if res := Sweep(inv, nil); len(res.Markers) != 0 {
		t.Errorf("markers proposed with no Ranger: %+v", res.Markers)
	}
}

// Findings sort by severity, check and object; their ids are stable and
// tell objects apart.
func TestFindingOrderAndIDs(t *testing.T) {
	a := v1alpha1.ObjectReference{Group: kagentGroup, Kind: kindAgent, Namespace: engNS, Name: "a"}
	b := a
	b.Name = "b"
	a2 := a
	if FindingID(v1alpha1.CheckAGT03, a) != FindingID(v1alpha1.CheckAGT03, a2) || FindingID(v1alpha1.CheckAGT03, a) == FindingID(v1alpha1.CheckAGT03, b) ||
		FindingID(v1alpha1.CheckAGT03, a) == FindingID(v1alpha1.CheckGW01, a) {
		t.Error("finding ids are not stable per check and object")
	}
	fs := []v1alpha1.PisteurFinding{
		{Check: v1alpha1.CheckGW02, Severity: v1alpha1.SeverityMedium},
		{Check: v1alpha1.CheckAGT03, Severity: v1alpha1.SeverityCritical, Object: b},
		{Check: v1alpha1.CheckAGT01, Severity: v1alpha1.SeverityMedium},
		{Check: v1alpha1.CheckAGT03, Severity: v1alpha1.SeverityCritical, Object: a},
	}
	Sort(fs)
	order := make([]string, 0, len(fs))
	for _, f := range fs {
		order = append(order, string(f.Check)+"/"+f.Object.Name)
	}
	if diff := cmp.Diff([]string{"AGT-03/a", "AGT-03/b", "AGT-01/", "GW-02/"}, order); diff != "" {
		t.Errorf("order (-want +got):\n%s", diff)
	}
	if got := Remedy(v1alpha1.CheckAGT03); got != "docs/how-to/pisteur-findings.md#agt-03" {
		t.Errorf("remedy %s", got)
	}
}

// Every reason belongs to exactly the checks spec 17 §6.1 gives it, and the
// catalog holds the API's fifteen checks.
func TestCatalogMatchesTheAPI(t *testing.T) {
	ids := make([]v1alpha1.PisteurCheck, len(Catalog))
	for i, c := range Catalog {
		ids[i] = c.ID
		if len(c.Reasons) == 0 {
			t.Errorf("%s has no reason", c.ID)
		}
	}
	if !slices.Equal(ids, v1alpha1.PisteurChecks) {
		t.Errorf("catalog %v, API %v", ids, v1alpha1.PisteurChecks)
	}
	if severity(mustLookup(t, v1alpha1.CheckMCP04), v1alpha1.ReasonOverriddenToRead) != v1alpha1.SeverityHigh ||
		severity(mustLookup(t, v1alpha1.CheckMCP04), v1alpha1.ReasonWriteVerbName) != v1alpha1.SeverityMedium {
		t.Error("MCP-04's severity per reason")
	}
}

func TestParseAllowList(t *testing.T) {
	for _, tools := range [][]string{nil, {toolPodsList}, {"a", "b \"quoted\""}} {
		want := tools
		if want == nil {
			want = []string{}
		}
		if diff := cmp.Diff(want, ParseAllowList(routes.Expression(tools))); diff != "" {
			t.Errorf("%v (-want +got):\n%s", tools, diff)
		}
	}
	for _, expr := range []string{"true", `mcp.tool.name in ["a"] || true`, `mcp.tool.name in [a]`} {
		if got := ParseAllowList(expr); got != nil {
			t.Errorf("%q read as an allow-list: %v", expr, got)
		}
	}
}

// kagent bounds no tool or server name, the evidence field holds 512
// characters: a 600-character tool name, the very case AGT-04 hunts, is
// named by its index and a short hash, the same at every sweep, and two
// such names stay apart.
func TestLongToolNameStaysUnderTheFieldBound(t *testing.T) {
	long := func(c string) string { return strings.Repeat(c, 600) }
	fields := func() []string {
		inv := healthy()
		inv.Agents[0].Tools[0].Names = append(inv.Agents[0].Tools[0].Names, long("x"), long("y"))
		var out []string
		for _, f := range Sweep(inv, nil).Findings {
			for _, e := range f.Evidence {
				if e.Reason == v1alpha1.ReasonClassAboveLevel {
					out = append(out, e.Field)
				}
			}
		}
		return out
	}
	first := fields()
	if len(first) != 2 || first[0] == first[1] {
		t.Fatalf("fields %q, want two distinct", first)
	}
	for i, f := range first {
		want := "spec.declarative.tools[" + docServer + "].toolNames[#" + strconv.Itoa(i+2) + "~"
		if len(f) > 512 || !strings.HasPrefix(f, want) {
			t.Errorf("field %q (%d characters), want under 512 starting %q", f, len(f), want)
		}
	}
	if diff := cmp.Diff(first, fields()); diff != "" {
		t.Errorf("fields not stable (-first +second):\n%s", diff)
	}
}

// bareDefaults is the platform the chart installs when nothing is hardened
// (charts/takecare/values.yaml as it ships, with a model and one Doc): the
// Ranger at Apprentice with its default masking patterns and no cap, no
// traces' endpoint on the platform, and so neither the engine's tracing nor
// the collector's rule in the agents' egress.
func bareDefaults() *Inventory {
	inv := healthy()
	inv.Ranger.Spec.Level = v1alpha1.LevelApprentice
	inv.Ranger.Spec.Masking.Builtins = []v1alpha1.MaskingBuiltin{"CreditCard", "Email", "PhoneNumber", "Ssn"}
	inv.Ranger.Spec.Caps = v1alpha1.Caps{}
	inv.Platform.OTLPEndpoint = ""
	pod := &inv.Agents[0].Pods[0]
	pod.Env = slices.DeleteFunc(pod.Env, func(e EnvName) bool { return slices.Contains(TraceEndpointVariables, e.Name) })
	inv.NetworkPolicies = []networkingv1.NetworkPolicy{agentsEgress(false), addonIngress()}
	delete(inv.ServicePorts, "takecare-otel-collector")
	return inv
}

// A chart installed on its bare defaults is not hardened, and the Pisteur
// says so with exactly three findings, the ones the how-to names with the
// values that clear each (docs/how-to/pisteur-findings.md, "A fresh
// install"): the Ranger audits without masking, no cap applies to the
// agent, and no trace is exported. Anything more would be a check that
// cannot pass on the chart's own defaults; anything less, a how-to that
// promises a finding the Pisteur no longer gives.
func TestBareDefaultsGiveExactlyThreeFindings(t *testing.T) {
	res := Sweep(bareDefaults(), nil)
	want := []got{
		{Check: v1alpha1.CheckAGT01, Severity: v1alpha1.SeverityMedium, Reasons: []v1alpha1.FindingReason{v1alpha1.ReasonRangerBelowPractitioner}, Fields: []string{fieldRangerLevel}},
		{Check: v1alpha1.CheckGW02, Severity: v1alpha1.SeverityMedium, Reasons: []v1alpha1.FindingReason{v1alpha1.ReasonMaskingAudit}, Fields: []string{fieldRangerLevel}},
		{Check: v1alpha1.CheckTRC01, Severity: v1alpha1.SeverityMedium, Reasons: []v1alpha1.FindingReason{v1alpha1.ReasonNoTraceExport}, Fields: []string{fieldPlatformOTLP}},
	}
	have := summarize(res.Findings)
	slices.SortFunc(have, func(a, b got) int { return cmpString(string(a.Check), string(b.Check)) })
	if d := cmp.Diff(want, have); d != "" {
		t.Errorf("findings on the chart's bare defaults (-want +got):\n%s", d)
	}
	// The how-to names each of the three with its reason, under one heading.
	doc, err := os.ReadFile("../../docs/how-to/pisteur-findings.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(doc), "\n## A fresh install\n")
	if !ok {
		t.Fatal(`the how-to has no "A fresh install" section`)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, g := range want {
		if name := "`" + string(g.Check) + "` `" + string(g.Reasons[0]) + "`"; !strings.Contains(section, name) {
			t.Errorf("the how-to's fresh install section does not name %s", name)
		}
	}
}
