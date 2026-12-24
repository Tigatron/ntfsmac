import Foundation
import Security
import Darwin
import CryptoKit

// Shared between the privileged helper and the one-shot XPC bridge.
// PLAN.md §3: the XPC interface is the trust boundary —
// everything in this file is untrusted input until `validateDevice` / `isValidUnmountTarget`
// says otherwise, and the helper re-validates independently of whatever the GUI already checked.

/// PLAN.md L6 — device names are validated against this pattern before touching any shell
/// invocation, in both the CLI (`cli/lib/validate-device.sh`) and here, independently.
/// Accepts "diskNsM" (e.g. disk2s1) or "diskN" (e.g. disk4 for unpartitioned BitLocker/NTFS).
public let deviceNamePattern = "^disk[0-9]+(s[0-9]+)?$"

private let precompiledDeviceRegex: NSRegularExpression = {
    try! NSRegularExpression(pattern: deviceNamePattern)
}()

public func validateDevice(_ device: String) -> Bool {
    let range = NSRange(location: 0, length: device.utf16.count)
    return precompiledDeviceRegex.firstMatch(in: device, options: [], range: range)?.range == range
}

/// The bridge and helper both enforce the backend's one-line stdin contract.
public func isValidRecoveryKey(_ recoveryKey: String) -> Bool {
    (1...256).contains(recoveryKey.utf8.count) && !recoveryKey.utf8.contains { $0 == 0x0D || $0 == 0x0A || $0 == 0x00 }
}

/// Shared `/Volumes/`-rooted path shape check: non-traversal, and — security review finding
/// (2026-07-13, CRITICAL, originally scoped to `mount`'s `mountPoint` only) — no shell
/// metacharacters, since the vendored `anylinuxfs::cmd_mount::mount()` splices this unescaped
/// into a `sh -c` string (`mount -t nfs ... "<mount_point>"` / the mirror unmount path) and a
/// value containing `"` can break out of that quoted argument. Security review finding
/// (2026-07-13, HIGH): `unmount`'s target got only the traversal check, not this blocklist,
/// despite feeding the same vendored mount/unmount code — nothing proved the unmount path
/// doesn't have the same unescaped-splice shape as mount's. Shared here so the two validators
/// can't drift apart again.
private func isValidVolumesPath(_ path: String) -> Bool {
    // Foundation includes the emoji joiner in controlCharacters. Keep the
    // original path bytes and reject all other controls and format characters.
    let controls = CharacterSet.controlCharacters.union(.newlines).subtracting(CharacterSet(charactersIn: "\u{200D}"))
    let prefix = "/Volumes/".utf8
    let hasDotDot = zip(path.utf8, path.utf8.dropFirst()).contains { $0 == 0x2E && $1 == 0x2E }
    guard path.utf8.count < 1023, path.utf8.starts(with: prefix), !hasDotDot,
          !path.unicodeScalars.contains(where: { controls.contains($0) }) else { return false }
    let segments = path.utf8.dropFirst(prefix.count).split(separator: 0x2F, omittingEmptySubsequences: false)
    guard segments.allSatisfy({ !$0.isEmpty && !$0.elementsEqual(".".utf8) }) else { return false }
    let forbidden = CharacterSet(charactersIn: "\"'`$\\;\n\r&|<>(){}*?~")
    return !path.unicodeScalars.contains(where: { forbidden.contains($0) })
}

/// `anylinuxfs unmount` (and our `cli/commands/unmount.sh` wrapper) accepts either a bare
/// `diskNsM` device or an already-resolved mount point — mirrors `unmount.sh`'s own comment.
/// A bare device still runs the full L6 regex; a path goes through `isValidVolumesPath`.
public func isValidUnmountTarget(_ target: String) -> Bool {
    if validateDevice(target) { return true }
    return isValidVolumesPath(target)
}

/// `mount`'s optional `mountPoint` — see `isValidVolumesPath`.
public func isValidMountPoint(_ path: String) -> Bool {
    isValidVolumesPath(path)
}

/// `stageCLI`'s input check — same discipline as `validateDevice`/`isValidUnmountTarget`
/// (never trust the caller). `build/package-app.sh` only ever produces one relative layout;
/// this string match is what pins the helper to running *that* script and nothing an
/// unprivileged caller could point elsewhere. `..` is rejected outright — a literal absolute
/// path suffix match already can't be satisfied by a traversal, but reject defense-in-depth
/// rather than rely solely on the suffix check.
public func isValidStageCLIPath(_ path: String) -> Bool {
    path.hasPrefix("/") && !path.contains("..") && !path.utf8.contains(0)
        && path.hasSuffix("/Contents/Resources/cli-src/install.sh")
}

/// Deterministic content hash over every regular file under `directory` — sorted relative
/// paths, each file's SHA-256 digest folded in that order into one combined digest. Security
/// review finding (2026-07-12, CRITICAL): `isValidStageCLIPath`'s shape check alone doesn't
/// prove the caller-supplied `install.sh` is the genuine, untampered one this app shipped —
/// ad-hoc signing (L4) means `codesign -v` on the individual copied binaries only proves
/// internal self-consistency, not authenticity, and the XPC caller check (`ClientCallerPolicy`) can
/// be spoofed by any locally ad-hoc-signed process claiming the same identifier string. This
/// hash is what actually closes that gap: the *expected* value is compiled into this helper
/// binary at build time (`GeneratedCLIManifest.expectedTreeHashHex`, written by
/// `build/package-app.sh` before the shipped build, verified reproducible via a throwaway first
/// build pass using this exact function) — something only the trusted build pipeline can set,
/// not a caller of the XPC API, not even one that fully spoofs `ClientCallerPolicy`.
/// `stageCLI` recomputes this over the hardened staging copy, including hidden files, and
/// runs its installer only after the digest matches.
public func computeTreeHash(at directory: URL) -> String? {
    let root = physicalSystemPath(directory.path)
    var relativePaths: [String] = []
    func collect(_ prefix: String) throws {
        let fd = open(root + "/" + prefix, O_RDONLY | O_DIRECTORY | O_NOFOLLOW_ANY | O_CLOEXEC)
        guard fd >= 0 else { throw fileError() }
        defer { close(fd) }
        for name in try directoryEntries(fd) {
            guard let st = try fileInfo(fd, name) else { throw POSIXError(.ENOENT) }
            switch st.st_mode & S_IFMT {
            case S_IFREG: relativePaths.append(prefix + name)
            case S_IFDIR: try collect(prefix + name + "/")
            default: throw POSIXError(.EINVAL)
            }
        }
    }
    do { try collect("") } catch { return nil }
    guard !relativePaths.isEmpty else { return nil }
    relativePaths.sort()

    var combined = SHA256()
    for relativePath in relativePaths {
        // Guest archives can be large. Hash bounded chunks and reject short reads.
        guard let digest = try? withRegularFile(AT_FDCWD, root + "/" + relativePath, limit: Int.max, { file, size in
            var hash = SHA256()
            var remaining = size
            while let chunk = try file.read(upToCount: 1 << 20), !chunk.isEmpty {
                guard chunk.count <= remaining else { throw POSIXError(.EIO) }
                remaining -= chunk.count
                hash.update(data: chunk)
            }
            guard remaining == 0 else { throw POSIXError(.EIO) }
            return Data(hash.finalize())
        }) else { return nil }
        combined.update(data: Data(relativePath.utf8))
        combined.update(data: digest)
    }
    return combined.finalize().map { String(format: "%02x", $0) }.joined()
}

/// The app and shell CLI share user data. `stageCLI` installs the app’s
/// bundled runtime here, root-owned and never user-writable, so the privileged helper — which runs
/// standalone under launchd after SMJobBless — always resolves one fixed path.
public let installPrefix = "/Library/Application Support/io.github.tigatron.ntfsgo/runtime"

/// Legacy standalone prefix scoped to ntfsgo. `stageCLI` only removes it when carrying this helper's
/// `cli-tree.sha256` marker and nothing is mounted.
public let legacyHelperStagedPrefix = "/usr/local/ntfsgo"

/// Where `stageCLI` copies the bundled `cli-src` before hashing and running it (issue #29).
/// Must sit under root-owned, non-group/other-writable ancestors: `/private/var` and
/// `/private/var/db` are `root:wheel 0755`. `/tmp` (sticky 1777) fails the root-path check
/// in `RealCommandRunner`, which is what left first-run setup spinning forever.
public let helperStagingRoot = "/private/var/db/io.github.tigatron.ntfsgo"

