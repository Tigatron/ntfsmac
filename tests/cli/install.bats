#!/usr/bin/env bats
# tests/cli/install.bats — 2-install-sh acceptance (PLAN.md §6, L4, L7, L10).
# Real tools when available. An unbuilt checkout uses isolated, executable fixtures.

bats_require_minimum_version 1.5.0

setup_file() {
  local root bin tool modules digest
  root="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  export INSTALL_SOURCE="$root"
  for tool in anylinuxfs init-rootfs vmnet-helper vmproxy; do
    [[ -x "$root/vendor/bin/$tool" ]] || INSTALL_SOURCE="$BATS_FILE_TMPDIR/source"
  done
  [[ "$INSTALL_SOURCE" != "$root" ]] || return 0

  # Exercise real file(1) and codesign checks without building or running a VM.
  bin="$INSTALL_SOURCE/vendor/bin"
  mkdir -p "$bin" "$INSTALL_SOURCE/vendor/kernel" "$INSTALL_SOURCE/build/lib" "$INSTALL_SOURCE/.git"
  cp -R "$root/cli" "$root/resources" "$root/install.sh" "$INSTALL_SOURCE/"
  cp "$root/build/sources.lock" "$INSTALL_SOURCE/build/"
  cp "$root/build/lib/lock.sh" "$INSTALL_SOURCE/build/lib/"
  printf 'kernel\n' > "$INSTALL_SOURCE/vendor/kernel/Image"
  modules="$INSTALL_SOURCE/vendor/kernel/modules.squashfs"
  if [[ -f "$root/vendor/kernel/modules.squashfs" ]]; then
    cp "$root/vendor/kernel/modules.squashfs" "$modules"
  else
    # Clean checkout: pin only the fixture module in the temporary test tree.
    printf 'test modules\n' > "$modules"
    digest="$(shasum -a 256 "$modules" | cut -d' ' -f1)"
    sed "s/^LIBKRUNFW_MODULES_SHA256=.*/LIBKRUNFW_MODULES_SHA256=$digest/" "$root/build/sources.lock" > "$INSTALL_SOURCE/build/sources.lock"
  fi
  printf '%s\n' '#include <stdio.h>' 'int main(void) { puts("anylinuxfs fixture"); return 0; }' |
    /usr/bin/clang -arch arm64 -x c - -o "$bin/anylinuxfs"
  /usr/bin/codesign --force -s - "$bin/anylinuxfs"
  cp "$bin/anylinuxfs" "$bin/init-rootfs"
  cp "$bin/anylinuxfs" "$bin/vmnet-helper"
  if command -v ld.lld >/dev/null; then
    printf 'void _start(void) {}\n' | /usr/bin/clang -target aarch64-linux-gnu -c -x c - -o "$BATS_FILE_TMPDIR/guest.o"
    ld.lld -m aarch64elf "$BATS_FILE_TMPDIR/guest.o" -o "$bin/vmproxy"
  else
    printf 'package main\nfunc main() {}\n' > "$BATS_FILE_TMPDIR/guest.go"
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 mise exec go@1.27.5 -- go build -mod=readonly -o "$bin/vmproxy" "$BATS_FILE_TMPDIR/guest.go"
  fi
}

setup() {
  REPO_ROOT="$INSTALL_SOURCE"
  SCRIPT="$REPO_ROOT/install.sh"
  PREFIX_DIR="$BATS_TEST_TMPDIR/prefix"
  mkdir -p "$PREFIX_DIR"
  export NTFSMAC_PREFIX="$PREFIX_DIR"
  # Scratch, never the real /usr/local/bin — a test run must never symlink into shared system
  # state. Nested one level so link_into_path()'s mkdir -p is actually exercised.
  SYMLINK_DIR="$BATS_TEST_TMPDIR/path/bin"
  export NTFSMAC_PATH_SYMLINK="$SYMLINK_DIR/ntfsgo"
  export NTFSMAC_SKIP_ROOT_CHECK=1
  export NTFSMAC_SKIP_RUNTIME_INIT=1
  export NTFSMAC_RUNTIME_HOME_OVERRIDE="$PREFIX_DIR/runtime-home"
  # install.sh resets ntfsgo guest caches; never let it resolve the real
  # user's home (via dscl) and delete their live guest cache.
  export NTFSMAC_TARGET_HOME="$BATS_TEST_TMPDIR/target-home"
  mkdir -p "$NTFSMAC_TARGET_HOME"
  # D10 refuses to update while anything is mounted over NFS. Pin "nothing mounted" so the
  # suite never depends on what the real machine has mounted right now.
  NFS_STUB_DIR="$BATS_TEST_TMPDIR/nfs-stub"
  mkdir -p "$NFS_STUB_DIR"
  cat > "$NFS_STUB_DIR/mount" <<'STUB'
#!/bin/bash
[[ "$*" == *"-t nfs"* ]] && exit 0
exec /sbin/mount "$@"
STUB
  chmod +x "$NFS_STUB_DIR/mount"
  export PATH="$NFS_STUB_DIR:$PATH"
  EXPECTED_RELEASE="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$REPO_ROOT/resources/Info.plist")"
  EXPECTED_BUILD="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$REPO_ROOT/resources/Info.plist")"
}

