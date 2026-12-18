#!/usr/bin/env bats
# Exercise diagnostic functions only. All operating-system data is synthetic,
# including the transport gate, and the unmount backend only records arguments.
bats_require_minimum_version 1.5.0

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  WORK="$BATS_TEST_TMPDIR/路径判断 100% 📷"
  mkdir -p "$WORK/bin" "$WORK/home" "$WORK/guest"
  export HOME="$WORK/home" PATH="$WORK/bin:$PATH" ARGS="$WORK/args"
  export NTFSMAC_PREFIX="$WORK/prefix" NTFSMAC_SKIP_ROOT_CHECK=1
  export NTFSMAC_SECURITY_STATE_DIR="$WORK/state" NTFSMAC_GUEST_ARCHIVE_DIR="$WORK/guest"
  export NTFSMAC_RESOLVED_IP_OVERRIDE=172.27.1.2 NTFSMAC_ROUTE_INTERFACE_OVERRIDE=bridge100
  export NTFSMAC_LOOPBACK_LISTENER_COUNT_OVERRIDE=0 NTFSMAC_ANYLINUXFS_BIN="$WORK/bin/anylinuxfs"
  export NTFSMAC_PFCTL_BIN=/usr/bin/false NTFSMAC_ROUTE_BIN=/usr/bin/false
  export NTFSMAC_IFCONFIG_BIN=/usr/bin/false NTFSMAC_PS_BIN=/usr/bin/false
  export NTFSMAC_DSCACHEUTIL_BIN=/usr/bin/false NTFSMAC_NFSSTAT_BIN=/usr/bin/false
  export NTFSMAC_MOUNT_BIN=/usr/bin/false NTFSMAC_SECURITY_STATUS_OUTPUT=""
  : > "$WORK/guest/online-setup-allowed"
  for stub in diskutil pgrep sudo pfctl route ifconfig nfsstat; do
    printf '%s\n' '#!/bin/bash' 'exit 1' > "$WORK/bin/$stub"
  done
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
printf '%s\n' "$@" > "$ARGS"
SH
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
printf '%s\n' "$NTFSMAC_SECURITY_MOUNT_OUTPUT"
SH
  chmod +x "$WORK/bin/"*
  SERVER='disk7s2.local:/mnt/ntfsmac-disk7s2'
  POINT='/Volumes/照片 (nfs 备份)/中文 from 春季 on 相机 100% 📷%20'
  CURRENT='  -- Current mount parameters:
     NFS parameters: vers=3,tcp,soft,port=2049'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $POINT (nfs, nodev, nosuid, mounted by test)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
$CURRENT"
}

diagnose() {
  run bash -c '
    source "$1/cli/commands/diagnose.sh"
    check_nfs_transport_contract "$2" "$3" "$NTFSMAC_SECURITY_MOUNT_OUTPUT" "$NTFSMAC_SECURITY_NFSSTAT_OUTPUT"
  ' _ "$ROOT" "${1:-vmnet}" "${2:-up}"
  [ "$status" -eq 0 ]
}

runtime_proof() {
  run bash -c '
    source "$1/cli/lib/security-transaction.sh"
    found="$(security_source_for_mount_point "$2")" || exit 1
    security_mount_is_soft "$found" "$2"
  ' _ "$ROOT" "$POINT"
}

transport_gate() {
  run env NTFSMAC_LIVE_PLATFORM_OVERRIDE=Darwin NTFSMAC_LIVE_VMNET_RUNNING_OVERRIDE=1 \
    NTFSMAC_LIVE_GVPROXY_RUNNING_OVERRIDE=0 NTFSMAC_LIVE_LOOPBACK_LISTENER_COUNT_OVERRIDE=0 \
    NTFSMAC_LIVE_RESOLVED_IP_OVERRIDE=172.27.1.2 NTFSMAC_LIVE_ROUTE_INTERFACE_OVERRIDE=bridge100 \
    NTFSMAC_LIVE_MOUNT_OUTPUT="$NTFSMAC_SECURITY_MOUNT_OUTPUT" \
    NTFSMAC_LIVE_NFSSTAT_OUTPUT="$NTFSMAC_SECURITY_NFSSTAT_OUTPUT" "$ROOT/tests/live/verify-nfs-transport.sh"
}

deny_proof() {
  diagnose
  [ "$output" = unverified ]
  runtime_proof
  [ "$status" -ne 0 ]
  transport_gate
  [ "$status" -ne 0 ]
  [[ "$output" != *"$POINT"* && "$output" != *"$SERVER"* ]]
}

@test "Unicode evidence: final NFS options follow literal (nfs, on, from, percent, emoji and spaces" {
  diagnose
  [ "$output" = expected_vmnet ]
  runtime_proof
  [ "$status" -eq 0 ]
  transport_gate
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS — 1"* && "$output" != *"$POINT"* && "$output" != *"$SERVER"* ]]
}

@test "Unicode evidence: a truncated path cannot supply another mount's soft flags" {
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="/Volumes/照片 from $SERVER
$CURRENT"
  deny_proof
}

@test "Unicode evidence: a parenthesized option-like name cannot turn APFS into NFS" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on /Volumes/备份 (nfs, fake) (apfs, local)"
  run bash -c 'source "$1/cli/lib/mount-table.sh"; ntfsmac_parse_nfs_mount "$NTFSMAC_SECURITY_MOUNT_OUTPUT"' _ "$ROOT"
  [ "$status" -ne 0 ]
}

@test "Unicode evidence: honor effective soft settings even if original options were hard" {
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
  -- Original mount options:
     NFS parameters: vers=3,tcp,hard
$CURRENT"
  diagnose
  [ "$output" = expected_vmnet ]
  runtime_proof
  [ "$status" -eq 0 ]
}

