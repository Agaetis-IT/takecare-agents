// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

// The demo's other roles on the training cluster (spec 13 §13.6.2 to
// §13.6.4): the Kiné's review of the incident's investigation, the
// Mécano's maintenance and the Intendant's survey. They are read through
// the view's fences; a maintenance and a survey are started through
// Starter, which creates that one record.

// Reader reads what its client's fence lets through.
type Reader interface {
	Get(ctx context.Context, key client.ObjectKey, obj client.Object) error
	List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error
}

// The demo's roles, by the names the demo gives them.
const (
	demoKine      = "kine"
	demoMecano    = "mecano"
	demoIntendant = "intendant"
)

// maintenanceScenario is the scenario a maintenance is scored against.
const maintenanceScenario = "removed-api-upgrade"

const (
	// reviewWait is how long follow waits for the Kiné's review after the
	// investigation's end: its grace, 2 minutes in the demo, then its run.
	reviewWait = 10 * time.Minute
	// maintenanceWait is how long make demo-maintenance waits.
	maintenanceWait = 15 * time.Minute
	// surveyWait is a survey's own bound (10 minutes for its agent pass, 2
	// for the agent) and 5 minutes for it to start, as hack/e2e.sh waits.
	surveyWait = 17 * time.Minute
)

// record is a run's record.
type record[T any] interface {
	*T
	client.Object
}

// newest is the newest of the records keep holds of, nil when there is
// none.
func newest[T any, P record[T]](items []T, keep func(P) bool) P {
	var out P
	for i := range items {
		p := P(&items[i])
		if !keep(p) {
			continue
		}
		if out == nil || p.GetCreationTimestamp().After(out.GetCreationTimestamp().Time) ||
			p.GetCreationTimestamp().Time.Equal(out.GetCreationTimestamp().Time) && p.GetName() > out.GetName() {
			out = p
		}
	}
	return out
}

// linef prints one line, without a control character or a line break of
// what it was given (kubeview.Line).
func (t *Trainer) linef(format string, args ...any) {
	_, _ = fmt.Fprintln(t.Out, kubeview.Line(fmt.Sprintf(format, args...)))
}

// Reviewed is the Kiné's review of an investigation.
type Reviewed struct {
	// Review is nil while there is none.
	Review *v1alpha1.TakeCareReview
	Byline string
	// Never says why none will come.
	Never string
}

// Ended says the review is over.
func (r *Reviewed) Ended() bool { return r.Review != nil && ended(r.Review.Status.Phase) }

// State says in one line where a review that has not ended stands.
func (r *Reviewed) State() string {
	switch {
	case r.Review == nil && r.Never == "":
		return "review: none yet, the Kiné reviews an investigation about 2 minutes after its end"
	case r.Review == nil:
		return kubeview.Line("review: none, " + r.Never)
	}
	s := fmt.Sprintf("the review %s is still %s", r.Review.Name, phaseText(r.Review.Status.RunStatus))
	if r.Never != "" {
		s += ": " + r.Never
	}
	return kubeview.Line(s)
}

// Text is the ended review as make demo-verdict prints it, with each
// action and its id: one line per field.
func (r *Reviewed) Text() string {
	st := r.Review.Status
	problem, open := "none", 0
	if st.Problem != nil {
		problem = cmp.Or(st.Problem.Statement, problem)
	}
	for _, a := range st.Actions {
		if a.State == v1alpha1.ActionProposed || a.State == v1alpha1.ActionOpen {
			open++
		}
	}
	total := len(st.Actions) + int(st.ActionsOmitted)
	if c := st.ActionCounts; c != nil {
		total, open = int(c.Total), int(c.Open)
	}
	only := ""
	if r.Review.Spec.Level == v1alpha1.LevelApprentice {
		// The demo's Kiné is one (spec 11 §7).
		only = " (earlier ones only: an Apprentice proposes none of its own)"
	}
	line := kubeview.Line
	lines := append(make([]string, 0, 3+len(st.Actions)),
		line(fmt.Sprintf("review %s by %s: %s", r.Review.Name, r.Byline, phaseText(st.RunStatus))),
		line("problem: "+problem),
		fmt.Sprintf("actions: %d in all, %d to do%s", total, open, only))
	for _, a := range st.Actions {
		lines = append(lines, fmt.Sprintf("  %s  [%s, %s]  %s", line(a.ID), line(string(a.Kind)), line(string(a.State)), line(a.Text)))
	}
	return strings.Join(lines, "\n")
}

