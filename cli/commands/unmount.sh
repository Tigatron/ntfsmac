#!/bin/bash
# cli/commands/unmount.sh — 2-unmount (PLAN.md §6).
#
# Safe-unmounts via `anylinuxfs unmount`, which tears down the host NFS mount and the
# microVM session itself (cmd_mount.rs run_unmount — already handles "no longer
# mounted"/"not mounted yet" as non-fatal warnings, not hangs). Never passes
# --wait-for-vm: synchronously waiting for VM process exit risks blocking on a
# wedged/dead VM — PLAN.md's Don't clause ("never block indefinitely on a dead mount").
# Removes only this mount's per-session PF enable token, anchor, and owned route after the
# unmount succeeds. A failed unmount keeps its protection intact.
set -u

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
# Audit F6: as root, refuse to run (or source anything else) from a tree another account can write.
# shellcheck source=../lib/install-tree-check.sh
source "$SCRIPT_DIR/../lib/install-tree-check.sh"
if [[ $EUID -eq 0 ]]; then ntfsmac_assert_tree_not_world_writable "$SCRIPT_DIR" || exit 1; fi
# shellcheck source=../lib/resolve-vendor-bin.sh
source "$SCRIPT_DIR/../lib/resolve-vendor-bin.sh"
# See cli/lib/nfs-mount.sh's identical line for why this isn't a bare "anylinuxfs" PATH lookup.
ANYLINUXFS_BIN="${NTFSMAC_ANYLINUXFS_BIN:-$(resolve_vendor_bin anylinuxfs || true)}"
# shellcheck source=../lib/list-drives.sh
source "$SCRIPT_DIR/../lib/list-drives.sh"
# shellcheck source=../lib/interactive-select.sh
source "$SCRIPT_DIR/../lib/interactive-select.sh"
# shellcheck source=../lib/security-transaction.sh
source "$SCRIPT_DIR/../lib/security-transaction.sh"

usage() {
  echo "usage: unmount.sh <device_or_mount_point>" >&2
}

PICKER_STATUS_SESSIONS=()
PICKER_STATUS_POINTS=()
PICKER_STATUS_HAS_ROWS=0