teardown() {
  rm -rf "$PREFIX_DIR" "$(dirname "$SYMLINK_DIR")"
}

@test "installs into the temp prefix with the expected bin/libexec layout" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ -x "$PREFIX_DIR/bin/anylinuxfs" ]
  [ -x "$PREFIX_DIR/bin/ntfsgo" ]
  [ ! -e "$PREFIX_DIR/libexec/gvproxy" ]
  [ -x "$PREFIX_DIR/libexec/vmnet-helper" ]
  [ -x "$PREFIX_DIR/libexec/vmproxy" ]
  [ -x "$PREFIX_DIR/libexec/init-rootfs" ]
  [ -f "$PREFIX_DIR/lib/modules.squashfs" ]
  [ -x "$PREFIX_DIR/libexec/ntfsmac/commands/mount.sh" ]
  [ -f "$PREFIX_DIR/libexec/ntfsmac/lib/version.sh" ]
  [ -f "$PREFIX_DIR/libexec/ntfsmac/pf/ntfsmac.anchor.tmpl" ]
  [ -f "$PREFIX_DIR/libexec/ntfsmac/lib/product-info.plist" ]
}

@test "installed CLI version comes from the copied canonical app Info.plist" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run cmp "$REPO_ROOT/resources/Info.plist" "$PREFIX_DIR/libexec/ntfsmac/lib/product-info.plist"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo" diagnose --json
  [ "$status" -eq 0 ]
  [[ "$output" == *"\"ntfsgo_version\":\"$EXPECTED_RELEASE\""* ]] || false
  [[ "$output" == *"\"build_version\":\"$EXPECTED_BUILD\""* ]]
}

@test "symlinks ntfsgo onto an already-on-PATH directory automatically" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ -L "$NTFSMAC_PATH_SYMLINK" ]
  [ "$(readlink "$NTFSMAC_PATH_SYMLINK")" = "$PREFIX_DIR/bin/ntfsgo" ]
  [[ "$output" == *"linked $NTFSMAC_PATH_SYMLINK"* ]]
}

@test "the PATH link never replaces an unrelated command" {
  mkdir -p "$SYMLINK_DIR"
  ln -s "$PREFIX_DIR/unrelated-command" "$NTFSMAC_PATH_SYMLINK"
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ "$(readlink "$NTFSMAC_PATH_SYMLINK")" = "$PREFIX_DIR/unrelated-command" ]
}

@test "self-elevates via sudo when not root to enforce root:wheel installation" {
  unset NTFSMAC_SKIP_ROOT_CHECK
  local stub_dir
  stub_dir="$(mktemp -d)"
  cat > "$stub_dir/sudo" <<STUB
#!/bin/bash
echo "\$@" >> "$stub_dir/sudo.calls"
exit 0
STUB
  chmod +x "$stub_dir/sudo"
  PATH="$stub_dir:$PATH" run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ -f "$stub_dir/sudo.calls" ]
  rm -rf "$stub_dir"
}

@test "no com.apple.quarantine xattr survives on any installed binary" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run ! xattr -p com.apple.quarantine "$PREFIX_DIR/bin/anylinuxfs" >/dev/null 2>&1
  run ! xattr -p com.apple.quarantine "$PREFIX_DIR/libexec/vmnet-helper" >/dev/null 2>&1
}

