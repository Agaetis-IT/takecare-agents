// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/controller/ranger"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

const (
	flagPlant    = "--plant"
	flagHeal     = "--heal"
	flagKeep     = "--keep"
	plantMCP03   = "MCP-03"
	plantService = "training-plant-mcp-03"
	openedPlants = "plants"
	theOne       = "main" // the Ranger's name and the Pisteur's
	enforcing    = "Enforcing"
)

// fakeFlaw is the planted flaw and its three clients. The Pisteur sweeps
// as soon as the flaw is made or deleted.
type fakeFlaw struct {
	flaw          *training.Planted
	made, healed  int
	swept, healer func()
	err, healErr  error
	seeErr        error // of the next read of what is planted
}

func (f *fakeFlaw) Planted(context.Context) (*training.Planted, error) {
	if err := f.seeErr; err != nil {
		f.seeErr = nil
		return nil, err
	}
	return f.flaw, nil
}

func (f *fakeFlaw) Plant(context.Context) (time.Time, error) {
	f.made++
	f.flaw = &training.Planted{Check: plantMCP03, Since: testNow, Namespace: demoApps}
	if f.swept != nil {
		f.swept()
	}
	return testNow, f.err
}

func (f *fakeFlaw) Heal(context.Context) error {
	if f.healErr != nil {
		return f.healErr
	}
	f.healed++
	f.flaw = nil
	return nil
}

const demoApps = "demo-apps"

// guardrailTraining is a recorded training cluster with a Pisteur, a
// Ranger's view and a flaw.
func guardrailTraining(t *testing.T, stdin string, terminal bool, p *v1alpha1.TakeCarePisteur, view training.RangerView, f *fakeFlaw) (*app, func() (string, string)) {
	t.Helper()
	a, out, errOut := recordedTraining(t, stdin, terminal, &fakeWriter{})
	kube := reviewReader(t, p)
	f.swept = func() {
		if f.healer != nil {
			f.healer()
		}
		at := metav1.NewTime(testNow.Add(time.Minute))
		var got v1alpha1.TakeCarePisteur
		if err := kube.Get(t.Context(), client.ObjectKey{Name: theOne}, &got); err != nil {
			t.Fatal(err)
		}
		got.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: at, CompletedAt: &at, Outcome: v1alpha1.SweepCompleted}
		got.Status.Findings = p.Status.Findings
		w := kube.(getter).Reader.(client.Client)
		if err := w.Update(t.Context(), &got); err != nil {
			t.Fatal(err)
		}
	}
	a.now = func() time.Time { return testNow }
	prev := a.trainer
	a.trainer = func(tr *training.Trainer) {
		prev(tr)
		tr.NewRangerView = func(*training.Cluster) (training.RangerView, error) { return view, nil }
		tr.NewPisteurView = func(*training.Cluster) (training.Reader, error) { return kube, nil }
		tr.NewPlants = func(*training.Cluster) (training.Plants, error) { return f, nil }
		tr.NewPlanter = func(*training.Cluster, string) (training.Planter, error) { return f, nil }
		tr.NewHealer = func(*training.Cluster) (training.Healer, error) { return f, nil }
	}
	return a, func() (string, string) { return out.String(), errOut.String() }
}

func demoPisteur() *v1alpha1.TakeCarePisteur {
	p := &v1alpha1.TakeCarePisteur{Name: theOne}
	p.Spec.Scope.Namespaces = []v1alpha1.Namespace{demoApps}
	p.Spec.Schedule = "*/5 * * * *"
	return p
}

func finding(check v1alpha1.PisteurCheck, severity v1alpha1.PisteurSeverity, name string) v1alpha1.PisteurFinding {
	ref := v1alpha1.ObjectReference{Kind: "Service", Namespace: demoApps, Name: name}
	return v1alpha1.PisteurFinding{Check: check, Severity: severity, Object: ref, Remedy: "docs/how-to/pisteur.md#x",
		Evidence: []v1alpha1.FindingEvidence{{Ref: ref, Field: "metadata.labels", Reason: v1alpha1.ReasonNotInConnectors}}}
}

