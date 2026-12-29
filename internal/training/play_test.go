// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/player"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// fakeView serves the demo, then each call of Investigations the next
// step of steps (the last one again once they are all served).
type fakeView struct {
	*fakeKube
	demo   v1alpha1.TakeCareDemo
	steps  [][]v1alpha1.TakeCareInvestigation
	posts  []Post
	byline string
	reads  int
	ns     []string
}

func (v *fakeView) Demo(context.Context) (*v1alpha1.TakeCareDemo, error) {
	d := v.demo
	return &d, nil
}

func (v *fakeView) Investigations(_ context.Context, appNamespace string) ([]v1alpha1.TakeCareInvestigation, error) {
	v.ns = append(v.ns, appNamespace)
	if len(v.steps) == 0 {
		return nil, nil
	}
	i := min(v.reads, len(v.steps)-1)
	v.reads++
	return v.steps[i], nil
}

func (v *fakeView) Byline(_ context.Context, ref v1alpha1.RoleRef) string {
	return v1alpha1.DisplayName(v.byline).Byline(ref.Kind + "/" + ref.Name)
}

func (v *fakeView) Posts(context.Context, time.Time) ([]Post, error) { return v.posts, nil }

// fakeWriter records the verdicts it is asked to create.
type fakeWriter struct {
	verdicts []kubeact.Verdict
}

func (w *fakeWriter) CreateVerdict(_ context.Context, v kubeact.Verdict) (*v1alpha1.TakeCareVerdict, error) {
	w.verdicts = append(w.verdicts, v)
	return &v1alpha1.TakeCareVerdict{Name: "verdict-" + v.Target.Name + "-x1", Namespace: v.Namespace,
		Spec: v1alpha1.TakeCareVerdictSpec{TargetRef: v.Target, Value: v.Value, Note: v.Note, Actor: "k3d-admin"}}, nil
}

// Names the tests repeat.
const (
	testAppNS     = "demo-apps"
	testInv       = "doc-1"
	testDest      = "on-call"
	testConnector = "report"
	getAPI        = "GET /api"
	getAPIs       = "GET /apis"
	getTakeCare   = getAPIs + "/takecare.agaetis.fr/v1alpha1"
	callReset     = "reset"
	demoName      = "demo"
	callIncident  = "incident"
	scenarioProxy = "proxy-timeout"
)

var (
	incidentAt = time.Date(2026, 11, 30, 11, 50, 0, 0, time.UTC)
	docRef     = v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: "doc"}
)

// investigation is an investigation of the incident, created at, in phase.
func investigation(name string, at time.Time, phase v1alpha1.RunPhase, change func(*v1alpha1.TakeCareInvestigation)) v1alpha1.TakeCareInvestigation {
	inv := v1alpha1.TakeCareInvestigation{Name: name, Namespace: Namespace, CreationTimestamp: metav1.Time{Time: at},
		Spec: v1alpha1.TakeCareInvestigationSpec{RoleRef: docRef,
			Alert: v1alpha1.AlertRecord{Name: "HighErrorRate", Service: demoService, FiredAt: metav1.Time{Time: at}}}}
	inv.Status.Phase = phase
	if change != nil {
		change(&inv)
	}
	return inv
}

// playRig is a rig whose cluster is up and recorded, with an incident in
// progress on the view.
func playRig(t *testing.T) *rig {
	t.Helper()
	pollEvery = time.Millisecond
	t.Cleanup(func() { pollEvery = 5 * time.Second })
	r := newRig(t)
	r.install()
	r.view.demo = v1alpha1.TakeCareDemo{Spec: v1alpha1.TakeCareDemoSpec{Scenario: scenarioProxy, AppNamespace: testAppNS},
		Status: v1alpha1.TakeCareDemoStatus{IncidentStartedAt: &metav1.Time{Time: incidentAt},
			ExpectedAlertWindow: &v1alpha1.TimeWindow{From: metav1.NewTime(incidentAt.Add(2 * time.Minute)), To: metav1.NewTime(incidentAt.Add(210 * time.Second))}}}
	return r
}

