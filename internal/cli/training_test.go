// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
	"github.com/agaetis-it/takecare-agents/internal/training"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

const (
	flagValue            = "--value"
	envPath              = "PATH"
	envState             = "XDG_STATE_HOME"
	msgNoteRefused       = "looks like a credential"
	msgNoTraining        = "no training cluster"
	flagYes              = "--yes"
	kubeconfigArg        = "--kubeconfig=/x"
	msgKubeconfigRefused = "--kubeconfig is refused"
	trainVersion         = "v0.6.0"
	cmdTraining          = "training"
	devBuildWord         = "dev build"
	envDocker            = "DOCKER_HOST"
	localDocker          = "unix:///var/run/docker.sock"
	systemPath           = ":/usr/bin:/bin"
)

// What training refuses before it runs a binary or opens a cluster.
func TestTrainingRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		args    []string
		want    string
	}{
		{"kubeconfig", trainVersion, []string{trainUp, "--kubeconfig", "/x"}, msgKubeconfigRefused},
		{"kubeconfig=", trainVersion, []string{trainReset, kubeconfigArg}, msgKubeconfigRefused},
		{"context", trainVersion, []string{trainDown, "-context", "prod", flagYes}, "--context is refused"},
		{"unknown command", trainVersion, []string{"bench"}, "unknown command"},
		{"no command", trainVersion, nil, "Usage"},
		{"name", trainVersion, []string{trainUp, "--name", "Prod_Cluster"}, "--name"},
		{"json", trainVersion, []string{trainUp, outputFlag, outputJSON}, msgTextOnly},
		{"down without a terminal", trainVersion, []string{trainDown}, msgPassYes},
		{"devel", "(devel)", []string{trainUp}, devBuildWord},
		{"pseudo-version", "v0.6.1-0.20261130120000-0123456789ab", []string{trainUp}, devBuildWord},
		{"reset of nothing", trainVersion, []string{trainReset}, "no training cluster takecare-training was created by takecare"},
		{"down of nothing", trainVersion, []string{trainDown, "--yes"}, msgNoTraining},
		{"incident of nothing", trainVersion, []string{trainIncident}, msgNoTraining},
		{"follow of nothing", trainVersion, []string{trainFollow}, msgNoTraining},
		{"verdict of nothing", trainVersion, []string{trainVerdict, flagValue, valRight}, msgNoTraining},
		{"unknown scenario", trainVersion, []string{trainIncident, "--scenario", "removed-api-upgrade"}, "one of proxy-timeout"},
		{"incident kubeconfig", trainVersion, []string{trainIncident, kubeconfigArg}, msgKubeconfigRefused},
		{"follow context", trainVersion, []string{trainFollow, "--context", "prod"}, "--context is refused"},
		{"verdict kubeconfig", trainVersion, []string{trainVerdict, flagValue, valRight, "--kubeconfig", "/x"}, msgKubeconfigRefused},
		{"verdict json", trainVersion, []string{trainVerdict, flagValue, valRight, outputFlag, outputJSON}, msgTextOnly},
		{"verdict without a terminal", trainVersion, []string{trainVerdict}, "no terminal to ask on"},
		{"verdict value", trainVersion, []string{trainVerdict, flagValue, badVerdict}, msgVerdicts},
		{"verdict credential", trainVersion, []string{trainVerdict, flagValue, valRight, "--note", "key AKIA" + "ABCDEFGHIJKLMNOP"}, msgNoteRefused},
		{"review value", trainVersion, []string{trainVerdict, flagValue, valRight, flagReviewValue, badVerdict}, msgVerdicts},
		{"review credential", trainVersion, []string{trainVerdict, flagValue, valRight, flagReviewValue, valRight, flagReviewNote, "key AKIA" + "ABCDEFGHIJKLMNOP"}, "--review-note " + msgNoteRefused},
		{"review item alone", trainVersion, []string{trainVerdict, flagValue, valRight, flagItem, itemRight}, "--item needs --review-value"},
		{"review note alone", trainVersion, []string{trainVerdict, flagValue, valRight, flagReviewNote, "x"}, "--review-note needs --review-value"},
		{"review alone with a value", trainVersion, []string{trainVerdict, flagReview, flagReviewValue, valRight, flagValue, valRight}, "not --value nor --note"},
		{"review alone with a note", trainVersion, []string{trainVerdict, flagReview, flagReviewValue, valRight, flagNote, "x"}, "not --value nor --note"},
		{"review alone without a terminal", trainVersion, []string{trainVerdict, flagReview}, "--review needs --review-value"},
		{"review alone of nothing", trainVersion, []string{trainVerdict, flagReview, flagReviewValue, valRight}, msgNoTraining},
		{"maintenance without --yes", trainVersion, []string{trainMaintenance, flagValue, valRight}, msgPassYes},
		{"maintenance without --value", trainVersion, []string{trainMaintenance, flagYes}, "and --value right, partly or wrong"},
		{"maintenance value", trainVersion, []string{trainMaintenance, flagYes, flagValue, badVerdict}, msgVerdicts},
		{"maintenance item alone", trainVersion, []string{trainMaintenance, flagYes, flagItem, itemRight}, "--item needs --value"},
		{"maintenance credential", trainVersion, []string{trainMaintenance, flagYes, flagValue, valRight, flagNote, "key AKIA" + "ABCDEFGHIJKLMNOP"}, msgNoteRefused},
		{"maintenance json", trainVersion, []string{trainMaintenance, flagYes, flagValue, valRight, outputFlag, outputJSON}, msgTextOnly},
		{"maintenance of nothing", trainVersion, []string{trainMaintenance, flagYes, flagValue, valRight}, msgNoTraining},
		{"survey --yes alone", trainVersion, []string{trainSurvey, flagYes}, "--yes goes with --new"},
		{"survey --new without a terminal", trainVersion, []string{trainSurvey, flagNew}, msgPassYes},
		{"survey of nothing", trainVersion, []string{trainSurvey}, msgNoTraining},
		{"ranger of nothing", trainVersion, []string{trainRanger}, msgNoTraining},
		{"ranger json", trainVersion, []string{trainRanger, outputFlag, outputJSON}, msgTextOnly},
		{"pisteur of nothing", trainVersion, []string{trainPisteur}, msgNoTraining},
		{"plant of nothing", trainVersion, []string{trainPisteur, flagPlant, plantMCP03}, msgNoTraining},
		{"heal of nothing", trainVersion, []string{trainPisteur, flagHeal}, msgNoTraining},
		// The guard comes before the check's name
		// (TestTrainingPlantRefusedReminds).
		{"plant another check of nothing", trainVersion, []string{trainPisteur, flagPlant, "AGT-01"}, msgNoTraining},
		{"plant and heal", trainVersion, []string{trainPisteur, flagPlant, plantMCP03, flagHeal}, "give one of them"},
		{"keep and yes", trainVersion, []string{trainPisteur, flagPlant, plantMCP03, flagKeep, flagYes}, "give one of them"},
		{"keep alone", trainVersion, []string{trainPisteur, flagKeep}, "--keep and --yes go with --plant"},
		{"heal and yes", trainVersion, []string{trainPisteur, flagHeal, flagYes}, "--keep and --yes go with --plant"},
		{"scenario on follow", trainVersion, []string{trainFollow, "--scenario", "proxy-timeout"}, "flag provided but not defined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			state := t.TempDir()
			env := map[string]string{envState: state, envPath: t.TempDir(), envDocker: localDocker}
			opened := false
			a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: tc.version,
				getenv: func(k string) string { return env[k] },
				trainer: func(tr *training.Trainer) {
					tr.NewGround = func(*training.Cluster) (training.Ground, error) { opened = true; return nil, context.Canceled }
					tr.NewView = func(*training.Cluster) (training.View, error) { opened = true; return nil, context.Canceled }
					tr.NewWriter = func(*training.Cluster) (training.VerdictWriter, error) { opened = true; return nil, context.Canceled }
					tr.NewSurveyView = func(*training.Cluster) (training.Reader, error) { opened = true; return nil, context.Canceled }
					tr.NewStarter = func(*training.Cluster, training.Run) (training.Starter, error) {
						opened = true
						return nil, context.Canceled
					}
					tr.NewRangerView = func(*training.Cluster) (training.RangerView, error) { opened = true; return nil, context.Canceled }
					tr.NewPisteurView = func(*training.Cluster) (training.Reader, error) { opened = true; return nil, context.Canceled }
					tr.NewPlants = func(*training.Cluster) (training.Plants, error) { opened = true; return nil, context.Canceled }
				}}
			code := a.run(t.Context(), append([]string{cmdTraining}, tc.args...))
			if code != ExitError || !strings.Contains(errOut.String(), tc.want) {
				t.Errorf("exit %d, stderr %q; want 2 and %q", code, errOut.String(), tc.want)
			}
			if opened {
				t.Error("a cluster was opened")
			}
		})
	}
}

