#!/usr/bin/env bats
# tests/cli/mount.bats — 2-mount acceptance (PLAN.md §6, L1, L3, L6).
# Mocks anylinuxfs (records argv) and mount_nfs (proves our layer never shells out to it
# directly — anylinuxfs owns the host NFS mount internally, see cli/lib/nfs-mount.sh).

setup() {
  REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$REPO_ROOT/cli/commands/mount.sh"
  STUB_DIR="$(mktemp -d)"
  CALL_LOG="$STUB_DIR/anylinuxfs.calls"

  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
if [[ -n "\${ALFS_PASSPHRASE+x}" ]]; then
  [[ \$1 == mount ]] || exit 11
  IFS= read -r -n 1 byte && exit 12
  observed=\$ALFS_PASSPHRASE
  unset ALFS_PASSPHRASE
  builtin printf '%s' "\$observed" | /usr/bin/shasum -a 256 >> "$STUB_DIR/backend.digest"
fi
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  cat > "$STUB_DIR/mount_nfs" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/mount_nfs.calls"
exit 0
STUB
  chmod +x "$STUB_DIR/mount_nfs"

  cat > "$STUB_DIR/diskutil" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/diskutil.calls"
exit 1
STUB
  chmod +x "$STUB_DIR/diskutil"

  export PATH="$STUB_DIR:$PATH"
  export NTFSMAC_SKIP_ROOT_CHECK=1
  export NTFSMAC_SECURITY_STATE_DIR="$STUB_DIR/security-state"
  export HOME="$STUB_DIR/home"
  mkdir -p "$HOME/.anylinuxfs/alpine"
  # No bundled guest here: run as a developer install, the only kind allowed online first boot.
  mkdir -p "$STUB_DIR/dev-guest"
  : > "$STUB_DIR/dev-guest/online-setup-allowed"
  export NTFSMAC_GUEST_ARCHIVE_DIR="$STUB_DIR/dev-guest"
  export NTFSMAC_UPSTREAM_ANYLINUXFS_CELLARS="$STUB_DIR/no-such-cellar"
  # Every other test in this file stubs anylinuxfs's exit code directly and isn't testing the
  # independent post-mount NFS-presence check — this repo's real `mount` table is out of scope
  # for those. The two dedicated tests for that check below unset this and stub `mount` too.
  export NTFSMAC_SKIP_MOUNT_VERIFY=1
}

teardown() {
  rm -rf "$STUB_DIR"
}

@test "mounts a valid device with soft NFS mode, hard never emitted" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [ -f "$CALL_LOG" ]
  run cat "$CALL_LOG"
  [[ "$output" == *"soft"* ]] || false
  [[ "$output" != *"hard"* ]] || false
  [[ "$output" == *"/dev/disk2s1"* ]] || false
  [[ "$output" == *"--net-helper vmnet"* ]]
}

@test "rejects invalid device before ever invoking anylinuxfs" {
  run "$SCRIPT" "disk2s1; rm -rf /"
  [ "$status" -ne 0 ]
  [ ! -f "$CALL_LOG" ]
}

@test "does not shell out to mount_nfs directly (anylinuxfs owns the host NFS mount)" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [ ! -f "$STUB_DIR/mount_nfs.calls" ]
}

@test "propagates anylinuxfs failure as a non-zero exit" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
exit 1
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  run "$SCRIPT" disk2s1
  [ "$status" -ne 0 ]
}

@test "passes a custom mount point through when given" {
  run "$SCRIPT" disk2s1 /Volumes/MyDrive
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"/Volumes/MyDrive"* ]]
}

@test "absent --read-only keeps plain soft NFS options" {
  run "$SCRIPT" disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"--nfs-options soft,nosuid,nodev"* ]] || false
  [[ "$output" != *"--nfs-options soft,ro"* ]] || false
  [[ "$output" != *",ro"* ]]
  [[ "$output" != *"nobrowse"* ]]
}

@test "--no-browse adds one fixed NFS option without sending a credential" {
  run "$SCRIPT" disk91s1 --no-browse < /dev/null
  [ "$status" -eq 0 ]
  grep -Fx 'mount /dev/disk91s1 --net-helper vmnet --nfs-options soft,nosuid,nodev,rsize=1048576,wsize=1048576,readahead=16,nobrowse' "$CALL_LOG"
  [ ! -e "$STUB_DIR/backend.digest" ]
  run "$SCRIPT" disk91s1 --no-browse=hard
  [ "$status" -ne 0 ]
}

@test "BitLocker keeps stdin separate from --no-browse and --read-only" {
  run "$SCRIPT" --bitlocker-credential-stdin --read-only --no-browse disk91s1 <<< 'fixture-key'
  [ "$status" -eq 0 ]
  grep -Fx 'mount /dev/disk91s1 --net-helper vmnet --nfs-options soft,ro,nosuid,nodev,rsize=1048576,wsize=1048576,readahead=16,nobrowse' "$CALL_LOG"
  builtin printf '%s' 'fixture-key' | /usr/bin/shasum -a 256 | cmp - "$STUB_DIR/backend.digest"
}

@test "--read-only appends ro to --nfs-options, client-side enforcement" {
  run "$SCRIPT" --read-only disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"--nfs-options soft,ro,nosuid,nodev"* ]]
}

