// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// agentTools are the tool names coachName's agent is given, sorted by
// server: "<server>: <tool> <tool>…" lines.
func (f *fixture) agentTools(t *testing.T) string {
	t.Helper()
	a, err := f.get(agentGVK, engineNS, coachAgent)
	if err != nil {
		t.Fatal(err)
	}
	entries, _, _ := unstructured.NestedSlice(a.Object, "spec", "declarative", "tools")
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		m, _ := e.(map[string]any)
		server, _, _ := unstructured.NestedString(m, "mcpServer", "name")
		names, _, _ := unstructured.NestedStringSlice(m, "mcpServer", "toolNames")
		out = append(out, server+": "+strings.Join(names, " "))
	}
	return strings.Join(out, " | ")
}

// Spec 18 §5.2, §5.3, §7.1: under Enforce, an agent connector no entry
// names gives the agent none of its tools and loses its route, said once;
// the metrics connector, the collector's, is never refused. Instructions
// not listed leave the agent last rendered as it is and hold the Coach,
// until they are listed. Under Audit, nothing is left out.
func TestEquipment(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, k8sTools, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool}), true)
	f.connector(t, connDep, v1alpha1.ConnectorChanges, tools([]string{listDeployments}), true)
	testenv.Pin(t, f.c, ns, connK8s, connProm, connDep)
	const name = coachName
	f.coach(t, name, func(c *v1alpha1.TakeCareCoach) { c.Spec.Connectors.Changes = []string{connDep} })
	f.agentReady(t)
	c := f.waitCondition(t, name, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	depRoute := routes.MCPRouteName(roleOf(c), connDep)
	if got := f.agentTools(t); !strings.Contains(got, listDeployments) {
		t.Fatalf("without a list the agent has the changes connector's tools: %s", got)
	}
	equipped := func() string { return testenv.Equipped(f.getCoach(t, name).Status.Conditions) }

	// Audit: what Enforce would leave out is named, and nothing is.
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementAudit, v1alpha1.EquipmentRoleCoach, instructions(), connK8s)
	eventually(t, "Audit names the changes connector alone", func() (bool, string) {
		got := equipped()
		return got == "True "+v1alpha1.ReasonAuditWouldRefuse+": mcpServer "+connDep+": "+v1alpha1.ReasonNotListed, got
	})
	if got, objs := f.agentTools(t), strings.Join(f.roleObjects(t, name), " "); !strings.Contains(got, listDeployments) || !strings.Contains(objs, depRoute) {
		t.Errorf("under Audit the changes connector was left out: %s | %s", got, objs)
	}

	// Enforce: the changes connector leaves the agent and the gateway; the
	// metrics connector, unlisted too, is not refused.
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleCoach, instructions(), connK8s)
	eventually(t, "the unlisted connector leaves the agent and the gateway", func() (bool, string) {
		tools, objs := f.agentTools(t), strings.Join(f.roleObjects(t, name), " ")
		return !strings.Contains(tools, listDeployments) && strings.Contains(tools, "resources_list") && !strings.Contains(objs, depRoute), tools + " | " + objs
	})
	eventually(t, "Equipped names the changes connector alone", func() (bool, string) {
		got := equipped()
		return got == "False "+v1alpha1.ReasonEquipmentRefused+": mcpServer "+connDep+": "+v1alpha1.ReasonNotListed, got
	})
	eventually(t, "one EquipmentRefused event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonEquipmentRefused)
		return len(e) == 1, strings.Join(e, " | ")
	})
	if c := meta.FindStatusCondition(f.getCoach(t, name).Status.Conditions, v1alpha1.ConditionConnectorsReady); c == nil ||
		!strings.Contains(c.Message, "metrics connector "+connProm+" is not queried: the argument rule") {
		t.Errorf("the unlisted metrics connector waits for something else than its rule: %+v", c)
	}

	// Instructions not listed: the agent last rendered stays as it is.
	before, err := f.get(agentGVK, engineNS, coachAgent)
	if err != nil {
		t.Fatal(err)
	}
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleCoach, testenv.OtherSet, connK8s, connDep)
	c = f.waitCondition(t, name, v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonInstructionsNotListed)
	if e := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionEngineReady); e == nil || e.Status != metav1.ConditionFalse ||
		e.Reason != v1alpha1.ReasonInstructionsNotListed || !strings.Contains(e.Message, "needs "+instructions()) {
		t.Errorf("EngineReady names the digest needed: %+v", e)
	}
	after, err := f.get(agentGVK, engineNS, coachAgent)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(before.Object["spec"], after.Object["spec"]); diff != "" {
		t.Errorf("the agent changed while its instructions are not listed (-before +after):\n%s", diff)
	}

	// Listed again: the agent has the changes connector's tools back.
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleCoach, instructions(), connK8s, connDep)
	eventually(t, "the agent has the changes connector back", func() (bool, string) {
		got := f.agentTools(t)
		return strings.Contains(got, listDeployments), got
	})
	f.agentReady(t)
	c = f.waitCondition(t, name, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	if got := testenv.Equipped(c.Status.Conditions); !strings.HasPrefix(got, "True "+v1alpha1.ReasonEquipped+": ") {
		t.Errorf("Equipped = %s", got)
	}
}

// A connector's act tool reaches neither the Coach's agent nor its
// route's allow-list, at any level: the Coach reads (spec 19 §9, ADR 0014).
func TestActToolNeverGiven(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	withAct := append(slices.Clone(k8sTools), v1alpha1.ToolStatus{Name: "pods_delete", Class: v1alpha1.ToolAct, Source: "annotation"})
	f.connector(t, connK8s, v1alpha1.ConnectorCluster, withAct, true)
	f.connector(t, connProm, v1alpha1.ConnectorMetrics, tools([]string{collect.QueryTool}), true)
	const name = coachName
	f.coach(t, name, func(c *v1alpha1.TakeCareCoach) { c.Spec.ContentTools = []string{podsLog} })
	f.agentReady(t)
	c := f.waitCondition(t, name, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	route := routes.MCPRouteName(roleOf(c), connK8s)
	eventually(t, "the agent and the allow-list hold the read tools alone", func() (bool, string) {
		got, allow := f.agentTools(t), f.expression(t, route)
		return strings.Contains(got, "pods_list") && !strings.Contains(got, "pods_delete") &&
			allow == `mcp.tool.name in ["pods_list", "pods_log", "resources_list"]`, got + " | " + allow
	})
}
