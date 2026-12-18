#!/bin/bash
# Parse text from mount(8) only. Match the final NFS options group from the right
# since the path can itself contain spaces, " on ", or parenthesized text.
# Exposes NTFSMAC_NFS_SOURCE, NTFSMAC_NFS_POINT, and NTFSMAC_NFS_RAW_POINT
# without a subshell per line.
ntfsmac_parse_nfs_mount() {
  local line="$1"
  local pattern='^([^[:space:]]+)[[:space:]]+on[[:space:]]+(/.+) \(nfs(,[^()]*)?\)$'
  NTFSMAC_NFS_SOURCE=""
  NTFSMAC_NFS_POINT=""
  NTFSMAC_NFS_RAW_POINT=""
  [[ "$line" =~ $pattern ]] || return 1
  local source="${BASH_REMATCH[1]}" point="${BASH_REMATCH[2]}"
  # The picker passes records as tab-separated fields, one mount per line.
  [[ "$point" != *$'\t'* && "$point" != *$'\r'* && "$point" != *$'\n'* ]] || return 1
  # Decode exactly once. Avoid printf %b, eval and generic URL decoding.
  NTFSMAC_NFS_RAW_POINT="$point"
  point="${point//\\040/ }"
  # shellcheck disable=SC2034
  NTFSMAC_NFS_POINT="${point//\\134/\\}"
  # shellcheck disable=SC2034
  NTFSMAC_NFS_SOURCE="$source"
}

# True when the string consists solely of printable 7-bit ASCII bytes.
# Avoids spawning iconv on ordinary ASCII paths.
ntfsmac_is_ascii() {
  local LC_ALL=C
  [[ "$1" != *[![:print:]]* ]]
}

# Canonicalize UTF-8 paths to Apple NFD (`UTF-8-MAC`) for negative collision
# detection only (NFC vs NFD). Never promote canonical equivalence to positive
# pairing. Returns non-zero if a non-ASCII path is not valid UTF-8.
ntfsmac_canonical_path() {
  local input="$1" converted=""
  if ntfsmac_is_ascii "$input"; then
    printf '%s\n' "$input"
    return 0
  fi
  if [[ -x /usr/bin/iconv ]]; then
    if converted="$(printf '%sx' "$input" | /usr/bin/iconv -f UTF-8 -t UTF-8-MAC 2>/dev/null)"; then
      printf '%s\n' "${converted%x}"
      return 0
    fi
    return 1
  fi
  printf '%s\n' "$input"
}

_ntfsmac_trim_trailing_slashes() {
  local p="$1"
  while [[ "$p" != "/" && "$p" == */ ]]; do
    p="${p%/}"
  done
  printf '%s\n' "$p"
}

