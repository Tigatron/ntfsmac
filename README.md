# ntfsgo

**NTFSGo is a fork of [khr898/ntfsmac](https://github.com/khr898/ntfsmac)** (MIT, Copyright (c) 2026 Kaveen (khr898)). The original project code and our changes remain under the [MIT License](LICENSE). Bundled components and Go dependencies retain their own licenses. See [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) for redistribution and source obligations.

NTFSGo gives Apple Silicon Macs read/write access to NTFS without a kernel extension or changes to System Integrity Protection. [anylinuxfs](https://github.com/nohajc/anylinuxfs) runs `ntfs-3g` in a small Linux VM. macOS mounts its export over a private vmnet bridge using soft NFS. The current desktop interface is a SwiftUI menu-bar app.

**Development status** — Phase 2 adds the Swift XPC bridge, shared progress and Go Core contracts. The SwiftUI client still ships during the transition. There is no published NTFSGo installer or Homebrew tap documented here. The shell mount dispatcher and the Go preflight command are separate entry points during this phase.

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
| Shell CLI prefix and command | `/usr/local/ntfsgo`, `/usr/local/bin/ntfsgo` |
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

For a checkout with the Go Core command, inspect its current options directly.

```sh
go run -mod=readonly ./cmd/ntfsgo preflight --help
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
| 3 | Planned | Give agents a CLI with predictable output and errors |
| 4 | Planned | Replace the SwiftUI menu bar with a MyGo desktop client using the same Go Core |

## Troubleshooting

Start with **Diagnose** in the app or `ntfsgo diagnose --json` in a staged shell CLI. The bridge normally appears down when idle. If macOS asks for Full Disk Access, verify that the helper is `io.github.tigatron.ntfsgo.helper` before approving it.

If setup reports that an older NTFSGo helper cannot be replaced, unmount all drives and quit NTFSGo first. Verify the two files below belong to this fork before removing the stale helper. Reopen the app and retry setup.

```sh
sudo launchctl bootout system/io.github.tigatron.ntfsgo.helper
sudo rm -f /Library/LaunchDaemons/io.github.tigatron.ntfsgo.helper.plist /Library/PrivilegedHelperTools/io.github.tigatron.ntfsgo.helper
```

For development and release checks see [CONTRIBUTING.md](CONTRIBUTING.md). Report suspected vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