@test "runtime update atomically replaces the signed executable inode" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  local old_inode
  old_inode="$(stat -f %i "$PREFIX_DIR/bin/anylinuxfs")"

  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ "$(stat -f %i "$PREFIX_DIR/bin/anylinuxfs")" != "$old_inode" ]
  run cmp "$REPO_ROOT/vendor/bin/anylinuxfs" "$PREFIX_DIR/bin/anylinuxfs"
  [ "$status" -eq 0 ]
  run codesign --verify --strict "$PREFIX_DIR/bin/anylinuxfs"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/anylinuxfs" --version
  [ "$status" -eq 0 ]
  [[ "$output" == anylinuxfs* ]]
}

@test "NTFSMAC_REPO defaults to Tigatron/ntfsmac (no YOURUSERNAME literal)" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [[ "$output" == *"Tigatron/ntfsmac"* ]] || false
  run grep -c "YOURUSERNAME" "$SCRIPT"
  [ "$status" -ne 0 ]
}

@test "NTFSMAC_REPO override is respected" {
  NTFSMAC_REPO="someoneelse/fork" run "$SCRIPT"
  [ "$status" -eq 0 ]
  [[ "$output" == *"someoneelse/fork"* ]]
}

@test "refuses to install on a non-arm64 host" {
  local stub_dir
  stub_dir="$(mktemp -d)"
  cat > "$stub_dir/uname" <<'STUB'
#!/bin/bash
[[ "$1" == "-m" ]] && echo "x86_64" || echo "Darwin"
STUB
  chmod +x "$stub_dir/uname"
  PATH="$stub_dir:$PATH" run "$SCRIPT"
  rm -rf "$stub_dir"
  [ "$status" -ne 0 ]
  [[ "$output" == *"arm64"* ]] || false
  [ ! -e "$PREFIX_DIR/bin/anylinuxfs" ]
}

@test "ntfsgo dispatcher routes to mount/unmount/diagnose" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo" diagnose --json
  [[ "$output" == \{*\} ]] || false
  [[ "$output" == *'"diagnostic_schema":8'* ]] || false
  [[ "$output" == *"\"ntfsgo_version\":\"$EXPECTED_RELEASE\""* ]]
}

@test "ntfsgo help lists every real command, none left off" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo" help
  [ "$status" -eq 0 ]
  [[ "$output" == *"mount "* ]] || false
  [[ "$output" == *"unmount "* ]] || false
  [[ "$output" == *"diagnose"* ]] || false
  [[ "$output" == *"uninstall"* ]]
}

@test "ntfsgo mount help reflects NTFS and ext support" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo" help
  [ "$status" -eq 0 ]
  [[ "$output" == *"NTFS"* ]] || false
  [[ "$output" == *"ext"* ]]
}

@test "ntfsgo with no args and --help both show the same help" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo"
  [ "$status" -eq 0 ]
  [[ "$output" == *"commands:"* ]] || false
  run "$PREFIX_DIR/bin/ntfsgo" --help
  [ "$status" -eq 0 ]
  [[ "$output" == *"commands:"* ]]
}

@test "ntfsgo with an unknown command exits non-zero and still shows help" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  run "$PREFIX_DIR/bin/ntfsgo" bogus
  [ "$status" -ne 0 ]
  [[ "$output" == *"unknown command"* ]] || false
  [[ "$output" == *"commands:"* ]]
}

@test "update: superseded guests in this product's folder go, settings and legacy ~/.anylinuxfs stay (D8/D10)" {
  local fake_home="$PREFIX_DIR/fakeuser_home"
  local profile="$fake_home/Library/Application Support/ntfsgo"
  mkdir -p "$fake_home/.anylinuxfs/alpine-old-123" "$profile/alpine-old-789" "$profile/alpine-x.preserved-1"
  touch "$profile/config.toml"
  NTFSMAC_TARGET_USER="testuser" NTFSMAC_TARGET_HOME="$fake_home" run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ ! -d "$profile/alpine-old-789" ]
  [ ! -d "$profile/alpine-x.preserved-1" ]
  [ -f "$profile/config.toml" ]
  # Leave separate anylinuxfs state untouched.
  [ -d "$fake_home/.anylinuxfs/alpine-old-123" ]
}

@test "update: refuses to install anything while an NFS mount is active (D10)" {
  cat > "$NFS_STUB_DIR/mount" <<'STUB'
#!/bin/bash
[[ "$*" == *"-t nfs"* ]] && echo "192.168.64.2:/export on /Volumes/MyShare (nfs)"
exit 0
STUB
  run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"unmount"* ]] || false
  [ ! -e "$PREFIX_DIR/bin/anylinuxfs" ]
}