@test "BitLocker key reaches only the private mount environment, never backend stdin or argv" {
  local recovery_key="111111-222222-333333-444444-555555-666666-777777-888888"
  run "$SCRIPT" --bitlocker-credential-stdin disk2s1 <<< "$recovery_key"
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" != *"--key-file"* ]] || false
  [[ "$output" != *"$recovery_key"* ]] || false
  builtin printf '%s' "$recovery_key" | /usr/bin/shasum -a 256 | cmp - "$STUB_DIR/backend.digest"
}

@test "only the single BitLocker backend receives the credential, including while the watchdog runs" {
  export TRACE_DIR="$STUB_DIR" ALFS_PASSPHRASE=old ALFS_PASSPHRASE1=old ALFS_PASSPHRASE2=old
  cat > "$STUB_DIR/anylinuxfs" <<'STUB'
#!/bin/bash
[[ "$1" == mount && "${ALFS_PASSPHRASE:-}" == fixture-secret && "$*" != *fixture-secret* ]] || exit 11
IFS= read -r -n 1 byte && exit 12
key=$ALFS_PASSPHRASE
unset ALFS_PASSPHRASE
compgen -v ALFS_PASSPHRASE >/dev/null && exit 13
printf 'called\n' >> "$TRACE_DIR/backend"
printf '%s\n' "$key" >&2
/bin/sleep 0.4
exit "${BACKEND_EXIT:-0}"
STUB
  cat > "$STUB_DIR/observer" <<'STUB'
#!/bin/bash
name=${0##*/}
printf '%s\n' "$name" >> "$TRACE_DIR/observed"
if compgen -v ALFS_PASSPHRASE >/dev/null || [[ "${credential:-}${recovery_key:-}$*" == *fixture-secret* ]]; then
  printf '%s\n' "$name" >> "$TRACE_DIR/leak"
fi
case "$name" in
  sleep) exec /bin/sleep "$@" ;;
  mount) echo 'mock nfs' ;;
esac
STUB
  chmod +x "$STUB_DIR/anylinuxfs" "$STUB_DIR/observer"
  for cmd in sleep mount pfctl security-transaction; do
    ln -s observer "$STUB_DIR/$cmd"
  done
  export NTFSMAC_ANYLINUXFS_BIN="$STUB_DIR/anylinuxfs" NTFSMAC_SKIP_MOUNT_VERIFY=0
  for BACKEND_EXIT in 0 1; do
    export BACKEND_EXIT
    : > "$STUB_DIR/backend"
    run /bin/bash -c '
      source "$1"
      load_runtime_alpine_contract() { :; }
      runtime_alpine_resolve_home() { printf "%s" "$HOME"; }
      runtime_alpine_prepare_cache() { :; }
      runtime_alpine_profile_dir() { :; }
      vm_sizing_apply() { :; }
      nfs_mount_release_native() { :; }
      security_reconcile() { :; }
      security_begin_prepared_mount() { :; }
      security_prepare_mount_transport() { "$TRACE_DIR/pfctl"; }
      security_abort_prepared_mount() { "$TRACE_DIR/security-transaction"; }
      security_apply_for_mount() { "$TRACE_DIR/security-transaction"; }
      cmd_mount --bitlocker-credential-stdin disk91s1
    ' _ "$SCRIPT" <<< 'fixture-secret'
    [ "$status" -eq "$BACKEND_EXIT" ]
    [[ "$output" != *fixture-secret* ]]
    [ "$(cat "$STUB_DIR/backend")" = called ]
    [ ! -e "$STUB_DIR/leak" ]
    run grep -rF 'fixture-secret' "$HOME" "$STUB_DIR/backend" "$STUB_DIR/observed"
    [ "$status" -eq 1 ]
  done
  for cmd in sleep mount pfctl security-transaction; do
    grep -qx "$cmd" "$STUB_DIR/observed"
  done
}

@test "a mount without a credential passes no ALFS_PASSPHRASE" {
  run "$SCRIPT" disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ ! -e "$STUB_DIR/backend.digest" ]
}

@test "empty BitLocker recovery key is rejected before invoking anylinuxfs" {
  run "$SCRIPT" --bitlocker-credential-stdin disk2s1 <<< ""
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid or empty BitLocker password or recovery key"* ]] || false
  [ ! -f "$CALL_LOG" ]
}

@test "BitLocker counts UTF-8 bytes: reject 86 Chinese characters, accept 256 bytes" {
  local key
  key="$(printf '中%.0s' {1..85})"
  LC_ALL=en_US.UTF-8 run "$SCRIPT" --bitlocker-credential-stdin disk91s1 <<< "${key}中"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid or empty BitLocker"* ]]
  [ ! -e "$CALL_LOG" ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]
  LC_ALL=en_US.UTF-8 run "$SCRIPT" --bitlocker-credential-stdin disk91s1 <<< "${key}x"
  [ "$status" -eq 0 ]
  builtin printf '%s' "${key}x" | /usr/bin/shasum -a 256 | cmp - "$STUB_DIR/backend.digest"
}

@test "BitLocker rejects a second line, even empty or unterminated" {
  local input
  for input in 'key\nsecond\n' 'key\n\n' 'key\nx'; do
    run "$SCRIPT" --bitlocker-credential-stdin disk91s1 < <(printf '%b' "$input")
    [ "$status" -ne 0 ]
    [[ "$output" == *"invalid or empty BitLocker"* ]]
  done
  [ ! -e "$CALL_LOG" ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]
}