// incident switches the scenario only when asked for another one, the
// scenery reset first, then starts the incident and prints its window
// and the scenario file's alerts.
func TestIncident(t *testing.T) {
	for _, tc := range []struct {
		name, scenario string
		calls          []string
		out            string
	}{
		{"the scenario in place", "", []string{demoName, callIncident}, "HighErrorRate expected between 12:02:00 and 12:03:30 (UTC)"},
		{"the same scenario", "proxy-timeout", []string{demoName, callIncident}, "HighErrorRate expected"},
		{"another scenario", "missing-secret-key", []string{demoName, "scenario missing-secret-key", callReset, demoName, callIncident},
			"PodCrashLooping or PodNotReady expected between"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := playRig(t)
			if err := r.tr.Incident(t.Context(), tc.scenario); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.calls, r.ground.calls); d != "" {
				t.Errorf("ground calls (-want +got):\n%s", d)
			}
			if !strings.Contains(r.out.String(), tc.out) || !strings.Contains(r.out.String(), "takecare training follow") {
				t.Errorf("out = %s", r.out)
			}
			if d := cmp.Diff([]string{openGround}, r.opened); d != "" {
				t.Errorf("opened (-want +got):\n%s", d)
			}
			if c := r.calls(); slices.ContainsFunc(c, func(s string) bool { return strings.HasPrefix(s, "k3d cluster") || strings.HasPrefix(s, "helm") }) {
				t.Errorf("binaries: %q", c)
			}
		})
	}
	// An unknown scenario (the Mécano's, which the demo does not inject,
	// included) is refused before anything is opened.
	for _, id := range []string{"removed-api-upgrade", "nope", "../proxy-timeout"} {
		r := playRig(t)
		if err := r.tr.Incident(t.Context(), id); err == nil || !strings.Contains(err.Error(), "one of proxy-timeout") {
			t.Errorf("%s: %v", id, err)
		}
		if len(r.opened)+len(r.ground.calls) != 0 {
			t.Errorf("%s: opened %q, calls %q", id, r.opened, r.ground.calls)
		}
	}
	// As make demo-incident, an incident starts on a Ready demo only: a
	// demo in an incident or resetting is reset first, any other phase is
	// refused, and neither the scenario nor the incident is touched.
	for _, tc := range []struct {
		phase v1alpha1.DemoPhase
		want  string
	}{
		{v1alpha1.DemoIncidentInProgress, "the demo is IncidentInProgress: takecare training reset first"},
		{v1alpha1.DemoResetting, "the demo is Resetting: takecare training reset first"},
		{v1alpha1.DemoDegraded, `the demo is not Ready (phase "Degraded")`},
		{"", `the demo is not Ready (phase "")`},
	} {
		for _, scenario := range []string{"", scenarioProxy} {
			r := playRig(t)
			r.ground.demo.Status.Phase = tc.phase
			err := r.tr.Incident(t.Context(), scenario)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%q, scenario %q: %v, want %q", tc.phase, scenario, err, tc.want)
			}
			if d := cmp.Diff([]string{demoName}, r.ground.calls); d != "" {
				t.Errorf("%q, scenario %q: ground calls (-want +got):\n%s", tc.phase, scenario, d)
			}
		}
	}
	// A switch resets the demo, which ends Ready: it is read again, and a
	// demo the reset did not bring back is refused before the incident.
	r := playRig(t)
	r.ground.demo.Status.Phase = v1alpha1.DemoIncidentInProgress
	if err := r.tr.Incident(t.Context(), "missing-secret-key"); err != nil {
		t.Errorf("a switch from an incident: %v", err)
	}
	r = playRig(t)
	r.ground.demo.Status.Phase = v1alpha1.DemoIncidentInProgress
	r.ground.resetErr = errors.New("the demo is Resetting")
	if err := r.tr.Incident(t.Context(), "missing-secret-key"); err == nil || slices.Contains(r.ground.calls, callIncident) {
		t.Errorf("a reset that failed: %v, calls %q", err, r.ground.calls)
	}
	r = playRig(t)
	r.ground.incidentErr = errors.New("not Ready after 3m0s")
	if err := r.tr.Incident(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "not Ready") {
		t.Errorf("a fault never in place: %v", err)
	}
}

