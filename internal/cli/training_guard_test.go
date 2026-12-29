// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/training"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// trainingRows are the training subcommands and the arguments that take
// each to the cluster. A subcommand added to the command table without a
// row here fails the guard's test.
var trainingRows = map[string][]string{
	trainUp:          nil,
	trainIncident:    nil,
	trainFollow:      nil,
	trainVerdict:     {flagValue, valRight},
	trainMaintenance: {flagYes, flagValue, valRight},
	trainSurvey:      {flagNew, flagYes},
	trainRanger:      nil,
	trainPisteur:     {flagPlant, plantMCP03, flagYes},
	trainReset:       nil,
	trainDown:        {flagYes},
}

// trainingRun is a subcommand and its arguments.
type trainingRun struct {
	sub  string
	args []string
}

// trainingRuns are trainingRows', and the other forms of verdict, survey
// and pisteur.
func trainingRuns() []trainingRun {
	runs := make([]trainingRun, 0, 4+len(trainCommands))
	runs = append(runs, trainingRun{trainPisteur, nil}, trainingRun{trainPisteur, []string{flagHeal}},
		trainingRun{trainSurvey, nil}, trainingRun{trainVerdict, []string{flagReview, flagReviewValue, valRight}})
	for _, sub := range trainCommands {
		runs = append(runs, trainingRun{sub, trainingRows[sub]})
	}
	return runs
}

// trainingWaivers are the checks a subcommand does not run in the running
// state this test uses, with the reason. The states of up and down that
// waive another are TestTrainingUpDownStates' rows (internal/training).
var trainingWaivers = map[string]map[string]string{
	trainDown: {
		"3": "down sends no request, so that a broken cluster of its own can still be removed",
		"4": "as check 3",
	},
}

// guardRun is one run of a training subcommand on an installed cluster.
type guardRun struct {
	api         *trainingtest.API
	tools       *trainingtest.Tools
	state, home string
	env         map[string]string
	opened      []string
	stdout      bytes.Buffer
	stderr      bytes.Buffer
}

