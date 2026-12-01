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
	"unicode"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/demo/corpus"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/player"
)

// Playing the demo's scenarios on the training cluster (spec 13 §13.3):
// incident writes the demo's scenario and incident annotation through
// Ground, follow only reads through View, and verdict reads through View
// and creates the person's TakeCareVerdict through VerdictWriter. Each
// opens the recorded cluster's own kubeconfig, once the cluster is proven
// the one the command created.

// View is what follow and verdict read in the training cluster. kubeView
// is the real one: its transport lets reads only through.
type View interface {
	// Demo is the TakeCareDemo.
	Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error)
	// Investigations are the investigations of the alerts of appNamespace.
	Investigations(ctx context.Context, appNamespace string) ([]v1alpha1.TakeCareInvestigation, error)
	// Byline is how the role signs: "nickname · Kind/name" with a nickname.
	Byline(ctx context.Context, ref v1alpha1.RoleRef) string
	// Posts are the messages the report server wrote to its log since a
	// time, in the demo, where it publishes to its log.
	Posts(ctx context.Context, since time.Time) ([]Post, error)
}

// Post is a message the report server wrote to its log.
type Post struct {
	Destination, Text string
}

// VerdictWriter creates the person's verdict with their own identity: the
// write client of internal/kubeact.
type VerdictWriter interface {
	CreateVerdict(ctx context.Context, v kubeact.Verdict) (*v1alpha1.TakeCareVerdict, error)
}

// The waits of the play commands.
const (
	// incidentWait is how long the demo may take to put its fault in
	// place, as make demo-incident waits.
	incidentWait = 3 * time.Minute
	// diagnosisWait is how long verdict waits for an ended
	// investigation, as make demo-verdict does.
	diagnosisWait = 10 * time.Minute
	// publicationWait is how long follow waits for the publication after
	// the end: the operator reads the usage one scrape wait (30 s by
	// default) after the end, then publishes.
	publicationWait = 2 * time.Minute
)

// ours refuses a cluster the command did not create and record, or whose
// nodes do not all carry the record's token.
func (t *Trainer) ours(ctx context.Context) error {
	rec, err := t.loadRecord()
	if err != nil {
		return t.notOurs(err)
	}
	n, _, err := t.owned(ctx, rec)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("the training cluster %s is recorded but has no node: takecare training down, then up", t.Name)
	}
	return nil
}

// Scenarios are the scenarios incident can switch to: the values of
// TakeCareDemo.spec.scenario (spec 14 §3.1).
func Scenarios() []string { return slices.Clone(corpus.Scenarios) }

// Incident switches the demo to scenario when it is set and is not the
// one in place (the scenery reset first, as make demo-scenario does),
// starts its incident as make demo-incident does, and prints when its
// alerts are expected.
func (t *Trainer) Incident(ctx context.Context, scenario string) error {
	if scenario != "" && !slices.Contains(corpus.Scenarios, scenario) {
		return fmt.Errorf("--scenario %q: one of %s", scenario, strings.Join(corpus.Scenarios, ", "))
	}
	if err := t.ours(ctx); err != nil {
		return err
	}
	g, err := t.NewGround(t.Kubeconfig())
	if err != nil {
		return err
	}
	d, err := g.Demo(ctx)
	if err != nil {
		return err
	}
	if scenario != "" && scenario != d.Spec.Scenario {
		_, _ = fmt.Fprintf(t.Out, "switching the demo from %s to %s: the scenery is reset first\n", d.Spec.Scenario, scenario)
		if err := g.SwitchScenario(ctx, scenario); err != nil {
			return err
		}
		if err := g.Reset(ctx, t.Now(), incidentWait); err != nil {
			return err
		}
		if d, err = g.Demo(ctx); err != nil {
			return err
		}
	}
	// As make demo-incident: an incident starts on a Ready demo only. A
	// second one would restart the window while the first investigation
	// stays, and the Doc's cooldown would leave it without its own.
	switch d.Status.Phase {
	case v1alpha1.DemoReady:
	case v1alpha1.DemoIncidentInProgress, v1alpha1.DemoResetting:
		return fmt.Errorf("the demo is %s: takecare training reset first", d.Status.Phase)
	default:
		return fmt.Errorf("the demo is not Ready (phase %q): takecare training up", d.Status.Phase)
	}
	scenario = cmp.Or(scenario, d.Spec.Scenario)
	_, _ = fmt.Fprintf(t.Out, "starting the incident of %s: waiting for its fault to be in place\n", scenario)
	d, err = g.StartIncident(ctx, t.Now(), incidentWait)
	if err != nil {
		return err
	}
	w := d.Status.ExpectedAlertWindow
	_, _ = fmt.Fprintf(t.Out, "%s expected between %s and %s (UTC)\n"+
		"  takecare training follow    shows the alert, the investigation, its diagnosis and its publication\n"+
		"  takecare training verdict   scores the diagnosis and records your verdict\n",
		alertsOf(scenario), w.From.UTC().Format(time.TimeOnly), w.To.UTC().Format(time.TimeOnly))
	return nil
}

