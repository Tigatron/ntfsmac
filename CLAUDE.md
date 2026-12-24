# ntfsgo

Read [README.md](README.md), [SECURITY.md](SECURITY.md) and [CONTRIBUTING.md](CONTRIBUTING.md) before changing the product. [AGENTS.md](AGENTS.md) points here.

NTFSGo is a fork of [khr898/ntfsmac](https://github.com/khr898/ntfsmac) by Kaveen (khr898). The fork lives at [Tigatron/ntfsmac](https://github.com/Tigatron/ntfsmac). Keep the original copyright, MIT permission notice and attribution in [LICENSE](LICENSE). Follow [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) for source delivery and notices when distributing components under other licenses.

## Product and roadmap

NTFSGo is one product for Apple Silicon Macs running macOS 13 or later. A Linux microVM running under libkrun provides NTFS read/write access without a kernel extension or changes to SIP. The MyGo workbench and native tray popover share the Go executable with the CLI. Closing the workbench hides it. Keep command and `--inspect` paths free of GUI startup.

1. Phase 1 establishes the fork's identity, preserves the `pr/unicode-paths` fixes and introduces Go Core preflight for the 255 UTF-8 byte limit per name and shared-prefix risks.
2. Phase 2 shares the verified runtime and extends the privileged helper.
3. Phase 3 provides an agent-friendly CLI using Go Core.
4. Phase 4 embeds the MyGo desktop in `NTFSGo`. Keep scanning, identity checks, preflight, configuration, audit, shim inspection and progress in the shared Go packages.

Build the workbench and tray in pure Go with GPU-rendered `mygo/ui` controls. Attach each controller's native view as window content and post background results to its own UI context. Render untrusted values as text. Keep both interfaces independent of WebKit and Node.js. The Go clients share the verified runtime through `internal/xpc`. Never remove another product's files, import standalone anylinuxfs state, or send update requests to the upstream project.

| Resource | Value |
| --- | --- |
| Product and app | `ntfsgo`, `NTFSGo.app`, `NTFSGo.dmg` |
| Bundle and helper | `io.github.tigatron.ntfsgo`, `io.github.tigatron.ntfsgo.helper` |
| Build products | `NTFSGo`, `ntfsgo-xpc`, `ntfsgo-helper` (installed under the helper label) |
| Product metadata and artwork | `resources/Info.plist`, `resources/AppIcon.icns`, `resources/tray.png` |
| App runtime | `/Library/Application Support/io.github.tigatron.ntfsgo/runtime` |
| Helper staging | `/private/var/db/io.github.tigatron.ntfsgo` |
| Standalone shell prefix and optional app shim | `/usr/local/ntfsgo`, `/usr/local/bin/ntfsgo` |
| Shared user state | `~/Library/Application Support/ntfsgo`, `~/Library/Logs/ntfsgo` |
| Guest version and export alias | `ntfsgo-alpine-v2`, `/mnt/ntfsgo-<device>` |
| Per-session network state | `/var/run/io.github.tigatron.ntfsgo/security`, `com.apple/ntfsgo-<session>`, `ntfsgo-<session>-*` |

Preserve internal `NTFSMAC_*` overrides, `ntfsmac_*` shell functions, `libexec/ntfsmac` and Swift module names. Match the release and build numbers in `resources/Info.plist` and `helper/Info.plist`. Keep the CLI, helper, plist metadata, signing requirements, update assets and fixtures in sync. The helper may retire a legacy staged CLI only at `/usr/local/ntfsgo`, with its marker present and no active mount.

## Safety requirements

- Apple Silicon only. Use ad-hoc signing (`codesign -s -`) without notarization. Never disable Gatekeeper or SIP. An ad-hoc identifier alone cannot authenticate a caller.
- Before a desktop disk action, repeat `volume.Scan` and `Resolve` with the submitted device ID and snapshot token. Use only observed mount paths. Restrict production XPC lookup to the sibling bridge. Keep BitLocker credentials out of logs, environment variables, files and argv.
- GUI operations that mount, unmount or change PF or routes must go through the SMJobBless XPC helper. Never shell out to `sudo` from the UI. Keep `sudo -k` for privileged shell operations.
- T12a requires fresh, operation-specific approval under `io.github.tigatron.ntfsgo.<op>`. Enforce admin authentication, `shared=false`, `allow-root=false`, a 30-second timeout, noninteractive verification and replay protection. Fail closed on missing or weaker rules. Destroy grants after use. Keep the one-use setup handoff and its 25-second expiry scoped to immediate setup.
- T12b checks the caller by audit token, designated identifier and strict bundle validation. Require a SHA-256 match between the caller's embedded helper and the running helper. T12c exits after 15 idle seconds with no clients or work.
- Verify the staged runtime against its embedded SHA-256 manifest. The helper runs only a fixed root-owned runtime with safe ancestry. Reject symlinks and user-writable paths. Never resolve privileged executables from a user's PATH or Homebrew. Perform user-state writes as the user.
- Validate device identifiers with `^disk[0-9]+(s[0-9]+)?$` before invoking commands in every client and the helper. Keep whole-disk support. Preserve Unicode, exact mount paths, export ownership checks and fail-closed ambiguity handling. See [Unicode paths](docs/dev/Unicode-Paths.md).
- Default to `ntfs-3g`. Use `ntfs3` only when explicitly selected. Keep NFS `soft` for hot-unplug safety and use the vmnet-helper host-only `/30` bridge. Do not introduce SMB, loopback transport or a hard NFS mount. Document any opt-in performance tradeoffs.
- Verify PF rules, the enable reference and the exact optional route per mount. Never flush global PF state, release another session's resources or delete a default route. Do not report unverified state as enforced. Keep uncertain cleanup retryable.

## Dependencies and builds

Use the audited origins below and verify pins against `build/sources.lock`. Treat `vendor/src/anylinuxfs` as read-only. Apply patches only to the build copy. Confirm transitive requirements before trimming packages, features or tools, including `blkid`, `ntfs-3g` and `rpc.nfsd`. Review [the audit](build/AUDIT.md) and [the update policy](docs/dev/ANYLINUXFS_UPDATE_POLICY.md) when changing pins.

| Component | Source and pin |
| --- | --- |
| anylinuxfs | `github.com/nohajc/anylinuxfs` submodule at the locked commit |
| libkrun | `github.com/containers/libkrun`, `stable-1.19.x` pinned in Cargo.lock |
| Linux kernel and modules | `github.com/nohajc/libkrunfw/releases` with locked version and SHA-256 |
| vmnet-helper | `github.com/nirs/vmnet-helper/releases` with locked version and SHA-256 |
| Alpine | Docker Hub `library/alpine` with a locked arm64 digest and exact tag. Require digest-only runtime pulls. |

Build the backend from source. Keep `init-freebsd`, `freebsd-bootstrap`, `vmproxy-bsd` and `gvproxy` out of the distribution. Preserve the per-crate feature choices documented in the build audit. Verify the kernel pin and the shipped binaries. Rebuild the guest and regenerate its lock and package manifest whenever the runtime marker changes. Ship matching `ntfsgo-guest-source.tar` separately alongside binary releases. Check signing and quarantine behavior before any distribution.

## Working and testing

Make focused changes and preserve work in progress. Ask before destructive Git operations, changing the signing model or selecting unaudited dependency pins. State security implications, checks run and remaining gaps. Use `swift test`, `go test -mod=readonly ./...` (top-level `vendor/` holds non-Go backend artifacts) and relevant Bats suites for the components under development. Validate shell scripts with `bash -n`. Use the [live test guide](tests/live/README.md) only with an approved test drive.