@test "BitLocker rejects embedded CR and NUL including NUL after the final LF" {
  local input
  for input in 'a\rb' 'a\0b\n' 'key\n\0'; do
    run "$SCRIPT" --bitlocker-credential-stdin disk91s1 < <(printf '%b' "$input")
    [ "$status" -ne 0 ]
    [[ "$output" == *"invalid or empty BitLocker"* ]]
  done
  [ ! -e "$CALL_LOG" ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]
}

@test "mount clears every inherited ALFS_PASSPHRASE variable on entry" {
  export ALFS_PASSPHRASE=old ALFS_PASSPHRASE1=first ALFS_PASSPHRASE2=second ALFS_PASSPHRASE_EXTRA=extra
  run /bin/bash -c 'source "$1"; ! compgen -v ALFS_PASSPHRASE' _ "$SCRIPT"
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "mount strips ALFS_PASSPHRASE-HYPHEN and ALFS_PASSPHRASE.foo with and without stdin credentials" {
  export TRACE_DIR="$STUB_DIR" NTFSMAC_ANYLINUXFS_BIN="$STUB_DIR/anylinuxfs"
  # Inspect the actual exec environment, including keys invisible to shell variable checks.
  cat > "$STUB_DIR/anylinuxfs" <<'STUB'
#!/usr/bin/python3
import os, sys
command = os.path.basename(sys.argv[0])
if command == 'anylinuxfs':
    command = sys.argv[1]
if command == 'mount' and os.environ.get('ALFS_PASSPHRASE') == 'stdin-fixture':
    del os.environ['ALFS_PASSPHRASE']
    command = 'mount-stdin'
count = sum(key.startswith('ALFS_PASSPHRASE') for key in os.environ)
with open(os.path.join(os.environ['TRACE_DIR'], 'observed'), 'a') as trace:
    print(command, count, file=trace)
STUB
  cp "$STUB_DIR/anylinuxfs" "$STUB_DIR/diskutil"
  local -a inherited=('ALFS_PASSPHRASE-HYPHEN=secret' 'ALFS_PASSPHRASE.foo=secret' 'ALFS_PASSPHRASE_EXTRA=old')
  local mode
  for mode in mount mount-stdin; do
    : > "$STUB_DIR/observed"
    if [[ "$mode" == mount ]]; then
      run /usr/bin/env "${inherited[@]}" "$SCRIPT" disk91s1 </dev/null
    else
      run /usr/bin/env "${inherited[@]}" "$SCRIPT" --bitlocker-credential-stdin disk91s1 <<< 'stdin-fixture'
    fi
    [ "$status" -eq 0 ]
    [[ "$output" != *stdin-fixture* && "$output" != *secret* ]]
    grep -qx "$mode 0" "$STUB_DIR/observed"
    grep -qx 'diskutil 0' "$STUB_DIR/observed"
    run grep -v ' 0$' "$STUB_DIR/observed"
    [ "$status" -eq 1 ]
  done
}

@test "mount fails closed if an inherited passphrase survives re-exec" {
  run /usr/bin/env NTFSMAC_MOUNT_ENV_REEXEC=1 'ALFS_PASSPHRASE-HYPHEN=secret' "$SCRIPT" disk91s1 </dev/null
  [ "$status" -eq 1 ]
  [ "$output" = 'mount: unable to clear inherited BitLocker credentials' ]
  [ ! -e "$CALL_LOG" ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]
}

@test "explicit GUI NTFS driver probes encryption exactly once and skips the full list" {
  run "$SCRIPT" --fs-driver ntfs-3g --credential-required-error disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ "$(grep '^list' "$CALL_LOG")" = 'list --microsoft' ]
  grep -q '^mount /dev/disk2s1 ' "$CALL_LOG"
}

@test "noninteractive driver and permission overrides need no filesystem probe" {
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  run "$SCRIPT" --ignore-permissions disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  run grep '^list' "$CALL_LOG"
  [ "$status" -eq 1 ]
}

@test "GUI mode fails closed when the encryption probe fails" {
  cat > "$STUB_DIR/anylinuxfs" <<'STUB'
#!/bin/bash
exit 1
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  run "$SCRIPT" --credential-required-error disk4s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"BITLOCKER_PROBE_FAILED"* ]]
}

@test "GUI mode returns a credential-required result instead of blocking on BitLocker prompt" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo '   1:                  BitLocker Encrypted                3.0 TB     disk4s1'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
if [[ -n "\${ALFS_PASSPHRASE+x}" ]]; then
  [[ \$1 == mount ]] || exit 11
  IFS= read -r -n 1 byte && exit 12
  observed=\$ALFS_PASSPHRASE
  unset ALFS_PASSPHRASE
  builtin printf '%s' "\$observed" | /usr/bin/shasum -a 256 >> "$STUB_DIR/backend.digest"
fi
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  run "$SCRIPT" --credential-required-error disk4s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"BITLOCKER_CREDENTIAL_REQUIRED"* ]] || false
  [ ! -f "$CALL_LOG" ]
}

