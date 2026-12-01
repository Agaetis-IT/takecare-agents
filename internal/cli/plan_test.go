// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
)

const (
	maintName     = "mecano-weekly-1"
	mecanoName    = "mecano"
	mecanoNick    = "Gus"
	stepPostgres  = "upgrade-postgres"
	stepIngress   = "migrate-ingress"
	findingEOL    = "EndOfSupport/postgres"
	findingAPI    = "RemovedAPI/networking.k8s.io/v1beta1/Ingress"
	findingBehind = "Behind/redis"
	flagMaint     = "--maintenance"
	flagVerdict   = "--verdict"
	flagSurvey    = "--survey"
	valPartly     = "partly"
	prURL         = "https://github.com/acme/platform/pull/42"
	blindRef      = "connector/copy"
)

// maintenance is a Practitioner maintenance with a plan of two steps,
// three findings in no order of severity, a pull request and a blind spot.
func maintenance(phase v1alpha1.RunPhase) *v1alpha1.TakeCareMaintenance {
	return &v1alpha1.TakeCareMaintenance{ObjectMeta: meta(maintName, testNS, 0),
		Spec: v1alpha1.TakeCareMaintenanceSpec{MecanoRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareMecano, Name: mecanoName},
			Trigger: v1alpha1.MaintenanceTriggerSchedule, Level: v1alpha1.LevelPractitioner},
		Status: v1alpha1.TakeCareMaintenanceStatus{RunStatus: v1alpha1.RunStatus{Phase: phase},
			Findings: []v1alpha1.MaintenanceFinding{
				{ID: findingBehind, Kind: v1alpha1.FindingBehind, Component: "redis", Severity: v1alpha1.SeverityLater, Text: "redis 7.2 runs, 7.4 is out"},
				{ID: findingEOL, Kind: v1alpha1.FindingEndOfSupport, Component: "postgres", Severity: v1alpha1.SeverityNow,
					Text: "postgres 13 is past its end of support\x1b[2J", Evidence: []v1alpha1.Evidence{{Tool: "releases/end_of_support", Record: "postgres"}}},
				{ID: findingAPI, Kind: v1alpha1.FindingRemovedAPI, Severity: v1alpha1.SeveritySoon, Text: "an Ingress on networking.k8s.io/v1beta1"},
			},
			FindingsOmitted: 2,
			Plan: &v1alpha1.MaintenancePlan{Tested: v1alpha1.PlanNotTested,
				Steps: []v1alpha1.PlanStep{
					{ID: stepPostgres, Text: "Upgrade postgres to 16 in values-prod.yaml", Findings: []string{findingEOL}, Class: v1alpha1.ActionDisruptive},
					{ID: stepIngress, Text: "Move the Ingress to networking.k8s.io/v1", Findings: []string{findingAPI}, Class: v1alpha1.ActionReversible},
				},
				PullRequests: []v1alpha1.PullRequestRef{{Repository: "acme/platform", URL: prURL, Branch: "takecare/mecano/" + maintName}}},
			BlindSpots: []v1alpha1.NotSeen{{Ref: blindRef, Reason: "no copy connector bound"}},
		}}
}

// fakeWriter records the verdicts it is asked to create.
type fakeWriter struct {
	made     bool
	verdicts []kubeact.Verdict
	err      error
}

func (f *fakeWriter) CreateVerdict(_ context.Context, v kubeact.Verdict) (*v1alpha1.TakeCareVerdict, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.verdicts = append(f.verdicts, v)
	return &v1alpha1.TakeCareVerdict{ObjectMeta: meta("verdict-"+v.Target.Name+"-x7k2p", v.Namespace, 0),
		Spec: v1alpha1.TakeCareVerdictSpec{TargetRef: v.Target, Value: v.Value, Items: v.Items, Note: v.Note, Actor: person}}, nil
}

// runPlanWith runs review --maintenance on m with args, stdin as the
// person's answers when it is not empty.
func runPlanWith(t *testing.T, m *v1alpha1.TakeCareMaintenance, w *fakeWriter, stdin string, args ...string) reviewRun {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(stdin), stdout: &out, stderr: &errOut, terminal: stdin != "", now: func() time.Time { return testNow }}
	var o reviewOpts
	fs := a.newFlags(cmdReview)
	o.flags(fs)
	if code := a.parse(fs, &o.common, append([]string{flagMaint, maintName}, args...)); code >= 0 {
		t.Fatalf("parse %v: exit %d: %s", args, code, errOut.String())
	}
	if err := planFlagsAlone(&o); err != nil {
		t.Fatalf("flags %v: %v", args, err)
	}
	mecano := &v1alpha1.TakeCareMecano{ObjectMeta: meta(mecanoName, testNS, 0)}
	mecano.Spec.DisplayName = mecanoNick
	r := reviewReader(t, m, mecano)
	code := a.runPlanReview(t.Context(), r, func() (verdictCreator, error) { w.made = true; return w, nil }, &o)
	return reviewRun{code, out.String(), errOut.String()}
}

