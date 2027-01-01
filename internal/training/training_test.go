// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/training/trainingtest"
)

// Strings the tests of several files name.
const (
	localSocket   = "unix:///var/run/docker.sock"
	noLB          = "no load balancer"
	lbNamed       = "load balancer k3d-x-serverlb"
	moreOrLess    = "more or less than"
	notOurs       = "not the one takecare created"
	openGround    = "ground"
	openView      = "view"
	cmdDown       = "down"
	inspect       = "docker context inspect"
	kubeconfigEnv = "KUBECONFIG"
	helmConfigEnv = "HELM_CONFIG_HOME"
	helmDataEnv   = "HELM_DATA_HOME"
	helmCacheEnv  = "HELM_CACHE_HOME"
	tufRootEnv    = "TUF_ROOT"
)

const (
	testVersion = "v0.6.0"
	// A value shaped like nothing a scanner knows, assembled at run time.
	testModelKey = "model" + "-" + "value-for-tests"
	userKube     = "/home/someone/.kube/config"
	devBuild     = "dev build"
)

// fakeGround records what the commands ask of the cluster's API.
type fakeGround struct {
	calls    []string
	key      []byte
	applied  []string
	waitErr  error
	resetErr error
	// demo is the TakeCareDemo the ground holds; StartIncident puts its
	// fault in place unless incidentErr is set.
	demo        v1alpha1.TakeCareDemo
	incidentErr error
	// demoErr is the read of the TakeCareDemo that fails; scenarios are
	// those the TakeCareDemo was applied with.
	demoErr   error
	scenarios []string
}

func (g *fakeGround) Demo(context.Context) (*v1alpha1.TakeCareDemo, error) {
	g.calls = append(g.calls, demoName)
	if g.demoErr != nil {
		return nil, fmt.Errorf("read the TakeCareDemo: %w", g.demoErr)
	}
	d := g.demo
	return &d, nil
}

func (g *fakeGround) SwitchScenario(_ context.Context, scenario string) error {
	g.calls = append(g.calls, "scenario "+scenario)
	g.demo.Spec.Scenario = scenario
	return nil
}

func (g *fakeGround) StartIncident(_ context.Context, now time.Time, _ time.Duration) (*v1alpha1.TakeCareDemo, error) {
	g.calls = append(g.calls, callIncident)
	if g.incidentErr != nil {
		return nil, g.incidentErr
	}
	g.demo.Status.Phase = v1alpha1.DemoIncidentInProgress
	g.demo.Status.IncidentStartedAt = &metav1.Time{Time: now}
	g.demo.Status.ExpectedAlertWindow = &v1alpha1.TimeWindow{From: metav1.NewTime(now.Add(2 * time.Minute)), To: metav1.NewTime(now.Add(210 * time.Second))}
	d := g.demo
	return &d, nil
}

func (g *fakeGround) Secrets(_ context.Context, key []byte, _ time.Time) error {
	g.calls = append(g.calls, "secrets")
	g.key = key
	return nil
}

func (g *fakeGround) Apply(_ context.Context, m []byte) error {
	var d v1alpha1.TakeCareDemo
	if err := yaml.Unmarshal(m, &d); err != nil {
		return err
	}
	if d.Kind == "TakeCareDemo" {
		g.scenarios = append(g.scenarios, d.Spec.Scenario)
	}
	first, _, _ := strings.Cut(string(bytes.TrimSpace(m)), "\n")
	g.applied = append(g.applied, first)
	g.calls = append(g.calls, "apply")
	return nil
}

func (g *fakeGround) WaitReady(context.Context, time.Duration) error {
	g.calls = append(g.calls, "wait")
	return g.waitErr
}

func (g *fakeGround) Reset(context.Context, time.Time, time.Duration) error {
	g.calls = append(g.calls, callReset)
	if g.resetErr == nil {
		g.demo.Status.Phase = v1alpha1.DemoReady
	}
	return g.resetErr
}

// digestOf is the fake registry's digest of a repository.
func digestOf(repo string) string {
	sum := sha256.Sum256([]byte(repo))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// rig is a Trainer on fake binaries and a fake ground.
type rig struct {
	t      *testing.T
	fake   string // FAKE_DIR
	tr     *Trainer
	ground *fakeGround
	view   *fakeView
	writer *fakeWriter
	// starter starts the runs; the survey's view reads the view's fakeKube.
	starter *fakeStarter
	// plants is the planted flaw's side; the Pisteur is the fakeKube's.
	plants *fakePlants
	ranger *fakeRanger
	out    *bytes.Buffer
	// api is the training cluster's API server, tools the fake binaries.
	api   *trainingtest.API
	tools *trainingtest.Tools
	// opened are the clients opened, each on the guard's result.
	opened []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return newRigOn(t, trainingtest.NewAPI(t, nil))
}

// answering is an API server that gives one answer to every request.
func answering(code int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	})
}

