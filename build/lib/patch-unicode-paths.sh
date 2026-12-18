#!/bin/bash
# Apply build/lib/unicode-paths.patch to the temporary host anylinuxfs build copy
# only (never the pinned vendor/src/anylinuxfs submodule at ANYLINUXFS_COMMIT).
#
# Ordering: must run AFTER patch-unplug-watch.sh, which supplies the strict
# ntfsmac_source_bsd_name() validator reused by ntfsmac_export_alias().
#
# Upstream vs ntfsmac-specific hunks (for future pin updates / removal):
#   - Upstreamable generic fixes (drop once merged into pinned nohajc/anylinuxfs):
#     diskutil/mod.rs (Unicode scalar truncation), diskutil/darwin.rs (single-pass
#     file: URL decode), fsutil.rs & cmd_mount.rs (direct mount/unmount/open argv
#     and propagating non-zero unmount exits across parallel_unmount_recursive).
#   - Product-specific workaround (retain while macOS NFS rejects non-ASCII export
#     paths or vmproxy parses positional mount names without `--`):
#     cmd_mount.rs / settings.rs / vm.rs (ASCII `/mnt/ntfsmac-<disk>` export alias
#     separated from the literal macOS local mount point).
patch_anylinuxfs_unicode_paths() (
  local cache_dir="$1" patch_file
  patch_file="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/unicode-paths.patch" || return 1
  cd -P -- "$cache_dir" || return 1
  if [[ -e .git || -L anylinuxfs || -L anylinuxfs/src || ! -f anylinuxfs/src/cmd_mount.rs ]]; then
    echo "build-all: HARD-STOP — expected a plain anylinuxfs build copy for Unicode patch" >&2
    return 1
  fi
  # A custom build cache may be nested inside a Git repository. Never let
  # git apply discover that outer worktree or silently skip all the files.
  GIT_CEILING_DIRECTORIES="$(cd .. && pwd -P)" || return 1
  export GIT_CEILING_DIRECTORIES
  if git apply --no-index --reverse --check "$patch_file" 2>/dev/null; then
    return 0
  fi
  git apply --no-index --check "$patch_file" && git apply --no-index "$patch_file" || {
    echo "build-all: HARD-STOP — anylinuxfs Unicode patch no longer matches the pinned source" >&2
    return 1
  }
)
