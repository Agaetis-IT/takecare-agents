// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package training is the takecare command's training ground (spec 13
// §13): the demo of spec 03 on a k3d cluster of the person's own, created
// by the command and recorded in its state directory, installed from the
// released, signed images and charts of the command's own version.
//
// It writes only into that cluster, with that cluster's own kubeconfig:
// through k3d and helm, which it runs with that kubeconfig alone, through
// Ground, whose transport refuses any other API server, and, for the
// person's verdict, through internal/kubeact's write client, fenced the
// same way; a maintenance and a survey are created through Starter, fenced
// to that one record, and the Pisteur's planted flaw is created through
// Planter and deleted through Healer, by its label. follow and verdict read
// through View, survey, ranger and pisteur through views of their own,
// which write nothing.
// It never reads the user's kubeconfig nor changes its current context.
package training

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
)

// Copies of the pins of hack/versions.env at this version; a test keeps
// them equal.
const (
	// K3sImage is the training cluster's node image.
	K3sImage = "rancher/k3s:v1.36.8-k3s1"
	// TestedK3D and TestedHelm are the versions this release is tested
	// with: an older one, down to its floor below, runs with a warning.
	TestedK3D  = "v5.9.0"
	TestedHelm = "v4.3.3"
	// CosignMajor is the cosign line the signatures need.
	CosignMajor = 3
)

// The security floors: an older version is refused. They do not follow the
// pins: one is raised only when an advisory touches what the command does
// itself (the charts' pull, the signature check, the cluster's creation).
const (
	// MinK3D has no advisory behind it: k3d has published none.
	MinK3D = "v5.9.0"
	// MinHelm fixes GHSA-7jrj-346p-74mh, a chart served from Helm's
	// content cache under another chart's digest, and GHSA-57p9-mwjh-ccg7
	// and GHSA-h9jf-x595-f46h, memory exhaustion as a chart is loaded.
	MinHelm = "v4.3.3"
)

// MinDockerMemory is the Docker memory the training needs: the demo needs about 4 GiB idle and 4.89 GiB at its
// peak, during the Guide's bench, the heaviest (AGENTS.md, Docker memory).
const MinDockerMemory = 6 << 30

// Namespace is the demo's release namespace.
const Namespace = "takecare-system"

// ModelKeyEnv names the model key: the takecare command reads it from the
// environment or its settings files (spec 13 §3.7), and hands it to Up.
const ModelKeyEnv = "TAKECARE_MODEL_API_KEY"

// Ground is what the command writes and reads in the training cluster
// through the API. kubeGround is the real one.
type Ground interface {
	// Secrets writes the model key's Secret and the fake forge's material.
	Secrets(ctx context.Context, modelKey []byte, now time.Time) error
	// Apply applies one manifest of the demo.
	Apply(ctx context.Context, manifest []byte) error
	// WaitReady waits for the platform, the connectors, the demo's
	// scenery and its roles to be Ready.
	WaitReady(ctx context.Context, timeout time.Duration) error
	// Reset asks the demo for its reset and waits for it to be Ready.
	Reset(ctx context.Context, now time.Time, timeout time.Duration) error
	// Demo reads the TakeCareDemo.
	Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error)
	// SwitchScenario sets the demo's scenario.
	SwitchScenario(ctx context.Context, scenario string) error
	// StartIncident sets the demo's incident annotation and waits until
	// the demo has put that incident's fault in place.
	StartIncident(ctx context.Context, now time.Time, timeout time.Duration) (*v1alpha1.TakeCareDemo, error)
}

// Trainer runs the training commands on one cluster.
type Trainer struct {
	// Version is the command's own version, v-prefixed.
	Version string
	// Name is the k3d cluster's name.
	Name string
	// Command is the training subcommand the person typed, for messages.
	Command string
	// StateBase is the directory of every cluster's state (StateBase).
	StateBase string
	// Out receives the progress lines.
	Out io.Writer
	// Environ is the person's environment (os.Environ): the binaries get
	// an allow-list of it (baseEnv), and check 0 reads its Docker settings.
	Environ []string
	// Resolve gives the digest a released tag points at.
	Resolve func(ctx context.Context, repo, tag string) (string, error)
	// NewGround opens the API of the training cluster the guard proved.
	NewGround func(*Cluster) (Ground, error)
	// NewView opens it to read only, for follow, verdict and maintenance.
	NewView func(*Cluster) (View, error)
	// NewSurveyView opens it to read the surveys only.
	NewSurveyView func(*Cluster) (Reader, error)
	// NewStarter opens it to create the record of one run.
	NewStarter func(*Cluster, Run) (Starter, error)
	// NewWriter opens it to create the person's verdict.
	NewWriter func(*Cluster) (VerdictWriter, error)
	// NewRangerView opens it to read the Ranger and its counts.
	NewRangerView func(*Cluster) (RangerView, error)
	// NewPisteurView opens it to read the Pisteur only.
	NewPisteurView func(*Cluster) (Reader, error)
	// NewPlants, NewPlanter and NewHealer open it to list the planted
	// flaw's objects, to create those of one check, and to delete them.
	NewPlants  func(*Cluster) (Plants, error)
	NewPlanter func(c *Cluster, check string) (Planter, error)
	NewHealer  func(*Cluster) (Healer, error)
	Now        func() time.Time

	// proven is the cluster whose five checks passed last, nil before:
	// the one RemindPlanted may read.
	proven *Cluster

	// at, when set, is called at the points of lock.go (tests).
	at func(point string)
}

