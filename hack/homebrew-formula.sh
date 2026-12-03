#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# The Homebrew formula of the takecare command (docs/release.md), written
# to standard output from a final release's checksums file: the macOS and
# Linux archives, on arm64 and amd64, with their SHA-256 as the signed
# checksums file lists them. The release workflow verifies that file's
# signature before it runs this script, then commits the formula as
# Formula/takecare.rb in Agaetis-IT/homebrew-tap.
#
# Usage: homebrew-formula.sh VERSION CHECKSUMS
#   VERSION    a final version, without its v (0.6.1); a release candidate
#              is refused: the tap carries final releases only
#   CHECKSUMS  takecare-VERSION-checksums.txt
#
# The formula installs the release's binary (no build from source), as
# the Formula Cookbook's url, sha256, on_macos/on_linux and on_arm/on_intel
# stanzas describe; Homebrew enters the archive's single top directory,
# takecare-VERSION-OS-ARCH/, before install runs. It also installs the
# shell completions with generate_completions_from_executable, which runs
# "takecare completion bash|zsh|fish" (formula.rb's default shell
# parameter): that command reads nothing and writes only its script on
# stdout (spec 13 §3.8).
set -euo pipefail

version="${1:-}" checksums="${2:-}"
[[ "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
  { echo "homebrew-formula: '${version}' is not a final version (x.y.z, without its v)" >&2; exit 2; }
[[ -f "$checksums" ]] || { echo "homebrew-formula: no checksums file '${checksums}'" >&2; exit 2; }

base="https://github.com/Agaetis-IT/takecare-agents/releases/download/v${version}"

# The SHA-256 of one archive: exactly one well-formed line names it.
sum() { # OS ARCH
  local name="takecare-${version}-${1}-${2}.tar.gz" lines
  lines="$(awk -v n="$name" '$2 == n' "$checksums")"
  if [[ "$(grep -c . <<<"$lines")" -ne 1 || ! "$lines" =~ ^[0-9a-f]{64}\ \ ${name//./\\.}$ ]]; then
    echo "homebrew-formula: ${checksums} has no single sha256 line for ${name}" >&2
    return 1
  fi
  echo "${lines%% *}"
}

darwin_arm64="$(sum darwin arm64)"
darwin_amd64="$(sum darwin amd64)"
linux_arm64="$(sum linux arm64)"
linux_amd64="$(sum linux amd64)"

cat <<EOF
# Written by hack/homebrew-formula.sh of Agaetis-IT/takecare-agents at each
# final release, from the release's signed checksums file: do not edit it
# here, the next release replaces it.
class Takecare < Formula
  desc "Set up and keep a TakeCare Agents install, the AIOps staff for Kubernetes"
  homepage "https://github.com/Agaetis-IT/takecare-agents"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "${base}/takecare-${version}-darwin-arm64.tar.gz"
      sha256 "${darwin_arm64}"
    end
    on_intel do
      url "${base}/takecare-${version}-darwin-amd64.tar.gz"
      sha256 "${darwin_amd64}"
    end
  end

  on_linux do
    on_arm do
      url "${base}/takecare-${version}-linux-arm64.tar.gz"
      sha256 "${linux_arm64}"
    end
    on_intel do
      url "${base}/takecare-${version}-linux-amd64.tar.gz"
      sha256 "${linux_amd64}"
    end
  end

  def install
    bin.install "takecare"
    generate_completions_from_executable(bin/"takecare", "completion")
    prefix.install "LICENSE", "NOTICE", "licenses"
  end

  test do
    assert_match "takecare v#{version}", shell_output("#{bin}/takecare version")
  end
end
EOF
