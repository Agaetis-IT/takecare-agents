// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/surveyagent"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// Spec 18 §5.2, §5.3: under Enforce, a cluster connector left out keeps
// its route with only the import's tools and gives the agent none, a
// knowledge connector left out loses its route; instructions not listed
// leave the agent last rendered as it is, with EngineReady False, and
// listing them renders it again.
func TestEquipmentEnforce(t *testing.T) {
	t.Parallel()
	const name = "equipped"
	f := start(t)
	f.platform(t)
	f.connector(t, connMap, v1alpha1.ConnectorMap, []string{mcp.MapEntryTool, mcp.MapListTool, toolPath})
	f.connector(t, connCluster, v1alpha1.ConnectorCluster, []string{toolNamespaces, toolResources, toolResourcesGet})
	f.connector(t, connKnowledge, v1alpha1.ConnectorKnowledge, []string{toolRunbooks})
	testenv.Pin(t, f.c, ns, connMap, connCluster, connKnowledge)
	f.intendant(t, name, func(in *v1alpha1.TakeCareIntendant) {
		in.Spec.Connectors.Knowledge = []string{connKnowledge}
	})
	f.waitTools(t, name, 3)

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleIntendant, instructions(), connMap)
	in := f.wait(t, name, func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionEquipped)
		return c != nil && c.Reason == v1alpha1.ReasonEquipmentRefused
	})
	if got := testenv.Equipped(in.Status.Conditions); !strings.Contains(got, "mcpServer "+connCluster+": NotListed") || !strings.Contains(got, "mcpServer "+connKnowledge+": NotListed") {
		t.Errorf("Equipped: %s", got)
	}
	got := f.waitTools(t, name, 1)
	if _, ok := got[surveyagent.AgentName(in)+"-"+connMap]; !ok {
		t.Errorf("the agent lost the listed Map: %v", got)
	}
	if p, ok := f.policy(t, name, connCluster); !ok || p != `mcp.tool.name in ["namespaces_list", "resources_list"]` {
		t.Errorf("the cluster route keeps the import's tools only: %q, %v", p, ok)
	}
	for deadline := time.Now().Add(waitFor); ; time.Sleep(50 * time.Millisecond) {
		if _, ok := f.policy(t, name, connKnowledge); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the knowledge connector's route was not pruned")
		}
	}
	if c := cond(in, v1alpha1.ConditionConnectorsReady); c == nil || !strings.Contains(c.Message, "the survey's import still reads it") {
		t.Errorf("ConnectorsReady: %+v", c)
	}
	f.eventCount(t, v1alpha1.ReasonEquipmentRefused, 1)

	// Instructions not listed: the agent last rendered stays as it is.
	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleIntendant, testenv.OtherSet, connMap, connCluster, connKnowledge)
	f.wait(t, name, func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionEngineReady)
		return c != nil && c.Reason == v1alpha1.ReasonInstructionsNotListed && strings.Contains(c.Message, "needs "+instructions())
	})
	if got := f.agentTools(name); len(got) != 1 {
		t.Errorf("the agent last rendered was changed: %v", got)
	}

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleIntendant, instructions(), connMap, connCluster, connKnowledge)
	in = f.wait(t, name, func(in *v1alpha1.TakeCareIntendant) bool {
		c := cond(in, v1alpha1.ConditionEngineReady)
		return c != nil && c.Reason != v1alpha1.ReasonInstructionsNotListed
	})
	if c := meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionEquipped); c == nil || c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.ReasonEquipped {
		t.Errorf("Equipped: %+v", c)
	}
	f.waitTools(t, name, 3)
	f.eventCount(t, v1alpha1.ReasonEquipmentAccepted, 1)
}

// waitTools waits for the Intendant's agent to hold n tool servers and
// returns them.
func (f *fixture) waitTools(t *testing.T, name string, n int) map[string][]string {
	t.Helper()
	var got map[string][]string
	for deadline := time.Now().Add(waitFor); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got = f.agentTools(name); len(got) == n {
			return got
		}
	}
	t.Fatalf("the agent's tool servers: %v, want %d", got, n)
	return nil
}
