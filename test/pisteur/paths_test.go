// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteurbench

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// The script's two verdicts, as lines for $GITHUB_OUTPUT.
const (
	benchRun  = "bench=true"
	benchSkip = "bench=false"
)

// The workflow's tag filter starts the bench at a release candidate's tag
// and at no other: a final tag is pushed only once its release candidate's
// bench is green (docs/release.md), so it must not start another. The
// filter is read from the workflow and matched by GitHub's documented
// rules for filter patterns ("[0-9]" one character of the range, "+" one
// or more of the preceding, anything else here itself), which this test
// applies; GitHub's own matcher is proven by a real release candidate's
// tag only.
func TestBenchTagFilter(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/pisteur-bench.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// The key "on" is YAML 1.1's true, which is how this parser reads it.
	var wf struct {
		On map[string]struct {
			Tags     []string `json:"tags"`
			Branches []string `json:"branches"`
		} `json:"true"`
	}
	if err := sigsyaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	events := slices.Sorted(maps.Keys(wf.On))
	if want := []string{"pull_request", "push", "workflow_dispatch"}; !slices.Equal(events, want) {
		t.Fatalf("the workflow's events: %v, want %v", events, want)
	}
	push := wf.On["push"]
	if len(push.Tags) != 1 || len(push.Branches) != 0 {
		t.Fatalf("on.push: tags %v, branches %v; want one tag filter and no branch", push.Tags, push.Branches)
	}
	filter := push.Tags[0]
	if strings.ContainsAny(filter, `*?!\`) {
		t.Fatalf("the tag filter %q uses a wildcard this test does not read", filter)
	}
	// The filter's only special forms are regexp's too; a dot is itself.
	re, err := regexp.Compile("^" + strings.ReplaceAll(filter, ".", `\.`) + "$")
	if err != nil {
		t.Fatal(err)
	}
	for tag, want := range map[string]bool{
		"v0.8.0-rc.1":    true,
		"v1.0.0-rc.12":   true,
		"v10.20.30-rc.2": true,
		"v0.8.0":         false,
		"v1.0.0":         false,
		"v0.8.0-rc":      false,
		"v0.8.0-rc.":     false,
		"v0.8.0-beta.1":  false,
		"v0.8-rc.1":      false,
		"0.8.0-rc.1":     false,
		"v0.8.0-rc.1x":   false,
	} {
		if got := re.MatchString(tag); got != want {
			t.Errorf("the tag %s: starts the bench=%t, want %t (filter %s)", tag, got, want, filter)
		}
	}
}

// hack/pisteur-bench-paths.sh decides whether the bench's job runs on a
// pull request: the Pisteur's own paths, as an early signal, and no file
// changed must fail, never pass for nothing to run. The list is narrow on
// purpose and is no gate: what it leaves out (another add-on's template,
// the operator, the charts' values) is benched whole at each release
// candidate (spec 17 §13).
func TestBenchPaths(t *testing.T) {
	script, err := filepath.Abs("../../hack/pisteur-bench-paths.sh")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "user.name=bench", "-c", "user.email=bench@example.invalid"}, args...)...) //nolint:gosec // the test's own arguments
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	run := func(args ...string) (string, error) {
		cmd := exec.Command(script, args...) //nolint:gosec // the repository's own script
		cmd.Dir = repo
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}

	for path, want := range map[string]string{
		"internal/pisteur/catalog.go":                            benchRun,
		"internal/controller/pisteur/collect.go":                 benchRun,
		"test/pisteur/fixtures/GW-01/objects.yaml":               benchRun,
		"test/pisteur/healthy.yaml":                              benchRun,
		"api/v1alpha1/takecarepisteur_types.go":                  benchRun,
		"internal/mcp/pisteur.go":                                benchRun,
		"test/fakeslack/addon.go":                                benchRun,
		"charts/takecare/templates/addons/kubernetes.yaml":       benchRun,
		"charts/takecare/templates/addons/_kubernetes-rules.tpl": benchRun,
		// GW-01's healthy pass rests on the engine's egress policies.
		"charts/takecare/templates/engine/networkpolicies.yaml": benchRun,
		"charts/takecare/templates/engine/namespace.yaml":       benchRun,
		"hack/versions.env":                    benchRun,
		"hack/pisteur-bench.sh":                benchRun,
		"hack/pisteur-bench-paths.sh":          benchRun,
		".github/workflows/pisteur-bench.yaml": benchRun,
		"internal/pisteurs/other.go":           benchSkip,
		// Not the Pisteur itself, though the bench's result may depend on
		// them: the release candidate's whole run covers these.
		"internal/controller/doc/controller.go":     benchSkip,
		"charts/takecare/templates/addons/map.yaml": benchSkip,
		"charts/takecare/values.yaml":               benchSkip,
		"docs/how-to/pisteur-findings.md":           benchSkip,
		"hack/versions.env.bak":                     benchSkip,
	} {
		git("checkout", "-q", "--detach", base)
		if err := os.MkdirAll(filepath.Join(repo, filepath.Dir(path)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, path), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", "change")
		if got, err := run(base, "HEAD"); err != nil || got != want {
			t.Errorf("%s: %q %v, want %s", path, got, err, want)
		}
	}
	// It cannot tell: a failure, never "nothing to run".
	for name, args := range map[string][]string{
		"no base":                 {},
		"no file changed":         {base, base},
		"a base not in the clone": {"0123456789abcdef0123456789abcdef01234567", "HEAD"},
	} {
		if got, err := run(args...); err == nil || got != "" {
			t.Errorf("%s: %q, exit 0=%t; want a failure and no verdict", name, got, err == nil)
		}
	}
}