/// Folders inside the runtime that no current code uses, removed on setup. `var` held
/// anylinuxfs state for the old root-owned drive listing; listing now uses the user's guest.
public let retiredRuntimeStatePaths = ["\(installPrefix)/var"]

/// Legacy constant kept for API compatibility.
/// Security review finding: the privileged helper runs as root and must NEVER resolve or execute
/// binaries from `/opt/homebrew`, because on Apple Silicon macOS, `/opt/homebrew` is owned by the
/// local user/admin group, allowing unprivileged local privilege escalation to root.
public let homebrewOptPrefix = "/opt/homebrew/opt/ntfsgo"

public let ntfsmacCandidatePrefixes = [installPrefix]

/// Privileged helper resolution: always returns `installPrefix` (the app's runtime tree).
/// Dropping Homebrew prefixes prevents local privilege escalation via user-writable directories.
public func resolveNtfsmacPrefix() -> String {
    installPrefix
}

/// The unified per-user guest + settings folder for ntfsgo (shared by GUI and CLI).
/// Independent of upstream and standalone anylinuxfs profiles.
public func appProfileDirectory(home: URL) -> URL {
    home.appendingPathComponent("Library/Application Support/ntfsgo")
}

/// The unified per-user log folder for ntfsgo, matching `runtime_alpine_log_dir`.
public func appLogDirectory(home: URL) -> URL {
    home.appendingPathComponent("Library/Logs/ntfsgo")
}

/// GUI status and list commands use the same profile and logs as the shell CLI.
public func exportAppProductDirectories(home: URL) {
    setenv("NTFSMAC_PRODUCT", "app", 1)
    setenv("NTFSMAC_PROFILE_DIR", appProfileDirectory(home: home).path, 1)
    setenv("NTFSMAC_LOG_DIR", appLogDirectory(home: home).path, 1)
}

public func resolveAnylinuxfsPath() -> String {
    "\(installPrefix)/bin/anylinuxfs"
}

/// Verifies that an executable and every component of its path is owned by root (uid 0)
/// and not writable by group or others (st_mode & 0o022 == 0).
/// Prevents local privilege escalation where an attacker modifies an executable or replaces
/// a directory component to trick a root daemon into running malicious code.
/// No environment switch can disable this (audit F4): tests exercise `insecurePathComponent`
/// with their own `requiredOwner` instead.
public func isSecureRootOwnedExecutable(atPath path: String) -> Bool {
    insecurePathComponent(atPath: path) == nil
}

/// The first path (the executable itself, then each ancestor up to `/`) that fails the
/// `isSecureRootOwnedExecutable` rules, or `nil` when the whole chain is secure. Paths are
/// symlink-resolved first, so the returned component is the real one. `requiredOwner` is 0 in
/// production; tests pass their own uid to exercise the mode branch without being root.
public func insecurePathComponent(atPath path: String, requiredOwner: uid_t = 0) -> String? {
    let url = URL(fileURLWithPath: realPath(path))
    let resolvedPath = url.path

    var statBuf = stat()
    guard lstat(resolvedPath, &statBuf) == 0,
          (statBuf.st_mode & S_IFMT) == S_IFREG,
          (statBuf.st_mode & 0o111) != 0,
          statBuf.st_uid == requiredOwner,
          (statBuf.st_mode & 0o022) == 0
    else { return resolvedPath }

    var currentURL = url.deletingLastPathComponent()
    while currentURL.path != "/" {
        var dirStat = stat()
        guard lstat(currentURL.path, &dirStat) == 0,
              (dirStat.st_mode & S_IFMT) == S_IFDIR,
              dirStat.st_uid == requiredOwner,
              (dirStat.st_mode & 0o022) == 0
        else { return currentURL.path }
        currentURL = currentURL.deletingLastPathComponent()
    }

    // `/` itself is always root-owned; it must be root even when tests relax `requiredOwner`.
    var rootStat = stat()
    guard lstat("/", &rootStat) == 0, rootStat.st_uid == 0, (rootStat.st_mode & 0o022) == 0 else { return "/" }

    return nil
}

/// The kernel's canonical path (`realpath(3)`), or `path` unchanged when it can't be resolved
/// (it then fails the checks on its own). Not `URL.resolvingSymlinksInPath()`: that maps
/// "/private/var/..." back to "/var/...", which puts the `/var` symlink into the ancestor walk.
func realPath(_ path: String) -> String {
    guard let resolved = realpath(path, nil) else { return path }
    defer { free(resolved) }
    return String(cString: resolved)
}

/// A file macOS privacy protection (TCC) guards even from root: only a process with Full Disk
/// Access can open it. Raw disks (`/dev/rdisk*`) are not guarded, so they can't tell.
public let fullDiskAccessProbePath = "/Library/Application Support/com.apple.TCC/TCC.db"

/// Whether this process can open `path`. "Not permitted" means no Full Disk Access; a missing
/// file gives nothing to judge by, so it doesn't block the user.
public func fullDiskAccessGranted(probing path: String) -> Bool {
    let fd = Darwin.open(path, O_RDONLY)
    if fd >= 0 {
        Darwin.close(fd)
        return true
    }
    return errno != EPERM && errno != EACCES
}

/// Refusal text for `RealCommandRunner`: names the offending component so a user-owned
/// `/usr/local` (Intel-era Homebrew migration) or a `/tmp` staging path is diagnosable from the GUI.
func refusedExecutionMessage(for executablePath: String) -> String {
    let offending = insecurePathComponent(atPath: executablePath) ?? executablePath
    return "helper: refused execution of \(executablePath): \(offending) is not root-owned or is group/world-writable"
}

/// The copy can contain untrusted links, special files and hidden entries. Bind each change
/// to the inspected inode, including when tests run without root privileges.
func setSecureOwnershipRecursively(at directory: URL) throws {
    func harden(_ path: String, root: Bool) throws {
        var expected = stat()
        guard lstat(path, &expected) == 0 else { throw fileError() }
        let isDirectory = expected.st_mode & S_IFMT == S_IFDIR
        guard isDirectory || (!root && expected.st_mode & S_IFMT == S_IFREG && expected.st_nlink == 1) else {
            throw POSIXError(.EINVAL)
        }
        let fd = open(path, O_RDONLY | O_NONBLOCK | O_NOFOLLOW_ANY | O_CLOEXEC)
        guard fd >= 0 else { throw fileError() }
        defer { close(fd) }
        var actual = stat()
        guard fstat(fd, &actual) == 0, actual.st_dev == expected.st_dev, actual.st_ino == expected.st_ino,
              actual.st_mode & S_IFMT == expected.st_mode & S_IFMT else { throw POSIXError(.ESTALE) }
        let mode: mode_t = isDirectory ? 0o755 : actual.st_mode & 0o755
        guard geteuid() != 0 || fchown(fd, 0, 0) == 0, fchmod(fd, mode) == 0 else { throw fileError() }
        if isDirectory {
            for child in try directoryEntries(fd) { try harden(path + "/" + child, root: false) }
        }
    }
    try harden(physicalSystemPath(directory.path), root: true)
}

public let helperMachServiceName = "io.github.tigatron.ntfsgo.helper"

public enum FsDriver: String, Codable, Sendable {
    // Raw value matches `cli/commands/mount.sh`'s literal `--fs-driver` values (L1: ntfs-3g is
    // the implicit default, ntfs3 is opt-in only via this flag, never an `-o` token).
    case ntfs3g = "ntfs-3g"
    case ntfs3 = "ntfs3"
    // ext2/3/4: the kernel auto-detects, so this is NOT a --fs-driver value. It's the GUI's
    // signal to the helper to skip --fs-driver (ntfs-3g can't mount ext4) and pass
    // --ignore-permissions instead, so the NFS export gets all_squash,anonuid=0,anongid=0
    // (vendor vmproxy/main.rs:1327) and the macOS user can write past ext's Unix ownership.
    // Reuses the existing `driver` XPC channel — no protocol signature change. NTFS keeps
    // .ntfs3g/.ntfs3 and never gets all_squash ("do not change the NTFS part").
    case ext = "ext"
}

/// Generic passthrough result for wrapper scripts that only ever print human-readable text —
/// none of `mount.sh`/`unmount.sh`/`pf-anchor.sh`/`pf-teardown.sh` emit structured JSON, so this
/// carries the real (stdout+stderr, exit code) shape rather than inventing fields none of them
/// produce.
public struct CommandResult: Codable, Sendable {
    public var output: String
    public var exitCode: Int32

