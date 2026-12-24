# NTFSGo security policy

[ntfsgo](https://github.com/Tigatron/ntfsmac) is a fork of [khr898/ntfsmac](https://github.com/khr898/ntfsmac). Its host code and modifications follow the [MIT License](LICENSE). See [third-party licenses](THIRD_PARTY_LICENSES.md) for the separately licensed backend, guest and Go dependencies.

## Report a vulnerability privately

Use the fork's [private vulnerability reporting form](https://github.com/Tigatron/ntfsmac/security/advisories/new) if available, or contact the fork maintainer privately. Keep sensitive details out of public issues. Include the affected build or commit, macOS version and hardware, the component, steps to reproduce and the expected impact. Remove credentials, recovery keys, personal paths and network addresses from attachments.

Report any way to bypass authorization or caller verification, execute user-controlled code as root, select another device, tamper with a staged runtime, escape the guest network or remove another installation's data. Relevant code includes `helper/`, `xpc/`, `internal/xpc/`, `internal/desktop/`, the install and mount scripts, Go Core and the backend patches.

## Desktop boundary

The workbench and menu bar popover use native `mygo/ui` GPU controls written in Go. Neither UI runs WebKit or Node.js. The controllers exchange navigation and refresh requests directly and render labels, paths, names and errors as text. The tray delegates BitLocker unlocks to the workbench. Its masked input disables the input method and clears the field on submission, dismissal, window hiding or loss of the target device.

Disk actions accept a device ID, snapshot token, allowlisted verb and, for a BitLocker mount, a one-use credential. The controls receive the identity type, verification flags and an opaque snapshot token. Raw volume UUIDs, disk UUIDs and attachment tokens stay in the volume and bridge layers. Go scans again and resolves the token before acting. Finder and clipboard actions use the observed mount point. Native mounts cannot be unmounted through this interface.

Production requests use only the sibling `Contents/MacOS/ntfsgo-xpc` bridge. It rechecks supplied media identity around authorization. A managed mode change requires another scan between unmount and mount. `--demo` uses simulated state and has no system clipboard, directory picker or drive reader.

## Privileged operations

NTFSGo is ad-hoc signed (`codesign -s -`) and unnotarized. An identifier alone cannot establish publisher identity. Every GUI operation that mounts, unmounts or changes PF or routes goes through the SMJobBless XPC helper. GUI code must never run `sudo` directly.

- **Caller verification (T12b)** uses the connection's audit token, the running client’s `io.github.tigatron.ntfsgo` or `io.github.tigatron.ntfsgo.xpc` identifier, and strict nested-code validation of the outer `io.github.tigatron.ntfsgo` app. The SHA-256 of the helper embedded in the caller's app must match the running helper. Its label, Mach service and launch daemon are `io.github.tigatron.ntfsgo.helper`. An attacker can re-sign a modified app with the same identifier and keep the original helper, so per-action authorization is also required.
- **Authorization (T12a)** requires a fresh administrator approval for each mutating action under `io.github.tigatron.ntfsgo.<op>`. The operations are `mount`, `unmount`, `install`, `remove`, `uninstall`, `teardown` and `clishim`. Rights require admin authentication with `shared=false`, `allow-root=false` and a 30-second timeout. The helper verifies without prompting, rejects missing or weakened rules and rejects replay of a grant for the same operation. The client destroys the grant after use. Only immediate first-run setup can claim the install approval once. An unclaimed approval expires locally after 25 seconds.
- **Lifetime (T12c)** ends 15 seconds after the last client disconnects when no work remains. Launchd starts the helper on demand. Privileged shell commands use `sudo -k` with the command to avoid reusing or extending a cached session.

| Action | Administrator prompt |
| --- | --- |
| Mount or unmount | Every action |
| Change a managed mount mode | Separate approvals for unmount and mount |
| First-run helper installation and setup | Once for both steps |
| Remove dependencies and uninstall the helper | Separate approvals for the two steps |
| List drives, read security status or check Full Disk Access | None |
| Shell CLI mount, unmount or uninstall | Every invocation |

The one-shot bridge reads a single request on stdin. It rejects mutations when prompts are disabled or the console is locked or inactive. CLI confirmation defaults to Cancel. Only the verified caller bundle can supply a shim target. Before a shim mutation, the helper repeats strict nested signature validation, compares the embedded helper digest with its own and validates the signed main executable under `Contents/MacOS`. Ownership requires the exact four-line NTFSGo shell template in UTF-8, at most 4096 bytes with an optional final newline. An existing foreign file, edited script or symlink requires an explicit backup before replacement. Full removal deletes backups only after the managed command was removed or confirmed absent. It preserves foreign or modified commands and their backups.

### BitLocker credentials

Go sends a password or recovery key as JSON on the stdin of `ntfsgo-xpc`. The bridge passes the value as an XPC argument to the helper. The helper pipes one line to `mount.sh` on stdin through the CLI dispatcher. The script clears inherited `ALFS_PASSPHRASE*` variables, disables tracing and accepts one line of 1–256 bytes with an optional final LF. It holds the value in unexported shell variables until it sets `ALFS_PASSPHRASE` in the private environment of a single root `anylinuxfs mount` process. A failed attempt requires a fresh request.

Backend stdin is forwarded to a console PTY that can echo input to an on-disk log before the guest disables echo. The private passphrase channel bypasses that PTY. In the guest, `vmproxy` feeds `cryptsetup` through a private pipe. The script also discards backend stdout and stderr. The watchdog, `pfctl` and security transaction commands receive no key. `build/lib/unicode-paths.patch` and `build/lib/patch-unplug-watch.sh` strip `ALFS_PASSPHRASE*` from host child processes. Credentials stay out of argv, disk files, logs, audit records and `ops/` state.

`--key-file` would copy a file into the guest rootfs. A process able to inspect the privileged backend or guest can observe the credential.

The helper publishes public per-device progress under `/var/run/io.github.tigatron.ntfsgo/ops`. The Go client keeps the latest 200 audit entries in the user profile. Both formats exclude mount paths, labels, credentials and command output.

## Files, installation and updates

The helper verifies the bundled runtime tree against its embedded SHA-256 manifest in root-owned staging under `/private/var/db/io.github.tigatron.ntfsgo`. Runtime tools are compressed data in the bundle. Only after verification does the helper enable its private copy of the installer, which expands the tools to fixed destinations. It uses `/Library/Application Support/io.github.tigatron.ntfsgo/runtime` with root ownership and non-writable ancestry for untrusted users. It must never select executables via a user's PATH or Homebrew. A legacy staged tree at `/usr/local/ntfsgo` is eligible for cleanup only with the helper's marker and no active NFS mount.

The installer prepares a full runtime in a private sibling directory. Each host tool must be a signed Mach-O executable with an arm64 slice. The guest `vmproxy` must be a 64-bit AArch64 ELF executable. The installer rechecks the NFS mount table before publishing the entire directory with `renamex_np`. It aborts without deleting the old runtime if validation or atomic publication fails.

The shell installer defaults to `/usr/local/ntfsgo` and checks the prefix and its ancestors. A user-managed installation (including a Homebrew Cellar) can be modified by the installing account. Running its commands as root trusts that account. The CLI rejects trees writable by other accounts. Never recursively change ownership in a user's home or follow a user-created symlink for a privileged write.

The app and CLI share `~/Library/Application Support/ntfsgo` and `~/Library/Logs/ntfsgo`. Cleanup must leave the upstream installation and standalone anylinuxfs files alone. Unmount all drives before installing, removing or replacing a runtime. A bundled guest must match the recorded SHA-256 and runtime version. Verify update signatures before attaching an image.

## Drive and network safety

- Validate device identifiers against `^disk[0-9]+(s[0-9]+)?$` in the CLI and GUI/helper before passing them to external commands. Treat labels and paths as data. Match explicit `/mnt/ntfsgo-<device>` aliases to the expected device. Reject ambiguous ownership. For the 255 UTF-8 byte component limit, see [Unicode paths](docs/dev/Unicode-Paths.md).
- Use `ntfs-3g` by default. `ntfs3` requires an explicit `--fs-driver ntfs3`. NFS stays `soft` over a host-only vmnet `/30` bridge to reduce hot-unplug risk.
- The root mount transaction tracks its PF child anchor `com.apple/ntfsgo-<session>`, PF enable reference and optional exact VPN-bypass route under `/var/run/io.github.tigatron.ntfsgo/security`. Measure enforcement before the backend readiness check completes. The helper's read-only `securityStatus` rechecks live state. Only `overall=enforced` indicates full enforcement. Preserving Private Relay skips PF blocking rules and reports `pf_policy=notRequired`. Even with a verified private link and a safe route, this leaves `overall=notEnforced` (`SECURITY_INCOMPLETE`). A VPN capturing the guest route fails isolation. Unknown results remain unverified.
- Teardown must never flush global PF rules, delete a default route or release another session's resources. Preserve retryable state when clean removal cannot be proven.