// alertsOf names the alerts the scenario's file expects.
func alertsOf(id string) string {
	s, _, err := player.Builtin(id)
	if err != nil || len(s.Fault.Signals.Alerts) == 0 {
		return "the alert"
	}
	return strings.Join(s.Fault.Signals.Alerts, " or ")
}

// incident reads the demo and the time its incident started.
func incident(ctx context.Context, v View) (*v1alpha1.TakeCareDemo, time.Time, error) {
	d, err := v.Demo(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	if d.Status.IncidentStartedAt == nil {
		return nil, time.Time{}, errors.New("no incident in progress: takecare training incident starts one")
	}
	return d, d.Status.IncidentStartedAt.Time, nil
}

// latest is the newest investigation created since the incident started,
// nil when there is none yet.
func latest(invs []v1alpha1.TakeCareInvestigation, since time.Time) *v1alpha1.TakeCareInvestigation {
	var out *v1alpha1.TakeCareInvestigation
	for i := range invs {
		c := invs[i].CreationTimestamp.Time
		if c.Before(since.Truncate(time.Second)) {
			continue
		}
		if out == nil || c.After(out.CreationTimestamp.Time) {
			out = &invs[i]
		}
	}
	return out
}

// ended says a run is over.
func ended(p v1alpha1.RunPhase) bool {
	return p == v1alpha1.PhaseCompleted || p == v1alpha1.PhaseFailed || p == v1alpha1.PhaseTimedOut || p == v1alpha1.PhaseDropped
}

// Follow shows, as they happen, the alert, the investigation's phase, the
// Doc's diagnosis and its publication, until the investigation has ended
// and is published (or publicationWait has passed), or ctx ends. It only
// reads.
func (t *Trainer) Follow(ctx context.Context) error {
	if err := t.ours(ctx); err != nil {
		return err
	}
	v, err := t.NewView(t.Kubeconfig())
	if err != nil {
		return err
	}
	d, since, err := incident(ctx, v)
	if err != nil {
		return err
	}
	if w := d.Status.ExpectedAlertWindow; w != nil {
		_, _ = fmt.Fprintf(t.Out, "incident of %s started at %s: %s expected between %s and %s (UTC) (Ctrl-C to stop)\n",
			d.Spec.Scenario, since.UTC().Format(time.TimeOnly), alertsOf(d.Spec.Scenario),
			w.From.UTC().Format(time.TimeOnly), w.To.UTC().Format(time.TimeOnly))
	}
	f := &follower{t: t, v: v, since: since}
	for {
		done, err := f.step(ctx, string(d.Spec.AppNamespace))
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

// follower prints what changed since its last look.
type follower struct {
	t     *Trainer
	v     View
	since time.Time

	name, phase string
	diagnosis   bool
	published   bool
	endedAt     time.Time
}

func (f *follower) printf(format string, a ...any) {
	_, _ = fmt.Fprintf(f.t.Out, format, a...)
}

// step reads the investigation once and prints its changes; done once it
// has ended and is published, or publicationWait after its end.
func (f *follower) step(ctx context.Context, appNamespace string) (bool, error) {
	invs, err := f.v.Investigations(ctx, appNamespace)
	if err != nil {
		return false, err
	}
	inv := latest(invs, f.since)
	if inv == nil {
		return false, nil
	}
	if inv.Name != f.name {
		f.name, f.phase, f.diagnosis, f.published, f.endedAt = inv.Name, "", false, false, time.Time{}
		a := inv.Spec.Alert
		f.printf("alert %s on %s, fired at %s: investigation %s by %s\n", printable(a.Name), printable(cmp.Or(a.Service, a.Workload, a.Namespace)),
			a.FiredAt.UTC().Format(time.TimeOnly), inv.Name, printable(f.v.Byline(ctx, inv.Spec.RoleRef)))
	}
	st := inv.Status
	if p := string(st.Phase) + reasonText(st.Reason); st.Phase != "" && p != f.phase {
		f.phase = p
		f.printf("phase: %s\n", p)
	}
	if st.Diagnosis != "" && !f.diagnosis {
		f.diagnosis = true
		f.printf("\ndiagnosis%s:\n%s\n\n", confidenceText(st.Confidence), printable(st.Diagnosis))
	}
	if !ended(st.Phase) {
		return false, nil
	}
	if f.endedAt.IsZero() {
		f.endedAt = f.t.Now()
	}
	if st.Published != nil && !f.published {
		f.published = true
		if !st.Published.OK {
			f.printf("not published (%s %s): %s\n", printable(st.Published.Connector), printable(st.Published.Destination), printable(st.Published.Reason))
		} else {
			f.printf("published by %s to %s\n", printable(st.Published.Connector), printable(st.Published.Destination))
			posts, err := f.v.Posts(ctx, f.since)
			if err != nil {
				f.printf("the report server's log cannot be read: %v\n", err)
			}
			for _, p := range posts {
				f.printf("report log, to %s:\n%s\n", printable(p.Destination), printable(p.Text))
			}
		}
	}
	switch {
	case f.published:
	case inv.Spec.Silent:
		f.printf("silent: never published\n")
	case f.t.Now().Sub(f.endedAt) < publicationWait:
		return false, nil
	default:
		f.printf("not published %s after its end\n", publicationWait)
	}
	f.printf("the investigation %s has ended: takecare training verdict scores it and records your verdict\n", f.name)
	return true, nil
}

func reasonText(reason string) string {
	if reason == "" {
		return ""
	}
	return " (" + printable(reason) + ")"
}

func confidenceText(c v1alpha1.Confidence) string {
	if c == "" {
		return ""
	}
	return ", confidence " + printable(string(c))
}

// printable drops the control characters of a text the cluster holds but
// line breaks and tabs: model text never reaches the terminal raw, as the
// takecare command's other screens print it.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// Scored is the investigation a verdict is given on, and its score
// against the scenario's file.
type Scored struct {
	Investigation *v1alpha1.TakeCareInvestigation
	Byline        string
	Result        *player.Result
}

// Score waits for the newest investigation of the incident to end, then
// scores its diagnosis against the demo scenario's file embedded in the
// binary, as make demo-verdict prints it. It only reads.
func (t *Trainer) Score(ctx context.Context) (*Scored, error) {
	if err := t.ours(ctx); err != nil {
		return nil, err
	}
	v, err := t.NewView(t.Kubeconfig())
	if err != nil {
		return nil, err
	}
	d, since, err := incident(ctx, v)
	if err != nil {
		return nil, err
	}
	s, w, err := player.Builtin(d.Spec.Scenario)
	if err != nil {
		return nil, err
	}
	var inv *v1alpha1.TakeCareInvestigation
	waiting := false
	err = poll(ctx, diagnosisWait, func() (bool, string, error) {
		invs, err := v.Investigations(ctx, string(d.Spec.AppNamespace))
		if err != nil {
			return false, "", err
		}
		inv = latest(invs, since)
		if inv != nil && ended(inv.Status.Phase) {
			return true, "", nil
		}
		if !waiting {
			waiting = true
			_, _ = fmt.Fprintln(t.Out, "waiting for the investigation of the incident to end (Ctrl-C to stop)")
		}
		if inv == nil {
			return false, "no investigation of the incident yet", nil
		}
		return false, "the investigation " + inv.Name + " is " + cmp.Or(string(inv.Status.Phase), "not started"), nil
	})
	if err != nil {
		return nil, fmt.Errorf("no ended investigation: %w", err)
	}
	r, err := player.Score(s, w, player.Pass{Diagnosis: inv.Status.Diagnosis})
	if err != nil {
		return nil, err
	}
	return &Scored{Investigation: inv, Byline: v.Byline(ctx, inv.Spec.RoleRef), Result: r}, nil
}

// RecordVerdict creates the person's verdict on the investigation, in the
// training cluster, with the identity of its kubeconfig; the admission
// policy checks the actor (ADR 0023).
func (t *Trainer) RecordVerdict(ctx context.Context, investigation string, value v1alpha1.VerdictValue, note string) (*v1alpha1.TakeCareVerdict, error) {
	if err := t.ours(ctx); err != nil {
		return nil, err
	}
	w, err := t.NewWriter(t.Kubeconfig())
	if err != nil {
		return nil, err
	}
	return w.CreateVerdict(ctx, kubeact.Verdict{
		Namespace: Namespace, Value: value, Note: note,
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: investigation},
	})
}
