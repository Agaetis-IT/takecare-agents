// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/demo/manifests"
	"github.com/agaetis-it/takecare-agents/internal/controller/demo"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

// Spec 13 criterion 31: the flaw takecare training plants for the Pisteur
// cannot reach a real install. No rendered object carries its label, no
// binary that runs in a cluster imports the package that builds it, and no
// source that ships names the label, whatever would render or build it.

const (
	plantLabel = plantDomain + plantName
	// plantName is what no source that ships may hold, so that a label built
	// from its parts is found too.
	plantName   = "training-plant"
	plantDomain = "takecare.agaetis.fr/"
	modulePath  = "github.com/agaetis-it/takecare-agents"
	trainingPkg = modulePath + "/internal/training"
	cliPkg      = modulePath + "/internal/cli"
	cliCmd      = "takecare"
)

// chartRenders are the profiles each chart of charts/ is scanned in, and
// the object each render must hold.
var chartRenders = map[string][]struct {
	name       string
	args       []string
	kind, want string
}{
	releaseName: {
		{profileProd, append(profileArgs(profileProd), prodSets...), kindDeployment, operatorName},
		{profileDemo, profileArgs(profileDemo), kindDeployment, operatorName},
		{"prod, the Rope on", ropeArgs(profileProd), kindDeployment, operatorName},
		{"demo, the Rope on", ropeArgs(profileDemo), kindDeployment, operatorName},
	},
	crdsChart: {
		{"default", nil, "CustomResourceDefinition", "takecaredocs.takecare.agaetis.fr"},
		{profileDemo, []string{flagSet, "demo.enabled=true"}, "CustomResourceDefinition", "takecaredemos.takecare.agaetis.fr"},
	},
	clusterChart: {{"required values", clusterSets, kindDeployment, ""}},
}

const kindDeployment = "Deployment"

// chartDirs are the charts of a tree, which chartRenders must all know.
func chartDirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "charts"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if len(chartRenders[e.Name()]) == 0 {
			t.Errorf("the chart %s is not scanned: give it its renders in chartRenders", e.Name())
		}
		out = append(out, e.Name())
	}
	if len(out) != len(chartRenders) {
		t.Errorf("charts %q, renders of %d", out, len(chartRenders))
	}
	return out
}

func TestNothingShippedRendersTrainingPlant(t *testing.T) {
	// planted fails on an object that names the label, and returns the
	// JSON it read.
	planted := func(t *testing.T, what string, obj any) string {
		t.Helper()
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(plantLabel)) {
			t.Errorf("%s carries %s", what, plantLabel)
		}
		return string(raw)
	}
	for _, chart := range chartDirs(t, repoRoot) {
		for _, r := range chartRenders[chart] {
			t.Run(chart+"/"+r.name, func(t *testing.T) {
				found := false
				objs := render(t, chart, r.args...)
				for _, o := range objs {
					planted(t, o.GetKind()+" "+o.GetName(), o.Object)
					found = found || o.GetKind() == r.kind && (r.want == "" || o.GetName() == r.want)
				}
				if !found {
					t.Errorf("no %s %s among the %d objects read: the scan proves nothing", r.kind, r.want, len(objs))
				}
				if chart == releaseName && strings.HasPrefix(r.name, profileDemo) &&
					!slices.ContainsFunc(operatorArgs(t, objs), func(a string) bool { return strings.HasPrefix(a, "--demo-app-image=") }) {
					t.Error("no --demo-app-image: this is no demo profile")
				}
			})
		}
	}
	t.Run("demo/manifests", func(t *testing.T) {
		entries, err := manifests.FS.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		kinds := make([]string, 0, len(entries))
		for _, e := range entries {
			raw, err := manifests.FS.ReadFile(e.Name())
			if err != nil {
				t.Fatal(err)
			}
			var obj map[string]any
			if err := sigsyaml.Unmarshal(raw, &obj); err != nil {
				t.Fatal(err)
			}
			planted(t, e.Name(), obj)
			kind, _ := obj["kind"].(string)
			kinds = append(kinds, kind)
		}
		if !slices.Contains(kinds, "TakeCareDemo") || !slices.Contains(kinds, v1alpha1.KindTakeCarePisteur) {
			t.Errorf("read %q", kinds)
		}
	})
	scenarios := scenarioEnum(t)
	for _, scenario := range scenarios {
		t.Run("the demo controller, "+scenario, func(t *testing.T) {
			d := &v1alpha1.TakeCareDemo{Name: profileDemo, Namespace: releaseNamespace}
			d.Spec = v1alpha1.TakeCareDemoSpec{Scenario: scenario, AppNamespace: demoAppsNS, PlatformNamespace: "ack-system", RampMinutes: 4}
			objs, err := demo.Objects(d, "demo-app:test", time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatal(err)
			}
			mode := false
			for _, o := range objs {
				raw := planted(t, name(o), o)
				mode = mode || strings.Contains(raw, `"name":"MODE"`)
			}
			if !mode {
				t.Errorf("no MODE among the %d objects read: the scan proves nothing", len(objs))
			}
		})
	}
	// peak-ceiling is the Coach's: it starts no alert, so the command, which
	// plays the Doc's incidents, does not offer it (spec 19 §13).
	want := append(training.Scenarios(), "peak-ceiling")
	if !slices.Equal(slices.Sorted(slices.Values(scenarios)), slices.Sorted(slices.Values(want))) {
		t.Errorf("the CRD's scenarios %q, the command's and the Coach's %q", scenarios, want)
	}
}

