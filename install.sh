#!/bin/bash
# install.sh — 2-install-sh (PLAN.md §6, L4, L7, L10).
#
# Prepare a complete runtime on fresh inodes in a private sibling directory.
# Publish it with one macOS rename so a failed upgrade leaves the old tree intact.
set -uo pipefail

NTFSMAC_REPO="${NTFSMAC_REPO:-Tigatron/ntfsmac}"
REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)"
PREFIX="${NTFSMAC_PREFIX:-/usr/local/ntfsgo}"
# Already-on-PATH convenience symlink (`ntfsgo` works with zero manual PATH setup) — a plain
# dir, never a shell-rc edit, so it works in every new shell immediately, unlike appending to
# .zshrc/.bash_profile which only takes effect after a reload and guesses at the user's shell.
PATH_SYMLINK="${NTFSMAC_PATH_SYMLINK:-/usr/local/bin/ntfsgo}"

refuse_non_arm64() {
  local arch
  arch="$(uname -m)"
  if [[ "$arch" != "arm64" ]]; then
    echo "install.sh: HARD-STOP — ntfsgo requires Apple Silicon (arm64), detected '$arch' (L7)" >&2
    return 1
  fi
}

# insecure_prefix_component <path> [required_uid=0] [stop_at] — prints the first component of
# <path> (itself if it exists, then each ancestor up to /) that is a symlink, not a directory, not
# owned by required_uid, or group/other-writable; returns 1. Prints nothing and returns 0 when the
# chain is clean. Missing components are skipped (the prefix may not exist yet). `stop_at` (tests
# only) ends the walk before that directory. Mirrors the helper's `insecurePathComponent` (audit F7).
insecure_prefix_component() {
  local p="$1" required_uid="${2:-0}" stop_at="${3:-}" owner mode
  while :; do
    [[ -n "$stop_at" && "$p" == "$stop_at" ]] && break
    if [[ -L "$p" ]]; then
      printf '%s\n' "$p"
      return 1
    fi
    if [[ -e "$p" ]]; then
      if [[ ! -d "$p" ]] || ! read -r owner mode < <(/usr/bin/stat -f '%u %Lp' "$p"); then
        printf '%s\n' "$p"
        return 1
      fi
      if [[ "$owner" != "$required_uid" ]] || (( (8#$mode & 8#022) != 0 )); then
        printf '%s\n' "$p"
        return 1
      fi
    fi
    [[ "$p" == "/" ]] && break
    p="$(dirname -- "$p")"
  done
  return 0
}

# refuse_insecure_prefix — as root with the default prefix, every existing component of $PREFIX
# must be root-owned, not group/other-writable and not a symlink. Otherwise a user who can write
# /usr/local (Intel-era Homebrew) could pre-seed or later swap the tree root executes (audit F7).
# An explicit NTFSMAC_PREFIX is a developer/test choice and is not checked. Never fixes ownership
# itself — it prints the command instead.
refuse_insecure_prefix() {
  [[ -n "${NTFSMAC_PREFIX:-}" ]] && return 0
  install_is_root || return 0
  local offending
  if ! offending="$(insecure_prefix_component "$PREFIX" 0)"; then
    echo "install.sh: HARD-STOP — $offending is not a root-owned, non-writable real directory, so files" >&2
    echo "  under $PREFIX could be replaced by a non-root user before root runs them." >&2
    echo "  Fix it, then re-run: sudo chown root:wheel '$offending' && sudo chmod go-w '$offending'" >&2
    echo "  (if it is a symlink, replace it with a real root-owned directory)" >&2
    return 1
  fi
}

verify_signature() {
  local bin="$1"
  if ! /usr/bin/codesign --verify --strict --all-architectures "$bin" >/dev/null 2>&1; then
    echo "install.sh: HARD-STOP — $bin failed signature verification, refusing to enable" >&2
    return 1
  fi
}

strip_quarantine() {
  xattr -d com.apple.quarantine "$1" >/dev/null 2>&1 || true
}

# Destinations are new files inside the private stage. Bundles contain compressed
# tools, standalone releases ship the same files uncompressed. Never execute them.
install_runtime_file() {
  local source="$1" destination="$2" format
  if [[ -f "$source" && ! -L "$source" ]]; then
    /bin/cp -X "$source" "$destination" || return 1
  elif [[ -f "$source.gz" && ! -L "$source.gz" ]]; then
    /usr/bin/gzip -dc -- "$source.gz" > "$destination" || return 1
  else
    echo "install.sh: HARD-STOP — missing runtime tool: $source" >&2
    return 1
  fi
  chmod 755 "$destination" || return 1
  strip_quarantine "$destination"
  format="$(LC_ALL=C /usr/bin/file -b "$destination")" || return 1
  case "${source##*/}" in
    anylinuxfs|vmnet-helper|init-rootfs)
      if [[ "$format" != *"Mach-O 64-bit executable arm64"* ]]; then
        echo "install.sh: HARD-STOP — $source must be an arm64 Mach-O executable" >&2
        return 1
      fi
      verify_signature "$destination" || return 1
      ;;
    vmproxy)
      if [[ "$format" != 'ELF 64-bit LSB '*executable*'ARM aarch64'* ]]; then
        echo "install.sh: HARD-STOP — $source must be an ELF 64-bit ARM aarch64 executable" >&2
        return 1
      fi
      ;;
    *) return 1 ;;
  esac
}

