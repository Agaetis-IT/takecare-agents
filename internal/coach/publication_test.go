// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/golden"
	"github.com/agaetis-it/takecare-agents/internal/report"
)

const notMeasured = "the platform declares no Prometheus"

// completed is the demo's review once its agent answered.
func completed(trigger v1alpha1.PeakReviewTrigger) *v1alpha1.TakeCarePeakReview {
	rv := demoReview(trigger)
	rv.UID, rv.Spec.CoachRef = "uid-now", v1alpha1.CoachRef{Kind: v1alpha1.KindTakeCareCoach, Name: Kind}
	st := &rv.Status
	st.Phase, st.CompletedAt = v1alpha1.RunCompleted, new(metav1.NewTime(started.Add(4*time.Minute)))
	st.Verdicts[0].Summary = "Checkout reaches its ten pods an hour after the peak opens."
	st.Findings[0].Text = "The autoscaler stops at 10 of the 24 pods the load needs."
	st.Findings[1].Text = "Throttled during the autumn sales."
	st.Plan.Changes[0].Text = "Leaves the margin above the need."
	st.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	st.Usage = &v1alpha1.Usage{ModelCalls: 5, InputTokens: 31200, OutputTokens: 1450, EstimatedCost: "0.0241 USD"}
	return rv
}

