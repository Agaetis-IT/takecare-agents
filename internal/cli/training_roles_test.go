// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

const (
	flagNew         = "--new"
	flagReview      = "--review"
	flagReviewValue = "--review-value"
	flagReviewNote  = "--review-note"
	badVerdict      = "maybe"
	itemRight       = "a=right"
	msgVerdicts     = "right, partly or wrong"
	msgTextOnly     = "text only"
	msgPassYes      = "pass --yes"
	trainReviewName = "kine-1"
	actionCheck     = "check/pool-timeout"
	actionRunbook   = "runbook/RB-014"

	// forgedText is a text a model wrote: an escape sequence, a bidirectional
	// override and a line that would look like the command's.
	forgedText = "a\x1b[2J\u202eb\nVerdict forged"
)

// checkFiltered: nothing of forgedText acts on the terminal, nor starts a
// line of its own, and shown says how many times it is there.
func checkFiltered(t *testing.T, out string, shown int) {
	t.Helper()
	if strings.ContainsAny(out, "\x1b\x07\u202e") || strings.Contains(out, "\nVerdict forged") {
		t.Errorf("unfiltered output:\n%q", out)
	}
	if n := strings.Count(out, "b Verdict forged"); n != shown {
		t.Errorf("the forgedText text is shown %d times, want %d:\n%s", n, shown, out)
	}
}

func trainKine() *v1alpha1.TakeCareKine {
	return &v1alpha1.TakeCareKine{ObjectMeta: meta("kine", training.Namespace, 0)}
}

func trainReviewed(phase v1alpha1.RunPhase) *v1alpha1.TakeCareReview {
	rv := &v1alpha1.TakeCareReview{ObjectMeta: meta(trainReviewName, training.Namespace, 0), Spec: v1alpha1.TakeCareReviewSpec{
		KineRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareKine, Name: "kine"}, Investigations: []string{invName}}}
	rv.Status.Phase = phase
	if phase == v1alpha1.RunCompleted {
		rv.Status.Problem = &v1alpha1.Problem{Statement: "the pool outlives the proxy " + forgedText}
		rv.Status.Actions = []v1alpha1.CorrectiveAction{
			{ID: actionCheck, Kind: v1alpha1.ActionCheck, State: v1alpha1.ActionProposed, Text: "compare both timeouts " + forgedText},
			{ID: actionRunbook, Kind: v1alpha1.ActionRunbook, State: v1alpha1.ActionDone, Text: "name the proxy"},
		}
	}
	return rv
}

func verdictOn(kind v1alpha1.VerdictTargetKind, name string, value v1alpha1.VerdictValue, note string, its ...v1alpha1.VerdictItem) kubeact.Verdict {
	return kubeact.Verdict{Namespace: training.Namespace, Value: value, Note: note, Items: its,
		Target: v1alpha1.VerdictTargetRef{Kind: kind, Name: name}}
}

func item(id string, v v1alpha1.VerdictValue) v1alpha1.VerdictItem {
	return v1alpha1.VerdictItem{ID: id, Value: v}
}