// ErrPrerequisites is the error of a missing prerequisite; its message
// lists them.
var ErrPrerequisites = errors.New("missing prerequisites")

// Install pages named with a missing prerequisite.
var installPages = map[string]string{
	docker: "https://docs.docker.com/get-started/get-docker/",
	k3d:    "https://k3d.io/#installation",
	helm:   "https://helm.sh/docs/intro/install/",
	cosign: "https://docs.sigstore.dev/cosign/system_config/installation/",
}

// The binaries the training runs.
const (
	docker = "docker"
	k3d    = "k3d"
	helm   = "helm"
	cosign = "cosign"
)

// setFlag is Helm's flag for one value.
const setFlag = "--set"

// toolBounds are a tool's security floor and the version this release is
// tested with.
type toolBounds struct{ name, floor, tested string }

// Prerequisites checks Docker (running, with enough memory), k3d, helm and
// cosign, and returns every missing one at once. A k3d or a helm between
// its floor and the version tested passes with a warning.
func (h *host) Prerequisites(ctx context.Context) error {
	return h.prerequisites(ctx, []toolBounds{{k3d, MinK3D, TestedK3D}, {helm, MinHelm, TestedHelm}})
}

func (h *host) prerequisites(ctx context.Context, tools []toolBounds) error {
	var missing, warnings []string
	add := func(tool, why string) {
		missing = append(missing, fmt.Sprintf("  %s: %s (%s)", tool, why, installPages[tool]))
	}
	if out, err := h.docker(ctx, "info", "--format", "{{.MemTotal}}"); err != nil {
		add(docker, "not found or not running")
	} else if mem, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err != nil {
		add(docker, "its memory cannot be read")
	} else if mem < MinDockerMemory {
		add(docker, fmt.Sprintf("%d MiB of memory, the training ground needs at least 6 GiB", mem>>20))
	}
	for _, tool := range tools {
		got, err := h.toolVersion(ctx, tool.name)
		switch {
		case errors.Is(err, errRunDir):
			return err // the state directory's fault, not the tool's
		case err != nil:
			add(tool.name, err.Error())
		case !atLeast(got, tool.floor):
			add(tool.name, fmt.Sprintf("%s is older than %s, the oldest version accepted", got, tool.floor))
		case tool.name == helm && major(got) != major(tool.tested):
			add(tool.name, fmt.Sprintf("%s, the charts are tested with Helm %d", got, major(tool.tested)))
		case !atLeast(got, tool.tested):
			warnings = append(warnings, fmt.Sprintf("warning: %s %s is older than %s, the version this release is tested with", tool.name, got, tool.tested))
		}
	}
	if got, err := h.toolVersion(ctx, cosign); err != nil {
		add(cosign, err.Error())
	} else if major(got) != CosignMajor {
		add(cosign, fmt.Sprintf("%s, the signatures need cosign v%d", got, CosignMajor))
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintln(h.t.Out, w)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w:\n%s", ErrPrerequisites, strings.Join(missing, "\n"))
	}
	return nil
}

// applyDemo applies the TakeCareDemo's manifest. One already there keeps
// the scenario it is on, which incident --scenario chose: put back to the
// manifest's, a running incident would change under the person, and its
// verdict be scored against another scenario.
func applyDemo(ctx context.Context, g Ground) error {
	manifest, err := manifests.FS.ReadFile(manifests.Demo)
	if err != nil {
		return err
	}
	d, err := g.Demo(ctx)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	if err == nil && d.Spec.Scenario != "" {
		var u unstructured.Unstructured
		if err := yaml.Unmarshal(manifest, &u.Object); err != nil {
			return err
		}
		if err := unstructured.SetNestedField(u.Object, d.Spec.Scenario, "spec", "scenario"); err != nil {
			return err
		}
		if manifest, err = yaml.Marshal(u.Object); err != nil {
			return err
		}
	}
	return g.Apply(ctx, manifest)
}

// applyAll applies every manifest of the demo, in file order.
func applyAll(ctx context.Context, g Ground) error {
	entries, err := manifests.FS.ReadDir(".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == manifests.Demo {
			if err := applyDemo(ctx, g); err != nil {
				return fmt.Errorf("apply %s: %w", e.Name(), err)
			}
			continue
		}
		b, err := manifests.FS.ReadFile(e.Name())
		if err != nil {
			return err
		}
		if err := g.Apply(ctx, b); err != nil {
			return fmt.Errorf("apply %s: %w", e.Name(), err)
		}
	}
	return nil
}

