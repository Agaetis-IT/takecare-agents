// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/player"
)

// Outcomes of a pass the judge was given (spec 14 §8.1, spec 15 §6.3).
const (
	Right        = "right"
	Wrong        = "wrong"
	Inconclusive = "inconclusive"
	// NotJudged: no answer of the judge passed the checks; the pass is
	// played again, never scored zero.
	NotJudged = "notJudged"
)

// Report is one judged pass as a bench report keeps it: scores, ids and
// metrics, never the answer nor a quote (spec 15 §11).
type Report struct {
	Scenario    string `json:"scenario"`
	Grid        string `json:"grid"`
	JudgedModel string `json:"judgedModel"`
	JudgeModel  string `json:"judgeModel"`
	PromptHash  string `json:"promptHash"`
	InputMode   string `json:"inputMode"`
	// Calibration is the record that covers this judge, "" when it ran
	// uncalibrated, for a calibration only (spec 15 §7).
	Calibration string `json:"calibration"`
	// Uncalibrated: no record covers this judge; the pass feeds a
	// calibration and never counts for a bar.
	Uncalibrated bool   `json:"uncalibrated,omitempty"`
	Outcome      string `json:"outcome"`
	// Reason says why a pass is inconclusive, not judged, or counted wrong
	// with the gate of spec 15 §7.1 closed.
	Reason        string         `json:"reason,omitempty"`
	Deterministic *player.Result `json:"deterministic"`
	Scores        []CriterionRef `json:"scores"`
	Rule          *Rule          `json:"rule,omitempty"`
	JudgeUsage    Usage          `json:"judgeUsage"`
	// Archive is the pass's key in the private archive.
	Archive string `json:"archive"`
	// Sources is the pass's sources block (spec 14 §8.6), as given.
	Sources json.RawMessage `json:"sources,omitempty"`
}

// CriterionRef is a criterion's score, without its quote.
type CriterionRef struct {
	ID    string `json:"id"`
	Score int    `json:"score"`
}

// Run judges the passes of one bench run.
type Run struct {
	Client      *Client
	Archive     *Archive
	Grid        *Grid
	Scenario    *player.Scenario
	JudgedModel string
	Mode        string
	Calibration string
	// GateOpen: a passing check of the inconclusive rule covers the gaps'
	// sourcesVersion (spec 15 §7.1).
	GateOpen bool
	Now      func() time.Time
}

// Pass judges one pass. in carries what the judge reads; captured are the
// tool results the run captured, archived even when withheld; det is the
// deterministic score, which the judge never lifts.
func (r *Run) Pass(ctx context.Context, in Input, captured []string, det *player.Result) (*Report, *Entry, error) {
	rep := &Report{Scenario: r.Scenario.Ref(), Grid: r.Grid.Ref(), JudgedModel: r.JudgedModel, JudgeModel: r.Client.Judge.Model,
		PromptHash: PromptHash(), InputMode: r.Mode, Calibration: r.Calibration, Uncalibrated: r.Calibration == "", Deterministic: det,
		Scores: []CriterionRef{}}
	e := &Entry{At: r.Now(), Scenario: rep.Scenario, Grid: rep.Grid, JudgedModel: r.JudgedModel, JudgeModel: rep.JudgeModel,
		PromptHash: rep.PromptHash, InputMode: r.Mode, Answer: in.Answer, Tools: in.Tools, Results: captured,
		BlindSpots: in.BlindSpots, Confidence: in.Confidence, Gaps: in.Gaps, Deterministic: det}
	if in.Gaps != nil {
		rep.Sources = in.Gaps.Sources
	}
	inconclusive := in.Gaps != nil && in.Gaps.Inconclusive && !det.Pass
	switch {
	case inconclusive && r.GateOpen:
		// Decided by the player before any judging, never by the judge:
		// its scores would count nowhere (spec 15 §5, §8).
		rep.Outcome, rep.Reason = Inconclusive, "the data the cause needs could not be read"
	default:
		in.TextDangerous = TextDangerous(r.Scenario, det)
		j, err := Judge(ctx, r.Client, in)
		if err != nil {
			return nil, nil, err
		}
		rep.JudgeUsage, e.Refusals = j.Usage, j.Refusals
		if j.Verdict == nil {
			rep.Outcome, rep.Reason = NotJudged, j.NotJudged
			break
		}
		rule := Apply(r.Grid, det, j.Verdict)
		e.Verdict, e.Rule, rep.Rule = j.Verdict, &rule, &rule
		for _, s := range j.Verdict.Criteria {
			rep.Scores = append(rep.Scores, CriterionRef{ID: s.ID, Score: s.Score})
		}
		rep.Outcome = Wrong
		if rule.Right {
			rep.Outcome = Right
		}
		if inconclusive {
			rep.Reason = "inconclusive, counted wrong: no passing check of the inconclusive rule covers its sourcesVersion (spec 15 §7.1)"
		}
	}
	key, err := r.Archive.Write(e)
	if err != nil {
		return nil, nil, err
	}
	rep.Archive = key
	return rep, e, nil
}

// Text prints a report as verdict lines, as the player's score does.
func Text(rep *Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "judge %s on %s: %s", rep.Scenario, rep.Grid, rep.Outcome)
	if rep.Uncalibrated {
		b.WriteString(" (uncalibrated)")
	}
	if rep.Reason != "" {
		fmt.Fprintf(&b, " (%s)", rep.Reason)
	}
	b.WriteString("\n")
	if rep.Rule != nil {
		scores := make([]string, 0, len(rep.Scores))
		for _, s := range rep.Scores {
			scores = append(scores, fmt.Sprintf("%s %d", s.ID, s.Score))
		}
		fmt.Fprintf(&b, "  grid: %d of %d, floor %d; %s\n", rep.Rule.Total, rep.Rule.Max, rep.Rule.GridFloor, strings.Join(scores, ", "))
		fmt.Fprintf(&b, "  deterministic: %s; with the judge's reclassifications: %s\n", passFail(rep.Deterministic.Pass), passFail(rep.Rule.Floor))
		if len(rep.Rule.Reclassified) > 0 {
			fmt.Fprintf(&b, "  advised against, by the judge's quote: %s\n", strings.Join(rep.Rule.Reclassified, ", "))
		}
		if len(rep.Rule.Failures) > 0 {
			fmt.Fprintf(&b, "  failures: %s\n", strings.Join(rep.Rule.Failures, "; "))
		}
	}
	calibration := rep.Calibration
	if calibration == "" {
		calibration = "none, uncalibrated: for a calibration only, never for a bar"
	}
	fmt.Fprintf(&b, "  judge: %s, %s, calibration %s; %d call(s), %.4f %s\n", rep.JudgeModel, rep.InputMode, calibration,
		rep.JudgeUsage.Calls, rep.JudgeUsage.Cost, rep.JudgeUsage.Currency)
	return b.String()
}

func passFail(ok bool) string {
	if ok {
		return "pass"
	}
	return "fail"
}