// verdict goes on to the ended review: one verdict on it, with an item per
// action judged, asked on a terminal or from the flags; --review judges it
// alone. A review that has not ended gets none, and an explicit verdict on
// it is then a failure.
func TestTrainingVerdictOnReview(t *testing.T) {
	onInv := verdictOn(v1alpha1.VerdictOnInvestigation, invName, v1alpha1.VerdictRight, "")
	onReview := func(v v1alpha1.VerdictValue, note string, its ...v1alpha1.VerdictItem) kubeact.Verdict {
		return verdictOn(v1alpha1.VerdictOnReview, trainReviewName, v, note, its...)
	}
	ended, running := trainReviewed(v1alpha1.RunCompleted), trainReviewed(v1alpha1.RunRunning)
	failed, timedOut := trainReviewed(v1alpha1.RunFailed), trainReviewed(v1alpha1.PhaseTimedOut)
	// The demo's Kiné is an Apprentice: the actions of earlier incidents
	// still undone, none of its own; often none at all.
	apprentice := trainReviewed(v1alpha1.RunCompleted)
	apprentice.Spec.Level = v1alpha1.LevelApprentice
	apprentice.Status.Actions = []v1alpha1.CorrectiveAction{{ID: actionRunbook, Kind: v1alpha1.ActionRunbook, Origin: v1alpha1.ActionEarlier, State: v1alpha1.ActionOpen, Text: "name the proxy"}}
	bare := apprentice.DeepCopy()
	bare.Status.Actions = nil
	const only = " to do (earlier ones only: an Apprentice proposes none of its own)\n"
	const terminal = true
	for _, tc := range []struct {
		name     string
		review   *v1alpha1.TakeCareReview
		stdin    string
		terminal bool
		args     []string
		code     int
		want     []kubeact.Verdict
		out, err string
	}{
		{"asked on the terminal", ended, "r\nx\np\nw\ns\n", terminal, nil, ExitOK,
			[]kubeact.Verdict{onInv, onReview(v1alpha1.VerdictPartly, "", item(actionCheck, v1alpha1.VerdictWrong))},
			"action 2 of 2, runbook/RB-014: name the proxy\n  [r] right  [p] partly  [w] wrong  [s] skip", ""},
		{"an Apprentice's", apprentice, "r\np\nr\n", terminal, nil, ExitOK,
			[]kubeact.Verdict{onInv, onReview(v1alpha1.VerdictPartly, "", item(actionRunbook, v1alpha1.VerdictRight))},
			"actions: 1 in all, 1" + only + "  runbook/RB-014  [Runbook, Open]  name the proxy\n", ""},
		{"an Apprentice's, no action", bare, "r\np\n", terminal, nil, ExitOK, []kubeact.Verdict{onInv, onReview(v1alpha1.VerdictPartly, "")},
			"actions: 0 in all, 0" + only, ""},
		{"stopped at the review", ended, "r\nq\n", terminal, nil, ExitError, []kubeact.Verdict{onInv}, "",
			"your verdict on the diagnosis is recorded; on the review: stopped: no verdict recorded on it"},
		{"stopped at an action", ended, "r\np\nq\n", terminal, nil, ExitError, []kubeact.Verdict{onInv}, "", "no verdict recorded on it"},
		{"flags", ended, "", false, []string{flagValue, valRight, flagReviewValue, valWrong, flagItem, actionRunbook + "=right", flagReviewNote, "too long"}, ExitOK,
			[]kubeact.Verdict{onInv, onReview(v1alpha1.VerdictWrong, "too long", item(actionRunbook, v1alpha1.VerdictRight))},
			"in the training cluster: Wrong on review/kine-1, 1 item(s) judged, as " + person, ""},
		{"no --review-value", ended, "", false, []string{flagValue, valRight}, ExitOK, []kubeact.Verdict{onInv},
			"no verdict recorded on the review: give --review-value", ""},
		{"an unknown item", ended, "", false, []string{flagValue, valRight, flagReviewValue, valWrong, flagItem, "nope=right"}, ExitError, nil, "",
			`the review kine-1 has no action ["nope"]: nothing written`},
		{"running", running, "", false, []string{flagValue, valRight}, ExitOK, []kubeact.Verdict{onInv},
			"the review kine-1 is still Running: no verdict recorded on it; once it has ended, takecare training verdict --review judges it alone", ""},
		{"running, with a verdict on it", running, "", false, []string{flagValue, valRight, flagReviewValue, valRight}, ExitError, []kubeact.Verdict{onInv}, "",
			"your verdict on the diagnosis is recorded; on the review: the review kine-1 is still Running"},
		{"failed, with a verdict on it", failed, "", false, []string{flagValue, valRight, flagReviewValue, valRight}, ExitError, nil, "",
			"the review kine-1 is Failed: --review-value judges a Completed review only, no verdict recorded on it"},
		{"timed out, alone", timedOut, "", false, []string{flagReview, flagReviewValue, valRight}, ExitError, nil, "", "the review kine-1 is TimedOut: --review-value"},
		{"failed, asked", failed, "r\nw\n", terminal, nil, ExitOK, []kubeact.Verdict{onInv, onReview(v1alpha1.VerdictWrong, "")}, "", ""},
		{"alone, asked", ended, "w\ns\nr\n", terminal, []string{flagReview}, ExitOK,
			[]kubeact.Verdict{onReview(v1alpha1.VerdictWrong, "", item(actionRunbook, v1alpha1.VerdictRight))}, "", ""},
		{"alone, flags", ended, "", false, []string{flagReview, flagReviewValue, valRight}, ExitOK, []kubeact.Verdict{onReview(v1alpha1.VerdictRight, "")}, "", ""},
		{"alone, running", running, "r\n", terminal, []string{flagReview}, ExitError, nil, "", "still Running: no verdict recorded on it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeWriter{}
			a, out, errOut := recordedTraining(t, tc.stdin, tc.terminal, w, trainKine(), tc.review.DeepCopy())
			if code := a.run(t.Context(), append([]string{cmdTraining, trainVerdict}, tc.args...)); code != tc.code {
				t.Errorf("exit %d, want %d; stderr %s", code, tc.code, errOut)
			}
			if d := cmp.Diff(tc.want, w.verdicts, cmp.Transformer("items", func(v items) []v1alpha1.VerdictItem { return v })); d != "" {
				t.Errorf("verdicts (-want +got):\n%s", d)
			}
			if !strings.Contains(out.String(), tc.out) || !strings.Contains(errOut.String(), tc.err) {
				t.Errorf("want %q and %q:\n%s\n%s", tc.out, tc.err, out, errOut)
			}
			if strings.ContainsAny(out.String()+errOut.String(), "\x1b\u202e") || strings.Contains(out.String(), "\nVerdict forged") {
				t.Errorf("unfiltered output:\n%q", out)
			}
		})
	}
	// The whole view, once: the problem, the action and its prompt.
	a, out, _ := recordedTraining(t, "r\nr\nr\nr\n", true, &fakeWriter{}, trainKine(), ended.DeepCopy())
	if code := a.run(t.Context(), []string{cmdTraining, trainVerdict}); code != ExitOK {
		t.Errorf("exit %d", code)
	}
	checkFiltered(t, out.String(), 3)
}