install_binaries() {
  mkdir -p "$PREFIX/bin" "$PREFIX/libexec" || return 1

  install_runtime_file "$REPO_ROOT/vendor/bin/anylinuxfs" "$PREFIX/bin/anylinuxfs" || return 1

  local bin
  for bin in vmnet-helper vmproxy init-rootfs; do
    install_runtime_file "$REPO_ROOT/vendor/bin/$bin" "$PREFIX/libexec/$bin" || return 1
  done
  # gvproxy is no longer shipped (mounts are vmnet-only); drop the copy older installs left.
  rm -f "$PREFIX/libexec/gvproxy"

  if [[ -f "$REPO_ROOT/vendor/kernel/Image" ]]; then
    cp "$REPO_ROOT/vendor/kernel/Image" "$PREFIX/libexec/Image" || return 1
  fi
  # Image-4K is no longer shipped (see build/fetch-prebuilt.sh); drop the copy older installs left.
  rm -f "$PREFIX/libexec/Image-4K"

  # modules.squashfs goes in $PREFIX/lib, not $PREFIX/libexec: init-rootfs's own
  # copyLinuxModules() reads it from prefixDir/lib/modules.squashfs (real path, read
  # from vendor/src/anylinuxfs/init-rootfs/main.go — confirmed the only consumer).
  if [[ -f "$REPO_ROOT/vendor/kernel/modules.squashfs" ]]; then
    mkdir -p "$PREFIX/lib" || return 1
    cp "$REPO_ROOT/vendor/kernel/modules.squashfs" "$PREFIX/lib/modules.squashfs" || return 1
  fi
}

# verify_guest — the guest every release ships (T16c): vendor/guest/guest.tar.xz plus its
# build/guest.lock (sha256 + runtime version), installed to libexec/ntfsmac/guest/ where
# runtime-alpine.sh unpacks it offline on the first mount. Prints "bundled" or "none". A source
# checkout without a built guest installs none (anylinuxfs's network first boot stays available);
# half a guest, or an archive that doesn't match its lock, is a HARD-STOP.
verify_guest() {
  local archive="$REPO_ROOT/vendor/guest/guest.tar.xz" lock="$REPO_ROOT/build/guest.lock" want sum
  # A git checkout has the committed build/guest.lock but no archive (it's git-ignored) until
  # build/build-guest.sh runs. Release trees have no .git, so the half-guest HARD-STOP below holds.
  if [[ ! -e "$archive" && ( ! -e "$lock" || -d "$REPO_ROOT/.git" ) ]]; then
    if [[ -e "$lock" ]]; then
      echo "install.sh: no built guest in this checkout (run build/build-guest.sh to bundle one); the first mount downloads it" >&2
    fi
    echo none
    return 0
  fi
  if [[ ! -f "$archive" || ! -f "$lock" ]]; then
    echo "install.sh: HARD-STOP — the guest archive and build/guest.lock must ship together" >&2
    return 1
  fi
  # A valid checksum can still describe an upstream archive. Check the runtime before
  # deleting the previous installation or resetting the shared user cache.
  source "$REPO_ROOT/build/lib/lock.sh" || return 1
  source "$REPO_ROOT/cli/lib/runtime-alpine.sh" || return 1
  runtime_alpine_load || return 1
  if [[ "$(_runtime_alpine_guest_lock_get "$lock" GUEST_RUNTIME_VERSION)" != "$ALPINE_RUNTIME_VERSION" ]]; then
    echo "install.sh: HARD-STOP — guest runtime version mismatch. Rebuild the ntfsgo guest." >&2
    return 1
  fi
  want="$(_runtime_alpine_guest_lock_get "$lock" GUEST_ARCHIVE_SHA256)"
  sum="$(shasum -a 256 "$archive" | cut -d' ' -f1)"
  if [[ ! "$want" =~ ^[0-9a-f]{64}$ || "$sum" != "$want" ]]; then
    echo "install.sh: HARD-STOP — the guest archive does not match the sha256 in build/guest.lock" >&2
    return 1
  fi
  echo bundled
}

