// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/report"
)

const (
	// ApprenticeBanner opens every review published at the Apprentice level
	// (spec 19 §10).
	ApprenticeBanner = "Apprentice: review only, nothing was changed or proposed."

	// Published is how many findings, and how many changes, a message
	// lists; the rest is counted.
	Published = 10
	// publishedFacts is how many of a finding's figures it shows.
	publishedFacts = 3

	// assumption is the model's in one line; Statement says it whole.
	assumption = "Computed with a linear model: CPU and pods follow the declared load."

	// headerLimit is Block Kit's bound on a header's text, in characters
	// (docs.slack.dev, Block Kit reference).
	headerLimit = 150
	// textLimit is the bytes a finding's or a change's text takes, escaped,
	// and summaryLimit a peak's summary, where all of them share
	// summariesLimit: each line then fits a section, its closing quote
	// included, and a message the 50 blocks Slack takes.
	textLimit      = 1000
	summaryLimit   = 1500
	summariesLimit = 16000
)

// Publication is the message of one completed review (spec 19 §10): what
// the review recorded, at the level it is published at. The operator's
// words and the agent's are never on the same line without the agent's
// being quoted as its own.
type Publication struct {
	Review *v1alpha1.TakeCarePeakReview
	// Nickname is the Coach's spec.displayName, empty without one.
	Nickname   string
	Apprentice bool
	// New holds the ids of the findings that the previous review of their
	// peak did not hold; empty when there was none.
	New map[string]bool
	// UsageReason says why the usage is unknown: one of the operator's
	// phrases, never a server's text.
	UsageReason string
}

// NewPublication builds the message of a completed review published at
// level; h are the Coach's other reviews, newest first, which say what is
// new.
func NewPublication(rv *v1alpha1.TakeCarePeakReview, level v1alpha1.Level, h []*v1alpha1.TakeCarePeakReview, usageReason string) Publication {
	return Publication{Review: rv, Apprentice: level == v1alpha1.LevelApprentice || level == "", New: added(rv, h), UsageReason: usageReason}
}

// added are the findings on the peaks to come that the peak's previous
// review did not hold. A review that left findings out cannot say so.
func added(rv *v1alpha1.TakeCarePeakReview, h []*v1alpha1.TakeCarePeakReview) map[string]bool {
	out := map[string]bool{}
	for _, v := range rv.Status.Verdicts { // the peaks to come
		i := slices.IndexFunc(h, func(x *v1alpha1.TakeCarePeakReview) bool {
			return x.UID != rv.UID && x.Status.Phase == v1alpha1.RunCompleted && !x.Spec.Silent && endedBefore(x, rv) &&
				slices.ContainsFunc(x.Status.Verdicts, func(p v1alpha1.PeakVerdictLine) bool { return p.Peak == v.Peak })
		})
		if i < 0 || h[i].Status.Counts == nil || h[i].Status.Counts.FindingsOmitted > 0 {
			continue
		}
		for _, f := range rv.Status.Findings {
			if f.Peak == v.Peak && !slices.ContainsFunc(h[i].Status.Findings, func(p v1alpha1.PeakFinding) bool { return p.ID == f.ID }) {
				out[f.ID] = true
			}
		}
	}
	return out
}

func endedBefore(a, b *v1alpha1.TakeCarePeakReview) bool {
	return a.Status.CompletedAt != nil && b.Status.CompletedAt != nil && !a.Status.CompletedAt.After(b.Status.CompletedAt.Time)
}

// Gave says whether a review found that something gave at a past peak.
func Gave(rv *v1alpha1.TakeCarePeakReview) bool {
	return slices.ContainsFunc(rv.Status.Findings, func(f v1alpha1.PeakFinding) bool { return f.Severity == v1alpha1.PeakGave })
}

// said is a text the operator did not write (an object's name, a figure's
// value, a nickname), as it was written, on one line.
func said(s string) string { return report.Literal(collect.Clean(s)) }

