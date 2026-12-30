// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package fakellm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach"
)

// coachTools are the tools the e2e Coach's agent is offered: the
// kubernetes connector's read tools that are not content, and ask_user,
// which kagent gives every agent. Never the metrics connector's.
var coachTools = []string{
	"events_list", "namespaces_list", "pods_get", toolPodsList, "pods_list_in_namespace", "pods_top", "resources_get", "resources_list",
	toolAskUser,
}

// The hand-written e2e fixture of the Coach's reviews (spec 19 §17): its
// one exchange is the first call of the Coach's conversation, and its
// answer is read by the Coach's own parser and recorded on the findings the
// peak-ceiling scenery gives, none of its ids unknown.
func TestCoachReviewFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "e2e", "coach-review.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f Fixtures
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Source != sourceHand || len(f.Exchanges) != 1 {
		t.Fatalf("source %q, %d exchanges: want hand-written, 1", f.Source, len(f.Exchanges))
	}
	req := Request{Model: modelE2E, Messages: []Message{{Role: roleSystem}, {Role: roleUser}}}
	for _, name := range coachTools {
		var tool Tool
		tool.Function.Name = name
		req.Tools = append(req.Tools, tool)
	}
	if got, want := f.Exchanges[0].Fingerprint.Key(), Of(&req).Key(); got != want {
		t.Errorf("fingerprint %s, want %s (the Coach's first call)", got, want)
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(f.Exchanges[0].Response, &resp); err != nil {
		t.Fatal(err)
	}
	answer, err := coach.Parse(resp.Choices[0].Message.Content)
	if err != nil {
		t.Fatal(err)
	}
	st := v1alpha1.TakeCarePeakReviewStatus{
		Verdicts: []v1alpha1.PeakVerdictLine{{Peak: "next", Verdict: v1alpha1.PeakNotReady}},
		Findings: []v1alpha1.PeakFinding{
			{ID: "H-MAX/next/demo-apps/Deployment/checkout-api"},
			{ID: "R-QUO/next/demo-apps/ResourceQuota/demo-apps"},
		},
	}
	if reason := coach.Record(answer, &st); reason != "" {
		t.Error(reason)
	}
	if st.Verdicts[0].Summary == "" || st.Findings[0].Text == "" || st.Findings[1].Text == "" || len(st.BlindSpots) != 0 {
		t.Errorf("recorded %+v, %+v, blind spots %+v: want every text, no unknown id", st.Verdicts, st.Findings, st.BlindSpots)
	}
}