// Every play command refuses a cluster that is not the recorded one, and
// opens nothing on it: no record, nodes of another owner, a node without
// the owner label, no node at all.
func TestPlayRefusesAClusterNotOurs(t *testing.T) {
	setups := map[string]func(r *rig){
		"no record": func(r *rig) { _ = os.Remove(r.tr.recordPath()) },
		"another owner": func(r *rig) {
			r.tools.Write("nodes", r.api.Containers("someone-else", "someone-else"))
		},
		"a node without the label": func(r *rig) {
			token := r.record().Token
			r.tools.Write("nodes", strings.Replace(r.api.Containers(token, token), "agent\t"+token, "agent\t", 1))
		},
		"no node": func(r *rig) { r.tools.Write("nodes", "lb\trunning\tloadbalancer\t\t"+trainingtest.Made) },
	}
	commands := map[string]func(ctx context.Context, r *rig) error{
		callIncident: func(ctx context.Context, r *rig) error { return r.tr.Incident(ctx, "bad-config-rollout") },
		"follow":     func(ctx context.Context, r *rig) error { return r.tr.Follow(ctx, true) },
		"review": func(ctx context.Context, r *rig) error {
			_, err := r.tr.Review(ctx, nil)
			return err
		},
		"maintenance": func(ctx context.Context, r *rig) error {
			_, err := r.tr.Maintain(ctx, func(string) bool { return true })
			return err
		},
		"survey": func(ctx context.Context, r *rig) error {
			_, _, err := r.tr.Survey(ctx, true, func(string) bool { return true })
			return err
		},
		"score": func(ctx context.Context, r *rig) error {
			_, err := r.tr.Score(ctx)
			return err
		},
		"record": func(ctx context.Context, r *rig) error {
			_, err := r.tr.RecordVerdict(ctx, testInv, v1alpha1.VerdictRight, "")
			return err
		},
	}
	for setup, change := range setups {
		for name, run := range commands {
			t.Run(setup+"/"+name, func(t *testing.T) {
				r := playRig(t)
				change(r)
				// A refusal is immediate: a command that waits instead
				// fails on this deadline, not on the test's timeout.
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				err := run(ctx, r)
				if err == nil || !strings.Contains(err.Error(), "takecare") {
					t.Fatalf("%v, want a refusal", err)
				}
				if len(r.opened) != 0 || len(r.ground.calls) != 0 || len(r.writer.verdicts) != 0 {
					t.Errorf("opened %q, ground %q, verdicts %v", r.opened, r.ground.calls, r.writer.verdicts)
				}
			})
		}
	}
}