// quoted is a text of the agent's, marked as its own. It cannot close its
// quotes, whatever it holds, and takes limit bytes at most.
func quoted(s string, limit int) string {
	s = kubeview.Unquoted(said(s))
	cut := false
	for len(report.Escape(s)) > limit {
		_, last := utf8.DecodeLastRuneInString(s)
		s, cut = s[:len(s)-last], true
	}
	if cut {
		s += "…"
	}
	return "the agent: “" + s + "”"
}

// in is the time to a peak's start, rounded: days, hours or minutes.
func in(d time.Duration) string {
	switch {
	case d.Round(time.Hour) >= 48*time.Hour:
		return fmt.Sprintf("%d days", d.Round(24*time.Hour)/(24*time.Hour))
	case d.Round(time.Minute) >= time.Hour:
		return fmt.Sprintf("%d h", d.Round(time.Hour)/time.Hour)
	}
	return fmt.Sprintf("%d min", max(1, d.Round(time.Minute)/time.Minute))
}

// header names the Coach, by its nickname or its name unless that only
// repeats the kind, and the peak it is about: the nearest to come, or the
// past one. Times count from the review's end: a post tried again says the
// same.
func (p Publication) header() string {
	rv := p.Review
	who := v1alpha1.DisplayName(said(p.Nickname)).Byline("Coach")
	if who == "Coach" && rv.Spec.CoachRef.Name != Kind {
		who += " " + rv.Spec.CoachRef.Name
	}
	var end time.Time
	if rv.Status.CompletedAt != nil {
		end = rv.Status.CompletedAt.Time
	}
	peaks := slices.SortedStableFunc(slices.Values(rv.Status.Peaks), func(a, b v1alpha1.ReviewedPeak) int {
		return cmp.Or(a.Start.Compare(b.Start.Time), strings.Compare(string(a.Name), string(b.Name)))
	})
	coming := slices.DeleteFunc(slices.Clone(peaks), func(x v1alpha1.ReviewedPeak) bool { return !x.End.After(end) })
	about := "no coming peak"
	switch {
	case len(coming) > 0 && rv.Spec.Trigger != v1alpha1.PeakReviewTriggerAfter:
		first := coming[0]
		about = string(first.Name) + " under way"
		if d := first.Start.Sub(end); d > 0 {
			about = string(first.Name) + " in " + in(d)
		}
		if n := len(coming) - 1; n > 0 {
			about += fmt.Sprintf(" and %d more", n)
		}
	case len(peaks) > 0:
		about = "after " + string(peaks[len(peaks)-1].Name)
	}
	h := []rune(who + " · " + about)
	if len(h) > headerLimit {
		// The peak stays: the nickname gives way.
		tail := []rune(" · " + about)
		h = append(append([]rune(who)[:headerLimit-len(tail)-1:headerLimit-len(tail)-1], '…'), tail...)
	}
	return string(h)
}

// blind names what the review did not see for a peak, beside its verdict:
// all of it on one that is Unknown or Ready, and only what leaves a verdict
// as it is on the others, where something gives or is tight already (spec
// 19 §6.2, §10).
func (p Publication) blind(v v1alpha1.PeakVerdictLine) string {
	all := v.Verdict == v1alpha1.PeakUnknown || v.Verdict == v1alpha1.PeakReady
	return p.spots(func(b v1alpha1.PeakBlindSpot) bool {
		always := b.Reason == v1alpha1.PeakBlindVPANotListed || b.Reason == v1alpha1.PeakBlindPodIPsNotRead
		return (b.Peak == "" || b.Peak == v.Peak) && (all && b.Reason != v1alpha1.PeakBlindUnknownFindingID || always)
	})
}