@test "update: files a previous version left in libexec/ntfsmac are removed (D10)" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  touch "$PREFIX_DIR/libexec/ntfsmac/commands/retired.sh" "$PREFIX_DIR/libexec/ntfsmac/guest/old.tar.zst" \
    "$PREFIX_DIR/libexec/ntfsmac/cli-tree.sha256"
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ ! -e "$PREFIX_DIR/libexec/ntfsmac/commands/retired.sh" ]
  [ ! -e "$PREFIX_DIR/libexec/ntfsmac/guest/old.tar.zst" ]
  [ ! -e "$PREFIX_DIR/libexec/ntfsmac/cli-tree.sha256" ]
  [ -x "$PREFIX_DIR/libexec/ntfsmac/commands/mount.sh" ]
}

@test "setup_alpine_environment contract executes anylinuxfs init and announces readiness" {
  # Only a checkout without a built guest boots anylinuxfs at install; once build-guest.sh has run
  # here, the real tree bundles one, so use a guest-less copy.
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  rm "$TREE/vendor/guest/guest.tar.xz"
  mkdir "$TREE/.git"
  local fake_home="$PREFIX_DIR/fakeuser_home"
  mkdir -p "$fake_home"
  local stub_bin
  stub_bin="$(mktemp -d)/anylinuxfs"
  cat > "$stub_bin" <<'STUB'
#!/bin/bash
if [[ "$1" == "init" ]]; then
  echo "STUB_INIT: SUDO_USER=$SUDO_USER HOME=$HOME"
  exit 0
fi
echo "anylinuxfs 0.18.0"
exit 0
STUB
  chmod +x "$stub_bin"

  export NTFSMAC_SKIP_RUNTIME_INIT=0
  export NTFSMAC_ANYLINUXFS_BIN="$stub_bin"
  NTFSMAC_TARGET_USER="testuser" NTFSMAC_TARGET_HOME="$fake_home" run "$TREE/install.sh"
  rm -rf "$(dirname "$stub_bin")"
  [ "$status" -eq 0 ]
  [[ "$output" == *"setting up microVM environment and installing Alpine runtime"* ]] || false
  [[ "$output" == *"environment setup complete — Alpine Linux runtime is ready."* ]]
}

@test "the suite's default setup never wipes caches in the real user's home" {
  # Regression: without NTFSMAC_TARGET_HOME, install.sh resolved the console user's real home via
  # dscl and wiped its live ~/.anylinuxfs/alpine-* guest cache whenever no NFS mount was active.
  local real_home="$PREFIX_DIR/decoy-real-home" stub_dir
  mkdir -p "$real_home/.anylinuxfs/alpine-9.9.9-000000000000-000000000000"
  stub_dir="$(mktemp -d)"
  cat > "$stub_dir/dscl" <<STUB
#!/bin/bash
echo "NFSHomeDirectory: $real_home"
STUB
  cat > "$stub_dir/mount" <<'STUB'
#!/bin/bash
[[ "$*" == *"-t nfs"* ]] && exit 0
exec /sbin/mount "$@"
STUB
  chmod +x "$stub_dir/dscl" "$stub_dir/mount"
  PATH="$stub_dir:$PATH" run "$SCRIPT"
  rm -rf "$stub_dir"
  [ "$status" -eq 0 ]
  [ -d "$real_home/.anylinuxfs/alpine-9.9.9-000000000000-000000000000" ]
}

# --- T16c: the bundled guest ------------------------------------------------------------------

