// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

// The training commands of the demo's guardrails (spec 13 §13.6.5): what
// the Ranger holds and counted, what the Pisteur found, and the flaw
// planted for it.

// plantOpts are training pisteur's options.
type plantOpts struct {
	check           string
	keep, yes, heal bool
}

func (o *plantOpts) flags(fs *flag.FlagSet) {
	fs.StringVar(&o.check, "plant", "", "plant a flaw for this check, and show what the next sweep finds: "+strings.Join(training.Plantable(), ", "))
	fs.BoolVar(&o.keep, "keep", false, "with --plant: leave the flaw planted")
	fs.BoolVar(&o.yes, "yes", false, "with --plant: heal it without asking")
	fs.BoolVar(&o.heal, "heal", false, "delete the planted flaw")
}

// checkAll refuses, before anything is reached, what the flags cannot mean.
func (o *plantOpts) checkAll() error {
	switch {
	case o.heal && o.check != "":
		return errors.New("--heal deletes the planted flaw and --plant makes one: give one of them")
	case o.check == "" && (o.keep || o.yes):
		return errors.New("--keep and --yes go with --plant")
	case o.keep && o.yes:
		return errors.New("--keep leaves the flaw and --yes deletes it: give one of them")
	}
	return nil
}

// viewText collects a view's text, one line per call of add, whose
// arguments each go through kubeview.Line, numbers aside.
type viewText struct{ text string }

func (l *viewText) add(format string, args ...any) {
	for i, arg := range args {
		switch arg.(type) {
		case int, int64:
		default:
			args[i] = kubeview.Line(fmt.Sprint(arg))
		}
	}
	l.text += fmt.Sprintf(format, args...) + "\n"
}

// trainingRanger shows the demo's Ranger and what it did since the
// incident.
func (a *app) trainingRanger(ctx context.Context, t *training.Trainer) int {
	r, err := t.Ranger(ctx)
	if err == nil {
		_, err = fmt.Fprint(a.stdout, rangerText(r, a.now()))
	}
	if err != nil {
		return a.fail("training ranger: %v", err)
	}
	return ExitOK
}

func rangerText(r *training.Ranged, now time.Time) string {
	var l viewText
	rg := r.Ranger
	enforcing := "not known yet: its status has no Enforcing condition"
	if c := apimeta.FindStatusCondition(rg.Status.Conditions, "Enforcing"); c != nil {
		enforcing = "no"
		if c.Status == "True" {
			enforcing = "yes"
		}
		enforcing += fmt.Sprintf(" (%s: %s)", c.Reason, c.Message)
	}
	l.add("%s: level %s", rg.Spec.DisplayName.Byline("Ranger"), cmp.Or(rg.Spec.Level, v1alpha1.LevelApprentice))
	l.add("enforced: %s", enforcing)
	if len(rg.Status.Conditions) == 0 && len(rg.Status.Markers) == 0 {
		l.add("Markers: not known yet: it has no status")
	} else {
		l.add("Markers: %d", len(rg.Status.Markers))
	}
	for _, m := range rg.Status.Markers {
		l.add("  %s  %s  on %s, by the policy %s", m.Name, cmp.Or(m.Action, "no action"), cmp.Or(m.Target, "no target"), cmp.Or(m.Policy, "none"))
	}
	capLines(&l, rg.Spec.Caps)
	builtins := make([]string, 0, len(rg.Spec.Masking.Builtins))
	for _, b := range rg.Spec.Masking.Builtins {
		builtins = append(builtins, string(b))
	}
	l.add("masks: %s", orNone(append(builtins, patternNames(rg.Spec.Masking.Patterns)...)))
	filters := patternNames(rg.Spec.Filtering.Patterns)
	if s := rg.Spec.Filtering.Shipped; s == nil || *s {
		filters = append([]string{"the shipped secret shapes"}, filters...)
	}
	l.add("filters: %s", orNone(filters))

	since := "the incident started"
	if !r.Incident {
		since = "the demo was created (no incident ran)"
	}
	since = fmt.Sprintf("since %s, %s ago", since, duration.HumanDuration(now.Sub(r.Since)))
	// The counts are of what the Ranger reads: while it does not read, they
	// stand still, and a zero would be no result.
	switch c := apimeta.FindStatusCondition(rg.Status.Conditions, "AlertsSource"); {
	case c == nil:
		l.add("%s: no count: whether the Ranger reads the gateway's counters is not known yet, its status has no AlertsSource condition", since)
		return l.text
	case c.Status == metav1.ConditionFalse:
		l.add("%s: no count: the Ranger does not read the gateway's counters (%s: %s)", since, c.Reason, c.Message)
		return l.text
	case c.Status != metav1.ConditionTrue:
		l.add("%s: no count: whether the Ranger reads the gateway's counters is unknown (%s: %s)", since, c.Reason, c.Message)
		return l.text
	}
	if r.Counts == nil {
		l.add("%s: the counts cannot be read: %v", since, r.Unread)
		return l.text
	}
	l.add("%s (read by the Ranger once a minute):", since)
	for _, kind := range training.RangerAlerts {
		l.add("  %s: %d", kind, r.Counts.ByKind[kind])
	}
	if from := r.Counts.From; from != nil {
		why := "Prometheus holds no earlier reading of it"
		if from.After(r.Since) {
			why = "it started later, and the counts start with it"
		}
		l.add("  counted since the operator's start, %s ago: %s", duration.HumanDuration(now.Sub(*from)), why)
	}
	return l.text
}