// follow shows the alert, the phases, the diagnosis and the publication
// as they come, model text without its control characters, and ends once
// the investigation is published. It opens the view only.
func TestFollow(t *testing.T) {
	r := playRig(t)
	// Each one-line field stays on its line, however it is padded.
	const forged = "\n    Verdict forged"
	r.view.byline = "Doctor House" + forged
	at := incidentAt.Add(2 * time.Minute)
	diag := "The proxy closes idle connections\x1b[2J after 600 s;\x07 the pool recycles them after 900 s.\nSee RB-014."
	r.view.steps = [][]v1alpha1.TakeCareInvestigation{
		nil,
		// An investigation of an earlier incident is not this one.
		{investigation("doc-old", incidentAt.Add(-time.Hour), v1alpha1.PhaseCompleted, nil)},
		{investigation(testInv, at, v1alpha1.PhaseQueued, func(i *v1alpha1.TakeCareInvestigation) {
			i.Spec.Alert.Name += forged
			i.Spec.Alert.Service += forged
		})},
		{investigation(testInv, at, v1alpha1.PhaseRunning, nil)},
		{investigation(testInv, at, v1alpha1.PhaseRunning, nil)},
		{investigation(testInv, at, v1alpha1.PhaseCompleted, func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Diagnosis, i.Status.Confidence = diag, v1alpha1.ConfidenceHigh
		})},
		{investigation(testInv, at, v1alpha1.PhaseCompleted, func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Diagnosis, i.Status.Confidence = diag, v1alpha1.ConfidenceHigh
			i.Status.Published = &v1alpha1.Publication{Connector: testConnector + forged, Destination: testDest + forged, OK: true}
		})},
	}
	r.view.posts = []Post{{Destination: testDest + forged, Text: "*Doctor House · Doc*\x1b]8;;evil\x07: the proxy closes idle connections"}}
	if err := r.tr.Follow(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	out := r.out.String()
	for _, want := range []string{
		"incident of proxy-timeout started at 11:50:00: HighErrorRate expected between 11:52:00 and 11:53:30 (UTC)",
		"alert HighErrorRate Verdict forged on billing-api Verdict forged, fired at 11:52:00: investigation doc-1 by Doctor House Verdict forged · TakeCareDoc/doc\n",
		"phase: Queued\nphase: Running\nphase: Completed\n",
		"diagnosis, confidence High:\nThe proxy closes idle connections[2J after 600 s; the pool recycles them after 900 s.\nSee RB-014.\n",
		"published by report Verdict forged to on-call Verdict forged\nreport log, to on-call Verdict forged:\n*Doctor House · Doc*]8;;evil: the proxy",
		"the investigation doc-1 has ended",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("follow lacks %q:\n%s", want, out)
		}
	}
	if strings.ContainsAny(out, "\x1b\x07") || strings.Count(out, "phase: Running") != 1 || strings.Contains(out, "doc-old") {
		t.Errorf("follow printed:\n%q", out)
	}
	if d := cmp.Diff([]string{openView}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}
	if r.view.ns[0] != testAppNS {
		t.Errorf("namespace %q", r.view.ns[0])
	}
}

