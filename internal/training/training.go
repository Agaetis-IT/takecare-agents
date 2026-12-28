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
// same way. follow and verdict read through View, which writes nothing.
// It never reads the user's kubeconfig nor changes its current context.
package training

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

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
	// StateBase is the directory of every cluster's state (StateBase).
	StateBase string
	// Out receives the progress lines.
	Out io.Writer
	// Environ is the environment the binaries run in (os.Environ): the
	// command removes the user's kube settings and the model key from it.
	Environ []string
	// Resolve gives the digest a released tag points at.
	Resolve func(ctx context.Context, repo, tag string) (string, error)
	// NewGround opens the training cluster's API from its kubeconfig.
	NewGround func(kubeconfig string) (Ground, error)
	// NewView opens it to read only, for follow and verdict.
	NewView func(kubeconfig string) (View, error)
	// NewWriter opens it to create the person's verdict.
	NewWriter func(kubeconfig string) (VerdictWriter, error)
	Now       func() time.Time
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
func (t *Trainer) Prerequisites(ctx context.Context) error {
	return t.prerequisites(ctx, []toolBounds{{k3d, MinK3D, TestedK3D}, {helm, MinHelm, TestedHelm}})
}

func (t *Trainer) prerequisites(ctx context.Context, tools []toolBounds) error {
	var missing, warnings []string
	add := func(tool, why string) {
		missing = append(missing, fmt.Sprintf("  %s: %s (%s)", tool, why, installPages[tool]))
	}
	if out, err := t.run(ctx, docker, "info", "--format", "{{.MemTotal}}"); err != nil {
		add(docker, "not found or not running")
	} else if mem, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err != nil {
		add(docker, "its memory cannot be read")
	} else if mem < MinDockerMemory {
		add(docker, fmt.Sprintf("%d MiB of memory, the training ground needs at least 6 GiB", mem>>20))
	}
	for _, tool := range tools {
		args := []string{"version"}
		if tool.name == helm {
			args = append(args, "--short")
		}
		got, err := t.toolVersion(ctx, tool.name, args...)
		switch {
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
	if got, err := t.toolVersion(ctx, cosign, "version"); err != nil {
		add(cosign, err.Error())
	} else if major(got) != CosignMajor {
		add(cosign, fmt.Sprintf("%s, the signatures need cosign v%d", got, CosignMajor))
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintln(t.Out, w)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w:\n%s", ErrPrerequisites, strings.Join(missing, "\n"))
	}
	return nil
}

// Up creates the cluster when it is not there, checks the signatures,
// installs the charts by digest and the demo's objects, and waits for the
// demo to be Ready. Run again, it changes nothing that is current.
func (t *Trainer) Up(ctx context.Context, modelKey []byte) error {
	if !releaseVersion.MatchString(t.Version) {
		return ErrDevBuild
	}
	if err := t.Prerequisites(ctx); err != nil {
		return err
	}
	if len(modelKey) == 0 {
		return fmt.Errorf("%s is not set: set it in the environment, or in the settings file --env-file names or your user settings file (takecare config view shows them)", ModelKeyEnv)
	}
	s, err := t.verifySupply(ctx)
	if err != nil {
		return err
	}
	rec, err := t.cluster(ctx)
	if err != nil {
		return err
	}
	g, err := t.NewGround(t.Kubeconfig())
	if err != nil {
		return err
	}
	if err := g.Secrets(ctx, modelKey, t.Now()); err != nil {
		return err
	}
	dir, err := t.pullCharts(ctx, s)
	if err != nil {
		return err
	}
	if err := t.install(ctx, rec, dir, "takecare-crds", s, t.crdsValues(s)); err != nil {
		return err
	}
	demo, err := manifests.FS.ReadFile(manifests.Demo)
	if err != nil {
		return err
	}
	// The TakeCareDemo before the operator: its controller writes the
	// corpora the corpus servers need to be ready.
	if err := g.Apply(ctx, demo); err != nil {
		return err
	}
	if err := t.install(ctx, rec, dir, "takecare", s, t.takecareValues(dir, s)); err != nil {
		return err
	}
	if err := applyAll(ctx, g); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "waiting for the platform, the connectors, the scenery and the roles to be Ready")
	if err := g.WaitReady(ctx, 10*time.Minute); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(t.Out, "the training ground %s is ready (%s). Its kubeconfig: %s\n"+
		"  takecare status --kubeconfig %s   shows it\n"+
		"  takecare training incident         starts the incident of the demo's scenario\n"+
		"  takecare training reset            brings the demo back to its healthy state\n"+
		"  takecare training down             deletes it\n",
		t.Name, t.Version, t.Kubeconfig(), shellQuote(t.Kubeconfig()))
	return nil
}

// Reset restores the demo's state (spec 03) on the cluster it created.
func (t *Trainer) Reset(ctx context.Context) error {
	if err := t.ours(ctx); err != nil {
		return err
	}
	g, err := t.NewGround(t.Kubeconfig())
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "resetting: the workloads healthy, the investigations of the demo's namespace deleted")
	if err := g.Reset(ctx, t.Now(), 3*time.Minute); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(t.Out, "the demo is Ready")
	return nil
}

