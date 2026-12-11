// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/pause"
)

// status collects one reconciliation's verdicts before they are written.
type status struct {
	generation int64
	level      v1alpha1.Level
	conditions []metav1.Condition
	// pendingSince is when a new rendering of the agent started waiting
	// for a running survey; heldUntil is that survey's deadline.
	// prevPending is the status's, read at the reconcile's start.
	pendingSince, prevPending *metav1.Time
	heldUntil                 time.Time
	// agentExpected: the Intendant has a model and a tool, so an agent.
	agentExpected bool
	// agent is the agent's render, when it has one, which its Bib names.
	agent *engine.Agent
	// now is the reconcile's clock reading: a condition that changes
	// transitions at it, the time the triggers compare with.
	now time.Time
	// pause is the person's pause as read in this reconcile (ADR 0023).
	pause pause.State
}

func (s *status) set(condType string, ok bool, reason, message string) {
	c := metav1.Condition{Type: condType, Status: metav1.ConditionFalse, Reason: reason, Message: message, ObservedGeneration: s.generation, LastTransitionTime: metav1.NewTime(s.now)}
	if ok {
		c.Status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&s.conditions, c)
}

func (s *status) isTrue(condType string) bool {
	return meta.IsStatusConditionTrue(s.conditions, condType)
}

func (s *status) reason(condType string) string {
	if c := meta.FindStatusCondition(s.conditions, condType); c != nil {
		return c.Reason
	}
	return ""
}

// ready sets Ready: the Map read, a valid schedule and the routes
// rendered. An optional connector that cannot be read degrades the survey
// (its layers are not seen) without stopping it; Expert works as
// Practitioner (LevelSupported says so) without stopping it either.
func (s *status) ready(suspended bool) {
	if suspended {
		s.set(v1alpha1.ConditionReady, false, ReasonSuspended, "spec.suspend is set: the Intendant surveys nothing")
		return
	}
	connectorsOK := s.isTrue(v1alpha1.ConditionConnectorsReady) || s.reason(v1alpha1.ConditionConnectorsReady) == ReasonConnectorDegrade
	for _, c := range []struct {
		ok   bool
		kind string
	}{
		{connectorsOK, v1alpha1.ConditionConnectorsReady},
		{s.isTrue(ConditionScheduleValid), ConditionScheduleValid},
		{s.isTrue(ConditionRoutesReady), ConditionRoutesReady},
	} {
		if !c.ok {
			msg := c.kind + " is False"
			if found := meta.FindStatusCondition(s.conditions, c.kind); found != nil {
				msg = c.kind + ": " + found.Message
			}
			s.set(v1alpha1.ConditionReady, false, ReasonNotReady, msg)
			return
		}
	}
	s.set(v1alpha1.ConditionReady, true, ReasonReady, "the Intendant reads the Map and the ground through its routes on the gateway")
}