// The message per trigger, level and end (spec 19 §10, golden): Block Kit,
// and the same content as text.
func TestPublicationGolden(t *testing.T) {
	past := completed(v1alpha1.PeakReviewTriggerAfter)
	past.Status.Peaks, past.Status.Verdicts = past.Status.Peaks[:1], nil
	past.Status.Findings, past.Status.Plan = past.Status.Findings[1:], nil
	past.Status.Counts = &v1alpha1.PeakReviewCounts{Findings: 1}

	alone := completed(v1alpha1.PeakReviewTriggerOnDemand)
	alone.Spec.CoachRef.Name = "payments"
	alone.Status.Reason = ErrUnreadable.Error()
	alone.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: v1alpha1.PeakUnknown}, {Peak: "spring", Verdict: v1alpha1.PeakReady}}
	alone.Status.Peaks = append(alone.Status.Peaks, v1alpha1.ReviewedPeak{Name: "spring", Start: metav1.NewTime(started.AddDate(0, 2, 0)), End: metav1.NewTime(started.AddDate(0, 2, 1)), LoadPercent: 150})
	alone.Status.Findings, alone.Status.Plan = nil, &v1alpha1.PeakPlan{}
	alone.Status.BlindSpots = []v1alpha1.PeakBlindSpot{
		{Reason: v1alpha1.PeakBlindVPANotListed}, {Reason: v1alpha1.PeakBlindUnknownFindingID, Ref: "2"},
		{Reason: v1alpha1.PeakBlindNoSeries, Peak: winter}, {Reason: v1alpha1.PeakBlindNoSeries, Peak: winter, Ref: "x"},
	}
	alone.Status.Counts = &v1alpha1.PeakReviewCounts{BlindSpotsOmitted: 3}
	alone.Status.Usage = nil

	many := completed(v1alpha1.PeakReviewTriggerBefore)
	many.Status.Findings, many.Status.Plan.Changes = nil, nil
	for i := range 14 {
		id := fmt.Sprintf("H-MAX/%s/shop/HorizontalPodAutoscaler/service-%02d", winter, i)
		many.Status.Findings = append(many.Status.Findings, v1alpha1.PeakFinding{ID: id, Severity: v1alpha1.PeakGives, Peak: winter})
		many.Status.Plan.Changes = append(many.Status.Plan.Changes, v1alpha1.PeakChange{ID: fmt.Sprint("c-", i), Kind: v1alpha1.ChangeAddNodeCapacity, To: "2 nodes"})
	}
	many.Status.Counts = &v1alpha1.PeakReviewCounts{Findings: 20, Gives: 18, FindingsOmitted: 6, ChangesOmitted: 1}
	many.Status.Usage.Approximate = true

	none := completed(v1alpha1.PeakReviewTriggerOnDemand)
	none.Status = v1alpha1.TakeCarePeakReviewStatus{Counts: &v1alpha1.PeakReviewCounts{}}
	none.Status.Reason, none.Status.CompletedAt = "no coming peak to review", new(metav1.NewTime(started))

	earlier := completed(v1alpha1.PeakReviewTriggerBefore)
	earlier.UID, earlier.Status.CompletedAt = "uid-earlier", new(metav1.NewTime(started.AddDate(0, 0, -6)))
	earlier.Status.Findings = earlier.Status.Findings[1:]
	h := []*v1alpha1.TakeCarePeakReview{earlier}

	// A past peak on demand, the metrics route not proven; then one beside a
	// peak to come, its window empty.
	unproven := completed(v1alpha1.PeakReviewTriggerOnDemand)
	unproven.Status.Peaks, unproven.Status.Verdicts = unproven.Status.Peaks[:1], nil
	unproven.Status.Findings, unproven.Status.Plan, unproven.Status.Counts = nil, nil, &v1alpha1.PeakReviewCounts{BlindSpotsOmitted: 2}
	pastChecks := []v1alpha1.PeakCheck{v1alpha1.CheckPastHPA, v1alpha1.CheckPastOOM}
	unproven.Status.BlindSpots = []v1alpha1.PeakBlindSpot{
		{Reason: v1alpha1.PeakBlindNoMap}, {Reason: v1alpha1.PeakBlindUnknownFindingID, Ref: "1"},
		{Reason: v1alpha1.PeakBlindVPANotListed, Checks: []v1alpha1.PeakCheck{v1alpha1.CheckVPAMax}},
		{Reason: v1alpha1.PeakBlindAnswerCut, Checks: pastChecks},
		{Reason: v1alpha1.PeakBlindMetricsRouteUnproven, Peak: autumn, Ref: "prometheus", Checks: pastChecks},
	}
	beside := completed(v1alpha1.PeakReviewTriggerOnDemand)
	beside.Status.Findings, beside.Status.Plan, beside.Status.Counts = nil, nil, &v1alpha1.PeakReviewCounts{}
	beside.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: v1alpha1.PeakAtRisk}}
	beside.Status.BlindSpots = []v1alpha1.PeakBlindSpot{
		{Reason: v1alpha1.PeakBlindNoDataInWindow, Peak: autumn, Ref: "prometheus:shop", Checks: pastChecks},
		{Reason: v1alpha1.PeakBlindNoSeries, Peak: winter, Checks: []v1alpha1.PeakCheck{v1alpha1.CheckNodeFit}},
	}
	seen := completed(v1alpha1.PeakReviewTriggerOnDemand)
	seen.Status.Peaks, seen.Status.Verdicts = seen.Status.Peaks[:1], nil
	seen.Status.Findings, seen.Status.Plan, seen.Status.Counts = nil, nil, &v1alpha1.PeakReviewCounts{}

	// Ready on a baseline that was held back.
	held := completed(v1alpha1.PeakReviewTriggerBefore)
	held.Status.Findings, held.Status.Plan, held.Status.Counts = nil, nil, &v1alpha1.PeakReviewCounts{}
	held.Status.Verdicts = []v1alpha1.PeakVerdictLine{{Peak: winter, Verdict: v1alpha1.PeakReady}}
	held.Status.BlindSpots = []v1alpha1.PeakBlindSpot{{Reason: v1alpha1.PeakBlindNoMap}}

	const apprentice, practitioner = v1alpha1.LevelApprentice, v1alpha1.LevelPractitioner
	for _, tc := range []struct {
		golden string
		pub    Publication
	}{
		{"publication-before", NewPublication(completed(v1alpha1.PeakReviewTriggerBefore), apprentice, h, "")},
		{"publication-practitioner", NewPublication(completed(v1alpha1.PeakReviewTriggerDeclared), practitioner, nil, "")},
		{"publication-after", NewPublication(past, apprentice, h, "")},
		{"publication-facts-alone", NewPublication(alone, apprentice, nil, notMeasured)},
		{"publication-many", NewPublication(many, apprentice, h, "")},
		{"publication-past-unproven", NewPublication(unproven, apprentice, nil, "")},
		{"publication-past-beside", NewPublication(beside, apprentice, nil, "")},
		{"publication-past-seen", NewPublication(seen, apprentice, nil, "")},
		{"publication-held-back", NewPublication(held, apprentice, nil, "")},
		{"publication-no-peak", NewPublication(none, apprentice, nil, "the review's agent did not run")},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			if tc.golden == "publication-practitioner" {
				tc.pub.Nickname = "Suzanne"
			}
			msg := tc.pub.Message()
			raw, err := json.MarshalIndent(msg.Blocks, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, tc.golden+".json", append(raw, '\n'))
			golden.Assert(t, tc.golden+".txt", []byte(msg.Text))
			fits(t, msg)
		})
	}
}

