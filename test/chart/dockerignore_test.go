// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// .dockerignore ignores everything and re-includes embedded files by name:
// one left out compiles here and fails in every image build.
func TestDockerignoreKeepsEmbeddedFiles(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".dockerignore")) //nolint:gosec // the repository's own file
	if err != nil {
		t.Fatal(err)
	}
	// Docker's rules for the forms the file uses: "**" crosses directories,
	// "*" does not, and a pattern covers what is under its match.
	glob := strings.NewReplacer(`\*\*/`, `(.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`)
	type rule struct {
		re   *regexp.Regexp
		keep bool
	}
	var rules []rule
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern, keep := strings.CutPrefix(line, "!")
		rules = append(rules, rule{regexp.MustCompile(`^` + glob.Replace(regexp.QuoteMeta(pattern)) + `(/.*)?$`), keep})
	}
	files := 0
	for _, p := range goDeps(t, root, clusterCmds(t, root)...) {
		slices.Sort(p.EmbedFiles) // goDeps lists them once per system
		for _, f := range slices.Compact(p.EmbedFiles) {
			rel, err := filepath.Rel(root, filepath.Join(p.Dir, f))
			if err != nil {
				t.Fatal(err)
			}
			files++
			kept := true
			for _, r := range rules { // the last match wins
				if r.re.MatchString(filepath.ToSlash(rel)) {
					kept = r.keep
				}
			}
			if !kept {
				t.Errorf("%s is embedded in an image's binary but .dockerignore leaves it out: add !%s", rel, rel)
			}
		}
	}
	if files == 0 {
		t.Fatal("no embedded file found: the check would pass on nothing")
	}
}