@test "GUI mode returns a credential-required result for whole-disk BitLocker drive (disk4 on row 0)" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo '   0:                  BitLocker                        *16.1 GB    disk4'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  run "$SCRIPT" --credential-required-error disk4
  [ "$status" -ne 0 ]
  [[ "$output" == *"BITLOCKER_CREDENTIAL_REQUIRED"* ]] || false
  [ ! -f "$CALL_LOG" ]
}

@test "GUI mode returns a credential-required result for whole-disk BitLocker drive with touching asterisk (disk4 on row 0)" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo '   0:                  BitLocker SECUREDRIVE USB ...*16.1 GB    disk4'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  run "$SCRIPT" --credential-required-error disk4
  [ "$status" -ne 0 ]
  [[ "$output" == *"BITLOCKER_CREDENTIAL_REQUIRED"* ]] || false
  [ ! -f "$CALL_LOG" ]
}

@test "BitLocker recovery key works with whole-disk device (disk4)" {
  local recovery_key="111111-222222-333333-444444-555555-666666-777777-888888"
  run "$SCRIPT" --bitlocker-credential-stdin disk4 <<< "$recovery_key"
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"mount /dev/disk4"* ]] || false
  [[ "$output" != *"--key-file"* ]] || false
  builtin printf '%s' "$recovery_key" | /usr/bin/shasum -a 256 | cmp - "$STUB_DIR/backend.digest"
}

@test "interactive CLI prompt captures BitLocker credential when stdin is a terminal" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo '   1:                  BitLocker Encrypted                3.0 TB     disk4s1'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
if [[ -n "\${ALFS_PASSPHRASE+x}" ]]; then
  [[ \$1 == mount ]] || exit 11
  IFS= read -r -n 1 byte && exit 12
  observed=\$ALFS_PASSPHRASE
  unset ALFS_PASSPHRASE
  builtin printf '%s' "\$observed" | /usr/bin/shasum -a 256 >> "$STUB_DIR/backend.digest"
fi
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  python3 -c "
import pty, os, subprocess
master, slave = pty.openpty()
proc = subprocess.Popen(['$SCRIPT', 'disk4s1'], stdin=slave, stdout=slave, stderr=slave)
os.close(slave)
buf = b''
import select
while b'Enter BitLocker' not in buf:
    # Fail, never hang, if the prompt doesn't come (the script exited or is stuck).
    if not select.select([master], [], [], 30)[0]:
        raise SystemExit('no BitLocker prompt within 30s: ' + buf.decode(errors='replace'))
    try:
        chunk = os.read(master, 1024)
    except OSError:
        chunk = b''
    if not chunk:
        raise SystemExit('script exited before the BitLocker prompt: ' + buf.decode(errors='replace'))
    buf += chunk
os.write(master, b'test-interactive-key\n')
# Keep reading until the script exits: a pty nobody reads fills up and blocks the writer.
while True:
    try:
        if not os.read(master, 1024):
            break
    except OSError:
        break
proc.wait(timeout=30)
os.close(master)
"
  run cat "$CALL_LOG"
  [[ "$output" != *"--key-file"* ]] || false
  [[ "$output" != *"test-interactive-key"* ]] || false
  builtin printf '%s' 'test-interactive-key' | /usr/bin/shasum -a 256 | cmp - "$STUB_DIR/backend.digest"
}



# Throughput tuning (PLAN.md L8 owner-override, default-on): rsize/wsize/readahead are
# always appended to --nfs-options — not opt-in. Near-zero risk (transfer-unit size +
# read-ahead; kernel auto-negotiates down; no integrity path), documented as the explicit
# L8 override in README + docs/dev/PLAN.md. See throughput-tuning.tdd.md.
@test "always appends rsize/wsize/readahead tuning (default mount)" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"rsize=1048576"* ]] || false
  [[ "$output" == *"wsize=1048576"* ]] || false
  [[ "$output" == *"readahead=16"* ]] || false
  # rsize == wsize: macOS mount_nfs warns on a high wsize/rsize ratio ("unexpected readahead
  # RPCs"); keep them equal.
  [[ "$output" == *"rsize=1048576,wsize=1048576"* ]]
}

@test "tuning is present alongside --read-only (soft,ro,...,rsize=...)" {
  run "$SCRIPT" --read-only disk2s1
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"--nfs-options soft,ro,"* ]] || false
  [[ "$output" == *"rsize=1048576"* ]] || false
  [[ "$output" == *"wsize=1048576"* ]] || false
  [[ "$output" == *"readahead=16"* ]]
}

stub_mount_table() {
  unset NTFSMAC_SKIP_MOUNT_VERIFY
  cat > "$STUB_DIR/mount" <<'STUB'
#!/bin/bash
if [[ "$*" == '-t nfs' ]]; then
  echo 'disk2s1.local:/mnt/Test on /Volumes/Test (nfs, soft)'
  exit 0
fi
printf '%s\n' "$MOUNT_TABLE"
exit "${MOUNT_STATUS:-0}"
STUB
  chmod +x "$STUB_DIR/mount"
}

@test "native release skips an absent partition including a longer device with the same prefix" {
  stub_mount_table
  export MOUNT_TABLE=$'/dev/disk1s1 on / (apfs)\n/dev/disk2s10 on /Volumes/Other (ntfs)\n/dev/disk2s1 elsewhere'
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]
  grep -q '^mount /dev/disk2s1 ' "$CALL_LOG"
}