// install installs or upgrades one chart from its pulled copy, unless the
// release in place is that chart's verified digest, deployed.
func (t *Trainer) install(ctx context.Context, cluster *Cluster, rec *Record, dir, chart string, s *supply, values []string) error {
	tag := strings.TrimPrefix(t.Version, "v")
	status := cluster.releaseStatus(ctx, chart)
	if way, pending := t.wayOut(chart, status); pending {
		return fmt.Errorf("the release %s is %s, left so by an interrupted install or upgrade (or one still running): helm refuses another one. %s",
			chart, status, way)
	}
	if rec.Charts[chart] == s.charts[chart] && status == "deployed" {
		_, _ = fmt.Fprintf(t.Out, "the chart %s %s is in place\n", chart, tag)
		return nil
	}
	if got, err := treeDigest(filepath.Join(dir, chart)); err != nil || got != s.trees[chart] {
		return errors.Join(fmt.Errorf("the pulled chart %s changed since helm pulled it: not installed, run %s again", chart, t.command("up")), err)
	}
	_, _ = fmt.Fprintf(t.Out, "installing the chart %s %s (%s)\n", chart, tag, s.charts[chart])
	timeout := "10m"
	if chart == "takecare-crds" {
		timeout = "5m"
	}
	args := append([]string{"upgrade", "--install", chart, filepath.Join(dir, chart), "-n", Namespace, "--create-namespace"}, values...)
	args = append(args, "--wait", "--timeout", timeout)
	if _, _, err := cluster.helm(ctx, args...); err != nil {
		return fmt.Errorf("install the chart %s: %w", chart, err)
	}
	if rec.Charts == nil {
		rec.Charts = map[string]string{}
	}
	rec.Charts[chart] = s.charts[chart]
	return t.saveRecord(ctx, rec)
}

// releaseStatus is the status Helm holds for the release (deployed,
// failed, pending-install…), empty when it holds none or cannot say.
func (c *Cluster) releaseStatus(ctx context.Context, release string) string {
	out, _, err := c.helm(ctx, "status", release, "-n", Namespace, "-o", "json")
	if err != nil {
		return ""
	}
	var st struct {
		Info struct {
			Status string `json:"status"`
		} `json:"info"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &st) != nil {
		return ""
	}
	return st.Info.Status
}

// wayOut names, for a release Helm holds pending, the commands that clear
// it in the training cluster: with that cluster's own kubeconfig, never
// run by takecare, which may not tell an interrupted run from one in
// progress. A release never installed is uninstalled; one that was is
// rolled back to its last revision.
func (t *Trainer) wayOut(release, status string) (string, bool) {
	kube := " -n " + Namespace + " --kubeconfig " + shellQuote(t.Kubeconfig())
	switch status {
	case "pending-install":
		return "Once no takecare training up runs, clear it with:\n  helm uninstall " + release + kube +
			"\nthen run takecare training up again (or takecare training down, then up).", true
	case "pending-upgrade", "pending-rollback":
		return "Once no takecare training up runs, clear it with:\n  helm rollback " + release + kube +
			"\nthen run takecare training up again (or takecare training down, then up).", true
	}
	return "", false
}

// shellQuote quotes a path for a command the user is told to run: the
// state directory has a space on macOS (Application Support). Single
// quotes, each one inside closed, escaped and reopened, as POSIX shells
// read them; PowerShell reads a single-quoted path without a quote the same.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// imageTag is the tag value that pins an image by digest: the chart
// renders <registry>/<repository>:<tag>, and a reference with both a tag
// and a digest is pulled by its digest.
func (t *Trainer) imageTag(s *supply, name string) string {
	return strings.TrimPrefix(t.Version, "v") + "@" + s.images[name]
}

func (t *Trainer) crdsValues(s *supply) []string {
	return []string{setFlag, "demo.enabled=true", setFlag, "image.tag=" + t.imageTag(s, "operator")}
}

func (t *Trainer) takecareValues(dir string, s *supply) []string {
	v := []string{"-f", filepath.Join(dir, "takecare", "values-demo.yaml"),
		setFlag, "global.caBundle.configMapName=" + DemoCA}
	for _, im := range images {
		for _, key := range im.values {
			v = append(v, setFlag, key+"="+t.imageTag(s, im.name))
		}
	}
	return v
}

// toolVersion runs k3d's, helm's or cosign's version command and reads the
// first x.y.z.
func (h *host) toolVersion(ctx context.Context, tool string) (string, error) {
	var out []byte
	var err error
	switch tool {
	case helm:
		out, _, err = h.t.runHelm(ctx, nil, "version", "--short")
	case cosign:
		out, err = h.t.cosign(ctx, "version")
	default:
		out, err = h.k3d(ctx, "version")
	}
	if errors.Is(err, errRunDir) {
		return "", err
	}
	if err != nil {
		if _, ok := errors.AsType[*exec.Error](err); ok {
			return "", errors.New("not found in PATH")
		}
		return "", errors.New("its version cannot be read")
	}
	v := findVersion(string(out))
	if v == "" {
		return "", errors.New("its version cannot be read")
	}
	return v, nil
}