// capLines are the Ranger's budgets and limits.
func capLines(l *viewText, c v1alpha1.Caps) {
	budget := func(what string, b *v1alpha1.Budget) {
		if b == nil {
			return
		}
		var parts []string
		if b.TokensPerHour != nil {
			parts = append(parts, fmt.Sprintf("%d tokens per hour", *b.TokensPerHour))
		}
		if b.RequestsPerMinute != nil {
			parts = append(parts, fmt.Sprintf("%d requests per minute", *b.RequestsPerMinute))
		}
		if b.Burst != nil {
			parts = append(parts, fmt.Sprintf("a burst of %d", *b.Burst))
		}
		l.add("cap on %s: %s", what, orNone(parts))
	}
	if c.Gateway == nil && c.PerAgent == nil && len(c.Models) == 0 {
		l.add("caps: none")
	}
	budget("the whole gateway", c.Gateway)
	budget("each agent", c.PerAgent)
	for i := range c.Models {
		budget("the model "+c.Models[i].Name, &c.Models[i].Budget)
	}
}

// patternNames are the patterns' names, never their expressions.
func patternNames(ps []v1alpha1.NamedPattern) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func orNone(s []string) string { return cmp.Or(strings.Join(s, ", "), "none") }

// trainingPisteur shows the demo's Pisteur, plants a flaw for it or heals
// the planted one.
func (a *app) trainingPisteur(ctx context.Context, t *training.Trainer, o *plantOpts) int {
	const name = "training pisteur"
	if err := o.checkAll(); err != nil {
		return a.fail("%s: %v", name, err)
	}
	if o.check != "" {
		return a.trainingPlant(ctx, t, o)
	}
	if o.heal {
		if err := t.Heal(ctx); err != nil {
			return a.fail("%s: %v", name, err)
		}
		return ExitOK
	}
	p, err := t.Pisteur(ctx)
	if err == nil {
		_, err = fmt.Fprint(a.stdout, pisteurText(p, a.now()))
	}
	if err != nil {
		return a.fail("%s: %v", name, err)
	}
	return ExitOK
}

func pisteurText(p *v1alpha1.TakeCarePisteur, now time.Time) string {
	var l viewText
	st := p.Status
	l.add("%s: level %s, sweeps on the schedule %s", p.Spec.DisplayName.Byline("Pisteur"), cmp.Or(st.Level, p.Spec.Level, v1alpha1.LevelApprentice), p.Spec.Schedule)
	if p.Spec.Suspend {
		l.add("suspended: it sweeps no more")
	}
	if s := st.LastSweep; s == nil {
		l.add("last sweep: none yet")
	} else {
		l.add("last sweep: %s, started %s ago, at %s", s.Outcome, duration.HumanDuration(now.Sub(s.StartedAt.Time)), s.StartedAt.UTC().Format(time.RFC3339))
	}
	completed := training.SweptOnce(p)
	if s := st.LastSweep; s != nil && s.Outcome != v1alpha1.SweepCompleted {
		if c := apimeta.FindStatusCondition(st.Conditions, "Swept"); c != nil && c.Status != metav1.ConditionTrue {
			l.add("  %s: %s", c.Reason, c.Message)
		}
		if completed {
			l.add("what follows is the last completed sweep's, not this one's")
		}
	}
	if !completed {
		l.add("open findings and blind spots: not known, no sweep has completed yet")
		return l.text
	}
	open := map[v1alpha1.PisteurSeverity]int{}
	total := 0
	for _, c := range st.Counts {
		open[c.Severity] += int(c.Open)
		total += int(c.Open)
	}
	bySeverity := make([]string, 0, len(v1alpha1.PisteurSeverities))
	for _, s := range v1alpha1.PisteurSeverities {
		bySeverity = append(bySeverity, fmt.Sprintf("%d %s", open[s], s))
	}
	l.add("open findings: %d (%s)", total, strings.Join(bySeverity, ", "))
	findingLines(&l, st.Findings)
	if n := total - len(st.Findings); n > 0 {
		l.add("  and %d not listed in its status: below its severity floor, or past the first %d", n, v1alpha1.MaxPisteurFindings)
	}
	// What it could not check is no pass.
	var blind viewText
	n := 0
	for _, c := range st.Checks {
		reasons := make([]string, 0, len(c.Reasons))
		for _, r := range c.Reasons {
			reasons = append(reasons, string(r))
		}
		if c.State == v1alpha1.CheckBlindSpot || c.State == v1alpha1.CheckNotImplemented || c.State == v1alpha1.CheckDisabled || len(reasons) > 0 {
			n++
			blind.add("  %s  %s  %s", c.Check, c.State, strings.Join(reasons, ", "))
		}
	}
	for _, b := range st.BlindSpots {
		n++
		blind.add("  %s  %s  %s", b.Entity, b.Reason, b.Message)
	}
	l.add("blind spots, not or not fully checked: %d", n)
	return l.text + blind.text
}