// Down deletes the cluster it created and its state directory, after
// confirm agreed to what it names.
func (t *Trainer) Down(ctx context.Context, confirm func(what string) bool) error {
	rec, err := t.loadRecord()
	if err != nil {
		return t.notOurs(err)
	}
	n, others, err := t.owned(ctx, rec)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("the k3d cluster %s (%d node containers) and the state directory %s", t.Name, n, t.dir())
	if n == 0 {
		what = fmt.Sprintf("the state directory %s (the cluster %s has no node left)", t.dir(), t.Name)
		if len(others) > 0 {
			// Not nodes takecare can prove it owns: named, never deleted.
			what += fmt.Sprintf("; the containers %s stay: remove them yourself (docker rm -f %s)",
				strings.Join(others, ", "), strings.Join(others, " "))
		}
	}
	if !confirm(what) {
		return errors.New("nothing deleted")
	}
	if n > 0 {
		if _, err := t.run(ctx, k3d, "cluster", "delete", t.Name); err != nil {
			return fmt.Errorf("delete the k3d cluster %s: %w", t.Name, err)
		}
	}
	if err := os.RemoveAll(t.dir()); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(t.Out, "deleted %s\n", what)
	return nil
}

// notOurs words a missing record as the refusal it is.
func (t *Trainer) notOurs(err error) error {
	if errors.Is(err, errNoRecord) {
		return fmt.Errorf("no training cluster %s was created by takecare (no record in %s): nothing done", t.Name, t.dir())
	}
	return err
}

// cluster makes sure the cluster is there and ours, creating it when no
// cluster of that name exists, and writes its kubeconfig.
func (t *Trainer) cluster(ctx context.Context) (*Record, error) {
	rec, err := t.loadRecord()
	if err != nil && !errors.Is(err, errNoRecord) {
		return nil, err
	}
	n, err := t.nodes(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case rec == nil && len(n) > 0:
		return nil, fmt.Errorf("a k3d cluster %s exists that takecare did not create: nothing done (another --name, or delete it yourself)", t.Name)
	case rec != nil && len(n) > 0:
		count, others, err := t.owned(ctx, rec)
		if err != nil {
			return nil, err
		}
		if count == 0 {
			// Containers left without a node (a k3d load balancer):
			// not nodes takecare can prove it owns, so never deleted.
			return nil, fmt.Errorf("the training cluster %s is recorded but has no server or agent node, only the containers %s, which takecare does not delete: remove them yourself (docker rm -f %s), then takecare training up",
				t.Name, strings.Join(others, ", "), strings.Join(others, " "))
		}
		_, _ = fmt.Fprintf(t.Out, "the k3d cluster %s is in place\n", t.Name)
	default:
		if rec == nil {
			token, err := newToken()
			if err != nil {
				return nil, err
			}
			rec = &Record{Name: t.Name, Token: token}
		}
		// Recorded before the cluster exists, so that down can remove a
		// half-made one: its nodes carry the token already.
		rec.Charts = nil
		if err := t.saveRecord(rec); err != nil {
			return nil, err
		}
		_, _ = fmt.Fprintf(t.Out, "creating the k3d cluster %s (%s)\n", t.Name, K3sImage)
		if _, err := t.run(ctx, k3d, "cluster", "create", t.Name, "--image", K3sImage, "--agents", "1",
			"--k3s-arg", "--disable=traefik@server:*",
			"--runtime-label", OwnerLabel+"="+rec.Token+"@server:*;agent:*",
			"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false", "--wait"); err != nil {
			return nil, fmt.Errorf("create the k3d cluster %s: %w", t.Name, err)
		}
	}
	if _, err := t.run(ctx, k3d, "kubeconfig", "write", t.Name, "--output", t.Kubeconfig()); err != nil {
		return nil, fmt.Errorf("write the cluster's kubeconfig: %w", err)
	}
	if err := os.Chmod(t.Kubeconfig(), 0o600); err != nil {
		return nil, err
	}
	return rec, nil
}