func phaseText(s v1alpha1.RunStatus) string {
	return cmp.Or(kubeview.Line(string(s.Phase)), "not started") + reasonText(s.Reason)
}

// reviewOf reads the newest review naming the investigation, or why none
// will come: the Kiné reviews a Completed investigation with a diagnosis,
// unless it is silent, and nothing while it is suspended (spec 11 §3).
func reviewOf(ctx context.Context, v View, inv *v1alpha1.TakeCareInvestigation) (*Reviewed, error) {
	var l v1alpha1.TakeCareReviewList
	if err := v.List(ctx, &l, client.InNamespace(Namespace)); err != nil {
		return nil, fmt.Errorf("list the reviews: %w", err)
	}
	r := &Reviewed{Review: newest(l.Items, func(rv *v1alpha1.TakeCareReview) bool {
		return slices.Contains(rv.Spec.Investigations, inv.Name)
	})}
	if r.Review != nil {
		// An ended or a running review is shown whatever the Kiné is now.
		r.Byline = v.Byline(ctx, r.Review.Spec.KineRef)
		if p := r.Review.Status.Phase; ended(p) || p == v1alpha1.RunRunning {
			return r, nil
		}
	}
	var kine v1alpha1.TakeCareKine
	err := v.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: demoKine}, &kine)
	switch {
	case apierrors.IsNotFound(err):
		r.Never = "the demo has no Kiné"
	case err != nil:
		return nil, fmt.Errorf("read the Kiné %s: %w", demoKine, err)
	case kine.Spec.Suspend:
		r.Never = "the Kiné is suspended"
	case r.Review != nil:
	case inv.Status.Phase != v1alpha1.PhaseCompleted:
		r.Never = "the Kiné reviews Completed investigations only, and this one is " + phaseText(inv.Status.RunStatus)
	case inv.Status.Diagnosis == "" || inv.Spec.Silent:
		r.Never = "the Kiné reviews neither a silent investigation nor one without a diagnosis"
	}
	return r, nil
}

