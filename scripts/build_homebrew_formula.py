#!/usr/bin/env python3
"""Generate or verify the Homebrew formula (Formula/gographctx.rb) from release checksums."""

from __future__ import annotations

import argparse
import re
import sys
import urllib.request
from pathlib import Path

DEFAULT_REPO = "roshankumar0036singh/gographctx"
DEFAULT_OUT = Path("Formula/gographctx.rb")

TARGETS = (
    ("darwin", "arm64"),
    ("darwin", "amd64"),
    ("linux", "arm64"),
    ("linux", "amd64"),
)

SHA256_LINE_RE = re.compile(r"^([0-9a-fA-F]{64})\s+\*?(\S+)$")


def normalize_version(raw: str) -> str:
    """Strip a leading 'v' prefix and validate that a version string remains."""
    version = raw.strip().lstrip("v")
    if not version or any(ch.isspace() for ch in version):
        raise ValueError(f"invalid version string: {raw!r}")
    return version


def parse_checksums(text: str, version: str) -> dict[tuple[str, str], str]:
    """Extract SHA-256 checksums for all supported Homebrew archive targets."""
    by_filename: dict[str, str] = {}
    for line in text.splitlines():
        stripped = line.strip()
        if not stripped:
            continue
        match = SHA256_LINE_RE.match(stripped)
        if not match:
            continue
        digest, filename = match.group(1).lower(), match.group(2)
        by_filename[filename] = digest

    result: dict[tuple[str, str], str] = {}
    missing: list[str] = []
    for goos, goarch in TARGETS:
        archive = f"gographctx_{version}_{goos}_{goarch}.tar.gz"
        if archive not in by_filename:
            missing.append(archive)
        else:
            result[(goos, goarch)] = by_filename[archive]

    if missing:
        raise ValueError(
            "checksums.txt is missing required Homebrew archive(s): "
            + ", ".join(missing)
        )
    return result


def render_formula(
    version: str,
    checksums: dict[tuple[str, str], str],
    repo: str = DEFAULT_REPO,
) -> str:
    """Render a Homebrew formula matching rubocop/brew style conventions."""
    base_url = f"https://github.com/{repo}/releases/download/v#{{version}}"
    return f'''# frozen_string_literal: true

# Homebrew formula for installing the GoGraphCtx static binary.
class Gographctx < Formula
  desc "Single-binary code graph indexer and confidence-aware MCP server"
  homepage "https://github.com/{repo}"
  version "{version}"
  license "MIT"

  on_macos do
    on_arm do
      url "{base_url}/gographctx_#{{version}}_darwin_arm64.tar.gz"
      sha256 "{checksums[("darwin", "arm64")]}"
    end

    on_intel do
      url "{base_url}/gographctx_#{{version}}_darwin_amd64.tar.gz"
      sha256 "{checksums[("darwin", "amd64")]}"
    end
  end

  on_linux do
    on_arm do
      url "{base_url}/gographctx_#{{version}}_linux_arm64.tar.gz"
      sha256 "{checksums[("linux", "arm64")]}"
    end

    on_intel do
      url "{base_url}/gographctx_#{{version}}_linux_amd64.tar.gz"
      sha256 "{checksums[("linux", "amd64")]}"
    end
  end

  def install
    bin.install "gographctx"
  end

  test do
    assert_match version.to_s, shell_output("#{{bin}}/gographctx version")
  end
end
'''


def load_checksums_text(
    checksums_path: Path | None,
    checksums_url: str | None,
    version: str,
    repo: str,
) -> str:
    """Read checksums.txt from a local path or download it from the GitHub release."""
    if checksums_path is not None:
        return checksums_path.read_text(encoding="utf-8")
    url = checksums_url or f"https://github.com/{repo}/releases/download/v{version}/checksums.txt"
    with urllib.request.urlopen(url, timeout=30) as resp:  # noqa: S310
        return resp.read().decode("utf-8")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Generate or verify Formula/gographctx.rb from release checksums.txt."
    )
    parser.add_argument(
        "--version",
        required=True,
        help="Release version or tag (e.g. v0.3.0 or 0.3.0).",
    )
    parser.add_argument(
        "--checksums",
        type=Path,
        default=None,
        help="Path to local checksums.txt (if omitted, downloads from GitHub release).",
    )
    parser.add_argument(
        "--checksums-url",
        default=None,
        help="Optional override URL for checksums.txt.",
    )
    parser.add_argument(
        "--repo",
        default=DEFAULT_REPO,
        help=f"GitHub owner/repo (default: {DEFAULT_REPO}).",
    )
    parser.add_argument(
        "--out",
        type=Path,
        default=DEFAULT_OUT,
        help=f"Output formula path (default: {DEFAULT_OUT}).",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify that --out matches the generated formula without writing.",
    )

    args = parser.parse_args(argv)
    version = normalize_version(args.version)
    text = load_checksums_text(args.checksums, args.checksums_url, version, args.repo)
    checksums = parse_checksums(text, version)
    rendered = render_formula(version=version, checksums=checksums, repo=args.repo)

    if args.check:
        if not args.out.exists():
            print(f"formula file does not exist: {args.out}", file=sys.stderr)
            return 1
        existing = args.out.read_text(encoding="utf-8")
        if existing != rendered:
            print(f"formula {args.out} is out of sync with checksums", file=sys.stderr)
            return 1
        print(f"OK: {args.out} is in sync for v{version}")
        return 0

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(rendered, encoding="utf-8")
    print(f"Wrote {args.out} for v{version}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
