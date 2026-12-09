// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// Spec 18 §5.3: a maintenance queued while the list does not hold the
// Mécano's instructions waits Queued with InstructionsNotListed, starts
// no run, and runs once the Mécano is Ready again.
func TestRunnerWaitsForTheEquipmentList(t *testing.T) {
	mt := unitMaintenance(mtName, v1alpha1.RunQueued, nil)
	m := unitMecano(v1alpha1.LevelApprentice, func(m *v1alpha1.TakeCareMecano) {
		meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonInstructionsNotListed, Message: "not rendered"})
	})
	f := newRunnerFixture(t, modeDone, mcp.CanaryRefused, m, mt)
	f.start(t, mt)
	f.wait(t, mtName, "waiting for the list", func(mt *v1alpha1.TakeCareMaintenance) bool {
		return mt.Status.Phase == v1alpha1.RunQueued && mt.Status.Reason == v1alpha1.ReasonInstructionsNotListed+": the Mécano "+mecanoName+" waits for the equipment list to hold its instructions"
	})
	f.runs.mu.Lock()
	n := f.runs.starts
	f.runs.mu.Unlock()
	if n != 0 {
		t.Fatalf("a Mécano whose instructions are not listed started %d run(s)", n)
	}
	var cur v1alpha1.TakeCareMecano
	if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(m), &cur); err != nil {
		t.Fatal(err)
	}
	meta.SetStatusCondition(&cur.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: ReasonReady})
	if err := f.c.Status().Update(context.Background(), &cur); err != nil {
		t.Fatal(err)
	}
	f.wait(t, mtName, "ended", isEnded)
}

// Spec 18 §5.2, §5.3 and the product owner's reading of them: under
// Enforce, a code connector no entry names gives the agent none of its
// tools, and its route stays with the collector's tools only; the
// instructions not listed hold the agent and turn Ready False.
func TestEquipmentEnforce(t *testing.T) {
	t.Parallel()
	f := start(t)
	f.platform(t)
	f.connectors(t)
	testenv.Pin(t, f.c, ns, connCluster, connCode)
	f.mecano(t, mecanoName, nil)
	f.agentReady(t)
	f.waitCondition(t, mecanoName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	if got := f.agentTools(t); !strings.Contains(got, "files_list") {
		t.Fatalf("without a list the agent has the code connector's tools: %s", got)
	}

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleMecano, instructions(), connCluster)
	eventually(t, "the agent loses the code connector, the collector keeps its route", func() (bool, string) {
		tools, allow := f.agentTools(t), f.allowList(t, connCode)
		return !strings.Contains(tools, "files_list") && !strings.Contains(tools, "manifests_index") && strings.Contains(tools, "resources_list") &&
			allow == `mcp.tool.name in ["manifests_index", "repositories_list"]`, tools + " | " + allow
	})
	// The routes and the agent are written before the status: wait for it.
	eventually(t, "Equipped and ConnectorsReady say the connector is left out", func() (bool, string) {
		m := f.getMecano(t, mecanoName)
		got := testenv.Equipped(m.Status.Conditions)
		c := meta.FindStatusCondition(m.Status.Conditions, v1alpha1.ConditionConnectorsReady)
		return got == "False "+v1alpha1.ReasonEquipmentRefused+": mcpServer "+connCode+": "+v1alpha1.ReasonNotListed &&
			c != nil && c.Reason == ReasonConnectorsDegraded && strings.Contains(c.Message, "the collector still reads it"), fmt.Sprintf("%s | %+v", got, c)
	})

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleMecano, testenv.OtherSet, connCluster, connCode)
	m := f.waitCondition(t, mecanoName, v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonInstructionsNotListed)
	if c := meta.FindStatusCondition(m.Status.Conditions, v1alpha1.ConditionEngineReady); c == nil || !strings.Contains(c.Message, "needs "+instructions()) {
		t.Errorf("EngineReady names the digest needed: %+v", c)
	}
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleMecano, instructions(), connCluster, connCode)
	f.agentReady(t)
	f.waitCondition(t, mecanoName, v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
	if got := f.agentTools(t); !strings.Contains(got, "files_list") {
		t.Errorf("listed again, the agent has the code connector's tools: %s", got)
	}
}
