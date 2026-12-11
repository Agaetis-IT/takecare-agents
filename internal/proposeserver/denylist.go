// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"path"
	"strings"
)

// buildFiles are the base names, in any directory, of the files a forge, a
// CI service, a build tool or a developer's tooling runs or reads to decide
// what to run (spec 12 §6.2 item 2). They are lower case and matched, with
// path.Match, against a path element folded by fold. The Mécano proposes
// deployment manifests; none of these is one.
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
	// GitHub actions, wherever they are.
	"action.yml", "action.yaml",
	// Git's own attributes and submodules.
	".gitattributes", ".gitmodules",
	// Hooks and the developer's environment.
	".pre-commit-config.yaml", ".pre-commit-hooks.yaml", "lefthook.yml", "lefthook.yaml", ".lefthook.yml",
	".envrc", ".devcontainer.json",
	// JavaScript: lifecycle scripts, registries and lock files.
	"package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "pnpm-workspace.yaml",
	"bun.lockb", "bun.lock", "bunfig.toml", "deno.json", "deno.jsonc", ".npmrc", ".yarnrc", ".yarnrc.yml",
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
