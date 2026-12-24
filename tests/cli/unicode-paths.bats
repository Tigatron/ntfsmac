#!/usr/bin/env bats
# No host mount, credential, disk or firewall access. Exercise the same scripts the CLI
# and app helper use, including paths under a directory containing multibyte characters.

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORK="$BATS_TEST_TMPDIR/繁體中文 100% 空格"
  mkdir -p "$WORK/bin" "$WORK/guest" "$WORK/home" "$WORK/state"
  export PATH="$WORK/bin:$PATH" HOME="$WORK/home"
  export NTFSMAC_GUEST_ARCHIVE_DIR="$WORK/guest" NTFSMAC_SKIP_ROOT_CHECK=1
  export NTFSMAC_SKIP_MOUNT_VERIFY=1 NTFSMAC_SECURITY_STATE_DIR="$WORK/state"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="" NTFSMAC_SECURITY_MOUNT_OUTPUT=""
  export NTFSMAC_UPSTREAM_ANYLINUXFS_CELLARS="$WORK/no-brew"
  export NTFSMAC_ANYLINUXFS_BIN="$WORK/bin/anylinuxfs" ARGS="$WORK/argv"
  export NTFSMAC_PFCTL_BIN=/usr/bin/false NTFSMAC_ROUTE_BIN=/usr/bin/false
  export NTFSMAC_IFCONFIG_BIN=/usr/bin/false NTFSMAC_PS_BIN=/usr/bin/false
  : > "$WORK/guest/online-setup-allowed"
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [ "$1" = list ]; then
  printf '%s\n' '  1:          Microsoft Basic Data 研发 素材備份碟📷  248.0 GB  disk7s2'
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
printf '%s\n' "$MOUNT_TABLE"
SH
  for stub in diskutil pgrep sudo pfctl route; do
    printf '%s\n' '#!/bin/bash' 'exit 1' > "$WORK/bin/$stub"
  done
  chmod +x "$WORK/bin/"*
}

@test "Unicode: list preserves a Chinese label, spaces and emoji in the label field" {
  run bash -c 'source "$1/cli/lib/list-drives.sh"; list_mountable_drives' _ "$ROOT"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'disk7s2\t研发 素材備份碟📷\t248.0 GB\tntfs' ]]
}

@test "Unicode: mount passes a Chinese subdirectory as one literal argument" {
  local path="/Volumes/备份 2026/原始相片 100% 檔案"
  run "$ROOT/cli/commands/mount.sh" disk7s2 "$path" </dev/null
  [ "$status" -eq 0 ]
  [ "$(sed -n '5p' "$ARGS")" = "$path" ]
  [ "$(sed -n '6p' "$ARGS")" = "--nfs-options" ]
  grep -q '^soft,nosuid,nodev,' "$ARGS"
}

