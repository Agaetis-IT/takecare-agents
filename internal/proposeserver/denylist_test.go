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
		"deploy/compose-notes.md", "charts/a/values.json", "apps/x/kustomization.yaml", "charts/a/templates/_helpers.tpl",
		"lib/app.libsonnet", "env/prod.jsonnet", "schema/app.cue", "charts/a/NOTES.txt", "apps/x/Deploy.YAML",
		"deploy/pulumi-notes.md", "apps/devbox/x.yaml", "apps/compose/app.yaml",
		"deploy/project-notes.md", "deploy/project.yaml", "deploy/app.yml", "deploy/render-notes.md",
		"apps/platform/x.yaml", "apps/upsun-notes/x.yaml", "deploy/firebase.yaml", "deploy/nx-notes.md",
		"deploy/buildspec-notes.md", "apps/spacelift/x.yaml", "helmfile.yaml", "helmfile.d/a.yaml", "renovate.json",
	} {
		if err := checkPaths([]File{{Path: p}}); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
}

// notManifests are files no deny-list entry names, refused because their
// extension is not a manifest's: scripts, source code, files without an
// extension, and the build and tool files whose names the extension rule
// already covers.
var notManifests = []string{
	// Scripts.
	"scripts/test.sh", "ci/run.bash", "x.zsh", "scripts/build.ps1", "x.psm1", "x.bat", "x.cmd",
	// Source code, including what a test run loads.
	"internal/x/zz_init.go", "app/__init__.py", "x.js", "x.mjs", "x.cjs", "x.ts", "x.rb", "x.pl",
	"x.java", "x.kt", "x.rs", "x.c", "x.cc", "x.cpp", "x.php", "x.cs",
	// No extension.
	".env", "deploy/run", "bin/tool",
	// .NET and MSBuild.
	"Directory.Build.props", "Directory.Build.targets", "Directory.Packages.props", "x.csproj", "x.fsproj",
	"x.vbproj", "x.sln", "x.props", "x.targets", "nuget.config",
	// CI services and pull-request bots.
	".cirrus.star", "Dangerfile", "dangerfile.js", "dangerfile.ts",
	// Tool and environment files.
	"mise.toml", ".mise.toml", ".tool-versions", "flake.nix", "shell.nix", "default.nix", "devbox.lock",
	"Vagrantfile", "fastlane/Fastfile", "pytest.ini",
	// The other configuration formats, refused as a whole.
	"x.toml", "x.ini", "x.conf", "x.properties", "x.cfg", "x.xml", "x.hcl", "x.nix",
}

// Only manifest extensions are accepted, in every spelling, at the root
// and nested.
func TestNotManifestsRefused(t *testing.T) {
	for _, p := range notManifests {
		for how, v := range variants(p) {
			for _, at := range []string{v, "apps/billing-api/" + v} {
				if err := checkPaths([]File{{Path: at}}); err == nil || !strings.HasPrefix(err.Error(), CodePathRefused+": ") {
					t.Errorf("%q (%s): %v, want %s", at, how, err, CodePathRefused)
				}
			}
		}
	}
}

// Two spellings of one file on a case-insensitive checkout are the same
// path given twice.
func TestFoldedDuplicateRefused(t *testing.T) {
	const first = "deploy/a.yaml"
	for _, second := range []string{"deploy/A.yaml", "Deploy/a.YAML", "deploy./a.yaml "} {
		err := checkPaths([]File{{Path: first}, {Path: second}})
		if err == nil || !strings.HasPrefix(err.Error(), CodePathRefused+": ") || !strings.Contains(err.Error(), "given twice") {
			t.Errorf("%q then %q: %v, want %s given twice", first, second, err, CodePathRefused)
		}
	}
	if err := checkPaths([]File{{Path: first}, {Path: "deploy/b.yaml"}}); err != nil {
		t.Errorf("two files refused: %v", err)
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
// forge, every entry once as listed and once nested in another spelling,
// and every file that is not a manifest.
func TestBuildFilesRefusedOnBothForges(t *testing.T) {
	nested, rootOnly := listed()
	paths := slices.Concat(rootOnly, notManifests)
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
	text, isErr := propose(t, gitHub(t, gh, 5*time.Second), args(ghRepo, file(appFile), file(tExecFile)))
	wantRefused(t, text, isErr, CodePathRefused)
	if !strings.Contains(text, "executable") || len(gh.writes()) != 0 {
		t.Errorf("GitHub: %s, writes %v", text, gh.writes())
	}
	gl := newFakeGitLab()
	text, isErr = propose(t, gitLab(t, gl), args(glProject, file(appFile), file(tExecFile)))
	wantRefused(t, text, isErr, CodePathRefused)
	if !strings.Contains(text, "executable") || len(gl.writes()) != 0 {
		t.Errorf("GitLab: %s, writes %v", text, gl.writes())
	}
}
