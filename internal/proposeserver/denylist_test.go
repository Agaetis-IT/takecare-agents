// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// listed are a path per entry of the built-in list: a file name with its
// wildcard filled in, a file under a directory.
func listed() (nested, rootOnly []string) {
	for _, pat := range buildFiles {
		nested = append(nested, strings.ReplaceAll(pat, "*", "x"))
	}
	for _, d := range buildDirs {
		nested = append(nested, d+"/x.yaml")
	}
	return nested, rootBuildFiles
}

// variants are the spellings of p that name the same file somewhere: its
// first element in capitals, with trailing dots or spaces, or holding a
// code point git ignores.
func variants(p string) map[string]string {
	first, rest, _ := strings.Cut(p, "/")
	if rest != "" {
		rest = "/" + rest
	}
	cp := func(r rune) string { return first[:1] + string(r) + first[1:] + rest }
	return map[string]string{
		"as listed":           p,
		"in capitals":         strings.ToUpper(first) + rest,
		"a trailing dot":      first + "." + rest,
		"a trailing space":    first + " " + rest,
		"trailing dots":       first + ". ." + rest,
		"a zero-width joiner": cp(0x200d),
		"a byte-order mark":   cp(0xfeff),
		"a direction mark":    cp(0x202e),
	}
}

// Every entry is refused in every spelling, at the root and nested
// (root-only entries at the root only).
func TestBuildFilesRefused(t *testing.T) {
	nested, rootOnly := listed()
	for _, p := range slices.Concat(nested, rootOnly) {
		for how, v := range variants(p) {
			if err := checkPaths([]File{{Path: v}}); err == nil || !strings.HasPrefix(err.Error(), CodePathRefused+": ") {
				t.Errorf("%q (%s): %v, want %s", v, how, err, CodePathRefused)
			}
		}
	}
	for _, p := range nested {
		for how, v := range variants(p) {
			v = "apps/billing-api/" + v
			if err := checkPaths([]File{{Path: v}}); err == nil {
				t.Errorf("%q (%s, nested): accepted", v, how)
			}
		}
	}
}

// What the Mécano proposes is accepted, including names close to the
// list's.
func TestManifestsAccepted(t *testing.T) {
	for _, p := range []string{
		"apps/billing-api/hpa.yaml", "charts/a/values.yaml", "kustomization.yaml", "apps/build/x.yaml",
		"apps/pipeline.yml", "docs/makefile-notes.md", "deploy/app.tf.yaml", "apps/github/x.yaml",
		"environments/workspace/x.yaml", "deploy/package.yaml", "deploy/go.yaml", "deploy/actions.yml",
	} {
		if err := checkPaths([]File{{Path: p}}); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
}

func TestPathSpellingsRefused(t *testing.T) {
	for _, p := range []string{
		"deploy/a\x01.yaml", "deploy/a\x7f.yaml", "deploy/a\nb.yaml", "deploy/a\tb.yaml",
		".git./config", ".GIT/config", ".gi" + string(rune(0x200c)) + "t/config", ".git /config", "deploy/.../x.yaml", "deploy/. ./x.yaml",
	} {
		if err := checkPaths([]File{{Path: p}}); err == nil || !strings.HasPrefix(err.Error(), CodePathRefused+": ") {
			t.Errorf("%q: %v, want %s", p, err, CodePathRefused)
		}
	}
}

// The list holds on both forges, before any write: one session per
// forge, every entry once as listed and once nested in another spelling.
func TestBuildFilesRefusedOnBothForges(t *testing.T) {
	nested, rootOnly := listed()
	paths := slices.Clone(rootOnly)
	for _, p := range nested {
		paths = append(paths, p, "apps/x/"+variants(p)["a trailing dot"])
	}
	gh, gl := newFakeGitHub(), newFakeGitLab()
	for _, forge := range []struct {
		name    string
		repo    string
		session *sdk.ClientSession
		writes  func() []string
	}{
		{"github", ghRepo, gitHub(t, gh, 5*time.Second), gh.writes},
		{"gitlab", glProject, gitLab(t, gl), gl.writes},
	} {
		for _, p := range paths {
			text, isErr := propose(t, forge.session, args(forge.repo, file(appFile), file(p)))
			if !isErr || !strings.HasPrefix(text, CodePathRefused+": ") {
				t.Errorf("%s: %q: %s (error %t), want %s", forge.name, p, text, isErr, CodePathRefused)
			}
		}
		if w := forge.writes(); len(w) != 0 {
			t.Errorf("%s: refused, yet wrote %v", forge.name, w)
		}
	}
}

// An existing executable file is never changed, on either forge.
func TestExecutableRefused(t *testing.T) {
	gh := newFakeGitHub()
	text, isErr := propose(t, gitHub(t, gh, 5*time.Second), args(ghRepo, file(appFile), file(tRunSh)))
	wantRefused(t, text, isErr, CodePathRefused)
	if !strings.Contains(text, "executable") || len(gh.writes()) != 0 {
		t.Errorf("GitHub: %s, writes %v", text, gh.writes())
	}
	gl := newFakeGitLab()
	text, isErr = propose(t, gitLab(t, gl), args(glProject, file(appFile), file(tRunSh)))
	wantRefused(t, text, isErr, CodePathRefused)
	if !strings.Contains(text, "executable") || len(gl.writes()) != 0 {
		t.Errorf("GitLab: %s, writes %v", text, gl.writes())
	}
}