@test "Unicode evidence: an original soft request cannot prove a current hard mount" {
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
  -- Original mount options:
     NFS parameters: vers=3,tcp,soft
  -- Current mount parameters:
     NFS parameters: vers=3,tcp,hard"
  deny_proof
}

@test "Unicode evidence: missing current parameters cannot establish a soft mount" {
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
  -- Original mount options:
     NFS parameters: vers=3,tcp,soft"
  deny_proof
}

@test "Unicode evidence: exact option tokens only and no conflicting rows" {
  for mode in 'tcp,nosoft' 'tcp,softish' 'tcp,s of t' 'soft,hard' 'soft, hard, tcp' $'soft\n     NFS parameters: tcp,soft'; do
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
  -- Current mount parameters:
     NFS parameters: vers=3,$mode"
    deny_proof
  done
}

@test "Unicode evidence: duplicate and conflicting nfsstat headers fail in either order" {
  local valid="$NTFSMAC_SECURITY_NFSSTAT_OUTPUT" other
  for other in "$valid" "$POINT from nas.invalid:/elsewhere"$'\n'"$CURRENT"; do
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$valid"$'\n'"$other"
    deny_proof
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$other"$'\n'"$valid"
    deny_proof
  done
}

@test "Unicode evidence: duplicate mount points and stacked sources are not proof" {
  local line="$NTFSMAC_SECURITY_MOUNT_OUTPUT" extra
  for extra in "$line" "nas.invalid:/share on $POINT (nfs, soft)"; do
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="$line"$'\n'"$extra"
    deny_proof
  done
}

@test "Unicode evidence: literal backslash 040 is never converted into affirmative proof" {
  local escaped='/Volumes/相片\040工作'
  POINT='/Volumes/相片 工作'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $POINT (nfs, nodev)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$escaped from $SERVER
$CURRENT"
  deny_proof
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
$CURRENT
$escaped from $SERVER
$CURRENT"
  deny_proof
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $escaped (nfs, nodev)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
$CURRENT"
  deny_proof
  POINT="$escaped"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
$CURRENT"
  deny_proof
}

@test "Unicode evidence: ordinary backslash sequences do not undergo awk string expansion" {
  POINT='/Volumes/中文\n资料\101'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $POINT (nfs, nodev)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$POINT from $SERVER
$CURRENT"
  diagnose
  [ "$output" = expected_vmnet ]
  runtime_proof
  [ "$status" -eq 0 ]
}

@test "Unicode evidence: a second unrelated NAS mount does not break precise matching" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$NTFSMAC_SECURITY_MOUNT_OUTPUT
nas.invalid:/share on /Volumes/其他共享 (nfs, hard)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="/Volumes/其他共享 from nas.invalid:/share
  -- Current mount parameters:
     NFS parameters: vers=3,tcp,hard
$NTFSMAC_SECURITY_NFSSTAT_OUTPUT"
  diagnose
  [ "$output" = expected_vmnet ]
  runtime_proof
  [ "$status" -eq 0 ]
}

@test "Unicode evidence: proxy, mixed helper, inactive and bridge-down branches stay intact" {
  diagnose gvproxy up
  [ "$output" = loopback_proxy ]
  diagnose mixed up
  [ "$output" = ambiguous ]
  diagnose vmnet down
  [ "$output" = unverified ]
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="nas.invalid:/other on $POINT (nfs, soft)"
  diagnose
  [ "$output" = inactive ]
}

