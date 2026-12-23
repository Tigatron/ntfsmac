#!/bin/bash
# Shared Alpine runtime contract for build, mount, and diagnostics.
#
# Callers source build/lib/lock.sh first, then call runtime_alpine_load. The exact runtime image,
# cache directory, and rootfs marker are all derived from sources.lock; none may float independently.
# The cache directory is versioned so upgrades and rollbacks are side-by-side.
#
# Both entry points share ~/Library/Application Support/ntfsgo and ~/Library/Logs/ntfsgo.
# NTFSMAC_PROFILE_DIR and NTFSMAC_LOG_DIR remain the interface to the patched backend.

# Guest setup profile (see build/lib/guest-profile.sh): hash of the files that decide what the
# first-boot guest setup installs and prunes. The build HARD-STOPs if this drifts from those files.
NTFSMAC_GUEST_PROFILE="3e9461014748"

runtime_alpine_load() {
  if ! command -v lock_get >/dev/null 2>&1; then
    echo "runtime-alpine: lock_get is unavailable (source build/lib/lock.sh first)" >&2
    return 1
  fi

  local tag digest commit digest_hex
  tag="$(lock_get ALPINE_TAG)" || return 1
  digest="$(lock_get ALPINE_DIGEST)" || return 1
  commit="$(lock_get ANYLINUXFS_COMMIT)" || return 1

  case "$tag" in
    TODO-UNRESOLVED)
      echo "runtime-alpine: HARD-STOP — ALPINE_TAG is unresolved in sources.lock" >&2
      return 1
      ;;
    ''|*[!A-Za-z0-9._-]*)
      echo "runtime-alpine: HARD-STOP — invalid ALPINE_TAG in sources.lock" >&2
      return 1
      ;;
  esac
  case "$digest" in
    TODO-UNRESOLVED)
      echo "runtime-alpine: HARD-STOP — ALPINE_DIGEST is unresolved in sources.lock" >&2
      return 1
      ;;
    sha256:*) digest_hex="${digest#sha256:}" ;;
    *)
      echo "runtime-alpine: HARD-STOP — ALPINE_DIGEST must be a sha256 digest" >&2
      return 1
      ;;
  esac
  if [[ ${#digest_hex} -ne 64 ]] || [[ "$digest_hex" == *[!0-9a-f]* ]]; then
    echo "runtime-alpine: HARD-STOP — ALPINE_DIGEST must contain 64 lowercase hexadecimal characters" >&2
    return 1
  fi
  if [[ "$commit" == "TODO-UNRESOLVED" ]]; then
    echo "runtime-alpine: HARD-STOP — ANYLINUXFS_COMMIT is unresolved in sources.lock" >&2
    return 1
  fi
  if [[ ${#commit} -ne 40 ]] || [[ "$commit" == *[!0-9a-f]* ]]; then
    echo "runtime-alpine: HARD-STOP — ANYLINUXFS_COMMIT must contain 40 lowercase hexadecimal characters" >&2
    return 1
  fi

  ALPINE_RUNTIME_TAG="$tag"
  ALPINE_RUNTIME_DIGEST="$digest"
  # containers/image rejects a Docker reference containing both tag and digest. The pull uses the
  # immutable digest-only reference; build/init-rootfs.sh separately proves that ALPINE_TAG's arm64
  # manifest resolves to this exact digest before either runtime binary is produced.
  ALPINE_RUNTIME_REF="docker.io/library/alpine@${digest}"
  ALPINE_RUNTIME_BASE_DIR="alpine-${tag}-${digest_hex:0:12}-${commit:0:12}-g${NTFSMAC_GUEST_PROFILE:0:8}"
  ALPINE_RUNTIME_VERSION="ntfsgo-alpine-v2|tag=${tag}|digest=${digest}|anylinuxfs=${commit}|guest=${NTFSMAC_GUEST_PROFILE}"
  export ALPINE_RUNTIME_TAG ALPINE_RUNTIME_DIGEST ALPINE_RUNTIME_REF
  export ALPINE_RUNTIME_BASE_DIR ALPINE_RUNTIME_VERSION
}

runtime_alpine_resolve_home() {
  if [[ -n "${NTFSMAC_RUNTIME_HOME_OVERRIDE:-}" ]]; then
    printf '%s\n' "$NTFSMAC_RUNTIME_HOME_OVERRIDE"
    return 0
  fi

  local target_user="${SUDO_USER:-}"
  local euid="${NTFSMAC_TEST_EUID:-${EUID:-$(id -u)}}"
  if [[ "$euid" -eq 0 && -n "$target_user" && "$target_user" =~ ^[a-zA-Z0-9_.-]+$ ]]; then
    local home_dir
    home_dir="$(dscl . -read "/Users/$target_user" NFSHomeDirectory 2>/dev/null | sed -n 's/^NFSHomeDirectory:[[:space:]]*//p' || true)"
    if [[ -n "$home_dir" && -d "$home_dir" ]]; then
      printf '%s\n' "$home_dir"
      return 0
    fi
  fi

  if [[ -n "${HOME:-}" && -d "${HOME:-}" ]]; then
    printf '%s\n' "$HOME"
    return 0
  fi

  local fallback
  fallback="$(cd ~ 2>/dev/null && pwd)"
  if [[ -n "$fallback" ]]; then
    printf '%s\n' "$fallback"
    return 0
  fi

  printf '%s\n' "${HOME:-}"
}
export -f runtime_alpine_resolve_home 2>/dev/null || true

_RUNTIME_ALPINE_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" 2>/dev/null && pwd)"

# Install markers and environment overrides cannot redirect this shared profile.
runtime_alpine_product() {
  printf 'ntfsgo\n'
}

runtime_alpine_profile_dir() {
  printf '%s/Library/Application Support/%s\n' "$1" "$(runtime_alpine_product)"
}

runtime_alpine_log_dir() {
  printf '%s/Library/Logs/%s\n' "$1" "$(runtime_alpine_product)"
}

runtime_alpine_legacy_dir() {
  printf '%s/.anylinuxfs\n' "$1"
}

runtime_alpine_cache_path() {
  local runtime_home="${1:-}"
  if [[ -z "$runtime_home" ]]; then
    runtime_home="$(runtime_alpine_resolve_home)"
  fi
  printf '%s/%s\n' "$(runtime_alpine_profile_dir "$runtime_home")" "$ALPINE_RUNTIME_BASE_DIR"
}

# _runtime_alpine_as_owner <home> <command...> — runs the command as the home's owner when this
# process is root (sudo mount/unmount, GUI helper), so nothing in the user's home becomes
# root-owned and no symlink planted there can redirect a root write (audit F2).
_runtime_alpine_as_owner() {
  local home="$1"; shift
  local euid="${NTFSMAC_TEST_EUID:-${EUID:-$(id -u)}}" owner
  if [[ "$euid" -eq 0 ]]; then
    owner="$(stat -f %Su "$home" 2>/dev/null || true)"
    if [[ ! "$owner" =~ ^[a-zA-Z0-9_.-]+$ || "$owner" == "root" ]]; then
      echo "runtime-alpine: refusing to write into a home not owned by a regular user" >&2
      return 1
    fi
    sudo -u "$owner" "$@"
  else
    "$@"
  fi
}

# runtime_alpine_use_dirs <home> — creates this product's profile and log folders (as the user,
# 0700, refusing symlinks) and exports them for every anylinuxfs/init-rootfs started afterwards.
runtime_alpine_use_dirs() {
  local home="$1" dir
  [[ -n "$home" && -d "$home" ]] || return 1
  for dir in "$(runtime_alpine_profile_dir "$home")" "$(runtime_alpine_log_dir "$home")"; do
    if [[ -L "$dir" ]]; then
      echo "runtime-alpine: refusing to use $dir — it is a symlink" >&2
      return 1
    fi
    [[ -d "$dir" ]] && continue
    _runtime_alpine_as_owner "$home" /bin/mkdir -p -m 700 "$dir" || return 1
  done
  NTFSMAC_PROFILE_DIR="$(runtime_alpine_profile_dir "$home")"
  NTFSMAC_LOG_DIR="$(runtime_alpine_log_dir "$home")"
  export NTFSMAC_PROFILE_DIR NTFSMAC_LOG_DIR
}

# A standalone installation may own ~/.anylinuxfs, even without a Homebrew receipt.
# Report its presence for diagnostics only. Never import or remove its data.
runtime_alpine_legacy_state() {
  local legacy
  legacy="$(runtime_alpine_legacy_dir "$1")"
  if [[ -e "$legacy" || -L "$legacy" ]]; then
    printf 'present\n'
  else
    printf 'none\n'
  fi
}

# Prints one fixed, privacy-safe state token. It never prints paths or cache contents.
runtime_alpine_cache_state() {
  local runtime_home="${1:-}" base
  if [[ -z "$runtime_home" ]]; then
    runtime_home="$(runtime_alpine_resolve_home)"
  fi
  base="$(runtime_alpine_cache_path "$runtime_home")"

  if [[ ! -e "$base" && ! -L "$base" ]]; then
    printf 'not_initialized\n'
    return 0
  fi
  runtime_alpine_dir_state "$base"
}

# runtime_alpine_dir_state <cache dir> — the same checks anylinuxfs makes before it skips its own
# first-boot setup (vm_image.rs init_rootfs): a dir passing them is used as-is, offline.
runtime_alpine_dir_state() {
  local base="$1" marker fstab required
  if [[ -L "$base" || ! -d "$base" ]]; then
    printf 'invalid\n'
    return 0
  fi

  marker="$base/rootfs.ver"
  if [[ ! -f "$marker" ]]; then
    printf 'incomplete\n'
    return 0
  fi
  if [[ "$(tr -d '\r\n' < "$marker" 2>/dev/null)" != "$ALPINE_RUNTIME_VERSION" ]]; then
    printf 'mismatch\n'
    return 0
  fi

  for required in bin/bash usr/sbin/rpc.nfsd usr/local/bin/entrypoint.sh vmproxy; do
    if [[ ! -e "$base/rootfs/$required" ]]; then
      printf 'incomplete\n'
      return 0
    fi
  done
  fstab="$base/rootfs/etc/fstab"
  if [[ ! -f "$fstab" ]] || ! grep -q 'rpc_pipefs' "$fstab" || ! grep -q 'nfsd' "$fstab"; then
    printf 'incomplete\n'
    return 0
  fi

  printf 'initialized\n'
}

runtime_alpine_preserve_cache() {
  local base="$1" stamp destination suffix=0
  stamp="$(date -u '+%Y%m%dT%H%M%SZ')"
  destination="${base}.preserved-${stamp}"
  while [[ -e "$destination" || -L "$destination" ]]; do
    suffix=$((suffix + 1))
    destination="${base}.preserved-${stamp}-${suffix}"
  done
  if ! mv -- "$base" "$destination"; then
    echo "mount: FATAL — could not preserve an incompatible Alpine runtime cache; refusing to overwrite it" >&2
    return 1
  fi
  echo "mount: preserved the incompatible Alpine runtime cache; a fresh pinned cache will be initialized side-by-side" >&2
}

# True while any anylinuxfs VM (or one of its helpers) runs: an older cache may still back it.
runtime_alpine_vm_running() {
  pgrep -x anylinuxfs >/dev/null 2>&1 || pgrep -x vmnet-helper >/dev/null 2>&1
}

# Removes guest caches this one supersedes: older ntfsgo-versioned caches and preserved copies.
# Runs only after the current cache is verified complete, and never while a VM runs. Touches only
# real directories directly in this product's profile folder whose names match ntfsgo's versioned
# pattern; config.toml and everything else are left alone.
runtime_alpine_cleanup_superseded() {
  local runtime_home="$1" parent current entry name removed=0
  parent="$(runtime_alpine_profile_dir "$runtime_home")"
  current="$ALPINE_RUNTIME_BASE_DIR"
  [[ -d "$parent" && ! -L "$parent" ]] || return 0
  if runtime_alpine_vm_running; then
    return 0
  fi
  for entry in "$parent"/alpine-*; do
    name="${entry##*/}"
    [[ "$name" == "$current" ]] && continue
    [[ -d "$entry" && ! -L "$entry" ]] || continue
    [[ "$name" =~ ^alpine-[A-Za-z0-9._-]+-[0-9a-f]{12}-[0-9a-f]{12}(-g[0-9a-f]{8})?(\.preserved-[0-9]{8}T[0-9]{6}Z(-[0-9]+)?)?$ ]] || continue
    if rm -rf -- "$entry"; then
      removed=$((removed + 1))
    fi
  done
  if (( removed > 0 )); then
    echo "mount: removed $removed superseded Alpine runtime cache(s)" >&2
  fi
  return 0
}

# The guest archive this install ships (T16c): <install tree>/guest/{guest.tar.xz,guest.lock},
# next to lib/. NTFSMAC_GUEST_ARCHIVE_DIR overrides it for tests, never as root.
runtime_alpine_guest_dir() {
  local euid="${NTFSMAC_TEST_EUID:-${EUID:-$(id -u)}}"
  if [[ "$euid" -ne 0 && -n "${NTFSMAC_GUEST_ARCHIVE_DIR:-}" ]]; then
    printf '%s\n' "$NTFSMAC_GUEST_ARCHIVE_DIR"
  else
    printf '%s\n' "$_RUNTIME_ALPINE_LIB_DIR/../guest"
  fi
}

_runtime_alpine_guest_lock_get() {
  awk -F= -v key="$2" '$1 == key { sub(/^[^=]*=/, ""); print; exit }' "$1"
}

# runtime_alpine_unpack_guest <home> — 0 = the shipped guest is now the current cache; 2 = a
# developer install with no built guest (marked online-setup-allowed: anylinuxfs's network first
# boot still works); a release install missing its guest is 1, never a download;
# 1 = a shipped guest failed a check (fails closed: never a silent network fallback). Unpacks as
# the user into a temp dir in the profile folder, checks it like anylinuxfs would, then renames
# it into place (same volume, atomic). Nothing is left behind on failure.
runtime_alpine_unpack_guest() {
  local home="$1" dir archive lock want_sum want_version sum profile base tmp
  dir="$(runtime_alpine_guest_dir)"
  archive="$dir/guest.tar.xz"
  lock="$dir/guest.lock"
  if [[ ! -e "$archive" && ! -e "$lock" ]]; then
    # Only a developer install (a checkout with no built guest; install.sh writes the marker)
    # may let anylinuxfs set the guest up online. A release install always ships the guest, so
    # one that is missing is damaged: never download a replacement.
    if [[ -f "$dir/online-setup-allowed" && ! -L "$dir/online-setup-allowed" ]]; then
      return 2
    fi
    echo "mount: FATAL — the bundled guest is missing and ntfsgo never downloads one (reinstall ntfsgo)" >&2
    return 1
  fi
  if [[ ! -f "$archive" || -L "$archive" || ! -f "$lock" || -L "$lock" ]]; then
    echo "mount: FATAL — the bundled guest is incomplete (reinstall ntfsgo)" >&2
    return 1
  fi
  want_sum="$(_runtime_alpine_guest_lock_get "$lock" GUEST_ARCHIVE_SHA256)"
  want_version="$(_runtime_alpine_guest_lock_get "$lock" GUEST_RUNTIME_VERSION)"
  if [[ "$want_version" != "$ALPINE_RUNTIME_VERSION" ]]; then
    echo "mount: FATAL — the bundled guest was built for a different ntfsgo runtime (reinstall ntfsgo)" >&2
    return 1
  fi
  sum="$(shasum -a 256 "$archive" 2>/dev/null | cut -d' ' -f1)"
  if [[ ! "$want_sum" =~ ^[0-9a-f]{64}$ || "$sum" != "$want_sum" ]]; then
    echo "mount: FATAL — the bundled guest does not match its recorded sha256 (reinstall ntfsgo)" >&2
    return 1
  fi

  profile="$(runtime_alpine_profile_dir "$home")"
  base="$(runtime_alpine_cache_path "$home")"
  if [[ -e "$base" || -L "$base" ]]; then
    echo "mount: FATAL — refusing to unpack the bundled guest over an existing cache" >&2
    return 1
  fi
  tmp="$(_runtime_alpine_as_owner "$home" /usr/bin/mktemp -d "$profile/.unpack-XXXXXX")" || return 1
  if _runtime_alpine_as_owner "$home" /usr/bin/tar -x --xattrs -f "$archive" -C "$tmp" \
      && [[ "$(runtime_alpine_dir_state "$tmp")" == initialized ]] \
      && _runtime_alpine_as_owner "$home" /bin/mv "$tmp" "$base"; then
    return 0
  fi
  _runtime_alpine_as_owner "$home" /bin/rm -rf -- "$tmp" || true
  echo "mount: FATAL — the bundled guest could not be unpacked into a complete guest (reinstall ntfsgo)" >&2
  return 1
}

# Prepares only the application-owned cache immediately before a mount. An incompatible cache is
# moved aside, never overwritten; superseded caches are removed only once the current one is verified
# complete and no VM runs (runtime_alpine_cleanup_superseded). New caches are left untouched until mount
# initialization, so merely installing, diagnosing, or opening Settings never forces a download.
runtime_alpine_prepare_cache() {
  local runtime_home="${1:-}" state base
  if [[ -z "$runtime_home" ]]; then
    runtime_home="$(runtime_alpine_resolve_home)"
  fi
  runtime_alpine_use_dirs "$runtime_home" || return 1
  state="$(runtime_alpine_cache_state "$runtime_home")" || return 1
  base="$(runtime_alpine_cache_path "$runtime_home")"

  case "$state" in
    initialized)
      echo "mount: reusing pinned Alpine runtime ${ALPINE_RUNTIME_TAG} (${ALPINE_RUNTIME_DIGEST})" >&2
      runtime_alpine_cleanup_superseded "$runtime_home" || true
      ;;
    not_initialized|mismatch|incomplete|invalid)
      if [[ "$state" == mismatch || "$state" == incomplete || "$state" == invalid ]]; then
        runtime_alpine_preserve_cache "$base" || return 1
      fi
      local unpack=0
      runtime_alpine_unpack_guest "$runtime_home" || unpack=$?
      case "$unpack" in
        0)
          echo "mount: set up the bundled guest (Alpine ${ALPINE_RUNTIME_TAG}, offline)" >&2
          runtime_alpine_cleanup_superseded "$runtime_home" || true
          ;;
        2)
          # No guest shipped with this tree (source checkout): anylinuxfs's own first boot.
          case "$state" in
            not_initialized)
              echo "mount: first run — downloading and initializing pinned Alpine ${ALPINE_RUNTIME_TAG} (one-time, ~1-2 min)..." >&2
              ;;
            *)
              echo "mount: initializing pinned Alpine ${ALPINE_RUNTIME_TAG}; interrupted runs can be retried without touching preserved caches" >&2
              ;;
          esac
          ;;
        *) return 1 ;;
      esac
      ;;
    *)
      echo "mount: FATAL — unknown Alpine runtime cache state" >&2
      return 1
      ;;
  esac
}