// ADR 0023, lot M4: the show alone is read-only, and readable: findings
// Now first, the plan's steps with their class, NOT TESTED in plain
// words, the pull requests and the blind spots; no control character
// from the model reaches the terminal.
func TestPlanShow(t *testing.T) {
	w := &fakeWriter{}
	run := runPlanWith(t, maintenance(v1alpha1.RunCompleted), w, "")
	if run.code != ExitOK {
		t.Fatalf("exit %d, stderr %s", run.code, run.stderr)
	}
	if w.made {
		t.Error("the show made the write client")
	}
	for _, want := range []string{
		"Maintenance " + maintName + " by " + mecanoNick + " · TakeCareMecano/" + mecanoName + ", Schedule, Practitioner: Completed",
		"Findings (3, 2 more not kept):",
		"evidence: releases/end_of_support: postgres",
		"Plan, NOT TESTED on a copy:",
		"1. " + stepPostgres + "  [disruptive]",
		"answers: " + findingEOL,
		"2. " + stepIngress + "  [reversible]",
		"acme/platform  " + prURL,
		blindRef + ": no copy connector bound",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, run.stdout)
		}
	}
	now, soon, later := strings.Index(run.stdout, findingEOL), strings.Index(run.stdout, findingAPI), strings.Index(run.stdout, findingBehind)
	if now >= soon || soon >= later {
		t.Errorf("findings not in severity order (Now %d, Soon %d, Later %d)", now, soon, later)
	}
	if strings.ContainsRune(run.stdout, 0x1b) {
		t.Error("a control character reached the terminal")
	}
}

func TestPlanShowJSON(t *testing.T) {
	run := runPlanWith(t, maintenance(v1alpha1.RunCompleted), &fakeWriter{}, "", flagOutput, outputJSON)
	if run.code != ExitOK {
		t.Fatalf("exit %d, stderr %s", run.code, run.stderr)
	}
	var res PlanReview
	if err := json.Unmarshal([]byte(run.stdout), &res); err != nil {
		t.Fatalf("%v: %s", err, run.stdout)
	}
	if res.SchemaVersion != planSchemaVersion || res.Verdict != nil || res.Plan == nil || len(res.Plan.Steps) != 2 ||
		res.Findings[0].ID != findingEOL || len(res.BlindSpots) != 1 {
		t.Errorf("result = %+v", res)
	}
}

// A maintenance at Apprentice has no plan: it says so, and a step's
// verdict is refused; a verdict on its findings is not.
func TestPlanNone(t *testing.T) {
	m := maintenance(v1alpha1.RunCompleted)
	m.Status.Plan = nil
	w := &fakeWriter{}
	run := runPlanWith(t, m, w, "", flagItem, stepPostgres+"=right", flagVerdict, valRight)
	if run.code != ExitError || !strings.Contains(run.stderr, "the plan has no step") || len(w.verdicts) > 0 {
		t.Errorf("an item without a plan: exit %d, stderr %q, verdicts %v", run.code, run.stderr, w.verdicts)
	}
	run = runPlanWith(t, m, w, "", flagVerdict, valRight)
	if run.code != ExitOK || !strings.Contains(run.stdout, "No plan: a plan comes at Practitioner only") || len(w.verdicts) != 1 {
		t.Errorf("a verdict without a plan: exit %d, stdout %q, stderr %q", run.code, run.stdout, run.stderr)
	}
}

// The verdict from flags: one TakeCareVerdict on the maintenance, its
// items the steps judged, the note kept; the actor is the writer's.
func TestPlanVerdictFromFlags(t *testing.T) {
	w := &fakeWriter{}
	run := runPlanWith(t, maintenance(v1alpha1.RunCompleted), w, "", flagVerdict, valPartly,
		flagItem, stepPostgres+"=wrong", flagItem, stepIngress+"=r", flagNote, "postgres 16 needs a dump first", flagOutput, outputJSON)
	if run.code != ExitOK {
		t.Fatalf("exit %d, stderr %s", run.code, run.stderr)
	}
	want := []kubeact.Verdict{{Namespace: testNS, Value: v1alpha1.VerdictPartly, Note: "postgres 16 needs a dump first",
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnMaintenance, Name: maintName},
		Items:  []v1alpha1.VerdictItem{{ID: stepPostgres, Value: v1alpha1.VerdictWrong}, {ID: stepIngress, Value: v1alpha1.VerdictRight}}}}
	if d := cmp.Diff(want, w.verdicts); d != "" {
		t.Errorf("verdicts (-want +got):\n%s", d)
	}
	var res PlanReview
	if err := json.Unmarshal([]byte(run.stdout), &res); err != nil {
		t.Fatalf("%v: %s", err, run.stdout)
	}
	if res.Verdict == nil || res.Verdict.Actor != person || res.Verdict.Value != string(v1alpha1.VerdictPartly) || len(res.Verdict.Items) != 2 {
		t.Errorf("verdict = %+v", res.Verdict)
	}
}

