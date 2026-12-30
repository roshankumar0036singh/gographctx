#!/usr/bin/env sh
# Offline integration checks for the Unix release installer.
set -eu

installer="${1:-$(dirname "$0")/install.sh}"
case "$installer" in
  /*) ;;
  *) installer="$(pwd)/$installer" ;;
esac
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
mkdir -p "$root/bin" "$root/release" "$root/payload" "$root/target"
export TEST_RELEASE="$root/release"

# Keep the fixture independent of the host architecture and of the network.
cat > "$root/bin/uname" <<'MOCK'
#!/usr/bin/env sh
case "$1" in
  -s) echo Linux ;;
  -m) echo x86_64 ;;
  *) exit 1 ;;
esac
MOCK
cat > "$root/bin/curl" <<'MOCK'
#!/usr/bin/env sh
set -eu
[ "$#" -eq 4 ] && [ "$3" = -o ]
cp "$TEST_RELEASE/${2##*/}" "$4"
MOCK
cat > "$root/payload/gographctx" <<'MOCK'
#!/usr/bin/env sh
printf '%s\n' 'fixture binary'
MOCK
chmod +x "$root/bin/uname" "$root/bin/curl" "$root/payload/gographctx"
export PATH="$root/bin:$PATH"
archive=gographctx_0.2.0_linux_amd64.tar.gz
manifest="$TEST_RELEASE/checksums.txt"
tar -czf "$TEST_RELEASE/$archive" -C "$root/payload" gographctx
if command -v sha256sum >/dev/null 2>&1; then
  hash="$(sha256sum "$TEST_RELEASE/$archive" | awk '{print $1}')"
else
  hash="$(shasum -a 256 "$TEST_RELEASE/$archive" | awk '{print $1}')"
fi
wrong=0000000000000000000000000000000000000000000000000000000000000000
failures=0

check_install() {
  name="$1"
  expected="$2"
  printf '%s\n' 'previous binary' > "$root/target/gographctx"
  if sh "$installer" --version v0.2.0 --dir "$root/target" > "$root/output" 2>&1; then
    status=success
  else
    status=failure
  fi
  if [ "$expected" = success ]; then
    expected_content="$(cat "$root/payload/gographctx")"
  else
    expected_content='previous binary'
  fi
  if [ "$status" = "$expected" ] && [ "$(cat "$root/target/gographctx")" = "$expected_content" ]; then
    printf 'PASS %s\n' "$name"
  else
    printf 'FAIL %s (expected %s, got %s)\n' "$name" "$expected" "$status" >&2
    cat "$root/output" >&2
    failures=$((failures + 1))
  fi
}

printf '%s  %s\n' "$hash" "$archive" > "$manifest"
check_install valid success
printf '%s  %s\n' "$wrong" gographctx_0x2x0_linux_amd64.tarXgz "$hash" "$archive" > "$manifest"
check_install similar-name-before-valid success
printf '%s  %s\n' "$hash" another.tar.gz > "$manifest"
check_install missing failure
printf '%s  %s\n' "$wrong" "$archive" > "$manifest"
check_install mismatch failure
printf '%s  %s\n' "$hash" "$archive" > "$manifest"
printf 'modified fixture\n' >> "$TEST_RELEASE/$archive"
check_install modified-archive failure
[ "$failures" -eq 0 ]