@test "Unicode evidence: duplicate session or target rows cannot be used as path proof" {
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on $POINT (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk7s2 on /Volumes/另一个 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk7s2' _ "$ROOT"
  [ "$status" -ne 0 ]
  [ -z "$output" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "$2"' _ "$ROOT" "$POINT"
  [ "$status" -ne 0 ]
  [ -z "$output" ]

  # Two distinct devices claiming the same path must fail BOTH forward and reverse lookup
  # and must never produce a PRIVATE_VMNET_SOFT security proof for either session.
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on $POINT (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk8s1 on $POINT (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "$2"' _ "$ROOT" "$POINT"
  [ "$status" -ne 0 ]
  [ -z "$output" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk7s2' _ "$ROOT"
  [ "$status" -ne 0 ]
  [ -z "$output" ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk8s1' _ "$ROOT"
  [ "$status" -ne 0 ]
  [ -z "$output" ]
  run bash -c '
    export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE=172.27.1.2
    export NTFSMAC_SECURITY_ROUTE_INTERFACE_OVERRIDE=bridge100
    source "$1/cli/lib/security-transaction.sh"
    security_apply_for_mount disk7s2
  ' _ "$ROOT"
  [ "$status" -eq 0 ]
  [[ "$output" == *"security_private_link=unknown reason=PRIVATE_LINK_UNRESOLVED"* ]]
  [[ "$output" != *"PRIVATE_VMNET_SOFT"* ]]

  # A `.local` source owned by another BSD device cannot prove security for disk8s1.
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8s1 on $POINT (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run bash -c '
    export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE=172.27.1.2
    export NTFSMAC_SECURITY_ROUTE_INTERFACE_OVERRIDE=bridge100
    source "$1/cli/lib/security-transaction.sh"
    security_apply_for_mount disk8s1
  ' _ "$ROOT"
  [ "$status" -eq 0 ]
  [[ "$output" == *"security_private_link=unknown reason=PRIVATE_LINK_UNRESOLVED"* ]]
  [[ "$output" != *"PRIVATE_VMNET_SOFT"* ]]
}

ambiguous_menu() {
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* && "$output" == *'ntfsmac unmount diskNsM'* && "$output" != *'currently mounted:'* ]]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: no status for an octal-looking name gives a device hint before prompting" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on /Volumes/备份\040照片 (nfs, soft)"
  ambiguous_menu
  run "$ROOT/cli/commands/unmount.sh" disk7s2
  [ "$status" -eq 0 ]
  [ "$(sed -n '2p' "$ARGS")" = '/dev/disk7s2' ]
}

@test "Unicode picker: a literal backslash stays in the displayed path and uses its verified ID" {
  POINT='/Volumes/相片\040工作'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $POINT (nfs, soft)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on $POINT (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *"$POINT"* && "$output" != *'/Volumes/相片 工作'* ]]
  [ "$(sed -n '2p' "$ARGS")" = '/dev/disk7s2' ]
}

@test "Unicode picker: no device guess on ambiguous, mismatched or stale status" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on /Volumes/备份\040照片 (nfs, soft)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/备份 照片 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  ambiguous_menu
  export NTFSMAC_SECURITY_STATUS_OUTPUT="$NTFSMAC_SECURITY_STATUS_OUTPUT
/dev/disk7s2 on /Volumes/备份\040照片 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  ambiguous_menu
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/其他 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  ambiguous_menu
}

@test "Unicode picker: identical ordinary mount names on two devices are never auto-selected" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$NTFSMAC_SECURITY_MOUNT_OUTPUT
disk8.local:/mnt/ntfsmac-disk8 on $POINT (nfs, nodev, soft)"
  ambiguous_menu
}

@test "Unicode picker: recheck the selected session if the drive changed while the menu was open" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on /Volumes/相片\040共享 (nfs, soft)"
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.checked" ]]; then
    printf '%s\n' '/dev/disk7s2 on /Volumes/替换 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  else
    : > "$ARGS.checked"
    printf '%s\n' '/dev/disk7s2 on /Volumes/相片 共享 (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  fi
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* && "$output" == *'ntfsmac unmount diskNsM'* && "$output" == *'currently mounted:'* ]]
  [ -e "$ARGS.checked" ]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: a confirmed plain Chinese mount binds its BSD device ID and preserves display path" {
  local path='/Volumes/舊照片 (nfs, 春季) on 標籤%20/會議 100%'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/Test on $path (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on $path (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *"$path"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk8" ]
}

@test "Unicode picker: a raw-IP Chinese mount with absent status still unmounts by literal path" {
  local path='/Volumes/舊照片 (nfs, 春季) on 標籤%20/會議 100%'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/Test on $path (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT=""
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *"$path"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "$path" ]
}

@test "Unicode picker: ordinary Chinese mount fails closed if device swaps while menu is open" {
  local path='/Volumes/普通 资料'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on $path (nfs, nodev, nosuid)"
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.checked" ]]; then
    printf '%s\n' '/dev/disk9 on /Volumes/普通 资料 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  else
    : > "$ARGS.checked"
    printf '%s\n' '/dev/disk8 on /Volumes/普通 资料 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  fi
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* && "$output" == *'currently mounted:'* ]]
  [ -e "$ARGS.checked" ]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: ordinary Chinese mount fails closed if mount table changes while menu is open" {
  local path='/Volumes/普通 资料'
  export NTFSMAC_SECURITY_STATUS_OUTPUT=""
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
if [[ -f "$ARGS.mounted" ]]; then
  printf '%s\n' 'disk9.local:/mnt/ntfsmac-disk9 on /Volumes/普通 资料 (nfs, nodev, nosuid)'
else
  : > "$ARGS.mounted"
  printf '%s\n' 'disk8.local:/mnt/ntfsmac-disk8 on /Volumes/普通 资料 (nfs, nodev, nosuid)'