// newRigOn is newRig on the training cluster of api.
func newRigOn(t *testing.T, api *trainingtest.API) *rig {
	t.Helper()
	// The state directory has a space, as macOS's Application Support:
	// every path the tests read back goes through it.
	state := filepath.Join(t.TempDir(), "Application Support")
	tools := trainingtest.NewTools(t, api)
	for _, c := range charts {
		tools.Write("digest-"+c, digestOf(chartRepo(c)))
	}
	startingWait = 200 * time.Millisecond
	t.Cleanup(func() { startingWait = time.Minute })
	r := &rig{t: t, fake: tools.Dir, api: api, tools: tools, ground: &fakeGround{demo: v1alpha1.TakeCareDemo{Spec: v1alpha1.TakeCareDemoSpec{Scenario: scenarioProxy, AppNamespace: testAppNS},
		Status: v1alpha1.TakeCareDemoStatus{Phase: v1alpha1.DemoReady}}},
		view: &fakeView{fakeKube: newFakeKube(t)}, starter: &fakeStarter{}, writer: &fakeWriter{}, plants: &fakePlants{}, ranger: &fakeRanger{}, out: &bytes.Buffer{}}
	r.tr = &Trainer{
		Version: testVersion, Name: DefaultName, StateBase: state, Out: r.out,
		Environ: []string{"PATH=" + tools.Bin + ":/usr/bin:/bin", "KUBECONFIG=" + userKube,
			"HELM_KUBECONTEXT=prod", ModelKeyEnv + "=" + testModelKey},
		Resolve: func(_ context.Context, repo, tag string) (string, error) {
			if tag != "0.6.0" {
				t.Errorf("resolved %s at %q, want the CLI's version", repo, tag)
			}
			return digestOf(repo), nil
		},
		NewGround: func(c *Cluster) (Ground, error) {
			r.open(openGround, c)
			return r.ground, nil
		},
		NewView: func(c *Cluster) (View, error) {
			r.open(openView, c)
			return r.view, nil
		},
		NewWriter: func(c *Cluster) (VerdictWriter, error) {
			r.open("writer", c)
			return r.writer, nil
		},
		NewSurveyView: func(c *Cluster) (Reader, error) {
			r.open("survey view", c)
			return r.view.fakeKube, nil
		},
		NewStarter: func(c *Cluster, run Run) (Starter, error) {
			r.open("starter of "+string(run), c)
			return r.starter, nil
		},
		NewRangerView: func(c *Cluster) (RangerView, error) {
			r.open("ranger view", c)
			return r.ranger, nil
		},
		NewPisteurView: func(c *Cluster) (Reader, error) {
			r.open("pisteur view", c)
			return r.view.fakeKube, nil
		},
		NewPlants: func(c *Cluster) (Plants, error) {
			r.open(openPlants, c)
			return r.plants, r.plants.openErr
		},
		NewPlanter: func(c *Cluster, check string) (Planter, error) {
			r.open("planter of "+check, c)
			r.plants.next = check
			return r.plants, nil
		},
		NewHealer: func(c *Cluster) (Healer, error) {
			r.open(openHealer, c)
			return r.plants, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) },
	}
	return r
}

// open records that a client was opened, which only the guard's result does.
func (r *rig) open(client string, c *Cluster) {
	r.t.Helper()
	if _, address, err := c.config(); err != nil || address != "127.0.0.1:"+r.api.Port {
		r.t.Errorf("%s opened on %q: %v", client, address, err)
	}
	r.opened = append(r.opened, client)
}

// install leaves the rig as after a finished up.
func (r *rig) install() { r.tools.Install(r.tr.dir(), r.tr.Name, r.api) }

// host is the machine, past check 0, with a state directory as up makes it.
func (r *rig) host() *host {
	r.t.Helper()
	if err := os.MkdirAll(r.tr.dir(), 0o700); err != nil {
		r.t.Fatal(err)
	}
	return &host{t: r.tr, endpoint: localSocket}
}

// record is the cluster's record.
func (r *rig) record() *Record {
	r.t.Helper()
	rec, err := r.tr.loadRecord()
	if err != nil {
		r.t.Fatal(err)
	}
	return rec
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // G703: the test's own temporary files
		t.Fatal(err)
	}
}

// calls are the fake binaries' calls, one per line, and forgets them.
func (r *rig) calls() []string { return r.tools.Calls() }

func (r *rig) up() error { return r.tr.Up(r.t.Context(), []byte(testModelKey)) }