install_guest() {
  local dest="$PREFIX/libexec/ntfsmac/guest"
  mkdir -p "$dest" || return 1
  if [[ "$1" == none ]]; then
    printf 'developer install without a built guest\n' > "$dest/online-setup-allowed" || return 1
  else
    install -m 644 "$REPO_ROOT/vendor/guest/guest.tar.xz" "$dest/guest.tar.xz" || return 1
    install -m 644 "$REPO_ROOT/build/guest.lock" "$dest/guest.lock" || return 1
  fi
}

install_cli() {
  local target="${1:-$PREFIX}" libexec
  mkdir -p "$PREFIX/libexec/ntfsmac/commands" "$PREFIX/libexec/ntfsmac/lib" "$PREFIX/libexec/ntfsmac/pf" || return 1
  cp "$REPO_ROOT"/cli/commands/*.sh "$PREFIX/libexec/ntfsmac/commands/" || return 1
  cp "$REPO_ROOT"/cli/lib/*.sh "$PREFIX/libexec/ntfsmac/lib/" || return 1
  cp "$REPO_ROOT"/cli/pf/*.tmpl "$PREFIX/libexec/ntfsmac/pf/" || return 1

  # resources/Info.plist is the single product-version source. Keep an exact snapshot beside the
  # installed resolver so CLI-only/Homebrew installs do not depend on an app bundle or duplicate
  # release/build constants in shell code.
  if [[ ! -r "$REPO_ROOT/resources/Info.plist" ]]; then
    echo "install.sh: HARD-STOP — canonical product metadata missing: $REPO_ROOT/resources/Info.plist" >&2
    return 1
  fi
  cp "$REPO_ROOT/resources/Info.plist" "$PREFIX/libexec/ntfsmac/lib/product-info.plist" || return 1

  cp "$REPO_ROOT/build/lib/lock.sh" "$PREFIX/libexec/ntfsmac/lib/lock.sh" || return 1
  cp "$REPO_ROOT/build/sources.lock" "$PREFIX/libexec/ntfsmac/sources.lock" || return 1
  /usr/bin/plutil -lint "$PREFIX/libexec/ntfsmac/lib/product-info.plist" >/dev/null || return 1

  chmod 755 "$PREFIX"/libexec/ntfsmac/commands/*.sh "$PREFIX"/libexec/ntfsmac/lib/*.sh || return 1

  local f
  for f in "$PREFIX"/libexec/ntfsmac/commands/*.sh "$PREFIX"/libexec/ntfsmac/lib/*.sh; do
    /bin/bash -n "$f" || return 1
    strip_quarantine "$f"
  done

  # The final path is data, even when a developer prefix includes shell metacharacters.
  printf -v libexec '%q' "$target/libexec/ntfsmac" || return 1
  cat > "$PREFIX/bin/ntfsgo" <<DISPATCH || return 1
#!/bin/bash
# Generated by install.sh — dispatches to \$PREFIX/libexec/ntfsmac/commands/*.sh.
set -u
LIBEXEC=$libexec

print_help() {
  cat <<'HELP'
usage: ntfsgo <command> [args...]

commands:
  mount [device] [mount_point]       Mount an NTFS / ext drive (omit device to pick from a list).
                                      Flags: --preserve-private-relay, --fs-driver ntfs-3g|ntfs3, --read-only
  unmount [device|mount_point]       Unmount a drive (omit to pick from active mounts)
  diagnose [--json]                  Read-only health check
  uninstall [--force] [--keep-cache] Remove the CLI and shared guest, settings and logs
  help                               Show this message

'ntfsgo uninstall --help' shows uninstall's flags in detail.
HELP
}

sub="\${1:-}"
[[ \$# -gt 0 ]] && shift
case "\$sub" in
  mount) exec "\$LIBEXEC/commands/mount.sh" "\$@" ;;
  unmount) exec "\$LIBEXEC/commands/unmount.sh" "\$@" ;;
  diagnose) exec "\$LIBEXEC/commands/diagnose.sh" "\$@" ;;
  uninstall) exec "\$LIBEXEC/commands/uninstall.sh" "\$@" ;;
  help | --help | -h | "") print_help; exit 0 ;;
  *) echo "ntfsgo: unknown command '\$sub'" >&2; print_help >&2; exit 1 ;;
esac
DISPATCH
  /bin/bash -n "$PREFIX/bin/ntfsgo" || return 1
  chmod 755 "$PREFIX/bin/ntfsgo" || return 1
  strip_quarantine "$PREFIX/bin/ntfsgo"
}

link_into_path() {
  local symlink_dir
  symlink_dir="$(dirname "$PATH_SYMLINK")"
  if [[ -e "$PATH_SYMLINK" || -L "$PATH_SYMLINK" ]]; then
    if [[ ! -L "$PATH_SYMLINK" || "$(readlink "$PATH_SYMLINK")" != "$PREFIX/bin/ntfsgo" ]]; then
      echo "install.sh: WARN — leaving unrelated $PATH_SYMLINK in place" >&2
      return 0
    fi
  fi
  mkdir -p "$symlink_dir" 2>/dev/null
  if ln -sf "$PREFIX/bin/ntfsgo" "$PATH_SYMLINK" 2>/dev/null; then
    echo "install.sh: linked $PATH_SYMLINK -> $PREFIX/bin/ntfsgo (already on PATH)"
  else
    echo "install.sh: WARN — could not create $PATH_SYMLINK, add $PREFIX/bin to PATH manually" >&2
  fi
}

resolve_target_user() {
  if [[ -n "${NTFSMAC_TARGET_USER:-}" ]]; then
    printf '%s\n' "$NTFSMAC_TARGET_USER"
    return 0
  fi
  if [[ -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
    printf '%s\n' "$SUDO_USER"
    return 0
  fi
  local console_user
  console_user="$(stat -f '%Su' /dev/console 2>/dev/null || true)"
  if [[ -n "$console_user" && "$console_user" != "root" ]]; then
    printf '%s\n' "$console_user"
    return 0
  fi
  id -un 2>/dev/null || whoami 2>/dev/null || echo "root"
}

resolve_target_home() {
  local target_user="${1:-}"
  if [[ -n "${NTFSMAC_TARGET_HOME:-}" ]]; then
    printf '%s\n' "$NTFSMAC_TARGET_HOME"
    return 0
  fi
  if [[ -n "$target_user" && "$target_user" != "root" ]]; then
    local home_dir
    home_dir="$(dscl . -read "/Users/$target_user" NFSHomeDirectory 2>/dev/null | sed -n 's/^NFSHomeDirectory:[[:space:]]*//p' || true)"
    if [[ -n "$home_dir" && -d "$home_dir" ]]; then
      printf '%s\n' "$home_dir"
      return 0
    fi
    if [[ -d "/Users/$target_user" ]]; then
      printf '/Users/%s\n' "$target_user"
      return 0
    fi
  fi
  if [[ -n "${HOME:-}" ]]; then
    printf '%s\n' "$HOME"
    return 0
  fi
  cd ~ 2>/dev/null && pwd || echo "/var/root"
}