fi
SH
  chmod +x "$WORK/bin/mount"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* && "$output" == *'currently mounted:'* ]]
  [ -e "$ARGS.mounted" ]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: ordinary third-party NAS mount is excluded from menu and cannot be selected" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='nas.example:/share on /Volumes/Office Share (nfs, soft)'
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'nothing is currently mounted'* ]]
  [ ! -e "$ARGS" ]

  # Alongside a real ntfsmac mount at a different path, only the ntfsmac drive appears.
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$SERVER on $POINT (nfs, nodev, nosuid)"$'\n''nas.example:/share on /Volumes/Office Share (nfs, soft)'
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" != *'Office Share'* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode picker: two devices claiming the same ordinary path in status fail closed before prompting" {
  local path='/Volumes/普通 资料'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on $path (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on $path (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk9 on $path (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  ambiguous_menu
}

@test "Unicode picker: unrelated octal-escaped NAS mount does not block ntfsmac mounts" {
  local ntfsmac_line="$SERVER on $POINT (nfs, nodev, nosuid)"
  local nas_line='nas.example:/share on /Volumes/NAS\040Share (nfs, soft)'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$ntfsmac_line"$'\n'"$nas_line"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *"$POINT"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
  rm -f "$ARGS"

  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$nas_line"$'\n'"$ntfsmac_line"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *"$POINT"* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode picker: colliding octal-escaped NAS mount still fails closed in either order" {
  local ntfsmac_line="$SERVER on /Volumes/相片 共享 (nfs, nodev, nosuid)"
  local nas_line='nas.example:/share on /Volumes/相片\040共享 (nfs, soft)'
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$ntfsmac_line"$'\n'"$nas_line"
  ambiguous_menu

  export NTFSMAC_SECURITY_MOUNT_OUTPUT="$nas_line"$'\n'"$ntfsmac_line"
  ambiguous_menu
}

@test "Unicode picker: raw-IP mount establishes pre-prompt device identity and rejects swaps or duplicate mounts" {
  local path='/Volumes/普通 资料'
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/Test on $path (nfs, nodev, nosuid)"
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.checked" ]]; then
    printf '%s\n' '/dev/disk9 on /Volumes/普通 资料 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  else
    : > "$ARGS.checked"
    printf '%s\n' '/dev/disk8 on /Volumes/普通 资料 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  fi
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* && "$output" == *'currently mounted:'* ]]
  [ -e "$ARGS.checked" ]
  [ ! -e "$ARGS" ]

  # Raw-IP mount where a new `.local` mount for the same device appears while the menu is open.
  rm -f "$ARGS.checked" "$ARGS.mounted" "$ARGS"
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  printf '%s\n' '/dev/disk9 on /Volumes/普通 资料 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
if [[ -f "$ARGS.mounted" ]]; then
  printf '%s\n' '172.27.1.2:/mnt/Test on /Volumes/普通 资料 (nfs, nodev, nosuid)'
  printf '%s\n' 'disk9.local:/mnt/ntfsmac-disk9 on /Volumes/另一处 (nfs, nodev, nosuid)'
else
  : > "$ARGS.mounted"
  printf '%s\n' '172.27.1.2:/mnt/Test on /Volumes/普通 资料 (nfs, nodev, nosuid)'
fi
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN" "$WORK/bin/mount"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* ]]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: raw-IP and .local mounts coexist cleanly when both are valid in status" {
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/Alpha on /Volumes/甲盘 (nfs, nodev, nosuid)
disk9.local:/mnt/ntfsmac-disk9 on /Volumes/乙盘 (nfs, nodev, nosuid)"
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  printf '%s\n' '/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  printf '%s\n' '/dev/disk9 on /Volumes/乙盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
else
  printf '%s\n' "$@" > "$ARGS"
fi
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *'/Volumes/甲盘'* && "$output" == *'/Volumes/乙盘'* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk8" ]
}

@test "Unicode picker: non-zero anylinuxfs status exit fails closed instead of acting as empty status" {
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  exit 1
fi
printf '%s\n' "$@" > "$ARGS"
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"

  export NTFSMAC_SECURITY_MOUNT_OUTPUT='172.27.1.2:/mnt/Test on /Volumes/测试 (nfs, nodev, nosuid)'
  ambiguous_menu

  export NTFSMAC_SECURITY_MOUNT_OUTPUT='disk8.local:/mnt/ntfsmac-disk8 on /Volumes/测试 (nfs, nodev, nosuid)'
  ambiguous_menu
}

@test "Unicode picker: does not rebind security teardown via a third status query after selection" {
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='172.27.1.2:/mnt/Test on /Volumes/Test (nfs, nodev, nosuid)'
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
printf '%s\n' "$1" >> "$ARGS.seq"
if [[ "$1" == status ]]; then
  count=0
  [[ -f "$ARGS.count" ]] && count="$(cat "$ARGS.count")"
  count=$((count + 1))
  printf '%s' "$count" > "$ARGS.count"
  if [[ "$count" -ge 3 ]]; then
    printf '%s\n' '/dev/disk9 on /Volumes/Test (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  fi
  exit 0
fi
printf '%s\n' "$@" > "$ARGS"
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"
  mkdir -p "$NTFSMAC_SECURITY_STATE_DIR"
  printf 'schema=1\nsession=disk9\nendpoint=172.27.1.2\ninterface=bridge100\nanchor=com.apple/ntfsmac-disk9\npf_token=tok9\nroute_owned=0\n' \
    > "$NTFSMAC_SECURITY_STATE_DIR/disk9.state"

  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [ "$(sed -n '2p' "$ARGS")" = "/Volumes/Test" ]
  # Exactly 2 status queries (pre-prompt + post-selection) occur before unmount;
  # unmount must not invoke a 3rd status lookup to rebind teardown to disk9.
  [ "$(sed -n '1,3p' "$ARGS.seq")" = $'status\nstatus\nunmount' ]
  [ -f "$NTFSMAC_SECURITY_STATE_DIR/disk9.state" ]
}

@test "Unicode picker: rejects space-in-export NAS collision, NFC/NFD NAS collision, child sub-mounts, and legacy /office" {
  local nfc=$'/Volumes/caf\xc3\xa9'
  local nfd=$'/Volumes/cafe\xcc\x81'

  # NAS export name containing spaces at the same mount point
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on /Volumes/备份 (nfs, soft)
nas.example:/My Share on /Volumes/备份 (nfs, soft)"
  ambiguous_menu

  # NFC vs NFD colliding third-party NAS
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on $nfc (nfs, soft)
nas.example:/share on $nfd (nfs, soft)"
  ambiguous_menu

  # Foreign NAS mounted in a child subdirectory (recursive unmount safety)
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on /Volumes/备份 (nfs, soft)
nas.example:/share on /Volumes/备份/子目录 (nfs, soft)"
  ambiguous_menu

  # Unrelated legacy 192.168.127.2:/office export is not listed
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='192.168.127.2:/office on /Volumes/Office (nfs, soft)'
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'nothing is currently mounted'* ]]
  [ ! -e "$ARGS" ]
}

@test "Unicode diagnostics: global status bijection fails closed even on unrelated duplicate rows and malformed .local sources" {
  local dup_other='/dev/disk8 on /Volumes/主盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk9 on /Volumes/副盘A (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk9 on /Volumes/副盘B (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  export NTFSMAC_SECURITY_STATUS_OUTPUT="$dup_other"
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk8' _ "$ROOT"
  [ "$status" -ne 0 ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "/Volumes/主盘"' _ "$ROOT"
  [ "$status" -ne 0 ]

  local shared_other='/dev/disk8 on /Volumes/主盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk9 on /Volumes/共享 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk10 on /Volumes/共享 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  export NTFSMAC_SECURITY_STATUS_OUTPUT="$shared_other"
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk8' _ "$ROOT"
  [ "$status" -ne 0 ]
  run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "/Volumes/主盘"' _ "$ROOT"
  [ "$status" -ne 0 ]

  # Malformed `.local` sources, corporate 172.16/12 non-/mnt exports, and wrong-device aliases cannot prove disk8.
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/主盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE=172.27.1.2
  export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE=bridge100
  local bad_src
  for bad_src in \
    'disk9.local:share' \
    'disk9.local:2000:/mnt/Test' \
    '172.20.0.42:/Office' \
    '172.23.0.2:/mnt/ntfsmac-disk9' \
    'disk8.local:/mnt/ntfsmac-disk9'; do
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="$bad_src on /Volumes/主盘 (nfs, nodev, nosuid)"
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="/Volumes/主盘 from $bad_src
$CURRENT"
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_apply_for_mount disk8' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_private_link=unknown reason=PRIVATE_LINK_UNRESOLVED"* ]]
    [[ "$output" != *"PRIVATE_VMNET_SOFT"* ]]
  done
}

@test "Unicode diagnostics: diagnose.sh, transport gate, route-guard, and security-transaction enforce identical strict IPv4 octets" {
  local bad_ip
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on $POINT (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE=bridge100
  for bad_ip in '172.27.01.2' '172.27.1.02' '0172.27.1.2' '172.27.300.1'; do
    run bash -c 'source "$1/cli/lib/mount-table.sh"; ntfsmac_is_vmnet_ip "$2"' _ "$ROOT" "$bad_ip"
    [ "$status" -ne 0 ]
    run bash -c 'source "$1/cli/lib/route-guard.sh"; route_guard_valid_endpoint "$2"' _ "$ROOT" "$bad_ip"
    [ "$status" -ne 0 ]

    export NTFSMAC_RESOLVED_IP_OVERRIDE="$bad_ip"
    diagnose vmnet up
    [ "$output" = "unverified" ]

    run env NTFSMAC_LIVE_PLATFORM_OVERRIDE=Darwin \
      NTFSMAC_LIVE_VMNET_RUNNING_OVERRIDE=1 NTFSMAC_LIVE_GVPROXY_RUNNING_OVERRIDE=0 \
      NTFSMAC_LIVE_LOOPBACK_LISTENER_COUNT_OVERRIDE=0 \
      NTFSMAC_LIVE_RESOLVED_IP_OVERRIDE="$bad_ip" NTFSMAC_LIVE_ROUTE_INTERFACE_OVERRIDE=bridge100 \
      NTFSMAC_LIVE_MOUNT_OUTPUT="$NTFSMAC_SECURITY_MOUNT_OUTPUT" \
      NTFSMAC_LIVE_NFSSTAT_OUTPUT="$NTFSMAC_SECURITY_NFSSTAT_OUTPUT" \
      "$ROOT/tests/live/verify-nfs-transport.sh"
    [ "$status" -ne 0 ]

    export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE="$bad_ip"
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_apply_for_mount disk7s2' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_private_link=unknown reason=PRIVATE_LINK_UNRESOLVED"* ]]
    [[ "$output" != *"PRIVATE_VMNET_SOFT"* ]]
  done
}

@test "Unicode picker: unconfirmed raw IP with ntfsmac alias is excluded whenever active status exists (pre- and post-selection)" {
  # Solo unconfirmed raw IP with ntfsmac-disk9 alias while disk8 is active -> never listed
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/假盘 (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'nothing is currently mounted'* && "$output" != *'假盘'* ]]
  [ ! -e "$ARGS" ]

  # Alongside confirmed disk8 -> only disk8 appears in menu, selecting 1 unmounts /dev/disk8
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on /Volumes/甲盘 (nfs, nodev, nosuid)
172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/假盘 (nfs, nodev, nosuid)"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *'/Volumes/甲盘'* && "$output" != *'/Volumes/假盘'* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk8" ]

  # Raw IP with mismatched alias at a confirmed status path -> fails closed
  rm -f "$ARGS"
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/甲盘 (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  ambiguous_menu

  # Post-selection: status starts empty (raw IP shown as path target), then active disk8 appears -> fails closed
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/假盘 (nfs, nodev, nosuid)"
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.seen" ]]; then
    printf '%s\n' '/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]'
  else
    : > "$ARGS.seen"
  fi
  exit 0
fi
printf '%s\n' "$@" > "$ARGS"
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* ]]
  [ ! -e "$ARGS" ]
}