func newGuardRun(t *testing.T, handler http.Handler) *guardRun {
	t.Helper()
	g := &guardRun{api: trainingtest.NewAPI(t, handler), state: t.TempDir(), home: t.TempDir()}
	g.tools = trainingtest.NewTools(t, g.api)
	g.tools.Install(g.dir(), training.DefaultName, g.api)
	if err := os.Mkdir(filepath.Join(g.home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.home, ".kube", "config"), []byte("current-context: k3d-"+training.DefaultName+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.env = map[string]string{envState: g.state, envPath: g.tools.Bin + systemPath, "HOME": g.home, training.ModelKeyEnv: "x"}
	return g
}

func (g *guardRun) dir() string {
	return filepath.Join(g.state, "takecare", "training", training.DefaultName)
}

func (g *guardRun) run(t *testing.T, r trainingRun) int {
	t.Helper()
	open := func(client string) error { g.opened = append(g.opened, client); return context.Canceled }
	a := &app{stdout: &g.stdout, stderr: &g.stderr, now: time.Now, cliVersion: trainVersion,
		getenv: func(k string) string { return g.env[k] },
		trainer: func(tr *training.Trainer) {
			tr.Resolve = func(context.Context, string, string) (string, error) { return "sha256:" + strings.Repeat("0", 64), nil }
			tr.NewGround = func(*training.Cluster) (training.Ground, error) { return nil, open("ground") }
			tr.NewView = func(*training.Cluster) (training.View, error) { return nil, open("view") }
			tr.NewWriter = func(*training.Cluster) (training.VerdictWriter, error) { return nil, open("writer") }
			tr.NewSurveyView = func(*training.Cluster) (training.Reader, error) { return nil, open("survey view") }
			tr.NewStarter = func(*training.Cluster, training.Run) (training.Starter, error) { return nil, open("starter") }
			tr.NewRangerView = func(*training.Cluster) (training.RangerView, error) { return nil, open("ranger view") }
			tr.NewPisteurView = func(*training.Cluster) (training.Reader, error) { return nil, open("pisteur view") }
			tr.NewPlants = func(*training.Cluster) (training.Plants, error) { return nil, open(openedPlants) }
			tr.NewPlanter = func(*training.Cluster, string) (training.Planter, error) { return nil, open("planter") }
			tr.NewHealer = func(*training.Cluster) (training.Healer, error) { return nil, open("healer") }
		}}
	return a.run(t.Context(), append([]string{cmdTraining, r.sub}, r.args...))
}

// upOwnFiles are what a refused up may leave in the state directory (spec
// 13 §13.6.1, the table test).
func upOwnFiles(path string) bool {
	return path == "guide.lock" || path == "runs.lock" || path == "cache/" || strings.HasPrefix(path, "cache/")
}

// linkedState leaves a link in place of the state directory.
func linkedState(t *testing.T, g *guardRun) {
	target := filepath.Join(t.TempDir(), "documents")
	if err := os.Rename(g.dir(), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, g.dir()); err != nil {
		t.Fatal(err)
	}
}

const onAnotherDocker = "a cluster created on another Docker, no node here"

// createdElsewhere has the record name another Docker endpoint, and leaves
// no node on this one.
func createdElsewhere(t *testing.T, g *guardRun) {
	record := `{"name":"` + training.DefaultName + `","token":"` + trainingtest.Token + `","caDigest":"` + g.api.Digest + `","endpoint":"unix:///run/other.sock"}`
	if err := os.WriteFile(filepath.Join(g.dir(), "record.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	g.tools.Write("nodes", "")
}

// namesTheCommand: the refusal of the row onAnotherDocker says to run again
// the command typed.
func namesTheCommand(t *testing.T, row, sub, stderr string) {
	t.Helper()
	if want := "then run takecare training " + sub + ". If"; row == onAnotherDocker && !strings.Contains(stderr, want) {
		t.Errorf("stderr %q; want %q", stderr, want)
	}
}

// Spec 13 §13.6.1: every training subcommand stops with exit 2 at each of
// the guard's checks, in turn: the check named, no client opened, no
// request but check 4's one read, no binary but the guard's own, and
// nothing written.
func TestTrainingGuardCoversEverySubcommand(t *testing.T) {
	rows := slices.Sorted(maps.Keys(trainingRows))
	var subs []string
	for _, c := range commandTable() {
		if c.name == cmdTraining {
			subs = slices.Sorted(slices.Values(c.subs))
		}
	}
	if len(subs) == 0 || !slices.Equal(rows, subs) {
		t.Fatalf("the guard's rows are %q, the training subcommands %q: give each a row", rows, subs)
	}

	noDemo := http.NotFoundHandler()
	remote := func(name, endpoint string) string {
		return `[{"Name":"` + name + `","Endpoints":{"docker":{"Host":"` + endpoint + `"}}}]`
	}
	for _, tc := range []struct {
		name, check string
		handler     http.Handler
		fail        func(t *testing.T, g *guardRun)
	}{
		{"a tcp DOCKER_HOST", "0", nil, func(_ *testing.T, g *guardRun) { g.env[envDocker] = "tcp://far:2376" }},
		{"an ssh DOCKER_HOST", "0", nil, func(_ *testing.T, g *guardRun) { g.env[envDocker] = "ssh://far" }},
		{"a remote DOCKER_CONTEXT", "0", nil, func(_ *testing.T, g *guardRun) {
			g.env["DOCKER_CONTEXT"] = "far"
			g.tools.Write("context", remote("far", "tcp://far:2376"))
		}},
		{"a remote current context", "0", nil, func(_ *testing.T, g *guardRun) { g.tools.Write("context", remote("far", "ssh://far")) }},
		{"an endpoint that cannot be resolved", "0", nil, func(_ *testing.T, g *guardRun) { g.tools.Write("fail-docker-context", "") }},
		{"an earlier version's record", "1", nil, func(t *testing.T, g *guardRun) {
			if err := os.WriteFile(filepath.Join(g.dir(), "record.json"), []byte(`{"name":"`+training.DefaultName+`","token":"`+trainingtest.Token+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"no record", "1", nil, func(t *testing.T, g *guardRun) {
			if err := os.Remove(filepath.Join(g.dir(), "record.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a state directory that is a link", "1", nil, linkedState},
		{"another owner", "2", nil, func(_ *testing.T, g *guardRun) {
			g.tools.Write("nodes", g.api.Containers("someone-else", trainingtest.Token))
		}},
		{onAnotherDocker, "2", nil, createdElsewhere},
		{"another API server", "3", nil, func(t *testing.T, g *guardRun) {
			another := trainingtest.NewAPI(t, nil)
			g.tools.Write("nodes", another.Containers(trainingtest.Token, trainingtest.Token))
		}},
		{"no demo", "4", noDemo, func(*testing.T, *guardRun) {}},
	} {
		for _, run := range trainingRuns() {
			sub := run.sub
			t.Run(strings.Join(append([]string{tc.name + "/" + sub}, run.args...), " "), func(t *testing.T) {
				g := newGuardRun(t, tc.handler)
				tc.fail(t, g)
				before, home := trainingtest.Files(t, g.dir()), trainingtest.Files(t, g.home)
				code := g.run(t, run)
				if strings.Contains(g.stdout.String()+g.stderr.String(), "reminder") {
					t.Errorf("a reminder after a failed guard: %s", &g.stdout)
				}
				calls, requests := g.tools.Calls(), g.api.Requests()
				if d := cmp.Diff(home, trainingtest.Files(t, g.home)); d != "" {
					t.Errorf("the person's home changed:\n%s", d)
				}
				if len(g.opened) != 0 {
					t.Errorf("opened %q", g.opened)
				}
				if sub == trainDown && tc.name == "an earlier version's record" || trainingWaivers[sub][tc.check] != "" {
					// down removes the cluster, with no request.
					if code != ExitOK || len(requests) != 0 || !slices.Contains(calls, "k3d cluster delete "+training.DefaultName) {
						t.Errorf("exit %d, requests %q, calls %q, stderr %s", code, requests, calls, &g.stderr)
					}
					return
				}
				if want := "check " + tc.check + " of the training guard failed"; code != ExitError || !strings.Contains(g.stderr.String(), want) {
					t.Errorf("exit %d, stderr %q; want 2 and %q", code, &g.stderr, want)
				}
				namesTheCommand(t, tc.name, sub, g.stderr.String())
				var wantRequests []string
				if tc.check == "4" {
					wantRequests = []string{"GET " + trainingtest.DemoPath}
				}
				if d := cmp.Diff(wantRequests, requests); d != "" {
					t.Errorf("requests (-want +got):\n%s", d)
				}
				checkGuardCalls(t, sub, tc.check, calls)
				after := trainingtest.Files(t, g.dir())
				if sub == trainUp && tc.check != "0" {
					for _, files := range []map[string]string{before, after} {
						maps.DeleteFunc(files, func(path, _ string) bool { return upOwnFiles(path) })
					}
				}
				if d := cmp.Diff(before, after); d != "" {
					t.Errorf("the state directory changed (-before +after):\n%s", d)
				}
			})
		}
	}
}

// The known positive of the guard's table: with every check passing, each
// subcommand opens its client, then the reminder's (spec 13 criterion 41),
// a --plant that planted nothing included; --heal does without, and down
// opens none and deletes the cluster.
func TestTrainingSubcommandsPastTheGuard(t *testing.T) {
	for _, run := range trainingRuns() {
		g := newGuardRun(t, nil)
		code := g.run(t, run)
		want := 2
		switch {
		case run.sub == trainDown:
			want = 0
		case slices.Contains(run.args, flagHeal):
			want = 1
		}
		if len(g.opened) != want || want == 2 && g.opened[1] != openedPlants || run.sub == trainDown && code != ExitOK {
			t.Errorf("%s %q on a cluster the guard proves: exit %d, opened %q, stderr %s", run.sub, run.args, code, g.opened, &g.stderr)
		}
	}
}

// checkGuardCalls: before check 0 passed, docker context inspect alone;
// then docker ps too, and for up its prerequisites, its signature checks
// and the kubeconfig it gets from k3d.
func checkGuardCalls(t *testing.T, sub, check string, calls []string) {
	t.Helper()
	allowed := []string{"docker context inspect"}
	if check != "0" {
		allowed = append(allowed, "docker --host "+trainingtest.Endpoint()+" ps --all ")
		if sub == trainUp {
			allowed = append(allowed, "docker --host "+trainingtest.Endpoint()+" info ", "k3d version", "helm version ", "cosign version", "cosign verify ")
			if check == "3" || check == "4" {
				allowed = append(allowed, "k3d kubeconfig write ")
			}
		}
	}
	for _, c := range calls {
		if !slices.ContainsFunc(allowed, func(p string) bool { return strings.HasPrefix(c, p) }) {
			t.Errorf("ran %q", c)
		}
	}
}

// --kubeconfig and --context are refused on every training subcommand,
// before anything runs.
func TestTrainingRefusesKubeconfigFlags(t *testing.T) {
	for _, sub := range trainCommands {
		for _, flag := range []string{kubeconfigArg, "-kubeconfig", "--context=prod", "-context"} {
			g := newGuardRun(t, nil)
			var out, errOut bytes.Buffer
			a := &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: trainVersion, getenv: func(k string) string { return g.env[k] }}
			code := a.run(t.Context(), []string{cmdTraining, sub, flag, "x"})
			if code != ExitError || !strings.Contains(errOut.String(), "is refused: training commands use only their own cluster's kubeconfig") {
				t.Errorf("%s %s: exit %d, %q", sub, flag, code, &errOut)
			}
			if c := g.tools.Calls(); len(c)+len(g.api.Requests()) != 0 {
				t.Errorf("%s %s ran %q", sub, flag, c)
			}
		}
	}
}