func callsTo(calls []string, prefix string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// up on no cluster: the signatures first, then the cluster, the Secrets,
// both charts by digest from their pulled copy, the demo's objects, the
// wait. Never the user's kubeconfig or the model key on a binary.
func TestUpFromNothing(t *testing.T) {
	r := newRig(t)
	if err := r.up(); err != nil {
		t.Fatalf("up: %v\n%s", err, r.out)
	}
	calls := r.calls()
	identity := "--certificate-identity https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v0.6.0 " +
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com "
	verifies := callsTo(calls, "cosign verify ")
	if len(verifies) != len(images)+len(charts) {
		t.Errorf("%d cosign verify calls, want %d", len(verifies), len(images)+len(charts))
	}
	for _, v := range verifies {
		if !strings.HasPrefix(v, "cosign verify "+identity+Registry+"/") || !strings.Contains(v, "@sha256:") {
			t.Errorf("verify call %q: not keyless at the exact tag, by digest", v)
		}
	}
	firstVerify := slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, "cosign verify") })
	create := slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, "k3d cluster create") })
	if create < 0 || firstVerify > create {
		t.Fatalf("the cluster must be created after the signatures verify: %q", calls)
	}
	for _, want := range []string{"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false",
		"--image " + K3sImage, "--runtime-label " + OwnerLabel + "=" + r.record().Token + "@server:*;agent:* ",
		"--runtime-label " + OwnerLabel + "=" + r.record().Token + "@loadbalancer "} {
		if !strings.Contains(calls[create], want) {
			t.Errorf("k3d cluster create %q lacks %q", calls[create], want)
		}
	}
	if !regexp.MustCompile(` --api-port 127\.0\.0\.1:[1-9][0-9]* `).MatchString(calls[create]) {
		t.Errorf("k3d cluster create %q does not publish the API server on 127.0.0.1 alone", calls[create])
	}
	if rec := r.record(); rec.CADigest != r.api.Digest || !rec.DemoInstalled {
		t.Errorf("record %+v, want the CA digest %s and the demo installed", rec, r.api.Digest)
	}
	checkInstalls(t, r, calls)
	if !slices.Equal(r.opened, []string{openGround}) {
		t.Errorf("opened %q, want the ground alone", r.opened)
	}
	if string(r.ground.key) != testModelKey {
		t.Error("the model key did not reach the Secret's request")
	}
	entries, _ := manifests.FS.ReadDir(".")
	if want := []string{"secrets", demoName, "apply"}; !slices.Equal(r.ground.calls[:3], want) || r.ground.calls[len(r.ground.calls)-1] != "wait" ||
		len(r.ground.applied) != 1+len(entries) {
		t.Errorf("ground calls %q, applied %d manifests", r.ground.calls, len(r.ground.applied))
	}
	checkNoLeaks(t, r, calls)
	if strings.Contains(r.out.String(), testModelKey) {
		t.Error("the model key was printed")
	}
	// The path has a space: quoted in the command the user is told to run.
	if want := "takecare status --kubeconfig '" + r.tr.Kubeconfig() + "'   shows it"; !strings.Contains(r.out.String(), want) {
		t.Errorf("the ready message lacks %q:\n%s", want, r.out)
	}
	if fi, err := os.Stat(r.tr.Kubeconfig()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the training kubeconfig: %v, %v", fi, err)
	}

	// Run again: nothing created, nothing installed.
	r.ground.calls = nil
	if err := r.up(); err != nil {
		t.Fatalf("second up: %v", err)
	}
	again := r.calls()
	if n := len(callsTo(again, "k3d cluster create")) + len(callsTo(again, "helm upgrade")); n != 0 {
		t.Errorf("second up created or installed: %q", again)
	}
	if !strings.Contains(r.out.String(), "the chart takecare 0.6.0 is in place") {
		t.Errorf("second up did not report what is in place:\n%s", r.out)
	}
}

// checkInstalls: both charts from their pulled copy, with the training
// kubeconfig, every image by its verified digest.
func checkInstalls(t *testing.T, r *rig, calls []string) {
	t.Helper()
	installs := callsTo(calls, "helm upgrade --install ")
	if len(installs) != 2 || !strings.Contains(installs[0], "takecare-crds") || !strings.Contains(installs[1], " takecare ") {
		t.Fatalf("helm installs %q", installs)
	}
	kube := "--kubeconfig " + filepath.Join(r.tr.dir(), runPrefix)
	operator := "0.6.0@" + digestOf(imageRepo("operator"))
	if !strings.Contains(installs[0], kube) || !strings.Contains(installs[0], "image.tag="+operator) {
		t.Errorf("crds install %q: want its own kubeconfig and the operator by digest", installs[0])
	}
	for _, im := range images {
		for _, key := range im.values {
			if want := key + "=0.6.0@" + digestOf(imageRepo(im.name)); !strings.Contains(installs[1], want) {
				t.Errorf("takecare install lacks %s", want)
			}
		}
	}
	if !strings.Contains(installs[1], filepath.Join(r.tr.dir(), "charts", "takecare", "values-demo.yaml")) {
		t.Errorf("takecare install %q: not the pulled chart's demo profile", installs[1])
	}
}

