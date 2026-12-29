// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/player"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

// The training commands of the demo's other roles (spec 13 §13.6.2 to
// §13.6.4): the verdict on the Kiné's review, the Mécano's maintenance and
// the Intendant's survey.

// judged is a person's verdict on a run and on its parts, from the flags
// or asked.
type judged struct {
	value, note string
	items       items
}

// trainReviewOpts are training verdict's options on the Kiné's review: the
// verdict on it, and alone, which leaves the diagnosis out.
type trainReviewOpts struct {
	judged
	alone bool
}

func (o *trainReviewOpts) flags(fs *flag.FlagSet) {
	fs.StringVar(&o.value, "review-value", "", "your verdict on the Kiné's review: right, partly or wrong (asked on a terminal without it)")
	fs.Var(&o.items, "item", "with --review-value: your verdict on one action of the review, <id>=right|partly|wrong (repeatable)")
	fs.StringVar(&o.note, "review-note", "", "a note on the review, at most 1,024 characters, never a credential")
	fs.BoolVar(&o.alone, "review", false, "judge the review alone, without the diagnosis again")
}

// check refuses, before anything is reached, what the flags cannot mean.
func (j *judged) check(valueFlag, noteFlag string, terminal bool) error {
	if err := checkNoteFlag(noteFlag, j.note); err != nil {
		return err
	}
	if j.value != "" {
		_, err := verdictValue(j.value)
		return err
	}
	if len(j.items) > 0 {
		return fmt.Errorf("--item needs %s, the verdict on the whole", valueFlag)
	}
	if j.note != "" && !terminal {
		return fmt.Errorf("%s needs %s, the verdict it goes with", noteFlag, valueFlag)
	}
	return nil
}

func (o *trainReviewOpts) checkAll(diagnosis judged, terminal bool) error {
	if err := o.check("--review-value", "--review-note", terminal); err != nil {
		return err
	}
	if !o.alone {
		return nil
	}
	if diagnosis.value != "" || diagnosis.note != "" {
		return errors.New("--review judges the review alone: give --review-value and --review-note, not --value nor --note")
	}
	if o.value == "" && !terminal {
		return errors.New("--review needs --review-value right, partly or wrong: no terminal to ask on")
	}
	return nil
}

// part is a part of a run's answer a person judges by its id: an action
// of a review, a step of a plan.
type part struct{ id, text string }

func actionsOf(rv *v1alpha1.TakeCareReview) []part {
	out := make([]part, 0, len(rv.Status.Actions))
	for _, x := range rv.Status.Actions {
		out = append(out, part{x.ID, x.Text})
	}
	return out
}

func stepsOf(m *v1alpha1.TakeCareMaintenance) []part {
	if m.Status.Plan == nil {
		return nil
	}
	out := make([]part, 0, len(m.Status.Plan.Steps))
	for _, x := range m.Status.Plan.Steps {
		out = append(out, part{x.ID, x.Text})
	}
	return out
}

// unknown are the ids of its that name none of parts.
func unknown(its items, parts []part) []string {
	known := map[string]bool{}
	for _, p := range parts {
		known[p.id] = true
	}
	var out []string
	for _, it := range its {
		if !known[it.ID] {
			out = append(out, it.ID)
		}
	}
	return out
}

// askParts asks for the person's verdict on what, then on each of its
// parts, which they may skip. Nothing is written before the last answer.
func (a *app) askParts(ctx context.Context, what, partName string, parts []part) (v judged, err error) {
	if v.value, err = a.askOne(ctx, "Your verdict on "+what+": ", false); err != nil {
		return v, err
	}
	for i, p := range parts {
		prompt := kubeview.Line(fmt.Sprintf("%s %d of %d, %s: %s", partName, i+1, len(parts), p.id, p.text)) + "\n  "
		answer, err := a.askOne(ctx, prompt, true)
		if err != nil {
			return v, err
		}
		if answer != "" {
			value, _ := verdictValue(answer) // askOne returns a verdict's value only
			v.items = append(v.items, v1alpha1.VerdictItem{ID: p.id, Value: value})
		}
	}
	return v, nil
}

// record creates the verdict on a run of the training cluster and says so.
func (a *app) record(ctx context.Context, t *training.Trainer, kind v1alpha1.VerdictTargetKind, name string, j judged) error {
	v, err := verdictValue(j.value)
	if err != nil {
		return err
	}
	got, err := t.Record(ctx, kubeact.Verdict{Value: v, Items: j.items, Note: j.note, Target: v1alpha1.VerdictTargetRef{Kind: kind, Name: name}})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(a.stdout, kubeview.Line(fmt.Sprintf("Verdict %s created in the training cluster: %s on %s/%s, %d item(s) judged, as %s.",
		got.Name, got.Spec.Value, strings.ToLower(strings.TrimPrefix(string(kind), "TakeCare")), name, len(got.Spec.Items), got.Spec.Actor)))
	if err != nil {
		return fmt.Errorf("done, but printing the result failed: %w", err)
	}
	return nil
}

