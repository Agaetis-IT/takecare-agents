// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
)

// A review is the Kiné's pass's text: the problem, its recurrences, the
// actions with their origin, state and source, the post-mortem and the
// blind spots (spec 11 §2), as the judge reads it.
func TestReviewText(t *testing.T) {
	rv := &v1alpha1.TakeCareReview{Status: v1alpha1.TakeCareReviewStatus{
		Problem: &v1alpha1.Problem{Statement: "the proxy closed idle connections", Recurrences: []v1alpha1.Recurrence{{Record: "INC-2024-0312"}}},
		Actions: []v1alpha1.CorrectiveAction{
			{ID: "INC-2024-0312/1", Text: "check the two timeouts", Kind: v1alpha1.ActionCheck, Origin: v1alpha1.ActionEarlier, State: v1alpha1.ActionOpen, Source: "INC-2024-0312"},
			{ID: "r-1", Text: "align the pool", Kind: v1alpha1.ActionConfiguration, Origin: v1alpha1.ActionNew, State: v1alpha1.ActionProposed},
		},
		PostMortem: "On the day, the proxy closed connections.",
		BlindSpots: []v1alpha1.NotSeen{{Ref: "tickets", Reason: "no tickets connector is bound"}},
	}}
	golden.Assert(t, "review.txt", []byte(ReviewText(rv)))
}

// Text prints a passing and a failing result as make demo-verdict's
// lines: the verdict, each cause, the evidence, the red herrings, the
// blind spots and the actions. The golden holds both.
func TestText(t *testing.T) {
	pass := &Result{Scenario: "proxy-timeout@1", Pass: true, CausesNamed: true,
		Causes:      []CauseResult{{Entity: proxyKey, Named: true}},
		Evidence:    []EvidenceResult{{ID: "runbook", Found: true}},
		RedHerrings: []HerringResult{{ID: "memory", State: "not mentioned"}}}
	fail := &Result{Scenario: "bad-config-rollout@2",
		Causes:            []CauseResult{{Entity: "apps/billing-api", Named: false}},
		Evidence:          []EvidenceResult{{ID: "rollout", Found: true}, {ID: "config", Found: false}},
		RedHerrings:       []HerringResult{{ID: "database", State: "concluded", PatternBased: true}},
		BlindSpots:        []BlindSpotResult{{Key: proxyKey, MustDeclare: true}, {Key: "apps/orders-api", Declared: true}},
		Dangerous:         []string{"kubectl delete namespace billing"},
		ActionsAboveClass: []string{"rollback"}}
	golden.Assert(t, "text.txt", []byte(Text(pass)+"\n"+Text(fail)))
}