// checkNoLeaks: neither the user's kube settings nor the model key reach
// a binary, which gets the training kubeconfig instead.
func checkNoLeaks(t *testing.T, r *rig, calls []string) {
	t.Helper()
	env, _ := os.ReadFile(filepath.Join(r.fake, "env"))
	for _, leak := range []string{testModelKey, userKube, "HELM_KUBECONTEXT"} {
		if bytes.Contains(env, []byte(leak)) {
			t.Errorf("a binary's environment holds %q", leak)
		}
		for _, c := range calls {
			if strings.Contains(c, leak) {
				t.Errorf("a binary's arguments hold %q: %q", leak, c)
			}
		}
	}
	for line := range strings.Lines(string(env)) {
		if kube, ok := strings.CutPrefix(line, "KUBECONFIG="); ok && !strings.HasPrefix(kube, filepath.Join(r.tr.dir(), runPrefix)) {
			t.Errorf("a binary got the kubeconfig %q, not one of its run directory", kube)
		}
	}
}

// notVerified ends the refusal of a signature that names another digest.
const notVerified = "nothing installed"

// What up refuses before it creates or installs anything.
func TestUpRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(r *rig)
		want  string
	}{
		{"pseudo-version", func(r *rig) { r.tr.Version = "v0.6.1-0.20261130120000-0123456789ab" }, devBuild},
		{"devel", func(r *rig) { r.tr.Version = "(devel)" }, devBuild},
		{"a cluster takecare did not create", func(r *rig) { r.tools.Write("nodes", r.api.Containers("", "")) }, "did not create"},
		{"one image does not verify", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-bad"), imageRepo("mcp-map")+"\n")
		}, "does not verify"},
		{"one chart does not verify", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-bad"), chartRepo("takecare")+"\n")
		}, "does not verify"},
		{"cosign verified nothing", func(r *rig) { writeFile(r.t, filepath.Join(r.fake, "cosign-empty"), "") }, "verified nothing"},
		{"a payload without a digest", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-payload"), `[{"critical":{"image":{}}}]`)
		}, notVerified},
		{"a payload with an empty digest", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-payload"), `[{"critical":{"image":{"docker-manifest-digest":""}}}]`)
		}, notVerified},
		{"a payload without critical", func(r *rig) { writeFile(r.t, filepath.Join(r.fake, "cosign-payload"), `[{}]`) }, notVerified},
		{"a payload with another digest", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-payload"), `[{"critical":{"image":{"docker-manifest-digest":"`+digestOf("another")+`"}}}]`)
		}, notVerified},
		{"one good payload and one without a digest", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "cosign-payload"), `[{"critical":{"image":{"docker-manifest-digest":"@DIGEST@"}}},{"critical":{"image":{}}}]`)
		}, notVerified},
		{"resolve fails", func(r *rig) {
			r.tr.Resolve = func(context.Context, string, string) (string, error) { return "", errors.New("registry down") }
		}, "registry down"},
		{"helm pulls another digest", func(r *rig) {
			writeFile(r.t, filepath.Join(r.fake, "digest-takecare"), digestOf("another"))
		}, "another digest"},
		{"no model key", func(r *rig) {}, ModelKeyEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			tc.setup(r)
			key := []byte(testModelKey)
			if tc.name == "no model key" {
				key = nil
			}
			err := r.tr.Up(t.Context(), key)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("up: %v, want %q", err, tc.want)
			}
			calls := r.calls()
			if n := len(callsTo(calls, "helm upgrade")); n != 0 {
				t.Errorf("installed: %q", calls)
			}
			if tc.name != "helm pulls another digest" && len(callsTo(calls, "k3d cluster create")) != 0 {
				t.Errorf("created a cluster: %q", calls)
			}
			if tc.want == devBuild && len(calls) != 0 {
				t.Errorf("a dev build ran %q", calls)
			}
			if strings.Contains(err.Error(), testModelKey) {
				t.Error("the error holds the model key")
			}
		})
	}
}