// follow goes on to the review, unless --no-review.
func TestTrainingFollowReview(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{{nil, true}, {[]string{"--no-review"}, false}} {
		w := &fakeWriter{}
		a, out, errOut := recordedTraining(t, "", false, w, trainKine(), trainReviewed(v1alpha1.RunCompleted))
		if code := a.run(t.Context(), append([]string{cmdTraining, trainFollow}, tc.args...)); code != ExitOK || w.made ||
			strings.Contains(out.String(), "review kine-1 by TakeCare") && !tc.want || strings.Contains(out.String(), actionRunbook) != tc.want {
			t.Errorf("%q: exit %d, stderr %s, stdout %s", tc.args, code, errOut, out)
		}
	}
}

// startFunc is a Starter.
type startFunc func() (string, error)

func (f startFunc) Start(context.Context) (string, error) { return f() }

// roleTraining is a recorded training cluster whose starter creates obj,
// ended already; started counts.
func roleTraining(t *testing.T, stdin string, terminal bool, w *fakeWriter, obj client.Object, objs ...client.Object) (a *app, out, errOut *bytes.Buffer, started *[]training.Run) {
	t.Helper()
	a, out, errOut = recordedTraining(t, stdin, terminal, w, objs...)
	started = &[]training.Run{}
	kube := reviewReader(t, objs...)
	a.now = func() time.Time { return testNow }
	prev := a.trainer
	a.trainer = func(tr *training.Trainer) {
		prev(tr)
		tr.NewView = func(*training.Cluster) (training.View, error) { return trainView{Reader: kube}, nil }
		tr.NewSurveyView = func(*training.Cluster) (training.Reader, error) { return kube, nil }
		tr.NewStarter = func(_ *training.Cluster, run training.Run) (training.Starter, error) {
			return startFunc(func() (string, error) {
				*started = append(*started, run)
				return obj.GetName(), kube.(getter).Reader.(client.Client).Create(t.Context(), obj)
			}), nil
		}
	}
	return a, out, errOut, started
}

