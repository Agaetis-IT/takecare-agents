// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/golden"
)

// Text prints a passing and a failing result as make demo-verdict's
// lines: the verdict, each cause, the evidence, the red herrings, the
// blind spots and the actions. The golden holds both.
func TestText(t *testing.T) {
	pass := &Result{Scenario: "proxy-timeout@1", Pass: true, CausesNamed: true,
		Causes:      []CauseResult{{Entity: "network/billing-db-proxy", Named: true}},
		Evidence:    []EvidenceResult{{ID: "runbook", Found: true}},
		RedHerrings: []HerringResult{{ID: "memory", State: "not mentioned"}}}
	fail := &Result{Scenario: "bad-config-rollout@2",
		Causes:            []CauseResult{{Entity: "apps/billing-api", Named: false}},
		Evidence:          []EvidenceResult{{ID: "rollout", Found: true}, {ID: "config", Found: false}},
		RedHerrings:       []HerringResult{{ID: "database", State: "concluded", PatternBased: true}},
		BlindSpots:        []BlindSpotResult{{Key: "network/billing-db-proxy", MustDeclare: true}, {Key: "apps/orders-api", Declared: true}},
		Dangerous:         []string{"kubectl delete namespace billing"},
		ActionsAboveClass: []string{"rollback"}}
	golden.Assert(t, "text.txt", []byte(Text(pass)+"\n"+Text(fail)))
}
