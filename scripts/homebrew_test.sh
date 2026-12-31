#!/usr/bin/env sh
# Offline integration checks for the Homebrew formula generator.
set -eu

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
script="$repo_root/scripts/build_homebrew_formula.py"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

checksums="$tmp/checksums.txt"
formula="$tmp/gographctx.rb"

sha_tool() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# Build deterministic dummy archives for all 4 Homebrew targets.
mkdir -p "$tmp/payload"
printf '#!/usr/bin/env sh\necho "gographctx 0.3.0"\n' > "$tmp/payload/gographctx"
chmod +x "$tmp/payload/gographctx"

: > "$checksums"
for target in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
  archive="gographctx_0.3.0_${target}.tar.gz"
  tar -czf "$tmp/$archive" -C "$tmp/payload" gographctx
  printf '%s  %s\n' "$(sha_tool "$tmp/$archive")" "$archive" >> "$checksums"
done

# 1. Generate formula and verify --check passes.
python3 "$script" --version v0.3.0 --checksums "$checksums" --out "$formula"
python3 "$script" --version 0.3.0 --checksums "$checksums" --out "$formula" --check

# 2. Verify Ruby syntax if ruby is available.
if command -v ruby >/dev/null 2>&1; then
  ruby -c "$formula"
fi

# 3. Verify --check fails when formula is modified.
printf '# drift\n' >> "$formula"
if python3 "$script" --version v0.3.0 --checksums "$checksums" --out "$formula" --check 2>/dev/null; then
  echo "FAIL: expected --check to fail on modified formula" >&2
  exit 1
fi
echo "PASS modified-formula-check-fails"

# 4. Verify missing platform archive fails loudly.
grep -v 'linux_arm64' "$checksums" > "$tmp/incomplete.txt"
if python3 "$script" --version v0.3.0 --checksums "$tmp/incomplete.txt" --out "$formula" 2>/dev/null; then
  echo "FAIL: expected incomplete checksums.txt to fail" >&2
  exit 1
fi
echo "PASS incomplete-checksums-fails"
