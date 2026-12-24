#!/usr/bin/env bats
# tests/build/package-app.bats — build/package-app.sh acceptance checks.
#
# Assembles dist/NTFSGo.app from the Go and Swift binaries + resources/Info.plist +
# resources/AppIcon.icns + the privileged helper. Ad-hoc signs everything (L4).

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"

  RELEASE_DIR="$(mktemp -d)"
  OUT_DIR="$(mktemp -d)"

  # Keep the generated manifest and test-only runtime fixtures outside the checkout.
  local fixture="$OUT_DIR/checkout"
  mkdir -p "$fixture/build" "$fixture/helper" "$fixture/vendor/bin"
  cp "$REPO_ROOT/build/package-app.sh" "$fixture/build/"
  cp "$REPO_ROOT/helper/"{GeneratedCLIManifest.swift,Info.plist} "$fixture/helper/"
  local item
  for item in cli resources install.sh LICENSE THIRD_PARTY_LICENSES.md build/lib build/verify-runtime-alpine.sh build/sources.lock vendor/src; do
    ln -s "$REPO_ROOT/$item" "$fixture/$item"
  done
  SCRIPT="$fixture/build/package-app.sh"

  # Real Mach-O fixtures (codesign needs a real binary) standing in for the swift-build
  # release output, named exactly what `swift build -c release` would produce.
  cp /bin/echo "$RELEASE_DIR/NTFSGo"
  cp /bin/echo "$RELEASE_DIR/ntfsgo-xpc"
  local mock_c="$RELEASE_DIR/mock.c"
  printf '#include <stdio.h>\n#include <string.h>\nint main(int argc, char **argv) {\n  if (argc > 1 && strcmp(argv[1], "--print-tree-hash") == 0) {\n    printf("mocktreehash1234567890abcdef123\\n");\n  }\n  return 0;\n}\n' > "$mock_c"
  if command -v xcrun >/dev/null 2>&1; then
    xcrun --sdk macosx clang "$mock_c" -o "$RELEASE_DIR/ntfsgo-helper"
  else
    clang "$mock_c" -o "$RELEASE_DIR/ntfsgo-helper"
  fi
  rm -f "$mock_c"
  chmod +x "$RELEASE_DIR/NTFSGo" "$RELEASE_DIR/ntfsgo-helper"

  export NTFSMAC_SWIFT_RELEASE_DIR="$RELEASE_DIR"
  export NTFSMAC_APP_OUT_DIR="$OUT_DIR"
  export NTFSMAC_SKIP_SWIFT_BUILD=1 NTFSMAC_SKIP_GO_BUILD=1
  APP="$OUT_DIR/NTFSGo.app"

  # T16c: a stand-in bundled guest pinned to this checkout's runtime version.
  (
    source "$REPO_ROOT/build/lib/lock.sh"
    source "$REPO_ROOT/cli/lib/runtime-alpine.sh"
    runtime_alpine_load
    for tool in anylinuxfs init-rootfs; do
      printf '%s\n' "$ALPINE_RUNTIME_REF" "$ALPINE_RUNTIME_BASE_DIR" "$ALPINE_RUNTIME_VERSION" > "$fixture/vendor/bin/$tool"
      chmod +x "$fixture/vendor/bin/$tool"
    done
    printf 'guest' > "$OUT_DIR/guest.tar.xz"
    printf 'GUEST_ARCHIVE_SHA256=%s\nGUEST_RUNTIME_VERSION=%s\n' \
      "$(shasum -a 256 "$OUT_DIR/guest.tar.xz" | cut -d' ' -f1)" "$ALPINE_RUNTIME_VERSION" > "$OUT_DIR/guest.lock"
  )
  export NTFSMAC_GUEST_ARCHIVE="$OUT_DIR/guest.tar.xz" NTFSMAC_GUEST_LOCK="$OUT_DIR/guest.lock"
}

teardown() {
  rm -rf "$RELEASE_DIR" "$OUT_DIR"
}

@test "package-app.sh exists and is executable" {
  [ -x "$SCRIPT" ]
}