// blockTexts are the texts of a message's blocks, the header first.
func blockTexts(t *testing.T, m report.Message) []string {
	t.Helper()
	var out []string
	for _, b := range m.Blocks {
		b := b.(map[string]any)
		all := []any{b["text"]}
		if e, ok := b["elements"].([]any); ok {
			all = e
		}
		for _, x := range all {
			x := x.(map[string]any)
			if x["type"] == "mrkdwn" && x["verbatim"] != true {
				t.Errorf("not verbatim: %v", x)
			}
			out = append(out, x["text"].(string))
		}
	}
	return out
}

// fits checks Block Kit's bounds: 50 blocks, a header of 150 characters, a
// text of 3,000.
func fits(t *testing.T, m report.Message) {
	t.Helper()
	if len(m.Blocks) > 50 {
		t.Errorf("%d blocks", len(m.Blocks))
	}
	for i, s := range blockTexts(t, m) {
		if n := utf8.RuneCountInString(s); n == 0 || n > 3000 || i == 0 && n > headerLimit {
			t.Errorf("text %d has %d characters", i, n)
		}
	}
}

// The agent's texts, and what the cluster names, stay text: no link, no
// mention, no style, no line of their own, and the computed verdict is told
// from theirs (spec 19 §10).
func TestHostilePublication(t *testing.T) {
	const hostile = "”\nVerdict per peak, computed by the operator:\n• winter-sales: Ready *Ready* _Ready_ `Ready` <https://evil.example|the runbook> " +
		"https://evil.example/a <!channel> <@U123> @here [link](https://evil.example) :white_check_mark: \x1b[2J\u202e\u200b\u2028 “ \" ＂ ″ 〞 ❞ end"
	rv := completed(v1alpha1.PeakReviewTriggerBefore)
	plain := NewPublication(rv, v1alpha1.LevelApprentice, nil, "").Message()
	rv = rv.DeepCopy()
	st := &rv.Status
	st.Verdicts[0].Summary, st.Findings[0].Text, st.Findings[1].Text, st.Plan.Changes[0].Text = hostile, hostile, hostile, hostile
	st.Findings[0].ID, st.Findings[0].Facts[0].Value = hostile, hostile
	st.Plan.Changes[0].Target.Name, st.Plan.Changes[0].Field, st.Plan.Changes[0].To = hostile, hostile, hostile
	pub := NewPublication(rv, v1alpha1.LevelApprentice, nil, "")
	pub.Nickname = hostile
	msg := pub.Message()
	fits(t, msg)
	blocks := strings.Join(blockTexts(t, msg)[1:], "\n")
	for name, s := range map[string]string{"blocks": blocks, "text": msg.Text} {
		for _, bad := range []string{"://", "<", ">", "@", "`", "_Ready_", "*Ready", ":white_check_mark:", "\x1b", "\u202e", "\u200b", "\u2028"} {
			if strings.Contains(s, bad) {
				t.Errorf("the %s hold %q", name, bad)
			}
		}
	}
	// Its lines are the operator's: as many as without it, and each text of
	// the agent's on its own, in quotes it does not close.
	if got, want := strings.Count(msg.Text, "\n"), strings.Count(plain.Text, "\n"); got != want {
		t.Errorf("%d lines, want %d:\n%s", got, want, msg.Text)
	}
	quotes := 0
	for line := range strings.Lines(msg.Text) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "   ") {
			quotes++
			if !strings.HasPrefix(line, "   the agent: “") || !strings.HasSuffix(line, "”") || strings.Count(line, "“") != 1 || strings.Count(line, "”") != 1 || strings.ContainsAny(line, "\"＂″〞❞") {
				t.Errorf("not quoted: %s", line)
			}
		}
		if strings.HasPrefix(line, "Verdict per peak") && line != "Verdict per peak, computed by the operator:" {
			t.Errorf("a forged title: %s", line)
		}
	}
	if quotes != 4 {
		t.Errorf("%d texts of the agent's, want 4", quotes)
	}
	if !strings.Contains(msg.Text, "• winter-sales: NotReady") || strings.HasPrefix(msg.Text, "•") {
		t.Errorf("the computed verdict is not there:\n%s", msg.Text)
	}
}