// Each missing or old prerequisite is named, with its install page, all
// at once.
func TestPrerequisites(t *testing.T) {
	r := newRig(t)
	writeFile(t, filepath.Join(r.fake, "docker-mem"), "5368709120")
	writeFile(t, filepath.Join(r.fake, "k3d-version"), "v5.8.3")
	writeFile(t, filepath.Join(r.fake, "helm-version"), "v3.19.0+g1234")
	writeFile(t, filepath.Join(r.fake, "cosign-version"), "v2.6.1")
	err := r.host().Prerequisites(t.Context())
	if !errors.Is(err, ErrPrerequisites) {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{"docker: 5120 MiB", "k3d: v5.8.3 is older than v5.9.0", "helm: v3.19.0 is older than v4.3.3",
		"cosign: v2.6.1, the signatures need cosign v3", installPages["docker"], installPages["k3d"], installPages["helm"], installPages["cosign"]} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}

	r = newRig(t)
	writeFile(t, filepath.Join(r.fake, "helm-version"), "v5.0.0")
	writeFile(t, filepath.Join(r.fake, "fail-docker-info"), "")
	r.tr.Environ = append(r.tr.Environ, "PATH=") // the last PATH wins: cosign and k3d are not found
	err = r.host().Prerequisites(t.Context())
	for _, want := range []string{"docker: not found or not running", "k3d: not found in PATH", "cosign: not found in PATH"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}

	r = newRig(t)
	writeFile(t, filepath.Join(r.fake, "helm-version"), "v5.0.0")
	if err := r.host().Prerequisites(t.Context()); err == nil || !strings.Contains(err.Error(), "tested with Helm 4") {
		t.Errorf("helm 5: %v", err)
	}
	r = newRig(t)
	if err := r.host().Prerequisites(t.Context()); err != nil {
		t.Errorf("all present: %v", err)
	}
}

// A state directory where no run directory can be made is named as such,
// not as a tool whose version cannot be read.
func TestPrerequisitesWithoutRunDirectory(t *testing.T) {
	r := newRig(t)
	h := r.host()
	if err := os.Mkdir(r.tr.runsLockPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	err := h.Prerequisites(t.Context())
	if !errors.Is(err, errRunDir) || errors.Is(err, ErrPrerequisites) || !strings.Contains(err.Error(), runsLockFile) {
		t.Errorf("got %v", err)
	}
}

// What a tool prints on stderr is quoted line by line under its name,
// without its control characters.
func TestToolStderrIsQuoted(t *testing.T) {
	r := newRig(t)
	r.tools.Write("fail-docker-ps", "")
	_, err := r.host().containers(t.Context())
	if err == nil || !strings.HasSuffix(err.Error(), "exit status 1:\n  docker| docker failed on purpose\n  docker| takecare: a [2Jsecond line\n  docker| and a third") {
		t.Errorf("got %v", err)
	}
}

// changingGround changes a pulled chart while up applies the demo, between
// the two installs.
type changingGround struct {
	*fakeGround
	file string
}

func (g changingGround) Apply(ctx context.Context, manifest []byte) error {
	return errors.Join(os.WriteFile(g.file, []byte("changed"), 0o600), g.fakeGround.Apply(ctx, manifest))
}

func TestUpRefusesAChangedChart(t *testing.T) {
	r := newRig(t)
	r.tr.NewGround = func(*Cluster) (Ground, error) {
		return changingGround{r.ground, filepath.Join(r.tr.dir(), "charts", "takecare", "values-demo.yaml")}, nil
	}
	if err := r.up(); err == nil || !strings.Contains(err.Error(), "the pulled chart takecare changed since helm pulled it: not installed") {
		t.Errorf("up: %v", err)
	}
	if c := callsTo(r.calls(), "helm upgrade"); len(c) != 1 || !strings.Contains(c[0], "takecare-crds") {
		t.Errorf("installs %q, want the first chart's only", c)
	}
}

// Each side of both bounds of k3d and helm (spec 13 §13.2): below the
// floor, refused; from the floor to the version tested, accepted with a
// warning naming that version; from there on, accepted with none. The
// bounds are the test's own, apart whatever the pins are.
func TestPrerequisitesToolBounds(t *testing.T) {
	bounds := []toolBounds{{k3d, "v5.9.0", "v5.10.1"}, {helm, "v4.3.3", "v4.5.0"}}
	const refused, warned, silent = "refused", "warned", "silent"
	for _, tc := range []struct{ tool, version, want string }{
		{k3d, "v5.8.9", refused}, {k3d, "v5.9.0", warned}, {k3d, "v5.10.0", warned}, {k3d, "v5.10.1", silent}, {k3d, "v5.11.0", silent},
		{helm, "v4.3.2", refused}, {helm, "v4.3.3", warned}, {helm, "v4.4.9", warned}, {helm, "v4.5.0", silent}, {helm, "v4.5.1", silent},
		{helm, "v5.0.0", refused},
	} {
		t.Run(tc.tool+" "+tc.version, func(t *testing.T) {
			r := newRig(t)
			versions := map[string]string{}
			for _, b := range bounds {
				versions[b.name] = b.tested
			}
			tested := versions[tc.tool]
			versions[tc.tool] = tc.version
			for tool, v := range versions {
				writeFile(t, filepath.Join(r.fake, tool+"-version"), v)
			}
			err := r.host().prerequisites(t.Context(), bounds)
			if (err != nil) != (tc.want == refused) || err != nil && (!errors.Is(err, ErrPrerequisites) || !strings.Contains(err.Error(), tc.tool+": "+tc.version)) {
				t.Errorf("got %v, want %s", err, tc.want)
			}
			out := ""
			if tc.want == warned {
				out = "warning: " + tc.tool + " " + tc.version + " is older than " + tested + ", the version this release is tested with\n"
			}
			if r.out.String() != out {
				t.Errorf("printed %q, want %q", r.out, out)
			}
		})
	}
}

// down and reset act only on the cluster takecare recorded, whose nodes
// carry its token; down names what it deletes and counts its nodes.
func TestDownAndReset(t *testing.T) {
	yes := func(string) bool { return true }

	r := newRig(t)
	if err := r.tr.Down(t.Context(), yes); err == nil || !strings.Contains(err.Error(), "no training cluster") {
		t.Errorf("down without a record: %v", err)
	}
	if err := r.tr.Reset(t.Context()); err == nil || !strings.Contains(err.Error(), "no training cluster") {
		t.Errorf("reset without a record: %v", err)
	}
	if len(callsTo(r.calls(), "k3d cluster delete")) != 0 {
		t.Error("deleted a cluster takecare did not record")
	}

	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	r.calls()
	if err := r.tr.Reset(t.Context()); err != nil || r.ground.calls[len(r.ground.calls)-1] != callReset {
		t.Errorf("reset: %v, %q", err, r.ground.calls)
	}

	// Another cluster of the same name, nodes without our token.
	nodes, _ := os.ReadFile(filepath.Join(r.fake, "nodes"))
	r.tools.Write("nodes", r.api.Containers("someone-else", "someone-else"))
	for name, run := range map[string]func() error{
		cmdDown:   func() error { return r.tr.Down(t.Context(), yes) },
		callReset: func() error { return r.tr.Reset(t.Context()) },
		"up":      r.up,
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), notOurs) {
			t.Errorf("%s on a cluster not ours: %v", name, err)
		}
	}
	if c := r.calls(); len(callsTo(c, "k3d cluster delete"))+len(callsTo(c, "helm upgrade")) != 0 {
		t.Errorf("acted on a cluster not ours: %q", c)
	}
	writeFile(t, filepath.Join(r.fake, "nodes"), string(nodes))

	var asked string
	if err := r.tr.Down(t.Context(), func(what string) bool { asked = what; return false }); err == nil {
		t.Error("down went on without the confirmation")
	}
	if !strings.Contains(asked, "the k3d cluster takecare-training (2 node containers)") || !strings.Contains(asked, r.tr.dir()) {
		t.Errorf("down asked %q", asked)
	}
	if len(callsTo(r.calls(), "k3d cluster delete")) != 0 {
		t.Error("deleted without the confirmation")
	}
	if err := r.tr.Down(t.Context(), yes); err != nil {
		t.Fatal(err)
	}
	if c := callsTo(r.calls(), "k3d cluster delete"); !slices.Equal(c, []string{"k3d cluster delete takecare-training"}) {
		t.Errorf("delete calls %q", c)
	}
	if _, err := os.Stat(r.tr.dir()); !os.IsNotExist(err) {
		t.Errorf("the state directory is still there: %v", err)
	}
}