@test "native release unmounts an exact device and retries a dissent with verification enabled" {
  stub_mount_table
  export MOUNT_TABLE=$'/dev/disk2s10 on /Volumes/Other (ntfs)\n/dev/disk2s1 on /Volumes/My Disk (ntfs)'
  export NTFSMAC_NATIVE_RELEASE_POLL=0 NTFSMAC_NATIVE_RELEASE_TRIES=2
  cat > "$STUB_DIR/diskutil" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/diskutil.calls"
if [[ ! -e "$STUB_DIR/retried" ]]; then
  touch "$STUB_DIR/retried"
  echo 'dissented by PID 532 (/usr/bin/scand)'
  exit 1
fi
STUB
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [[ "$output" == *'held by scand'* ]]
  [ "$(cat "$STUB_DIR/diskutil.calls")" = $'unmount /dev/disk2s1\nunmount /dev/disk2s1' ]
}

@test "native release falls back to diskutil for whitespace-only mount output" {
  stub_mount_table
  export MOUNT_TABLE=$'  \t\n  ' MOUNT_STATUS=0
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ "$(cat "$STUB_DIR/diskutil.calls")" = 'unmount /dev/disk2s1' ]
}

@test "native release falls back to diskutil for unparseable mount output" {
  stub_mount_table
  local bad_table
  for bad_table in \
    $'mount: unexpected output\n/dev/disk1s1 on' \
    'mount: on hold' \
    'mount: on /Volumes/Test (busy)' \
    'error on /dev/disk2s1 (EACCES)' \
    'error on /dev/disk42s1 (busy)' \
    'operation failed on /Volumes/Test (denied)' \
    'mount failed on /dev/disk42s1 (error)' \
    'error on /Volumes/Test (apfs)' \
    '/dev/disk1s1 on /Volumes/Test (busy)' \
    'operation on disk failed'; do
    rm -f "$STUB_DIR/diskutil.calls"
    export MOUNT_TABLE="$bad_table" MOUNT_STATUS=0
    run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
    [ "$status" -eq 0 ]
    [ "$(cat "$STUB_DIR/diskutil.calls")" = 'unmount /dev/disk2s1' ]
  done
}

@test "native release recognizes non-device sources and parenthesized volume names" {
  stub_mount_table
  export MOUNT_TABLE=$'devfs on /dev (devfs, local, nobrowse)\nmap auto_home on /System/Volumes/Data/home (autofs, automounted)' MOUNT_STATUS=0
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ ! -e "$STUB_DIR/diskutil.calls" ]

  export MOUNT_TABLE=$'/dev/disk1s1 on / (apfs, sealed)\n/dev/disk2s1 on /Volumes/My Disk (1) (ntfs, local)' MOUNT_STATUS=0
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ "$(cat "$STUB_DIR/diskutil.calls")" = 'unmount /dev/disk2s1' ]
}

@test "native release falls back to diskutil for empty or failed mount output" {
  stub_mount_table
  export MOUNT_TABLE='' MOUNT_STATUS=0
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ "$(cat "$STUB_DIR/diskutil.calls")" = 'unmount /dev/disk2s1' ]
  rm "$STUB_DIR/diskutil.calls"
  export MOUNT_TABLE='/dev/disk1s1 on / (apfs)' MOUNT_STATUS=1
  run "$SCRIPT" --fs-driver ntfs-3g disk2s1 < /dev/null
  [ "$status" -eq 0 ]
  [ "$(cat "$STUB_DIR/diskutil.calls")" = 'unmount /dev/disk2s1' ]
}

@test "auto-ejects the partition from macOS before mounting (diskutil unmount, not eject)" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [ -f "$STUB_DIR/diskutil.calls" ]
  run cat "$STUB_DIR/diskutil.calls"
  [[ "$output" == "unmount /dev/disk2s1" ]]
}

@test "a diskutil unmount failure (wasn't mounted by macOS) doesn't block the real mount" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [ -f "$CALL_LOG" ]
}

@test "waits while another app holds macOS's own mount, then mounts once it lets go" {
  cat > "$STUB_DIR/diskutil" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/diskutil.calls"
n=\$(wc -l < "$STUB_DIR/diskutil.calls")
if (( n < 3 )); then
  echo "Volume Data on disk2s1 failed to unmount: dissented by PID 532 (/Applications/Example Scanner.app/Contents/MacOS/scand)"
  exit 1
fi
echo "Volume Data on disk2s1 unmounted"
exit 0
STUB
  chmod +x "$STUB_DIR/diskutil"
  export NTFSMAC_NATIVE_RELEASE_POLL=0
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" == *"held by scand"* ]] || false
  [ "$(wc -l < "$STUB_DIR/diskutil.calls" | tr -d ' ')" -eq 3 ]
  [ -f "$CALL_LOG" ]
}

@test "an app that never lets go of macOS's mount fails clearly, before anylinuxfs runs" {
  cat > "$STUB_DIR/diskutil" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/diskutil.calls"
echo "Volume Data on disk2s1 failed to unmount: dissented by PID 532 (/Applications/Example Scanner.app/Contents/MacOS/scand)"
exit 1
STUB
  chmod +x "$STUB_DIR/diskutil"
  export NTFSMAC_NATIVE_RELEASE_POLL=0 NTFSMAC_NATIVE_RELEASE_TRIES=4
  run "$SCRIPT" disk2s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"scand"* ]] || false
  [[ "$output" == *"read-only"* ]] || false
  [ "$(wc -l < "$STUB_DIR/diskutil.calls" | tr -d ' ')" -eq 4 ]
  ! grep -q '^mount ' "$CALL_LOG" 2>/dev/null
}