// checkedReview reads the review --review-value judges, before anything is
// written: a run that ended without an answer and an --item that names none
// of its actions are refused.
func checkedReview(ctx context.Context, t *training.Trainer, inv *v1alpha1.TakeCareInvestigation, o *trainReviewOpts) (*training.Reviewed, error) {
	r, err := t.Review(ctx, inv)
	if err != nil {
		return nil, err
	}
	if r.Ended() {
		if st := r.Review.Status.RunStatus; o.value != "" && st.Phase != v1alpha1.RunCompleted {
			return nil, fmt.Errorf("the review %s is %s: --review-value judges a Completed review only, no verdict recorded on it", r.Review.Name, runText(st))
		}
		if ids := unknown(o.items, actionsOf(r.Review)); len(ids) > 0 {
			return nil, fmt.Errorf("--item: the review %s has no action %q: nothing written", r.Review.Name, ids)
		}
	}
	return r, nil
}

// reviewVerdict shows the ended review and records the person's verdict on
// it and on its actions. A review that has not ended is said, and nothing
// is recorded on it: an error only when a verdict on it was asked for.
func (a *app) reviewVerdict(ctx context.Context, t *training.Trainer, r *training.Reviewed, o *trainReviewOpts) error {
	if !r.Ended() {
		s := r.State() + ": no verdict recorded on it"
		if r.Never == "" {
			s += "; once it has ended, takecare training verdict --review judges it alone"
		}
		if o.value != "" || o.alone {
			return errors.New(s)
		}
		_, err := fmt.Fprintf(a.stdout, "\n%s\n", s)
		return err
	}
	if _, err := fmt.Fprintf(a.stdout, "\n%s\n\n", r.Text()); err != nil {
		return err
	}
	j := o.judged
	if j.value == "" {
		if !a.terminal {
			_, err := fmt.Fprintln(a.stdout, "no verdict recorded on the review: give --review-value right, partly or wrong")
			return err
		}
		asked, err := a.askParts(ctx, "the review", "action", actionsOf(r.Review))
		if err != nil {
			return err
		}
		j.value, j.items = asked.value, asked.items
	}
	return a.record(ctx, t, v1alpha1.VerdictOnReview, r.Review.Name, j)
}

// trainingReview is training verdict --review: the review alone.
func (a *app) trainingReview(ctx context.Context, t *training.Trainer, o *trainReviewOpts) int {
	r, err := checkedReview(ctx, t, nil, o)
	if err == nil {
		err = a.reviewVerdict(ctx, t, r, o)
	}
	if err != nil {
		return a.fail("training verdict: %v", err)
	}
	return ExitOK
}

// spend asks a question about what a run spends; --yes answers it.
func (a *app) spend(ctx context.Context, yes bool) func(string) bool {
	return func(question string) bool { return yes || a.confirm(ctx, question+" [y/N] ") }
}

// trainingMaintenance asks the demo's Mécano for a maintenance, or follows
// the one in flight, shows and scores it, and records the person's verdict
// on its plan and its steps.
func (a *app) trainingMaintenance(ctx context.Context, t *training.Trainer, j judged, yes bool) int {
	if err := j.check("--value", "--note", a.terminal); err != nil {
		return a.fail("training maintenance: %v", err)
	}
	if !a.terminal && (!yes || j.value == "") {
		return a.fail("training maintenance: no terminal to ask on: pass --yes, as it spends your model key, and --value right, partly or wrong, so that no run is spent without its verdict")
	}
	m, err := t.Maintain(ctx, a.spend(ctx, yes))
	if err == nil {
		err = a.judgeMaintenance(ctx, t, m, j)
	}
	if err == nil {
		return ExitOK
	}
	if m == nil {
		return a.fail("training maintenance: %v", err)
	}
	once := "once it has ended, "
	if m.Ended() {
		once = ""
	}
	return a.fail("training maintenance: %s\nthe maintenance %s stays in the training cluster; %sthis shows it and records your verdict:\n  takecare review --kubeconfig '%s' --maintenance %s",
		kubeview.Line(err.Error()), m.Maintenance.Name, once, strings.ReplaceAll(t.Kubeconfig(), "'", `'\''`), m.Maintenance.Name)
}

