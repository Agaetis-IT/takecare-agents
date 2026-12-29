// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"slices"
	"strings"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

// nodesTogether is a review whose finding is on the nodes together: it has
// no object, and <check>/<peak> for an id. The facts are the collector's
// own; the review goes on from them as after a restart, through the
// message, the agent's answer and the status.
func nodesTogether(s *stage) {
	const id, change, more, summary = "N-CAP/winter-sales", "c-1", "More room.", "The nodes give."
	var facts collect.Result
	ofCase(s.t, "expected.yaml", &facts)
	if len(facts.Findings) != 1 || facts.Findings[0].ID != id || facts.Findings[0].Object != nil {
		s.t.Fatalf("the case finds %+v", facts.Findings)
	}
	s.engine.text = "```json\n" + `{"findings": [{"id": "` + id + `", "text": "` + goodText + `"}], "changes": [{"id": "` + change + `", "text": "` + more + `"}],
 "summaries": [{"peak": "winter-sales", "summary": "` + summary + `"}]}` + "\n```"
	c := s.ready("a", nil)
	s.review("r", "a", func(rv *v1alpha1.TakeCarePeakReview) { rv.OwnerReferences = []metav1.OwnerReference{*ownerRef(c)} })
	s.left("r", s.clock.Now())
	s.status("r", func(st *v1alpha1.TakeCarePeakReviewStatus) {
		st.Peaks, st.Findings, st.Verdicts, st.BlindSpots = facts.Peaks, facts.Findings, facts.Verdicts, facts.BlindSpots
		st.Plan = &v1alpha1.PeakPlan{Changes: facts.Changes, Floor: facts.Floor}
		st.Counts = &facts.Counts
	})
	s.play()
	st := s.phase("r", v1alpha1.RunCompleted, "").Status
	want := facts.Findings[0]
	want.Text = goodText
	if d := cmp.Diff([]v1alpha1.PeakFinding{want}, st.Findings); d != "" {
		s.t.Errorf("findings:\n%s", d)
	}
	if st.Reason != "" || st.Plan == nil || len(st.Plan.Changes) != 1 || st.Plan.Changes[0].Text != more || st.Verdicts[0].Summary != summary ||
		slices.ContainsFunc(st.BlindSpots, func(b v1alpha1.PeakBlindSpot) bool { return b.Reason == v1alpha1.PeakBlindUnknownFindingID }) {
		s.t.Errorf("status %+v", st)
	}
	sent, _ := s.engine.seen()
	if len(sent) != 1 || len(s.ground.collections()) != 0 {
		s.t.Fatalf("sent %d times, collected %d times", len(sent), len(s.ground.collections()))
	}
	for line := range strings.Lines(sent[0].Message) {
		if strings.Contains(line, `"id":"`+id+`"`) {
			if strings.Contains(line, `"object"`) || !strings.Contains(line, `"cpuShortfall"`) {
				s.t.Errorf("the finding is sent as %s", line)
			}
			return
		}
	}
	s.t.Errorf("the finding is not in the message:\n%s", sent[0].Message)
}