// followReview shows the review of the ended investigation as it comes,
// until it ends, will not come, or reviewWait has passed since the
// investigation's end. It only reads.
func (t *Trainer) followReview(ctx context.Context, v View, inv *v1alpha1.TakeCareInvestigation) error {
	end := t.Now()
	if inv.Status.CompletedAt != nil {
		end = inv.Status.CompletedAt.Time
	}
	phase, waiting := "", false
	for {
		r, err := reviewOf(ctx, v, inv)
		if err != nil {
			return err
		}
		if r.Ended() {
			_, _ = fmt.Fprintf(t.Out, "\n%s\n", r.Text())
			t.linef("the review %s has ended: %s records your verdict on it too", r.Review.Name, t.command("verdict"))
			return nil
		}
		if r.Never != "" {
			t.linef("%s", r.State())
			return nil
		}
		if r.Review != nil {
			if p := phaseText(r.Review.Status.RunStatus); p != phase {
				phase = p
				t.linef("review %s by %s: %s", r.Review.Name, r.Byline, p)
			}
		}
		if !t.Now().Before(end.Add(reviewWait)) {
			t.linef("%s, %s after the investigation's end", r.State(), reviewWait)
			return nil
		}
		if !waiting {
			waiting = true
			t.linef("waiting for the Kiné's review: its grace, then its run (Ctrl-C to stop, --no-review to do without)")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

// Review reads the review of inv, or of the incident's newest
// investigation when it is nil, without waiting. It only reads.
func (t *Trainer) Review(ctx context.Context, inv *v1alpha1.TakeCareInvestigation) (*Reviewed, error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, err
	}
	v, err := t.NewView(c)
	if err != nil {
		return nil, err
	}
	if inv == nil {
		d, since, err := t.incident(ctx, v)
		if err != nil {
			return nil, err
		}
		invs, err := v.Investigations(ctx, string(d.Spec.AppNamespace))
		if err != nil {
			return nil, err
		}
		if inv = latest(invs, since); inv == nil {
			return nil, errors.New("no investigation of the incident yet")
		}
		if !ended(inv.Status.Phase) {
			return nil, fmt.Errorf("no review yet: the investigation %s is %s", inv.Name, phaseText(inv.Status.RunStatus))
		}
	}
	return reviewOf(ctx, v, inv)
}

// Maintained is an ended maintenance of the demo Mécano, and its score.
type Maintained struct {
	Maintenance *v1alpha1.TakeCareMaintenance
	Byline      string
	Result      *player.Result
}

// Ended says the maintenance is over.
func (m *Maintained) Ended() bool { return ended(m.Maintenance.Status.Phase) }

// Maintain asks the demo Mécano for a maintenance once approve accepts
// what it spends, or follows the one in flight, which it does not ask
// for, then scores it, as make demo-maintenance does. It returns the
// maintenance with its error once there is one: it stays in the cluster.
func (t *Trainer) Maintain(ctx context.Context, approve func(question string) bool) (*Maintained, error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, err
	}
	v, err := t.NewView(c)
	if err != nil {
		return nil, err
	}
	var m v1alpha1.TakeCareMecano
	if err := v.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: demoMecano}, &m); err != nil {
		return nil, fmt.Errorf("read the demo's Mécano: %w", err)
	}
	s, w, err := player.Builtin(maintenanceScenario)
	if err != nil {
		return nil, err
	}
	name, err := t.launch(ctx, c, RunMaintenance, func() (string, error) {
		var l v1alpha1.TakeCareMaintenanceList
		if err := v.List(ctx, &l, client.InNamespace(Namespace)); err != nil {
			return "", fmt.Errorf("list the maintenances: %w", err)
		}
		return nameOf(newest(l.Items, func(mt *v1alpha1.TakeCareMaintenance) bool {
			return mt.Spec.MecanoRef.Name == demoMecano && !ended(mt.Status.Phase)
		})), nil
	}, func() bool {
		return approve(kubeview.Line(fmt.Sprintf("A maintenance spends your model key: one run of the demo's Mécano at its level, %s, through the training cluster's gateway. Start it?",
			cmp.Or(m.Status.Level, m.Spec.Level))))
	})
	if err != nil {
		return nil, err
	}
	out := &Maintained{Maintenance: &v1alpha1.TakeCareMaintenance{}}
	out.Maintenance.Name = name
	if err := t.awaitMaintenance(ctx, v, out.Maintenance); err != nil {
		return out, err
	}
	out.Byline = v.Byline(ctx, out.Maintenance.Spec.MecanoRef)
	out.Result, err = player.Score(s, w, player.Pass{Diagnosis: player.MaintenanceText(out.Maintenance)})
	return out, err
}

// nameOf is a record's name, empty for none.
func nameOf[T any, P record[T]](p P) string {
	if p == nil {
		return ""
	}
	return p.GetName()
}

// awaitMaintenance follows the maintenance named in mt to its end, then,
// Completed, to its publication, and leaves in mt what it read last.
func (t *Trainer) awaitMaintenance(ctx context.Context, v View, mt *v1alpha1.TakeCareMaintenance) error {
	key := client.ObjectKey{Namespace: Namespace, Name: mt.Name}
	phase := ""
	err := poll(ctx, maintenanceWait, func() (bool, string, error) {
		return t.look(ctx, v, key, mt, "maintenance", &phase, func() v1alpha1.RunStatus { return mt.Status.RunStatus })
	})
	if err != nil {
		return fmt.Errorf("no ended maintenance: %w", err)
	}
	published := func() bool {
		return mt.Status.Phase != v1alpha1.RunCompleted || mt.Spec.Silent || mt.Status.Published != nil
	}
	if published() {
		return nil
	}
	err = poll(ctx, publicationWait, func() (bool, string, error) {
		return published(), "", v.Get(ctx, key, mt)
	})
	if errors.Is(err, context.Canceled) {
		return err
	}
	if err != nil {
		t.linef("not published %s after its end", publicationWait)
	}
	return nil
}

// look reads the run key names into obj and prints its phase when it
// changed; done once it has ended.
func (t *Trainer) look(ctx context.Context, v Reader, key client.ObjectKey, obj client.Object, what string, phase *string,
	status func() v1alpha1.RunStatus) (bool, string, error) {
	if err := v.Get(ctx, key, obj); err != nil {
		return false, "", fmt.Errorf("read the %s %s: %w", what, key.Name, err)
	}
	st := status()
	if p := phaseText(st); p != *phase {
		*phase = p
		t.linef("%s %s: %s", what, key.Name, p)
	}
	return ended(st.Phase), kubeview.Line(fmt.Sprintf("the %s %s is %s", what, key.Name, *phase)), nil
}