# A throwaway copy of the source tree with a fixture guest, so the real vendor/ is never touched.
make_tree_with_guest() {
  TREE="$BATS_TEST_TMPDIR/tree"
  mkdir -p "$TREE/vendor/guest" "$TREE/build/lib"
  cp "$REPO_ROOT/install.sh" "$TREE/"
  cp -R "$REPO_ROOT/cli" "$REPO_ROOT/resources" "$TREE/"
  cp -R "$REPO_ROOT/vendor/bin" "$REPO_ROOT/vendor/kernel" "$TREE/vendor/"
  cp "$REPO_ROOT/build/sources.lock" "$TREE/build/"
  cp "$REPO_ROOT/build/lib/lock.sh" "$TREE/build/lib/"
  printf 'guest' > "$TREE/vendor/guest/guest.tar.xz"
  source "$TREE/build/lib/lock.sh"
  source "$TREE/cli/lib/runtime-alpine.sh"
  runtime_alpine_load
  printf 'GUEST_ARCHIVE=guest.tar.xz\nGUEST_ARCHIVE_SHA256=%s\nGUEST_RUNTIME_VERSION=%s\n' \
    "$(shasum -a 256 "$TREE/vendor/guest/guest.tar.xz" | cut -d' ' -f1)" "$ALPINE_RUNTIME_VERSION" > "$TREE/build/guest.lock"
  printf 'source' > "$TREE/vendor/guest/ntfsgo-guest-source.tar"
}

@test "app runtime restores compressed tools and scripts only in the installed tree" {
  make_tree_with_guest
  local runtime="$PREFIX_DIR/runtime" tool
  for tool in anylinuxfs init-rootfs vmproxy vmnet-helper; do
    /usr/bin/gzip -n -- "$TREE/vendor/bin/$tool"
  done
  find "$TREE" -type f -exec chmod 0644 {} +
  chmod 0700 "$TREE/install.sh"
  run "$TREE/install.sh" --no-path-link --product app --prefix "$runtime"
  [ "$status" -eq 0 ]
  [ -x "$runtime/bin/anylinuxfs" ]
  [ -x "$runtime/libexec/ntfsmac/commands/mount.sh" ]
  [ ! -x "$TREE/cli/commands/mount.sh" ]
  [ ! -e "$NTFSMAC_PATH_SYMLINK" ]
  cmp "$REPO_ROOT/vendor/bin/anylinuxfs" "$runtime/bin/anylinuxfs"
  for tool in init-rootfs vmproxy vmnet-helper; do
    [ -x "$runtime/libexec/$tool" ]
    cmp "$REPO_ROOT/vendor/bin/$tool" "$runtime/libexec/$tool"
  done
}

@test "guest: a matching checksum for another runtime cannot replace an installed guest" {
  make_tree_with_guest
  local installed="$PREFIX_DIR/libexec/ntfsmac/guest" profile="$NTFSMAC_TARGET_HOME/Library/Application Support/ntfsgo"
  mkdir -p "$installed" "$profile/alpine-current" "$PREFIX_DIR/bin"
  touch "$installed/guest.tar.xz" "$PREFIX_DIR/bin/ntfsgo"
  sed -i '' 's/^GUEST_RUNTIME_VERSION=.*/GUEST_RUNTIME_VERSION=other/' "$TREE/build/guest.lock"
  run "$TREE/install.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *"guest runtime version mismatch"* ]] || false
  [ -f "$installed/guest.tar.xz" ]
  [ -d "$profile/alpine-current" ]
}

@test "guest: a tree that ships the guest installs it next to lib/ and skips the network first boot" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  unset NTFSMAC_SKIP_RUNTIME_INIT
  run "$TREE/install.sh"
  [ "$status" -eq 0 ]
  [ -f "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/guest.tar.xz" ]
  [ -f "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/guest.lock" ]
  [ ! -e "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/ntfsgo-guest-source.tar" ]
  [[ "$output" != *"installing Alpine runtime"* ]] || false
  [[ "$output" == *"bundled guest"* ]] || false
}

@test "guest: an archive without its lock (or the reverse) is a HARD-STOP" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  rm "$TREE/build/guest.lock"
  run "$TREE/install.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
}

@test "guest: a git checkout with the committed lock but no built archive installs without a guest" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  rm "$TREE/vendor/guest/guest.tar.xz"
  mkdir "$TREE/.git"
  run "$TREE/install.sh"
  [ "$status" -eq 0 ]
  [ ! -e "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/guest.tar.xz" ]
  [[ "$output" == *"build/build-guest.sh"* ]] || false
  # Only this developer install may set the guest up online; it says so explicitly.
  [ -f "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/online-setup-allowed" ]
}

@test "guest: a release install never carries the online-setup marker" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  run "$TREE/install.sh"
  [ "$status" -eq 0 ]
  [ ! -e "$NTFSMAC_PREFIX/libexec/ntfsmac/guest/online-setup-allowed" ]
}