# Shared guest, settings and logs for both entry points. Keep in step with
# cli/lib/runtime-alpine.sh's runtime_alpine_profile_dir / runtime_alpine_log_dir.
INSTALL_PRODUCT_DIR="ntfsgo"
install_profile_dir() { printf '%s/Library/Application Support/%s\n' "$1" "$INSTALL_PRODUCT_DIR"; }
install_log_dir() { printf '%s/Library/Logs/%s\n' "$1" "$INSTALL_PRODUCT_DIR"; }

# Updates reset only the shared ntfsgo guest. Leave settings and all other products alone.
wipe_anylinuxfs_store() {
  local home="$1" user="$2" profile
  [[ -n "$home" ]] || return 0
  profile="$(install_profile_dir "$home")"
  [[ -d "$profile" && ! -L "$profile" ]] || return 0
  if [[ $EUID -eq 0 && "$user" != root ]]; then
    sudo -u "$user" /bin/rm -rf -- "$profile"/alpine-* 2>/dev/null || true
  else
    /bin/rm -rf -- "$profile"/alpine-* 2>/dev/null || true
  fi
}

# refuse_while_mounted — D10: never replace a runtime underneath a live mount.
refuse_while_mounted() {
  local mounts
  if ! mounts="$(mount -t nfs 2>/dev/null)"; then
    echo "install.sh: HARD-STOP — cannot read the NFS mount table" >&2
    return 1
  fi
  if [[ -n "$mounts" ]]; then
    echo "install.sh: HARD-STOP — an NFS mount is active; unmount it (ntfsgo unmount) and re-run. Nothing was changed." >&2
    return 1
  fi
}

