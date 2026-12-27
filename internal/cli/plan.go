// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// review --maintenance (ADR 0023, spec 12 §19 lot M4): it shows a
// Mécano's maintenance, its findings, its plan, its pull requests and its
// blind spots, and records the person's verdict on the plan and on each
// step as one TakeCareVerdict, through the write client of internal/kubeact.
// It writes nothing else, and nothing at all without a verdict.

// planSchemaVersion versions the shape of review --maintenance --output json.
const planSchemaVersion = 1

// verdictCreator is what review --maintenance writes with: a verdict only.
type verdictCreator interface {
	CreateVerdict(ctx context.Context, v kubeact.Verdict) (*v1alpha1.TakeCareVerdict, error)
}

// planOpts are review's flags for a maintenance.
type planOpts struct {
	maintenance, verdict, note string
	items                      items
}

// PlanReview is what review --maintenance prints with --output json.
type PlanReview struct {
	SchemaVersion   int                           `json:"schemaVersion"`
	Maintenance     string                        `json:"maintenance"`
	Mecano          string                        `json:"mecano"`
	Trigger         string                        `json:"trigger,omitempty"`
	Level           string                        `json:"level,omitempty"`
	Phase           string                        `json:"phase,omitempty"`
	Reason          string                        `json:"reason,omitempty"`
	Findings        []v1alpha1.MaintenanceFinding `json:"findings"`
	FindingsOmitted int32                         `json:"findingsOmitted,omitempty"`
	Plan            *v1alpha1.MaintenancePlan     `json:"plan,omitempty"`
	BlindSpots      []v1alpha1.NotSeen            `json:"blindSpots"`
	Published       *v1alpha1.Publication         `json:"published,omitempty"`
	// Verdict is the verdict created, when one was.
	Verdict     *PlanVerdict `json:"verdict,omitempty"`
	VersionSkew *VersionSkew `json:"versionSkew,omitempty"`
}

// PlanVerdict is the verdict review --maintenance created.
type PlanVerdict struct {
	Name  string                 `json:"name"`
	Value string                 `json:"value"`
	Items []v1alpha1.VerdictItem `json:"items"`
	Actor string                 `json:"actor"`
}

// planFlagsAlone refuses the survey's flags beside --maintenance, and the
// verdict's flags without it.
func planFlagsAlone(o *reviewOpts) error {
	if o.plan.maintenance == "" {
		if o.plan.verdict != "" || o.plan.note != "" || len(o.plan.items) > 0 {
			return errors.New("--verdict, --item and --note go with --maintenance <name>")
		}
		return nil
	}
	if o.survey != "" || o.intendant != "" || o.accept != "" || o.skip != "" || o.branch != "" || o.markValidated || o.all || o.noCommit {
		return errors.New("--maintenance takes none of a survey's flags (--survey, --intendant, --accept, --skip, --mark-validated, --all, --branch, --no-commit)")
	}
	return nil
}

// ended says whether a run has ended: its verdict counts then (ADR 0023).
func ended(p v1alpha1.RunPhase) bool {
	return p == v1alpha1.RunCompleted || p == v1alpha1.RunFailed || p == v1alpha1.RunDropped
}

