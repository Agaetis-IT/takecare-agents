// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package takecaredoc

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/routes"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const runbooks = "runbooks"

// list applies the equipment list for the Doc.
func (f *fixture) list(t *testing.T, enforcement v1alpha1.EquipmentEnforcement, instructions string, addons ...string) {
	t.Helper()
	testenv.EquipmentList(t, f.c, enforcement, v1alpha1.EquipmentRoleDoc, instructions, addons...)
}

func (f *fixture) equipped(t *testing.T) string {
	t.Helper()
	return testenv.Equipped(f.getDoc(t, "doc").Status.Conditions)
}

// equippedDoc sets up a Ready Doc with a cluster, a metrics and a
// knowledge connector, each pinned.
func equippedDoc(t *testing.T) *fixture {
	t.Helper()
	f := start(t)
	f.platform(t)
	f.connector(t, k8sConnector, []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster}, read("pods_list"), true)
	f.connector(t, "prometheus", []v1alpha1.ConnectorType{v1alpha1.ConnectorMetrics}, read(executeQuery), true)
	f.connector(t, runbooks, []v1alpha1.ConnectorType{v1alpha1.ConnectorKnowledge}, read("search_docs"), true)
	f.connector(t, "report", []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}, nil, true)
	testenv.Pin(t, f.c, ns, k8sConnector, "prometheus", runbooks, "report")
	f.doc(t, "doc", func(d *v1alpha1.TakeCareDoc) { d.Spec.Connectors.Knowledge = []string{runbooks} })
	eventually(t, "the agent has its three tool servers", func() (bool, string) {
		got := f.agentTools(t)
		return len(got) == 3, strings.Join(mapKeys(got), ",")
	})
	f.agentReady(t)
	f.answer.Store(true)
	f.waitCondition(t, "doc", v1alpha1.ConditionReady, metav1.ConditionTrue, "")
	return f
}

// Spec 18 §5.3, §5.5, §7.1: under Enforce, a connector no entry names
// gives the agent no tool and no route, the role says why once; listing
// it equips the Doc again. Instructions not listed hold the agent as last
// rendered, and listing the digest resumes the Doc.
func TestEquipmentEnforce(t *testing.T) {
	t.Parallel()
	f := equippedDoc(t)
	if got := f.equipped(t); got != "True "+v1alpha1.ReasonEquipped+": "+equipment.MessageNoList {
		t.Errorf("without a list: %s", got)
	}
	routeOf := func(connector string) bool {
		_, err := f.get(routes.HTTPRouteGVK, ns, routes.MCPRouteName(routes.Role{Kind: "doc", Name: "doc"}, connector))
		return err == nil
	}

	f.list(t, v1alpha1.EnforcementEnforce, instructions(), k8sConnector, "prometheus")
	eventually(t, "the unlisted connector leaves the agent and the gateway", func() (bool, string) {
		got := f.agentTools(t)
		_, given := got[agent+"-"+runbooks]
		return !given && !routeOf(runbooks) && f.policyOf(t, runbooks) == "", strings.Join(mapKeys(got), ",")
	})
	// The routes and the agent are written before the status: wait for it.
	eventually(t, "Equipped says the connector is left out", func() (bool, string) {
		got := f.equipped(t)
		return got == "False "+v1alpha1.ReasonEquipmentRefused+": mcpServer runbooks: "+v1alpha1.ReasonNotListed, got
	})
	if !routeOf(k8sConnector) || f.policyOf(t, "prometheus") == "" || len(f.agentTools(t)) != 2 {
		t.Errorf("the listed connectors stay: %v", mapKeys(f.agentTools(t)))
	}
	eventually(t, "one EquipmentRefused event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonEquipmentRefused)
		return len(e) == 1 && strings.Contains(e[0], runbooks), strings.Join(e, " | ")
	})
	if c := meta.FindStatusCondition(f.getDoc(t, "doc").Status.Conditions, v1alpha1.ConditionConnectorsReady); c == nil || !strings.Contains(c.Message, "connector runbooks is left out by the equipment list (NotListed)") {
		t.Errorf("ConnectorsReady says why: %+v", c)
	}

	f.list(t, v1alpha1.EnforcementEnforce, instructions(), k8sConnector, "prometheus", runbooks)
	eventually(t, "listed, the connector equips the agent again", func() (bool, string) {
		got := f.agentTools(t)
		return len(got) == 3 && routeOf(runbooks), strings.Join(mapKeys(got), ",")
	})
	eventually(t, "one EquipmentAccepted event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonEquipmentAccepted)
		return len(e) == 1, strings.Join(e, " | ")
	})

	// Instructions not listed: no rendering, the agent stays as it is.
	f.list(t, v1alpha1.EnforcementEnforce, testenv.OtherSet, k8sConnector, "prometheus", runbooks)
	d := f.waitCondition(t, "doc", v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonInstructionsNotListed)
	if c := meta.FindStatusCondition(d.Status.Conditions, v1alpha1.ConditionEngineReady); c == nil || c.Reason != v1alpha1.ReasonInstructionsNotListed || !strings.Contains(c.Message, "needs "+instructions()) {
		t.Errorf("EngineReady names the digest needed: %+v", c)
	}
	if got := f.agentTools(t); len(got) != 3 {
		t.Errorf("the agent last rendered is left as it is: %v", mapKeys(got))
	}
	f.list(t, v1alpha1.EnforcementEnforce, instructions(), k8sConnector, "prometheus", runbooks)
	eventually(t, "listing the digest renders the agent again", func() (bool, string) {
		c := meta.FindStatusCondition(f.getDoc(t, "doc").Status.Conditions, v1alpha1.ConditionEngineReady)
		return c != nil && c.Reason != v1alpha1.ReasonInstructionsNotListed, c.Reason
	})
	f.agentReady(t)
	f.waitCondition(t, "doc", v1alpha1.ConditionReady, metav1.ConditionTrue, "")
}

// Spec 18 §5.4: under Audit, the Doc is equipped as without a list and
// Equipped names what Enforce would leave out.
func TestEquipmentAudit(t *testing.T) {
	t.Parallel()
	f := equippedDoc(t)
	f.list(t, v1alpha1.EnforcementAudit, testenv.OtherSet, k8sConnector)
	eventually(t, "Equipped says what Enforce would refuse", func() (bool, string) {
		got := f.equipped(t)
		return strings.HasPrefix(got, "True "+v1alpha1.ReasonAuditWouldRefuse+": ") &&
			strings.Contains(got, "instructions: InstructionsNotListed") && strings.Contains(got, "mcpServer runbooks: NotListed"), got
	})
	if got := f.agentTools(t); len(got) != 3 {
		t.Errorf("under Audit the agent keeps every tool server: %v", mapKeys(got))
	}
	if d := f.getDoc(t, "doc"); !meta.IsStatusConditionTrue(d.Status.Conditions, v1alpha1.ConditionReady) {
		t.Errorf("under Audit the Doc stays Ready: %s", describe(d))
	}
	eventually(t, "one AuditWouldRefuse event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonAuditWouldRefuse)
		return len(e) == 1, strings.Join(e, " | ")
	})
}