    public init(output: String, exitCode: Int32) {
        self.output = output
        self.exitCode = exitCode
    }
}

/// Each privileged mutation spends a grant for its operation. Version, drive listing,
/// security status and FDA checks need no grant. GUI self-exit only checks for active mounts.
/// The bridge uses the authorized teardown selector for exit.
@objc public protocol HelperXPCProtocol {
    /// `device` is re-validated against `deviceNamePattern` inside the helper before any shell
    /// call — never trusts the caller (§3). `driver`'s raw value must match `FsDriver`.
    /// `readOnly`: appends `ro` to the NFS client mount options (`cli/lib/nfs-mount.sh`'s
    /// `--read-only` flag) — the only real lever for a requested read-only mount, since
    /// anylinuxfs/ntfs-3g have no mode-request flag of their own (confirmed: no `force`/mode
    /// field on `MountCmd` in the vendored `cli.rs`; ntfs-3g's own dirty-journal check is the
    /// only thing that can *also* force read-only, independent of this flag).
    func mount(device: String, driver: String, mountPoint: String?, readOnly: Bool, recoveryKey: String?, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func mountWithContext(device: String, driver: String, mountPoint: String?, readOnly: Bool, recoveryKey: String?, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func mountWithOptions(device: String, driver: String, mountPoint: String?, readOnly: Bool, noBrowse: Bool, recoveryKey: String?, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func unmountWithContext(target: String, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func unmountAllWithContext(targets: [String], source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func installCLIShim(forceBackup: Bool, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func uninstallCLIShim(restoreBackup: Bool, authorization: Data, reply: @escaping (Data?, String?) -> Void)
    func exitHelper(authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// `target` is re-validated against `isValidUnmountTarget` inside the helper.
    func unmount(target: String, authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Quit with drives mounted: every target is validated before any runs, all are unmounted
    /// under one `.unmount` authorization (one password sheet), then stale sessions are
    /// reconciled. At most `maxUnmountAllTargets` targets.
    func unmountAll(targets: [String], authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Removes one recorded session, or reconciles stale sessions when nil. Never flushes a
    /// global/shared anchor, so one mount cannot invalidate another mount's protection.
    func teardown(sessionID: String?, authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Removes `installPrefix` (the app's runtime tree) plus the real invoking user's
    /// `~/Library/Application Support/ntfsgo` (guest + settings) and
    /// `~/Library/Logs/ntfsgo`, public progress, the managed shim and its backups.
    /// Foreign commands stay in place, as does the helper (see
    /// `uninstallHelper`). Rejects while any NFS mount is active, same safety check
    /// `uninstall.sh` makes.
    func removeDependencies(authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Un-blesses this helper: deletes its own `/Library/LaunchDaemons` plist and
    /// `/Library/PrivilegedHelperTools` binary, replies to the client, then `launchctl bootout`s
    /// its own launchd job last. The last XPC call any client should make — the mach service is
    /// gone once this returns. Combined with `removeDependencies`, this is what lets "drag the
    /// app to Trash" leave zero leftovers.
    func uninstallHelper(authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Runs the bundled `install.sh` (staged read-only inside the calling app's own
    /// `Contents/Resources/cli-src/`, `build/package-app.sh`) as this already-root helper
    /// process, as the `app` product into `installPrefix`, never linked onto the user's Terminal
    /// PATH. `installScriptPath` is re-validated inside the helper (§3: never trust
    /// the caller) before any shell call — must resolve to a real file whose path literally
    /// ends `/Contents/Resources/cli-src/install.sh`, the one fixed layout this script ever
    /// produces; nothing else is accepted regardless of what the GUI sends.
    func stageCLI(installScriptPath: String, authorization: Data, reply: @escaping (Data?, String?) -> Void)

    /// Reports the CLI tree hash this specific running helper binary was built with
    /// (`expectedCLITreeHash`, same value `stageCLI` gates on). Has nothing to do with staging —
    /// it exists so `HelperInstaller` can tell "a helper is registered" (`SMJobCopyDictionary`,
    /// which only proves *some* job exists under the label — see its own doc comment) apart from
    /// "the registered helper is *this build's* helper." A daemon left running from a previous
    /// build reports its own old hash (or, for a helper old enough to predate this method
    /// entirely, doesn't answer at all) — both read as stale to the caller.
    func version(reply: @escaping (String?) -> Void)

    /// Prepares the shared user guest and runs the Microsoft and Linux probes through list-for-app.sh.
    func listDrives(reply: @escaping (Data?, String?) -> Void)

    /// GUI self-exit keeps the launchd registration and refuses while an NFS mount is active.
    func exitHelper(reply: @escaping (Data?, String?) -> Void)

    /// Checks whether the helper can open the TCC database for reading.
    func checkFDA(reply: @escaping (Bool) -> Void)

    /// Read-only: runs `libexec/ntfsmac/lib/security-status.sh <device>`, which re-verifies the
    /// root-only per-session state against live PF/route/mount state and prints only fixed
    /// security_* tokens. `device` is re-validated here. Mutates nothing.
    func securityStatus(device: String, reply: @escaping (Data?, String?) -> Void)
}

/// The pre-T12 unauthenticated uninstall selector (`uninstallHelperWithReply:`). Only the GUI uses
/// it, and only to clear a *stale* helper left by an older build before re-blessing; the current
/// helper does not export it, so it is not a way around authorization.
@objc public protocol LegacyHelperUninstallXPCProtocol {
    func uninstallHelper(reply: @escaping (Data?, String?) -> Void)
}

public let maxUnmountAllTargets = 64

/// The one place both ends build the XPC interface, so collection argument classes match.
public func makeHelperXPCInterface() -> NSXPCInterface {
    let interface = NSXPCInterface(with: HelperXPCProtocol.self)
    interface.setClasses(
        NSSet(array: [NSArray.self, NSString.self]) as! Set<AnyHashable>,
        for: #selector(HelperXPCProtocol.unmountAll(targets:authorization:reply:)),
        argumentIndex: 0,
        ofReply: false
    )
    interface.setClasses(
        NSSet(array: [NSArray.self, NSString.self]) as! Set<AnyHashable>,
        for: #selector(HelperXPCProtocol.unmountAllWithContext(targets:source:opID:callerPID:authorization:reply:)),
        argumentIndex: 0, ofReply: false
    )
    return interface
}

/// Seam for `HelperService` so unit tests can assert on the exact argv built for a request
/// without ever spawning a real (privileged) process. `RealCommandRunner` is the only
/// production implementation.
public protocol PrivilegedCommandRunning {
    func run(_ executablePath: String, _ arguments: [String]) -> CommandResult
    func run(_ executablePath: String, _ arguments: [String], timeout: TimeInterval) -> CommandResult
    func runPipingStdin(_ input: String, to executablePath: String, _ arguments: [String]) -> CommandResult
}

extension PrivilegedCommandRunning {
    public func run(_ executablePath: String, _ arguments: [String], timeout: TimeInterval) -> CommandResult {
        run(executablePath, arguments)
    }
}

public struct RealCommandRunner: PrivilegedCommandRunning {
    public static let timeoutExitCode: Int32 = 124

    public init() {}

    private func configureEnvironment(for process: Process) {
        var env = ProcessInfo.processInfo.environment.filter { !$0.key.hasPrefix("ALFS_PASSPHRASE") }
        if let connection = NSXPCConnection.current() {
            let uid = connection.effectiveUserIdentifier
            let gid = connection.effectiveGroupIdentifier
            env["SUDO_UID"] = String(uid)
            env["SUDO_GID"] = String(gid)
            if let pw = getpwuid(uid) {
                if let dir = pw.pointee.pw_dir {
                    env["HOME"] = String(cString: dir)
                }
                if let name = pw.pointee.pw_name {
                    let username = String(cString: name)
                    env["SUDO_USER"] = username
                    env["USER"] = username
                    env["LOGNAME"] = username
                }
            }
        }
        if let home = env["HOME"] {
            env["NTFSMAC_PRESERVE_PRIVATE_RELAY"] = Self.preservePrivateRelay(home: URL(fileURLWithPath: home)) ? "1" : nil
        }
        process.environment = env
    }

    static func preservePrivateRelay(home: URL) -> Bool {
        struct Settings: Decodable { let preserve_private_relay: Bool? }
        let config = appProfileDirectory(home: home).appendingPathComponent("config.json")
        if let bytes = try? readRegularFile(AT_FDCWD, config.path),
           let settings = try? JSONDecoder().decode(Settings.self, from: bytes) {
            return settings.preserve_private_relay ?? false
        }
        let prefs = home.appendingPathComponent("Library/Preferences/io.github.tigatron.ntfsgo.plist")
        guard let bytes = try? readRegularFile(AT_FDCWD, prefs.path),
              let dict = try? PropertyListSerialization.propertyList(from: bytes, format: nil) as? [String: Any]
        else { return false }
        return dict["io.github.tigatron.ntfsgo.settings.preservePrivateRelay"] as? Bool == true
    }

    private func createSecureOutputFile() -> (url: URL, handle: FileHandle)? {
        let outputURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("ntfsgo-command-\(UUID().uuidString)")
        let fd = open(outputURL.path, O_RDWR | O_CREAT | O_EXCL, 0o600)
        guard fd >= 0 else { return nil }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        return (outputURL, handle)
    }

    public func run(_ executablePath: String, _ arguments: [String]) -> CommandResult {
        if geteuid() == 0 && !isSecureRootOwnedExecutable(atPath: executablePath) {
            return CommandResult(output: refusedExecutionMessage(for: executablePath), exitCode: -1)
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executablePath)
        process.arguments = arguments
        configureEnvironment(for: process)

        guard let (outputURL, outputHandle) = createSecureOutputFile() else {
            return CommandResult(output: "helper: failed to create command output file", exitCode: -1)
        }
        defer {
            try? outputHandle.close()
            try? FileManager.default.removeItem(at: outputURL)
        }
        process.standardOutput = outputHandle
        process.standardError = outputHandle

        do {
            try process.run()
        } catch {
            return CommandResult(output: "helper: failed to launch \(executablePath): \(error)", exitCode: -1)
        }

        process.waitUntilExit()
        try? outputHandle.synchronize()
        let output = (try? String(contentsOf: outputURL, encoding: .utf8)) ?? ""
        return CommandResult(output: output, exitCode: process.terminationStatus)
    }

    /// Runs an unprivileged or otherwise bounded command. The protocol requirement above stays
    /// unbounded because helper mount/install operations have their own lifecycle contracts; the
    /// GUI drive scanner opts into this overload so a wedged raw-device probe cannot live forever.
    /// A temporary file avoids pipe-buffer and inherited-pipe EOF traps if the child spawns its
    /// own short-lived probe subprocess before the timeout fires.
    public func run(
        _ executablePath: String,
        _ arguments: [String],
        timeout: TimeInterval
    ) -> CommandResult {
        if geteuid() == 0 && !isSecureRootOwnedExecutable(atPath: executablePath) {
            return CommandResult(output: refusedExecutionMessage(for: executablePath), exitCode: -1)
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executablePath)
        process.arguments = arguments
        configureEnvironment(for: process)

        guard let (outputURL, outputHandle) = createSecureOutputFile() else {
            return CommandResult(output: "helper: failed to create command output file", exitCode: -1)
        }
        defer {
            try? outputHandle.close()
            try? FileManager.default.removeItem(at: outputURL)
        }
        process.standardOutput = outputHandle
        process.standardError = outputHandle

        do {
            try process.run()
        } catch {
            return CommandResult(output: "helper: failed to launch \(executablePath): \(error)", exitCode: -1)
        }

        let processGroup = DispatchGroup()
        processGroup.enter()
        DispatchQueue.global(qos: .utility).async {
            process.waitUntilExit()
            processGroup.leave()
        }

        var timedOut = false
        let timeoutMilliseconds = max(1, Int(timeout * 1_000))
        if processGroup.wait(timeout: .now() + .milliseconds(timeoutMilliseconds)) == .timedOut {
            timedOut = true
            process.terminate()
            // A process stuck in a kernel-backed device operation may ignore SIGTERM. Keep the
            // caller bounded and escalate only that exact child after a short grace period.
            if processGroup.wait(timeout: .now() + .milliseconds(250)) == .timedOut {
                if process.isRunning {
                    _ = Darwin.kill(process.processIdentifier, SIGKILL)
                }
                _ = processGroup.wait(timeout: .now() + .milliseconds(250))
            }
        }

        try? outputHandle.synchronize()
        let output = (try? String(contentsOf: outputURL, encoding: .utf8)) ?? ""
        if timedOut {
            let suffix = output.isEmpty ? "" : "\n\(output)"
            return CommandResult(output: "command timed out\(suffix)", exitCode: Self.timeoutExitCode)
        }
        return CommandResult(output: output, exitCode: process.terminationStatus)
    }

    public func runPipingStdin(_ input: String, to executablePath: String, _ arguments: [String]) -> CommandResult {
        if geteuid() == 0 && !isSecureRootOwnedExecutable(atPath: executablePath) {
            return CommandResult(output: refusedExecutionMessage(for: executablePath), exitCode: -1)
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executablePath)
        process.arguments = arguments
        configureEnvironment(for: process)

        guard let (outputURL, outputHandle) = createSecureOutputFile() else {
            return CommandResult(output: "helper: failed to create command output file", exitCode: -1)
        }
        defer {
            try? outputHandle.close()
            try? FileManager.default.removeItem(at: outputURL)
        }

        let inPipe = Pipe()
        process.standardInput = inPipe
        process.standardOutput = outputHandle
        process.standardError = outputHandle

        do {
            try process.run()
        } catch {
            return CommandResult(output: "helper: failed to launch \(executablePath): \(error)", exitCode: -1)
        }
        do {
            try inPipe.fileHandleForWriting.write(contentsOf: input.data(using: .utf8) ?? Data())
        } catch {
            // EPIPE or child closed pipe early
        }
        try? inPipe.fileHandleForWriting.close()
        process.waitUntilExit()
        try? outputHandle.synchronize()
        let output = (try? String(contentsOf: outputURL, encoding: .utf8)) ?? ""
        return CommandResult(output: output, exitCode: process.terminationStatus)
    }
}

/// Implements the minimal privileged XPC surface (§3, `3-xpc-helper`'s Do clause). Every method
/// re-validates its own input before `runner` ever sees it — the helper
/// treats every caller as hostile regardless of what the GUI/CLI already checked.
public final class HelperService: NSObject, HelperXPCProtocol {
    /// One lock across every connection-owned HelperService instance. Mutating calls must not
    /// interleave a mount with teardown/staging/removal: that could erase a freshly created
    /// session anchor or delete the CLI while a privileged operation is starting.
    private static let mutationLock = NSLock()
    private let runner: PrivilegedCommandRunning
    private let runtimePrefix: String
    private let expectedCLITreeHash: String
    private let exitSink: @Sendable () -> Void
    private let fdaCheck: (@Sendable () -> Bool)?
    private let stagingRoot: String
    private let legacyStagedPrefix: String
    private let retiredRuntimePaths: [String]
    private let authorizer: AuthorizationVerifying
    private let replayGuard: AuthorizationReplayGuard
    private let rightsRemover: @Sendable () -> Void
    private let callerAppBundleURL: URL?
    private let verifyCallerBundle: @Sendable (URL) -> Bool
    private let userHome: URL?
    private let opsStateStore: OpsStateStore
    private let cliShimManager: CLIShimManager

    /// Production uses a fixed runtime, the compiled manifest and the current XPC peer's home.
    /// Tests can isolate these paths and inject an authorizer and a bundle verifier.
    public init(
        authorizer: AuthorizationVerifying = SystemAuthorizationVerifier(),
        replayGuard: AuthorizationReplayGuard = .shared,
        rightsRemover: @Sendable @escaping () -> Void = { OperationRights.removeAll() },
        runner: PrivilegedCommandRunning,
        ntfsmacPrefix: String? = nil,
        expectedCLITreeHash: String = GeneratedCLIManifest.expectedTreeHashHex,
        exitSink: @Sendable @escaping () -> Void = { exit(0) },
        fdaCheck: (@Sendable () -> Bool)? = nil,
        stagingRoot: String = helperStagingRoot,
        legacyStagedPrefix: String = legacyHelperStagedPrefix,
        retiredRuntimePaths: [String] = retiredRuntimeStatePaths,
        callerAppBundleURL: URL? = nil,
        verifyCallerBundle: @escaping @Sendable (URL) -> Bool = { _ in false },
        userHome: URL? = nil,
        opsStateStore: OpsStateStore = OpsStateStore(),
        cliShimManager: CLIShimManager = CLIShimManager()
    ) {
        self.runner = runner
        self.runtimePrefix = ntfsmacPrefix ?? installPrefix
        self.verifyCallerBundle = verifyCallerBundle
        self.userHome = userHome
        self.expectedCLITreeHash = expectedCLITreeHash
        self.exitSink = exitSink
        self.fdaCheck = fdaCheck
        self.stagingRoot = stagingRoot
        self.legacyStagedPrefix = legacyStagedPrefix
        self.retiredRuntimePaths = retiredRuntimePaths
        self.authorizer = authorizer
        self.replayGuard = replayGuard
        self.rightsRemover = rightsRemover
        self.callerAppBundleURL = callerAppBundleURL
        self.opsStateStore = opsStateStore
        self.cliShimManager = cliShimManager
    }

    /// Spends `authorization` for `operation`; on failure replies with a rejection. Runs before any
    /// input is used, so an unauthorized caller learns nothing beyond "not authorized".
    private func authorize(_ operation: PrivilegedOperation, _ authorization: Data, reply: (Data?, String?) -> Void) -> Bool {
        guard replayGuard.claim(externalForm: authorization, operation: operation),
              authorizer.verify(operation, externalForm: authorization)
        else {
            reply(nil, "rejected: not authorized for \(operation.rawValue)")
            return false
        }
        return true
    }

    private func encode(_ result: CommandResult, reply: (Data?, String?) -> Void) {
        guard let data = try? JSONEncoder().encode(result) else {
            reply(nil, "helper: failed to encode result")
            return
        }
        reply(data, nil)
    }

    public func mount(device: String, driver: String, mountPoint: String?, readOnly: Bool, recoveryKey: String?, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        mountWithOptions(device: device, driver: driver, mountPoint: mountPoint, readOnly: readOnly,
                         noBrowse: false, recoveryKey: recoveryKey, source: "gui", opID: UUID().uuidString,
                         callerPID: NSXPCConnection.current()?.processIdentifier ?? -1, authorization: authorization, reply: reply)
    }

    public func mountWithContext(device: String, driver: String, mountPoint: String?, readOnly: Bool, recoveryKey: String?, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        mountWithOptions(device: device, driver: driver, mountPoint: mountPoint, readOnly: readOnly,
                         noBrowse: false, recoveryKey: recoveryKey, source: source, opID: opID,
                         callerPID: callerPID, authorization: authorization, reply: reply)
    }

    public func mountWithOptions(device: String, driver: String, mountPoint: String?, readOnly: Bool, noBrowse: Bool, recoveryKey: String?, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.mount, authorization, reply: reply) else { return }
        guard let origin = OpsSource(rawValue: source), OpsStateRecord.validID(opID) else {
            reply(nil, "rejected: invalid operation context")
            return
        }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard validateDevice(device) else {
            reply(nil, "rejected: device \"\(device)\" does not match \(deviceNamePattern)")
            return
        }
        guard let fsDriver = FsDriver(rawValue: driver) else {
            reply(nil, "rejected: unknown driver \"\(driver)\"")
            return
        }
        if let mountPoint, !isValidMountPoint(mountPoint) {
            reply(nil, "rejected: mountPoint \"\(mountPoint)\" is not a valid /Volumes/ path")
            return
        }
        if let recoveryKey, !isValidRecoveryKey(recoveryKey) {
            reply(nil, "rejected: invalid BitLocker password or recovery key")
            return
        }
        var record = OpsStateRecord(opID: opID, device: device, source: origin, action: .mount,
                                    mode: readOnly ? "read-only" : "read-write", phase: .probing,
                                    pid: callerPID < 0 ? nil : callerPID)
        opsStateStore.publish(record)
        var args = [device]
        if let mountPoint { args.append(mountPoint) }
        if fsDriver == .ext {
            // ext: no --fs-driver (kernel auto-detects; ntfs-3g can't mount ext4) + all_squash
            // so the macOS user can write past ext's Unix ownership. NTFS keeps --fs-driver.
            args.append("--ignore-permissions")
        } else {
            args.append(contentsOf: ["--fs-driver", fsDriver.rawValue])
        }
        if readOnly { args.append("--read-only") }
        if noBrowse { args.append("--no-browse") }
        let executable = "\(runtimePrefix)/bin/ntfsgo"
        record.phase = .bootingVM
        record.updatedAt = Date().ISO8601Format()
        opsStateStore.publish(record)
        let result: CommandResult
        if let recoveryKey {
            args.append("--bitlocker-credential-stdin")
            result = runner.runPipingStdin(recoveryKey + "\n", to: executable, ["mount"] + args)
        } else {
            args.append("--credential-required-error")
            result = runner.run(executable, ["mount"] + args)
        }
        record.finish(result)
        opsStateStore.publish(record)
        encode(result, reply: reply)
    }

    public func unmount(target: String, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        unmountWithContext(target: target, source: "gui", opID: UUID().uuidString,
                           callerPID: NSXPCConnection.current()?.processIdentifier ?? -1, authorization: authorization, reply: reply)
    }

    public func unmountWithContext(target: String, source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.unmount, authorization, reply: reply) else { return }
        guard let origin = OpsSource(rawValue: source), OpsStateRecord.validID(opID) else {
            reply(nil, "rejected: invalid operation context")
            return
        }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard isValidUnmountTarget(target) else {
            reply(nil, "rejected: unmount target \"\(target)\" is neither a valid device nor a /Volumes/ path")
            return
        }
        encode(runUnmount(target, prefix: runtimePrefix, source: origin, opID: opID, pid: callerPID), reply: reply)
    }

    private func runUnmount(_ target: String, prefix: String, source: OpsSource, opID: String, pid: Int32) -> CommandResult {
        let record = unmountDevice(target).map {
            OpsStateRecord(opID: opID, device: $0, source: source, action: .unmount, mode: "",
                           phase: .unmounting, pid: pid < 0 ? nil : pid)
        }
        if let record { opsStateStore.publish(record) }
        let result = runner.run("\(prefix)/bin/ntfsgo", ["unmount", target], timeout: 30.0)
        if var finished = record {
            finished.finish(result)
            opsStateStore.publish(finished)
        }
        return result
    }

    public func unmountAll(targets: [String], authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        unmountAllWithContext(targets: targets, source: "gui", opID: UUID().uuidString,
                           callerPID: NSXPCConnection.current()?.processIdentifier ?? -1, authorization: authorization, reply: reply)
    }

    public func unmountAllWithContext(targets: [String], source: String, opID: String, callerPID: Int32, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.unmount, authorization, reply: reply) else { return }
        guard let origin = OpsSource(rawValue: source), OpsStateRecord.validID(opID) else {
            reply(nil, "rejected: invalid operation context")
            return
        }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard !targets.isEmpty, targets.count <= maxUnmountAllTargets else {
            reply(nil, "rejected: unmountAll needs 1...\(maxUnmountAllTargets) targets")
            return
        }
        if let bad = targets.first(where: { !isValidUnmountTarget($0) }) {
            reply(nil, "rejected: unmount target \"\(bad)\" is neither a valid device nor a /Volumes/ path")
            return
        }
        let prefix = runtimePrefix
        var outputs: [String] = []
        var firstFailure: Int32 = 0
        for target in targets {
            let result = runUnmount(target, prefix: prefix, source: origin, opID: opID, pid: callerPID)
            if !result.output.isEmpty { outputs.append(result.output) }
            if result.exitCode != 0 && firstFailure == 0 { firstFailure = result.exitCode }
        }
        // Same reconcile the GUI's Quit used to request separately; covered by this one approval.
        let reconcile = runner.run("\(prefix)/libexec/ntfsmac/lib/pf-teardown.sh", [], timeout: 30.0)
        if !reconcile.output.isEmpty { outputs.append(reconcile.output) }
        if firstFailure == 0 { firstFailure = Self.cleanupExitCode(reconcile) }
        encode(CommandResult(output: outputs.joined(separator: "\n"), exitCode: firstFailure), reply: reply)
    }

    private static func cleanupExitCode(_ reconcile: CommandResult) -> Int32 {
        if reconcile.exitCode != 0 { return reconcile.exitCode }
        return reconcile.output.contains("=unknown") || reconcile.output.contains("=notEnforced") ? 1 : 0
    }

    public func teardown(sessionID: String?, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.teardown, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        if let sessionID, !validateDevice(sessionID) {
            reply(nil, "rejected: sessionID \"\(sessionID)\" does not match \(deviceNamePattern)")
            return
        }
        var args: [String] = []
        if let sessionID { args.append(sessionID) }
        let result = runner.run("\(runtimePrefix)/libexec/ntfsmac/lib/pf-teardown.sh", args, timeout: 30.0)
        encode(result, reply: reply)
    }

    public func installCLIShim(forceBackup: Bool, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.cliShim, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard let app = callerAppBundleURL, let target = CLIShimManager.executable(in: app),
              verifyCallerBundle(app) else {
            replyShim(CLIShimResult(errorCode: "ERR_SHIM_TARGET"), reply: reply)
            return
        }
        replyShim(cliShimManager.install(appBundleURL: app, forceBackup: forceBackup, verifiedExecutable: target),
                  reply: reply)
    }

    public func uninstallCLIShim(restoreBackup: Bool, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.cliShim, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard let app = callerAppBundleURL, verifyCallerBundle(app) else {
            replyShim(CLIShimResult(errorCode: "ERR_SHIM_TARGET"), reply: reply)
            return
        }
        replyShim(cliShimManager.uninstall(restoreBackup: restoreBackup), reply: reply)
    }

    private func replyShim(_ result: CLIShimResult, reply: (Data?, String?) -> Void) {
        reply(try? JSONEncoder().encode(result), result.ok ? nil : result.errorCode)
    }

    public func removeDependencies(authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.remove, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard noActiveNfsMount() else {
            reply(nil, "rejected: an NFS mount is currently active — unmount it first")
            return
        }

        let cleanup = runner.run("\(runtimePrefix)/libexec/ntfsmac/lib/pf-teardown.sh", [], timeout: 30.0)
        guard Self.cleanupExitCode(cleanup) == 0 else {
            reply(nil, "rejected: session security cleanup could not be proven")
            return
        }
        // A mount outside the helper can appear during reconciliation.
        guard noActiveNfsMount() else {
            reply(nil, "rejected: an NFS mount became active — aborting before removing files")
            return
        }

        // Keep removing independent items. Return only fixed component names, never rm output.
        var failures: [String] = []
        do { try opsStateStore.removeAll() }
        catch { failures.append("ops") }
        let shim = cliShimManager.removeManagedIfPresent()
        if !shim.ok && shim.errorCode != "ERR_SHIM_FOREIGN" { failures.append("cli-shim") }

        for (name, path) in [("runtime", runtimePrefix), ("staging", stagingRoot)] {
            if runner.run("/bin/rm", ["-rf", path]).exitCode != 0 { failures.append(name) }
        }
        if runtimePrefix == installPrefix {
            // The shared parent may intentionally still hold backups or unrelated files.
            _ = runner.run("/bin/rmdir", [(installPrefix as NSString).deletingLastPathComponent])
        }
        if let home = userHome ?? Self.invokingUserHomeDirectory() {
            for (name, directory) in [("profile", appProfileDirectory(home: home)), ("logs", appLogDirectory(home: home))] {
                do { try removeUserStateDirectory(directory, home: home) }
                catch { failures.append(name) }
            }
        } else if NSXPCConnection.current() != nil {
            failures.append("user-state")
        }

        let output = failures.map { "failed: " + $0 }.joined(separator: "\n")
        encode(CommandResult(output: output, exitCode: failures.isEmpty ? 0 : 1), reply: reply)
    }

    /// Only the per-user guest, settings and logs shared by the ntfsgo app and CLI.
    public static func appUserStatePaths(home: URL) -> [String] {
        [appProfileDirectory(home: home).path, appLogDirectory(home: home).path]
    }

    private func noActiveNfsMount() -> Bool {
        let result = runner.run("/sbin/mount", ["-t", "nfs"])
        return result.exitCode == 0 && result.output.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    public func stageCLI(installScriptPath: String, authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.install, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard isValidStageCLIPath(installScriptPath) else {
            reply(nil, "rejected: installScriptPath \"\(installScriptPath)\" is not a bundled install.sh")
            return
        }
        // Never let a linked install.sh select another source tree.
        let path = physicalSystemPath(installScriptPath)
        let script = open(path, O_RDONLY | O_NONBLOCK | O_NOFOLLOW_ANY | O_CLOEXEC)
        guard script >= 0 else {
            reply(nil, "rejected: bundled install.sh is missing or unsafe")
            return
        }
        defer { close(script) }
        var source = stat()
        guard fstat(script, &source) == 0, source.st_mode & S_IFMT == S_IFREG else {
            reply(nil, "rejected: bundled install.sh must be a regular file")
            return
        }
        let cliSrcDir = URL(fileURLWithPath: path).deletingLastPathComponent()

        // TOCTOU mitigation: stage cli-src into a secure 0700 root:wheel directory before hashing
        // and executing, preventing unprivileged users from swapping files mid-flight. The parent
        // is `stagingRoot` (not /tmp, issue #29) so every ancestor passes the runner's root-path check.
        guard let staging = try? prepareStagingRoot() else {
            reply(nil, "rejected: staging root \(stagingRoot) is not a secure root-owned directory")
            return
        }
        defer { close(staging.fd) }
        let stageName = "stage-\(UUID().uuidString)"
        guard mkdirat(staging.fd, stageName, 0o700) == 0 else {
            reply(nil, "rejected: failed to create secure staging directory: \(String(cString: strerror(errno)))")
            return
        }
        defer { try? removeEntry(in: staging.fd, name: stageName, device: staging.device) }
        let secureStagingDir = URL(fileURLWithPath: stagingRoot).appendingPathComponent(stageName)
        let stagedCliSrcDir = secureStagingDir.appendingPathComponent("cli-src")
        do {
            let fd = try openDirectory(secureStagingDir.path, create: false, mode: 0o700)
            defer { close(fd) }
            try FileManager.default.copyItem(at: cliSrcDir, to: stagedCliSrcDir)
            try setSecureOwnershipRecursively(at: stagedCliSrcDir)
        } catch {
            reply(nil, "rejected: could not securely stage cli-src")
            return
        }

        guard let actualHash = computeTreeHash(at: stagedCliSrcDir), actualHash == expectedCLITreeHash else {
            reply(nil, "rejected: cli-src content does not match the hash pinned into this helper at build time — refusing (possible tampering)")
            return
        }
        removeLegacyHelperStagedCLI()
        for path in retiredRuntimePaths {
            try? FileManager.default.removeItem(atPath: path)
        }
        // Idempotency: if the installed CLI tree already matches this helper's pinned hash, skip
        // the reinstall. Without this, a new app build re-blesses the helper but `CLIAutoStager`
        // never re-stages (it skips on "any ntfsgo installed"), so the installed `ntfsgo` stays
        // stale and rejects flags the new helper sends (e.g. --ignore-permissions). The marker is
        // written by this helper after a successful install, so a mismatch/missing marker means
        // "stale or first run" → run install.sh, then refresh the marker.
        let markerPath = "\(installPrefix)/libexec/ntfsmac/cli-tree.sha256"
        if let marker = try? String(contentsOfFile: markerPath, encoding: .utf8),
           marker.trimmingCharacters(in: .whitespacesAndNewlines) == expectedCLITreeHash {
            encode(CommandResult(output: "cli already current", exitCode: 0), reply: reply)
            return
        }
        let stagedScriptPath = stagedCliSrcDir.appendingPathComponent("install.sh")
        // The signed bundle contains data only under Resources. Activate only
        // the verified private copy, never the original in the user's app.
        guard chmod(stagedScriptPath.path, 0o700) == 0 else {
            reply(nil, "rejected: cannot enable verified runtime installer")
            return
        }
        let result = runner.run(stagedScriptPath.path, ["--no-path-link", "--product", "app", "--prefix", installPrefix])
        if result.exitCode == 0 {
            try? expectedCLITreeHash.write(toFile: markerPath, atomically: true, encoding: .utf8)
        }
        encode(result, reply: reply)
    }

    /// D10: an app update never leaves the CLI tree an older app version staged behind. Only a
    /// tree carrying this helper's marker is removed, and never while anything is mounted.
    private func removeLegacyHelperStagedCLI() {
        let marker = "\(legacyStagedPrefix)/libexec/ntfsmac/cli-tree.sha256"
        guard FileManager.default.fileExists(atPath: marker), noActiveNfsMount() else { return }
        _ = runner.run("/bin/rm", ["-rf", legacyStagedPrefix])
    }

    /// Creates `stagingRoot` (0700, root:wheel when root) if missing, then verifies it is a real
    /// directory (not a symlink) that isn't group/world-writable and, when running as root, is
    /// root-owned. Also removes `stage-*` leftovers from a helper that crashed mid-stage — only
    /// direct children with that prefix, nothing else in the root is touched. The caller owns
    /// the verified descriptor through creation and cleanup of its own stage directory.
    private func prepareStagingRoot() throws -> (fd: Int32, device: dev_t) {
        let fd = try openDirectory(stagingRoot, create: true, mode: 0o700)
        do {
            var st = stat()
            guard fstat(fd, &st) == 0, st.st_mode & 0o777 == 0o700, st.st_uid == geteuid(),
                  geteuid() != 0 || st.st_gid == 0 else { throw POSIXError(.EPERM) }
            for name in try directoryEntries(fd) where name.hasPrefix("stage-") {
                try removeEntry(in: fd, name: name, device: st.st_dev)
            }
            return (fd, st.st_dev)
        } catch {
            close(fd)
            throw error
        }
    }

    public func version(reply: @escaping (String?) -> Void) {
        reply(expectedCLITreeHash)
    }

    public func listDrives(reply: @escaping (Data?, String?) -> Void) {
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        // Lists through the guest a GUI mount uses (the user's ntfsgo folder), prepared from
        // the bundled guest first when needed. A root-owned state folder can't work: anylinuxfs
        // sets its guest up as the user, which failed with "permission denied" and listed nothing.
        let script = "\(runtimePrefix)/libexec/ntfsmac/lib/list-for-app.sh"
        guard FileManager.default.isExecutableFile(atPath: script) else {
            reply(nil, "rejected: drive listing script not found or not executable at \(script)")
            return
        }
        // The runner itself refuses a script whose path isn't root-owned and locked down.
        // Preparing the guest (it may unpack the bundled one, a few seconds) is its own step, so
        // each listing gets a short limit. A step that times out is retried once: the first run
        // after a fresh install was seen to stall (a listing inside anylinuxfs; the setup after the
        // guest had unpacked), and the retry is quick.
        func retriedOnTimeout(_ argument: String, timeout: TimeInterval) -> CommandResult {
            let first = runner.run(script, [argument], timeout: timeout)
            guard first.exitCode == RealCommandRunner.timeoutExitCode else { return first }
            return runner.run(script, [argument], timeout: timeout)
        }
        let prepare = retriedOnTimeout("--prepare", timeout: 90.0)
        guard prepare.exitCode == 0 else {
            encode(prepare, reply: reply)
            return
        }
        let microsoft = retriedOnTimeout("--microsoft", timeout: 20.0)
        // Linux drives can need the guest VM started to be identified, so they get longer.
        let linux = retriedOnTimeout("--linux", timeout: 45.0)
        let exitCode: Int32
        let combinedOutput: String
        if microsoft.exitCode == 0 || linux.exitCode == 0 {
            exitCode = 0
            var outputs: [String] = []
            if !microsoft.output.isEmpty { outputs.append(microsoft.output) }
            if !linux.output.isEmpty { outputs.append(linux.output) }
            combinedOutput = outputs.joined(separator: "\n")
        } else {
            exitCode = microsoft.exitCode != 0 ? microsoft.exitCode : linux.exitCode
            combinedOutput = [microsoft.output, linux.output].filter { !$0.isEmpty }.joined(separator: "\n")
        }
        encode(CommandResult(output: combinedOutput, exitCode: exitCode), reply: reply)
    }

    /// Deliberately does not take `mutationLock`: the status script only reads state and live
    /// PF/route/mount tables, and the GUI polls it while the popover is open. Holding the lock
    /// would queue every refresh behind a mount that can take a minute. A status read racing a
    /// mount just sees the pre- or post-mount state; the next refresh corrects it.
    public func securityStatus(device: String, reply: @escaping (Data?, String?) -> Void) {
        guard validateDevice(device) else {
            reply(nil, "rejected: device \"\(device)\" does not match \(deviceNamePattern)")
            return
        }
        let result = runner.run("\(runtimePrefix)/libexec/ntfsmac/lib/security-status.sh", [device], timeout: 10.0)
        encode(result, reply: reply)
    }

    public func checkFDA(reply: @escaping (Bool) -> Void) {
        if let check = fdaCheck {
            reply(check())
            return
        }
        reply(fullDiskAccessGranted(probing: fullDiskAccessProbePath))
    }

    public func uninstallHelper(authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.uninstall, authorization, reply: reply) else { return }
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        let label = helperMachServiceName
        rightsRemover()
        _ = runner.run("/bin/rm", ["-f", "/Library/LaunchDaemons/\(label).plist"])
        // Deleting our own running binary is safe on Unix — the inode stays valid until this
        // process exits.
        let removeBinary = runner.run("/bin/rm", ["-f", "/Library/PrivilegedHelperTools/\(label)"])
        _ = runner.run("/usr/bin/tccutil", ["reset", "SystemPolicyAllFiles", label])
        _ = runner.run("/usr/bin/tccutil", ["reset", "All", label])
        _ = runner.run("/bin/launchctl", ["enable", "system/\(label)"])
        encode(removeBinary, reply: reply)
        // `bootout` sends this very process a kill signal and (per its documented semantics)
        // can finish tearing the process down before a reply queued *after* it would ever reach
        // the client — confirmed live as the actual cause of "can't communicate with helper" on
        // every uninstall attempt on a real second Mac (this bug reproduces independent of the
        // app's install path or quarantine state; it's a self-inflicted race, not either of
        // those). Replying first, then self-terminating last, is the fix: nothing after this
        // point should assume the helper is still reachable.
        _ = runner.run("/bin/launchctl", ["bootout", "system/\(label)"])
    }

    public func exitHelper(authorization: Data, reply: @escaping (Data?, String?) -> Void) {
        guard authorize(.teardown, authorization, reply: reply) else { return }
        exitHelper(reply: reply)
    }

    public func exitHelper(reply: @escaping (Data?, String?) -> Void) {
        Self.mutationLock.lock()
        defer { Self.mutationLock.unlock() }
        guard noActiveNfsMount() else {
            reply(nil, "rejected: cannot exit helper while NFS mounts are active")
            return
        }
        // Reply first, then self-terminate — same ordering as `uninstallHelper`: a reply queued
        // after `exit(0)` never reaches the client and the GUI's `await` hangs. `exitSink`
        // defaults to `exit(0)` in production; tests inject a capturing closure so they can
        // assert the call happened without terminating the test process.
        reply(Data(), nil)
        exitSink()
    }

    /// The GUI runs unprivileged as the real logged-in user; this helper runs as root under
    /// launchd, so `NSHomeDirectory()`/`$HOME` here would resolve to *root's* home, not the
    /// user's. `NSXPCConnection.current()` returns the connection driving the call presently in
    /// flight (Apple's documented pattern for this), and `effectiveUserIdentifier` is a
    /// kernel-verified peer credential — not client-supplied data, so it can't be spoofed by a
    /// malicious message the way a plain parameter could. Mirrors anylinuxfs's own
    /// `home_dir_from_uid` (`vendor/.../anylinuxfs/src/main.rs`) — same problem, same class of
    /// solution.
    private static func invokingUserHomeDirectory() -> URL? {
        guard let uid = NSXPCConnection.current()?.effectiveUserIdentifier,
              let pw = getpwuid(uid), let dir = pw.pointee.pw_dir
        else { return nil }
        return URL(fileURLWithPath: String(cString: dir))
    }
}

extension NSXPCConnection {
    public var connectionAuditToken: audit_token_t? {
        guard let value = self.value(forKey: "auditToken") as? NSValue else { return nil }
        var token = audit_token_t()
        value.getValue(&token)
        return token
    }
}

/// What the helper learns about a connecting process's code from its kernel audit token.
/// `signatureValid` means: the running code satisfies `identifier "<expected>"`, and its on-disk
/// bundle passes strict, all-architecture, nested-code signature validation.
public struct ClientCodeInfo: Equatable, Sendable {
    public let signatureValid: Bool
    public let mainExecutable: URL?

    public init(signatureValid: Bool, mainExecutable: URL?) {
        self.signatureValid = signatureValid
        self.mainExecutable = mainExecutable
    }
}

/// Injected so the caller policy can be tested without real signed bundles.
public protocol ClientCodeInspecting: Sendable {
    func inspect(auditToken: audit_token_t, expectedIdentifier: String) -> ClientCodeInfo?
    func validateBundle(_ app: URL, identifier: String) -> Bool
}

extension ClientCodeInspecting {
    public func validateBundle(_ app: URL, identifier: String) -> Bool {
        var bundle: SecStaticCode?
        var requirement: SecRequirement?
        guard SecStaticCodeCreateWithPath(app as CFURL, [], &bundle) == errSecSuccess, let bundle,
              SecRequirementCreateWithString("identifier \"\(identifier)\"" as CFString, [], &requirement) == errSecSuccess,
              let requirement else { return false }
        let strict = SecCSFlags(rawValue: kSecCSStrictValidate | kSecCSCheckAllArchitectures | kSecCSCheckNestedCode)
        return SecStaticCodeCheckValidity(bundle, strict, requirement) == errSecSuccess
    }
}

/// Where a client app's embedded copy of the helper lives, given the client's main executable:
/// `<X>.app/Contents/MacOS/<exe>` → `<X>.app/Contents/Library/LaunchServices/<label>`.
/// Anything that isn't a bundle executable at exactly that position returns nil.
public func embeddedHelperURL(forClientExecutable executable: URL, helperLabel: String) -> URL? {
    let macOS = executable.deletingLastPathComponent()
    let contents = macOS.deletingLastPathComponent()
    let app = contents.deletingLastPathComponent()
    guard !executable.lastPathComponent.isEmpty,
          macOS.lastPathComponent == "MacOS",
          contents.lastPathComponent == "Contents",
          app.pathExtension == "app"
    else { return nil }
    return contents.appendingPathComponent("Library/LaunchServices/\(helperLabel)")
}

/// SHA-256 of a regular file. Symlinks, directories and unreadable files give nil.
public func sha256OfRegularFile(_ url: URL) -> Data? {
    guard let data = try? readRegularFile(AT_FDCWD, url.path, limit: 256 * 1024 * 1024) else { return nil }
    return Data(SHA256.hash(data: data))
}

/// Who may connect to the helper at all (before T12a's per-action authorization applies).
///
/// Accepts a caller only when:
/// 1. it has a kernel audit token (no pid fallback — pids can be recycled);
/// 2. its running code has an allowed app or bridge identifier and its host bundle passes strict,
///    nested-code signature validation;
/// 3. it is a `.app` bundle executable whose embedded `Contents/Library/LaunchServices/<helper>`
///    is byte-identical (SHA-256) to the helper binary that is running now.
///
/// Honest limits: signing is ad-hoc (no paid Apple Developer account), so there is no trusted
/// certificate to pin. Anyone can copy NTFSGo.app, change it, keep the original helper inside
/// and re-sign the copy, and they will pass this check. It only ties callers to bundles that ship
/// *this* helper build; it is not what keeps unprivileged code from acting as root. That is the
/// per-action administrator authorization every mutating call must carry (`OperationAuthorization`).
/// With a Developer ID this would become a team-ID requirement instead.
public struct ClientCallerPolicy: Sendable {
    public let allowedIdentifiers: Set<String>
    public let outerBundleIdentifier: String
    public let helperLabel: String
    /// SHA-256 of the running helper binary; nil means it couldn't be read, so every caller is refused.
    public let runningHelperDigest: Data?
    let inspector: any ClientCodeInspecting
    let digestOfFile: @Sendable (URL) -> Data?

    public init(expectedIdentifier: String,
                helperLabel: String,
                runningHelperDigest: Data?,
                inspector: any ClientCodeInspecting = SystemClientCodeInspector(),
                digestOfFile: @escaping @Sendable (URL) -> Data? = sha256OfRegularFile) {
        self.init(allowedIdentifiers: [expectedIdentifier], outerBundleIdentifier: expectedIdentifier,
                  helperLabel: helperLabel, runningHelperDigest: runningHelperDigest,
                  inspector: inspector, digestOfFile: digestOfFile)
    }

    public init(allowedIdentifiers: Set<String>, outerBundleIdentifier: String,
                helperLabel: String, runningHelperDigest: Data?,
                inspector: any ClientCodeInspecting = SystemClientCodeInspector(),
                digestOfFile: @escaping @Sendable (URL) -> Data? = sha256OfRegularFile) {
        self.allowedIdentifiers = allowedIdentifiers
        self.outerBundleIdentifier = outerBundleIdentifier
        self.helperLabel = helperLabel
        self.runningHelperDigest = runningHelperDigest
        self.inspector = inspector
        self.digestOfFile = digestOfFile
    }

    private func verifyBundleAndHelper(_ app: URL) -> Bool {
        guard let runningHelperDigest, inspector.validateBundle(app, identifier: outerBundleIdentifier) else {
            return false
        }
        let embedded = app.appendingPathComponent("Contents/Library/LaunchServices/\(helperLabel)")
        return digestOfFile(embedded) == runningHelperDigest
    }

    /// Reopen the bound bundle at mutation time. The audit-token caller may be the bridge,
    /// so also verify the separate executable the shim will launch.
    public func verifyAppBundle(_ app: URL) -> Bool {
        guard let target = CLIShimManager.executable(in: app), verifyBundleAndHelper(app),
              let info = try? readRegularFile(AT_FDCWD, app.appendingPathComponent("Contents/Info.plist").path),
              let plist = try? PropertyListSerialization.propertyList(from: info, format: nil) as? [String: Any],
              let executable = plist["CFBundleExecutable"] as? String,
              executable == (target as NSString).lastPathComponent else { return false }
        return inspector.validateBundle(URL(fileURLWithPath: target), identifier: outerBundleIdentifier)
    }

    public func verifiedAppBundleURL(auditToken: audit_token_t?) -> URL? {
        guard let auditToken else { return nil }
        for identifier in allowedIdentifiers {
            guard let info = inspector.inspect(auditToken: auditToken, expectedIdentifier: identifier),
                  info.signatureValid, let executable = info.mainExecutable,
                  embeddedHelperURL(forClientExecutable: executable, helperLabel: helperLabel) != nil
            else { continue }
            let app = executable.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            return verifyBundleAndHelper(app) ? app : nil
        }
        return nil
    }

    public func verifiedAppBundleURL(for connection: NSXPCConnection) -> URL? {
        verifiedAppBundleURL(auditToken: connection.connectionAuditToken)
    }

    public func accepts(auditToken: audit_token_t?) -> Bool {
        verifiedAppBundleURL(auditToken: auditToken) != nil
    }
}

public struct SystemClientCodeInspector: ClientCodeInspecting {
    public init() {}

    public func inspect(auditToken: audit_token_t, expectedIdentifier: String) -> ClientCodeInfo? {
        var token = auditToken
        let tokenData = Data(bytes: &token, count: MemoryLayout<audit_token_t>.size)
        let attributes = [kSecGuestAttributeAudit: tokenData] as CFDictionary
        var code: SecCode?
        guard SecCodeCopyGuestWithAttributes(nil, attributes, [], &code) == errSecSuccess, let code else {
            return nil
        }
        var requirement: SecRequirement?
        guard SecRequirementCreateWithString("identifier \"\(expectedIdentifier)\"" as CFString, [],
                                             &requirement) == errSecSuccess,
              let requirement else { return nil }
        var staticCode: SecStaticCode?
        guard SecCodeCopyStaticCode(code, [], &staticCode) == errSecSuccess, let staticCode else { return nil }

        let strict = SecCSFlags(rawValue: kSecCSStrictValidate | kSecCSCheckAllArchitectures | kSecCSCheckNestedCode)
        let valid = SecCodeCheckValidity(code, [], requirement) == errSecSuccess
            && SecStaticCodeCheckValidity(staticCode, strict, requirement) == errSecSuccess

        var info: CFDictionary?
        guard SecCodeCopySigningInformation(staticCode, [], &info) == errSecSuccess,
              let dict = info as? [String: Any] else {
            return ClientCodeInfo(signatureValid: false, mainExecutable: nil)
        }
        let executable = dict[kSecCodeInfoMainExecutable as String] as? URL
        return ClientCodeInfo(signatureValid: valid, mainExecutable: executable)
    }
}