// runPlanReview shows the maintenance and, given a verdict or asked one
// on a terminal, creates it with newWriter's client.
func (a *app) runPlanReview(ctx context.Context, r getLister, newWriter func() (verdictCreator, error), o *reviewOpts) int {
	p := &o.plan
	var m v1alpha1.TakeCareMaintenance
	if err := r.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: p.maintenance}, &m); err != nil {
		return a.fail("review: read TakeCareMaintenance/%s: %v", p.maintenance, err)
	}
	sk := a.clusterSkew(ctx, r)
	a.warnSkew(o.common, sk)
	if err := checkNote(p.note); err != nil {
		return a.fail("review: %v", err)
	}
	if err := checkSteps(m.Status.Plan, p.items); err != nil {
		return a.fail("review: %v", err)
	}
	res := planReview(&m, a.roleByline(ctx, r, o.namespace, m.Spec.MecanoRef), sk)
	asking := p.verdict == "" && a.terminal && o.output == outputText
	if o.output == outputText {
		if _, err := fmt.Fprint(a.stdout, res.text()); err != nil {
			return a.fail("review: %v", err)
		}
	}
	if p.verdict == "" && !asking {
		if len(p.items) > 0 {
			return a.fail("review: --item needs --verdict, the verdict on the plan as a whole")
		}
		if p.note != "" {
			return a.fail("review: --note needs --verdict, the verdict it goes with")
		}
		return a.printPlan(o, res)
	}
	if !ended(m.Status.Phase) {
		return a.fail("review: the maintenance %s is %s, not ended: a verdict counts once it has ended, nothing written",
			m.Name, cmp.Or(string(m.Status.Phase), "not started"))
	}
	value, its := p.verdict, []v1alpha1.VerdictItem(p.items)
	if asking {
		var err error
		if value, its, err = a.askPlan(&m); err != nil {
			return a.fail("review: %v", err)
		}
	}
	v, err := verdictValue(value)
	if err != nil {
		return a.fail("review: %v", err)
	}
	w, err := newWriter()
	if err != nil {
		return a.fail("review: %v", err)
	}
	got, err := w.CreateVerdict(ctx, kubeact.Verdict{Namespace: o.namespace, Value: v, Items: its, Note: p.note,
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnMaintenance, Name: m.Name}})
	if err != nil {
		return a.fail("review: %v", err)
	}
	res.Verdict = &PlanVerdict{Name: got.Name, Value: string(got.Spec.Value), Items: orEmpty(got.Spec.Items), Actor: got.Spec.Actor}
	if o.output == outputJSON {
		return a.printed(a.printJSON(res), "review")
	}
	_, err = fmt.Fprintf(a.stdout, "\nVerdict %s created: %s on the plan of %s, %d step(s) judged, as %s.\n",
		got.Name, got.Spec.Value, m.Name, len(got.Spec.Items), got.Spec.Actor)
	return a.printed(err, "review")
}

func (a *app) printPlan(o *reviewOpts, res *PlanReview) int {
	if o.output == outputJSON {
		if err := a.printJSON(res); err != nil {
			return a.fail("review: %v", err)
		}
	}
	return ExitOK
}

// checkSteps refuses an item that names no step of the plan.
func checkSteps(plan *v1alpha1.MaintenancePlan, its items) error {
	for _, it := range its {
		if plan == nil || !slices.ContainsFunc(plan.Steps, func(s v1alpha1.PlanStep) bool { return s.ID == it.ID }) {
			return fmt.Errorf("--item %s: the plan has no step %q", it.ID, it.ID)
		}
	}
	return nil
}

// planReview is what the maintenance says, the findings Now first.
func planReview(m *v1alpha1.TakeCareMaintenance, mecano string, sk *VersionSkew) *PlanReview {
	findings := slices.Clone(m.Status.Findings)
	slices.SortStableFunc(findings, func(x, y v1alpha1.MaintenanceFinding) int {
		return cmp.Compare(severityRank(x.Severity), severityRank(y.Severity))
	})
	return &PlanReview{SchemaVersion: planSchemaVersion, Maintenance: m.Name, Mecano: mecano,
		Trigger: string(m.Spec.Trigger), Level: string(m.Spec.Level), Phase: string(m.Status.Phase), Reason: m.Status.Reason,
		Findings: orEmpty(findings), FindingsOmitted: m.Status.FindingsOmitted,
		Plan: m.Status.Plan, BlindSpots: orEmpty(m.Status.BlindSpots), Published: m.Status.Published,
		VersionSkew: sk}
}

// orEmpty prints a nil list as [] in JSON.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func severityRank(s v1alpha1.Severity) int {
	switch s {
	case v1alpha1.SeverityNow:
		return 0
	case v1alpha1.SeveritySoon:
		return 1
	case v1alpha1.SeverityLater:
		return 2
	}
	return 3
}