@test "no device given: lists compatible drives and mounts the chosen one" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo "   1:                        ntfs MyDrive                  100.0 GB   disk2s1"
  echo "   2:                        ext4 OtherDrive                32.0 GB   disk3s2"
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" <<< "2"
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"/dev/disk3s2"* ]]
}

@test "no device given, no compatible drives: clear message, no anylinuxfs mount call" {
  run "$SCRIPT"
  [ "$status" -ne 0 ]
  [[ "$output" == *"no compatible drives found"* ]]
  # CALL_LOG may contain the picker's own "list --microsoft" probe; it must never contain
  # an actual "mount" invocation.
  [[ "$(cat "$CALL_LOG" 2>/dev/null)" != *"mount"* ]]
}

@test "no device given, empty input at the prompt: cancels without mounting" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  echo "   1:                        ntfs MyDrive                  100.0 GB   disk2s1"
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" <<< ""
  [ "$status" -ne 0 ]
  [[ "$output" == *"cancelled"* ]]
  [ ! -f "$CALL_LOG" ]
}

@test "first run: prints a one-time-setup notice when no Alpine cache exists" {
  rm -rf "$HOME/.anylinuxfs"
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" == *"first run"* ]]
}

@test "legacy cache: prints the side-by-side migration notice rather than a first-run notice" {
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" != *"first run"* ]]
  [[ "$output" == *"guest runtime is missing"* ]]
  [[ "$output" == *"one-time, ~1-2 min"* ]]
}

@test "treats a false 'success' as failure when anylinuxfs exits 0 but no NFS mount actually exists" {
  unset NTFSMAC_SKIP_MOUNT_VERIFY
  cat > "$STUB_DIR/mount" <<'STUB'
#!/bin/bash
exit 0
STUB
  chmod +x "$STUB_DIR/mount"
  run "$SCRIPT" disk2s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no NFS mount is present"* ]]
}

@test "real success: anylinuxfs exits 0 and an NFS mount is actually present" {
  unset NTFSMAC_SKIP_MOUNT_VERIFY
  cat > "$STUB_DIR/mount" <<'STUB'
#!/bin/bash
echo "192.168.127.2:/export/a on /Volumes/MyDrive (nfs, nodev, nosuid)"
STUB
  chmod +x "$STUB_DIR/mount"
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" == *"mounted"* ]]
}

@test "a wedged anylinuxfs mount gets killed and reported instead of hanging forever" {
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
sleep 30
STUB
  chmod +x "$STUB_DIR/anylinuxfs"
  export NTFSMAC_MOUNT_TIMEOUT=1
  run "$SCRIPT" disk2s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no response after 1s"* ]]
}

@test "a VPN-captured vmnet endpoint is repaired before the backend NFS readiness check" {
  export NTFSMAC_SECURITY_BRIDGE_CANDIDATES_FILE="$STUB_DIR/bridge-candidates"
  export NTFSMAC_PFCTL_BIN="$STUB_DIR/pfctl"
  export NTFSMAC_ROUTE_BIN="$STUB_DIR/route"
  export NTFSMAC_DEFAULT_INTERFACE_OVERRIDE="utun4"
  export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE="172.27.1.2"
  export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE="bridge100"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk2s1 on /Volumes/Test (ntfs-3g, soft, mounted by test) VM[cpus: 1, ram: 512 MiB]"
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk2s1.local:/mnt/Test on /Volumes/Test (nfs, soft)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="/Volumes/Test from disk2s1.local:/mnt/Test
  -- Current mount parameters:
     NFS parameters: vers=3,tcp,soft,port=2049,mountport=32767"
  export PFCTL_LOG="$STUB_DIR/pfctl.calls"

  cat > "$NTFSMAC_PFCTL_BIN" <<STUB
#!/bin/bash
printf '%s\n' "\$*" >> "$PFCTL_LOG"
if [[ "\$*" == "-sr" ]]; then
  echo 'anchor "com.apple/*" all'
elif [[ "\$*" == "-E" ]]; then
  echo 'Token : A1B2C3D4'
elif [[ "\$1" == "-a" && "\$3" == "-f" ]]; then
  touch "$STUB_DIR/pf-loaded"
elif [[ "\$1" == "-a" && "\$3" == "-sr" ]]; then
  echo 'pass out quick label ntfsgo-disk2s1-nfs'
  echo 'block drop quick label ntfsgo-disk2s1-egress-block'
  echo 'block drop quick label ntfsgo-disk2s1-ingress-block'
fi
exit 0
STUB
  cat > "$NTFSMAC_ROUTE_BIN" <<STUB
#!/bin/bash
printf '%s\n' "\$*" >> "$STUB_DIR/route.calls"
if [[ "\$1 \$2 \$3" == "-n get 172.27.1.2" ]]; then
  [[ -f "$STUB_DIR/route-added" ]] && echo 'interface: bridge100' || echo 'interface: utun4'
elif [[ "\$1 \$2" == "-n get" && "\$3" == "default" ]]; then
  echo 'interface: utun4'
elif [[ "\$1 \$2" == "add -host" ]]; then
  touch "$STUB_DIR/route-added"
fi
exit 0
STUB
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
if [[ "\$1" == "mount" ]]; then
  printf 'bridge100|172.27.1.2|172.27.1.0/30\n' > "$NTFSMAC_SECURITY_BRIDGE_CANDIDATES_FILE"
  for _ in {1..100}; do
    if [[ -f "$STUB_DIR/pf-loaded" && -f "$STUB_DIR/route-added" ]]; then
      echo '/dev/disk2s1 was mounted as /Volumes/Test'
      exit 0
    fi
    sleep 0.02
  done
  echo 'backend reached NFS check before transport preparation' >&2
  exit 55
fi
exit 0
STUB
  chmod +x "$NTFSMAC_PFCTL_BIN" "$NTFSMAC_ROUTE_BIN" "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" --fs-driver ntfs-3g disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" == *"security_prepare=enforced reason=PREMOUNT_TRANSPORT_MEASURED"* ]]
  [[ "$output" == *"security_overall=enforced reason=SECURITY_ENFORCED"* ]]
  run cat "$STUB_DIR/route.calls"
  [[ "$output" == *"add -host 172.27.1.2 -interface bridge100"* ]]
  [[ "$output" != *"delete default"* ]]
  run grep -c '^-E$' "$PFCTL_LOG"
  [ "$output" -eq 1 ]
  run grep -F 'route_owned=1' "$NTFSMAC_SECURITY_STATE_DIR/disk2s1.state"
  [ "$status" -eq 0 ]
}

