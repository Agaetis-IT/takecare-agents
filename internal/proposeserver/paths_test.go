// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The refusals' words.
const (
	notAmong  = "not among the paths"
	buildFile = "build or CI file"
	zwnj      = string(rune(0x200c)) // a code point git ignores
)

// The repository's paths (spec 12 §6.2): every file must match one, on
// both forges, before any call to the forge; the built-in refusals apply
// inside an allowed glob, in every spelling fold reads as one name.
func TestAllowedPaths(t *testing.T) {
	deployOnly := []string{"deploy/**/*.yaml"}
	for _, tc := range []struct {
		name  string
		paths []string
		files []string
		// refused: the refusal's words; "" for a pull request opened.
		refused string
	}{
		{name: "a file in the glob", paths: deployOnly, files: []string{appFile}},
		{name: "a nested file in the glob", paths: deployOnly, files: []string{"deploy/a/b/new.yaml"}},
		{name: "a file outside the glob", paths: deployOnly, files: []string{"apps/x.yaml"}, refused: notAmong},
		{name: "one file of two outside the glob", paths: deployOnly, files: []string{appFile, "apps/x.yaml"}, refused: notAmong},
		{name: "another extension", paths: deployOnly, files: []string{"deploy/x.json"}, refused: notAmong},
		// Paths are compared as given: a case the glob does not spell is
		// outside it, never folded in.
		{name: "a case the glob does not spell", paths: deployOnly, files: []string{"Deploy/x.yaml"}, refused: notAmong},
		{name: "the glob under another directory", paths: deployOnly, files: []string{"x/deploy/a.yaml"}, refused: notAmong},
		// The built-in list wins inside an allowed glob, in its folded
		// spellings too.
		{name: "a build file inside the glob", paths: deployOnly, files: []string{"deploy/docker-compose.yaml"}, refused: buildFile},
		{name: "a build file with an ignorable code point", paths: deployOnly, files: []string{"deploy/docker-" + zwnj + "compose.yaml"}, refused: buildFile},
		{name: "a build file in another case", paths: deployOnly, files: []string{"deploy/Docker-Compose.yaml"}, refused: buildFile},
		{name: "a build directory inside the glob", paths: deployOnly, files: []string{"deploy/.github/x.yaml"}, refused: buildFile},
		{name: "a Makefile under **", paths: allowAll, files: []string{"Makefile"}, refused: buildFile},
		{name: "a .. element the glob's * would take", paths: []string{"deploy/*/x.yaml"}, files: []string{"deploy/../x.yaml"}, refused: "a relative path inside the repository"},
		{name: "no paths", files: []string{appFile}, refused: "lists no paths"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh, gl := newFakeGitHub(), newFakeGitLab()
			for _, forge := range []struct {
				name    string
				repo    string
				session *sdk.ClientSession
				calls   func() []string
				writes  func() []string
			}{
				{"github", ghRepo, gitHubPaths(t, gh, 5*time.Second, tc.paths), gh.all, gh.writes},
				{"gitlab", glProject, gitLabPaths(t, gl, tc.paths), gl.all, gl.writes},
			} {
				files := make([]map[string]any, 0, len(tc.files))
				for _, p := range tc.files {
					files = append(files, file(p))
				}
				text, isErr := propose(t, forge.session, args(forge.repo, files...))
				if tc.refused == "" {
					if isErr {
						t.Errorf("%s: %s, want a pull request", forge.name, text)
					}
					continue
				}
				wantRefused(t, text, isErr, CodePathRefused)
				if !strings.Contains(text, tc.refused) {
					t.Errorf("%s: %s, want %q", forge.name, text, tc.refused)
				}
				if c := forge.calls(); len(c) != 0 {
					t.Errorf("%s: refused after calling the forge: %v", forge.name, c)
				}
				if w := forge.writes(); len(w) != 0 {
					t.Errorf("%s: refused, yet wrote %v", forge.name, w)
				}
			}
		})
	}
}