// Without its binaries, up names every missing one; the help names where
// the model key comes from.
func TestTrainingPrerequisitesAndHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	env := map[string]string{envState: t.TempDir(), envPath: t.TempDir(), envDocker: localDocker}
	a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: trainVersion,
		getenv: func(k string) string { return env[k] }}
	if code := a.run(t.Context(), []string{cmdTraining, trainUp}); code != ExitError ||
		!strings.Contains(errOut.String(), "k3d: not found in PATH") || !strings.Contains(errOut.String(), "cosign: not found") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
	if help := (&app{stdout: &out, stderr: &errOut}).run(t.Context(), []string{cmdTraining, "-h"}); help != ExitOK ||
		!strings.Contains(out.String(), training.ModelKeyEnv) {
		t.Errorf("help: exit %d, %q", help, out.String())
	}
}

// trainView is a view of one incident and its ended, published
// investigation, and of the objects of its Reader.
type trainView struct {
	training.Reader
	diagnosis string
}

func (v trainView) Demo(context.Context) (*v1alpha1.TakeCareDemo, error) {
	at := metav1.NewTime(time.Date(2026, 11, 30, 11, 50, 0, 0, time.UTC))
	return &v1alpha1.TakeCareDemo{Spec: v1alpha1.TakeCareDemoSpec{Scenario: "proxy-timeout", AppNamespace: "demo-apps"},
		Status: v1alpha1.TakeCareDemoStatus{IncidentStartedAt: &at, ExpectedAlertWindow: &v1alpha1.TimeWindow{From: at, To: at}}}, nil
}