// spots names the blind spots shown, each reason once; empty when there is
// none.
func (p Publication) spots(shown func(v1alpha1.PeakBlindSpot) bool) string {
	var names []string
	for _, b := range p.Review.Status.BlindSpots {
		if shown(b) && !slices.Contains(names, string(b.Reason)) {
			names = append(names, string(b.Reason))
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " (blind spots: " + strings.Join(names, ", ") + ")"
}

// unlisted says, once for the review, how many blind spots its record left
// out: it counts them together, and no peak can be said to be without one.
func (p Publication) unlisted() []string {
	c := p.Review.Status.Counts
	if c == nil || c.BlindSpotsOmitted == 0 {
		return nil
	}
	return []string{fmt.Sprintf("The review has %d more blind spots, not listed: they may be on any of its peaks.", c.BlindSpotsOmitted)}
}

// past names what the review did not see of each peak that has no verdict,
// a past one: its own blind spots, and those of every peak that blind a
// check on the past.
func (p Publication) past() []string {
	st := &p.Review.Status
	var lines []string
	for _, x := range st.Peaks {
		if slices.ContainsFunc(st.Verdicts, func(v v1alpha1.PeakVerdictLine) bool { return v.Peak == x.Name }) {
			continue
		}
		if s := p.spots(func(b v1alpha1.PeakBlindSpot) bool {
			return b.Peak == x.Name || b.Peak == "" && slices.ContainsFunc(b.Checks, func(c v1alpha1.PeakCheck) bool { return collect.LayerOf(c) == v1alpha1.LayerPast })
		}); s != "" {
			lines = append(lines, "• "+string(x.Name)+s)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return append([]string{"Past peaks the review did not see in full:"}, lines...)
}

// sawAll says whether the message shows no blind spot.
func (p Publication) sawAll() bool {
	return p.past() == nil && p.unlisted() == nil && !slices.ContainsFunc(p.Review.Status.Verdicts, func(v v1alpha1.PeakVerdictLine) bool { return p.blind(v) != "" })
}

func (p Publication) verdicts() []string {
	st := &p.Review.Status
	if len(st.Verdicts) == 0 {
		return nil
	}
	lines := []string{"Verdict per peak, computed by the operator:"}
	for _, v := range st.Verdicts {
		line := fmt.Sprintf("• %s: %s%s%s", v.Peak, v.Verdict, p.blind(v), kubeview.HeldBack(st, v.Peak))
		if i := slices.IndexFunc(st.Peaks, func(x v1alpha1.ReviewedPeak) bool { return x.Name == v.Peak }); i >= 0 {
			line += fmt.Sprintf(" · starts %s · load %d %%", st.Peaks[i].Start.UTC().Format(time.RFC3339), st.Peaks[i].LoadPercent)
		}
		lines = append(lines, line)
		if v.Summary != "" {
			lines = append(lines, "   "+quoted(v.Summary, min(summaryLimit, summariesLimit/len(st.Verdicts))))
		}
	}
	return append(lines, assumption)
}

// more says how many entries of a list are not shown, and how to read them.
func (p Publication) more(n int) string {
	return fmt.Sprintf("and %d more: kubectl -n %s get takecarepeakreview %s -o yaml", n, p.Review.Namespace, p.Review.Name)
}

// findings lists the findings, which the collector sorted, the worst
// first.
func (p Publication) findings() []string {
	st := &p.Review.Status
	all, omitted, gives := len(st.Findings), 0, 0
	if c := st.Counts; c != nil {
		omitted, gives = int(c.FindingsOmitted), int(c.Gives)
	}
	if all+omitted == 0 {
		if len(st.Peaks) == 0 {
			return nil // nothing was read: no word on it
		}
		if !p.sawAll() {
			return []string{"No finding that the review could see."}
		}
		return []string{"No finding."}
	}
	title := fmt.Sprintf("Findings: %d in all", all+omitted)
	if len(st.Verdicts) > 0 {
		title = fmt.Sprintf("Findings: %d give, %d in all", gives, all+omitted)
	}
	lines := []string{title}
	for _, f := range st.Findings[:min(all, Published)] {
		line := fmt.Sprintf("• %s · %s", f.Severity, said(f.ID))
		if p.New[f.ID] {
			line += " (new)"
		}
		var figures []string
		for _, x := range f.Facts[:min(len(f.Facts), publishedFacts)] {
			figures = append(figures, x.Name+" "+said(x.Value))
		}
		if len(figures) > 0 {
			line += " · " + strings.Join(figures, ", ")
		}
		lines = append(lines, line)
		if f.Text != "" {
			lines = append(lines, "   "+quoted(f.Text, textLimit))
		}
	}
	if n := all - min(all, Published) + omitted; n > 0 {
		lines = append(lines, p.more(n))
	}
	return lines
}

// changes lists the changes a person may make in Git.
func (p Publication) changes() []string {
	st := &p.Review.Status
	if st.Plan == nil || len(st.Plan.Changes) == 0 {
		return nil
	}
	list, omitted := st.Plan.Changes, 0
	if st.Counts != nil {
		omitted = int(st.Counts.ChangesOmitted)
	}
	lines := []string{"Changes that would close findings, for a person to make:"}
	for _, ch := range list[:min(len(list), Published)] {
		target := ""
		if t := ch.Target; t != nil {
			target = " " + said(strings.TrimPrefix(t.Kind+" "+t.Namespace+"/"+t.Name, " "))
			if t.Namespace == "" {
				target = " " + said(t.Kind+" "+t.Name)
			}
		}
		if ch.Field != "" {
			target += " " + said(ch.Field)
		}
		lines = append(lines, fmt.Sprintf("• %s%s %s → %s", ch.Kind, target, cmp.Or(said(ch.From), "unset"), cmp.Or(said(ch.To), "?")))
		if ch.Text != "" {
			lines = append(lines, "   "+quoted(ch.Text, textLimit))
		}
	}
	if n := len(list) - min(len(list), Published) + omitted; n > 0 {
		lines = append(lines, p.more(n))
	}
	return lines
}

// note is the operator's phrase on a review that says less than it could:
// its status.reason, always one of the operator's own.
func (p Publication) note() []string {
	if p.Review.Status.Reason == "" {
		return nil
	}
	return []string{"Note: " + p.Review.Status.Reason + "."}
}

// context is the line under the review: its record, its usage, its trace.
func (p Publication) context() string {
	parts := []string{"peak review " + p.Review.Name}
	if u := p.Review.Status.Usage; u != nil {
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
	if id := p.Review.Status.TraceID; id != "" {
		parts = append(parts, "trace "+id)
	}
	return strings.Join(parts, " · ")
}

// Message renders the review for the report connector: Block Kit for
// Slack, and the same content as text, which the log adapter prints.
func (p Publication) Message() report.Message {
	const kType, kText = "type", "text"
	lists := [][]string{p.verdicts(), p.past(), p.unlisted(), p.note(), p.findings(), p.changes()}

	// verbatim: Slack links no address, channel name or mention that it did
	// not get as markup (docs.slack.dev, text object).
	mrkdwn := func(s string) map[string]any { return map[string]any{kType: "mrkdwn", kText: s, "verbatim": true} }
	section := func(s string) map[string]any {
		return map[string]any{kType: "section", kText: mrkdwn(report.Section(s))}
	}
	context := func(s string) map[string]any {
		return map[string]any{kType: "context", "elements": []any{mrkdwn(report.Section(s))}}
	}
	blocks := []any{map[string]any{kType: "header", kText: map[string]any{kType: "plain_text", kText: p.header()}}}
	// The notification text is read as mrkdwn too: escaped alike.
	var text strings.Builder
	text.WriteString(report.Escape(p.header()) + "\n")
	if p.Apprentice {
		blocks = append(blocks, context(":warning: *"+ApprenticeBanner+"*"))
		text.WriteString(ApprenticeBanner + "\n")
	}
	for _, lines := range lists {
		// Lines are kept whole, in sections under Block Kit's bound.
		group := ""
		for _, line := range lines {
			line = report.Escape(line)
			text.WriteString(line + "\n")
			switch {
			case group == "":
				group = line
			case len(group)+1+len(line) > report.SectionLimit:
				blocks, group = append(blocks, section(group)), line
			default:
				group += "\n" + line
			}
		}
		if group != "" {
			blocks = append(blocks, section(group))
		}
	}
	foot := report.Escape(p.context())
	text.WriteString(foot + "\n")
	return report.Message{Blocks: append(blocks, context(foot)), Text: text.String()}
}
