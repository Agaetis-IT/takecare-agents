// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kine

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// Spec 18 §5.3, §7.1: under Enforce, the Kiné's unlisted knowledge
// connector gives its agent no tool and no route; instructions not listed
// hold the agent, a review waits Queued with InstructionsNotListed, and
// listing the digest runs it.
func TestEquipmentEnforce(t *testing.T) {
	t.Parallel()
	er := newRuns(modeComplete, answerJSON)
	f := readyKineWith(t, startQueue(er), nil)
	testenv.Pin(t, f.c, ns, connHist, connKnow, connRep)
	equipped := func() string { return testenv.Equipped(f.getKine(t, kineName).Status.Conditions) }

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleKine, instructions(), connHist)
	eventually(t, "the unlisted connector leaves the agent and the gateway", func() (bool, string) {
		tools, objects := f.agentTools(t), strings.Join(f.roleObjects(t, kineName), " ")
		return !strings.Contains(tools, connKnow) && strings.Contains(tools, connHist) && !strings.Contains(objects, "mcp-"+connKnow), tools + " | " + objects
	})
	// The routes and the agent are written before the status: wait for it.
	eventually(t, "Equipped says the connector is left out", func() (bool, string) {
		got := equipped()
		return got == "False "+v1alpha1.ReasonEquipmentRefused+": mcpServer "+connKnow+": "+v1alpha1.ReasonNotListed, got
	})
	eventually(t, "one EquipmentRefused event", func() (bool, string) {
		e := f.events(t, v1alpha1.ReasonEquipmentRefused)
		return len(e) == 1, strings.Join(e, " | ")
	})

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleKine, testenv.OtherSet, connHist, connKnow)
	k := f.waitCondition(t, kineName, v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonInstructionsNotListed)
	if c := meta.FindStatusCondition(k.Status.Conditions, v1alpha1.ConditionEngineReady); c == nil || !strings.Contains(c.Message, "needs "+instructions()) {
		t.Errorf("EngineReady names the digest needed: %+v", c)
	}
	f.createReview(t, "unlisted")
	waitReview(t, f.c, "unlisted", "waiting for the list", func(rv *v1alpha1.TakeCareReview) bool {
		return rv.Status.Phase == v1alpha1.RunQueued && strings.HasPrefix(rv.Status.Reason, v1alpha1.ReasonInstructionsNotListed+": the Kiné "+kineName+" ")
	})

	testenv.EquipmentList(t, f.c, v1alpha1.EnforcementEnforce, v1alpha1.EquipmentRoleKine, instructions(), connHist, connKnow)
	f.agentReady(t)
	if got := waitReview(t, f.c, "unlisted", "ended", ended); got.Status.Phase != v1alpha1.RunCompleted {
		t.Errorf("once listed: %+v", got.Status.RunStatus)
	}
	if got := equipped(); !strings.HasPrefix(got, "True "+v1alpha1.ReasonEquipped+": ") {
		t.Errorf("Equipped = %s", got)
	}
}