// text is the maintenance as a person reads it. Every string the model
// or a tool wrote goes through kubeview.Line, so that none starts a line
// of its own.
func (p *PlanReview) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Maintenance %s by %s", kubeview.Line(p.Maintenance), kubeview.Line(p.Mecano))
	for _, s := range []string{p.Trigger, p.Level} {
		if s != "" {
			fmt.Fprintf(&b, ", %s", kubeview.Line(s))
		}
	}
	fmt.Fprintf(&b, ": %s%s\n", kubeview.Line(cmp.Or(p.Phase, "no phase yet")), reasonText(kubeview.Line(p.Reason)))
	if pub := p.Published; pub != nil {
		state := "not published"
		if pub.OK {
			state = "published to " + kubeview.Line(cmp.Or(pub.Destination, pub.Connector))
		}
		fmt.Fprintf(&b, "%s%s\n", state, suffix(kubeview.Line(pub.Reason)))
	}

	fmt.Fprintf(&b, "\nFindings (%d", len(p.Findings))
	if p.FindingsOmitted > 0 {
		fmt.Fprintf(&b, ", %d more not kept", p.FindingsOmitted)
	}
	b.WriteString("):\n")
	if len(p.Findings) == 0 {
		b.WriteString("  none\n")
	}
	for _, f := range p.Findings {
		fmt.Fprintf(&b, "  %-5s  %s\n         %s\n", kubeview.Line(string(f.Severity)), kubeview.Line(f.ID), kubeview.Line(f.Text))
		writeEvidence(&b, "         ", f.Evidence)
	}

	if p.Plan == nil {
		b.WriteString("\nNo plan: a plan comes at Practitioner only; this maintenance holds the inventory and the findings.\n")
	} else {
		if p.Plan.Tested == v1alpha1.PlanOnCopy {
			b.WriteString("\nPlan, tested on a copy:\n")
			writeEvidence(&b, "  ", p.Plan.Evidence)
		} else {
			b.WriteString("\nPlan, NOT TESTED on a copy:\n")
		}
		if len(p.Plan.Steps) == 0 {
			b.WriteString("  no step\n")
		}
		for i, s := range p.Plan.Steps {
			fmt.Fprintf(&b, "  %d. %s  [%s]\n     %s\n", i+1, kubeview.Line(s.ID), kubeview.Line(string(s.Class)), kubeview.Line(s.Text))
			if len(s.Findings) > 0 {
				fmt.Fprintf(&b, "     answers: %s\n", kubeview.Line(strings.Join(s.Findings, ", ")))
			}
		}
		b.WriteString("\nPull requests:\n")
		if len(p.Plan.PullRequests) == 0 {
			b.WriteString("  none opened\n")
		}
		for _, pr := range p.Plan.PullRequests {
			fmt.Fprintf(&b, "  %s  %s  (%s)\n", kubeview.Line(pr.Repository), kubeview.Line(pr.URL), kubeview.Line(pr.Branch))
		}
	}

	if len(p.BlindSpots) > 0 {
		b.WriteString("\nBlind spots (not read):\n")
		for _, s := range p.BlindSpots {
			fmt.Fprintf(&b, "  %s: %s\n", kubeview.Line(s.Ref), kubeview.Line(s.Reason))
		}
	}
	return b.String()
}

func writeEvidence(b *strings.Builder, indent string, ev []v1alpha1.Evidence) {
	if len(ev) == 0 {
		return
	}
	parts := make([]string, 0, len(ev))
	for _, e := range ev {
		parts = append(parts, kubeview.Line(e.Tool)+suffix(kubeview.Line(e.Record)))
	}
	fmt.Fprintf(b, "%sevidence: %s\n", indent, strings.Join(parts, "; "))
}

// askPlan reads the person's verdict on each step, which they may skip,
// then on the plan as a whole, or on the maintenance when it has no plan.
func (a *app) askPlan(m *v1alpha1.TakeCareMaintenance) (string, []v1alpha1.VerdictItem, error) {
	in := bufio.NewScanner(a.stdin)
	read := func(prompt string, skip bool) (string, error) {
		for {
			_, _ = fmt.Fprint(a.stdout, prompt)
			if !in.Scan() {
				return "", cmp.Or(in.Err(), errors.New("no answer: nothing written"))
			}
			answer := strings.ToLower(strings.TrimSpace(in.Text()))
			switch {
			case answer == "q":
				return "", errors.New("stopped: nothing written")
			case answer == "s" && skip:
				return "", nil
			}
			if _, err := verdictValue(answer); err == nil {
				return answer, nil
			}
		}
	}
	var its []v1alpha1.VerdictItem
	if m.Status.Plan != nil && len(m.Status.Plan.Steps) > 0 {
		_, _ = fmt.Fprintln(a.stdout, "\nYour verdict on each step: [r] right  [p] partly  [w] wrong  [s] skip  [q] stop, nothing written")
		for i, s := range m.Status.Plan.Steps {
			answer, err := read(fmt.Sprintf("  %d. %s: ", i+1, kubeview.Line(s.ID)), true)
			if err != nil {
				return "", nil, err
			}
			if answer != "" {
				v, _ := verdictValue(answer)
				its = append(its, v1alpha1.VerdictItem{ID: s.ID, Value: v})
			}
		}
	}
	whole := "the plan as a whole"
	if m.Status.Plan == nil {
		whole = "the maintenance (its findings)"
	}
	value, err := read(fmt.Sprintf("Your verdict on %s: [r] right  [p] partly  [w] wrong  [q] stop, nothing written: ", whole), false)
	return value, its, err
}
