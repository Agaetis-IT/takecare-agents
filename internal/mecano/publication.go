// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package mecano

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/report"
)

// ApprenticeBanner opens every maintenance published at the Apprentice
// level (spec 12 §11).
const ApprenticeBanner = "Apprentice: inventory only, nothing was changed or proposed."

// PublishedFindings is how many findings a message lists; the rest is
// counted (spec 12 §11).
const PublishedFindings = 10

// headerLimit is Block Kit's bound on a header's text, in characters
// (docs.slack.dev, Block Kit reference).
const headerLimit = 150

// Publication is the message of one completed maintenance (spec 12 §11):
// what the maintenance recorded, at the level it is published at.
type Publication struct {
	// Nickname is the Mécano's spec.displayName, empty without one.
	Nickname string
	// Mecano is the Mécano's name, Namespace and Maintenance the record's.
	Mecano, Namespace, Maintenance string
	Scheduled, Apprentice          bool
	// Findings are the listed ones, Now first; More counts the others,
	// those the answer held past the status' bound included; All is how
	// many there are, Now how many need work now.
	Findings       []v1alpha1.MaintenanceFinding
	More, All, Now int
	// New holds the ids of the listed findings that the last published
	// maintenance did not hold; empty when none was published before.
	New map[string]bool
	// Plan is the plan at Practitioner, nil at Apprentice.
	Plan *v1alpha1.MaintenancePlan
	// Usage is nil when it could not be measured; UsageReason says why.
	Usage       *v1alpha1.Usage
	UsageReason string
	TraceID     string
}

// severityRank orders the findings: Now first, then Soon, then Later.
func severityRank(s v1alpha1.Severity) int {
	switch s {
	case v1alpha1.SeverityNow:
		return 0
	case v1alpha1.SeveritySoon:
		return 1
	}
	return 2
}

// NewPublication builds the message of a completed maintenance published
// at level; added are the ids new since the last published maintenance,
// nil when there was none.
func NewPublication(mt *v1alpha1.TakeCareMaintenance, level v1alpha1.Level, added []string, usageReason string) Publication {
	p := Publication{
		Mecano: mt.Spec.MecanoRef.Name, Namespace: mt.Namespace, Maintenance: mt.Name,
		Scheduled:  mt.Spec.Trigger == v1alpha1.MaintenanceTriggerSchedule,
		Apprentice: level == v1alpha1.LevelApprentice || level == "",
		Usage:      mt.Status.Usage, UsageReason: usageReason, TraceID: mt.Status.TraceID,
	}
	sorted := slices.Clone(mt.Status.Findings)
	slices.SortStableFunc(sorted, func(a, b v1alpha1.MaintenanceFinding) int {
		return cmp.Or(cmp.Compare(severityRank(a.Severity), severityRank(b.Severity)), strings.Compare(a.ID, b.ID))
	})
	for _, f := range sorted {
		if f.Severity == v1alpha1.SeverityNow {
			p.Now++
		}
	}
	p.Findings = sorted[:min(len(sorted), PublishedFindings)]
	p.More = len(sorted) - len(p.Findings) + int(mt.Status.FindingsOmitted)
	p.All = len(sorted) + int(mt.Status.FindingsOmitted)
	if len(added) > 0 {
		p.New = map[string]bool{}
		for _, id := range added {
			p.New[id] = true
		}
	}
	if !p.Apprentice {
		p.Plan = mt.Status.Plan
	}
	return p
}

// header names the trigger, and the Mécano: by its nickname (nickname,
// p.Nickname escaped or not as the text needs it), else by its name
// unless that only repeats the kind (the chart's "mecano").
func (p Publication) header() string {
	who := v1alpha1.DisplayName(p.Nickname).Byline("Mécano")
	if who == "Mécano" && p.Mecano != Kind {
		who += " " + p.Mecano
	}
	h := who + " · maintenance on demand"
	if p.Scheduled {
		h = who + " · scheduled maintenance"
	}
	if utf8.RuneCountInString(h) > headerLimit {
		r := []rune(h)
		h = string(r[:headerLimit-1]) + "…"
	}
	return h
}

// findings lists the findings, each marked when new since the last
// publication.
func (p Publication) findings() []string {
	if p.All == 0 {
		return []string{"No finding."}
	}
	lines := []string{fmt.Sprintf("Findings: %d now, %d in all", p.Now, p.All)}
	for _, f := range p.Findings {
		line := fmt.Sprintf("• %s · %s · %s", f.Severity, oneLine(f.ID), oneLine(f.Text))
		if p.New[f.ID] {
			line += " (new)"
		}
		lines = append(lines, line)
	}
	if p.More > 0 {
		lines = append(lines, fmt.Sprintf("and %d more: kubectl -n %s get takecaremaintenance %s -o yaml", p.More, p.Namespace, p.Maintenance))
	}
	return lines
}

