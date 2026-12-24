#!/bin/bash
# Assemble NTFSGo.app. Stage the exact offline runtime once, pin its hash in
# the helper, and sign nested Swift tools before the Go host bundle.
set -uo pipefail

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
REPO_ROOT="$(cd -- "$SCRIPT_DIR/.." &>/dev/null && pwd)"

RELEASE_DIR="${NTFSMAC_SWIFT_RELEASE_DIR:-$REPO_ROOT/.build/release}"
OUT_DIR="${NTFSMAC_APP_OUT_DIR:-$REPO_ROOT/dist}"
APP="$OUT_DIR/NTFSGo.app"

APP_BIN_NAME="NTFSGo"
HELPER_BIN_NAME="ntfsgo-helper"
XPC_BIN_NAME="ntfsgo-xpc"

plist_get() {
  /usr/libexec/PlistBuddy -c "Print :$2" "$1"
}

validate_product_versions() {
  local product_info="${NTFSMAC_PRODUCT_INFO_PLIST_OVERRIDE:-$REPO_ROOT/resources/Info.plist}"
  if [[ ! -r "$product_info" ]]; then
    echo "package-app: HARD-STOP — product version source missing: $product_info" >&2
    return 1
  fi

  local helper_release helper_build
  canonical_release="$(plist_get "$product_info" CFBundleShortVersionString)" || return 1
  canonical_build="$(plist_get "$product_info" CFBundleVersion)" || return 1
  helper_release="$(plist_get "$REPO_ROOT/helper/Info.plist" CFBundleShortVersionString)" || return 1
  helper_build="$(plist_get "$REPO_ROOT/helper/Info.plist" CFBundleVersion)" || return 1
  if [[ "$helper_release" != "$canonical_release" || "$helper_build" != "$canonical_build" ]]; then
    echo "package-app: HARD-STOP — helper version $helper_release ($helper_build) does not match app version $canonical_release ($canonical_build)" >&2
    return 1
  fi
}

swift_build_release() {
  local -a args=(-c release --package-path "$REPO_ROOT")
  # Codex/CI may already run inside a filesystem sandbox; SwiftPM's nested sandbox cannot be
  # created there. This opt-in disables only SwiftPM's inner process sandbox, never the outer
  # runner or any repository safety gate.
  [[ "${NTFSMAC_SWIFTPM_DISABLE_SANDBOX:-}" == "1" ]] && args+=(--disable-sandbox)
  swift build "${args[@]}"
}

go_build_release() (
  cd "$REPO_ROOT" || exit 1
  local -a tool=(go)
  if command -v mise >/dev/null && mise where go@1.27.5 >/dev/null 2>&1; then
    tool=(mise exec go@1.27.5 -- go)
  fi
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 "${tool[@]}" build -mod=readonly -tags=mygo_nowebview -trimpath -buildvcs=false \
    -ldflags="-s -w -X github.com/egoist/mygo.production=1 -X github.com/Tigatron/ntfsgo/internal/identity.Version=${canonical_release}.${canonical_build}" \
    -o "$RELEASE_DIR/NTFSGo" "$REPO_ROOT/cmd/ntfsgo"
)

cleanup() {
  if [[ -n "${manifest_backup:-}" ]]; then
    cp "$manifest_backup" "$manifest_file" && rm -f "$manifest_backup"
  fi
  if [[ -n "${cli_stage:-}" ]]; then rm -rf "$cli_stage"; fi
}