func name(o client.Object) string { return o.GetNamespace() + "/" + o.GetName() }

// scenarioEnum is TakeCareDemo.spec.scenario's enum, from the CRD.
func scenarioEnum(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "config", "crd", "takecare.agaetis.fr_takecaredemos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Spec struct {
								Properties struct {
									Scenario struct {
										Enum []string `json:"enum"`
									} `json:"scenario"`
								} `json:"properties"`
							} `json:"spec"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := sigsyaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	out := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec.Properties.Scenario.Enum
	if len(out) == 0 {
		t.Fatal("no scenario in the CRD's enum")
	}
	return out
}

// goPackage is a package of the module that a command depends on.
type goPackage struct {
	ImportPath string
	Dir        string
	EmbedFiles []string
	Module     *struct{ Main bool }
}

// goDeps are the module's own packages the given commands of a tree depend
// on, on Linux, macOS and Windows together, by import path.
func goDeps(t *testing.T, root string, cmds ...string) map[string]goPackage {
	t.Helper()
	out := map[string]goPackage{}
	args := make([]string, 0, 3+len(cmds))
	args = append(args, "list", "-deps", "-json=ImportPath,Dir,EmbedFiles,Module")
	for _, c := range cmds {
		args = append(args, "./cmd/"+c)
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		list := exec.Command("go", args...) //nolint:gosec // the repository's own commands
		list.Dir = root
		list.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		var stderr bytes.Buffer
		list.Stderr = &stderr
		raw, err := list.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v\n%s", goos, err, stderr.String())
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		for {
			var p goPackage
			if err := dec.Decode(&p); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			if p.Module == nil || !p.Module.Main {
				continue
			}
			p.EmbedFiles = append(p.EmbedFiles, out[p.ImportPath].EmbedFiles...)
			out[p.ImportPath] = p
		}
	}
	for _, c := range cmds {
		if _, ok := out[modulePath+"/cmd/"+c]; !ok {
			t.Fatalf("go list gave no cmd/%s", c)
		}
	}
	return out
}

// clusterCmds are the commands of cmd/ whose binaries run in a cluster:
// all but the person's own.
func clusterCmds(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && e.Name() != cliCmd {
			out = append(out, e.Name())
		}
	}
	if !slices.Contains(out, "operator") || !slices.Contains(out, "demo-app") || !slices.Contains(out, "fake-llm") {
		t.Fatalf("the commands that run in a cluster: %q", out)
	}
	return out
}

func TestNoInClusterBinaryImportsTraining(t *testing.T) {
	deps := treeDeps(t, repoRoot)
	for p := range deps.cluster {
		if p == trainingPkg || strings.HasPrefix(p, trainingPkg+"/") {
			t.Errorf("a command that runs in a cluster depends on %s", p)
		}
	}
	// The known positive: the person's command does import it.
	if _, ok := deps.cli[trainingPkg]; !ok {
		t.Error("cmd/takecare does not import internal/training: the scan proves nothing")
	}
}

// deps are the packages of what runs in a cluster and of the person's
// command.
type deps struct{ cluster, cli map[string]goPackage }

func treeDeps(t *testing.T, root string) deps {
	t.Helper()
	return deps{cluster: goDeps(t, root, clusterCmds(t, root)...), cli: goDeps(t, root, cliCmd)}
}

// sourceSet are files that ship, slash-separated from the tree's root, and
// a text one of them must hold.
type sourceSet struct {
	name, known string
	files       []string
}

// shippedSources are the sources of everything that ships, tracked by git
// in the tree: each chart whole, the demo's manifests, the scenario files,
// and the Go sources, whatever system or tag they build for, of what runs
// in a cluster and of the person's command, but the training's own.
func shippedSources(t *testing.T, root string, d deps) []sourceSet {
	t.Helper()
	tracked := trackedFiles(t, root)
	var sets []sourceSet
	under := func(name, dir, known string) {
		s := sourceSet{name: name, known: known}
		for _, f := range tracked {
			if strings.HasPrefix(f, dir+"/") {
				s.files = append(s.files, f)
			}
		}
		sets = append(sets, s)
	}
	for _, c := range chartDirs(t, root) {
		under("charts/"+c, "charts/"+c, "name: "+c)
	}
	under("demo/manifests", "demo/manifests", "kind: TakeCareDemo")
	under("the scenario files", "test/scenarios", "id: proxy-timeout")

	base := realPath(t, root)
	sources := func(name string, deps map[string]goPackage) {
		gone, embedded := sourceSet{name: name, known: `"` + modulePath + `/`}, sourceSet{name: name + ", embedded files", known: "proxy-timeout"}
		for _, p := range deps {
			dir, err := filepath.Rel(base, p.Dir)
			if err != nil || strings.HasPrefix(dir, "..") {
				t.Fatalf("the package %s is in %s, outside %s", p.ImportPath, p.Dir, base)
			}
			dir = filepath.ToSlash(dir)
			before := len(gone.files)
			for _, f := range tracked {
				if path.Dir(f) == dir && strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, "_test.go") &&
					(p.ImportPath != cliPkg || !strings.HasPrefix(path.Base(f), "training")) {
					gone.files = append(gone.files, f)
				}
			}
			if len(gone.files) == before {
				t.Errorf("no source of %s read", p.ImportPath)
			}
			for _, f := range p.EmbedFiles {
				embedded.files = append(embedded.files, dir+"/"+filepath.ToSlash(f))
			}
		}
		sets = append(sets, gone, embedded)
	}
	sources("what runs in a cluster", d.cluster)
	cli := maps.Clone(d.cli)
	delete(cli, trainingPkg)
	sources("the person's command", cli)
	return sets
}