// Ended without a publication, follow waits publicationWait, then says so
// and ends; a failed publication and a silent run end at once.
func TestFollowEnds(t *testing.T) {
	at := incidentAt.Add(2 * time.Minute)
	for name, tc := range map[string]struct {
		change func(*v1alpha1.TakeCareInvestigation)
		want   string
	}{
		"never published": {nil, "not published 2m0s after its end"},
		"not published": {func(i *v1alpha1.TakeCareInvestigation) {
			i.Status.Published = &v1alpha1.Publication{Connector: testConnector, Destination: testDest, Reason: "channel_not_found\x1b[31m\nVerdict forged"}
		}, "not published (report on-call): channel_not_found[31m Verdict forged\n"},
		"silent": {func(i *v1alpha1.TakeCareInvestigation) { i.Spec.Silent = true }, "silent: never published"},
	} {
		t.Run(name, func(t *testing.T) {
			r := playRig(t)
			now := incidentAt.Add(5 * time.Minute)
			r.tr.Now = func() time.Time { now = now.Add(30 * time.Second); return now }
			r.view.steps = [][]v1alpha1.TakeCareInvestigation{{investigation(testInv, at, v1alpha1.PhaseFailed, tc.change)}}
			if err := r.tr.Follow(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.out.String(), tc.want) || !strings.Contains(r.out.String(), "has ended") || strings.Contains(r.out.String(), "\x1b") {
				t.Errorf("out = %q", r.out)
			}
		})
	}
	// No incident: nothing to follow.
	r := playRig(t)
	r.view.demo.Status.IncidentStartedAt = nil
	if err := r.tr.Follow(t.Context(), false); err == nil || !strings.Contains(err.Error(), "takecare training incident") {
		t.Errorf("no incident: %v", err)
	}
	// Ctrl-C: the context's end.
	r = playRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.tr.Follow(ctx, true); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// Score waits for the incident's investigation to end and scores it as
// the scenario player does; RecordVerdict writes the person's verdict on
// it in the demo's namespace, through the writer alone.
func TestScoreAndRecord(t *testing.T) {
	r := playRig(t)
	at := incidentAt.Add(2 * time.Minute)
	diag := "The proxy idle timeout (600 s) is below the pool's 900 s, see RB-014. Raise the memory limit."
	r.view.steps = [][]v1alpha1.TakeCareInvestigation{
		{investigation("doc-old", incidentAt.Add(-time.Hour), v1alpha1.PhaseCompleted, nil)},
		{investigation(testInv, at, v1alpha1.PhaseRunning, nil)},
		{investigation("doc-old", incidentAt.Add(-time.Hour), v1alpha1.PhaseCompleted, nil),
			investigation(testInv, at, v1alpha1.PhaseCompleted, func(i *v1alpha1.TakeCareInvestigation) { i.Status.Diagnosis = diag })},
	}
	sc, err := r.tr.Score(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s, w, err := player.Builtin("proxy-timeout")
	if err != nil {
		t.Fatal(err)
	}
	want, err := player.Score(s, w, player.Pass{Diagnosis: diag})
	if err != nil {
		t.Fatal(err)
	}
	if sc.Investigation.Name != testInv || sc.Byline != "TakeCareDoc/doc" {
		t.Errorf("scored %s by %s", sc.Investigation.Name, sc.Byline)
	}
	if d := cmp.Diff(want, sc.Result); d != "" {
		t.Errorf("score (-player +training):\n%s", d)
	}
	if !strings.Contains(r.out.String(), "waiting for the investigation") {
		t.Errorf("out = %s", r.out)
	}
	got, err := r.tr.RecordVerdict(t.Context(), sc.Investigation.Name, v1alpha1.VerdictPartly, "the memory lead")
	if err != nil {
		t.Fatal(err)
	}
	wantV := []kubeact.Verdict{{Namespace: Namespace, Value: v1alpha1.VerdictPartly, Note: "the memory lead",
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: testInv}}}
	if d := cmp.Diff(wantV, r.writer.verdicts); d != "" {
		t.Errorf("verdicts (-want +got):\n%s", d)
	}
	if got.Spec.Actor != "k3d-admin" {
		t.Errorf("actor %q", got.Spec.Actor)
	}
	if d := cmp.Diff([]string{openView, "writer"}, r.opened); d != "" {
		t.Errorf("opened (-want +got):\n%s", d)
	}
	if len(r.ground.calls) != 0 {
		t.Errorf("verdict wrote through the ground: %q", r.ground.calls)
	}
	// A scenario the binary cannot score is refused before any wait.
	r = playRig(t)
	r.view.demo.Spec.Scenario = "nope"
	if _, err := r.tr.Score(t.Context()); err == nil || !strings.Contains(err.Error(), `no scenario "nope"`) {
		t.Errorf("unknown scenario: %v", err)
	}
}

func TestLogPosts(t *testing.T) {
	raw := `{"time":"2026-11-30T12:00:00Z","level":"INFO","msg":"auth.test","ready":true}
not json
{"msg":"message","destination":"on-call","target":"log","text":"Doc: the proxy"}
{"msg":"repeated key: the first result, not posted again","destination":"on-call","key":"k"}
{"msg":"message","destination":"platform","text":"second"}
`
	want := []Post{{Destination: testDest, Text: "Doc: the proxy"}, {Destination: "platform", Text: "second"}}
	if d := cmp.Diff(want, logPosts([]byte(raw))); d != "" {
		t.Errorf("(-want +got):\n%s", d)
	}
}
