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