// realPath is dir as go list names it: absolute, then its links followed.
// The other way round would keep a link of the working directory's own
// path, which a relative path does not show.
func realPath(t *testing.T, dir string) string {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := filepath.EvalSymlinks(abs)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A checkout reached through a link is found where it really is.
func TestRealPathOfALinkedCheckout(t *testing.T) {
	dir := realPath(t, t.TempDir())
	want := filepath.Join(dir, "checkout")
	if err := os.MkdirAll(filepath.Join(want, "test"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(want, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(dir, "link", "test"))
	if got := realPath(t, ".."); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	ls := exec.Command("git", "ls-files", "-z")
	ls.Dir = root
	raw, err := ls.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

// namingPlant are the files of the sets that hold plantName. It
// fails on a set with no file, or without the text it must hold.
func namingPlant(t *testing.T, root string, sets []sourceSet) []string {
	t.Helper()
	var out []string
	for _, s := range sets {
		known := false
		for _, f := range s.files {
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))) //nolint:gosec // a file git tracks
			if err != nil {
				t.Fatal(err)
			}
			known = known || bytes.Contains(raw, []byte(s.known))
			if bytes.Contains(raw, []byte(plantName)) && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
		if !known {
			t.Errorf("%s: no %q in the %d files read: the scan proves nothing", s.name, s.known, len(s.files))
		}
	}
	return out
}

func TestNoShippedSourceNamesTraining(t *testing.T) {
	if got := namingPlant(t, repoRoot, shippedSources(t, repoRoot, treeDeps(t, repoRoot))); len(got) != 0 {
		t.Errorf("%q name %s: only internal/training may", got, plantName)
	}
	// The matcher finds the label where it is.
	own := sourceSet{name: "internal/training", known: "package training", files: []string{"internal/training/plant.go"}}
	if got := namingPlant(t, repoRoot, []sourceSet{own}); !slices.Equal(got, own.files) {
		t.Errorf("the plant's own source is not found: %q", got)
	}

	// The mutants: one file more in a copy of the tree, tracked, that
	// names the label, whole or in parts, and that no profile renders, or no
	// system builds.
	root := copyOfTree(t)
	d := treeDeps(t, root) // no mutant changes what a package imports
	const template = "{{- if .Values.neverSet }}\nmetadata:\n  labels:\n    " + plantLabel + ": MCP-03\n{{- end }}\n"
	const source = "package pisteur\n\nconst planted = \"" + plantLabel + "\"\n"
	const printed = "{{- if .Values.neverSet }}\nmetadata:\n  labels:\n    {{ printf \"%s%s\" \"" + plantDomain + "\" \"" + plantName + "\" }}: MCP-03\n{{- end }}\n"
	const joined = "package pisteur\n\nconst planted = \"" + plantDomain + "\" + \"" + plantName + "\"\n"
	for _, m := range []struct{ file, content string }{
		{"charts/takecare/templates/never.yaml", template},
		{"charts/takecare/templates/never-printed.yaml", printed},
		{"charts/takecare/templates/NOTES.txt", ""},
		{"charts/takecare-cluster/templates/never.yaml", template},
		{"charts/takecare-crds/notes.md", plantLabel + "\n"},
		{"demo/manifests/never.yaml", "# " + plantLabel + "\n"},
		{"test/scenarios/never.yaml", "# " + plantLabel + "\n"},
		{"internal/pisteur/plant_windows.go", source},
		{"internal/pisteur/plant_joined.go", joined},
		{"internal/pisteur/plant.go", "//go:build never\n\n" + source},
		{"internal/cli/plant.go", "//go:build never\n\n" + strings.Replace(source, "pisteur", "cli", 1)},
		{"internal/kine/instructions.md", ""},
	} {
		t.Run(m.file, func(t *testing.T) {
			at := filepath.Join(root, filepath.FromSlash(m.file))
			// A file that is there gets the label at its end.
			was, err := os.ReadFile(at) //nolint:gosec // the test's own copy
			if there := err == nil; there != (m.content == "") {
				t.Fatalf("%s in the tree: %v", m.file, there)
			}
			content := m.content
			if content == "" {
				content = string(was) + "\n" + plantLabel + "\n"
			}
			if err := os.WriteFile(at, []byte(content), 0o600); err != nil { //nolint:gosec // the test's own copy
				t.Fatal(err)
			}
			git(t, root, "add", "--", m.file)
			sets := shippedSources(t, root, d)
			if !slices.ContainsFunc(sets, func(s sourceSet) bool { return slices.Contains(s.files, m.file) }) {
				t.Errorf("the scan does not read %s", m.file)
			}
			if got := namingPlant(t, root, sets); !slices.Equal(got, []string{m.file}) {
				t.Errorf("the scan finds %q, want %s", got, m.file)
			}
			if m.content == "" {
				err = os.WriteFile(at, was, 0o600) //nolint:gosec // the test's own copy
			} else {
				err = os.Remove(at)
			}
			if err != nil {
				t.Fatal(err)
			}
			git(t, root, "add", "-A", "--", m.file)
		})
	}
	if got := namingPlant(t, root, shippedSources(t, root, d)); len(got) != 0 {
		t.Errorf("the copy without a mutant: %q", got)
	}
}

// copyOfTree copies the files git tracks into a repository of its own, so
// that a mutant is added to an index that is not the repository's.
func copyOfTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range trackedFiles(t, repoRoot) {
		from, to := filepath.Join(repoRoot, filepath.FromSlash(f)), filepath.Join(root, filepath.FromSlash(f))
		info, err := os.Lstat(from)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			continue // a link: no source of a scanned set
		}
		raw, err := os.ReadFile(from) //nolint:gosec // the repository's own files
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, raw, 0o600); err != nil { //nolint:gosec // the test's own copy
			t.Fatal(err)
		}
	}
	git(t, root, "init", "--quiet")
	git(t, root, "add", "--force", "-A")
	return root
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // the test's own arguments
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}