@test "guest: a release tree with the lock but no archive is still a HARD-STOP" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  rm "$TREE/vendor/guest/guest.tar.xz"
  run "$TREE/install.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
}

@test "guest: an archive that doesn't match its lock is a HARD-STOP" {
  [ -x "$REPO_ROOT/vendor/bin/anylinuxfs" ] || skip "vendor/bin not built"
  make_tree_with_guest
  printf 'tampered' > "$TREE/vendor/guest/guest.tar.xz"
  run "$TREE/install.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *"sha256"* ]] || false
}

# D8: the GUI's helper stages its own runtime tree, separate from any CLI install.
@test "product: --product app --prefix stages a GUI runtime with no PATH link" {
  local runtime="$PREFIX_DIR/gui runtime \$literal"
  unset NTFSMAC_PREFIX
  local profile="$NTFSMAC_TARGET_HOME/Library/Application Support/ntfsgo"
  mkdir -p "$profile/alpine-old"
  touch "$profile/config.toml"
  run "$SCRIPT" --product app --prefix "$runtime"
  [ "$status" -eq 0 ]
  [ -x "$runtime/bin/anylinuxfs" ]
  [ ! -e "$profile/alpine-old" ]
  [ -f "$profile/config.toml" ]
  [ "$(cat "$runtime/libexec/ntfsmac/product")" = "app" ]
  [ ! -e "$NTFSMAC_PATH_SYMLINK" ]
  run "$runtime/bin/ntfsgo" diagnose --json
  [ "$status" -eq 0 ]
  [[ "$output" == *"\"ntfsgo_version\":\"$EXPECTED_RELEASE\""* ]]
}

@test "product: a CLI install carries no product marker" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  [ ! -e "$PREFIX_DIR/libexec/ntfsmac/product" ]
}

@test "product: refuse to overwrite another installation at an overridden prefix" {
  mkdir -p "$PREFIX_DIR/libexec/ntfsmac/commands"
  touch "$PREFIX_DIR/libexec/ntfsmac/commands/mount.sh"
  run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"another installation"* ]] || false
  [ ! -e "$PREFIX_DIR/bin/ntfsgo" ]
}

@test "product: unknown products and a missing --prefix value are a HARD-STOP" {
  run "$SCRIPT" --product other
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
  run "$SCRIPT" --prefix
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
}

@test "product: the dispatcher help no longer claims to remove the GUI helper" {
  run "$SCRIPT"
  [ "$status" -eq 0 ]
  ! grep -q 'GUI helper' "$PREFIX_DIR/bin/ntfsgo"
}

# Each failure starts from a complete, working app install with a guest and
# helper marker. Compare all file bytes and names, including obsolete entries.
prepare_upgrade() {
  make_tree_with_guest
  run "$TREE/install.sh" --product app
  [ "$status" -eq 0 ]
  [ "$(cat "$PREFIX_DIR/libexec/ntfsmac/product")" = app ]
  [ -x "$PREFIX_DIR/bin/anylinuxfs" ]
  [ -x "$PREFIX_DIR/bin/ntfsgo" ]
  [ -x "$PREFIX_DIR/libexec/ntfsmac/commands/mount.sh" ]
  [ -s "$PREFIX_DIR/libexec/ntfsmac/guest/guest.tar.xz" ]
  printf 'previous version\n' > "$PREFIX_DIR/libexec/ntfsmac/cli-tree.sha256"
  cp -Rp "$PREFIX_DIR" "$BATS_TEST_TMPDIR/before"
  old_inode="$(stat -f %i "$PREFIX_DIR")"
}

assert_upgrade_rejected() {
  run "$TREE/install.sh" --product app
  [ "$status" -ne 0 ]
  [[ "$output" == *"$1"* ]]
  [ "$(stat -f %i "$PREFIX_DIR")" = "$old_inode" ]
  diff -r "$BATS_TEST_TMPDIR/before" "$PREFIX_DIR"
  cmp "$BATS_TEST_TMPDIR/before/libexec/ntfsmac/product" "$PREFIX_DIR/libexec/ntfsmac/product"
  [ -z "$(find "$BATS_TEST_TMPDIR" -name '.ntfsgo-install.*')" ]
}

@test "upgrade: corrupt gzip leaves every installed file and product marker intact" {
  prepare_upgrade
  rm "$TREE/vendor/bin/anylinuxfs"
  printf '\037\213broken' > "$TREE/vendor/bin/anylinuxfs.gz"
  assert_upgrade_rejected 'gzip'
}