# The prefix may also contain unrelated entries. Copy only those into the new
# tree, without following links or applying runtime ownership changes to them.
preserve_other_files() (
  local old="$1" dest="$2" dir path rel
  shopt -s nullglob dotglob
  for dir in '' bin/ lib/ libexec/; do
    for path in "$old/$dir"*; do
      rel="${path#"$old/"}"
      case "$rel" in
        bin|lib|libexec|bin/ntfsgo|bin/anylinuxfs|lib/modules.squashfs|libexec/ntfsmac|\
        libexec/vmnet-helper|libexec/vmproxy|libexec/init-rootfs|libexec/Image|libexec/Image-4K|libexec/gvproxy) continue ;;
      esac
      mkdir -p "$dest/$dir" || return 1
      [[ ! -e "$dest/$rel" && ! -L "$dest/$rel" ]] || return 1
      /bin/cp -pRP "$path" "$dest/$rel" || return 1
    done
  done
)

stage_runtime() (
  # Keep the mktemp parent private while preparing final directory modes.
  umask 022
  local PREFIX="$1" target="$2" product="$3" guest="$4" file
  install_guest "$guest" || return 1
  install_binaries || return 1
  install_cli "$target" || return 1
  if [[ "$product" == app ]]; then
    printf 'app\n' > "$PREFIX/libexec/ntfsmac/product" || return 1
  fi
  # A glob still succeeds if only one required library was omitted from the bundle.
  for file in commands/{mount,unmount,diagnose,uninstall}.sh \
    lib/{install-tree-check,interactive-select,list-drives,list-for-app,lock,mount-table,nfs-mount}.sh \
    lib/{pf-anchor,pf-teardown,resolve-vendor-bin,route-guard,run-with-progress,runtime-alpine}.sh \
    lib/{security-status,security-transaction,validate-device,version,vm-sizing}.sh \
    pf/ntfsmac.anchor.tmpl sources.lock; do
    [[ -s "$PREFIX/libexec/ntfsmac/$file" ]] || { echo "install.sh: missing $file" >&2; return 1; }
  done
  for file in libexec/Image lib/modules.squashfs; do
    if [[ -e "$target/$file" && ! -s "$PREFIX/$file" ]]; then
      echo "install.sh: HARD-STOP — upgrade would remove $file" >&2
      return 1
    fi
  done
  if [[ $EUID -eq 0 ]]; then
    chown -R root:wheel "$PREFIX" || return 1
  fi
  chmod -R u=rwX,go=rX "$PREFIX" || return 1
  preserve_other_files "$target" "$PREFIX" || return 1
)