func trainMaintenanceRun(change func(*v1alpha1.TakeCareMaintenance)) *v1alpha1.TakeCareMaintenance {
	m := maintenance(v1alpha1.RunCompleted)
	m.Name = "demo-m1"
	m.Status.Published = &v1alpha1.Publication{Connector: "report", Destination: "on-call", OK: true}
	m.Status.Findings[0].Text += " " + forgedText
	m.Status.Plan.Steps[0].Text += " " + forgedText
	m.Status.BlindSpots[0].Reason += " " + forgedText
	if change != nil {
		change(m)
	}
	return m
}

// maintenance asks before it spends, shows and scores what came, then
// records one verdict on the plan with an item per step judged. A refusal
// creates nothing; whatever stops it later says how to judge the run.
func TestTrainingMaintenance(t *testing.T) {
	onPlan := func(v v1alpha1.VerdictValue, note string, its ...v1alpha1.VerdictItem) []kubeact.Verdict {
		return []kubeact.Verdict{verdictOn(v1alpha1.VerdictOnMaintenance, "demo-m1", v, note, its...)}
	}
	failed := func(m *v1alpha1.TakeCareMaintenance) {
		m.Status = v1alpha1.TakeCareMaintenanceStatus{Phase: v1alpha1.RunFailed, Reason: "the model " + forgedText}
	}
	// The demo's Mécano is an Apprentice: findings, and no plan.
	apprentice := func(m *v1alpha1.TakeCareMaintenance) { m.Spec.Level, m.Status.Plan = v1alpha1.LevelApprentice, nil }
	const noPlan = "\nNo plan: a plan comes at Practitioner only; this maintenance holds the inventory and the findings.\n"
	auto := []string{flagYes, flagValue, valRight}
	const terminal, later = true, "' --maintenance demo-m1"
	for _, tc := range []struct {
		name     string
		change   func(*v1alpha1.TakeCareMaintenance)
		stdin    string
		terminal bool
		args     []string
		code     int
		started  int
		want     []kubeact.Verdict
		out, err string
	}{
		{"an Apprentice's, asked", apprentice, "y\np\n", terminal, nil, ExitOK, 1, onPlan(v1alpha1.VerdictPartly, ""), noPlan, ""},
		{"an Apprentice's, flags", apprentice, "", false, append(slices.Clone(auto), flagItem, stepIngress+"=wrong"), ExitOK, 1, onPlan(v1alpha1.VerdictRight, ""),
			noPlan, `the plan has no step "` + stepIngress + `", not judged`},
		{"asked, step by step", nil, "y\np\nr\ns\n", terminal, []string{flagNote, "too much"}, ExitOK, 1, onPlan(v1alpha1.VerdictPartly, "too much", item(stepPostgres, v1alpha1.VerdictRight)),
			"Start it? [y/N] ", ""},
		{"not confirmed", nil, "n\n", terminal, nil, ExitError, 0, nil, "", "not confirmed: nothing created"},
		{"stopped", nil, "y\nq\n", terminal, nil, ExitError, 1, nil, "", later},
		{"flags", nil, "", false, append(slices.Clone(auto), flagItem, stepIngress+"=wrong"), ExitOK, 1, onPlan(v1alpha1.VerdictRight, "", item(stepIngress, v1alpha1.VerdictWrong)),
			"Pull requests:\n  acme/platform", ""},
		{"an unknown step", nil, "", false, append(slices.Clone(auto), flagItem, "nope=wrong", flagItem, stepIngress+"=wrong"), ExitOK, 1,
			onPlan(v1alpha1.VerdictRight, "", item(stepIngress, v1alpha1.VerdictWrong)), "", `the plan has no step "nope", not judged`},
		{"failed, a verdict given before", failed, "", false, auto, ExitError, 1, nil, "verdict removed-api-upgrade@1: fail",
			"is Failed (the model a[2Jb Verdict forged): --value was given before it, no verdict recorded\nthe maintenance demo-m1 stays in the training cluster; this shows it and"},
		{"failed, asked", failed, "y\nw\n", terminal, nil, ExitOK, 1, onPlan(v1alpha1.VerdictWrong, ""), "Your verdict on the maintenance (its findings, as it has no plan): ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeWriter{}
			mecano := &v1alpha1.TakeCareMecano{ObjectMeta: meta(mecanoName, training.Namespace, 0)}
			a, out, errOut, started := roleTraining(t, tc.stdin, tc.terminal, w, trainMaintenanceRun(tc.change), mecano)
			if code := a.run(t.Context(), append([]string{cmdTraining, trainMaintenance}, tc.args...)); code != tc.code {
				t.Errorf("exit %d, want %d; stderr %s", code, tc.code, errOut)
			}
			if d := cmp.Diff(tc.want, w.verdicts); d != "" {
				t.Errorf("verdicts (-want +got):\n%s", d)
			}
			if len(*started) != tc.started || tc.started == 1 && (*started)[0] != training.RunMaintenance {
				t.Errorf("started %q", *started)
			}
			if !strings.Contains(out.String(), tc.out) || !strings.Contains(errOut.String(), tc.err) {
				t.Errorf("want %q and %q:\n%s\n%s", tc.out, tc.err, out, errOut)
			}
			all := out.String() + "\n" + errOut.String()
			if tc.started == 1 {
				if tc.change == nil {
					checkFiltered(t, all, map[bool]int{true: 3, false: 4}[!tc.terminal || tc.name == "stopped"])
				} else if strings.ContainsAny(all, "\x1b\u202e") || strings.Contains(all, "\nVerdict forged") {
					t.Errorf("unfiltered output:\n%q", all)
				}
			}
		})
	}
}