// node is one container of a k3d cluster: its name, role and owner label.
type node struct{ name, role, owner string }

// nodes lists the containers k3d made for the cluster, load balancer
// and tools included.
func (t *Trainer) nodes(ctx context.Context) ([]node, error) {
	out, err := t.run(ctx, docker, "ps", "--all", "--filter", "label=k3d.cluster="+t.Name,
		"--format", `{{.Names}}\t{{.Label "k3d.role"}}\t{{.Label "`+OwnerLabel+`"}}`)
	if err != nil {
		return nil, fmt.Errorf("list the containers of the k3d cluster %s: %w", t.Name, err)
	}
	var nodes []node
	for line := range strings.Lines(string(out)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		for len(f) < 3 {
			f = append(f, "")
		}
		nodes = append(nodes, node{name: strings.TrimSpace(f[0]), role: strings.TrimSpace(f[1]), owner: strings.TrimSpace(f[2])})
	}
	return nodes, nil
}

// owned counts the cluster's server and agent nodes, and refuses unless
// each carries the record's token. It also names the cluster's other
// containers (load balancer, tools), which carry no token.
func (t *Trainer) owned(ctx context.Context, rec *Record) (int, []string, error) {
	nodes, err := t.nodes(ctx)
	if err != nil {
		return 0, nil, err
	}
	count := 0
	var others []string
	for _, n := range nodes {
		if n.role != "server" && n.role != "agent" {
			others = append(others, n.name)
			continue
		}
		if n.owner != rec.Token {
			return 0, nil, fmt.Errorf("the k3d cluster %s is not the one takecare created (its %s node's %s label does not match %s): nothing done", t.Name, n.role, OwnerLabel, t.recordPath())
		}
		count++
	}
	return count, others, nil
}