@test "Unicode: unmount picker keeps nested Chinese names, spaces, parentheses and percent text" {
  local path="/Volumes/备份 2026/原始 (春季) 檔案%20"
  export MOUNT_TABLE="/dev/disk6s2 on /Volumes/原生 分區 (ntfs, local)
disk7s2.local:/mnt/ntfsgo-disk7s2 on $path (nfs, nodev, nosuid, mounted by test)"
  run "$ROOT/cli/commands/unmount.sh" <<< "1"
  [ "$status" -eq 0 ]
  [[ "$output" == *"$path"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode: escaped spaces in the mount table do not become literal backslash text" {
  export MOUNT_TABLE='disk7s2.local:/mnt/ntfsgo-disk7s2 on /Volumes/公司\040数据/會議\040記錄 (nfs, soft)'
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/公司 数据/會議 記錄 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run "$ROOT/cli/commands/unmount.sh" <<< "1"
  [ "$status" -eq 0 ]
  [[ "$output" == *"/Volumes/公司 数据/會議 記錄"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode: status lookup matches only the complete mount point and the actual session" {
  local path="/Volumes/旧照片 (备份)/台北 行"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/旧照片 (备份)/别处 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk7s3 on $path (ntfs3, iocharset=utf8, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='disk7s3.local:/mnt/ntfsgo-disk7s3 on /Volumes/旧照片 (备份)/台北 行 (nfs, soft, nodev)'
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk7s3' _ "$ROOT"
  [ "$status" -eq 0 ]
  [ "$output" = "$path" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "$2"' _ "$ROOT" "$path"
  [ "$status" -eq 0 ]
  [ "$output" = "disk7s3" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_source_for_mount_point "$2"' _ "$ROOT" "$path"
  [ "$status" -eq 0 ]
  [ "$output" = "disk7s3.local:/mnt/ntfsgo-disk7s3" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "/Volumes/旧照片"' _ "$ROOT"
  [ "$status" -ne 0 ]
}

@test "Unicode: whole-disk status lookup resolves a Chinese path" {
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/移动 硬盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "/Volumes/移动 硬盘"' _ "$ROOT"
  [ "$status" -eq 0 ]
  [ "$output" = disk8 ]
}

@test "Unicode: a literal backslash before 040 survives one decoding pass in a C locale" {
  export LC_ALL=C
  export MOUNT_TABLE='disk8.local:/mnt/ntfsgo-disk8 on /Volumes/測試\134040 on 旅行 (nfs, soft)'
  run bash -c 'source "$1/cli/lib/list-drives.sh"; list_active_nfs_mounts' _ "$ROOT"
  [ "$status" -eq 0 ]
  [ "$output" = $'/Volumes/測試\\040 on 旅行\tdisk8.local:/mnt/ntfsgo-disk8' ]
}

@test "Unicode: ignore other filesystems, malformed entries and paths outside /Volumes" {
  export MOUNT_TABLE='disk7.local:/mnt/Test on /tmp/目录 (nfs, soft)
/dev/disk2s1 on /Volumes/分区 (ntfs, local)
disk7.local:/mnt/Test on /Volumes/分区 (nfs2)
disk7.local:/mnt/Test on /Volumes/分区 (nfs, soft'
  run bash -c 'source "$1/cli/lib/list-drives.sh"; list_active_nfs_mounts' _ "$ROOT"
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "Unicode: neither direct nor selected traversal targets reach anylinuxfs" {
  local path="/Volumes/旧照片 (备份)/../其他人"
  run "$ROOT/cli/commands/unmount.sh" "$path"
  [ "$status" -ne 0 ]
  [ ! -e "$ARGS" ]
  export MOUNT_TABLE="disk7s2.local:/mnt/ntfsgo-disk7s2 on $path (nfs, nodev, nosuid)"
  run "$ROOT/cli/commands/unmount.sh" <<< "1"
  [ "$status" -ne 0 ]
  [ ! -e "$ARGS" ]
}

@test "Unicode: a staged CLI refresh replaces the previous picker in a Chinese prefix" {
  local prefix="$WORK/應用 工具%20" path="/Volumes/開發 100%/舊照片 (春季) 📷%20"
  local tree="$prefix/libexec/ntfsmac"
  mkdir -p "$prefix/bin" "$tree/lib" "$tree/guest"
  printf '%s\n' 'exit 90' > "$tree/lib/list-drives.sh"
  : > "$tree/lib/obsolete.sh"
  : > "$tree/guest/preserve"
  # Only refresh the generated CLI in this Bats fixture. Never run main,
  # wipe_anylinuxfs_store, link_into_path, or modify quarantine attributes.
  NTFSMAC_PREFIX="$prefix" run bash -c '
    source "$1/install.sh"
    [[ "$PREFIX" == "$2" && "$PREFIX" == "$3"/* ]] || exit 99
    strip_quarantine() { :; }
    stage="$3/stage"
    mkdir -p "$stage/bin" "$stage/libexec/ntfsmac" || exit 1
    cp -R "$PREFIX/libexec/ntfsmac/guest" "$stage/libexec/ntfsmac/" || exit 1
    (PREFIX="$stage"; install_cli "$2") && publish_runtime "$stage" "$(stat -f %d:%i "$PREFIX")"
  ' _ "$ROOT" "$prefix" "$BATS_TEST_TMPDIR"
  [ "$status" -eq 0 ]
  [ ! -e "$tree/lib/obsolete.sh" ]
  [ -f "$tree/guest/preserve" ]
  cmp "$tree/lib/mount-table.sh" "$ROOT/cli/lib/mount-table.sh"
  export MOUNT_TABLE="disk7s2.local:/mnt/ntfsgo-disk7s2 on $path (nfs, nodev, nosuid)"
  run "$prefix/bin/ntfsgo" unmount <<< "1"
  [ "$status" -eq 0 ]
  [[ "$output" == *"$path"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode: a Unicode home preserves separate user data and updated settings" {
  unset NTFSMAC_PRODUCT NTFSMAC_PROFILE_DIR NTFSMAC_LOG_DIR
  export NTFSMAC_SOURCES_LOCK="$ROOT/build/sources.lock"
  source "$ROOT/build/lib/lock.sh"
  source "$ROOT/cli/lib/runtime-alpine.sh"
  runtime_alpine_load
  local legacy="$HOME/.anylinuxfs" profile base
  profile="$(runtime_alpine_profile_dir "$HOME")"
  [ "$profile" = "$HOME/Library/Application Support/ntfsgo" ]
  mkdir -p "$legacy/alpine/rootfs" "$HOME/另存資料"
  printf 'name = "資料 備份 100%%"\n' > "$legacy/config.toml"
  printf '512\n' > "$legacy/ntfsgo-vm-sizing"
  printf '相片%%20\n' > "$legacy/保留 中文.txt"
  ln -s "$HOME/另存資料" "$legacy/alpine-3.20-aaaaaaaaaaaa-bbbbbbbbbbbb"
  runtime_alpine_vm_running() { return 1; }

  # Neither first use nor validation may change or import a foreign profile.
  run runtime_alpine_prepare_cache "$HOME"
  [ "$status" -eq 0 ]
  [ ! -e "$profile/config.toml" ]
  [ ! -e "$profile/ntfsgo-vm-sizing" ]
  [ -d "$legacy/alpine/rootfs" ]
  printf 'name = "新的設定"\n' > "$profile/config.toml"
  base="$(runtime_alpine_cache_path "$HOME")"
  mkdir -p "$base/rootfs/bin" "$base/rootfs/usr/sbin" "$base/rootfs/usr/local/bin" "$base/rootfs/etc"
  printf '%s' "$ALPINE_RUNTIME_VERSION" > "$base/rootfs.ver"
  : > "$base/rootfs/bin/bash"
  : > "$base/rootfs/usr/sbin/rpc.nfsd"
  : > "$base/rootfs/usr/local/bin/entrypoint.sh"
  : > "$base/rootfs/vmproxy"
  printf 'rpc_pipefs\nnfsd\n' > "$base/rootfs/etc/fstab"
  run runtime_alpine_prepare_cache "$HOME"
  [ "$status" -eq 0 ]
  [ "$(cat "$profile/config.toml")" = 'name = "新的設定"' ]
  [ -d "$legacy/alpine/rootfs" ]
  [ "$(cat "$legacy/config.toml")" = 'name = "資料 備份 100%"' ]
  [ "$(cat "$legacy/ntfsgo-vm-sizing")" = '512' ]
  [ -L "$legacy/alpine-3.20-aaaaaaaaaaaa-bbbbbbbbbbbb" ]
  [ -d "$HOME/另存資料" ]
  [ "$(cat "$legacy/保留 中文.txt")" = '相片%20' ]
  [ "$(NTFSMAC_PRODUCT=app runtime_alpine_profile_dir "$HOME")" = "$HOME/Library/Application Support/ntfsgo" ]
}