@test "auto-passes --ignore-permissions for an ext drive on the direct path (probed fstype)" {
  # mount.sh probes fs_type_for_device when no --fs-driver is given; an ext drive needs
  # --ignore-permissions so the NFS export gets all_squash and the macOS user can write past
  # ext's Unix ownership. The probe reuses list_mountable_drives, so the stub must answer `list`.
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  printf '%s\n' '   1:                       Linux Filesystem MyVol        31.5 GB    disk4s1'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" disk4s1
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"--ignore-permissions"* ]]
}

@test "does not pass --ignore-permissions for an NTFS drive on the direct path" {
  # NTFS must NOT get all_squash — ntfs-3g already remaps uid/gid, and the user instruction is
  # "do not change on the NTFS part". A probed ntfs fstype leaves --ignore-permissions off.
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  printf '%s\n' '   1:       Microsoft Basic Data MyDrive                100.0 GB   disk2s1'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" != *"--ignore-permissions"* ]]
}

@test "explicit --ignore-permissions flag is forwarded to anylinuxfs and skips the probe" {
  # The GUI helper passes --ignore-permissions for ext (its signal that the drive is ext-family,
  # avoiding a second `anylinuxfs list` probe). mount.sh must forward it as-is.
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" --ignore-permissions disk4s1
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"--ignore-permissions"* ]]
}

@test "picker-chosen ext drive gets --ignore-permissions (no extra probe)" {
  # Picker already has the fstype column from list_mountable_drives, so it does not re-probe;
  # it threads the fstype straight into the --ignore-permissions decision.
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "list" ]]; then
  printf '%s\n' \
    '   1:                        ntfs WinVol                      100.0 GB   disk2s1' \
    '   2:                       ext4 LinuxVol                      50.0 GB   disk3s2'
  exit 0
fi
echo "\$@" >> "$CALL_LOG"
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" <<< "2"
  [ "$status" -eq 0 ]
  run cat "$CALL_LOG"
  [[ "$output" == *"/dev/disk3s2"* ]]
  [[ "$output" == *"--ignore-permissions"* ]]
}

@test "self-elevates via sudo when not root, instead of erroring or hitting anylinuxfs's cryptic probe error" {
  cat > "$STUB_DIR/sudo" <<STUB
#!/bin/bash
echo "\$@" >> "$STUB_DIR/sudo.calls"
exit 0
STUB
  chmod +x "$STUB_DIR/sudo"

  unset NTFSMAC_SKIP_ROOT_CHECK
  run "$SCRIPT" disk2s1
  [ "$status" -eq 0 ]
  [ -f "$STUB_DIR/sudo.calls" ]
  run cat "$STUB_DIR/sudo.calls"
  [[ "$output" == *"mount.sh"* ]]
  [[ "$output" == *"disk2s1"* ]]
  [ ! -f "$CALL_LOG" ]
}

@test "mount fails with clear fatal error when Alpine runtime metadata is missing" {
  local isolated_cli="$STUB_DIR/isolated-cli"
  mkdir -p "$isolated_cli/commands" "$isolated_cli/lib"
  cp "$REPO_ROOT/cli/commands/mount.sh" "$isolated_cli/commands/"
  cp "$REPO_ROOT/cli/lib/validate-device.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/nfs-mount.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/run-with-progress.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/resolve-vendor-bin.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/list-drives.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/mount-table.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/interactive-select.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/security-transaction.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/pf-teardown.sh" "$isolated_cli/lib/"
  cp "$REPO_ROOT/cli/lib/runtime-alpine.sh" "$isolated_cli/lib/"
  # Deliberately do NOT copy lock.sh or sources.lock
  chmod +x "$isolated_cli/commands/mount.sh"

  run "$isolated_cli/commands/mount.sh" disk2s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"FATAL"* ]]
  [[ "$output" == *"pinned Alpine runtime metadata is missing"* ]]
  [[ "$output" == *"lock.sh"* ]]
}