@test "Unicode picker: truncated or malformed /Volumes/ NFS lines fail closed pre- and post-selection without false positives" {
  local malformed
  for malformed in \
    'disk8.local:/mnt/Test on /Volumes/分区 (nfs, soft' \
    'nas.example:/share on /Volumes/分区 (nfs' \
    'nas.example:/My Share on /Volumes/分区 (nfs, soft' \
    'disk8.local:/mnt/Test /Volumes/分区 (nfs, soft)' \
    'disk8.local:/mnt/Test on /Volumes/分区 (nfs, soft, (bad))' \
    'disk8.local:/mnt/Test on /Volumes/分区 (nfs soft)' \
    'disk8.local:/mnt/Test on /Volumes/分区 (nfs, soft) (bad)'; do
    # 1) extract helper returns 2
    run bash -c 'source "$1/cli/lib/mount-table.sh"; ntfsmac_extract_foreign_mount_point "$2"' _ "$ROOT" "$malformed"
    [ "$status" -eq 2 ]

    # 2) Sole truncated NFS line fails closed with ambiguity hint
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="$malformed"
    ambiguous_menu

    # 3) Truncated NFS line alongside a valid candidate also fails closed before prompting
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk7s2.local:/mnt/ntfsmac-disk7s2 on /Volumes/正常盘 (nfs, soft)
$malformed"
    export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/正常盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
    ambiguous_menu
  done

  # 3b) Unterminated final truncated mount line (NO trailing newline) fails closed:
  #     alone, alongside a valid mount, and when appearing post-selection.
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
printf '%s' "$NTFSMAC_RAW_MOUNT_NO_NL"
SH
  chmod +x "$WORK/bin/mount"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  export NTFSMAC_RAW_MOUNT_NO_NL='nas.example:/share on /Volumes/甲盘/子盘 (nfs, soft'
  ambiguous_menu

  export NTFSMAC_RAW_MOUNT_NO_NL=$'disk8.local:/mnt/ntfsmac-disk8 on /Volumes/甲盘 (nfs, soft)\nnas.example:/share on /Volumes/甲盘/子盘 (nfs, soft'
  ambiguous_menu

  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
if [[ -f "$ARGS.post_nonl" ]]; then
  printf '%s' $'disk8.local:/mnt/ntfsmac-disk8 on /Volumes/甲盘 (nfs, soft)\nnas.example:/share on /Volumes/甲盘/子盘 (nfs, soft'
else
  : > "$ARGS.post_nonl"
  printf '%s\n' 'disk8.local:/mnt/ntfsmac-disk8 on /Volumes/甲盘 (nfs, soft)'
fi
SH
  chmod +x "$WORK/bin/mount"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* ]]
  [ ! -e "$ARGS" ]

  # 4) Truncated NFS line appearing after prompt (while menu is open) fails closed
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
printf '%s\n' 'disk7s2.local:/mnt/ntfsmac-disk7s2 on /Volumes/正常盘 (nfs, soft)'
if [[ -f "$ARGS.post" ]]; then
  printf '%s\n' 'disk8.local:/mnt/Test on /Volumes/分区 (nfs, soft'
