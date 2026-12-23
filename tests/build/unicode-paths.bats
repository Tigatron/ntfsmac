#!/usr/bin/env bats
# Host-only regression. Never build/boot a VM or touch an actual disk.

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  VENDOR="$ROOT/vendor/src/anylinuxfs"
  [[ -f "$VENDOR/anylinuxfs/src/cmd_mount.rs" ]] || skip "initialize the pinned anylinuxfs submodule"
  WORK="$BATS_TEST_TMPDIR/构建 缓存"
  mkdir -p "$WORK/anylinuxfs"
  cp -R "$VENDOR/anylinuxfs/src" "$WORK/anylinuxfs/"
  source "$ROOT/build/lib/patch-unicode-paths.sh"
}

@test "Unicode host patch applies exactly once in a Chinese build path" {
  local src="$WORK/anylinuxfs/src"
  patch_anylinuxfs_unicode_paths "$WORK"
  patch_anylinuxfs_unicode_paths "$WORK"
  [ "$(grep -c '^fn ntfsmac_export_alias' "$src/cmd_mount.rs")" -eq 1 ]
  grep -Fq '.get(..7)' "$src/cmd_mount.rs"
  grep -Fq 'eq_ignore_ascii_case(b"ntfsgo-")' "$src/cmd_mount.rs"
  grep -Fq 'format!("ntfsgo-{id}")' "$src/cmd_mount.rs"
  grep -Fq 'ntfsmac_volume_path(&url)' "$src/diskutil/darwin.rs"
  grep -Fq 'let custom_mount_point = config.custom_mount_name().is_some()' "$src/vm.rs"
  grep -Fq 'pub ntfsmac_export_name: Option<String>' "$src/settings.rs"
  grep -Fq 'if s.chars().count() <= max_len' "$src/diskutil/mod.rs"
  ! grep -Fq 'ntfsmac_export_alias' "$VENDOR/anylinuxfs/src/cmd_mount.rs"
}

@test "Unicode host patch aborts on drift before writing any source file" {
  local src="$WORK/anylinuxfs/src"
  sed -i '' 's/if s.len() > max_len/if s.len() >= max_len/' "$src/diskutil/mod.rs"
  run patch_anylinuxfs_unicode_paths "$WORK"
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
  cmp "$src/cmd_mount.rs" "$VENDOR/anylinuxfs/src/cmd_mount.rs"
  cmp "$src/diskutil/darwin.rs" "$VENDOR/anylinuxfs/src/diskutil/darwin.rs"
}

@test "Unicode host patch refuses a checkout, not just the pinned submodule" {
  mkdir -p "$WORK/.git"
  run patch_anylinuxfs_unicode_paths "$WORK"
  [ "$status" -ne 0 ]
  [[ "$output" == *"HARD-STOP"* ]] || false
  cmp "$WORK/anylinuxfs/src/cmd_mount.rs" "$VENDOR/anylinuxfs/src/cmd_mount.rs"
}

@test "Unicode patch composes with the audited build pipeline and retains encoding defaults" {
  # Exercise actual copy-time source patches without running dependency
  # updates, cross compilation or changing either Cargo.lock.
  grep -Fq 'patch_anylinuxfs_unicode_paths "$CACHE_DIR" || return 1' "$ROOT/build/build-all.sh"
  source "$ROOT/build/lib/patch-unplug-watch.sh"
  source "$ROOT/build/lib/patch-profile-dir.sh"
  patch_anylinuxfs_unplug_watch "$WORK"
  patch_anylinuxfs_profile_dir "$WORK"
  patch_anylinuxfs_unicode_paths "$WORK"
  local src="$WORK/anylinuxfs/src"
  grep -Fq 'fn ntfsmac_source_bsd_name(' "$src/cmd_mount.rs"
  grep -Fq 'ntfsmac_export_alias(&mnt_dev_info, config.custom_mount_name())' "$src/cmd_mount.rs"
  grep -Fq 'append_mount_option_if_missing(&mut config.mount_options, "iocharset=utf8")' "$src/cmd_mount.rs"
  grep -Fq 'opts.insert("nfc".into()' "$src/fsutil.rs"
  grep -Fq 'if !cli.custom_mount_point' "$VENDOR/vmproxy/src/main.rs"
}