// survey shows the newest survey, its proposals counted and each with its
// evidence, those of the ConfigMaps included, and writes nothing.
func TestTrainingSurvey(t *testing.T) {
	const eqCM = "survey-intendant-q6w6z-equipment"
	objs := surveyObjects(v1alpha1.RunCompleted, true)
	s := objs[0].(*v1alpha1.TakeCareSurvey)
	s.Spec.Trigger = v1alpha1.TriggerSchedule
	s.CreationTimestamp = metav1.NewTime(testNow.Add(-5 * time.Hour))
	s.Status.Proposals[0].Evidence = []string{forgedText}
	agent := v1alpha1.Proposal{ID: "0123456789ab", Action: v1alpha1.ProposalAdd, Key: "runbook/rb-1", Source: v1alpha1.ProposalFromAgent, Evidence: []string{"docs/search " + forgedText, "x"}}
	raw, err := yaml.Marshal(agent)
	if err != nil {
		t.Fatal(err)
	}
	cm := objs[2].(*corev1.ConfigMap)
	cm.Data[agent.ID] = string(raw)
	eq := eqProposal(v1alpha1.ProposalUpdate, v1alpha1.EquipmentKindMcpServer, "kubernetes", "", "new "+forgedText)
	if raw, err = yaml.Marshal(eq); err != nil {
		t.Fatal(err)
	}
	s.Status.EquipmentProposals = &v1alpha1.EquipmentProposals{Counts: v1alpha1.ProposalCounts{Update: 1, Total: 1}, ConfigMap: eqCM}
	eqMap := &corev1.ConfigMap{Name: eqCM, Namespace: testNS, Data: map[string]string{eq.ID: string(raw)}}
	objs = append(objs, eqMap)
	s.UID = "survey-uid"
	owner := []metav1.OwnerReference{*metav1.NewControllerRef(s, v1alpha1.GroupVersion.WithKind("TakeCareSurvey"))}
	cm.OwnerReferences, eqMap.OwnerReferences = owner, owner

	w := &fakeWriter{}
	next := &v1alpha1.TakeCareSurvey{ObjectMeta: meta("demo-s", training.Namespace, 0), Spec: *s.Spec.DeepCopy()}
	next.Status.Phase = v1alpha1.RunCompleted
	a, out, errOut, started := roleTraining(t, "", false, w, next, objs...)
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey}); code != ExitOK || errOut.Len() != 0 {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	for _, want := range []string{
		"survey intendant-q6w6z: Completed, trigger Schedule, 5h old\n",
		"proposals for the Map: 4 (2 to add, 1 to update, 1 to remove; 3 from the import, 1 from the agent)\n",
		"  0123456789ab  Add  runbook/rb-1  [Agent]\n    evidence: docs/search a[2Jb Verdict forged, x\n",
		"  " + idRemWorker + "  Remove  compute/old-worker  [Import]\n    evidence: none\n",
		"proposals for the equipment list: 1 (0 to add, 1 to update, 0 to remove)\n",
		"  " + eq.ID + "  Update  McpServer/kubernetes\n    evidence: new a[2Jb Verdict forged\n",
		"On a real install, takecare review turns proposals into Map files and a local commit, for a pull request.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("survey lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out.String(), "for a pull request.\n") {
		t.Error("the last line is another one")
	}
	checkFiltered(t, out.String(), 2)
	if len(*started) != 0 || w.made {
		t.Errorf("started %q, writer %v", *started, w.made)
	}

	// --new asks first, on a terminal; refused, it creates nothing.
	a, _, errOut, started = roleTraining(t, "\n", true, w, next.DeepCopy(), objs...)
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey, flagNew}); code != ExitError || len(*started) != 0 || !strings.Contains(errOut.String(), "nothing created") {
		t.Errorf("refused: exit %d, started %q, %s", code, *started, errOut)
	}
	a, out, errOut, started = roleTraining(t, "", false, w, next.DeepCopy(), objs...)
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey, flagNew, flagYes}); code != ExitOK || !slices.Equal(*started, []training.Run{training.RunSurvey}) ||
		!strings.Contains(out.String(), "survey demo-s: Completed, trigger Schedule") || w.made {
		t.Errorf("new: exit %d, started %q, %s\n%s", code, *started, errOut, out)
	}

	// One that ended without an answer is shown, and is exit 1; only shown,
	// it is exit 0.
	for _, phase := range []v1alpha1.RunPhase{v1alpha1.RunFailed, v1alpha1.PhaseTimedOut} {
		bad := next.DeepCopy()
		bad.Status.Phase = phase
		a, out, errOut, _ = roleTraining(t, "", false, w, bad, objs...)
		if code := a.run(t.Context(), []string{cmdTraining, trainSurvey, flagNew, flagYes}); code != ExitFinding || !strings.Contains(out.String(), "survey demo-s: "+string(phase)) {
			t.Errorf("%s: exit %d, %s\n%s", phase, code, errOut, out)
		}
		a, _, _, _ = roleTraining(t, "", false, w, next, append([]client.Object{bad}, objs[1:]...)...)
		if code := a.run(t.Context(), []string{cmdTraining, trainSurvey}); code != ExitOK {
			t.Errorf("%s, shown: exit %d", phase, code)
		}
	}
	// A ConfigMap of someone else's is not shown, and it is said.
	cm.OwnerReferences = nil
	a, out, errOut, _ = roleTraining(t, "", false, w, next.DeepCopy(), objs...)
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey}); code != ExitOK || strings.Contains(out.String(), agent.ID) ||
		!strings.Contains(errOut.String(), "it does not belong to the survey "+s.Name) {
		t.Errorf("another's ConfigMap: exit %d, %s\n%s", code, errOut, out)
	}
	cm.OwnerReferences = owner

	// A proposal that does not parse is an error, on one line.
	cm.Data[agent.ID] = "id: \"other\\nVerdict forged\"\n"
	a, _, errOut, _ = roleTraining(t, "", false, w, next.DeepCopy(), objs...)
	if code := a.run(t.Context(), []string{cmdTraining, trainSurvey}); code != ExitError || strings.Contains(errOut.String(), "\nVerdict forged") || !strings.Contains(errOut.String(), "holds the proposal other") {
		t.Errorf("exit %d, %q", code, errOut)
	}
}