main() {
  local canonical_release canonical_build
  validate_product_versions || exit 1

  manifest_file="$REPO_ROOT/helper/GeneratedCLIManifest.swift"
  cli_stage=''
  manifest_backup=''
  if [[ -z "${NTFSMAC_KEEP_GENERATED_MANIFEST:-}" ]]; then
    manifest_backup="$(mktemp)" || exit 1
    cp "$manifest_file" "$manifest_backup" || exit 1
    trap cleanup EXIT
  fi

  if [[ -z "${NTFSMAC_SKIP_SWIFT_BUILD:-}" ]]; then
    echo "package-app: swift build -c release (pass 1 — placeholder hash, hashing tool only)"
    if ! swift_build_release; then
      echo "package-app: HARD-STOP — swift build -c release (pass 1) failed" >&2
      exit 1
    fi
  fi

  local app_bin="$RELEASE_DIR/$APP_BIN_NAME"
  local helper_bin="$RELEASE_DIR/$HELPER_BIN_NAME"
  local xpc_bin="$RELEASE_DIR/$XPC_BIN_NAME"
  if [[ ! -x "$xpc_bin" ]]; then
    echo "package-app: HARD-STOP — $xpc_bin missing (expected swift build -c release output)" >&2
    exit 1
  fi
  if [[ "${NTFSMAC_SKIP_GO_BUILD:-}" != 1 ]] && ! go_build_release; then
    echo "package-app: HARD-STOP — Go release build failed" >&2
    exit 1
  fi
  if [[ ! -x "$app_bin" ]]; then
    echo "package-app: HARD-STOP — $app_bin missing (expected Go release output)" >&2
    exit 1
  fi
  if [[ ! -f "$helper_bin" ]]; then
    echo "package-app: HARD-STOP — $helper_bin missing (expected swift build -c release output)" >&2
    exit 1
  fi

  # Assemble the cli-src staging tree once, in a scratch dir, before hashing or copying it
  # anywhere — hashed here (pass-1 helper, still carrying the placeholder) and later copied
  # byte-for-byte into Contents/Resources/cli-src/, so the hash pass-2's helper ships with is
  # guaranteed to match exactly what the bundle actually contains.
  cli_stage="$(mktemp -d)" || exit 1
  trap cleanup EXIT
  mkdir -p "$cli_stage/vendor/bin" "$cli_stage/vendor/kernel" "$cli_stage/cli/commands" "$cli_stage/cli/lib" "$cli_stage/cli/pf" "$cli_stage/build/lib" "$cli_stage/resources"
  if ! cp "$REPO_ROOT/install.sh" "$cli_stage/install.sh"; then
    echo "package-app: HARD-STOP — failed to stage install.sh" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT"/vendor/bin/* "$cli_stage/vendor/bin/"; then
    echo "package-app: HARD-STOP — failed to stage vendor/bin/*" >&2
    exit 1
  fi
  rm -f "$cli_stage/vendor/bin/gvproxy"  # never ship a gvproxy a pre-trim build left behind
  if ! cp "$REPO_ROOT"/cli/commands/*.sh "$cli_stage/cli/commands/"; then
    echo "package-app: HARD-STOP — failed to stage cli/commands/*.sh" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT"/cli/lib/*.sh "$cli_stage/cli/lib/"; then
    echo "package-app: HARD-STOP — failed to stage cli/lib/*.sh" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT"/cli/pf/*.tmpl "$cli_stage/cli/pf/"; then
    echo "package-app: HARD-STOP — failed to stage cli/pf/*.tmpl" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT/resources/Info.plist" "$cli_stage/resources/Info.plist"; then
    echo "package-app: HARD-STOP — failed to stage canonical resources/Info.plist" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT/build/sources.lock" "$cli_stage/build/sources.lock"; then
    echo "package-app: HARD-STOP — failed to stage build/sources.lock" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT/build/lib/lock.sh" "$cli_stage/build/lib/lock.sh"; then
    echo "package-app: HARD-STOP — failed to stage build/lib/lock.sh" >&2
    exit 1
  fi
  # T16c: every app bundle ships the guest the first mount unpacks offline; never a network fallback.
  local guest_archive="${NTFSMAC_GUEST_ARCHIVE:-$REPO_ROOT/vendor/guest/guest.tar.xz}"
  local guest_lock="${NTFSMAC_GUEST_LOCK:-$REPO_ROOT/build/guest.lock}"
  if ! "$REPO_ROOT/build/lib/guest-artifact.sh" "$guest_archive" "$guest_lock"; then
    echo "package-app: HARD-STOP — bundled guest check failed" >&2
    exit 1
  fi
  mkdir -p "$cli_stage/vendor/guest"
  if ! cp "$guest_archive" "$cli_stage/vendor/guest/guest.tar.xz" ||
    ! cp "$guest_lock" "$cli_stage/build/guest.lock"; then
    echo "package-app: HARD-STOP — failed to stage the bundled guest" >&2
    exit 1
  fi
  if [[ -d "$REPO_ROOT/vendor/kernel" ]]; then
    cp "$REPO_ROOT"/vendor/kernel/* "$cli_stage/vendor/kernel/" 2>/dev/null || true
    # Never ship the unused 4K-page kernel a pre-trim fetch may have left in vendor/kernel.
    rm -f "$cli_stage/vendor/kernel/Image-4K"
  fi

  # P0 trust gate: inspect the exact binaries/tree about to be hashed and bundled. A release
  # carrying a floating alpine:latest fallback is rejected before the helper manifest is baked.
  if ! NTFSMAC_SOURCES_LOCK="$cli_stage/build/sources.lock" \
    NTFSMAC_VENDOR_BIN_DIR="$cli_stage/vendor/bin" \
    NTFSMAC_SHIPPED_TREE="$cli_stage" "$REPO_ROOT/build/verify-runtime-alpine.sh"; then
    echo "package-app: HARD-STOP — staged runtime Alpine pin verification failed" >&2
    exit 1
  fi

  # Runtime tools are data in the signed bundle. Compress only after checking
  # the Alpine pins, then hash exactly what the helper will stage and verify.
  local tool
  for tool in "$cli_stage"/vendor/bin/*; do
    [[ -f "$tool" && ! -L "$tool" ]] || exit 1
    /usr/bin/gzip -n -- "$tool" || exit 1
  done
  find "$cli_stage" -type f -exec chmod 0644 {} + || exit 1

  echo "package-app: computing cli-src content hash (pass-1 helper binary as a hashing tool)"
  local tree_hash
  tree_hash="$("$helper_bin" --print-tree-hash "$cli_stage")" || {
    echo "package-app: HARD-STOP — failed to compute cli-src tree hash" >&2
    exit 1
  }
  if [[ -z "$tree_hash" ]]; then
    echo "package-app: HARD-STOP — empty cli-src tree hash" >&2
    exit 1
  fi

  echo "package-app: pinning cli-src hash into GeneratedCLIManifest.swift ($tree_hash)"
  cat > "$manifest_file" <<SWIFT
/// Auto-generated by build/package-app.sh — DO NOT EDIT BY HAND, overwritten on every real
/// packaging run (and restored to the checked-in placeholder afterward). SHA-256 tree hash of
/// Contents/Resources/cli-src/ exactly as staged for this build.
public enum GeneratedCLIManifest {
    public static let expectedTreeHashHex = "$tree_hash"
}
SWIFT
  # This repo lives on an SMB-mounted network share (confirmed elsewhere this session to have
  # coarse/laggy mtime resolution — the same class of issue that broke `swift test`'s generated
  # test-runner scaffold earlier). Writing this file and immediately invoking `swift build`
  # reproducibly hit "input file was modified during the build" here, every time — `sync` plus a
  # short settle gives the network mount's mtime a moment to catch up before SPM stats the file.
  sync
  sleep 1

  if [[ -z "${NTFSMAC_SKIP_SWIFT_BUILD:-}" ]]; then
    echo "package-app: swift build -c release (pass 2 — real hash baked into the shipped helper)"
    if ! swift_build_release; then
      echo "package-app: HARD-STOP — swift build -c release (pass 2) failed" >&2
      rm -rf "$cli_stage"
      exit 1
    fi
  else
    # Fixture tests inject already-built Mach-O binaries (including a helper that implements
    # --print-tree-hash). Skipping pass 1 must skip pass 2 too; otherwise the test unexpectedly
    # invokes the host Swift toolchain but still packages the injected binaries from RELEASE_DIR.
    echo "package-app: swift build skipped — using injected release binaries"
  fi
  # Re-read: pass 2 rebuilt all binaries at the same $RELEASE_DIR paths — $helper_bin now
  # carries the real pinned hash, this is the one that actually gets signed and installed below.

  local helper_label
  helper_label="$(plist_get "$REPO_ROOT/helper/Info.plist" CFBundleIdentifier)" || {
    echo "package-app: HARD-STOP — couldn't read CFBundleIdentifier from helper/Info.plist" >&2
    exit 1
  }
  # helper_label becomes a path component below (Contents/Library/LaunchServices/$helper_label)
  # and a codesign --identifier value — reject anything that isn't a plain bundle-id-shaped
  # token before it touches a path, same discipline as the `^disk[0-9]+s[0-9]+$` device-name
  # check CLAUDE.md requires before any shell invocation.
  if [[ ! "$helper_label" =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]]; then
    echo "package-app: HARD-STOP — helper/Info.plist CFBundleIdentifier '$helper_label' is not a safe path component" >&2
    exit 1
  fi

  rm -rf "$APP"
  mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Library/LaunchServices"

  if ! cp "$REPO_ROOT/LICENSE" "$REPO_ROOT/THIRD_PARTY_LICENSES.md" "$APP/Contents/Resources/" ||
     ! cp "$REPO_ROOT/vendor/src/anylinuxfs/LICENSE" "$APP/Contents/Resources/anylinuxfs-LICENSE"; then
    echo "package-app: HARD-STOP — failed to include license notices" >&2
    exit 1
  fi
  if ! cp "$xpc_bin" "$APP/Contents/MacOS/$XPC_BIN_NAME"; then
    echo "package-app: HARD-STOP — failed to copy $xpc_bin" >&2
    exit 1
  fi
  if ! cp "$app_bin" "$APP/Contents/MacOS/$APP_BIN_NAME"; then
    echo "package-app: HARD-STOP — failed to copy $app_bin" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT/resources/Info.plist" "$APP/Contents/Info.plist"; then
    echo "package-app: HARD-STOP — failed to copy resources/Info.plist" >&2
    exit 1
  fi
  if ! cp "$REPO_ROOT/resources/AppIcon.icns" "$APP/Contents/Resources/AppIcon.icns"; then
    echo "package-app: HARD-STOP — failed to copy resources/AppIcon.icns" >&2
    exit 1
  fi
  if ! cp "$helper_bin" "$APP/Contents/Library/LaunchServices/$helper_label"; then
    echo "package-app: HARD-STOP — failed to copy $helper_bin" >&2
    exit 1
  fi

  # A release build keeps debug stabs naming every source and object file by absolute path
  # (/Users/<name>/...). Strip them (symbol names stay, so crash backtraces still read), then
  # refuse to ship a binary that still names this checkout or home folder. Signing comes after.
  local shipped leak
  # The Go linker already strips NTFSGo. Never run Mach-O strip on it.
  for shipped in "$APP/Contents/MacOS/$XPC_BIN_NAME" "$APP/Contents/Library/LaunchServices/$helper_label"; do
    if ! xcrun strip -S "$shipped"; then
      echo "package-app: HARD-STOP — failed to strip debug info from ${shipped##*/}" >&2
      exit 1
    fi
  done
  for shipped in "$APP/Contents/MacOS/$APP_BIN_NAME" "$APP/Contents/MacOS/$XPC_BIN_NAME" "$APP/Contents/Library/LaunchServices/$helper_label"; do
    for leak in "$REPO_ROOT" "$HOME"; do
      if [[ -n "$leak" && "$leak" != / ]] && LC_ALL=C grep -qaF "$leak" "$shipped"; then
        echo "package-app: HARD-STOP — ${shipped##*/} still names a build-machine path; shipped binaries must not name this machine" >&2
        exit 1
      fi
    done
  done

  # Copied from $cli_stage (already assembled + hashed above), not re-read from $REPO_ROOT — this
  # guarantees the bundle's actual content is byte-for-byte what GeneratedCLIManifest.swift's
  # pinned hash was computed over.
  local cli_src="$APP/Contents/Resources/cli-src"
  if ! cp -R "$cli_stage/." "$cli_src"; then
    echo "package-app: HARD-STOP — failed to copy staged cli-src into the bundle" >&2
    exit 1
  fi

  if [[ "$("$helper_bin" --print-tree-hash "$cli_src")" != "$tree_hash" ]]; then
    echo "package-app: HARD-STOP — packaged cli-src tree hash changed" >&2
    exit 1
  fi

  echo "package-app: ad-hoc signing helper binary"
  if ! codesign -s - --force --identifier "$helper_label" -r="designated => identifier \"$helper_label\"" "$APP/Contents/Library/LaunchServices/$helper_label" 2>&1; then
    echo "package-app: HARD-STOP — failed to sign helper binary" >&2
    exit 1
  fi

  if ! codesign -s - --force --identifier io.github.tigatron.ntfsgo.xpc \
      -r='designated => identifier "io.github.tigatron.ntfsgo.xpc"' "$APP/Contents/MacOS/$XPC_BIN_NAME" 2>&1; then
    echo "package-app: HARD-STOP — failed to sign XPC bridge" >&2
    exit 1
  fi

  # The Go binary is intentionally not signed standalone here: it has no adjacent Info.plist
  # at this point (no meaningful identifier to set), and the outer-bundle sign below fully
  # re-signs it anyway once Contents/Info.plist is in place.
  echo "package-app: ad-hoc signing outer bundle"
  if ! codesign -s - --force -r='designated => identifier "io.github.tigatron.ntfsgo"' "$APP" 2>&1; then
    echo "package-app: HARD-STOP — failed to sign $APP" >&2
    exit 1
  fi

  if ! codesign --verify --strict --deep --all-architectures "$APP"; then
    echo "package-app: HARD-STOP — bundle verification failed" >&2
    exit 1
  fi
  echo "package-app: done — $APP"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