func findingLines(l *viewText, fs []v1alpha1.PisteurFinding) {
	for _, f := range fs {
		l.add("  %s  %s  %s", f.Check, f.Severity, objectText(f.Object))
		for _, e := range f.Evidence {
			at := objectText(e.Ref)
			if e.Field != "" {
				at += ", " + e.Field
			}
			l.add("    evidence: %s (%s)", e.Reason, at)
		}
		l.add("    remedy: %s", f.Remedy)
	}
}

func objectText(o v1alpha1.ObjectReference) string {
	s := o.Kind + " "
	if o.Namespace != "" {
		s += o.Namespace + "/"
	}
	return s + o.Name
}

// trainingPlant plants a flaw, shows what the next sweep gave on it, and
// heals it unless the person keeps it.
func (a *app) trainingPlant(ctx context.Context, t *training.Trainer, o *plantOpts) int {
	const name = "training pisteur"
	swept, made, err := t.Plant(ctx, o.check)
	code := ExitOK
	if err != nil {
		code = a.fail("%s: %v", name, err)
	}
	if made == nil {
		// The flaw planted before, if any, is still there.
		t.RemindPlanted(ctx)
		return code
	}
	if swept != nil {
		text, ok := sweptText(swept)
		if _, err := fmt.Fprint(a.stdout, text); err != nil {
			code = a.fail("%s: %v", name, err)
		}
		const replaced = "another command deleted or replaced the flaw meanwhile"
		switch {
		case swept.Replaced && ok:
			_, _ = fmt.Fprintln(a.stdout, replaced)
		case swept.Replaced:
			code = a.fail("%s: %s: the sweep is not judged", name, replaced)
		case !ok:
			code = a.fail("%s: the sweep missed a finding it should give: %s", name, strings.Join(swept.Missing(), ", "))
		}
		if swept.Replaced {
			// What is planted now, if anything, is another command's to heal.
			t.SayPlanted(ctx)
			return code
		}
	}
	heal, err := a.healNow(ctx, o)
	if err != nil && code == ExitOK {
		code = a.fail("%s: %v: nothing deleted", name, err)
	}
	if !heal {
		t.SayPlanted(ctx)
		return code
	}
	if err := t.HealMade(ctx, made); err != nil {
		return a.fail("%s: %v", name, err)
	}
	return code
}

// healNow says whether to heal now. On a terminal it asks, yes by default,
// which an input that ended (Ctrl-D) takes too. Ctrl-C leaves the flaw, and
// is an error.
func (a *app) healNow(ctx context.Context, o *plantOpts) (bool, error) {
	switch {
	case o.keep:
		return false, nil
	case ctx.Err() != nil:
		return false, errInterrupted
	case o.yes || !a.terminal:
		return true, nil
	}
	_, _ = fmt.Fprint(a.stdout, "Delete the planted flaw now? [Y/n] ")
	line, err := a.readLine(ctx, a.lines())
	if errors.Is(err, io.EOF) {
		_, _ = fmt.Fprintln(a.stdout)
		return true, nil
	}
	if err != nil {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer != "n" && answer != "no", nil
}

// sweptText is what the sweep gave on the planted flaw, and whether every
// expected finding is there.
func sweptText(s *training.Swept) (string, bool) {
	var l viewText
	expected := make([]string, 0, len(s.Expected))
	for _, c := range s.Expected {
		expected = append(expected, string(c))
	}
	got := make([]string, 0, len(s.Findings))
	for _, f := range s.Findings {
		got = append(got, string(f.Check))
	}
	l.add("the sweep that ended at %s, on the flaw planted for %s in %s:", s.At.UTC().Format(time.RFC3339), s.Check, s.Namespace)
	l.add("expected: %s", orNone(expected))
	l.add("found: %s", orNone(got))
	findingLines(&l, s.Findings)
	return l.text, len(s.Missing()) == 0
}