# macOS mv cannot atomically replace a nonempty directory. Call renamex_np
# through the system JavaScript bridge with paths as data. RENAME_SWAP (2)
# leaves the old runtime in the private stage. RENAME_EXCL (4) creates a new
# install only if the destination is still absent. Never fall back to deletion.
publish_runtime() {
  local previous="$2" flags=4
  if [[ "$previous" != absent ]]; then
    if [[ -L "$PREFIX" || ! -d "$PREFIX" || "$(/usr/bin/stat -f '%d:%i' "$PREFIX")" != "$previous" ]]; then
      echo "install.sh: HARD-STOP — installation directory changed during staging" >&2
      return 1
    fi
    flags=2
  fi
  /usr/bin/osascript -l JavaScript - "$1" "$PREFIX" "$flags" <<'JXA'
function run(args) {
  ObjC.bindFunction('renamex_np', ['int', ['char *', 'char *', 'unsigned int']])
  if ($.renamex_np(args[0], args[1], Number(args[2])) !== 0) {
    throw Error('install.sh: atomic runtime publication failed')
  }
}
JXA
}

# True when running as root. NTFSMAC_INSTALL_ASSUME_ROOT=1 is a test seam that can only make the
# script *stricter* (extra checks, writes dropped to the target user); sudo's env_reset strips it.
install_is_root() {
  [[ $EUID -eq 0 || "${NTFSMAC_INSTALL_ASSUME_ROOT:-}" == "1" ]]
}

setup_alpine_environment() {
  if [[ "${NTFSMAC_SKIP_RUNTIME_INIT:-}" == "1" ]]; then
    return 0
  fi

  local target_user="${1:-}"
  local target_home="${2:-}"

  echo "install.sh: setting up microVM environment and installing Alpine runtime (takes ~1-2 min)..."

  local target_uid target_gid
  target_uid="$(id -u "$target_user" 2>/dev/null || echo "501")"
  target_gid="$(id -g "$target_user" 2>/dev/null || echo "20")"

  local profile_dir log_dir
  profile_dir="$(install_profile_dir "$target_home")"
  log_dir="$(install_log_dir "$target_home")"

  local anylinuxfs_bin="${NTFSMAC_ANYLINUXFS_BIN:-$PREFIX/bin/anylinuxfs}"
  if [[ -x "$anylinuxfs_bin" ]]; then
    if [[ $EUID -eq 0 && "$target_user" != "root" ]]; then
      sudo -u "$target_user" \
        HOME="$target_home" \
        NTFSMAC_PROFILE_DIR="$profile_dir" \
        NTFSMAC_LOG_DIR="$log_dir" \
        "$anylinuxfs_bin" init || {
        echo "install.sh: WARN — anylinuxfs init encountered an issue (runtime will initialize on first mount)" >&2
        return 0
      }
    else
      SUDO_USER="$target_user" \
      SUDO_UID="$target_uid" \
      SUDO_GID="$target_gid" \
      HOME="$target_home" \
      NTFSMAC_PROFILE_DIR="$profile_dir" \
      NTFSMAC_LOG_DIR="$log_dir" \
      "$anylinuxfs_bin" init || {
        echo "install.sh: WARN — anylinuxfs init encountered an issue (runtime will initialize on first mount)" >&2
        return 0
      }
    fi
  fi

  # No `chown -R` of the profile folder here (audit F2): that tree is user-writable, and macOS lets a
  # user hardlink root-owned files into it, so a root recursive chown would hand those files to
  # the user. `anylinuxfs init` above already runs as the target user, so its output is theirs.

  echo "install.sh: environment setup complete — Alpine Linux runtime is ready."
}

