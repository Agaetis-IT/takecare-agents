// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"path"
	"slices"
	"strings"
)

// manifestExts are the only extensions a proposed file may have (spec 12
// §6.2 item 2): the Mécano proposes deployment manifests, never a script,
// source code or a file without an extension. They are matched against
// the last path element folded by fold; the deny-list below is checked
// first and wins.
var manifestExts = []string{".yaml", ".yml", ".json", ".jsonnet", ".libsonnet", ".cue", ".tpl", ".md", ".txt"}

// manifestExt reports whether the last element of p ends with an
// extension of manifestExts, once folded.
func manifestExt(p string) bool {
	return slices.Contains(manifestExts, path.Ext(fold(path.Base(p))))
}

// buildFiles are the base names, in any directory, of the files a forge, a
// CI service, a build tool or a developer's tooling runs or reads to decide
// what to run (spec 12 §6.2 item 2). They are lower case and matched, with
// path.Match, against a path element folded by fold. The Mécano proposes
// deployment manifests; none of these is one. The list names the files a
// manifest extension would let through; the others (scripts, source code,
// .toml, .ini, .props, names without an extension) are refused by
// manifestExts.
var buildFiles = []string{
	// make, containers, task runners.
	"makefile", "gnumakefile", "*.mk", "dockerfile", "dockerfile.*", "*.dockerfile",
	"containerfile", "containerfile.*", "earthfile", "tiltfile", "skaffold.yaml", "skaffold.yml",
	"justfile", "taskfile.yml", "taskfile.yaml", "taskfile.dist.yml", "taskfile.dist.yaml",
	// CI services read from the repository.
	"jenkinsfile", ".gitlab-ci.yml", "azure-pipelines.yml", "azure-pipelines.yaml", ".drone.yml", ".drone.yaml",
	".travis.yml", "bitbucket-pipelines.yml", ".woodpecker.yml", ".woodpecker.yaml", "appveyor.yml", ".appveyor.yml",
	"cloudbuild.yaml", "cloudbuild.yml", "cloudbuild.json", "buildkite.yml", "buildkite.yaml",
	".goreleaser.yaml", ".goreleaser.yml", "netlify.toml", "vercel.json",
	".cirrus.yml", ".cirrus.yaml", "bitrise.yml", "bitrise.yaml", "codemagic.yaml", "codemagic.yml",
	".zuul.yaml", ".zuul.yml", "zuul.yaml", "zuul.yml",
	".readthedocs.yaml", ".readthedocs.yml", "buildspec.yml", "buildspec.yaml", "amplify.yml", "amplify.yaml",
	"codefresh.yml", "codefresh.yaml",
	// Hosting platforms that build or deploy what a file names.
	"app.json", "render.yaml", "railway.json", "wrangler.json", "firebase.json", ".platform.app.yaml",
	// Monorepo tools: the targets they run.
	"project.json", "nx.json",
	// Infrastructure automation that plans or applies on a pull request.
	"digger.yml", "digger.yaml", "env0.yml", "env0.yaml",
	// Compose files: their build contexts are built where CI runs them.
	"docker-compose.yml", "docker-compose.yaml", "docker-compose.*.yml", "docker-compose.*.yaml",
	"compose.yml", "compose.yaml", "compose.*.yml", "compose.*.yaml",
	// Infrastructure tools that run a program on a pull request's plan.
	"cdk.json", "pulumi.yaml", "pulumi.yml", "pulumi.*.yaml", "pulumi.*.yml",
	// GitHub actions, wherever they are.
	"action.yml", "action.yaml",
	// Git's own attributes and submodules.
	".gitattributes", ".gitmodules",
	// Hooks and the developer's environment.
	".pre-commit-config.yaml", ".pre-commit-hooks.yaml", "lefthook.yml", "lefthook.yaml", ".lefthook.yml",
	".envrc", ".devcontainer.json", "devbox.json", ".gitpod.yml", ".gitpod.yaml",
	// JavaScript: lifecycle scripts, registries and lock files.
	"package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "pnpm-workspace.yaml",
	"bun.lockb", "bun.lock", "bunfig.toml", "deno.json", "deno.jsonc", ".npmrc", ".yarnrc", ".yarnrc.yml",
	// PHP and .NET.
	"composer.json", "composer.lock", "global.json",
	// Go: the toolchain line, the modules and the tests.
	"go.mod", "go.sum", "go.work", "go.work.sum", "*_test.go",
	// Python: build scripts, test hooks, dependencies.
	"setup.py", "setup.cfg", "pyproject.toml", "conftest.py", "tox.ini", "noxfile.py", "requirements*.txt",
	"pipfile", "pipfile.lock", "poetry.lock", "uv.lock",
	// Rust.
	"build.rs", "cargo.toml", "cargo.lock", "rust-toolchain", "rust-toolchain.toml",
	// JVM.
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
	"gradle-wrapper.properties", "gradle-wrapper.jar", "gradlew", "gradlew.bat", "mvnw", "mvnw.cmd", "build.sbt",
	// Ruby, C and C++, Bazel.
	"gemfile", "gemfile.lock", "*.gemspec", "rakefile", "cmakelists.txt", "meson.build",
	"build", "build.bazel", "workspace", "workspace.bazel", "module.bazel", "*.bzl", ".bazelrc",
	// Terraform and OpenTofu, which plan on a pull request where Atlantis runs.
	"*.tf", "*.tf.json", "*.tfvars", "*.tfvars.json", "*.tofu", "terragrunt.hcl", ".terraformrc", "atlantis.yaml",
	".terraform.lock.hcl",
}

