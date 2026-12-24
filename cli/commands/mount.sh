#!/bin/bash
# cli/commands/mount.sh — 2-mount + 2-fs-driver-flag (PLAN.md §6, L1, L3, L6).
set -u
# Neither tracing nor inherited export attributes may copy a key into logs or sibling processes.
set +x +a
mount_env_error() {
  echo 'mount: unable to clear inherited BitLocker credentials' >&2
  exit 1
}

# Bash 3.2 can enumerate non-identifiers but cannot unset them.
for key_name in "${!ALFS_PASSPHRASE@}"; do
  [[ "$key_name" == *[!a-zA-Z0-9_]* ]] || unset "$key_name"
done
unset key_name recovery_key entered_key credential

# Read only the NUL-delimited environment, never credential stdin. The final
# empty record proves env succeeded. Pass only names, never values, to env -u.
mount_env_checked=0
mount_env_args=()
while IFS= LC_ALL=C read -r -d '' mount_env_entry; do
  case "$mount_env_entry" in
    ALFS_PASSPHRASE*=*) mount_env_args+=(-u "${mount_env_entry%%=*}") ;;
    '') mount_env_checked=1 ;;
  esac
done < <(/usr/bin/env -0 2>/dev/null && printf '\0')
[[ "$mount_env_checked" == 1 ]] || mount_env_error
if (( ${#mount_env_args[@]} )); then
  [[ "${BASH_SOURCE[0]}" == "$0" && -z "${NTFSMAC_MOUNT_ENV_REEXEC:-}" ]] || mount_env_error
  export NTFSMAC_MOUNT_ENV_REEXEC=1
  shopt -s execfail
  exec /usr/bin/env "${mount_env_args[@]}" /bin/bash -- "$0" "$@"
  mount_env_error
fi
unset mount_env_entry mount_env_checked mount_env_args NTFSMAC_MOUNT_ENV_REEXEC

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
# Audit F6: as root, refuse to run (or source anything else) from a tree another account can write.
# shellcheck source=../lib/install-tree-check.sh
source "$SCRIPT_DIR/../lib/install-tree-check.sh"
if [[ $EUID -eq 0 ]]; then ntfsmac_assert_tree_not_world_writable "$SCRIPT_DIR" || exit 1; fi
# shellcheck source=../lib/validate-device.sh
source "$SCRIPT_DIR/../lib/validate-device.sh"
# shellcheck source=../lib/nfs-mount.sh
source "$SCRIPT_DIR/../lib/nfs-mount.sh"
# shellcheck source=../lib/list-drives.sh
source "$SCRIPT_DIR/../lib/list-drives.sh"
# shellcheck source=../lib/interactive-select.sh
source "$SCRIPT_DIR/../lib/interactive-select.sh"
# shellcheck source=../lib/security-transaction.sh
source "$SCRIPT_DIR/../lib/security-transaction.sh"

usage() {
  echo "usage: mount.sh [--fs-driver ntfs-3g|ntfs3] [--read-only] [--no-browse] [--ignore-permissions] [--preserve-private-relay] [--bitlocker-credential-stdin] <device> [mount_point]" >&2
}

# Read into the caller's unexported recovery_key. Bound the entire stream to one byte
# beyond 256 bytes plus optional LF. With NUL as the delimiter, read succeeds on
# either NUL or overflow. Only EOF can terminate a valid request, even after a LF.
read_mount_credential() {
  local LC_ALL=C
  if IFS= read -r -d '' -n 258 recovery_key; then return 1; fi
  recovery_key="${recovery_key%$'\n'}"
  [[ -n "$recovery_key" && ${#recovery_key} -le 256 && "$recovery_key" != *$'\n'* && "$recovery_key" != *$'\r'* ]]
}

# Scope the key and signal trap to one mount. Only _run_bitlocker_backend sets
# ALFS_PASSPHRASE at exec time. --key-file would copy a file into the guest.
run_mount_with_stdin_credential() (
  local device="$1" fs_driver="${2:-}" mount_point="${3:-}" read_only="${4:-}" ignore_perms="${5:-}" no_browse="${6:-}"
  local recovery_key=""
  if ! read_mount_credential; then
    echo "mount: invalid or empty BitLocker password or recovery key" >&2
    return 1
  fi
  trap 'exit 130' HUP INT TERM
  run_anylinuxfs_mount "$device" "$fs_driver" "$mount_point" "$read_only" "$ignore_perms" "$recovery_key" "$no_browse"
  local result=$?
  unset recovery_key
  return "$result"
)

cmd_mount() {
  # Real, upstream-documented requirement (vendor/src/anylinuxfs/docs/important-notes.md
  # "Permissions"): anylinuxfs needs raw /dev/disk* access, which macOS refuses without root
  # (it drops back to the invoking user once the disk is open — this isn't a permanent
  # privilege escalation). Self-elevates via sudo (prompts for the password interactively)
  # instead of just erroring and making the user retype the whole command — same one-time
  # auth UX as install.sh's own sudo path for the GUI helper removal. `exec` replaces this
  # process outright, so mount.sh's own exit status becomes whatever the re-run (as root)
  # produces; sudo's own prompt/failure handling covers a wrong password or a Ctrl-C.
  # Transparent to the GUI: its privileged helper already runs as root, so this never fires.
  if [[ $EUID -ne 0 && "${NTFSMAC_SKIP_ROOT_CHECK:-}" != "1" ]]; then
    # `-k` with a command: ignore any cached sudo timestamp and don't create one (T12c), so
    # every privileged ntfsgo command prompts and the terminal keeps no 5-minute sudo window.
    exec sudo -k "$0" "$@"
  fi

  # Recover only stale protection records before allocating another session. An unavailable
  # runtime status source is fail-closed: reconciliation preserves all existing anchors/routes.
  security_reconcile </dev/null >/dev/null || true

  local fs_driver="" device="" mount_point="" read_only="" no_browse="" ignore_perms="" recovery_key_stdin="" credential_required_error=""
  local -a positional=()

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --fs-driver)
        [[ $# -ge 2 ]] || { echo "mount: --fs-driver requires a value" >&2; return 1; }
        fs_driver="$2"
        shift 2
        ;;
      --fs-driver=*)
        fs_driver="${1#*=}"
        shift
        ;;
      --no-browse)
        no_browse="1"
        shift
        ;;
      --read-only)
        read_only="1"
        shift
        ;;
      # ext drives need all_squash on the NFS export so the macOS user can write past ext's
      # Unix ownership (see nfs-mount.sh). The GUI helper passes this for ext as its signal
      # that the drive is ext-family — and to skip the fstype probe below. A CLI user can also
      # set it explicitly for an ext drive the probe missed (e.g. a wedged `anylinuxfs list`).
      --ignore-permissions)
        ignore_perms="1"
        shift
        ;;
      --preserve-private-relay)
        export NTFSMAC_PRESERVE_PRIVATE_RELAY="1"
        shift
        ;;
      # Only the selected backend receives the key in its private environment.
      --bitlocker-credential-stdin|--recovery-key-stdin)
        recovery_key_stdin="1"
        shift
        ;;
      # GUI helper mode: never let anylinuxfs wait forever on its controlling-terminal prompt.
      --credential-required-error)
        credential_required_error="1"
        shift
        ;;
      --)
        shift
        positional+=("$@")
        break
        ;;
      -*)
        echo "mount: unknown option: $1" >&2
        usage
        return 1
        ;;
      *)
        positional+=("$1")
        shift
        ;;
    esac
  done

  device="${positional[0]:-}"
  mount_point="${positional[1]:-}"

  # No device given: list compatible drives instead of just erroring on missing args.
  local chosen_fstype=""
  if [[ -z "$device" ]]; then
    local -a idents=() fstypes=() menu_lines=()
    local ident label size fstype rest
    local drives_tmp
    drives_tmp="$(mktemp)" || return 1
    trap 'rm -f -- "$drives_tmp"' INT TERM
    # Real exit status, not process substitution: list_mountable_drives() returns 1 (with its
    # own clear "no response" message already printed) on a backend timeout — that must short-
    # circuit here, not fall through to the generic "no compatible drives found" below, which
    # would misreport a wedged backend as an empty drive list.
    if ! list_mountable_drives > "$drives_tmp"; then
      rm -f "$drives_tmp"
      trap - INT TERM
      return 1
    fi
    # Split on tab manually, NOT `IFS=$'\t' read`: tab is a whitespace IFS char, so `read`
    # collapses an empty label field (unlabeled ext drives emit `ident\t\t<size>\t<fstype>`),
    # shifting size→label, fstype→size, fstype="". That made the picker lose fstype, so ext
    # never got --ignore-permissions (no noowners → read-only). Swift's split(separator:) does
    # NOT collapse empty fields — that's why the GUI worked and the CLI didn't. Parameter
    # expansion preserves every field, empty or not. Same fix in list-drives.sh:fs_type_for_device.
    while IFS= read -r line; do
      [[ -z "$line" ]] && continue
      rest="${line#*$'\t'}"; ident="${line%%$'\t'*}"
      label="${rest%%$'\t'*}"; rest="${rest#*$'\t'}"
      size="${rest%%$'\t'*}"; rest="${rest#*$'\t'}"
      fstype="${rest%%$'\t'*}"
      [[ -n "$ident" ]] || continue
      idents+=("$ident")
      fstypes+=("$fstype")
      menu_lines+=("/dev/$ident  $label  $size  $fstype")
    done < "$drives_tmp"
    rm -f "$drives_tmp"
    trap - INT TERM

    if [[ ${#idents[@]} -eq 0 ]]; then
      echo "mount: no compatible drives found (plug one in, or pass a device explicitly)" >&2
      return 1
    fi

    echo "mount: compatible drives:" >&2
    local i
    for i in "${!menu_lines[@]}"; do
      printf '  %d) %s\n' "$((i + 1))" "${menu_lines[$i]}" >&2
    done

    local choice
    choice="$(prompt_choice "${#idents[@]}")" || { echo "mount: cancelled" >&2; return 1; }
    local idx=$((choice - 1))
    device="${idents[$idx]}"
    chosen_fstype="${fstypes[$idx]}"
  fi

  if [[ -n "$fs_driver" && "$fs_driver" != "ntfs-3g" && "$fs_driver" != "ntfs3" ]]; then
    echo "mount: invalid --fs-driver '$fs_driver' (must be ntfs-3g or ntfs3)" >&2
    return 1
  fi
  # Remember whether --fs-driver was explicitly given before ntfs-3g is cleared to "" below —
  # the auto-detect uses this to skip the fstype probe when the caller already named an NTFS
  # driver (the GUI helper passes --fs-driver for ntfs; only the direct/picker CLI paths with
  # no --fs-driver auto-probe for ext).
  local explicit_driver="$fs_driver"
  # ntfs-3g is the implicit default (L1) — only pass -t to opt into ntfs3.
  [[ "$fs_driver" == "ntfs-3g" ]] && fs_driver=""

  if ! validate_device "$device"; then
    return 1
  fi

  # The unprivileged GUI scan cannot always distinguish BitLocker from the generic GPT
  # "Microsoft Basic Data" type. Re-probe here as root and return a machine-readable result
  # before starting the VM when the GUI supplied no credential.
  if [[ -n "$credential_required_error" && -z "$recovery_key_stdin" && -n "$ANYLINUXFS_BIN" ]]; then
    local probe_output="" probe_tmp=""
    use_product_dirs_for_anylinuxfs || return 1
    probe_tmp="$(mktemp)" || return 1
    trap 'rm -f -- "$probe_tmp"; trap - INT; kill -INT $$' INT
    trap 'rm -f -- "$probe_tmp"; trap - TERM; kill -TERM $$' TERM
    if ! run_with_progress "${NTFSMAC_LIST_TIMEOUT:-20}" 5 "mount: probing encryption" "$probe_tmp" \
      "$ANYLINUXFS_BIN" list --microsoft; then
      rm -f "$probe_tmp"
      trap - INT TERM
      echo "BITLOCKER_PROBE_FAILED: could not safely determine whether $device is encrypted; retry after the current scan finishes" >&2
      return 1
    fi
    probe_output="$(<"$probe_tmp")"
    rm -f "$probe_tmp"
    trap - INT TERM
    if printf '%s\n' "$probe_output" | awk -v dev="$device" '$NF == dev && $0 ~ /BitLocker/ { found=1 } END { exit !found }'; then
      echo "BITLOCKER_CREDENTIAL_REQUIRED: $device requires a password or recovery key" >&2
      return 1
    fi
  fi

  if [[ -n "$recovery_key_stdin" ]]; then
    if run_mount_with_stdin_credential "$device" "$fs_driver" "$mount_point" "$read_only" "$ignore_perms" "$no_browse"; then
      security_apply_for_mount "$device" || \
        echo "security_overall=unknown reason=SECURITY_TRANSACTION_FAILED" >&2
      echo "mount: $device mounted"
      return 0
    fi
    echo "mount: failed to mount $device" >&2
    return 1
  fi

  local detected_fstype="$chosen_fstype"
  # Only ext permission defaults and the interactive BitLocker prompt need the full list.
  if [[ -z "$detected_fstype" && ( ( -z "$ignore_perms" && -z "$explicit_driver" ) ||
                                  ( -z "$credential_required_error" && -t 0 ) ) ]]; then
    detected_fstype="$(fs_type_for_device "$device")"
  fi

  # ext needs --ignore-permissions (all_squash) so the macOS user can write past ext's Unix
  # ownership (see nfs-mount.sh). Only auto-set it when the caller didn't already pass
  # --ignore-permissions AND didn't explicitly name an NTFS driver — the picker already has
  # the fstype in hand (no probe), the direct path probes fs_type_for_device (one `anylinuxfs
  # list`). NTFS is left untouched: "do not change the NTFS part".
  if [[ -z "$ignore_perms" && -z "$explicit_driver" ]]; then
    case "$detected_fstype" in
      ext|ext2|ext3|ext4) ignore_perms="1" ;;
    esac
  fi

  # Interactive terminal: prompt for BitLocker credential if this drive is known or probed to be BitLocker
  if [[ -z "$credential_required_error" && -t 0 ]]; then
    local is_bitlocker=0
    if [[ "$detected_fstype" == "BitLocker" ]]; then
      is_bitlocker=1
    elif [[ -n "$ANYLINUXFS_BIN" ]]; then
      local probe_tmp
      use_product_dirs_for_anylinuxfs || return 1
      probe_tmp="$(mktemp)" || return 1
      trap 'rm -f -- "$probe_tmp"; trap - INT; kill -INT $$' INT
      trap 'rm -f -- "$probe_tmp"; trap - TERM; kill -TERM $$' TERM
      if run_with_progress "${NTFSMAC_LIST_TIMEOUT:-20}" 5 "mount: probing encryption" "$probe_tmp" "$ANYLINUXFS_BIN" list --microsoft 2>/dev/null; then
        if awk -v dev="$device" '$NF == dev && $0 ~ /BitLocker/ { found=1 } END { exit !found }' "$probe_tmp"; then
          is_bitlocker=1
        fi
      fi
      rm -f "$probe_tmp"
      trap - INT TERM
    fi
    if [[ "$is_bitlocker" -eq 1 ]]; then
      local entered_key=""
      read -s -r -p "Enter BitLocker password or recovery key for $device: " entered_key
      echo "" >&2
      if printf '%s\n' "$entered_key" | run_mount_with_stdin_credential "$device" "$fs_driver" "$mount_point" "$read_only" "$ignore_perms" "$no_browse"; then
        unset entered_key
        security_apply_for_mount "$device" || \
          echo "security_overall=unknown reason=SECURITY_TRANSACTION_FAILED" >&2
        echo "mount: $device mounted"
        return 0
      fi
      unset entered_key
      echo "mount: failed to mount $device" >&2
      return 1
    fi
  fi

  if run_anylinuxfs_mount "$device" "$fs_driver" "$mount_point" "$read_only" "$ignore_perms" "" "$no_browse"; then
    # anylinuxfs currently owns private-link creation and the host NFS mount as one operation, so
    # Option A applies/measures protection immediately after the kernel mount but before this
    # wrapper publishes "mounted". A failed proof remains visible and never becomes a green state.
    security_apply_for_mount "$device" || \
      echo "security_overall=unknown reason=SECURITY_TRANSACTION_FAILED" >&2
    echo "mount: $device mounted"
    return 0
  fi
  echo "mount: failed to mount $device" >&2
  return 1
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  cmd_mount "$@"
fi