// launch returns the run in flight, or the one it creates once approve
// accepted what it spends. It looks again after the answer, which may
// have taken a while, and creates under one lock (runs.lock): neither a
// second run beside one, nor two by two terminals.
func (t *Trainer) launch(ctx context.Context, c *Cluster, run Run, inFlight func() (string, error), approve func() bool) (string, error) {
	name, err := inFlight()
	if err != nil {
		return "", err
	}
	if name == "" {
		if !approve() {
			return "", errors.New("not confirmed: nothing created")
		}
		lock, err := t.lockRuns(ctx)
		if err != nil {
			return "", err
		}
		defer func() { _ = lock.Close() }()
		if name, err = inFlight(); err != nil {
			return "", err
		}
	}
	if name != "" {
		t.linef("%s is in flight already: following it, no other one is created (Ctrl-C to stop)", name)
		return name, nil
	}
	s, err := t.NewStarter(c, run)
	if err != nil {
		return "", err
	}
	if name, err = s.Start(ctx); err != nil {
		return "", err
	}
	t.linef("%s created: following it to its end (Ctrl-C to stop)", name)
	return name, nil
}

// Survey is the demo Intendant's newest survey, whatever its phase, and
// the reader of the ConfigMaps its status names. With start, it is one it
// asks for, once approve accepts what it spends, or the one in flight,
// followed to its end.
func (t *Trainer) Survey(ctx context.Context, start bool, approve func(question string) bool) (*v1alpha1.TakeCareSurvey, Reader, error) {
	c, err := t.Guard(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := t.warnSurvey(ctx, c); err != nil {
		return nil, nil, err
	}
	v, err := t.NewSurveyView(c)
	own := func(s *v1alpha1.TakeCareSurvey) Reader { return ownReader{v, s} }
	if err != nil {
		return nil, nil, err
	}
	find := func(keep func(*v1alpha1.TakeCareSurvey) bool) (*v1alpha1.TakeCareSurvey, error) {
		var l v1alpha1.TakeCareSurveyList
		if err := v.List(ctx, &l, client.InNamespace(Namespace)); err != nil {
			return nil, fmt.Errorf("list the surveys: %w", err)
		}
		return newest(l.Items, func(s *v1alpha1.TakeCareSurvey) bool {
			return s.Spec.IntendantRef.Name == demoIntendant && keep(s)
		}), nil
	}
	if !start {
		s, err := find(func(*v1alpha1.TakeCareSurvey) bool { return true })
		if err == nil && s == nil {
			err = fmt.Errorf("no survey of the demo's Intendant yet: %s asks for one", t.command("survey --new"))
		}
		return s, own(s), err
	}
	name, err := t.launch(ctx, c, RunSurvey, func() (string, error) {
		s, err := find(func(s *v1alpha1.TakeCareSurvey) bool { return !ended(s.Status.Phase) })
		return nameOf(s), err
	}, func() bool {
		return approve("A survey spends your model key: the agent pass of the demo's Intendant, through the training cluster's gateway. Start it?")
	})
	if err != nil {
		return nil, nil, err
	}
	s, phase := &v1alpha1.TakeCareSurvey{}, ""
	err = poll(ctx, surveyWait, func() (bool, string, error) {
		return t.look(ctx, v, client.ObjectKey{Namespace: Namespace, Name: name}, s, "survey", &phase,
			func() v1alpha1.RunStatus { return s.Status.RunStatus })
	})
	if err != nil {
		return nil, nil, fmt.Errorf("no ended survey, %s goes on and %s shows it: %w", name, t.command("survey"), err)
	}
	return s, own(s), nil
}

// ownReader reads for one survey: a ConfigMap that is not that survey's
// own, whatever its status names, is an error.
type ownReader struct {
	Reader
	survey *v1alpha1.TakeCareSurvey
}

func (r ownReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		return r.Reader.Get(ctx, key, obj)
	}
	var got corev1.ConfigMap
	if err := r.Reader.Get(ctx, key, &got); err != nil {
		return err
	}
	if !metav1.IsControlledBy(&got, r.survey) {
		return fmt.Errorf("it does not belong to the survey %s, so it is not shown", r.survey.Name)
	}
	got.DeepCopyInto(cm)
	return nil
}
