#!/usr/bin/env bats
# T22: build/update-tap.sh points the tap's formula and cask at a new release's artifacts.

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/build/update-tap.sh"
  WORK="$(mktemp -d "${BATS_TMPDIR:-${TMPDIR:-/tmp}}/update-tap.XXXXXX")"
  TAP="$WORK/tap"
  mkdir -p "$TAP/Formula" "$TAP/Casks"
  cat > "$TAP/Formula/ntfsgo.rb" <<'RB'
class Ntfsgo < Formula
  url "https://github.com/Tigatron/ntfsmac/releases/download/v4.0/ntfsgo-cli-v4.0.241026.tar.gz"
  version "4.0.241026"
  sha256 "ec56c7ec4c3bdf43cd81b1d9d0012160b7f87439d1f240fa6ef0c1b49e2e77fa"

  head do
    url "https://github.com/Tigatron/ntfsmac.git", branch: "main"
  end
end
RB
  cat > "$TAP/Casks/ntfsgo.rb" <<'RB'
cask "ntfsgo" do
  version "4.0.241026"
  sha256 "9a8fcf303b4fb390c82845ee9babb685a768dececdebfb6602cb10c3307e0f74"

  url "https://github.com/Tigatron/ntfsmac/releases/download/v#{version}/NTFSGo.dmg"
end
RB
  mkdir -p "$WORK/tree/vendor/guest" "$WORK/tree/build"
  printf 'guest' > "$WORK/tree/vendor/guest/guest.tar.xz"
  printf 'lock' > "$WORK/tree/build/guest.lock"
  CLI="$WORK/ntfsgo-cli-v4.1.250101.tar.gz"
  DMG="$WORK/NTFSGo.dmg"
  tar -czf "$CLI" -C "$WORK/tree" vendor build
  printf 'dmg' > "$DMG"
}

teardown() { rm -rf "$WORK"; }

sha() { shasum -a 256 "$1" | cut -d' ' -f1; }

@test "update-tap: rewrites the formula url/sha256 (version comes from the url) and the cask version/sha256" {
  run "$SCRIPT" --tap "$TAP" --version 4.1.250101 --cli "$CLI" --dmg "$DMG"
  [ "$status" -eq 0 ]
  grep -qF 'url "https://github.com/Tigatron/ntfsmac/releases/download/v4.1.250101/ntfsgo-cli-v4.1.250101.tar.gz"' "$TAP/Formula/ntfsgo.rb"
  ! grep -qE '^  version ' "$TAP/Formula/ntfsgo.rb" || false
  grep -qF "  sha256 \"$(sha "$CLI")\"" "$TAP/Formula/ntfsgo.rb"
  grep -qF 'url "https://github.com/Tigatron/ntfsmac.git", branch: "main"' "$TAP/Formula/ntfsgo.rb"
  grep -qF '  version "4.1.250101"' "$TAP/Casks/ntfsgo.rb"
  grep -qF 'url "https://github.com/Tigatron/ntfsmac/releases/download/v#{version}/NTFSGo.dmg"' "$TAP/Casks/ntfsgo.rb"
  grep -qF "  sha256 \"$(sha "$DMG")\"" "$TAP/Casks/ntfsgo.rb"
}

@test "update-tap: a cask for another image leaves both recipes unchanged" {
  sed -i '' 's/NTFSGo\.dmg/Other.dmg/' "$TAP/Casks/ntfsgo.rb"
  cp "$TAP/Casks/ntfsgo.rb" "$WORK/cask.before"
  cp "$TAP/Formula/ntfsgo.rb" "$WORK/formula.before"
  run "$SCRIPT" --tap "$TAP" --version 4.1.250101 --cli "$CLI" --dmg "$DMG"
  [ "$status" -ne 0 ]
  [[ "$output" == *"the cask must download NTFSGo.dmg"* ]] || false
  cmp "$WORK/cask.before" "$TAP/Casks/ntfsgo.rb"
  cmp "$WORK/formula.before" "$TAP/Formula/ntfsgo.rb"
}

@test "update-tap: refuses a malformed version or artifacts named for another version" {
  run "$SCRIPT" --tap "$TAP" --version 4.1 --cli "$CLI" --dmg "$DMG"
  [ "$status" -ne 0 ]
  run "$SCRIPT" --tap "$TAP" --version 4.1.250102 --cli "$CLI" --dmg "$DMG"
  [ "$status" -ne 0 ]
  [[ "$output" == *HARD-STOP* ]]
  grep -qF '  version "4.0.241026"' "$TAP/Formula/ntfsgo.rb"
}

@test "update-tap: refuses a CLI tarball without the bundled guest, or with the GPL source bundle (T16c)" {
  tar -czf "$CLI" -C "$WORK/tree" build
  run "$SCRIPT" --tap "$TAP" --version 4.1.250101 --cli "$CLI" --dmg "$DMG"
  [ "$status" -ne 0 ]
  [[ "$output" == *guest* ]]
  printf 'src' > "$WORK/tree/vendor/guest/ntfsgo-guest-source.tar"
  tar -czf "$CLI" -C "$WORK/tree" vendor build
  run "$SCRIPT" --tap "$TAP" --version 4.1.250101 --cli "$CLI" --dmg "$DMG"
  [ "$status" -ne 0 ]
  grep -qF '  version "4.0.241026"' "$TAP/Casks/ntfsgo.rb"
}

@test "update-tap: never commits or pushes" {
  ! grep -qE 'git (commit|push)' "$SCRIPT"
}