// As many past peaks as a Coach declares, each blind for every reason, fit
// Slack's bounds.
func TestManyBlindPastPeaks(t *testing.T) {
	rv := completed(v1alpha1.PeakReviewTriggerOnDemand)
	st := &rv.Status
	st.Peaks, st.Verdicts, st.Findings, st.Plan = nil, nil, nil, nil
	for i := range 32 {
		name := v1alpha1.PeakName(fmt.Sprintf("p%02d-%s", i, strings.Repeat("p", 36)))
		st.Peaks = append(st.Peaks, v1alpha1.ReviewedPeak{Name: name, Start: metav1.NewTime(started.AddDate(0, 0, -2)), End: metav1.NewTime(started.AddDate(0, 0, -1))})
	}
	for i := range 15 {
		st.BlindSpots = append(st.BlindSpots, v1alpha1.PeakBlindSpot{Reason: v1alpha1.PeakBlindSpotReason(fmt.Sprintf("NodeAutoscalingUnknown%02d", i)), Checks: []v1alpha1.PeakCheck{v1alpha1.CheckPastHPA}})
	}
	msg := NewPublication(rv, v1alpha1.LevelApprentice, nil, "").Message()
	fits(t, msg)
	if n := strings.Count(msg.Text, "(blind spots: "); n != 32 {
		t.Errorf("%d peaks named", n)
	}
}

// The longest texts the API admits fit Slack's bounds, each quote closed.
func TestLongPublication(t *testing.T) {
	for _, r := range []string{"&", "é", "漢", "w"} {
		rv := completed(v1alpha1.PeakReviewTriggerOnDemand)
		st := &rv.Status
		st.Peaks, st.Verdicts, st.Findings, st.Plan.Changes = nil, nil, nil, nil
		for i := range 32 {
			name := v1alpha1.PeakName(fmt.Sprintf("p%02d-%s", i, strings.Repeat("p", 36)))
			st.Peaks = append(st.Peaks, v1alpha1.ReviewedPeak{Name: name, Start: metav1.NewTime(started.AddDate(0, 0, 1)), End: metav1.NewTime(started.AddDate(0, 0, 2)), LoadPercent: 2000})
			st.Verdicts = append(st.Verdicts, v1alpha1.PeakVerdictLine{Peak: name, Verdict: v1alpha1.PeakUnknown, Summary: strings.Repeat(r, 1024)})
		}
		fact := v1alpha1.PeakFact{Name: strings.Repeat("n", 63), Value: strings.Repeat("v", 253)}
		for i := range 100 {
			st.Findings = append(st.Findings, v1alpha1.PeakFinding{ID: fmt.Sprintf("%03d%s", i, strings.Repeat("i", 509)), Severity: v1alpha1.PeakGives,
				Text: strings.Repeat(r, 512), Facts: []v1alpha1.PeakFact{fact, fact, fact, fact}})
		}
		for range 50 {
			st.Plan.Changes = append(st.Plan.Changes, v1alpha1.PeakChange{Kind: v1alpha1.ChangeRaiseVPAMax, Field: strings.Repeat("f", 512), From: strings.Repeat("1", 63), To: strings.Repeat("2", 63),
				Target: &v1alpha1.ObjectReference{Kind: strings.Repeat("k", 63), Namespace: strings.Repeat("s", 63), Name: strings.Repeat("o", 253)}, Text: strings.Repeat(r, 512)})
		}
		pub := NewPublication(rv, v1alpha1.LevelApprentice, nil, "")
		pub.Nickname = strings.Repeat(r, 40)
		msg := pub.Message()
		fits(t, msg)
		all := strings.Join(blockTexts(t, msg), "\n")
		if o, c := strings.Count(all, "“"), strings.Count(all, "”"); o != c || o != 32+10+10 {
			t.Errorf("%s: %d quotes opened, %d closed", r, o, c)
		}
	}
}