@test "assembles NTFSGo.app with the expected bundle structure" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ -d "$APP" ]
  [ -f "$APP/Contents/Info.plist" ]
  [ -f "$APP/Contents/MacOS/NTFSGo" ]
  [ -x "$APP/Contents/MacOS/ntfsgo-xpc" ]
  codesign --verify --strict -R='identifier "io.github.tigatron.ntfsgo.xpc"' "$APP/Contents/MacOS/ntfsgo-xpc"
  codesign --verify --strict --deep --all-architectures "$APP"
  cmp "$REPO_ROOT/resources/Info.plist" "$APP/Contents/Resources/cli-src/resources/Info.plist"
  [ "$(find "$APP" -type f \( -perm -0100 -o -perm -0010 -o -perm -0001 \) | wc -l)" -eq 3 ]
  [ ! -x "$APP/Contents/Resources/cli-src/install.sh" ]
  /usr/bin/gzip -dc "$APP/Contents/Resources/cli-src/vendor/bin/anylinuxfs.gz" | cmp - "$OUT_DIR/checkout/vendor/bin/anylinuxfs"
  [ -f "$APP/Contents/Resources/AppIcon.icns" ]
  cmp "$REPO_ROOT/LICENSE" "$APP/Contents/Resources/LICENSE"
  cmp "$REPO_ROOT/THIRD_PARTY_LICENSES.md" "$APP/Contents/Resources/THIRD_PARTY_LICENSES.md"
  cmp "$REPO_ROOT/vendor/src/anylinuxfs/LICENSE" "$APP/Contents/Resources/anylinuxfs-LICENSE"
  run codesign -d -r- "$APP"
  [ "$status" -eq 0 ]
  [[ "$output" == *'designated => identifier "io.github.tigatron.ntfsgo"'* ]] || false
  [ -f "$APP/Contents/Resources/cli-src/cli/pf/ntfsmac.anchor.tmpl" ]
  [ -f "$APP/Contents/Library/LaunchServices/io.github.tigatron.ntfsgo.helper" ]
}

@test "Contents/Info.plist declares CFBundleExecutable matching the launcher binary" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run /usr/libexec/PlistBuddy -c "Print :CFBundleExecutable" "$APP/Contents/Info.plist"
  [ "$status" -eq 0 ]
  [ "$output" = "NTFSGo" ]
}

@test "resources describe a regular desktop app with the trusted helper and matching tray artwork" {
  local info="$REPO_ROOT/resources/Info.plist" label="io.github.tigatron.ntfsgo.helper"
  run /usr/libexec/PlistBuddy -c 'Print :LSUIElement' "$info"
  [ "$status" -ne 0 ]
  [ "$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$info")" = 'io.github.tigatron.ntfsgo' ]
  [ "$(/usr/libexec/PlistBuddy -c "Print :SMPrivilegedExecutables:$label" "$info")" = "identifier \"$label\"" ]
  cmp "$REPO_ROOT/resources/tray.png" "$REPO_ROOT/internal/desktop/assets/tray.png"
}

@test "resources/Info.plist is the single product version source for helper and CLI diagnostics" {
  # shellcheck source=../../cli/lib/version.sh
  source "$REPO_ROOT/cli/lib/version.sh"
  ntfsmac_load_product_version "$REPO_ROOT"
  run /usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" "$REPO_ROOT/resources/Info.plist"
  [ "$status" -eq 0 ]
  [ "$output" = "$NTFSMAC_VERSION" ]
  run /usr/libexec/PlistBuddy -c "Print :CFBundleVersion" "$REPO_ROOT/resources/Info.plist"
  [ "$output" = "$NTFSMAC_BUILD_VERSION" ]
  run /usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" "$REPO_ROOT/helper/Info.plist"
  [ "$output" = "$NTFSMAC_VERSION" ]
  run /usr/libexec/PlistBuddy -c "Print :CFBundleVersion" "$REPO_ROOT/helper/Info.plist"
  [ "$output" = "$NTFSMAC_BUILD_VERSION" ]
}

