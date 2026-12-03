# Written by hack/homebrew-formula.sh of Agaetis-IT/takecare-agents at each
# final release, from the release's signed checksums file: do not edit it
# here, the next release replaces it.
class Takecare < Formula
  desc "Set up and keep a TakeCare Agents install, the AIOps staff for Kubernetes"
  homepage "https://github.com/Agaetis-IT/takecare-agents"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/Agaetis-IT/takecare-agents/releases/download/v1.2.3/takecare-1.2.3-darwin-arm64.tar.gz"
      sha256 "3030303030303030303030303030303030303030303030303030303030303030"
    end
    on_intel do
      url "https://github.com/Agaetis-IT/takecare-agents/releases/download/v1.2.3/takecare-1.2.3-darwin-amd64.tar.gz"
      sha256 "1010101010101010101010101010101010101010101010101010101010101010"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/Agaetis-IT/takecare-agents/releases/download/v1.2.3/takecare-1.2.3-linux-arm64.tar.gz"
      sha256 "7070707070707070707070707070707070707070707070707070707070707070"
    end
    on_intel do
      url "https://github.com/Agaetis-IT/takecare-agents/releases/download/v1.2.3/takecare-1.2.3-linux-amd64.tar.gz"
      sha256 "5050505050505050505050505050505050505050505050505050505050505050"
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
