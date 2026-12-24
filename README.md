# ntfsgo

**NTFSGo is a fork of [khr898/ntfsmac](https://github.com/khr898/ntfsmac)** (MIT, Copyright (c) 2026 Kaveen (khr898)). The original project code and our changes remain under the [MIT License](LICENSE). Bundled components and Go dependencies retain their own licenses. See [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) for redistribution and source obligations.

NTFSGo gives Apple Silicon Macs read/write access to NTFS without a kernel extension or changes to System Integrity Protection. [anylinuxfs](https://github.com/nohajc/anylinuxfs) runs `ntfs-3g` in a small Linux VM. macOS mounts its export over a private vmnet bridge using soft NFS. The MyGo desktop and Go CLI share one `NTFSGo` executable, an on-demand `ntfsgo-xpc` bridge and a headless privileged helper.

## Desktop and menu bar

Open NTFSGo.app and choose **系统与诊断** (⌘3) for first-time helper installation and runtime setup. **磁盘** (⌘1) shows external disks, their access mode and any CLI operation in progress. A native read-only NTFS volume can be mounted through NTFSGo. Only managed volumes can be safely unmounted here. **文件名预检** (⌘2) checks pasted names or a selected directory without changing files. Use **设置** (⌘,) for defaults and the optional CLI command.

Close the window with ⌘W to keep the menu bar icon available. Click the icon to check volume status, open Finder, mount read-only or confirm a safe unmount. Click a volume row to inspect it in the workbench. Right-click an eligible volume to request a read/write mount with confirmation. BitLocker unlocks stay in the workbench. Right-click the menu bar icon for the app menu. Use ⌘R to refresh, Esc to dismiss the popover and ⌘Q to quit.

Run `NTFSGo --demo` for three simulated disks and CLI progress with in-memory settings. It leaves devices and the clipboard alone. Add `--inspect` to print a redacted summary and exit without opening a window.

## Go CLI

Use `ntfsgo help` for all ten commands. The app entry point accepts `--cli` before a command. A standalone development build supports read-only checks and planning outside the app bundle.

```sh
ntfsgo list --json
ntfsgo status disk4s1 --json
ntfsgo diagnose --json
ntfsgo mount disk4s1 --dry-run --json
ntfsgo config get --json
ntfsgo shim status --json
```

`list` reports external NTFS, BitLocker and ext volumes. `status` without a device shows managed volumes and recent operations. An unavailable security probe yields `security: null`. In-flight progress expires after six minutes and terminal records remain visible for 30 seconds.

`mount` defaults to read-only and `ntfs-3g`. Add `--no-browse` to set the macOS `nobrowse` NFS option for this mount. Finder hides the volume from normal browsing. The exact mount path remains usable, and the option does not prevent direct access or guarantee that indexing stops. Use `--uuid` with a persistent `VolumeUUID` or `DiskUUID` from a fresh listing. A `MediaSession` identifies the current attachment only and is checked automatically. Media verified through the parent disk also needs a live connection token, even when the slice has a persistent UUID. Missing identity blocks mounting, including planning. The standalone CLI can read MBR connection IDs from the I/O Registry. The bundled bridge rechecks the requested identity before and after administrator approval. Supply BitLocker credentials only through `--bitlocker-credential-stdin` as one UTF-8 line of up to 256 bytes from a pipe.

`unmount` accepts a device or an exact managed path under `/Volumes/`. Native and third-party mounts return `ERR_NOT_MANAGED` in every mode. Use `diskutil unmount` or eject them in Finder. Conflicting, nested or canonically equivalent mount entries return `ERR_MEDIA_CHANGED`. An IP-based guest export requires a matching live `anylinuxfs status` session at the exact path.

`--idempotent` skips authorization and the success audit when a managed mount matches both the requested access mode and the `--no-browse` setting, or the unmount target is already unmounted. Omitting `--no-browse` requests a browsable mount. Other attempts to mount an already managed volume return `ERR_ALREADY_MOUNTED`, even with `--dry-run`. Unmount first to change either setting.

`--dry-run` skips credential input, authorization and auditing. When approval would be needed, `--no-auth-prompt` returns `ERR_AUTH_REQUIRED` without opening a dialog. Privileged requests require the bundled bridge and fresh administrator approval.

`--json` writes one schema 1 result with `ok`, `command`, `op_id`, `data` and `error`. `preflight` keeps its original five-field envelope without `op_id`. For `mount` and `unmount`, `--jsonl` emits stage events followed by a result with the same operation ID. Treat only the final result as authoritative. Errors include a stable code, message, retryability and hint. Device listings and preflight reports can contain private names. Use `diagnose` for a redacted summary.

`config get [key]` and `config set <key> <value>` accept `allow_cli_mutations`, `confirm_cli_mutations`, `cli_default_read_only`, `preserve_private_relay`, `auto_open_finder` (`true` or `false`) and `default_fs_driver` (`ntfs-3g` or `ntfs3`). Disabling CLI mutations leaves queries and configuration available. Disabling confirmation skips the target review only. Administrator approval is still required.

`auto_open_finder` defaults to `false`. When enabled, the desktop opens the verified mount path in Finder after a successful mount or mode change. In **设置**, the separate `.DS_Store` switch changes the current user's Finder preference for **all network volumes**. Restart Finder or sign in again to apply it. `diagnose` only reads this setting and reports `ds_store_network_disabled`.

## Check names before copying

The `pr/unicode-paths` work preserves multibyte volume labels and Chinese mount paths. Where a label would be unsafe as an NFS export, the guest uses an ASCII alias such as `/mnt/ntfsgo-disk4s1`. Finder can still show the original label.

There is a separate limit on **each filename or directory name**. The Linux guest allows 255 UTF-8 bytes per component. For example, 85 copies of `中` fit exactly, while 86 need 258 bytes. A name that is legal on NTFS can exceed this limit. Two names in one directory may also look identical if a listing cuts them at the same prefix.

The Go Core command `ntfsgo preflight` checks for overlong components and shared-prefix collisions in both scan modes. Check the original names before copying. If the mounted view already shows truncated or ambiguous names, avoid renaming, overwriting or deleting them through that mount. See [Unicode paths and verification scope](docs/dev/Unicode-Paths.md).

## Coexistence with upstream

NTFSGo uses its own app, helper, authorization rights, preferences and runtime paths. An existing `ntfsmac` installation can stay installed. Leave its app, helper, `/usr/local/ntfsmac` and its `ntfsmac-app` and `ntfsmac-cli` folders in place. Use one product at a time for a given physical drive.

| Resource | NTFSGo identity |
| --- | --- |
| Application and disk image | `NTFSGo.app`, `NTFSGo.dmg` |
| Bundle ID | `io.github.tigatron.ntfsgo` |
| Helper, Mach service and launch daemon | `io.github.tigatron.ntfsgo.helper` |
| Root-owned app runtime | `/Library/Application Support/io.github.tigatron.ntfsgo/runtime` |
| App executable and optional CLI shim | `Contents/MacOS/NTFSGo`, `/usr/local/bin/ntfsgo` |
| Standalone shell runtime prefix | `/usr/local/ntfsgo` |
| Shared per-user guest and settings | `~/Library/Application Support/ntfsgo` |
| One-shot bridge | `Contents/MacOS/ntfsgo-xpc` |
| Current operation per device | `/var/run/io.github.tigatron.ntfsgo/ops/<device>.json` |
| Shared per-user logs | `~/Library/Logs/ntfsgo` |

The app and CLI share user data. Removing that data affects both. The app's privileged helper only runs the verified runtime at its fixed path. Read the [security policy](SECURITY.md) before testing privileged operations. Builds are ad-hoc signed and unnotarized.

## Develop and verify

Use an Apple Silicon Mac with macOS 13 or later, Xcode with Swift 6, and Go 1.27+. From the repository root, initialize the pinned submodule if needed and run the host tests. Because top-level `vendor/` holds the non-Go microVM backend (`anylinuxfs`, `vmnet-helper`, kernel) rather than Go module vendoring, pass `-mod=readonly` (or export `GOFLAGS=-mod=readonly`) for Go commands.

```sh
git submodule update --init --recursive
swift test
go test -mod=readonly ./...
```

The workbench and menu bar popover use `mygo/ui` for native GPU rendering. Both interfaces are written in Go and share the desktop service directly. Neither WebKit nor Node.js is needed to render them. Use `build/package-app.sh` after preparing the backend and guest as described in [CONTRIBUTING.md](CONTRIBUTING.md). For a quick check from source, run the following commands.

```sh
go run -mod=readonly ./cmd/ntfsgo --demo --inspect
go run -mod=readonly ./cmd/ntfsgo --cli preflight --help
```

The default Go client uses only `ntfsgo-xpc` beside the running executable in the same `.app/Contents/MacOS` directory. It ignores `NTFSGO_XPC_BIN` and fails outside an app bundle. Only `TestRealBridgeWhenProvided` reads that variable to pass a trusted local executable explicitly via `xpc.Client{BridgePath: ...}`. Both paths must be absolute and executable, with no symlinks. Use synthetic inputs for bridge tests.

With Bats installed, these checks exercise the patch and host-side mount parsing without mounting a real drive.

```sh
git -C vendor/src/anylinuxfs apply --check ../../../build/lib/unicode-paths.patch
bats tests/build/unicode-paths.bats tests/cli/unicode-paths.bats tests/cli/nfs-transport.bats
```

## Roadmap

| Phase | Status | Scope |
| --- | --- | --- |
| 1 | Completed | Independent identity, inherited Unicode fixes and dual-mode Go Core name checks |
| 2 | Implemented | Share the verified runtime through the helper, a one-shot XPC bridge and Go Core contracts |
| 3 | Implemented | Share disk discovery and provide an agent CLI with JSON results and JSONL progress |
| 4 | Implemented | MyGo desktop, native tray popover and multi-call CLI sharing Go Core |

## Troubleshooting

Start with **系统与诊断** or run `NTFSGo.app/Contents/MacOS/NTFSGo --cli diagnose --json`. The bundled XPC bridge can be available even if the privileged helper or runtime is missing. If macOS asks for Full Disk Access, verify that the helper is `io.github.tigatron.ntfsgo.helper` before approving it.

If setup reports that an older NTFSGo helper cannot be replaced, unmount all drives and quit NTFSGo first. Verify the two files below belong to this fork before removing the stale helper. Reopen the app and retry setup.

```sh
sudo launchctl bootout system/io.github.tigatron.ntfsgo.helper
sudo rm -f /Library/LaunchDaemons/io.github.tigatron.ntfsgo.helper.plist /Library/PrivilegedHelperTools/io.github.tigatron.ntfsgo.helper
```

For development and release checks see [CONTRIBUTING.md](CONTRIBUTING.md). Report suspected vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