# True when path is a non-empty path under /Volumes/ with no `.` or `..`
# traversal path components (allowing legitimate consecutive dots inside a name
# such as `/Volumes/Photo..2026`, while rejecting `/Volumes//` and `/Volumes/..`).
ntfsmac_is_safe_volumes_path() {
  local path="${1:-}" trimmed=""
  [[ "$path" == /Volumes/?* && "$path" != /Volumes//* ]] || return 1
  trimmed="$(_ntfsmac_trim_trailing_slashes "$path")"
  [[ "$trimmed" == /Volumes/?* ]] || return 1
  [[ "$trimmed" != /Volumes/.. && "$trimmed" != /Volumes/. \
    && "$trimmed" != */.. && "$trimmed" != */../* \
    && "$trimmed" != */. && "$trimmed" != */./* ]]
}

# True when path is a safe absolute mount point without `.` / `..` traversal
# components; paths under /Volumes/ must also satisfy `ntfsmac_is_safe_volumes_path`.
ntfsmac_is_safe_mount_path() {
  local path="${1:-}" trimmed=""
  [[ "$path" == /?* && "$path" != //* ]] || return 1
  if [[ "$path" == /Volumes || "$path" == /Volumes/* ]]; then
    ntfsmac_is_safe_volumes_path "$path"
    return
  fi
  trimmed="$(_ntfsmac_trim_trailing_slashes "$path")"
  [[ "$trimmed" == /?* ]] || return 1
  [[ "$trimmed" != "/." && "$trimmed" != "/.." \
    && "$trimmed" != */.. && "$trimmed" != */../* \
    && "$trimmed" != */. && "$trimmed" != */./* ]]
}

# Return 0 (overlap) when two paths are equal, canonically equivalent (NFC/NFD),
# or in a parent/child relationship (which matters because recursive unmount
# walks child mount points under a target). Fail closed (0) on invalid UTF-8.
ntfsmac_paths_overlap() {
  local a="$1" b="$2" ca cb
  a="$(_ntfsmac_trim_trailing_slashes "$a")"
  b="$(_ntfsmac_trim_trailing_slashes "$b")"
  if [[ "$a" == "$b" || "$a" == "$b/"* || "$b" == "$a/"* ]]; then
    return 0
  fi
  if ntfsmac_is_ascii "$a" && ntfsmac_is_ascii "$b"; then
    return 1
  fi
  ca="$(ntfsmac_canonical_path "$a")" || return 0
  cb="$(ntfsmac_canonical_path "$b")" || return 0
  [[ "$ca" == "$cb" || "$ca" == "$cb/"* || "$cb" == "$ca/"* ]]
}

# Extract the /Volumes/... mount point from a raw mount(8) line that did not
# match `ntfsmac_parse_nfs_mount` (e.g., a third-party NAS export containing
# spaces, or a non-NFS mount stacked under /Volumes).
# Returns:
#   0 — unambiguously extracted into NTFSMAC_FOREIGN_POINT / NTFSMAC_FOREIGN_RAW_POINT
#   1 — irrelevant line or mount outside /Volumes/
#   2 — ambiguous or malformed /Volumes/ NFS line (caller must fail closed)
ntfsmac_extract_foreign_mount_point() {
  local line="$1" is_nfs=0 body="" opts="" after_first="" raw="" dec=""
  local nfs_tail_re='\(nfs(,[^()]*)?\)$'
  local nfs_truncated_re='\(nfs([,[:space:])]|$)'
  local nfs_opts_prefix_re='^nfs($|[^[:alnum:]_-])'
  local nfs_opts_valid_re='^nfs(,[^()]*)?$'
  local nfs_body_tail_re='[[:space:]]+\(nfs([^()]*)\)$'
  local nfs_source_re='^([^[:space:]/][^[:space:]]*:/([^/]|$)|[Dd][Ii][Ss][Kk][0-9]+([Ss][0-9]+)?(-[0-9]+)?\.[Ll][Oo][Cc][Aa][Ll]:)'
  local volumes_path_re='(^|[[:space:]])/Volumes/'
  local opts_re='^(.+)[[:space:]]+\(([^()]+)\)$'
  local non_nfs_re='^([^[:space:]]+)[[:space:]]+on[[:space:]]+(/.+)$'
  NTFSMAC_FOREIGN_POINT=""
  NTFSMAC_FOREIGN_RAW_POINT=""

  [[ "$line" =~ $nfs_tail_re ]] && is_nfs=1
  if ! [[ "$line" =~ $opts_re ]]; then
    if [[ "$line" =~ $volumes_path_re ]] \
      && { [[ "$is_nfs" -eq 1 || "$line" =~ $nfs_truncated_re || "$line" =~ $nfs_source_re ]]; }; then
      return 2
    fi
    return 1
  fi
  body="${BASH_REMATCH[1]}"
  opts="${BASH_REMATCH[2]}"
  # Reject malformed NFS options (e.g. `(nfs soft)`) or duplicate parenthesized tails
  # following an NFS options group (e.g. `... (nfs, soft) (bad)`). Local `/dev/` volumes
  # whose labels happen to contain `(nfs)` still pass cleanly as non-NFS mounts.
  if [[ "$opts" =~ $nfs_opts_prefix_re ]] && ! [[ "$opts" =~ $nfs_opts_valid_re ]]; then
    [[ "$line" =~ $volumes_path_re ]] && return 2
    return 1
  fi
  if [[ "$line" =~ $nfs_source_re && "$body" =~ $nfs_body_tail_re ]]; then
    [[ "$line" =~ $volumes_path_re ]] && return 2
    return 1
  fi
  after_first="${body#*" on /"}"
  if [[ "$after_first" == "$body" ]]; then
    [[ "$is_nfs" -eq 1 && "$line" =~ $volumes_path_re ]] && return 2
    return 1
  fi
  if [[ "$after_first" == *" on /"* ]]; then
    if [[ "$is_nfs" -eq 0 && "$body" =~ $non_nfs_re ]]; then
      raw="${BASH_REMATCH[2]}"
    else
      [[ "$line" =~ $volumes_path_re ]] && return 2
      return 1
    fi
  else
    raw="/$after_first"
  fi
  if [[ "$raw" == *$'\t'* || "$raw" == *$'\r'* || "$raw" == *$'\n'* ]]; then
    [[ "$line" =~ $volumes_path_re ]] && return 2
    return 1
  fi
  dec="${raw//\\040/ }"
  dec="${dec//\\134/\\}"
  if [[ "$dec" == /Volumes/?* || "$raw" == /Volumes/?* ]]; then
    # shellcheck disable=SC2034
    NTFSMAC_FOREIGN_RAW_POINT="$raw"
    # shellcheck disable=SC2034
    NTFSMAC_FOREIGN_POINT="$dec"
    return 0
  fi
  return 1
}

# Parse a single `<host>:/<export>` NFS source strictly (rejecting missing `/`
# such as `disk9.local:share` and multi-colon forms like `disk9.local:2000:/mnt/Test`).
ntfsmac_parse_nfs_source() {
  local source="${1:-}"
  local pattern='^([^:[:space:]]+):(/[^[:space:]]*)$'
  NTFSMAC_NFS_HOST=""
  NTFSMAC_NFS_EXPORT=""
  [[ "$source" =~ $pattern ]] || return 1
  # shellcheck disable=SC2034
  NTFSMAC_NFS_HOST="${BASH_REMATCH[1]}"
  # shellcheck disable=SC2034
  NTFSMAC_NFS_EXPORT="${BASH_REMATCH[2]}"
}

# True when an NFS export path has anylinuxfs's `/mnt/<non-empty-segment>[/...]` shape
# (rejecting `/mnt/`, `/mnt//foo`, `/share`, and `.` / `..` traversal components).
ntfsmac_is_valid_mnt_export() {
  local export_path="${1:-}" rest=""
  [[ "$export_path" == /mnt/?* && "$export_path" != /mnt//* ]] || return 1
  rest="${export_path#/mnt/}"
  [[ "$rest" != "." && "$rest" != ".." && "$rest" != ./* && "$rest" != ../* \
    && "$rest" != */.. && "$rest" != */../* && "$rest" != */. && "$rest" != */./* ]]
}

# Resolve a single source only. Stacked mounts, unparseable colliding NFS lines,
# canonical NFC/NFD collisions, or two text spellings of the same point are
# ambiguous, even if both entries happen to name the same export.
ntfsmac_unique_nfs_source() {
  local point="$1" mounts="$2" line found="" cp="" cand_cp="" foreign_rc=0
  local point_norm=""
  [[ -n "$point" ]] || return 1
  point_norm="$(_ntfsmac_trim_trailing_slashes "$point")"
  if ! ntfsmac_is_ascii "$point_norm"; then
    cp="$(ntfsmac_canonical_path "$point_norm")" || return 1
  fi
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -n "$line" ]] || continue
    if ntfsmac_parse_nfs_mount "$line"; then
      if [[ "$NTFSMAC_NFS_POINT" == "$point" || "$NTFSMAC_NFS_RAW_POINT" == "$point" ]]; then
        # Both Apple tools emit literal names. Never promote an interpretation of
        # an octal-looking string to evidence of the effective security settings.
        [[ "$NTFSMAC_NFS_RAW_POINT" == "$NTFSMAC_NFS_POINT" && -z "$found" ]] || return 1
        found="$NTFSMAC_NFS_SOURCE"
      elif [[ -n "$cp" ]]; then
        cand_cp="$(ntfsmac_canonical_path "$(_ntfsmac_trim_trailing_slashes "$NTFSMAC_NFS_POINT")")" || return 1
        [[ "$cand_cp" != "$cp" ]] || return 1
      fi
    else
      foreign_rc=0
      ntfsmac_extract_foreign_mount_point "$line" || foreign_rc=$?
      if [[ "$foreign_rc" -eq 2 ]]; then
        return 1
      elif [[ "$foreign_rc" -eq 0 ]]; then
        if [[ "$NTFSMAC_FOREIGN_POINT" == "$point" || "$NTFSMAC_FOREIGN_RAW_POINT" == "$point" ]]; then
          return 1
        fi
        if [[ -n "$cp" ]]; then
          cand_cp="$(ntfsmac_canonical_path "$(_ntfsmac_trim_trailing_slashes "$NTFSMAC_FOREIGN_POINT")")" || return 1
          [[ "$cand_cp" != "$cp" ]] || return 1
        fi
      fi
    fi
  done <<< "$mounts"
  [[ -n "$found" ]] || return 1
  printf '%s\n' "$found"
}

# nfsstat -m is the effective view. Require one exact literal path + source
# header and one soft parameter row. Never pass a path through awk -v (it
# interprets octal escapes). An encoded-looking header can be a real filename:
# decoding it may veto a conflicting alias, but must never establish identity.
ntfsmac_nfs_mount_is_soft() {
  local source="$1" point="$2" parameters="$3"
  local line header decoded matched=0 active=0 current=0 soft=0
  local row='^[[:space:]]+NFS parameters:[[:space:]]*(.*)$'
  local soft_token='(^|,)[[:space:]]*soft[[:space:]]*(,|$)'
  local hard_token='(^|,)[[:space:]]*hard[[:space:]]*(,|$)'
  [[ -n "$source" && "$point" == /* && "$point" != *'\040'* && "$point" != *'\134'* ]] || return 1
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" != [[:space:]]* ]]; then
      active=0
      [[ "$line" == /*" from "* ]] || continue
      # Strip the last separator; the directory itself may contain " from ".
      header="${line% from *}"
      if [[ "$header" != "$point" ]]; then
        decoded="${header//\\040/ }"
        decoded="${decoded//\\134/\\}"
        [[ "$decoded" != "$point" ]] || return 1
        continue
      fi
      [[ "$matched" == 0 && "$line" == "$point from $source" ]] || return 1
      matched=1
      active=1
    elif [[ "$active" == 1 ]]; then
      # The original request can be soft even when the effective mount is
      # hard. Only the current section of nfsstat -m proves effective flags.
      if [[ "$line" =~ ^[[:space:]]+--[[:space:]] ]]; then
        current=0
        if [[ "$line" =~ ^[[:space:]]+--[[:space:]]+Current[[:space:]]mount[[:space:]]parameters:$ ]]; then
          current=1
        fi
      elif [[ "$current" == 1 && "$line" =~ $row ]]; then
        local options="${BASH_REMATCH[1]}"
        [[ "$soft" == 0 && "$options" =~ $soft_token && ! "$options" =~ $hard_token ]] || return 1
        soft=1
      fi
    fi
  done <<< "$parameters"
  [[ "$matched" == 1 && "$soft" == 1 ]]
}

# Shared by the diagnostic and the read-only acceptance check. The caller has
# already identified an ntfsmac host and must fail closed on any parse error.
ntfsmac_verify_nfs_line() {
  local source="$1" line="$2" mounts="$3" parameters="$4" point found
  ntfsmac_parse_nfs_mount "$line" || return 1
  point="$NTFSMAC_NFS_POINT"
  found="$(ntfsmac_unique_nfs_source "$point" "$mounts")" || return 1
  [[ "$found" == "$source" ]] || return 1
  ntfsmac_nfs_mount_is_soft "$source" "$point" "$parameters"
}

# True for an ntfsmac synthetic `<disk>[-N].local` hostname (case-insensitive to
# match DNS semantics and Swift's MountTableParser).
ntfsmac_is_local_nfs_host() {
  local host="${1:-}"
  local local_re='^[Dd][Ii][Ss][Kk][0-9]+([Ss][0-9]+)?(-[0-9]+)?\.[Ll][Oo][Cc][Aa][Ll]$'
  [[ "$host" =~ $local_re ]]
}

# Extract the BSD disk identifier (diskN or diskNsM) from an ntfsmac synthetic
# `<device>[-N].local:/...` NFS export source (normalized to lowercase).
ntfsmac_nfs_source_device() {
  local source="${1:-}"
  local pattern='^([Dd][Ii][Ss][Kk][0-9]+([Ss][0-9]+)?)(-[0-9]+)?\.[Ll][Oo][Cc][Aa][Ll]$'
  ntfsmac_parse_nfs_source "$source" || return 1
  [[ "$NTFSMAC_NFS_HOST" =~ $pattern ]] || return 1
  printf '%s\n' "${BASH_REMATCH[1]}" | /usr/bin/tr '[:upper:]' '[:lower:]'
}

# Extract the BSD disk identifier from an explicit `/mnt/ntfsmac-<disk>` export alias
# (matching case-insensitively to stay aligned with Swift's MountTableParser).
ntfsmac_nfs_export_device() {
  local source="${1:-}"
  local pattern='^/mnt/[Nn][Tt][Ff][Ss][Mm][Aa][Cc]-([Dd][Ii][Ss][Kk][0-9]+([Ss][0-9]+)?)(/.*)?$'
  ntfsmac_parse_nfs_source "$source" || return 1
  [[ "$NTFSMAC_NFS_EXPORT" =~ $pattern ]] || return 1
  printf '%s\n' "${BASH_REMATCH[1]}" | /usr/bin/tr '[:upper:]' '[:lower:]'
}

# Strict RFC 1918 172.16.0.0/12 IPv4 check (anylinuxfs audited vmnet pool).
ntfsmac_is_vmnet_ip() {
  local ip="${1:-}" a b c d
  local ipv4_re='^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$'
  local b_re='^(1[6-9]|2[0-9]|3[0-1])$'
  local octet_re='^(0|[1-9][0-9]{0,2})$'
  [[ "$ip" =~ $ipv4_re ]] || return 1
  a="${BASH_REMATCH[1]}"
  b="${BASH_REMATCH[2]}"
  c="${BASH_REMATCH[3]}"
  d="${BASH_REMATCH[4]}"
  [[ "$a" == "172" ]] || return 1
  [[ "$b" =~ $b_re ]] || return 1
  [[ "$c" =~ $octet_re && "$c" -le 255 ]] || return 1
  [[ "$d" =~ $octet_re && "$d" -le 255 ]] || return 1
  return 0
}

# True for ntfsmac vmnet NFS hosts: whole-disk or partitioned `<disk>[-N].local`
# and audited vmnet raw IP fallback addresses (172.16.0.0/12).
ntfsmac_is_vmnet_nfs_host() {
  local host="${1:-}"
  ntfsmac_is_local_nfs_host "$host" && return 0
  ntfsmac_is_vmnet_ip "$host"
}

# True when an NFS mount source matches ntfsmac's export shape (excluding third-party NAS
# exports such as `nas.example:/share`, `172.20.0.42:/Office`, or `192.168.127.2:/office`).
# Both `<disk>[-N].local` and vmnet raw IP fallback require a valid `/mnt/<name>` export,
# and `.local` sources with an `ntfsmac-<dev>` alias must match the hostname's device ID.
# With allow_legacy_ip=1, also accepts legacy gvproxy test fixtures under `/export/` or `/mnt/`.
ntfsmac_is_owned_nfs_source() {
  local source="${1:-}" allow_legacy="${2:-0}" src_dev="" exp_dev="" rest=""
  ntfsmac_parse_nfs_source "$source" || return 1
  if ntfsmac_is_local_nfs_host "$NTFSMAC_NFS_HOST"; then
    ntfsmac_is_valid_mnt_export "$NTFSMAC_NFS_EXPORT" || return 1
    src_dev="$(ntfsmac_nfs_source_device "$source" || true)"
    [[ -n "$src_dev" ]] || return 1
    exp_dev="$(ntfsmac_nfs_export_device "$source" || true)"
    if [[ -n "$exp_dev" && "$exp_dev" != "$src_dev" ]]; then
      return 1
    fi
    return 0
  fi
  if ntfsmac_is_vmnet_ip "$NTFSMAC_NFS_HOST"; then
    ntfsmac_is_valid_mnt_export "$NTFSMAC_NFS_EXPORT"
    return
  fi
  if [[ "$allow_legacy" == "1" && "$NTFSMAC_NFS_HOST" == "192.168.127.2" ]]; then
    if [[ "$NTFSMAC_NFS_EXPORT" == /export/?* && "$NTFSMAC_NFS_EXPORT" != /export//* ]]; then
      rest="${NTFSMAC_NFS_EXPORT#/export/}"
      [[ "$rest" != "." && "$rest" != ".." && "$rest" != ./* && "$rest" != ../* \
        && "$rest" != */.. && "$rest" != */../* && "$rest" != */. && "$rest" != */./* ]]
      return
    fi
    ntfsmac_is_valid_mnt_export "$NTFSMAC_NFS_EXPORT"
    return
  fi
  return 1
}