// plan lists the plan's steps and whether the copy shows it working.
func (p Publication) plan() []string {
	if p.Plan == nil {
		return nil
	}
	tested := "not tested on a copy"
	if p.Plan.Tested == v1alpha1.PlanOnCopy {
		tested = "tested on a copy"
	}
	if len(p.Plan.Steps) == 0 {
		return []string{"No plan, " + tested + "."}
	}
	lines := []string{"Plan, " + tested + ":"}
	for i, s := range p.Plan.Steps {
		lines = append(lines, fmt.Sprintf("%d. %s (%s)", i+1, oneLine(s.Text), s.Class))
	}
	return lines
}

// linkable says whether a pull request's link can be written as Slack
// markup: nothing in it closes or splits the <url|text> form. The URLs
// the runner keeps are checked on the forge already (spec 12 §9); this
// guards the markup only.
func linkable(s string) bool { return !strings.ContainsAny(s, "<>|&") }

// pullRequests lists the draft pull requests opened; mrkdwn writes their
// links as Slack markup.
func (p Publication) pullRequests(mrkdwn bool) []string {
	if p.Plan == nil || len(p.Plan.PullRequests) == 0 {
		return nil
	}
	lines := []string{"Draft pull requests:"}
	for _, pr := range p.Plan.PullRequests {
		switch {
		case !mrkdwn:
			lines = append(lines, "• "+pr.Repository+": "+pr.URL)
		case linkable(pr.URL) && linkable(pr.Repository):
			lines = append(lines, "• <"+pr.URL+"|"+pr.Repository+">")
		default:
			lines = append(lines, "• "+report.Escape(pr.Repository+": "+pr.URL))
		}
	}
	return lines
}

// context is the line under the maintenance: its record, its usage, its
// trace.
func (p Publication) context() string {
	parts := []string{"maintenance " + p.Maintenance}
	if u := p.Usage; u != nil {
		parts = append(parts, fmt.Sprintf("%d model calls", u.ModelCalls), report.Thousands(u.InputTokens+u.OutputTokens)+" tokens")
		if u.EstimatedCost != "" {
			cost := u.EstimatedCost
			if u.Approximate {
				cost += " (approximate)"
			}
			parts = append(parts, cost)
		}
	} else {
		parts = append(parts, "usage unknown: "+p.UsageReason)
	}
	return strings.Join(append(parts, "trace "+p.TraceID), " · ")
}

// oneLine keeps a model's short text on its line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Message renders the maintenance for the report connector: Block Kit for
// Slack, and the same content as text, which the log adapter prints.
func (p Publication) Message() report.Message {
	return report.Message{Blocks: p.blocks(), Text: p.text()}
}

func (p Publication) blocks() []any {
	const kType, kText = "type", "text"
	// verbatim: Slack links no URL, channel name or mention it did not
	// get as markup, written by the model or carried by a name
	// (docs.slack.dev, text object); &, < and > are escaped.
	mrkdwn := func(s string) map[string]any { return map[string]any{kType: "mrkdwn", kText: s, "verbatim": true} }
	section := func(s string) map[string]any {
		return map[string]any{kType: "section", kText: mrkdwn(report.Section(s))}
	}
	context := func(s string) map[string]any {
		return map[string]any{kType: "context", "elements": []any{mrkdwn(report.Section(s))}}
	}
	// grouped puts lines in sections under Block Kit's bound: ten findings
	// of 512 characters do not fit in one.
	grouped := func(blocks []any, lines []string) []any {
		group, size := make([]string, 0, len(lines)), 0
		for _, line := range lines {
			if size+len(line)+1 > report.SectionLimit && len(group) > 0 {
				blocks, group, size = append(blocks, section(strings.Join(group, "\n"))), nil, 0
			}
			group, size = append(group, line), size+len(line)+1
		}
		if len(group) > 0 {
			blocks = append(blocks, section(strings.Join(group, "\n")))
		}
		return blocks
	}
	escaped := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = report.Escape(l)
		}
		return out
	}
	blocks := []any{map[string]any{kType: "header", kText: map[string]any{kType: "plain_text", kText: p.header()}}}
	if p.Apprentice {
		blocks = append(blocks, context(":warning: *"+ApprenticeBanner+"*"))
	}
	blocks = grouped(blocks, escaped(p.findings()))
	blocks = grouped(blocks, escaped(p.plan()))
	blocks = grouped(blocks, p.pullRequests(true))
	return append(blocks, context(report.Escape(p.context())))
}

func (p Publication) text() string {
	var b strings.Builder
	// Slack reads the notification text as mrkdwn: every line is escaped
	// there, the model's text and the names included (the header cut
	// first, so that the cut never lands inside an entity), not in the
	// plain_text header.
	b.WriteString(report.Escape(p.header()) + "\n")
	if p.Apprentice {
		b.WriteString(ApprenticeBanner + "\n")
	}
	for _, l := range slices.Concat(p.findings(), p.plan(), p.pullRequests(false)) {
		b.WriteString(report.Escape(l) + "\n")
	}
	b.WriteString(report.Escape(p.context()) + "\n")
	return b.String()
}