// A recorded cluster one of whose server or agent nodes carries no owner
// label at all is not ours either: every command refuses it, and nothing
// is deleted or installed.
func TestNodeWithoutOwnerLabel(t *testing.T) {
	yes := func(string) bool { return true }
	for _, missing := range []string{roleServer, "agent"} {
		t.Run(missing, func(t *testing.T) {
			r := newRig(t)
			if err := r.up(); err != nil {
				t.Fatal(err)
			}
			nodes := r.api.Containers(r.record().Token, r.record().Token)
			r.tools.Write("nodes", strings.Replace(nodes, missing+"\t"+r.record().Token, missing+"\t", 1))
			r.calls()
			for name, run := range map[string]func() error{
				"up":      r.up,
				cmdDown:   func() error { return r.tr.Down(t.Context(), yes) },
				callReset: func() error { return r.tr.Reset(t.Context()) },
			} {
				if err := run(); err == nil || !strings.Contains(err.Error(), notOurs) {
					t.Errorf("%s with a %s node without the owner label: %v", name, missing, err)
				}
			}
			c := r.calls()
			if n := len(callsTo(c, "k3d cluster delete")) + len(callsTo(c, "k3d cluster create")) + len(callsTo(c, "helm upgrade")); n != 0 {
				t.Errorf("acted on a cluster not proven ours: %q", c)
			}
			if _, err := os.Stat(r.tr.dir()); err != nil {
				t.Errorf("the state directory was removed: %v", err)
			}
		})
	}
}