// Spec 13 criterion 41: --plant shows what the sweep gave, then heals: by
// default on a terminal, at an input that ended and without a terminal, not
// with --keep or n. An expected finding the sweep missed is exit 2.
func TestTrainingPlant(t *testing.T) {
	const kept = "the flaw for MCP-03 stays planted in demo-apps: takecare training pisteur --heal deletes it\n"
	const terminal = true
	expected := []v1alpha1.PisteurFinding{finding(v1alpha1.CheckMCP03, v1alpha1.SeverityMedium, plantService)}
	for name, tc := range map[string]struct {
		stdin    string
		terminal bool
		args     []string
		found    []v1alpha1.PisteurFinding
		plantErr error
		code     int
		healed   bool
		out, err string
	}{
		"Enter heals":                {"\n", terminal, nil, expected, nil, ExitOK, true, "expected: MCP-03\nfound: MCP-03\n  MCP-03  Medium  Service demo-apps/training-plant-mcp-03\n", ""},
		"yes heals":                  {"y\n", terminal, nil, expected, nil, ExitOK, true, "Delete the planted flaw now? [Y/n] ", ""},
		"n keeps":                    {"n\n", terminal, nil, expected, nil, ExitOK, false, kept, ""},
		"No keeps":                   {" No \n", terminal, nil, expected, nil, ExitOK, false, kept, ""},
		"an ended input heals":       {"", terminal, nil, expected, nil, ExitOK, true, "[Y/n] \n", ""},
		"no terminal heals":          {"", false, nil, expected, nil, ExitOK, true, "found: MCP-03\n", ""},
		"--yes asks nothing":         {"n\n", terminal, []string{flagYes}, expected, nil, ExitOK, true, "", ""},
		"--keep keeps":               {"", false, []string{flagKeep}, expected, nil, ExitOK, false, kept, ""},
		"a missed finding, healed":   {"", false, nil, nil, nil, ExitError, true, "expected: MCP-03\nfound: none\n", "the sweep missed a finding it should give: MCP-03"},
		"a creation refused, healed": {"", false, nil, expected, errors.New("quota"), ExitError, true, "", "quota"},
	} {
		t.Run(name, func(t *testing.T) {
			p := demoPisteur()
			f := &fakeFlaw{err: tc.plantErr}
			f.healer = func() { p.Status.Findings = tc.found }
			a, text := guardrailTraining(t, tc.stdin, tc.terminal, p, nil, f)
			code := a.run(t.Context(), append([]string{cmdTraining, trainPisteur, flagPlant, plantMCP03}, tc.args...))
			out, errOut := text()
			if code != tc.code || f.made != 1 || (f.healed == 1) != tc.healed {
				t.Errorf("exit %d, made %d, healed %d; stderr %s", code, f.made, f.healed, errOut)
			}
			if !strings.Contains(out, tc.out) || !strings.Contains(errOut, tc.err) || strings.Contains(out, "reminder") {
				t.Errorf("want %q and %q:\n%s\n%s", tc.out, tc.err, out, errOut)
			}
			if asked := strings.Contains(out, "[Y/n]"); asked != (tc.terminal && len(tc.args) == 0) {
				t.Errorf("asked %v:\n%s", asked, out)
			}
		})
	}
	// Ctrl-C while it waits keeps the flaw, and says so.
	f := &fakeFlaw{}
	a, text := guardrailTraining(t, "", false, demoPisteur(), nil, f)
	ctx, cancel := context.WithCancel(t.Context())
	f.healer = cancel
	f.err = context.Canceled
	code := a.run(ctx, []string{cmdTraining, trainPisteur, flagPlant, plantMCP03})
	if out, errOut := text(); code != ExitError || f.healed != 0 || !strings.HasSuffix(out, kept) {
		t.Errorf("Ctrl-C: exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
	}
	// Ctrl-C at the question keeps it too, and is no success.
	f = &fakeFlaw{}
	p := demoPisteur()
	p.Status.Findings = expected
	a, text = guardrailTraining(t, "", terminal, p, nil, f)
	ctx, cancel = context.WithCancel(t.Context())
	a.stdin = interrupting{cancel, t.Context().Done()}
	code = a.run(ctx, []string{cmdTraining, trainPisteur, flagPlant, plantMCP03})
	if out, errOut := text(); code != ExitError || f.healed != 0 || !strings.Contains(errOut, "interrupted: nothing deleted") ||
		!strings.Contains(out, "found: MCP-03\n") || !strings.HasSuffix(out, "[Y/n] \n"+kept) {
		t.Errorf("Ctrl-C at the question: exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
	}
	// What stays is what the cluster has, not what the command made.
	f = &fakeFlaw{}
	f.healer = func() { f.flaw = nil }
	a, text = guardrailTraining(t, "", false, p, nil, f)
	code = a.run(t.Context(), []string{cmdTraining, trainPisteur, flagPlant, plantMCP03, flagKeep})
	if out, errOut := text(); code != ExitOK || strings.Contains(out, "stays planted") || !strings.HasSuffix(out, "no flaw is planted\n") {
		t.Errorf("healed elsewhere: exit %d\n%s\n%s", code, out, errOut)
	}
	// Another command's flaw is there once the sweep ended: the Pisteur
	// missed nothing, and what is planted is left to that command.
	f = &fakeFlaw{}
	p.Status.Findings = nil
	f.healer = func() { f.flaw = &training.Planted{Check: "SUP-01", Since: testNow, Namespace: demoApps} }
	a, text = guardrailTraining(t, "", terminal, p, nil, f)
	code = a.run(t.Context(), []string{cmdTraining, trainPisteur, flagPlant, plantMCP03})
	if out, errOut := text(); code != ExitError || f.healed != 0 || strings.Contains(errOut, "missed") || !strings.Contains(errOut, "the sweep is not judged") ||
		strings.Contains(out, "[Y/n]") || !strings.HasSuffix(out, "the flaw for SUP-01 stays planted in demo-apps: takecare training pisteur --heal deletes it\n") {
		t.Errorf("replaced elsewhere: exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
	}
}

// --plant heals the flaw it planted, never one that another command planted
// in its place: after a wait that failed, and at the question. It says that
// the flaw was replaced, when the sweep gave what it should too.
func TestTrainingPlantHealsItsOwnOnly(t *testing.T) {
	const said = "another command replaced the flaw meanwhile: nothing deleted\n"
	stays := func(check string) string {
		return "the flaw for " + check + " stays planted in demo-apps: takecare training pisteur --heal deletes it\n"
	}
	other := &training.Planted{Check: "SUP-01", Since: testNow, Namespace: demoApps}
	again := &training.Planted{Check: plantMCP03, Since: testNow.Add(time.Second), Namespace: demoApps}
	plant := func(t *testing.T, terminal bool, setup func(*app, *fakeFlaw)) (int, *fakeFlaw, string, string) {
		p := demoPisteur()
		p.Status.Findings = []v1alpha1.PisteurFinding{finding(v1alpha1.CheckMCP03, v1alpha1.SeverityMedium, plantService)}
		f := &fakeFlaw{}
		a, text := guardrailTraining(t, "", terminal, p, nil, f)
		setup(a, f)
		code := a.run(t.Context(), []string{cmdTraining, trainPisteur, flagPlant, plantMCP03})
		out, errOut := text()
		return code, f, out, errOut
	}
	for name, now := range map[string]*training.Planted{"another check's": other, "the same check's": again} {
		// No result, like a sweep that never came: what is planted could not
		// be read after it.
		t.Run("a failed wait, "+name, func(t *testing.T) {
			code, f, out, errOut := plant(t, false, func(_ *app, f *fakeFlaw) {
				f.healer = func() { f.flaw, f.seeErr = now, errors.New("no answer") }
			})
			if code != ExitError || f.healed != 0 || !strings.Contains(errOut, "after the sweep: no answer") || !strings.HasSuffix(out, said+stays(now.Check)) {
				t.Errorf("exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
			}
		})
		t.Run("at the question, "+name, func(t *testing.T) {
			code, f, out, errOut := plant(t, true, func(a *app, f *fakeFlaw) { a.stdin = answering(func() { f.flaw = now }) })
			if code != ExitOK || f.healed != 0 || !strings.HasSuffix(out, "[Y/n] "+said+stays(now.Check)) {
				t.Errorf("exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
			}
		})
		t.Run("the findings all there, "+name, func(t *testing.T) {
			code, f, out, errOut := plant(t, true, func(_ *app, f *fakeFlaw) { f.healer = func() { f.flaw = now } })
			if code != ExitOK || f.healed != 0 || !strings.HasSuffix(out, "another command deleted or replaced the flaw meanwhile\n"+stays(now.Check)) {
				t.Errorf("exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
			}
		})
	}
}

// answering is a terminal where the person types Enter, once it has been
// called.
type answering func()

func (a answering) Read(b []byte) (int, error) {
	a()
	return copy(b, "\n"), nil
}

// interrupting is a terminal where the person types Ctrl-C at the first
// question, and nothing after.
type interrupting struct {
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (i interrupting) Read([]byte) (int, error) {
	i.cancel()
	<-i.done
	return 0, io.EOF
}

// A --plant refused or failed before it planted anything ends with the
// reminder of the flaw that was there.
func TestTrainingPlantRefusedReminds(t *testing.T) {
	const reminder = "reminder: a flaw for MCP-03 is planted in demo-apps, 60m old: takecare training pisteur --heal deletes it\n"
	for name, tc := range map[string]struct {
		check  string
		change func(*v1alpha1.TakeCarePisteur, *fakeFlaw)
		err    string
	}{
		"an unknown check":    {"AGT-01", nil, "one of MCP-01, MCP-03, SUP-01"},
		"a suspended Pisteur": {plantMCP03, func(p *v1alpha1.TakeCarePisteur, _ *fakeFlaw) { p.Spec.Suspend = true }, "suspended: nothing planted"},
		"a failed healing":    {plantMCP03, func(_ *v1alpha1.TakeCarePisteur, f *fakeFlaw) { f.healErr = errors.New("forbidden") }, "forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			p := demoPisteur()
			f := &fakeFlaw{flaw: &training.Planted{Check: plantMCP03, Since: testNow.Add(-time.Hour), Namespace: demoApps}}
			if tc.change != nil {
				tc.change(p, f)
			}
			a, text := guardrailTraining(t, "", false, p, nil, f)
			code := a.run(t.Context(), []string{cmdTraining, trainPisteur, flagPlant, tc.check})
			if out, errOut := text(); code != ExitError || f.made != 0 || out != reminder || !strings.Contains(errOut, tc.err) {
				t.Errorf("exit %d, made %d\n%s\n%s", code, f.made, out, errOut)
			}
		})
	}
}

// pisteur shows the last sweep, the findings with their evidence and the
// blind spots, through the filter, then the reminder; --heal deletes.
func TestTrainingPisteur(t *testing.T) {
	p := demoPisteur()
	f := &fakeFlaw{}
	a, text := guardrailTraining(t, "", false, p, nil, f)
	if code := a.run(t.Context(), []string{cmdTraining, trainPisteur}); code != ExitOK {
		t.Errorf("exit %d", code)
	}
	if out, _ := text(); !strings.HasSuffix(out, "last sweep: none yet\nopen findings and blind spots: not known, no sweep has completed yet\n") {
		t.Errorf("no sweep:\n%s", out)
	}

	at := metav1.NewTime(testNow.Add(-4 * time.Minute))
	p.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: at, CompletedAt: &at, Outcome: v1alpha1.SweepCompleted}
	p.Status.Counts = []v1alpha1.PisteurCount{{Family: v1alpha1.FamilyMCP, Severity: v1alpha1.SeverityHigh, Open: 1}, {Family: v1alpha1.FamilyAgent, Severity: v1alpha1.SeverityHigh, Open: 1}, {Severity: v1alpha1.SeverityLow, Open: 1}}
	hostileOne := finding(v1alpha1.CheckMCP01, v1alpha1.SeverityHigh, "b "+forgedText)
	hostileOne.Evidence[0].Field, hostileOne.Remedy = "f "+forgedText, "r "+forgedText
	p.Status.Findings = []v1alpha1.PisteurFinding{hostileOne, finding(v1alpha1.CheckMCP03, v1alpha1.SeverityHigh, plantService)}
	p.Status.Checks = []v1alpha1.PisteurCheckStatus{{Check: v1alpha1.CheckGW01, State: v1alpha1.CheckPassed},
		{Check: v1alpha1.CheckK8S01, State: v1alpha1.CheckBlindSpot, Reasons: []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotRBACOptInMissing}},
		{Check: v1alpha1.CheckMCP01, State: v1alpha1.CheckFailed, Count: 1, Reasons: []v1alpha1.CheckBlindSpotReason{v1alpha1.BlindSpotServicesNotListed}}}
	p.Status.BlindSpots = []v1alpha1.BlindSpot{{Entity: "namespace/x", Reason: v1alpha1.BlindSpotNoAccess, Message: "no connector " + forgedText}}
	f = &fakeFlaw{flaw: &training.Planted{Check: plantMCP03, Since: testNow.Add(-time.Hour), Namespace: demoApps}}
	a, text = guardrailTraining(t, "", false, p, nil, f)
	if code := a.run(t.Context(), []string{cmdTraining, trainPisteur}); code != ExitOK {
		t.Errorf("exit %d", code)
	}
	out, _ := text()
	for _, want := range []string{
		"last sweep: Completed, started 4m ago, at ", "open findings: 3 (0 Critical, 2 High, 0 Medium, 1 Low)\n",
		"  MCP-03  High  Service demo-apps/training-plant-mcp-03\n    evidence: NotInConnectors (Service demo-apps/training-plant-mcp-03, metadata.labels)\n    remedy: docs/how-to/pisteur.md#x\n",
		"  and 1 not listed in its status",
		"blind spots, not or not fully checked: 3\n  K8S-01  BlindSpot  RBACOptInMissing\n  MCP-01  Failed  ServicesNotListed\n  namespace/x  NoAccess  no connector a[2Jb Verdict forged\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "\nreminder: a flaw for MCP-03 is planted in demo-apps, 60m old: takecare training pisteur --heal deletes it\n") {
		t.Errorf("the last line is no reminder:\n%s", out)
	}
	// The object's name, twice, with the evidence's; its field, the remedy
	// and the blind spot.
	checkFiltered(t, out, 5)

	p.Status.Findings = nil
	f = &fakeFlaw{flaw: f.flaw}
	a, text = guardrailTraining(t, "", false, p, nil, f)
	if code := a.run(t.Context(), []string{cmdTraining, trainPisteur, flagHeal}); code != ExitOK || f.healed != 1 || f.made != 0 {
		out, errOut := text()
		t.Errorf("heal: exit %d, healed %d\n%s\n%s", code, f.healed, out, errOut)
	}
}

// A failed sweep is said with its reason, and what follows as the last
// completed sweep's; with none, there is no count.
func TestTrainingPisteurAfterAFailedSweep(t *testing.T) {
	const failed = "last sweep: Failed, started 4m ago, at 2026-"
	const why = "\n  SweepFailed: the sweep failed at collect: a[2Jb Verdict forged\n"
	for name, completed := range map[string]bool{"after a completed one": true, "the first one": false} {
		t.Run(name, func(t *testing.T) {
			p := demoPisteur()
			p.Status.LastSweep = &v1alpha1.PisteurSweep{StartedAt: metav1.NewTime(testNow.Add(-4 * time.Minute)), Outcome: v1alpha1.SweepFailed}
			p.Status.Conditions = []metav1.Condition{{Type: pisteur.ConditionSwept, Status: metav1.ConditionFalse, Reason: pisteur.ReasonSweepFailed,
				Message: "the sweep failed at collect: " + forgedText}}
			want := why + "open findings and blind spots: not known, no sweep has completed yet\n"
			if completed {
				p.Status.FindingsConfigMap = v1alpha1.PisteurFindingsConfigMap
				p.Status.Counts = []v1alpha1.PisteurCount{{Severity: v1alpha1.SeverityHigh, Open: 1}}
				p.Status.Findings = []v1alpha1.PisteurFinding{finding(v1alpha1.CheckMCP03, v1alpha1.SeverityHigh, plantService)}
				want = why + "what follows is the last completed sweep's, not this one's\nopen findings: 1 (0 Critical, 1 High, 0 Medium, 0 Low)\n  MCP-03  High  "
			}
			a, text := guardrailTraining(t, "", false, p, nil, &fakeFlaw{})
			code := a.run(t.Context(), []string{cmdTraining, trainPisteur})
			out, _ := text()
			if code != ExitOK || !strings.Contains(out, failed) || !strings.Contains(out, want) || strings.Contains(out, "open findings: ") != completed {
				t.Errorf("exit %d, want %q:\n%s", code, want, out)
			}
			checkFiltered(t, out, 1)
		})
	}
}

// The Ranger's view, its answers fixed.
type rangerView struct {
	ranger   *v1alpha1.TakeCareRanger
	incident *metav1.Time
	counts   *training.RangerCounts
	err      error
}

func (v rangerView) Demo(context.Context) (*v1alpha1.TakeCareDemo, error) {
	d := &v1alpha1.TakeCareDemo{CreationTimestamp: metav1.NewTime(testNow.Add(-3 * time.Hour))}
	d.Status.IncidentStartedAt = v.incident
	return d, nil
}

func (v rangerView) Ranger(context.Context) (*v1alpha1.TakeCareRanger, error) { return v.ranger, nil }

func (v rangerView) Counts(context.Context, time.Time) (*training.RangerCounts, error) {
	return v.counts, v.err
}

// Spec 13 criterion 28: the Ranger's Markers, whether they are enforced
// and why, its caps, its patterns by name only, and the three counts, zero
// included; a Prometheus that cannot be read is said, never a zero.
func TestTrainingRanger(t *testing.T) {
	const expression = "ACME-[0-9]+"
	rg := &v1alpha1.TakeCareRanger{Name: theOne}
	rg.Spec.Level = v1alpha1.LevelPractitioner
	rg.Spec.Masking = v1alpha1.Masking{Builtins: []v1alpha1.MaskingBuiltin{"Email"}, Patterns: []v1alpha1.NamedPattern{{Name: "badge", Regex: expression}}}
	rg.Spec.Filtering.Patterns = []v1alpha1.NamedPattern{{Name: "project", Regex: expression}}
	rg.Spec.Caps = v1alpha1.Caps{Gateway: &v1alpha1.Budget{RequestsPerMinute: new(int32(60)), Burst: new(int32(5))},
		Models: []v1alpha1.ModelCap{{Name: "small", TokensPerHour: new(int64(2000000))}}}
	applied := metav1.Condition{Type: enforcing, Status: "True", Reason: enforcing, Message: "applied " + forgedText}
	rg.Status.Conditions = []metav1.Condition{applied, {Type: ranger.ConditionAlertsSource, Status: metav1.ConditionTrue, Reason: ranger.ReasonAlertsRead}}
	rg.Status.Markers = []v1alpha1.Marker{{Name: "masking", Policy: "ranger-guard", Target: "Gateway/agentgateway-proxy", Action: "Mask " + forgedText}}
	zero := map[string]int64{"masked": 0, "rejected": 0, "rate-limited": 0}
	incident := metav1.NewTime(testNow.Add(-10 * time.Minute))
	// source is rg with another AlertsSource condition, none without a
	// status, and counts the demo's Prometheus still gives.
	source := func(status metav1.ConditionStatus, reason, message string) rangerView {
		other := rg.DeepCopy()
		other.Status.Conditions = []metav1.Condition{applied}
		if status != "" {
			other.Status.Conditions = append(other.Status.Conditions, metav1.Condition{Type: ranger.ConditionAlertsSource, Status: status, Reason: reason, Message: message})
		}
		return rangerView{other, &incident, &training.RangerCounts{ByKind: zero}, nil}
	}
	const aCount = "masked: "
	const notRead = "since the incident started, 10m ago: no count: the Ranger does not read the gateway's counters "
	from := testNow.Add(-5 * time.Minute)
	earlier := testNow.Add(-4 * time.Hour)
	for name, tc := range map[string]struct {
		view rangerView
		want []string
		not  string
	}{
		"zero since the incident": {rangerView{rg, &incident, &training.RangerCounts{ByKind: zero}, nil},
			[]string{"since the incident started, 10m ago (read by the Ranger once a minute):\n  masked: 0\n  rejected: 0\n  rate-limited: 0\n"}, "operator's start"},
		"no incident": {rangerView{rg, nil, &training.RangerCounts{ByKind: map[string]int64{"masked": 3}}, nil},
			[]string{"since the demo was created (no incident ran), 3h ago", "  masked: 3\n  rejected: 0\n"}, "unread"},
		"a restarted operator": {rangerView{rg, &incident, &training.RangerCounts{ByKind: zero, From: &from}, nil},
			[]string{"  counted since the operator's start, 5m ago: it started later"}, "no earlier reading"},
		"nothing held": {rangerView{rg, &incident, &training.RangerCounts{ByKind: zero, From: &earlier}, nil},
			[]string{"  counted since the operator's start, 4h ago: Prometheus holds no earlier reading of it\n"}, "it started later"},
		"no Prometheus": {rangerView{rg, &incident, nil, errors.New("connection refused")},
			[]string{"since the incident started, 10m ago: the counts cannot be read: connection refused\n"}, aCount},
		"the Ranger cannot reach Prometheus": {source(metav1.ConditionFalse, ranger.ReasonPrometheusUnreachable, "dial tcp: refused"),
			[]string{notRead + "(PrometheusUnreachable: dial tcp: refused)\n"}, aCount},
		"the platform names no Prometheus": {source(metav1.ConditionFalse, ranger.ReasonPrometheusMissing, "the platform names no Prometheus"),
			[]string{notRead + "(PrometheusNotConfigured: the platform names no Prometheus)\n"}, aCount},
		"a suspended Ranger": {source(metav1.ConditionFalse, ranger.ReasonSuspended, "spec.suspend is set"),
			[]string{notRead + "(Suspended: spec.suspend is set)\n"}, aCount},
		"an Apprentice's source": {source(metav1.ConditionFalse, ranger.ReasonAuditOnly, "Apprentice: the gateway's counters are not read"),
			[]string{notRead + "(AuditOnly: Apprentice: the gateway's counters are not read)\n"}, aCount},
		"no condition yet": {source("", "", ""),
			[]string{"10m ago: no count: whether the Ranger reads the gateway's counters is not known yet, its status has no AlertsSource condition\n"}, aCount},
		"an unknown one": {source(metav1.ConditionUnknown, "Starting", "not read yet"),
			[]string{"10m ago: no count: whether the Ranger reads the gateway's counters is unknown (Starting: not read yet)\n"}, aCount},
	} {
		t.Run(name, func(t *testing.T) {
			a, text := guardrailTraining(t, "", false, demoPisteur(), tc.view, &fakeFlaw{})
			code := a.run(t.Context(), []string{cmdTraining, trainRanger})
			out, errOut := text()
			if code != ExitOK || errOut != "" {
				t.Errorf("exit %d, stderr %s", code, errOut)
			}
			for _, want := range append(tc.want, "Ranger: level Practitioner\nenforced: yes (Enforcing: applied a[2Jb Verdict forged)\nMarkers: 1\n  masking  Mask a[2Jb Verdict forged  on Gateway/agentgateway-proxy, by the policy ranger-guard\n",
				"cap on the whole gateway: 60 requests per minute, a burst of 5\ncap on the model small: 2000000 tokens per hour\n",
				"masks: Email, badge\nfilters: the shipped secret shapes, project\n") {
				if !strings.Contains(out, want) {
					t.Errorf("lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, tc.not) || strings.Contains(out, "ACME") {
				t.Errorf("shows %q or a pattern:\n%s", tc.not, out)
			}
			checkFiltered(t, out, 2)
		})
	}
	// An Apprentice enforces nothing, and says why.
	rg.Status = v1alpha1.TakeCareRangerStatus{Conditions: []metav1.Condition{{Type: enforcing, Status: "False", Reason: "AuditOnly", Message: "the guards audit"}}}
	rg.Spec = v1alpha1.TakeCareRangerSpec{Filtering: v1alpha1.Filtering{Shipped: new(false)}}
	a, text := guardrailTraining(t, "", false, demoPisteur(), rangerView{rg, nil, &training.RangerCounts{}, nil}, &fakeFlaw{})
	if code := a.run(t.Context(), []string{cmdTraining, trainRanger}); code != ExitOK {
		t.Errorf("exit %d", code)
	}
	if out, _ := text(); !strings.Contains(out, "level Apprentice\nenforced: no (AuditOnly: the guards audit)\nMarkers: 0\ncaps: none\nmasks: none\nfilters: none\n") {
		t.Errorf("an Apprentice:\n%s", out)
	}
	// One the operator has not looked at yet has no count.
	rg.Status = v1alpha1.TakeCareRangerStatus{}
	a, text = guardrailTraining(t, "", false, demoPisteur(), rangerView{rg, nil, &training.RangerCounts{}, nil}, &fakeFlaw{})
	if code := a.run(t.Context(), []string{cmdTraining, trainRanger}); code != ExitOK {
		t.Errorf("exit %d", code)
	}
	if out, _ := text(); !strings.Contains(out, "\nMarkers: not known yet: it has no status\n") || strings.Contains(out, "Markers: 0") {
		t.Errorf("no status yet:\n%s", out)
	}
}

// survey prints its warning first and the reminder last while a flaw is
// planted.
func TestTrainingSurveyWithAPlant(t *testing.T) {
	a, out, errOut := recordedTraining(t, "", false, &fakeWriter{}, surveyObjects(v1alpha1.RunCompleted, true)...)
	prev := a.trainer
	a.trainer = func(tr *training.Trainer) {
		prev(tr)
		tr.NewPlants = func(*training.Cluster) (training.Plants, error) {
			return &fakeFlaw{flaw: &training.Planted{Check: plantMCP03, Since: testNow, Namespace: demoApps}}, nil
		}
	}
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey}); code != ExitOK {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if !strings.HasPrefix(lines[0], "warning: a flaw is planted for MCP-03") || !strings.HasPrefix(lines[1], "survey ") || !strings.HasPrefix(lines[len(lines)-1], "reminder: a flaw for MCP-03") {
		t.Errorf("out:\n%s", out)
	}
}
