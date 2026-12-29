// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// canary is model text that must never reach an error.
const canary = "canary-text-of-the-model"

func fenced(body string) string { return "My reading.\n\n```json\n" + body + "\n```\n" }

const validAnswer = `{"findings": [{"id": "` + hpaMax + `", "text": "Gives first."}, {"id": "` + thr + `", "text": "Was throttled."}],
 "changes": [{"id": "c-1", "text": "Raises the maximum."}],
 "summaries": [{"peak": "winter-sales", "summary": "Checkout gives first."}]}`

func TestParse(t *testing.T) {
	a, err := Parse(fenced(validAnswer))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Findings) != 2 || a.Findings[0].ID != hpaMax || len(a.Changes) != 1 || len(a.Summaries) != 1 {
		t.Errorf("parsed %+v", a)
	}
	if _, err := Parse(fenced(`{"findings": [], "changes": [], "summaries": []}`)); err != nil {
		t.Errorf("an answer with nothing to say: %v", err)
	}
}

func TestParseRefuses(t *testing.T) {
	const rest = `, "changes": [], "summaries": []`
	for _, tc := range []struct{ name, text string }{
		{"empty", ""},
		{"no block", "nothing " + canary},
		{"two blocks", fenced(validAnswer) + fenced(validAnswer)},
		{"not JSON", fenced("{" + canary)},
		{"two values", fenced(`{"findings": []` + rest + `} {}`)},
		{"an array", fenced(`[]`)},
		{"null", fenced(`null`)},
		{"an unknown field", fenced(`{"findings": []` + rest + `, "` + canary + `": 1}`)},
		{"a verdict of its own", fenced(`{"findings": [], "changes": [], "summaries": [{"peak": "p", "summary": "s", "verdict": "Ready"}]}`)},
		{"a severity of its own", fenced(`{"findings": [{"id": "i", "text": "t", "severity": "Watch"}]` + rest + `}`)},
		{"no findings", fenced(`{"changes": [], "summaries": []}`)},
		{"no changes", fenced(`{"findings": [], "summaries": []}`)},
		{"no summaries", fenced(`{"findings": [], "changes": []}`)},
		{"no id", fenced(`{"findings": [{"text": "` + canary + `"}]` + rest + `}`)},
		{"an empty id", fenced(`{"findings": [{"id": "", "text": "t"}]` + rest + `}`)},
		{"a text that is a number", fenced(`{"findings": [{"id": "i", "text": 3}]` + rest + `}`)},
		{"null for a list", fenced(`{"findings": null` + rest + `}`)},
		{"oversized", fenced(`{"findings": [{"id": "i", "text": "` + strings.Repeat("a", MaxAnswerBytes) + `"}]` + rest + `}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.text)
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("err = %v, want ErrUnreadable", err)
			}
			if strings.Contains(err.Error(), canary) {
				t.Errorf("the error quotes the model: %v", err)
			}
		})
	}
}

// texts are the agent's fields of a status.
var texts = cmp.Options{
	cmpopts.IgnoreFields(v1alpha1.PeakFinding{}, "Text"),
	cmpopts.IgnoreFields(v1alpha1.PeakChange{}, "Text"),
	cmpopts.IgnoreFields(v1alpha1.PeakVerdictLine{}, "Summary"),
}

// The answer writes its texts, and nothing else of the review.
func TestRecord(t *testing.T) {
	a, err := Parse(fenced(validAnswer))
	if err != nil {
		t.Fatal(err)
	}
	st, before := demoReview(v1alpha1.PeakReviewTriggerBefore).Status, demoReview(v1alpha1.PeakReviewTriggerBefore).Status
	if reason := Record(a, &st); reason != "" {
		t.Errorf("reason %q", reason)
	}
	if d := cmp.Diff(before, st, texts); d != "" {
		t.Errorf("the answer changed a fact:\n%s", d)
	}
	got := []string{st.Findings[0].Text, st.Findings[1].Text, st.Plan.Changes[0].Text, st.Verdicts[0].Summary}
	if want := []string{"Gives first.", "Was throttled.", "Raises the maximum.", "Checkout gives first."}; !slices.Equal(got, want) {
		t.Errorf("texts %q, want %q", got, want)
	}
}

// Ids the collector did not compute are dropped and counted, once, before
// the peaks' own blind spots; a second text for an id is ignored.
func TestRecordUnknownIDs(t *testing.T) {
	a := Answer{
		Findings:  []AnswerText{{hpaMax, "first"}, {hpaMax, "second"}, {canary, "x"}, {raiseMax, "a change's id"}},
		Changes:   []AnswerText{{hpaMax, "a finding's id"}, {"c-2", "x"}},
		Summaries: []AnswerSummary{{"spring-sales", "x"}, {autumn, "a past peak has no verdict"}},
	}
	st := demoReview(v1alpha1.PeakReviewTriggerBefore).Status
	st.BlindSpots = []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoMap}, {Reason: v1alpha1.PeakBlindNoSeries, Peak: winter}}
	if reason := Record(a, &st); reason != "" {
		t.Errorf("reason %q", reason)
	}
	want := []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoMap}, {Reason: v1alpha1.PeakBlindUnknownFindingID, Ref: "4"}, {Reason: v1alpha1.PeakBlindNoSeries, Peak: winter}}
	if d := cmp.Diff(want, st.BlindSpots); d != "" {
		t.Errorf("blind spots:\n%s", d)
	}
	if st.Findings[0].Text != "first" || st.Plan.Changes[0].Text != "" || st.Verdicts[0].Summary != "" {
		t.Errorf("texts %q, %q, %q", st.Findings[0].Text, st.Plan.Changes[0].Text, st.Verdicts[0].Summary)
	}
	raw, err := json.Marshal(st)
	if err != nil || strings.Contains(string(raw), canary) {
		t.Errorf("an unknown id is stored (%v)", err)
	}

	st = demoReview(v1alpha1.PeakReviewTriggerBefore).Status
	st.Plan = nil
	st.BlindSpots = slices.Repeat([]v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoSeries, Peak: winter}}, v1alpha1.MaxPeakBlindSpots)
	Record(a, &st)
	if len(st.BlindSpots) != v1alpha1.MaxPeakBlindSpots || st.Counts.BlindSpotsOmitted != 1 {
		t.Errorf("%d blind spots, %d omitted", len(st.BlindSpots), st.Counts.BlindSpotsOmitted)
	}
}

// A text is one line, without the characters a reader would not see, cut
// to the API's characters, not its bytes.
func TestRecordCleansTexts(t *testing.T) {
	st := demoReview(v1alpha1.PeakReviewTriggerBefore).Status
	Record(Answer{
		Findings:  []AnswerText{{hpaMax, "one\n\n  two\t\u202ethree\u200b\x00\x1b[31m "}, {thr, " \u200b "}},
		Changes:   []AnswerText{{raiseMax, strings.Repeat("é", 600)}},
		Summaries: []AnswerSummary{{winter, strings.Repeat("é", 2000)}},
	}, &st)
	if got := st.Findings[0].Text; got != "one two three[31m" {
		t.Errorf("text %q", got)
	}
	if st.Findings[1].Text != "" {
		t.Errorf("text %q, want none", st.Findings[1].Text)
	}
	if st.Plan.Changes[0].Text != strings.Repeat("é", 512) || st.Verdicts[0].Summary != strings.Repeat("é", 1024) {
		t.Errorf("%d and %d bytes", len(st.Plan.Changes[0].Text), len(st.Verdicts[0].Summary))
	}
}

// The texts take what the facts leave of the review's bound: those past it
// are left out and said, the facts stay.
func TestRecordKeepsTheBound(t *testing.T) {
	st := demoReview(v1alpha1.PeakReviewTriggerBefore).Status
	// The bound less about 1,500 bytes.
	fact := v1alpha1.PeakFact{Name: "need", Value: strings.Repeat("9", 1000), From: "Q-CPU"}
	for size(st.Findings) < v1alpha1.MaxReviewResultBytes-3500 {
		st.Findings[1].Facts = append(st.Findings[1].Facts, fact)
	}
	before := *st.DeepCopy()
	long := strings.Repeat("<", 512) // six bytes each once written
	reason := Record(Answer{
		Findings:  []AnswerText{{hpaMax, long}, {thr, "short"}},
		Summaries: []AnswerSummary{{winter, "fits"}},
	}, &st)
	if reason != TextsLeftOut {
		t.Errorf("reason %q", reason)
	}
	if st.Findings[0].Text != "" || st.Findings[1].Text != "short" || st.Verdicts[0].Summary != "fits" {
		t.Errorf("texts of %d, %d and %d bytes", len(st.Findings[0].Text), len(st.Findings[1].Text), len(st.Verdicts[0].Summary))
	}
	if d := cmp.Diff(before, st, texts); d != "" {
		t.Errorf("a fact gave way to a text:\n%s", d)
	}
	st.Plan.Floor = nil
	if n := size(st.Peaks) + size(st.Findings) + size(st.Verdicts) + size(st.Plan.Changes) + size(st.BlindSpots) + size(st.Notes); n > v1alpha1.MaxReviewResultBytes {
		t.Errorf("%d bytes of results", n)
	}
}
