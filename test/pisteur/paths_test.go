// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteurbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script's two verdicts, as lines for $GITHUB_OUTPUT.
const (
	benchRun  = "bench=true"
	benchSkip = "bench=false"
)

// hack/pisteur-bench-paths.sh decides whether the bench's job runs on a
// pull request: a path it misses is a change to the Pisteur merged without
// its bench, and no file changed must fail, never pass for nothing to run.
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
		"hack/versions.env":                                      benchRun,
		"hack/pisteur-bench.sh":                                  benchRun,
		"hack/pisteur-bench-paths.sh":                            benchRun,
		".github/workflows/pisteur-bench.yaml":                   benchRun,
		"internal/pisteurs/other.go":                             benchSkip,
		"internal/controller/doc/controller.go":                  benchSkip,
		"charts/takecare/templates/addons/map.yaml":              benchSkip,
		"docs/how-to/pisteur-findings.md":                        benchSkip,
		"hack/versions.env.bak":                                  benchSkip,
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