// applyAll applies every manifest of the demo, in file order.
func applyAll(ctx context.Context, g Ground) error {
	entries, err := manifests.FS.ReadDir(".")
	if err != nil {
		return err
	}
	for _, e := range entries {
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
func (t *Trainer) install(ctx context.Context, rec *Record, dir, chart string, s *supply, values []string) error {
	tag := strings.TrimPrefix(t.Version, "v")
	status := t.releaseStatus(ctx, chart)
	if way, pending := t.wayOut(chart, status); pending {
		return fmt.Errorf("the release %s is %s, left so by an interrupted install or upgrade (or one still running): helm refuses another one. %s",
			chart, status, way)
	}
	if rec.Charts[chart] == s.charts[chart] && status == "deployed" {
		_, _ = fmt.Fprintf(t.Out, "the chart %s %s is in place\n", chart, tag)
		return nil
	}
	_, _ = fmt.Fprintf(t.Out, "installing the chart %s %s (%s)\n", chart, tag, s.charts[chart])
	timeout := "10m"
	if chart == "takecare-crds" {
		timeout = "5m"
	}
	args := append([]string{"upgrade", "--install", chart, filepath.Join(dir, chart), "-n", Namespace, "--create-namespace",
		"--kubeconfig", t.Kubeconfig()}, values...)
	args = append(args, "--wait", "--timeout", timeout)
	if _, err := t.run(ctx, helm, args...); err != nil {
		return fmt.Errorf("install the chart %s: %w", chart, err)
	}
	if rec.Charts == nil {
		rec.Charts = map[string]string{}
	}
	rec.Charts[chart] = s.charts[chart]
	return t.saveRecord(rec)
}

// releaseStatus is the status Helm holds for the release (deployed,
// failed, pending-install…), empty when it holds none or cannot say.
func (t *Trainer) releaseStatus(ctx context.Context, release string) string {
	out, err := t.run(ctx, helm, "status", release, "-n", Namespace, "--kubeconfig", t.Kubeconfig(), "-o", "json")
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

// run runs a binary from PATH with the training environment and returns
// its stdout; a failure carries the end of its stderr.
func (t *Trainer) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	stdout, _, err := t.exec(ctx, name, args...)
	return stdout, err
}

// exec is run, returning stderr too.
func (t *Trainer) exec(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error) {
	env := t.env()
	path, err := lookPath(name, env)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: docker, k3d, helm or cosign, with arguments the command builds
	cmd.Env = env
	cmd.Cancel = func() error { return interrupt(cmd) }
	cmd.WaitDelay = stopGrace
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(e.String())
		if len(msg) > 2000 {
			msg = "…" + msg[len(msg)-2000:]
		}
		if msg != "" {
			return nil, nil, fmt.Errorf("%s %s: %w: %s", name, args[0], err, msg)
		}
		return nil, nil, fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return o.Bytes(), e.Bytes(), nil
}

// lookPath finds name in the PATH of env, the one the binaries run with.
func lookPath(name string, env []string) (string, error) {
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if runtime.GOOS == goosWindows {
			p += ".exe"
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && (runtime.GOOS == goosWindows || fi.Mode().Perm()&0o111 != 0) {
			return p, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// dropped are removed from the binaries' environment: the user's kube
// and Helm cluster settings (the cluster's own kubeconfig is set
// instead), the model key, which only the Secret's request carries, and
// every Helm and cosign file location, set again under the state
// directory (cacheEnv).
var dropped = []string{"KUBECONFIG", "HELM_KUBECONTEXT", "HELM_KUBEAPISERVER", "HELM_KUBETOKEN",
	"HELM_KUBEASUSER", "HELM_KUBEASGROUPS", "HELM_KUBECAFILE", "HELM_KUBEINSECURE_SKIP_TLS_VERIFY",
	"HELM_KUBETLS_SERVER_NAME", "HELM_NAMESPACE", ModelKeyEnv,
	"HELM_CACHE_HOME", "HELM_CONFIG_HOME", "HELM_DATA_HOME", "HELM_PLUGINS", "HELM_REGISTRY_CONFIG",
	"HELM_REPOSITORY_CACHE", "HELM_REPOSITORY_CONFIG", "TUF_ROOT"}

// cacheDir holds what Helm and cosign keep between runs, so that no file
// is written outside the state directory (spec 13 §13.1).
func (t *Trainer) cacheDir() string { return filepath.Join(t.dir(), "cache") }

// cacheEnv points Helm's cache, configuration and data homes (from which
// its registry, repository and plugin paths derive) and cosign's TUF
// cache, by default under the user's home, into the state directory.
func (t *Trainer) cacheEnv() []string {
	c := t.cacheDir()
	return []string{
		"HELM_CACHE_HOME=" + filepath.Join(c, "helm", "cache"),
		"HELM_CONFIG_HOME=" + filepath.Join(c, "helm", "config"),
		"HELM_DATA_HOME=" + filepath.Join(c, "helm", "data"),
		"TUF_ROOT=" + filepath.Join(c, "sigstore"),
	}
}

func (t *Trainer) env() []string {
	env := make([]string, 0, len(t.Environ)+5)
	for _, kv := range t.Environ {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(dropped, k) {
			env = append(env, kv)
		}
	}
	env = append(env, t.cacheEnv()...)
	return append(env, "KUBECONFIG="+t.Kubeconfig())
}

// stopGrace is how long a binary has to end after the command forwarded
// it an interrupt (Ctrl-C) before it is killed: helm then records its
// release as failed rather than leaving it pending, which blocks the next
// install. Tests shorten it.
var stopGrace = 30 * time.Second

// interrupt forwards an interrupt to a binary whose run is canceled. On
// Windows, which has no interrupt to send to a process, it kills it.
func interrupt(cmd *exec.Cmd) error {
	if runtime.GOOS == goosWindows {
		return cmd.Process.Kill()
	}
	return cmd.Process.Signal(os.Interrupt)
}

// toolVersion runs a tool's version command and reads the first x.y.z.
func (t *Trainer) toolVersion(ctx context.Context, tool string, args ...string) (string, error) {
	out, err := t.run(ctx, tool, args...)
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