@test "upgrade: unsigned arm64 Mach-O cannot replace a signed installation" {
  prepare_upgrade
  local tool
  for tool in anylinuxfs init-rootfs vmnet-helper; do
    /usr/bin/codesign --remove-signature "$TREE/vendor/bin/$tool"
    assert_upgrade_rejected 'failed signature verification'
    cp "$REPO_ROOT/vendor/bin/$tool" "$TREE/vendor/bin/$tool"
  done
}

@test "upgrade: text impersonating anylinuxfs cannot replace any runtime file" {
  prepare_upgrade
  printf '#!/bin/sh\nexit 0\n' > "$TREE/vendor/bin/anylinuxfs"
  assert_upgrade_rejected 'arm64 Mach-O'
}

@test "upgrade: a signed Intel-only Mach-O cannot replace an arm64 host tool" {
  prepare_upgrade
  local tool="$TREE/vendor/bin/init-rootfs"
  printf 'int main(void) { return 0; }\n' | /usr/bin/clang -arch x86_64 -x c - -o "$tool"
  /usr/bin/codesign --force -s - "$tool"
  /usr/bin/codesign --verify --strict "$tool"
  assert_upgrade_rejected 'arm64 Mach-O'
}

@test "upgrade: reject swapped host and guest tools and missing binaries" {
  prepare_upgrade
  cp "$TREE/vendor/bin/vmproxy" "$TREE/vendor/bin/init-rootfs"
  assert_upgrade_rejected 'arm64 Mach-O'
  cp "$TREE/vendor/bin/anylinuxfs" "$TREE/vendor/bin/init-rootfs"
  cp "$TREE/vendor/bin/anylinuxfs" "$TREE/vendor/bin/vmproxy"
  assert_upgrade_rejected 'ELF 64-bit ARM aarch64'
  rm "$TREE/vendor/bin/vmnet-helper"
  assert_upgrade_rejected 'missing runtime tool'
}

@test "upgrade: a malformed script fails before publishing the new tree" {
  prepare_upgrade
  printf 'if then\n' > "$TREE/cli/commands/mount.sh"
  assert_upgrade_rejected 'mount.sh'
}

@test "upgrade: missing library or kernel cannot silently remove a runtime dependency" {
  prepare_upgrade
  rm "$TREE/cli/lib/validate-device.sh"
  assert_upgrade_rejected 'missing lib/validate-device.sh'
  cp "$REPO_ROOT/cli/lib/validate-device.sh" "$TREE/cli/lib/"
  rm "$TREE/vendor/kernel/Image"
  assert_upgrade_rejected 'upgrade would remove libexec/Image'
}

@test "upgrade: failed NFS probe just before commit leaves the old tree intact" {
  prepare_upgrade
  cat > "$NFS_STUB_DIR/mount" <<'STUB'
#!/bin/bash
[[ ! -f "$BATS_TEST_TMPDIR/probed" ]] || exit 1
touch "$BATS_TEST_TMPDIR/probed"
STUB
  assert_upgrade_rejected 'cannot read the NFS mount table'
  [ -f "$BATS_TEST_TMPDIR/probed" ]
}

@test "upgrade: preserve unrelated files and links, refuse linked runtime directories" {
  prepare_upgrade
  printf 'unrelated\n' > "$PREFIX_DIR/bin/.local"
  ln -s .local "$PREFIX_DIR/bin/local-link"
  run "$TREE/install.sh" --product app
  [ "$status" -eq 0 ]
  [ "$(cat "$PREFIX_DIR/bin/.local")" = unrelated ]
  [ "$(readlink "$PREFIX_DIR/bin/local-link")" = .local ]
  mv "$PREFIX_DIR/lib" "$BATS_TEST_TMPDIR/outside"
  ln -s "$BATS_TEST_TMPDIR/outside" "$PREFIX_DIR/lib"
  run "$TREE/install.sh" --product app
  [ "$status" -ne 0 ]
  [[ "$output" == *'unsafe installation directory'* ]]
  [ -L "$PREFIX_DIR/lib" ]
  cmp "$BATS_TEST_TMPDIR/before/lib/modules.squashfs" "$BATS_TEST_TMPDIR/outside/modules.squashfs"
}
