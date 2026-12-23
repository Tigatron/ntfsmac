# Unicode Volume Labels and Mount Paths

This note documents how `ntfsgo` handles non-ASCII volume labels, spaces, parentheses, percent
sequences (`%20`), and literal backslash sequences (`\040`, `\134`) across the host `anylinuxfs`
build, CLI wrappers, and Swift GUI.

## Root causes addressed

1. **Host `anylinuxfs` (`build/lib/patch-unicode-paths.sh`, `build/lib/unicode-paths.patch`)**
   - **Label truncation panic**: `trunc_with_ellipsis` in `anylinuxfs/src/diskutil/mod.rs`
     sliced by UTF-8 byte index (`&s[..max_len - 3]`), panicking when a multibyte label crossed
     column width 23 (e.g. an 8-character CJK label occupies 24 UTF-8 bytes). The patch counts
     Unicode scalar values (`chars().count()`) and handles widths below 3 safely.
   - **Percent-encoded DiskArbitration URLs**: `DAVolumePath` is a `file:` URL; using
     `url.path()` left percent-encoded bytes (and double-encoded `%2520`) intact. The patch
     decodes local `file:` URLs once via `Url::to_file_path()` while rejecting remote hosts,
     invalid UTF-8, and NUL bytes.
   - **Non-ASCII, leading-hyphen, and reserved-prefix guest NFS export paths**: macOS's NFS
     client can fail on non-ASCII export paths
     ([anylinuxfs#84](https://github.com/nohajc/anylinuxfs/issues/84)), `vmproxy` parses the
     positional export name via `clap` (so a leading `-` such as `-DATA` or `--docs` would be
     rejected as an unknown flag), and `ntfsgo` reserves the `ntfsgo-` export prefix
     (case-insensitively) for internal per-device export aliases. For verified BSD disk sources
     whose volume label or custom mount basename is not safe single-component ASCII outside that
     reserved prefix, the guest exports `/mnt/ntfsgo-<diskNsM>` while the macOS mount point
     keeps the literal volume label or user-supplied path. Unsafe labels (empty, `.`, `..`,
     `-..`, `/`, `\`, `:`, Unicode `Cc` control characters) fall back to the BSD disk identifier
     while preserving format scalars such as `U+200D` ZWJ inside emoji labels.
   - **Literal argv execution, positional Finder handoff, and sanitized unmount failure
     propagation**: host `mount` and `diskutil unmount` pass mount paths as direct argv entries
     rather than interpolating paths into `sh -c "..."`, while the post-mount Finder `open`
     action keeps a fixed `sh -c` audio/open snippet and passes the mount path separately as
     positional parameter `$1` (`open "$1"`). The host mount log emits a fixed path-free message
     (`Mounting NFS share`). `parallel_unmount_recursive` still attempts all sibling submounts
     and the parent mount, aggregating any non-zero exit statuses or spawn errors (reporting
     only sanitized `ErrorKind` and optional `raw_os_error()`, never raw error text or user
     paths) instead of silently returning `Ok(())`.
   - **Patch provenance and removal boundary**: `build/lib/unicode-paths.patch` targets the
     pinned `vendor/src/anylinuxfs` commit in `build/sources.lock` (`8aa9ccd6504e`, `0.18.0`)
     at build-copy time only and must run after `build/lib/patch-unplug-watch.sh` (reusing
     `ntfsmac_source_bsd_name`). Generic upstreamable fixes (`diskutil/mod.rs`,
     `diskutil/darwin.rs`, `fsutil.rs`, literal argv/unmount propagation) can be dropped once
     landed in a future audited `anylinuxfs` pin; the ntfsgo-specific ASCII guest export alias
     (`cmd_mount.rs`, `settings.rs`, `vm.rs`) stays until upstream handles non-ASCII macOS NFS
     exports and leading-hyphen mount names natively.
   - **Unchanged boundaries**: `vendor/src/anylinuxfs` remains at the pinned commit in
     `build/sources.lock`, `build/guest.lock` and `vmproxy` are untouched (so encrypted volumes
     without a custom mount point still rely on `vmproxy`'s post-unlock label probe unless a
     custom mount point is supplied), `ntfs-3g` stays the default driver, `ntfs3` keeps
     `iocharset=utf8`, macOS NFS keeps `soft` and `nfc`, and privilege/XPC boundaries are
     unchanged.

2. **CLI mount table, diagnostics, security, and unmount (`cli/lib/mount-table.sh`,
   `cli/lib/list-drives.sh`, `cli/lib/security-transaction.sh`, `cli/commands/diagnose.sh`,
   `cli/commands/unmount.sh`, `tests/live/verify-nfs-transport.sh`)**
   - `mount(8)` lines are parsed from the right against the final parenthesized options group
     (`[^()]*`), and `anylinuxfs status` lines against upstream's non-empty options group
     (`[^()]+`) plus required `VM[...]` suffix, preserving spaces, parentheses, ` on `,
     ` from `, `%20`, and non-ASCII bytes in mount points.
   - `nfsstat -m` verification matches the exact literal `<path> from <source>` header without
     passing paths through `awk -v` (which interprets backslash escapes), requires an effective
     `-- Current mount parameters:` section proving `soft` (never `hard` or original-only flags),
     and fails closed on duplicate/conflicting headers or ambiguous `\040`/`\134` forms.
   - Shared ownership and path helpers in `cli/lib/mount-table.sh` (and matching strict IPv4
     checks in `cli/lib/route-guard.sh`) parse strict `<host>:/<export>` sources, cover both
     partitioned (`diskNsM.local`) and whole-disk (`diskN.local`, `diskN-1.local`) devices,
     require valid `/mnt/<name>` exports (no empty `/mnt/` or `.`/`..` traversal segments) for
     both `.local` and strict no-leading-zero `172.16.0.0/12` vmnet fallback IPs (and valid
     `/export/<name>` or `/mnt/<name>` for legacy `192.168.127.2`), enforce matching
     `ntfsgo-<dev>` export aliases (case-insensitively) on `.local` sources, and validate
     `/Volumes/` targets component-by-component so legitimate consecutive dots (`Photo..2026`)
     work while `.` / `..` traversal components fail closed. `cli/commands/diagnose.sh`,
     `tests/live/verify-nfs-transport.sh`, and `cli/lib/security-transaction.sh` share this
     strict IPv4 and export-shape validation; raw-IP `ntfsgo-<dev>` alias agreement is checked
     against the resolved session/status device in `security-transaction.sh`, `unmount.sh`, and
     the Swift GUI (`diagnose.sh` and `verify-nfs-transport.sh` inspect `mount`/`nfsstat`
     without querying `anylinuxfs status`).
   - `cli/lib/security-transaction.sh` validates a global one-to-one bijection across the
     `anylinuxfs status` snapshot using a strict line allowlist (requiring newline-terminated
     live command stdout when non-empty, accepting empty output, complete `/dev/disk*` rows
     matching upstream's exact `(..., mounted by <user>) VM[cpus: <N>, ram: <M> MiB]` grammar,
     or complete non-BSD upstream image rows including relative paths and paths with spaces,
     while rejecting truncated prefixes, parenthesized volume-name truncations even when the
     parentheses mimic options text, lines missing the `VM[...]` suffix, unrecognized lines,
     duplicate devices, or exact/canonical `UTF-8-MAC` path collisions via `iconv`) for forward
     lookup, reverse lookup, and `security_reconcile` (which aborts with `STATUS_INVALID`
     without teardown on invalid snapshots, and direct `unmount.sh` surfaces incomplete
     reconciliation as a non-fatal warning on stderr), verifies `.local` / vmnet `/mnt/<name>`
     source and session `ntfsgo-<dev>` export ownership, and ensures every rejection,
     unmeasured branch, or direct premount abort explicitly releases any pre-acquired
     `SECURITY_PREPARED_*` PF token and VPN bypass route (or persists retryable `notEnforced` /
     `PREMOUNT_CLEANUP_PENDING` state that `security-status.sh` preserves on read-back).
   - Interactive `ntfsgo unmount` takes one raw `mount` snapshot and one pre-prompt
     `anylinuxfs status` snapshot (validated once per snapshot) for all vmnet candidates
     (`.local` and raw `172.16/12` IPs), fails closed on non-zero `status` exit or truncated/
     malformed `/Volumes/` NFS lines, excludes unrelated third-party NAS mounts and unconfirmed
     raw-IP mounts (even when carrying an `ntfsgo-<dev>` export name) whenever active status
     rows exist, checks exact, octal-escaped, canonical `UTF-8-MAC`, space-in-export NAS, and
     parent/child sub-mount overlaps via `ntfsmac_paths_overlap`, binds confirmed mounts to
     their BSD device ID, unconditionally re-verifies the mount table and `status` after user
     selection, and reuses that post-selection identity for both `anylinuxfs unmount` and
     `security_teardown_session` without issuing a third pre-unmount `status` lookup.

3. **Swift GUI (`gui/Actions/FinderOpener.swift`, `gui/Actions/MountController.swift`,
   `gui/Actions/MountSnapshot.swift`)**
   - `FinderOpener` uses the observed mount point directly, removes format-string interpolation
     of paths in `NSLog`, parses all status entries before filtering so duplicate device rows or
     distinct devices sharing a raw or canonically equivalent path fail closed without opening
     Finder, refuses fallback to a label-derived path if another active device occupies that path
     (exact or NFC-equivalent), and matches Rust's `char::is_control`
     (`Unicode.GeneralCategory.control`) so ZWJ emoji labels are preserved on fallback.
   - `AnyLinuxFSStatusParser` and `NativeMountTableReader` preserve raw kernel strings without
     re-decoding literal `\040` backslashes, and `NativeMountTableReader.readNFSResult()` surfaces
     `getmntinfo` failures as `MOUNT_STATE_SOURCE_UNAVAILABLE` rather than a silent empty table.
   - `RealMountSnapshotProvider` distinguishes `.local` device sources (requiring valid
     `/mnt/<name>` exports and non-conflicting `ntfsgo-<dev>` aliases), strict `172.16.0.0/12`
     vmnet `/mnt/<name>` fallback sources (carrying an optional `ntfsgo-<dev>` export device),
     and third-party NAS or malformed `.local` sources. Positive pairing requires exact raw UTF-8
     byte equality and a compatible ntfsgo source (never a third-party NAS, non-`/mnt/`
     `172.16/12` export, or mismatched `ntfsgo-<dev>` alias), while Unicode NFC canonical
     equivalence is used negatively to detect NFC/NFD conflicts across `.local`, raw-IP, and
     third-party entries. Conflicts collapse to one row per device marked `isAmbiguous = true`
     with `warningCode = "MOUNT_STATE_AMBIGUOUS"` so `MountController` keeps the row unverified
     without triggering debounced external-unmount cleanup.
   - **Helper custom-path boundary**: `helper/HelperProtocol.swift` keeps its existing
     `isValidVolumesPath` metacharacter blocklist (e.g. parentheses and quotes remain disallowed
     in user-supplied custom `mountPoint` / path-based `unmount` XPC arguments; automatic volume
     labels and BSD device-ID unmounts are unaffected).

## Known limitation: single filename component length over NFSv3

NTFS permits up to 255 UTF-16 code units per filename component, whereas Linux VFS enforces
`NAME_MAX = 255` **UTF-8 bytes** per component (85 three-byte CJK characters = 255 bytes; 86 =
258 bytes; 63 four-byte emoji = 252 bytes; 64 = 256 bytes). Because `ntfsgo` exports NTFS
through a Linux microVM over NFSv3:

- Live verification on Apple Silicon macOS against physical NTFS hardware (`ntfs-3g` over
  vmnet NFSv3) confirmed that creating an 85-CJK-character filename (255 UTF-8 bytes) succeeds
  and survives unmount/cold remount, while creating an 86-CJK-character filename (258 UTF-8
  bytes) fails cleanly with `ENAMETOOLONG` (`errno=63`).
- Isolated Linux guest loopback NFSv3 tests additionally observed truncated directory listings
  (with same-prefix collision risk alongside a 255-byte sibling) for pre-existing longer names
  created outside Linux VFS. Avoid renaming, overwriting, or deleting files through an NFS
  mount when pre-existing single-component names exceed 255 UTF-8 bytes or same-prefix
  truncation is suspected.

## Verification scope

The results below describe the inherited `pr/unicode-paths` work. Commands and aliases use the fork’s current spelling. Re-run the live checks on test hardware before claiming them for a new build.

- **Verified locally (automated host gates)**:
  - `shellcheck -S warning` across all `*.sh` and `*.command` scripts (excluding `vendor/src/`,
    `build/.cache/`, `.build/`, `dist/`).
  - Bats suites (`tests/build/unicode-paths.bats`, `tests/build/guest-profile.bats`,
    `tests/build/unplug-watch.bats`, `tests/build/anylinuxfs-update-policy.bats`,
    `tests/cli/unicode-paths.bats`, `tests/cli/unicode-diagnostics.bats`,
    `tests/cli/nfs-transport.bats`, `tests/cli/unmount.bats`, `tests/cli/mount.bats`,
    `tests/cli/diagnose.bats`, `tests/cli/list-drives.bats`,
    `tests/cli/security-transaction.bats`, `tests/cli/security-status.bats`,
    `tests/cli/teardown.bats`, `tests/cli/uninstall.bats`, `tests/cli/route-guard.bats`,
    `tests/cli/validate-device.bats`, `tests/cli/fs-driver.bats`), including `LC_ALL=C` and
    `LC_ALL=en_US.UTF-8` parity runs on the Unicode, transport, security, and unmount suites.
  - Patched host `anylinuxfs` release build (`build_anylinuxfs` with static `libblkid`, `otool -L`
    and `codesign -v --strict` check) plus `cargo test --locked --release` for `anylinuxfs` and
    host unit tests for `common-utils` and `vmproxy`.
  - `swift build && swift test --no-parallel` across `NtfsmacGUITests` and `HelperTests`.
- **Verified locally (real hardware on Apple Silicon macOS)**:
  - Tested against a backed-up physical external MBR USB NTFS partition carrying a Chinese
    volume label using an isolated staging prefix built from this branch (`50/50` checks passed,
    restoring the native macOS read-only mount with unchanged root directory entries afterward):
    - Drive detection (`anylinuxfs list`, `list_mountable_drives`, `fs_type_for_device`, and
      `mount-table.sh` parsing) preserves the Chinese volume label.
    - Privileged live mounts across four configurations: `ntfsgo mount --read-only` (`ntfs-3g`),
      read-write `ntfsgo mount` (`ntfs-3g`), a custom mount point containing Chinese characters,
      spaces, ` on `, parentheses, and `%20`, and opt-in `ntfsgo mount --fs-driver ntfs3
      --read-only` (`iocharset=utf8`).
    - In every mounted state: `mount -t nfs` exports `/mnt/ntfsgo-<dev>` while preserving the
      literal UTF-8 mount point; `tests/live/verify-nfs-transport.sh` and
      `tests/live/verify-security-transaction.sh` pass; `ntfsgo diagnose --json` (both
      unprivileged user and root) reports `healthy: true`, `expected_vmnet`, and enforced
      security sessions with zero volume-label or mount-path leaks; and a Swift harness linked
      against `NtfsmacGUI`/`HelperShared` confirms `NativeMountTableReader` (`getmntinfo(3)`),
      `MountTableParser`, authoritative `RealMountSnapshotProvider` parity, and `FinderOpener`
      path resolution (via a spy workspace).
    - Read-write persistence and boundary checks: nested CJK, spaces, parentheses, ` on `, `%20`,
      `%2520`, accented Latin, Japanese, Korean, emoji, and ZWJ filenames plus a 32 MiB binary
      payload survive clean unmount and cold remount with byte-for-byte SHA-256 parity and
      Unicode rename verification; 85-CJK (255-byte) creation succeeds while 86-CJK (258-byte)
      creation fails with `ENAMETOOLONG` (`errno=63`); read-only mounts refuse writes under both
      `ntfs-3g` and `ntfs3`.
    - Teardown paths: interactive picker (`ntfsgo unmount`) for both default and custom Unicode
      mount points, direct BSD device ID (`ntfsgo unmount <dev>`), and direct Unicode mount
      point (`ntfsgo unmount <path>`), each leaving zero NFS mounts, PF anchors, security state
      files, or active `vmnet-helper` processes.
- **Configured in CI (`.github/workflows/ci.yml`), not yet executed locally**:
  - Full `tests/run-all.sh` run, including `tests/build/build-all.bats` (which cross-compiles
    `vmproxy` for `aarch64-unknown-linux-musl` and runs the full build suite) and prebuilt/rootfs
    acceptance suites.
- **Not covered by automated CI and not yet executed locally**:
  - `build.command gui` / DMG packaging and interactive `.app` / SMJobBless GUI click-through
    (live Swift verification ran the production `NtfsmacGUI` snapshot and `FinderOpener` code
    against real kernel mounts with a spy workspace rather than launching Finder from the
    packaged app bundle).
  - Directory listing of pre-existing >255-UTF-8-byte filenames created on Windows when viewed
    from macOS over NFSv3 (observed in isolated Linux guest loopback NFSv3 tests only).