@test "package-app hard-stops before build when canonical version metadata drifts" {
  local mismatched_info="$OUT_DIR/mismatched-Info.plist"
  cp "$REPO_ROOT/resources/Info.plist" "$mismatched_info"
  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString 999" "$mismatched_info"
  NTFSMAC_PRODUCT_INFO_PLIST_OVERRIDE="$mismatched_info" run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"does not match app version"* ]]
}

@test "ad-hoc signs the helper, XPC bridge, Go executable and outer bundle" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]

  run codesign -dv "$APP/Contents/MacOS/ntfsgo-xpc"
  [ "$status" -eq 0 ]
  [[ "$output" == *"Signature=adhoc"* ]] || false

  run codesign -dv "$APP/Contents/Library/LaunchServices/io.github.tigatron.ntfsgo.helper"
  [ "$status" -eq 0 ]
  [[ "$output" == *"Signature=adhoc"* ]] || false

  run codesign -dv "$APP/Contents/MacOS/NTFSGo"
  [ "$status" -eq 0 ]
  [[ "$output" == *"Signature=adhoc"* ]] || false

  run codesign -dv "$APP"
  [ "$status" -eq 0 ]
  [[ "$output" == *"Signature=adhoc"* ]]
}

@test "Package.swift embeds the helper's Info.plist/launchd.plist sections SMJobBless needs" {
  # The Mach-O __info_plist/__launchd_plist sections are added at `swift build` link time
  # (Package.swift's linkerSettings on the ntfsgo-helper target), not by this script — this
  # script only copies+signs the already-linked binary. A fixture binary standing in for the
  # real swift-build output has no such sections, so verify the linker wiring statically
  # instead of otool-ing a fixture that was never actually linked with these flags.
  run grep -c -- '__info_plist' "$REPO_ROOT/Package.swift"
  [ "$status" -eq 0 ]
  run grep -c -- '__launchd_plist' "$REPO_ROOT/Package.swift"
  [ "$status" -eq 0 ]
}

@test "still ad-hoc only — never a real Developer ID / paid cert signing identity (L4)" {
  run grep -E -- '-s\s+"?[A-Za-z0-9]' "$SCRIPT"
  [ "$status" -ne 0 ]
}

@test "fails clearly when the Go release binaries are missing" {
  rm -f "$RELEASE_DIR/NTFSGo"
  run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]]
}

@test "ships the bundled guest in cli-src and hard-stops without one" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  cmp "$NTFSMAC_GUEST_ARCHIVE" "$APP/Contents/Resources/cli-src/vendor/guest/guest.tar.xz"
  cmp "$NTFSMAC_GUEST_LOCK" "$APP/Contents/Resources/cli-src/build/guest.lock"
  rm -rf "$APP"
  NTFSMAC_GUEST_ARCHIVE="$OUT_DIR/missing.tar.xz" run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"bundled guest"* ]]
}

@test "package-app: shipped binaries carry no build-machine paths (debug info is stripped)" {
  # A debug build records its source and object paths, e.g. /Users/<name>/Projects/...
  local src_dir="$RELEASE_DIR/leakmarker-src"
  mkdir -p "$src_dir"
  printf 'int main(void) { return 0; }\n' > "$src_dir/bridge.c"
  (cd "$src_dir" && xcrun --sdk macosx clang -g -c bridge.c -o bridge.o && xcrun --sdk macosx clang bridge.o -o "$RELEASE_DIR/ntfsgo-xpc")
  grep -qaF leakmarker-src "$RELEASE_DIR/ntfsgo-xpc"
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  ! grep -qaF leakmarker-src "$APP/Contents/MacOS/ntfsgo-xpc" || false
  codesign --verify --strict "$APP/Contents/MacOS/ntfsgo-xpc"
}

@test "package-app: a shipped binary that still names this checkout is a HARD-STOP" {
  printf 'const char *path = "%s"; int main(void) { return *path; }\n' "$OUT_DIR/checkout" > "$RELEASE_DIR/leak.c"
  xcrun --sdk macosx clang "$RELEASE_DIR/leak.c" -o "$RELEASE_DIR/NTFSGo"
  run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"NTFSGo still names a build-machine path"* ]]
}
