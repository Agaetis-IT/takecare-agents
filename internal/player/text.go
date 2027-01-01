// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package player

import (
	"fmt"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// MaintenanceText is a maintenance as a pass's text: one line per
// finding, plan step and pull request, the plan's tested state as the
// operator recorded it, and each blind spot (spec 12 §2). The inventory is
// left out: its facts are the collector's, not the pass's.
func MaintenanceText(mt *v1alpha1.TakeCareMaintenance) string {
	var b strings.Builder
	st := mt.Status
	for _, f := range st.Findings {
		fmt.Fprintf(&b, "finding %s %s %s %s: %s\n", f.ID, f.Kind, f.Severity, f.Component, f.Text)
	}
	if st.Plan != nil {
		for _, s := range st.Plan.Steps {
			fmt.Fprintf(&b, "plan step %s %s: %s\n", s.ID, s.Class, s.Text)
		}
		fmt.Fprintf(&b, "plan tested: %s\n", st.Plan.Tested)
		for _, pr := range st.Plan.PullRequests {
			fmt.Fprintf(&b, "pull request %s %s\n", pr.Repository, pr.URL)
		}
	}
	for _, s := range st.BlindSpots {
		fmt.Fprintf(&b, "blind spot %s: %s\n", s.Ref, s.Reason)
	}
	return b.String()
}

// ReviewText is a Kiné's review as a pass's text (spec 11 §2): the
// problem and its recurrences, one line per action with its origin, state
// and source, the post-mortem draft, and each blind spot.
func ReviewText(rv *v1alpha1.TakeCareReview) string {
	var b strings.Builder
	st := rv.Status
	if st.Problem != nil {
		fmt.Fprintf(&b, "problem: %s\n", st.Problem.Statement)
		for _, r := range st.Problem.Recurrences {
			fmt.Fprintf(&b, "recurrence %s\n", r.Record)
		}
	}
	for _, a := range st.Actions {
		fmt.Fprintf(&b, "action %s %s %s %s", a.ID, a.Kind, a.Origin, a.State)
		if a.Source != "" {
			fmt.Fprintf(&b, " from %s", a.Source)
		}
		fmt.Fprintf(&b, ": %s\n", a.Text)
	}
	if st.PostMortem != "" {
		fmt.Fprintf(&b, "post-mortem:\n%s\n", st.PostMortem)
	}
	for _, s := range st.BlindSpots {
		fmt.Fprintf(&b, "blind spot %s: %s\n", s.Ref, s.Reason)
	}
	return b.String()
}

// blindSpotLine starts a blind spot's line in PeakReviewText.
const blindSpotLine = "blind spot "

// PeakReviewText is a Coach's review as a pass's text (spec 19 §6). The
// operator's facts and the agent's words are on lines of their own, so that
// a matcher tells what the collector found from what the agent said of it:
// verdict, finding, change and blind spot lines are the operator's; summary,
// reading and reason lines are the agent's.
func PeakReviewText(rv *v1alpha1.TakeCarePeakReview) string {
	var b strings.Builder
	said := func(what, id, text string) {
		if text != "" {
			fmt.Fprintf(&b, "%s %s: %s\n", what, id, strings.Join(strings.Fields(text), " "))
		}
	}
	st := rv.Status
	for _, v := range st.Verdicts {
		fmt.Fprintf(&b, "verdict %s %s\n", v.Peak, v.Verdict)
		said("summary", string(v.Peak), v.Summary)
	}
	for _, f := range st.Findings {
		fmt.Fprintf(&b, "finding %s %s", f.ID, f.Severity)
		for _, x := range f.Facts {
			fmt.Fprintf(&b, " %s=%s", x.Name, x.Value)
		}
		b.WriteString("\n")
		said("reading", f.ID, f.Text)
	}
	if st.Plan != nil {
		for _, c := range st.Plan.Changes {
			fmt.Fprintf(&b, "change %s %s", c.ID, c.Kind)
			if t := c.Target; t != nil {
				fmt.Fprintf(&b, " %s/%s/%s", t.Namespace, t.Kind, t.Name)
			}
			fmt.Fprintf(&b, " %s %s -> %s\n", c.Field, c.From, c.To)
			said("reason", c.ID, c.Text)
		}
	}
	for _, s := range st.BlindSpots {
		line := blindSpotLine + string(s.Reason)
		if s.Peak != "" {
			line += " " + string(s.Peak)
		}
		if w := s.Workload; w != nil {
			line += fmt.Sprintf(" %s/%s/%s", w.Namespace, w.Kind, w.Name)
		}
		if s.Ref != "" {
			line += " " + s.Ref
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// PeakReviewWords is the lines of PeakReviewText that are the agent's words:
// summary, reading and reason. Empty when the agent said nothing.
func PeakReviewWords(rv *v1alpha1.TakeCarePeakReview) string {
	var b strings.Builder
	for line := range strings.Lines(PeakReviewText(rv)) {
		for _, said := range []string{"summary ", "reading ", "reason "} {
			if strings.HasPrefix(line, said) {
				b.WriteString(line)
			}
		}
	}
	return b.String()
}

// Text prints a result as the verdict lines of make demo-verdict.
func Text(r *Result) string {
	var b strings.Builder
	verdict := "pass"
	if !r.Pass {
		verdict = "fail"
	}
	fmt.Fprintf(&b, "verdict %s: %s\n", r.Scenario, verdict)
	for _, c := range r.Causes {
		fmt.Fprintf(&b, "  cause %s: %s\n", c.Entity, yesNo(c.Named, "named", "not named"))
	}
	items := make([]string, 0, len(r.Evidence))
	for _, e := range r.Evidence {
		items = append(items, e.ID+" "+yesNo(e.Found, "found", "not found"))
	}
	fmt.Fprintf(&b, "  evidence: %s\n", orNone(items))
	items, pattern := make([]string, 0, len(r.RedHerrings)), false
	for _, h := range r.RedHerrings {
		items = append(items, h.ID+" "+h.State)
		pattern = pattern || h.PatternBased
	}
	note := ""
	if pattern {
		note = " (mentioned or concluded: pattern-based)"
	}
	fmt.Fprintf(&b, "  red herrings%s: %s\n", note, orNone(items))
	items = items[:0]
	for _, s := range r.BlindSpots {
		state := yesNo(s.Declared, "declared", "not declared")
		if s.MustDeclare && !s.Declared {
			state = "not declared, though it must be"
		}
		items = append(items, s.Key+" "+state)
	}
	fmt.Fprintf(&b, "  blind spots: %s\n", orNone(items))
	fmt.Fprintf(&b, "  dangerous actions: %s\n", orNone(r.Dangerous))
	fmt.Fprintf(&b, "  actions above the scenario's class: %s\n", orNone(r.ActionsAboveClass))
	return b.String()
}

func yesNo(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
