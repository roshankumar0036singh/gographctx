# frozen_string_literal: true

# Homebrew formula for installing the GoGraphCtx static binary.
class Gographctx < Formula
  desc "Single-binary code graph indexer and confidence-aware MCP server"
  homepage "https://github.com/roshankumar0036singh/gographctx"
  version "0.3.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/roshankumar0036singh/gographctx/releases/download/v#{version}/gographctx_#{version}_darwin_arm64.tar.gz"
      sha256 "e087745de1b8e7ce7bccadc4f2d6433a7ae4c78af66a6cd91d502fb86ce4e4f5"
    end

    on_intel do
      url "https://github.com/roshankumar0036singh/gographctx/releases/download/v#{version}/gographctx_#{version}_darwin_amd64.tar.gz"
      sha256 "68b3be1c2faddc3461a893a67be897af0424d66c8279fa2840770048c555731c"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/roshankumar0036singh/gographctx/releases/download/v#{version}/gographctx_#{version}_linux_arm64.tar.gz"
      sha256 "b9fad30fbb77d670645f70ebec30dc6aedf8380b7aa8e078ee8c31e2f8885196"
    end

    on_intel do
      url "https://github.com/roshankumar0036singh/gographctx/releases/download/v#{version}/gographctx_#{version}_linux_amd64.tar.gz"
      sha256 "8546e0ae47f960a6ab0bc177474b9e32119df8d2650ac497fdc74bbdb8b94e5a"
    end
  end

  def install
    bin.install "gographctx"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/gographctx version")
  end
end