# Validate a single `anylinuxfs status` snapshot once (enforcing global bijection)
# and cache its parsed session/point arrays for reuse across all candidates.
picker_load_status_snapshot() {
  local status="$1" line
  PICKER_STATUS_SESSIONS=()
  PICKER_STATUS_POINTS=()
  PICKER_STATUS_HAS_ROWS=0

  security_status_validate_bijection "$status" || return 1

  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -n "$line" ]] || continue
    security_parse_mount_status "$line" || continue
    PICKER_STATUS_SESSIONS+=("$SECURITY_STATUS_SESSION")
    PICKER_STATUS_POINTS+=("$SECURITY_STATUS_POINT")
  done <<< "$status"

  if [[ ${#PICKER_STATUS_SESSIONS[@]} -gt 0 ]]; then
    PICKER_STATUS_HAS_ROWS=1
  fi
  return 0
}

# Evaluate one candidate mount against the already-validated cached status snapshot,
# rejecting canonical NFC/NFD or parent/child path overlaps.
# Sets PICKER_MATCH_STATE to "confirmed", "absent", or "ambiguous", along with
# PICKER_MATCH_DEVICE and PICKER_MATCH_POINT when confirmed.
picker_status_match() {
  local source_device="$1" point="$2" raw="$3"
  local idx pt_hits=0 pt_idx="-1" dev_hits=0 dev_idx="-1" found=""
  PICKER_MATCH_STATE="ambiguous"
  PICKER_MATCH_DEVICE=""
  PICKER_MATCH_POINT=""

  if [[ -n "$source_device" ]] && ! security_valid_session "$source_device"; then
    return 0
  fi

  if [[ ${#PICKER_STATUS_SESSIONS[@]} -gt 0 ]]; then
    for idx in "${!PICKER_STATUS_POINTS[@]}"; do
      if [[ "${PICKER_STATUS_POINTS[$idx]}" == "$point" || "${PICKER_STATUS_POINTS[$idx]}" == "$raw" ]]; then
        pt_hits=$((pt_hits + 1))
        pt_idx="$idx"
      elif ntfsmac_paths_overlap "${PICKER_STATUS_POINTS[$idx]}" "$point" \
        || { [[ "$raw" != "$point" ]] && ntfsmac_paths_overlap "${PICKER_STATUS_POINTS[$idx]}" "$raw"; }; then
        # Canonical NFC/NFD mismatch or parent/child overlap with another status row.
        return 0
      fi
      if [[ -n "$source_device" && "${PICKER_STATUS_SESSIONS[$idx]}" == "$source_device" ]]; then
        dev_hits=$((dev_hits + 1))
        dev_idx="$idx"
      fi
    done
  fi

  if [[ "$pt_hits" -gt 1 ]]; then
    return 0
  fi

  if [[ -n "$source_device" ]]; then
    if [[ "$dev_hits" -gt 1 ]]; then
      return 0
    elif [[ "$pt_hits" -eq 1 && "$dev_hits" -eq 0 ]]; then
      return 0
    elif [[ "$dev_hits" -eq 1 && "$pt_hits" -eq 0 ]]; then
      return 0
    elif [[ "$dev_hits" -eq 1 && "$pt_hits" -eq 1 ]]; then
      [[ "$dev_idx" -eq "$pt_idx" ]] || return 0
      found="${PICKER_STATUS_POINTS[$dev_idx]}"
      ntfsmac_is_safe_volumes_path "$found" || return 0
      PICKER_MATCH_STATE="confirmed"
      PICKER_MATCH_DEVICE="$source_device"
      PICKER_MATCH_POINT="$found"
      return 0
    fi
    PICKER_MATCH_STATE="absent"
    return 0
  fi

  if [[ "$pt_hits" -eq 1 ]]; then
    found="${PICKER_STATUS_POINTS[$pt_idx]}"
    ntfsmac_is_safe_volumes_path "$found" || return 0
    PICKER_MATCH_STATE="confirmed"
    PICKER_MATCH_DEVICE="${PICKER_STATUS_SESSIONS[$pt_idx]}"
    PICKER_MATCH_POINT="$found"
    return 0
  fi

  PICKER_MATCH_STATE="absent"
  return 0
}

_picker_any_variant_overlaps() {
  local other="$1" a="$2" b="$3" c="$4"
  ntfsmac_paths_overlap "$other" "$a" && return 0
  [[ "$b" != "$a" ]] && ntfsmac_paths_overlap "$other" "$b" && return 0
  [[ "$c" != "$a" && "$c" != "$b" ]] && ntfsmac_paths_overlap "$other" "$c" && return 0
  return 1
}

# Re-read the full live mount table after user selection so a drive swap, stacked
# mount, child sub-mount, NFC/NFD alias, malformed NFS line, or colliding third-party
# NAS (including one with spaces in its export name) that appeared while the menu was
# open fails closed.
picker_reverify_mount_table() {
  local want_server="$1" want_decoded="$2" want_raw="$3" want_point="$4" want_device="$5"
  local tmp line mp server raw row_dev row_exp_dev foreign_rc=0 exact_matches=0
  tmp="$(mktemp)" || return 1
  trap 'rm -f -- "$tmp"; trap - INT; kill -INT $$' INT
  trap 'rm -f -- "$tmp"; trap - TERM; kill -TERM $$' TERM
  if ! run_with_progress "${NTFSMAC_MOUNT_LIST_TIMEOUT:-15}" 5 "unmount: listing mounts" "$tmp" mount; then
    rm -f "$tmp"
    trap - INT TERM
    return 1
  fi
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -n "$line" ]] || continue
    if ntfsmac_parse_nfs_mount "$line"; then
      mp="$NTFSMAC_NFS_POINT"
      server="$NTFSMAC_NFS_SOURCE"
      raw="$NTFSMAC_NFS_RAW_POINT"
      if ntfsmac_is_owned_nfs_source "$server" 1; then
        [[ "$mp" == /Volumes/?* || "$raw" == /Volumes/?* ]] || continue
        if [[ "$server" == "$want_server" && "$mp" == "$want_decoded" && "$raw" == "$want_raw" ]]; then
          exact_matches=$((exact_matches + 1))
        else
          if _picker_any_variant_overlaps "$mp" "$want_point" "$want_decoded" "$want_raw" \
            || _picker_any_variant_overlaps "$raw" "$want_point" "$want_decoded" "$want_raw"; then
            rm -f "$tmp"
            trap - INT TERM
            return 1
          fi
          row_dev="$(ntfsmac_nfs_source_device "$server" || true)"
          row_exp_dev="$(ntfsmac_nfs_export_device "$server" || true)"
          if [[ -n "$want_device" && ( "$row_dev" == "$want_device" || "$row_exp_dev" == "$want_device" ) ]]; then
            rm -f "$tmp"
            trap - INT TERM
            return 1
          fi
        fi
      else
        if [[ "$mp" == /Volumes/?* || "$raw" == /Volumes/?* ]]; then
          if _picker_any_variant_overlaps "$mp" "$want_point" "$want_decoded" "$want_raw" \
            || _picker_any_variant_overlaps "$raw" "$want_point" "$want_decoded" "$want_raw"; then
            rm -f "$tmp"
            trap - INT TERM
            return 1
          fi
          row_dev="$(ntfsmac_nfs_source_device "$server" || true)"
          row_exp_dev="$(ntfsmac_nfs_export_device "$server" || true)"
          if [[ -n "$want_device" && ( "$row_dev" == "$want_device" || "$row_exp_dev" == "$want_device" ) ]]; then
            rm -f "$tmp"
            trap - INT TERM
            return 1
          fi
        fi
      fi
    else
      foreign_rc=0
      ntfsmac_extract_foreign_mount_point "$line" || foreign_rc=$?
      if [[ "$foreign_rc" -eq 2 ]]; then
        rm -f "$tmp"
        trap - INT TERM
        return 1
      elif [[ "$foreign_rc" -eq 0 ]]; then
        if _picker_any_variant_overlaps "$NTFSMAC_FOREIGN_POINT" "$want_point" "$want_decoded" "$want_raw" \
          || _picker_any_variant_overlaps "$NTFSMAC_FOREIGN_RAW_POINT" "$want_point" "$want_decoded" "$want_raw"; then
          rm -f "$tmp"
          trap - INT TERM
          return 1
        fi
      fi
    fi
  done < "$tmp"
  rm -f "$tmp"
  trap - INT TERM
  [[ "$exact_matches" -eq 1 ]]
}

picker_ambiguity() {
  echo 'unmount: ambiguous mount path. Use the device ID directly: ntfsmac unmount diskNsM' >&2
}

cmd_unmount() {
  # Self-elevate via sudo so security teardown (releasing the PF token via pfctl -X,
  # flushing the PF child anchor, removing host routes, and clearing /var/run state)
  # has root privileges. Mirrors mount.sh and uninstall.sh.
  if [[ $EUID -ne 0 && "${NTFSMAC_SKIP_ROOT_CHECK:-}" != "1" ]]; then
    # `-k` with a command: ignore any cached sudo timestamp and don't create one (T12c), so
    # every privileged ntfsmac command prompts and the terminal keeps no 5-minute sudo window.
    exec sudo -k "$0" "$@"
  fi

  if [[ -z "$ANYLINUXFS_BIN" ]]; then
    echo "unmount: FATAL — anylinuxfs binary not found at any known install path (searched: $(resolve_vendor_bin_searched_prefixes)) (try reinstalling: sudo bash install.sh, or 'ntfsmac diagnose')" >&2
    return 1
  fi

  local target="${1:-}"
  local security_session=""
  local security_session_resolved=0

  # No target given: list what's actually mounted instead of just erroring on missing args.
  if [[ -z "$target" ]]; then
    local -a cand_mps=() cand_raws=() cand_servers=()
    local -a foreign_points=()
    local -a targets=() menu_lines=() confirmed_points=() confirmed_decodeds=()
    local -a confirmed_raws=() confirmed_servers=() confirmed_devices=()
    local -a confirmed_source_devices=() confirmed_export_devices=() confirmed_via_status=()
    local line mp server raw status_snapshot="" status_loaded=0
    local needs_pre_status=0 unparseable_volumes_nfs=0 foreign_rc=0
    local source_device export_device target_id display_mp entry_device entry_status_confirmed
    local cidx previous ignored
    local mounts_tmp
    mounts_tmp="$(mktemp)" || return 1
    trap 'rm -f -- "$mounts_tmp"; trap - INT; kill -INT $$' INT
    trap 'rm -f -- "$mounts_tmp"; trap - TERM; kill -TERM $$' TERM
    # Capture the full mount(8) table (not only cleanly parsed NFS rows) so third-party NAS
    # exports with spaces, NFC/NFD aliases, truncated NFS rows, and child sub-mounts under
    # /Volumes/ are all visible.
    if ! run_with_progress "${NTFSMAC_MOUNT_LIST_TIMEOUT:-15}" 5 "unmount: listing mounts" "$mounts_tmp" mount; then
      rm -f "$mounts_tmp"
      trap - INT TERM
      return 1
    fi
    while IFS= read -r line || [[ -n "$line" ]]; do
      [[ -n "$line" ]] || continue
      if ntfsmac_parse_nfs_mount "$line"; then
        mp="$NTFSMAC_NFS_POINT"
        server="$NTFSMAC_NFS_SOURCE"
        raw="$NTFSMAC_NFS_RAW_POINT"
        if ntfsmac_is_owned_nfs_source "$server" 1; then
          [[ "$mp" == /Volumes/?* ]] || continue
          if ! ntfsmac_is_safe_volumes_path "$mp" || ! ntfsmac_is_safe_volumes_path "$raw"; then
            rm -f "$mounts_tmp"
            trap - INT TERM
            picker_ambiguity
            return 1
          fi
          cand_mps+=("$mp")
          cand_raws+=("$raw")
          cand_servers+=("$server")
          if ntfsmac_is_owned_nfs_source "$server" 0; then
            needs_pre_status=1
          fi
        else
          if [[ "$mp" == /Volumes/?* || "$raw" == /Volumes/?* ]]; then
            foreign_points+=("$mp")
            [[ "$raw" != "$mp" ]] && foreign_points+=("$raw")
          fi
        fi
      else
        foreign_rc=0
        ntfsmac_extract_foreign_mount_point "$line" || foreign_rc=$?
        if [[ "$foreign_rc" -eq 2 ]]; then
          unparseable_volumes_nfs=1
        elif [[ "$foreign_rc" -eq 0 ]]; then
          foreign_points+=("$NTFSMAC_FOREIGN_POINT")
          [[ "$NTFSMAC_FOREIGN_RAW_POINT" != "$NTFSMAC_FOREIGN_POINT" ]] \
            && foreign_points+=("$NTFSMAC_FOREIGN_RAW_POINT")
        fi
      fi
    done < "$mounts_tmp"
    rm -f "$mounts_tmp"
    trap - INT TERM

    # Check malformed /Volumes/ NFS rows before empty-candidate reporting so a truncated
    # or corrupted NFS mount record always fails closed with a device-ID hint.
    if [[ "$unparseable_volumes_nfs" -eq 1 ]]; then
      picker_ambiguity
      return 1
    fi
    if [[ ${#cand_servers[@]} -eq 0 ]]; then
      echo "unmount: nothing is currently mounted" >&2
      return 1
    fi

    # Load and validate one single authoritative status snapshot for all vmnet candidates
    # (both `.local` and raw 172.16/12 IP fallback). Explicit non-zero status exit fails
    # closed instead of masquerading as an empty status. Only pure legacy 192.168.127.2
    # fixtures with unset override defer status until after selection so cancel-with-q
    # makes zero backend calls.
    if [[ "$needs_pre_status" -eq 1 || -n "${NTFSMAC_SECURITY_STATUS_OUTPUT+x}" ]]; then
      if ! status_snapshot="$(security_status_output)"; then
        picker_ambiguity
        return 1
      fi
      if ! picker_load_status_snapshot "$status_snapshot"; then
        picker_ambiguity
        return 1
      fi
      status_loaded=1
    fi

    for cidx in "${!cand_servers[@]}"; do
      mp="${cand_mps[$cidx]}"
      raw="${cand_raws[$cidx]}"
      server="${cand_servers[$cidx]}"

      source_device="$(ntfsmac_nfs_source_device "$server" || true)"
      export_device="$(ntfsmac_nfs_export_device "$server" || true)"
      if [[ -n "$source_device" && -n "$export_device" && "$source_device" != "$export_device" ]]; then
        picker_ambiguity
        return 1
      fi
      display_mp="$mp"
      # Never promote an unconfirmed raw IP's `ntfsmac-<dev>` export name into a trusted
      # device identity: only `.local` hostnames or matching active status rows bind devices.
      entry_device="$source_device"
      target_id="${source_device:-$mp}"
      entry_status_confirmed="0"

      if [[ "$status_loaded" -eq 1 ]]; then
        picker_status_match "$source_device" "$mp" "$raw"
        if [[ "$PICKER_MATCH_STATE" == "ambiguous" ]]; then
          picker_ambiguity
          return 1
        fi
        if [[ "$PICKER_MATCH_STATE" == "confirmed" ]]; then
          if [[ -n "$export_device" && "$PICKER_MATCH_DEVICE" != "$export_device" ]]; then
            picker_ambiguity
            return 1
          fi
          display_mp="$PICKER_MATCH_POINT"
          entry_device="$PICKER_MATCH_DEVICE"
          target_id="$PICKER_MATCH_DEVICE"
          entry_status_confirmed="1"
        else
          # Active anylinuxfs sessions exist, yet this raw 172.16/12 IP mount (with or
          # without an `ntfsmac-<dev>` export alias) is not confirmed by any active status
          # row. Exclude it from the menu while keeping its path for collision checks.
          if [[ -z "$source_device" && "$PICKER_STATUS_HAS_ROWS" -eq 1 ]] \
            && ntfsmac_is_owned_nfs_source "$server" 0; then
            foreign_points+=("$mp")
            [[ "$raw" != "$mp" ]] && foreign_points+=("$raw")
            continue
          fi
          if [[ "$mp" != "$raw" ]]; then
            picker_ambiguity
            return 1
          fi
        fi
      else
        if [[ "$mp" != "$raw" ]]; then
          picker_ambiguity
          return 1
        fi
      fi

      if [[ ${#targets[@]} -gt 0 ]]; then
        for previous in "${!targets[@]}"; do
          if [[ "${targets[$previous]}" == "$target_id" \
            || ( -n "$entry_device" && "${confirmed_devices[$previous]}" == "$entry_device" ) ]] \
            || _picker_any_variant_overlaps "${confirmed_points[$previous]}" "$display_mp" "$mp" "$raw" \
            || _picker_any_variant_overlaps "${confirmed_decodeds[$previous]}" "$display_mp" "$mp" "$raw" \
            || _picker_any_variant_overlaps "${confirmed_raws[$previous]}" "$display_mp" "$mp" "$raw"; then
            picker_ambiguity
            return 1
          fi
        done
      fi
      targets+=("$target_id")
      confirmed_points+=("$display_mp")
      confirmed_decodeds+=("$mp")
      confirmed_raws+=("$raw")
      confirmed_servers+=("$server")
      confirmed_devices+=("$entry_device")
      confirmed_source_devices+=("$source_device")
      confirmed_export_devices+=("$export_device")
      confirmed_via_status+=("$entry_status_confirmed")
      menu_lines+=("$display_mp  ($server)")
    done

    if [[ ${#targets[@]} -eq 0 ]]; then
      echo "unmount: nothing is currently mounted" >&2
      return 1
    fi

    # Check every accepted candidate against all foreign /Volumes/ mounts (equal,
    # NFC/NFD canonical equivalent, or parent/child prefix) regardless of mount order.
    if [[ ${#foreign_points[@]} -gt 0 ]]; then
      for previous in "${!targets[@]}"; do
        for ignored in "${foreign_points[@]}"; do
          if _picker_any_variant_overlaps "$ignored" \
            "${confirmed_points[$previous]}" \
            "${confirmed_decodeds[$previous]}" \
            "${confirmed_raws[$previous]}"; then
            picker_ambiguity
            return 1
          fi
        done
      done
    fi

    echo "unmount: currently mounted:" >&2
    local i
    for i in "${!menu_lines[@]}"; do
      printf '  %d) %s\n' "$((i + 1))" "${menu_lines[$i]}" >&2
    done

    local choice idx
    choice="$(prompt_choice "${#targets[@]}")" || { echo "unmount: cancelled" >&2; return 1; }
    idx=$((choice - 1))
    local chosen_target="${targets[$idx]}"
    local chosen_point="${confirmed_points[$idx]}"
    local chosen_decoded="${confirmed_decodeds[$idx]}"
    local chosen_raw="${confirmed_raws[$idx]}"
    local chosen_server="${confirmed_servers[$idx]}"
    local chosen_device="${confirmed_devices[$idx]}"
    local chosen_source_device="${confirmed_source_devices[$idx]}"
    local chosen_export_device="${confirmed_export_devices[$idx]}"
    local chosen_status_confirmed="${confirmed_via_status[$idx]}"

    # Unconditionally re-verify mount table and status after user selection. Require a
    # successful status command (exit 0) and a global bijection; reuse this exact verified
    # identity for both `anylinuxfs unmount` and `security_teardown_session` (no 3rd query).
    if ! picker_reverify_mount_table "$chosen_server" "$chosen_decoded" "$chosen_raw" "$chosen_point" "$chosen_device"; then
      picker_ambiguity
      return 1
    fi
    local post_status=""
    if ! post_status="$(security_status_output)"; then
      picker_ambiguity
      return 1
    fi
    if ! picker_load_status_snapshot "$post_status"; then
      picker_ambiguity
      return 1
    fi
    picker_status_match "$chosen_device" "$chosen_decoded" "$chosen_raw"
    if [[ "$chosen_status_confirmed" == "1" ]]; then
      if [[ "$PICKER_MATCH_STATE" != "confirmed" \
        || "$PICKER_MATCH_DEVICE" != "$chosen_device" \
        || "$PICKER_MATCH_POINT" != "$chosen_point" \
        || ( -n "$chosen_export_device" && "$PICKER_MATCH_DEVICE" != "$chosen_export_device" ) ]]; then
        picker_ambiguity
        return 1
      fi
      target="$chosen_device"
      security_session="$chosen_device"
    else
      if [[ "$PICKER_MATCH_STATE" != "absent" ]]; then
        picker_ambiguity
        return 1
      fi
      if [[ -z "$chosen_source_device" && "$PICKER_STATUS_HAS_ROWS" -eq 1 ]] \
        && ntfsmac_is_owned_nfs_source "$chosen_server" 0; then
        picker_ambiguity
        return 1
      fi
      target="$chosen_target"
      security_session="$chosen_device"
    fi
    security_session_resolved=1
  fi

  # Accept either a validated bare device (diskNsM) or an already-resolved mount
  # point/path — anylinuxfs's own UnmountCmd accepts either. Mirrors
  # helper/HelperProtocol.swift's isValidUnmountTarget(): a bare arg must match the
  # L6 device regex, a path must live under /Volumes/ and not traverse. Anything else
  # (e.g. a typo'd subcommand like "help") is rejected here rather than handed to
  # anylinuxfs, which would otherwise report a fake "unmounted" success for garbage input.
  local arg="$target"
  if [[ "$target" =~ ^disk[0-9]+(s[0-9]+)?$ ]]; then
    arg="/dev/${target}"
  elif ntfsmac_is_safe_volumes_path "$target"; then
    arg="$target"
  else
    echo "unmount: invalid target '$target' (expected diskN, diskNsM, or /Volumes/<name>)" >&2
    return 1
  fi

  if [[ "$security_session_resolved" -eq 0 ]]; then
    security_session="$(security_session_for_target "$target" 2>/dev/null)" || security_session=""
  fi

  # Bounded + heartbeated (NTFSMAC_UNMOUNT_TIMEOUT, default 60s): unmount should be fast, but a
  # wedged guest VM/NFS server must never leave the user staring at a silent blocked terminal.
  # outfile "-": anylinuxfs's own live output stays visible in real time, not buffered.
  use_product_dirs_for_anylinuxfs || return 1
  if ! run_with_progress "${NTFSMAC_UNMOUNT_TIMEOUT:-60}" 10 "unmount" - "$ANYLINUXFS_BIN" unmount "$arg"; then
    echo "unmount: failed to unmount $target" >&2
    return 1
  fi

  if [[ -n "$security_session" ]]; then
    security_teardown_session "$security_session" || \
      echo "unmount: WARN — session security teardown failed (non-fatal)" >&2
  else
    # Do not flush a shared/global anchor when the target could not be mapped. Reconcile only
    # records proven stale by authoritative anylinuxfs status, and surface non-clean outcomes
    # as a non-fatal warning on stderr so callers can observe STATUS_INVALID / STATUS_UNAVAILABLE.
    local reconcile_out=""
    reconcile_out="$(security_reconcile 2>/dev/null)" || true
    case "$reconcile_out" in
      security_reconcile=unknown* | security_reconcile=notEnforced*)
        echo "unmount: WARN — session security reconciliation incomplete ($reconcile_out)" >&2
        ;;
    esac
  fi
}

# Only run when executed directly, not when sourced by tests.
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  cmd_unmount "$@"
fi