func (a *app) judgeMaintenance(ctx context.Context, t *training.Trainer, m *training.Maintained, j judged) error {
	mt := m.Maintenance
	if _, err := fmt.Fprintf(a.stdout, "\n%s\n%s\n", planReview(mt, m.Byline, nil).text(), player.Text(m.Result)); err != nil {
		return err
	}
	if j.value == "" {
		what := "the plan as a whole"
		if mt.Status.Plan == nil {
			what = "the maintenance (its findings, as it has no plan)"
		}
		asked, err := a.askParts(ctx, what, "step", stepsOf(mt))
		if err != nil {
			return err
		}
		j.value, j.items = asked.value, asked.items
	} else {
		// This verdict was given before the run: it judges an answer, not
		// a run that gave none.
		if mt.Status.Phase != v1alpha1.RunCompleted {
			return fmt.Errorf("the maintenance %s is %s: --value was given before it, no verdict recorded", mt.Name, runText(mt.Status.RunStatus))
		}
		// The steps' ids are the model's, unknown before the run: the
		// verdict on the plan is kept.
		var known items
		steps := stepsOf(mt)
		for _, it := range j.items {
			if len(unknown(items{it}, steps)) > 0 {
				a.warn("training maintenance", "--item: the plan has no step %q, not judged", it.ID)
				continue
			}
			known = append(known, it)
		}
		j.items = known
	}
	return a.record(ctx, t, v1alpha1.VerdictOnMaintenance, mt.Name, j)
}

// trainingSurvey shows the demo Intendant's newest survey, or with start
// the one it asks for. It writes no file.
func (a *app) trainingSurvey(ctx context.Context, t *training.Trainer, start, yes bool) int {
	const name = "training survey"
	if yes && !start {
		return a.fail("%s: --yes goes with --new", name)
	}
	if start && !yes && !a.terminal {
		return a.fail("%s: no terminal to ask on: pass --yes, as --new spends your model key", name)
	}
	s, r, err := t.Survey(ctx, start, a.spend(ctx, yes))
	if err != nil {
		return a.fail("%s: %v", name, err)
	}
	props, _, err := a.readProposals(ctx, name, r, s)
	if err != nil {
		return a.fail("%s: %s", name, kubeview.Line(err.Error()))
	}
	eqProps, _, err := a.readEquipment(ctx, name, r, s)
	if err != nil {
		return a.fail("%s: %s", name, kubeview.Line(err.Error()))
	}
	if _, err := fmt.Fprint(a.stdout, surveyText(s, props, eqProps, a.now())); err != nil {
		return a.fail("%s: %v", name, err)
	}
	if start && s.Status.Phase != v1alpha1.RunCompleted {
		return ExitFinding
	}
	return ExitOK
}

// surveyText is a survey and its proposals, one line per field, each
// through kubeview.Line.
func surveyText(s *v1alpha1.TakeCareSurvey, props []*v1alpha1.Proposal, eqProps []*v1alpha1.EquipmentProposal, now time.Time) string {
	var l viewText
	line := l.add
	line("survey %s: %s, trigger %s, %s old", s.Name, runText(s.Status.RunStatus),
		cmp.Or(string(s.Spec.Trigger), "unknown"), duration.HumanDuration(now.Sub(s.CreationTimestamp.Time)))
	actions, sources := map[v1alpha1.ProposalAction]int{}, map[v1alpha1.ProposalSource]int{}
	for _, p := range props {
		actions[p.Action]++
		sources[p.Source]++
	}
	byAction := func(n map[v1alpha1.ProposalAction]int) string {
		return fmt.Sprintf("%d to add, %d to update, %d to remove", n[v1alpha1.ProposalAdd], n[v1alpha1.ProposalUpdate], n[v1alpha1.ProposalRemove])
	}
	evidence := func(ev []string) string { return cmp.Or(strings.Join(ev, ", "), "none") }
	line("proposals for the Map: %d (%s; %d from the import, %d from the agent)", len(props), byAction(actions),
		sources[v1alpha1.ProposalFromImport], sources[v1alpha1.ProposalFromAgent])
	for _, p := range props {
		line("  %s  %s  %s  [%s]", p.ID, p.Action, p.Key, p.Source)
		line("    evidence: %s", evidence(p.Evidence))
	}
	actions = map[v1alpha1.ProposalAction]int{}
	for _, p := range eqProps {
		actions[p.Action]++
	}
	line("proposals for the equipment list: %d (%s)", len(eqProps), byAction(actions))
	for _, p := range eqProps {
		line("  %s  %s  %s/%s", p.ID, p.Action, p.Kind, p.Name)
		line("    evidence: %s", evidence(p.Evidence))
	}
	line("On a real install, takecare review turns proposals into Map files and a local commit, for a pull request.")
	return l.text
}