// rootBuildFiles are refused at the repository's root only: Buildkite's
// fallback, too common a name to refuse in every directory.
var rootBuildFiles = []string{"pipeline.yml", "pipeline.yaml"}

// buildDirs are directories refused as any element of a path: the CI
// services' and the forges' own, the tools' configuration and hooks.
var buildDirs = []string{
	".github", ".gitlab", ".gitea", ".forgejo", ".circleci", ".tekton", ".buildkite", "buildkite", ".woodpecker",
	".devcontainer", ".vscode", ".idea", ".husky", ".yarn", ".mvn", ".cargo",
	".semaphore", ".builds", ".harness", "zuul.d", ".zuul.d",
	".platform", ".upsun", ".teamcity", "bamboo-specs", ".spacelift", ".terrateam",
}

// ignorable are the code points git ignores in a path element on HFS+
// (git's utf8.c, next_hfs_char): a name holding them is the same name.
func ignorable(r rune) bool {
	return (r >= 0x200c && r <= 0x200f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x206a && r <= 0x206f) || r == 0xfeff
}

// fold is how a path element is compared: the code points git ignores
// dropped, then the trailing dots and spaces NTFS ignores, then lower
// case.
func fold(el string) string {
	s := strings.Map(func(r rune) rune {
		if ignorable(r) {
			return -1
		}
		return r
	}, el)
	return strings.ToLower(strings.TrimRight(s, ". "))
}

// foldPath is p with every element folded: two paths with the same
// foldPath are one file on a case-insensitive checkout.
func foldPath(p string) string {
	els := strings.Split(p, "/")
	for i, el := range els {
		els[i] = fold(el)
	}
	return strings.Join(els, "/")
}

// deniedBuildFile names the entry of the built-in list that p matches, or
// "". Every element is folded first.
func deniedBuildFile(p string) string {
	els := strings.Split(p, "/")
	for i, el := range els {
		f := fold(el)
		for _, d := range buildDirs {
			if f == d {
				return d + "/"
			}
		}
		if i < len(els)-1 {
			continue
		}
		for _, pat := range buildFiles {
			if ok, _ := path.Match(pat, f); ok {
				return pat
			}
		}
		if len(els) == 1 {
			for _, pat := range rootBuildFiles {
				if f == pat {
					return pat
				}
			}
		}
	}
	return ""
}
