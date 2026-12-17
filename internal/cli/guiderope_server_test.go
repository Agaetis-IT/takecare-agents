// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	ropesrv "github.com/agaetis-it/takecare-agents/internal/rope"
)

// A Guide's record, the runbook it cites and that source's kind.
const (
	ropeRecord  = "guide-platform-0a1b2c3d"
	rb014       = "RB-014"
	kindRunbook = "Runbook"
	stepFour    = "Step 4 of 7."
)

// The Rope's endpoint writes what the command reads (spec 16 §5.4): the
// tasks rope.Task makes from the records, sent over the wire as JSON, are
// read by the command's own reader into the turn, the outcome, the
// sources, the runbook step and the blind spots.
func TestRopeTasksReadByTheCommand(t *testing.T) {
	g := &v1alpha1.TakeCareGuide{}
	g.Name = "platform"
	g.Status.BlindSpots = []v1alpha1.BlindSpot{{Entity: "service/ledger", Reason: "NotOnGround"}}
	record := func(outcome v1alpha1.TurnOutcome, answer, reason string, edge bool) *v1alpha1.TakeCareConversation {
		c := &v1alpha1.TakeCareConversation{}
		c.Name = ropeRecord
		c.Spec.Level = v1alpha1.LevelPractitioner
		done := metav1.NewTime(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
		c.Status.Phase, c.Status.CompletedAt, c.Status.Outcome, c.Status.Reason = v1alpha1.RunCompleted, &done, outcome, reason
		c.Status.TurnCount = 1
		if edge {
			c.Status.Degraded = &v1alpha1.Degradation{Reason: ropesrv.EdgeReason}
		}
		turn := v1alpha1.ConversationTurn{Answer: answer, Outcome: outcome}
		if outcome == v1alpha1.TurnAnswered {
			turn.Sources = []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rb014}}
			turn.Runbook = &v1alpha1.RunbookStep{Name: rb014, Step: 4, Of: 7}
		}
		c.Status.Turns = []v1alpha1.ConversationTurn{turn}
		return c
	}
	cases := []struct {
		name   string
		record *v1alpha1.TakeCareConversation
		want   turnResult
	}{
		{"answered", record(v1alpha1.TurnAnswered, stepFour, "", true), turnResult{
			Conversation: ropeRecord, Turn: 1, Outcome: outcomeAnswered, Text: stepFour,
			Sources: []ropeSource{{Kind: kindRunbook, Ref: rb014}}, Runbook: &ropeRunbook{Name: rb014, Step: 4, Of: 7},
			BlindSpots: g.Status.BlindSpots,
		}},
		{"refused by the Guide", record(v1alpha1.TurnRefused, "I cannot see the ledger's database.", "", false), turnResult{
			Conversation: ropeRecord, Turn: 1, Outcome: outcomeRefused, Text: "I cannot see the ledger's database.",
			Sources: []ropeSource{},
		}},
		{"refused by the endpoint", record(v1alpha1.TurnRefused, "", ropesrv.PhraseEmpty, false), turnResult{
			Conversation: ropeRecord, Outcome: outcomeRefused, Text: ropesrv.PhraseEmpty,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := json.Marshal(ropesrv.Task(tc.record, g))
			if err != nil {
				t.Fatal(err)
			}
			var task a2a.Task
			if err := json.Unmarshal(wire, &task); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, *result(&task)); d != "" {
				t.Errorf("the command reads (-want +got):\n%s\nfrom %s", d, wire)
			}
		})
	}
}

// A conversation's turns, as the endpoint returns them in full mode (spec
// 16 §6.2, §6.3), are read by the command: a later turn's number and its
// context, the Guide's question back as Asked, and a message after the
// conversation's end as Ended with its phrase.
func TestRopeTurnTasksReadByTheCommand(t *testing.T) {
	g := &v1alpha1.TakeCareGuide{}
	g.Name = stubGuide
	c := &v1alpha1.TakeCareConversation{}
	c.Name = ropeRecord
	c.Spec.Mode, c.Spec.Level = v1alpha1.ModeFull, v1alpha1.LevelPractitioner
	c.Status.Phase = v1alpha1.RunCompleted
	c.Status.Turns = []v1alpha1.ConversationTurn{
		{Answer: stepFour, Outcome: v1alpha1.TurnAnswered, Sources: []v1alpha1.ConversationSource{{Kind: kindRunbook, Ref: rb014}}},
		{Answer: "Which namespace, shop or payments?", Outcome: v1alpha1.TurnAsked},
	}
	c.Status.TurnCount = 2
	read := func(task *a2a.Task) turnResult {
		t.Helper()
		wire, err := json.Marshal(task)
		if err != nil {
			t.Fatal(err)
		}
		var back a2a.Task
		if err := json.Unmarshal(wire, &back); err != nil {
			t.Fatal(err)
		}
		return *result(&back)
	}
	for name, tc := range map[string]struct {
		task *a2a.Task
		want turnResult
	}{
		"turn 1":         {ropesrv.TurnTask(c, g, 1), turnResult{Conversation: ropeRecord, Turn: 1, Outcome: outcomeAnswered, Text: stepFour, Sources: []ropeSource{{Kind: kindRunbook, Ref: rb014}}}},
		"asked":          {ropesrv.TurnTask(c, g, 2), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeAsked, Text: "Which namespace, shop or payments?", Sources: []ropeSource{}}},
		"after its end":  {ropesrv.EndedTask(c, ""), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded}},
		"at max turns":   {ropesrv.EndedTask(c, ropesrv.EndReason(ropesrv.EndMaxTurns)), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded, EndCause: v1alpha1.ReasonEndMaxTurns}},
		"at stored size": {ropesrv.EndedTask(c, ropesrv.EndReason(ropesrv.EndStoredSize)), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded, EndCause: v1alpha1.ReasonEndStoredSize}},
		"when idle":      {ropesrv.EndedTask(c, ropesrv.EndReason(ropesrv.EndIdle)), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded, EndCause: v1alpha1.ReasonEndIdle}},
		"guide gone":     {ropesrv.EndedTask(c, ropesrv.EndReason(ropesrv.EndGuideGone)), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded, EndCause: v1alpha1.ReasonEndGuideGone}},
		"log form":       {ropesrv.EndedTask(c, ropesrv.EndMaxTurns), turnResult{Conversation: ropeRecord, Turn: 2, Outcome: outcomeEnded, Text: ropesrv.PhraseEnded}},
	} {
		t.Run(name, func(t *testing.T) {
			if d := cmp.Diff(tc.want, read(tc.task)); d != "" {
				t.Errorf("the command reads (-want +got):\n%s", d)
			}
			if tc.task.ContextID != ropeRecord {
				t.Errorf("context %q, want the record's name", tc.task.ContextID)
			}
		})
	}
	// Every cause the Rope gives has its plain words in the command.
	causes := []string{ropesrv.EndMaxTurns, ropesrv.EndStoredSize, ropesrv.EndIdle, ropesrv.EndGuideGone}
	for _, cause := range causes {
		if _, ok := endCauses[ropesrv.EndReason(cause)]; !ok {
			t.Errorf("the command has no plain words for the cause %s", cause)
		}
	}
	if len(endCauses) != len(causes) {
		t.Errorf("the command knows %d causes, the Rope gives %d", len(endCauses), len(causes))
	}
}