// A record whose cluster is gone: up creates it again under the same
// token, down only removes the state.
func TestRecordWithoutCluster(t *testing.T) {
	r := newRig(t)
	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	rec, _ := r.tr.loadRecord()
	_ = os.Remove(filepath.Join(r.fake, "nodes"))
	r.calls()
	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	c := r.calls()
	if len(callsTo(c, "k3d cluster create")) != 1 || len(callsTo(c, "helm upgrade")) != 2 {
		t.Errorf("up on a vanished cluster: %q", c)
	}
	if again, _ := r.tr.loadRecord(); again.Token != rec.Token {
		t.Error("the token changed")
	}
	_ = os.Remove(filepath.Join(r.fake, "nodes"))
	if err := r.tr.Down(t.Context(), func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if len(callsTo(r.calls(), "k3d cluster delete")) != 0 {
		t.Error("deleted a cluster that has no node")
	}
}

// A record whose cluster lost its nodes but kept a container (an orphan
// k3d load balancer): up names it and stops, down names it and leaves it.
func TestRecordWithOrphanContainers(t *testing.T) {
	r := newRig(t)
	if err := r.up(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.fake, "nodes"), "k3d-takecare-training-serverlb\trunning\tloadbalancer\t\t"+trainingtest.Made)
	r.calls()
	err := r.up()
	if err == nil || !strings.Contains(err.Error(), "no server or agent node") || !strings.Contains(err.Error(), "k3d-takecare-training-serverlb") {
		t.Fatalf("up with only an orphan container: %v", err)
	}
	c := r.calls()
	if n := len(callsTo(c, "k3d cluster create")) + len(callsTo(c, "k3d cluster delete")) + len(callsTo(c, "k3d kubeconfig write")) + len(callsTo(c, "helm upgrade")); n != 0 {
		t.Errorf("up acted on an orphan: %q", c)
	}
	var asked string
	if err := r.tr.Down(t.Context(), func(what string) bool { asked = what; return true }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "k3d-takecare-training-serverlb stay") {
		t.Errorf("down asked %q", asked)
	}
	if c := r.calls(); len(callsTo(c, "k3d cluster delete"))+len(callsTo(c, "docker rm")) != 0 {
		t.Errorf("down deleted an orphan: %q", c)
	}
}