main() {
  # Self-elevate to root: the privileged helper and system rely on root:wheel ownership and
  # strict non-writability for security. Only tests opt out via NTFSMAC_SKIP_ROOT_CHECK=1.
  if [[ "${NTFSMAC_SKIP_ROOT_CHECK:-}" != "1" && $EUID -ne 0 ]]; then
    exec sudo -k "$0" "$@"
  fi

  # `--no-path-link`: the GUI's privileged helper runs this same script (already root, via
  # `HelperService.stageCLI`) to stage the CLI in the background on first helper install — per
  # explicit product decision, a GUI-only install must not expose `ntfsgo` on a Terminal PATH
  # the user never asked for. Standalone/tap installs (no flag) keep the symlink unchanged.
  local skip_link=""
  # `--product app --prefix <runtime>` is how the GUI's helper stages its own runtime tree,
  # separate from the CLI binaries. Both share the per-user profile and logs.
  local product="cli"
  local i=1
  while [[ $i -le $# ]]; do
    local arg="${!i}"
    case "$arg" in
      --no-path-link)
        skip_link=1
        ;;
      --product)
        i=$((i + 1))
        product="${!i:-}"
        ;;
      --prefix)
        i=$((i + 1))
        PREFIX="${!i:-}"
        if [[ "$PREFIX" != /* ]]; then
          echo "install.sh: HARD-STOP — --prefix needs an absolute path; nothing installed" >&2
          exit 1
        fi
        ;;
    esac
    i=$((i + 1))
  done

  case "$product" in
    cli) ;;
    app)
      skip_link=1
      ;;
    *)
      echo "install.sh: HARD-STOP — --product must be cli or app; nothing installed" >&2
      exit 1
      ;;
  esac

  refuse_non_arm64 || exit 1
  PREFIX="${PREFIX%/}"
  if [[ "$PREFIX" == / || "$PREFIX" != /* || "$PREFIX/" == *'/../'* || "$PREFIX/" == *'/./'* || "$PREFIX" == *'//'* ]]; then
    echo "install.sh: HARD-STOP — invalid installation prefix" >&2
    exit 1
  fi
  refuse_insecure_prefix || exit 1
  local dir
  for dir in "$PREFIX" "$PREFIX/bin" "$PREFIX/lib" "$PREFIX/libexec" "$PREFIX/libexec/ntfsmac"; do
    if [[ -L "$dir" || ( -e "$dir" && ! -d "$dir" ) ]]; then
      echo "install.sh: HARD-STOP — unsafe installation directory '$dir'" >&2
      exit 1
    fi
  done
  if [[ -L "$PREFIX/bin/ntfsgo" || ( -e "$PREFIX/libexec/ntfsmac/commands" && ! -f "$PREFIX/bin/ntfsgo" ) ]]; then
    echo "install.sh: HARD-STOP — another installation owns '$PREFIX'" >&2
    exit 1
  fi
  refuse_while_mounted || exit 1
  local guest parent stage previous=absent
  if [[ -d "$PREFIX" ]]; then
    previous="$(/usr/bin/stat -f '%d:%i' "$PREFIX")" || exit 1
  fi
  guest="$(verify_guest)" || exit 1
  parent="$(dirname -- "$PREFIX")" || exit 1
  mkdir -p "$parent" || exit 1
  stage="$(mktemp -d "$parent/.ntfsgo-install.XXXXXXXX")" || exit 1
  trap '/bin/rm -rf -- "$stage"' EXIT
  trap 'exit 1' HUP INT TERM
  stage_runtime "$stage/runtime" "$PREFIX" "$product" "$guest" || exit 1
  refuse_while_mounted || exit 1
  # Do not report an interrupted upgrade after the atomic exchange has succeeded.
  trap '' HUP INT TERM
  publish_runtime "$stage/runtime" "$previous" || exit 1
  /bin/rm -rf -- "$stage" || echo "install.sh: WARN — could not remove the old runtime in $stage" >&2
  trap - EXIT HUP INT TERM

  [[ -z "$skip_link" ]] && link_into_path

  local target_user target_home
  target_user="$(resolve_target_user)"
  target_home="$(resolve_target_home "$target_user")"

  wipe_anylinuxfs_store "$target_home" "$target_user"
  if [[ "$guest" == bundled ]]; then
    echo "install.sh: bundled guest installed — the first mount sets it up offline"
  else
    setup_alpine_environment "$target_user" "$target_home"
  fi

  echo "install.sh: installed to $PREFIX (NTFSMAC_REPO=$NTFSMAC_REPO)"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