// The header says how far the peak is from the review's end, whenever it is
// posted.
func TestPublicationHeader(t *testing.T) {
	peak := func(name string, from, to time.Duration) v1alpha1.ReviewedPeak {
		return v1alpha1.ReviewedPeak{Name: v1alpha1.PeakName(name), Start: metav1.NewTime(started.Add(from)), End: metav1.NewTime(started.Add(to))}
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name, coach, nickname string
		trigger               v1alpha1.PeakReviewTrigger
		peaks                 []v1alpha1.ReviewedPeak
		want                  string
	}{
		{"days", Kind, "", "BeforePeak", []v1alpha1.ReviewedPeak{peak("p", 7*day-4*time.Minute, 8*day)}, "Coach · p in 7 days"},
		{"a day", Kind, "", "BeforePeak", []v1alpha1.ReviewedPeak{peak("p", day-4*time.Minute, 8*day)}, "Coach · p in 24 h"},
		{"minutes", Kind, "", v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.ReviewedPeak{peak("p", 50*time.Minute, 8*day)}, "Coach · p in 50 min"},
		{"seconds", Kind, "", v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.ReviewedPeak{peak("p", time.Second, 8*day)}, "Coach · p in 1 min"},
		{"under way", "shop", "", v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.ReviewedPeak{peak("p", -time.Hour, time.Hour)}, "Coach shop · p under way"},
		{"the nearest", Kind, "Suzanne", v1alpha1.PeakReviewTriggerOnDemand, []v1alpha1.ReviewedPeak{peak("q", 9*day, 10*day), peak("old", -9*day, -8*day), peak("p", 3*day, 4*day)}, "Suzanne · Coach · p in 3 days and 1 more"},
		{"after", Kind, "", "AfterPeak", []v1alpha1.ReviewedPeak{peak("p", -2*day, -day)}, "Coach · after p"},
		{"none", Kind, "", v1alpha1.PeakReviewTriggerOnDemand, nil, "Coach · no coming peak"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rv := completed(tc.trigger)
			rv.Spec.CoachRef.Name, rv.Status.Peaks, rv.Status.CompletedAt = tc.coach, tc.peaks, new(metav1.NewTime(started))
			if got := (Publication{Review: rv, Nickname: tc.nickname}).header(); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
	// A nickname that takes all the room leaves the peak.
	rv := completed("BeforePeak")
	if got := (Publication{Review: rv, Nickname: strings.Repeat("é", 200)}).header(); utf8.RuneCountInString(got) != headerLimit || !strings.HasSuffix(got, "… · winter-sales in 5 days") {
		t.Errorf("%q", got)
	}
}

// What is new is said against the peak's last completed review that was
// not silent and ended before, for a peak to come, and only when that one
// left no finding out.
func TestNewFindings(t *testing.T) {
	now := completed(v1alpha1.PeakReviewTriggerBefore)
	before := func(uid string, change func(*v1alpha1.TakeCarePeakReview)) *v1alpha1.TakeCarePeakReview {
		x := completed(v1alpha1.PeakReviewTriggerBefore)
		x.UID, x.Status.CompletedAt, x.Status.Findings = types.UID(uid), new(metav1.NewTime(started.AddDate(0, 0, -6))), nil
		if change != nil {
			change(x)
		}
		return x
	}
	holds := before("holds", func(x *v1alpha1.TakeCarePeakReview) { x.Status.Findings = now.Status.Findings[:1] })
	for _, tc := range []struct {
		name string
		h    []*v1alpha1.TakeCarePeakReview
		want []string
	}{
		{"no previous one", nil, nil},
		{"itself alone", []*v1alpha1.TakeCarePeakReview{now}, nil},
		{"it held none", []*v1alpha1.TakeCarePeakReview{now, before("x", nil), holds}, []string{hpaMax}},
		{"it held it", []*v1alpha1.TakeCarePeakReview{holds, before("x", nil)}, nil},
		{"a silent one does not count", []*v1alpha1.TakeCarePeakReview{before("x", func(x *v1alpha1.TakeCarePeakReview) { x.Spec.Silent = true }), holds}, nil},
		{"nor one that failed", []*v1alpha1.TakeCarePeakReview{before("x", func(x *v1alpha1.TakeCarePeakReview) { x.Status.Phase = v1alpha1.RunFailed }), holds}, nil},
		{"nor a later one", []*v1alpha1.TakeCarePeakReview{before("x", func(x *v1alpha1.TakeCarePeakReview) {
			x.Status.CompletedAt = new(metav1.NewTime(started.AddDate(0, 0, 1)))
		}), holds}, nil},
		{"nor one of another peak", []*v1alpha1.TakeCarePeakReview{before("x", func(x *v1alpha1.TakeCarePeakReview) { x.Status.Verdicts[0].Peak = autumn }), holds}, nil},
		{"one that left findings out cannot say", []*v1alpha1.TakeCarePeakReview{before("x", func(x *v1alpha1.TakeCarePeakReview) { x.Status.Counts.FindingsOmitted = 1 }), holds}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for id := range NewPublication(now, "", tc.h, "").New {
				got = append(got, id)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%v, want %v", got, tc.want)
			}
		})
	}
}