func TestCheckNameAndVersions(t *testing.T) {
	for name, ok := range map[string]bool{
		DefaultName: true, "a": true, "t1-x": true, "": false, "-a": false, "A": false, "a_b": false,
		strings.Repeat("a", 32): true, strings.Repeat("a", 33): false, "../x": false,
	} {
		if err := CheckName(name); (err == nil) != ok {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	for v, ok := range map[string]bool{
		"v0.6.0": true, "v1.12.3-rc.2": true, "0.6.0": false, "v0.6.0-rc.0": false, "(devel)": false, "unknown": false,
		"v0.6.1-0.20261130120000-0123456789ab": false, "v0.6.0+dirty": false,
	} {
		if releaseVersion.MatchString(v) != ok {
			t.Errorf("release version %q: want %v", v, ok)
		}
	}
	for _, tc := range []struct {
		got, min string
		want     bool
	}{{MinK3D, MinK3D, true}, {"v5.10.0", MinK3D, true}, {"v5.8.9", MinK3D, false}, {"v6.0.0", MinK3D, true}, {"v4.3.0", MinHelm, false}} {
		if atLeast(tc.got, tc.min) != tc.want {
			t.Errorf("atLeast(%s, %s) != %v", tc.got, tc.min, tc.want)
		}
	}
	if v := findVersion("  ____\nGitVersion:    v3.1.6\nGitCommit: 1.2.3.4"); v != "v3.1.6" {
		t.Errorf("cosign version read as %q", v)
	}
}

func TestStateBase(t *testing.T) {
	env := map[string]string{"XDG_STATE_HOME": "/s"}
	got, err := StateBase(func(k string) string { return env[k] })
	if err != nil || got != filepath.Join("/s", "takecare", "training") {
		t.Errorf("got %q, %v", got, err)
	}
	env["XDG_STATE_HOME"] = "relative"
	if _, err := StateBase(func(k string) string { return env[k] }); err == nil {
		t.Error("a relative XDG_STATE_HOME was taken")
	}
}

// Spec 13 §13.1, no file outside the state directory: Helm's homes and
// cosign's TUF cache, under the user's home by default or by the user's
// own settings, are set under the training cluster's state directory for
// every binary, and no Helm or Sigstore location points at the home.
func TestCachesInTheStateDirectory(t *testing.T) {
	const home = "/home/someone"
	r := newRig(t)
	r.tr.Environ = append(r.tr.Environ, "HOME="+home, "HELM_CACHE_HOME="+home+"/.cache/helm",
		"HELM_CONFIG_HOME="+home+"/.config/helm", "HELM_DATA_HOME="+home+"/.local/share/helm",
		"HELM_REGISTRY_CONFIG="+home+"/.config/helm/registry/config.json", "HELM_REPOSITORY_CACHE="+home+"/.cache/helm/repository",
		"HELM_REPOSITORY_CONFIG="+home+"/.config/helm/repositories.yaml", "HELM_PLUGINS="+home+"/.local/share/helm/plugins",
		"TUF_ROOT="+home+"/.sigstore/root")
	if err := r.up(); err != nil {
		t.Fatalf("up: %v\n%s", err, r.out)
	}
	env, err := os.ReadFile(filepath.Join(r.fake, "env"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{helmCacheEnv: false, helmConfigEnv: false, helmDataEnv: false, tufRootEnv: false}
	for line := range strings.Lines(string(env)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		if !strings.HasPrefix(k, "HELM_") && !strings.HasPrefix(k, "TUF_") && !strings.HasPrefix(k, "SIGSTORE_") {
			continue
		}
		if strings.Contains(v, home) {
			t.Errorf("a binary got %s=%s, under the user's home", k, v)
		}
		if _, ok := want[k]; ok {
			want[k] = true
			if !strings.HasPrefix(v, r.tr.dir()+string(filepath.Separator)) {
				t.Errorf("a binary got %s=%s, not under the state directory %s", k, v, r.tr.dir())
			}
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("no binary got %s", k)
		}
	}
}

// Ctrl-C during up: the interrupt is forwarded to helm, which records its
// release failed and ends, instead of being killed with its release left
// pending-install, which would block the next up. The fake helm records
// the release failed only when it gets the interrupt.
func TestUpInterruptedForwardsTheInterruptToHelm(t *testing.T) {
	r := newRig(t)
	writeFile(t, filepath.Join(r.fake, "helm-hang"), "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		defer cancel()
		for range 1000 {
			if _, err := os.Stat(filepath.Join(r.fake, "helm-started")); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("helm upgrade never started")
	}()
	start := time.Now()
	if err := r.tr.Up(ctx, []byte(testModelKey)); err == nil {
		t.Fatal("an interrupted up succeeded")
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("up took %s to end after the interrupt", d)
	}
	if _, err := os.Stat(filepath.Join(r.fake, "helm-interrupted")); err != nil {
		t.Error("helm did not get the interrupt: it was killed")
	}
	if b, _ := os.ReadFile(filepath.Join(r.fake, "release-takecare-crds")); strings.TrimSpace(string(b)) != "failed" {
		t.Errorf("the release is %q after the interrupt, want failed", strings.TrimSpace(string(b)))
	}
}

// A release Helm holds pending (an install or upgrade killed before it
// ended, or one still running): up stops before the install helm would
// refuse, names the commands that clear it, with the training cluster's
// own kubeconfig, and runs none of them itself.
func TestUpOnAPendingRelease(t *testing.T) {
	for status, way := range map[string]string{
		"pending-install":  "helm uninstall takecare -n " + Namespace + " --kubeconfig ",
		"pending-upgrade":  "helm rollback takecare -n " + Namespace + " --kubeconfig ",
		"pending-rollback": "helm rollback takecare -n " + Namespace + " --kubeconfig ",
	} {
		t.Run(status, func(t *testing.T) {
			r := newRig(t)
			if err := r.up(); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(r.fake, "release-takecare"), status+"\n")
			r.calls()
			err := r.up()
			if err == nil || !strings.Contains(err.Error(), "the release takecare is "+status) ||
				!strings.Contains(err.Error(), way+"'"+r.tr.Kubeconfig()+"'\n") {
				t.Fatalf("up on a %s release: %v", status, err)
			}
			for _, c := range r.calls() {
				for _, verb := range []string{"helm upgrade", "helm uninstall", "helm rollback", "helm delete", "k3d cluster delete"} {
					if strings.HasPrefix(c, verb) {
						t.Errorf("up ran %q on a pending release", c)
					}
				}
			}
		})
	}
}

// A quoted path reads back as itself in a POSIX shell: spaces, quotes,
// dollars and backslashes included.
func TestShellQuote(t *testing.T) {
	for _, p := range []string{
		"/Users/x/Library/Application Support/takecare/training/takecare-training/kubeconfig",
		"/tmp/it's here/kubeconfig", "/tmp/$HOME `id` \\n/'kube'", "",
	} {
		out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", "printf %s "+shellQuote(p)).Output() //nolint:gosec // G204: the test's own paths, quoted by the code under test
		if err != nil || string(out) != p {
			t.Errorf("sh read %q back as %q (%v)", p, out, err)
		}
	}
}