@test "mount with --preserve-private-relay skips pfctl -E but preserves exact VPN-bypass route" {
  export NTFSMAC_SECURITY_BRIDGE_CANDIDATES_FILE="$STUB_DIR/bridge-candidates"
  export NTFSMAC_PFCTL_BIN="$STUB_DIR/pfctl"
  export NTFSMAC_ROUTE_BIN="$STUB_DIR/route"
  export NTFSMAC_DEFAULT_INTERFACE_OVERRIDE="utun4"
  export NTFSMAC_SECURITY_RESOLVED_IP_OVERRIDE="172.27.1.2"
  export NTFSMAC_SECURITY_BRIDGE_INTERFACE_OVERRIDE="bridge100"
  export NTFSMAC_SECURITY_STATUS_OUTPUT="/dev/disk2s1 on /Volumes/Test (ntfs-3g, soft, mounted by test) VM[cpus: 1, ram: 512 MiB]"
  export NTFSMAC_SECURITY_MOUNT_OUTPUT="disk2s1.local:/mnt/Test on /Volumes/Test (nfs, soft)"
  export NTFSMAC_SECURITY_NFSSTAT_OUTPUT="/Volumes/Test from disk2s1.local:/mnt/Test
  -- Current mount parameters:
     NFS parameters: vers=3,tcp,soft,port=2049,mountport=32767"
  export PFCTL_LOG="$STUB_DIR/pfctl.calls"

  cat > "$NTFSMAC_PFCTL_BIN" <<STUB
#!/bin/bash
printf '%s\n' "\$*" >> "$PFCTL_LOG"
exit 0
STUB
  cat > "$NTFSMAC_ROUTE_BIN" <<STUB
#!/bin/bash
printf '%s\n' "\$*" >> "$STUB_DIR/route.calls"
if [[ "\$1 \$2 \$3" == "-n get 172.27.1.2" ]]; then
  [[ -f "$STUB_DIR/route-added" ]] && echo 'interface: bridge100' || echo 'interface: utun4'
elif [[ "\$1 \$2" == "-n get" && "\$3" == "default" ]]; then
  echo 'interface: utun4'
elif [[ "\$1 \$2" == "add -host" ]]; then
  touch "$STUB_DIR/route-added"
fi
exit 0
STUB
  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
echo "\$@" >> "$CALL_LOG"
if [[ "\$1" == "mount" ]]; then
  printf 'bridge100|172.27.1.2|172.27.1.0/30\n' > "$NTFSMAC_SECURITY_BRIDGE_CANDIDATES_FILE"
  for _ in {1..100}; do
    if [[ -f "$STUB_DIR/route-added" ]]; then
      echo '/dev/disk2s1 was mounted as /Volumes/Test'
      exit 0
    fi
    sleep 0.02
  done
  echo 'backend reached NFS check before transport preparation' >&2
  exit 55
fi
exit 0
STUB
  chmod +x "$NTFSMAC_PFCTL_BIN" "$NTFSMAC_ROUTE_BIN" "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" --preserve-private-relay --fs-driver ntfs-3g disk2s1
  [ "$status" -eq 0 ]
  [[ "$output" == *"security_prepare=enforced reason=PREMOUNT_TRANSPORT_MEASURED"* ]]
  [[ "$output" == *"security_pf_policy=notRequired reason=PF_PRESERVED_PRIVATE_RELAY"* ]]
  [[ "$output" == *"security_overall=notEnforced reason=SECURITY_INCOMPLETE"* ]]
  grep -Fxq 'overall=notEnforced' "$NTFSMAC_SECURITY_STATE_DIR/disk2s1.state"
  run cat "$STUB_DIR/route.calls"
  [[ "$output" == *"add -host 172.27.1.2 -interface bridge100"* ]]
  [ ! -f "$PFCTL_LOG" ]
  run grep -F 'route_owned=1' "$NTFSMAC_SECURITY_STATE_DIR/disk2s1.state"
  [ "$status" -eq 0 ]
  run grep -F 'pf_token=' "$NTFSMAC_SECURITY_STATE_DIR/disk2s1.state"
  [ "$output" = "pf_token=" ]
}

@test "mount retries and succeeds when anylinuxfs encounters initial lock contention" {
  export NTFSMAC_SKIP_MOUNT_VERIFY="1"
  local attempts_file="$STUB_DIR/mount_attempts"
  echo "0" > "$attempts_file"

  cat > "$STUB_DIR/anylinuxfs" <<STUB
#!/bin/bash
if [[ "\$1" == "mount" ]]; then
  count=\$(cat "$attempts_file")
  count=\$((count + 1))
  echo "\$count" > "$attempts_file"
  if [[ "\$count" -eq 1 ]]; then
    echo "Error: another instance is already running" >&2
    exit 1
  fi
  echo '/dev/disk2s1 was mounted as /Volumes/Test'
  exit 0
fi
exit 0
STUB
  chmod +x "$STUB_DIR/anylinuxfs"

  run "$SCRIPT" --fs-driver ntfs-3g disk2s1
  [ "$status" -eq 0 ]
  run cat "$attempts_file"
  [ "$output" -eq 2 ]
}