func (v trainView) Investigations(context.Context, string) ([]v1alpha1.TakeCareInvestigation, error) {
	inv := v1alpha1.TakeCareInvestigation{Name: invName, CreationTimestamp: metav1.NewTime(time.Date(2026, 11, 30, 11, 52, 0, 0, time.UTC)),
		Spec: v1alpha1.TakeCareInvestigationSpec{RoleRef: v1alpha1.RoleRef{Kind: v1alpha1.KindTakeCareDoc, Name: docName},
			Alert: v1alpha1.AlertRecord{Name: "HighErrorRate\x1b[2J", Service: "billing-api"}}}
	inv.Status.Phase, inv.Status.Diagnosis = v1alpha1.PhaseCompleted, v.diagnosis
	inv.Status.Published = &v1alpha1.Publication{Connector: "report", Destination: "on-call", OK: true}
	return []v1alpha1.TakeCareInvestigation{inv}, nil
}

func (trainView) Byline(context.Context, v1alpha1.RoleRef) string {
	return "Doctor\x1b[31m House · TakeCareDoc/doc"
}

func (trainView) Posts(context.Context, time.Time) ([]training.Post, error) { return nil, nil }

// recordedTraining is an app whose training cluster is recorded and passes
// the guard, with view and writer stubbed; objs are the demo namespace's.
func recordedTraining(t *testing.T, stdin string, terminal bool, w *fakeWriter, objs ...client.Object) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	state := t.TempDir()
	api := trainingtest.NewAPI(t, nil)
	tools := trainingtest.NewTools(t, api)
	tools.Install(filepath.Join(state, "takecare", "training", training.DefaultName), training.DefaultName, api)
	var out, errOut bytes.Buffer
	env := map[string]string{envState: state, envPath: tools.Bin + systemPath}
	kube := reviewReader(t, objs...)
	diag := "The proxy idle timeout (600 s) is below the pool's 900 s\x1b]8;;x\x07, see RB-014."
	a := &app{stdin: strings.NewReader(stdin), stdout: &out, stderr: &errOut, terminal: terminal, now: time.Now, cliVersion: trainVersion,
		getenv: func(k string) string { return env[k] },
		trainer: func(tr *training.Trainer) {
			tr.NewGround = func(*training.Cluster) (training.Ground, error) { return nil, errors.New("the ground was opened") }
			tr.NewView = func(*training.Cluster) (training.View, error) { return trainView{kube, diag}, nil }
			tr.NewSurveyView = func(*training.Cluster) (training.Reader, error) { return kube, nil }
			tr.NewStarter = func(*training.Cluster, training.Run) (training.Starter, error) {
				return nil, errors.New("the starter was opened")
			}
			tr.NewWriter = func(*training.Cluster) (training.VerdictWriter, error) { w.made = true; return w, nil }
			tr.NewPlants = func(*training.Cluster) (training.Plants, error) { return &fakeFlaw{}, nil }
		}}
	return a, &out, &errOut
}