else
  : > "$ARGS.post"
fi
SH
  chmod +x "$WORK/bin/mount"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/正常盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* ]]
  [ ! -e "$ARGS" ]

  # 5) Non-NFS `/Volumes/My (nfs) Backup (apfs, local)` and `/System/Volumes/Data` do NOT false-positive
  cat > "$WORK/bin/mount" <<'SH'
#!/bin/bash
printf '%s\n' "$NTFSMAC_SECURITY_MOUNT_OUTPUT"
SH
  chmod +x "$WORK/bin/mount"
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="/dev/disk3s5 on /System/Volumes/Data (apfs, local, journaled, nobrowse)
/dev/disk5s1 on /Volumes/My (nfs) Backup (apfs, local)
disk7s2.local:/mnt/ntfsmac-disk7s2 on /Volumes/正常盘 (nfs, soft)"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]
}

@test "Unicode picker: legitimate consecutive dots like Photo..2026 succeed while traversal components fail closed" {
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk7s2.local:/mnt/Photo..2026 on /Volumes/Photo..2026 (nfs, nodev, nosuid)
disk8.local:/mnt/Normal on /Volumes/Normal (nfs, nodev, nosuid)"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk7s2 on /Volumes/Photo..2026 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]
/dev/disk8 on /Volumes/Normal (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"

  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -eq 0 ]
  [[ "$output" == *'/Volumes/Photo..2026'* && "$output" == *'/Volumes/Normal'* ]]
  [ "$(sed -n '2p' "$ARGS")" = "/dev/disk7s2" ]

  rm -f "$ARGS"
  run "$ROOT/cli/commands/unmount.sh" "/Volumes/Photo..2026"
  [ "$status" -eq 0 ]
  [ "$(sed -n '2p' "$ARGS")" = "/Volumes/Photo..2026" ]

  # Real traversal components and empty `/Volumes//` are rejected both directly, in reverse lookup,
  # and in forward security lookup (`security_mount_point_for_session` / `security_apply_for_mount`).
  rm -f "$ARGS"
  local bad_path
  for bad_path in "/Volumes/Photo..2026/../Other" "/Volumes/.." "/Volumes//"; do
    run "$ROOT/cli/commands/unmount.sh" "$bad_path"
    [ "$status" -ne 0 ]
    [ ! -e "$ARGS" ]

    export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on $bad_path (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk8.local:/mnt/ntfsmac-disk8 on $bad_path (nfs, soft)"
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$bad_path from disk8.local:/mnt/ntfsmac-disk8
$CURRENT"
    export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE=172.27.1.2
    export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE=bridge100

    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_mount_point_for_session disk8' _ "$ROOT"
    [ "$status" -ne 0 ]
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_session_for_target "$2"' _ "$ROOT" "$bad_path"
    [ "$status" -ne 0 ]
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_apply_for_mount disk8' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"PRIVATE_LINK_UNRESOLVED"* && "$output" != *"PRIVATE_VMNET_SOFT"* ]]
  done
}

@test "Unicode picker: truncated /dev/disk* status rows fail closed pre- and post-selection instead of acting as empty status" {
  local bad_status
  for bad_status in \
    '/' \
    '/dev/' \
    '/dev/dis' \
    '/dev/disk' \
    '/dev/disk8' \
    '/dev/disk8 on' \
    '/dev/disk8 /Volumes/Test (ntfs-3g)' \
    '/dev/disk8 on /Volumes/坏盘'; do
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_status_validate_bijection "$2"' _ "$ROOT" "$bad_status"
    [ "$status" -ne 0 ]

    export NTFSMAC_SECURITY_MOUNT_OUTPUT='172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/假盘 (nfs, soft)'
    export NTFSMAC_SECURITY_STATUS_OUTPUT="$bad_status"
    ambiguous_menu
  done

  # Valid disk8 row followed by truncated /dev/disk9 fails global validation -> fails closed
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='disk8.local:/mnt/ntfsmac-disk8 on /Volumes/甲盘 (nfs, soft)'
  export NTFSMAC_SECURITY_STATUS_OUTPUT=$'/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]\n/dev/disk9'
  ambiguous_menu

  # Empty pre-prompt status turning into truncated `/dev/disk8 on` post-selection fails closed
  unset NTFSMAC_SECURITY_STATUS_OUTPUT
  export NTFSMAC_SECURITY_MOUNT_OUTPUT='172.27.1.2:/mnt/ntfsmac-disk9 on /Volumes/假盘 (nfs, soft)'
  cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.trunc_post" ]]; then
    printf '%s' '/dev/disk8 on'
  else
    : > "$ARGS.trunc_post"
  fi
  exit 0
fi
printf '%s\n' "$@" > "$ARGS"
SH
  chmod +x "$NTFSMAC_ANYLINUXFS_BIN"
  run "$ROOT/cli/commands/unmount.sh" <<< '1'
  [ "$status" -ne 0 ]
  [[ "$output" == *'ambiguous mount path'* ]]
  [ ! -e "$ARGS" ]
}

@test "Unicode cross-entry matrix: source ownership, .local export shape, and alias rules match across mount-table, diagnose, transport gate, and security-transaction" {
  local mp='/Volumes/矩阵 测试'
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk8 on $mp (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]"
  export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE=172.27.1.2
  export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE=bridge100
  export NTFSMAC_RESOLVED_IP_OVERRIDE=172.27.1.2
  export NTFSMAC_ROUTE_INTERFACE_OVERRIDE=bridge100

  # Table rows: source | owned_vmnet(0=pass,1=fail) | diagnose_expected | transport_rc(0/1) | security_private_expected
  local row src want_owned want_diag want_trans want_sec
  for row in \
    'disk8.local:/mnt/ntfsmac-disk8|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    'disk8.local:/mnt/NTFSMAC-DISK8|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    'DISK8.local:/mnt/NTFSMAC-DISK8|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    'disk8.LOCAL:/mnt/NTFSMAC-DISK8|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    'disk8.local:/mnt/Test|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    '172.27.1.2:/mnt/ntfsmac-disk8|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    '172.27.1.2:/mnt/Test|0|expected_vmnet|0|PRIVATE_VMNET_SOFT' \
    'disk8.local:/mnt/ntfsmac-disk9|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/NTFSMAC-disk9|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/NTFSMAC-DISK9|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/NtFsMaC-Disk9|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/ntfsmac-disk9S2|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'DISK8.LOCAL:/mnt/NTFSMAC-DISK9|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/share|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:/mnt/..|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:share|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    'disk8.local:2000:/mnt/Test|1|unverified|1|PRIVATE_LINK_UNRESOLVED' \
    '172.20.0.42:/Office|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    '172.27.1.2:/mnt/|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    '172.27.1.2:/mnt/..|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    '172.27.01.2:/mnt/Test|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    '172.27.300.1:/mnt/Test|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    '192.168.127.2:/office|1|inactive|1|PRIVATE_LINK_UNRESOLVED' \
    'nas.example:/share|1|inactive|1|PRIVATE_LINK_UNRESOLVED'; do
    IFS='|' read -r src want_owned want_diag want_trans want_sec <<< "$row"

    run bash -c 'source "$1/cli/lib/mount-table.sh"; ntfsmac_is_owned_nfs_source "$2" 0' _ "$ROOT" "$src"
    [ "$status" -eq "$want_owned" ]

    export NTFSMAC_SECURITY_MOUNT_OUTPUT="$src on $mp (nfs, nodev, nosuid)"
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$mp from $src
$CURRENT"

    diagnose vmnet up
    [ "$output" = "$want_diag" ]

    run env NTFSMAC_LIVE_PLATFORM_OVERRIDE=Darwin \
      NTFSMAC_LIVE_VMNET_RUNNING_OVERRIDE=1 NTFSMAC_LIVE_GVPROXY_RUNNING_OVERRIDE=0 \
      NTFSMAC_LIVE_LOOPBACK_LISTENER_COUNT_OVERRIDE=0 \
      NTFSMAC_LIVE_RESOLVED_IP_OVERRIDE=172.27.1.2 NTFSMAC_LIVE_ROUTE_INTERFACE_OVERRIDE=bridge100 \
      NTFSMAC_LIVE_MOUNT_OUTPUT="$NTFSMAC_SECURITY_MOUNT_OUTPUT" \
      NTFSMAC_LIVE_NFSSTAT_OUTPUT="$NTFSMAC_SECURITY_NFSSTAT_OUTPUT" \
      "$ROOT/tests/live/verify-nfs-transport.sh"
    if [ "$want_trans" -eq 0 ]; then
      [ "$status" -eq 0 ]
    else
      [ "$status" -ne 0 ]
    fi

    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_apply_for_mount disk8' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"$want_sec"* ]]
  done

  # Mismatched raw-IP aliases (including mixed-case device names) are rejected by security-transaction for disk8
  local raw_bad
  for raw_bad in \
    '172.27.1.2:/mnt/ntfsmac-disk9' \
    '172.27.1.2:/mnt/NTFSMAC-DISK9' \
    '172.27.1.2:/mnt/NtFsMaC-Disk9' \
    '172.27.1.2:/mnt/ntfsmac-disk9S2'; do
    export NTFSMAC_SECURITY_MOUNT_OUTPUT="$raw_bad on $mp (nfs, nodev, nosuid)"
    export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="$mp from $raw_bad
$CURRENT"
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_apply_for_mount disk8' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"PRIVATE_LINK_UNRESOLVED"* ]]
  done
}

@test "Unicode direct unmount: truncated status never lets security_reconcile tear down another active session" {
  local pf_log="$WORK/pfctl.log" route_log="$WORK/route.log" trunc_tail
  cat > "$WORK/bin/pfctl" <<SH
#!/bin/bash
printf '%s\n' "\$*" >> "$pf_log"
exit 0
SH
  cat > "$WORK/bin/route" <<SH
#!/bin/bash
printf '%s\n' "\$*" >> "$route_log"
if [[ "\$1 \$2 \$3" == "-n get 172.27.1.2" ]]; then
  echo 'interface: bridge100'
fi
exit 0
SH
  chmod +x "$WORK/bin/pfctl" "$WORK/bin/route"
  export NTFSMAC_PFCTL_BIN="$WORK/bin/pfctl"
  export NTFSMAC_ROUTE_BIN="$WORK/bin/route"
  unset NTFSMAC_SECURITY_STATUS_OUTPUT

  for trunc_tail in \
    '/' \
    '/dev/' \
    '/dev/dis' \
    '/dev/disk' \
    '/dev/disk8' \
    '/dev/disk8 on' \
    '/dev/disk7s2 on /Volumes/相片 2026 (春季' \
    '/dev/disk7s2 on /Volumes/相片 2026 (春季)' \
    '/dev/disk7s2 on /Volumes/相片 2026 (春季) ' \
    '/dev/disk7s2 on /Volumes/相片 2026 (ntfs-3g, soft)' \
    '/dev/disk7s2 on /Volumes/相片 2026 (mounted by test)' \
    '/dev/disk7s2 on /Volumes/相片 2026 (春季) (ntfs-3g, mounted by test)' \
    '/dev/disk7s2 on /Volumes/相片 2026 (春季) (ntfs-3g, mounted by test) VM[cpus: 2'; do
    rm -f "$pf_log" "$route_log" "$ARGS" "$ARGS.reconcile_seen"
    mkdir -p "$NTFSMAC_SECURITY_STATE_DIR"
    printf 'schema=1\nsession=disk8\nendpoint=172.27.1.2\nsubnet=172.27.1.0/30\ninterface=bridge100\nanchor=com.apple/ntfsmac-disk8\npf_token=aabbcc88\nroute_owned=1\nprivate_link=enforced\nprivate_reason=PRIVATE_VMNET_SOFT\nvpn_route=enforced\nvpn_route_reason=ROUTE_INSTALLED\npf_policy=enforced\npf_reason=PF_EVALUATED\noverall=enforced\noverall_reason=ALL_ENFORCED\n' \
      > "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    cp "$NTFSMAC_SECURITY_STATE_DIR/disk8.state" "$WORK/disk8.state.orig"

    export NTFSMAC_TRUNC_TAIL="$trunc_tail"
    cat > "$NTFSMAC_ANYLINUXFS_BIN" <<'SH'
#!/bin/bash
if [[ "$1" == status ]]; then
  if [[ -f "$ARGS.reconcile_seen" ]]; then
    printf '%s' "$NTFSMAC_TRUNC_TAIL"
  else
    : > "$ARGS.reconcile_seen"
    printf '/dev/disk7s2 on /Volumes/相片 2026 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]\n%s' "$NTFSMAC_TRUNC_TAIL"
  fi
  exit 0
fi
printf '%s\n' "$@" > "$ARGS"
SH
    chmod +x "$NTFSMAC_ANYLINUXFS_BIN"

    # Direct path unmount of disk7s2 succeeds, warns STATUS_INVALID, and keeps disk8 byte-identical.
    run "$ROOT/cli/commands/unmount.sh" "/Volumes/相片 2026"
    [ "$status" -eq 0 ]
    [[ "$output" == *"STATUS_INVALID"* ]]
    [ "$(sed -n '2p' "$ARGS")" = "/Volumes/相片 2026" ]
    cmp -s "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    [ ! -e "$pf_log" ]
    [ ! -e "$route_log" ]

    # Direct security_reconcile also reports STATUS_INVALID and preserves disk8.state byte-identically
    # (both sole truncated output without newline AND newline-terminated line via env override).
    run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_reconcile' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_reconcile=unknown reason=STATUS_INVALID"* ]]
    cmp -s "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    [ ! -e "$pf_log" ]
    [ ! -e "$route_log" ]

    NTFSMAC_SECURITY_STATUS_OUTPUT="$trunc_tail" \
      run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_reconcile' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_reconcile=unknown reason=STATUS_INVALID"* ]]
    cmp -s "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    [ ! -e "$pf_log" ]
    [ ! -e "$route_log" ]

    NTFSMAC_SECURITY_STATUS_OUTPUT="$(printf '/dev/disk7s2 on /Volumes/相片 2026 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]\n%s' "$trunc_tail")" \
      run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_reconcile' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_reconcile=unknown reason=STATUS_INVALID"* ]]
    cmp -s "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    [ ! -e "$pf_log" ]
    [ ! -e "$route_log" ]
  done

  # Complete non-BSD upstream image status rows (including spaces and relative paths) are allowed,
  # so security_reconcile still reclaims genuinely stale BSD sessions while preserving active ones.
  local img_src
  for img_src in \
    '/tmp/test.img@s1' \
    '/tmp/测试.img' \
    '/tmp/My Backup.img@s1' \
    'file.img@s1' \
    'image.qcow2@s1'; do
    rm -f "$pf_log" "$route_log"
    mkdir -p "$NTFSMAC_SECURITY_STATE_DIR"
    cp "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    printf 'schema=1\nsession=disk9\nendpoint=172.27.1.6\nsubnet=172.27.1.4/30\ninterface=bridge100\nanchor=com.apple/ntfsmac-disk9\npf_token=aabbcc99\nroute_owned=0\nprivate_link=enforced\nprivate_reason=PRIVATE_VMNET_SOFT\nvpn_route=notRequired\nvpn_route_reason=ROUTE_ALREADY_PRIVATE\npf_policy=enforced\npf_reason=PF_EVALUATED\noverall=enforced\noverall_reason=ALL_ENFORCED\n' \
      > "$NTFSMAC_SECURITY_STATE_DIR/disk9.state"
    NTFSMAC_SECURITY_STATUS_OUTPUT="$(printf '%s on /Volumes/Img (ext4, mounted by test) VM[cpus: 1, ram: 512 MiB]\n/dev/disk8 on /Volumes/甲盘 (ntfs-3g, mounted by test) VM[cpus: 2, ram: 512 MiB]' "$img_src")" \
      run bash -c 'source "$1/cli/lib/security-transaction.sh"; security_reconcile' _ "$ROOT"
    [ "$status" -eq 0 ]
    [[ "$output" == *"security_reconcile=enforced reason=STALE_SESSIONS_REMOVED"* ]]
    cmp -s "$WORK/disk8.state.orig" "$NTFSMAC_SECURITY_STATE_DIR/disk8.state"
    [ ! -e "$NTFSMAC_SECURITY_STATE_DIR/disk9.state" ]
  done
}