// Refusals before any write: an unknown step, an item without the plan's
// verdict, a run not ended, a credential in the note, the API's refusal.
func TestPlanRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		phase v1alpha1.RunPhase
		args  []string
		err   error
		want  string
	}{
		{"unknown step", v1alpha1.RunCompleted, []string{flagVerdict, valRight, flagItem, "nope=right"}, nil, `the plan has no step "nope"`},
		{"item alone", v1alpha1.RunCompleted, []string{flagItem, stepPostgres + "=right"}, nil, "--item needs --verdict"},
		{"note alone", v1alpha1.RunCompleted, []string{flagNote, "the plan reads well"}, nil, "--note needs --verdict"},
		{"note alone, json", v1alpha1.RunCompleted, []string{flagNote, "the plan reads well", outputFlag, outputJSON}, nil, "--note needs --verdict"},
		{"running", v1alpha1.RunRunning, []string{flagVerdict, valRight}, nil, "is Running, not ended"},
		{"not started", "", []string{flagVerdict, valRight}, nil, "is not started, not ended"},
		{"credential note", v1alpha1.RunCompleted, []string{flagVerdict, valRight, flagNote, "key AKIA" + "ABCDEFGHIJKLMNOP"}, nil, "looks like a credential"},
		{"bad value", v1alpha1.RunCompleted, []string{flagVerdict, "maybe"}, nil, "right, partly or wrong"},
		{"API refusal", v1alpha1.RunCompleted, []string{flagVerdict, valRight}, errors.New("forbidden by the API"), "forbidden by the API"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeWriter{err: tc.err}
			run := runPlanWith(t, maintenance(tc.phase), w, "", tc.args...)
			if run.code != ExitError || !strings.Contains(run.stderr, tc.want) || len(w.verdicts) > 0 {
				t.Errorf("exit %d, stderr %q, verdicts %v; want 2 with %q", run.code, run.stderr, w.verdicts, tc.want)
			}
			if tc.err == nil && w.made {
				t.Error("the write client was made for a refused verdict")
			}
		})
	}
}

// On a terminal, it asks each step, which may be skipped, then the plan;
// q stops with nothing written.
func TestPlanAsk(t *testing.T) {
	w := &fakeWriter{}
	run := runPlanWith(t, maintenance(v1alpha1.RunCompleted), w, "x\nw\ns\np\n")
	if run.code != ExitOK {
		t.Fatalf("exit %d, stderr %s", run.code, run.stderr)
	}
	want := []kubeact.Verdict{{Namespace: testNS, Value: v1alpha1.VerdictPartly,
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnMaintenance, Name: maintName},
		Items:  []v1alpha1.VerdictItem{{ID: stepPostgres, Value: v1alpha1.VerdictWrong}}}}
	if d := cmp.Diff(want, w.verdicts); d != "" {
		t.Errorf("verdicts (-want +got):\n%s", d)
	}
	if !strings.Contains(run.stdout, "1 step(s) judged, as "+person) {
		t.Errorf("stdout = %s", run.stdout)
	}

	w = &fakeWriter{}
	run = runPlanWith(t, maintenance(v1alpha1.RunCompleted), w, "r\nr\nq\n")
	if run.code != ExitError || !strings.Contains(run.stderr, "nothing written") || w.made {
		t.Errorf("q: exit %d, stderr %q, writer made %t", run.code, run.stderr, w.made)
	}
	// A run not ended: shown, and nothing asked.
	run = runPlanWith(t, maintenance(v1alpha1.RunRunning), &fakeWriter{}, "r\n")
	if run.code != ExitError || !strings.Contains(run.stdout, "Plan, NOT TESTED") || strings.Contains(run.stdout, "Your verdict") {
		t.Errorf("running: exit %d, stdout %q", run.code, run.stdout)
	}
}

func TestPlanFlagsAlone(t *testing.T) {
	for _, tc := range []struct {
		args []string
		bad  bool
	}{
		{[]string{flagMaint, maintName, flagVerdict, valRight}, false},
		{[]string{flagSurvey, surveyName}, false},
		{[]string{flagMaint, maintName, flagSurvey, surveyName}, true},
		{[]string{flagMaint, maintName, flagNoCommit}, true},
		{[]string{flagVerdict, valRight}, true},
		{[]string{flagItem, stepPostgres + "=right"}, true},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var o reviewOpts
			fs := (&app{stderr: &bytes.Buffer{}}).newFlags(cmdReview)
			o.flags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if err := planFlagsAlone(&o); (err != nil) != tc.bad {
				t.Errorf("err = %v, want bad %t", err, tc.bad)
			}
		})
	}
}

// A plan tested on a copy names the copy's evidence.
func TestPlanOnCopy(t *testing.T) {
	m := maintenance(v1alpha1.RunCompleted)
	m.Status.Plan.Tested = v1alpha1.PlanOnCopy
	m.Status.Plan.Evidence = []v1alpha1.Evidence{{Tool: "copy/get_deployment", Record: "staging/postgres"}}
	run := runPlanWith(t, m, &fakeWriter{}, "")
	if run.code != ExitOK || !strings.Contains(run.stdout, "Plan, tested on a copy:\n  evidence: copy/get_deployment: staging/postgres\n") ||
		strings.Contains(run.stdout, "NOT TESTED") {
		t.Errorf("exit %d, stdout %s", run.code, run.stdout)
	}
}