// verdict prints the investigation, its diagnosis without control
// characters and the scenario's verdict lines, asks on a terminal, and
// records the person's verdict on the investigation in the demo's
// namespace; follow prints and writes nothing.
func TestTrainingVerdictAndFollow(t *testing.T) {
	w := &fakeWriter{}
	a, out, errOut := recordedTraining(t, "x\np\n", true, w)
	if code := a.run(t.Context(), []string{cmdTraining, trainVerdict, "--note", "the memory lead"}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	want := []kubeact.Verdict{{Namespace: training.Namespace, Value: v1alpha1.VerdictPartly, Note: "the memory lead",
		Target: v1alpha1.VerdictTargetRef{Kind: v1alpha1.VerdictOnInvestigation, Name: invName}}}
	if d := cmp.Diff(want, w.verdicts); d != "" {
		t.Errorf("verdicts (-want +got):\n%s", d)
	}
	for _, s := range []string{"investigation doc-1 by Doctor[31m House · TakeCareDoc/doc, alert HighErrorRate[2J: Completed",
		"900 s]8;;x, see RB-014.", "verdict proxy-timeout@1: pass\n  cause network/billing-db-proxy: named\n",
		"[r] right", "in the training cluster: Partly on investigation/doc-1, as " + person} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout lacks %q:\n%s", s, out)
		}
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("control characters reached the terminal: %q", out)
	}

	// Without a terminal, --value.
	w = &fakeWriter{}
	a, _, errOut = recordedTraining(t, "", false, w)
	if code := a.run(t.Context(), []string{cmdTraining, trainVerdict, flagValue, "wrong"}); code != ExitOK || len(w.verdicts) != 1 || w.verdicts[0].Value != v1alpha1.VerdictWrong {
		t.Errorf("exit %d, stderr %s, verdicts %v", code, errOut, w.verdicts)
	}
	// q on the terminal: nothing written, the writer never opened.
	w = &fakeWriter{}
	a, _, errOut = recordedTraining(t, "q\n", true, w)
	if code := a.run(t.Context(), []string{cmdTraining, trainVerdict}); code != ExitError || w.made || !strings.Contains(errOut.String(), "nothing written") {
		t.Errorf("q: exit %d, made %v, stderr %s", code, w.made, errOut)
	}

	// follow: published, ended; nothing written.
	w = &fakeWriter{}
	a, out, errOut = recordedTraining(t, "", false, w)
	if code := a.run(t.Context(), []string{cmdTraining, trainFollow}); code != ExitOK || w.made ||
		!strings.Contains(out.String(), "published by report to on-call") || strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("follow: exit %d, stderr %s, stdout %q", code, errOut, out)
	}
	// Ctrl-C ends follow with exit 0.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a, out, _ = recordedTraining(t, "", false, w)
	if code := a.run(ctx, []string{cmdTraining, trainFollow}); code != ExitOK || !strings.Contains(out.String(), "stopped following") {
		t.Errorf("Ctrl-C: exit %d, %q", code, out)
	}
}

// blockedStdin is a terminal nobody types on: its first read says the
// prompt is waiting, then blocks until the test ends.
type blockedStdin struct {
	waiting chan struct{}
	once    sync.Once
	done    chan struct{}
}

func newBlockedStdin(t *testing.T) *blockedStdin {
	s := &blockedStdin{waiting: make(chan struct{}), done: make(chan struct{})}
	t.Cleanup(func() { close(s.done) })
	return s
}

func (s *blockedStdin) Read([]byte) (int, error) {
	s.once.Do(func() { close(s.waiting) })
	<-s.done
	return 0, io.EOF
}

// Ctrl-C at a prompt (training verdict's, training down's) ends it at
// once, with nothing written or deleted, instead of waiting for a line.
func TestTrainingPromptInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"verdict", []string{cmdTraining, trainVerdict}, "interrupted: nothing written"},
		{"down", []string{cmdTraining, trainDown}, "nothing deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeWriter{}
			a, out, errOut := recordedTraining(t, "", true, w)
			in := newBlockedStdin(t)
			a.stdin = in
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				select {
				case <-in.waiting:
					cancel()
				case <-time.After(10 * time.Second):
				}
			}()
			code := make(chan int, 1)
			go func() { code <- a.run(ctx, tc.args) }()
			select {
			case c := <-code:
				if c != ExitError || w.made || !strings.Contains(errOut.String(), tc.want) {
					t.Errorf("exit %d, writer opened %v, stderr %q, stdout %q", c, w.made, errOut, out)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the prompt did not end on the interrupt")
			}
		})
	}
}
