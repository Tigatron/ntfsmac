import Darwin
import Foundation

public let cliShimDefaultPath = "/usr/local/bin/ntfsgo"
public let cliShimMarker = "# NTFSGO_MANAGED_SHIM"
public let cliBackupDefaultDir = "/Library/Application Support/io.github.tigatron.ntfsgo/cli-backups"

private let shimLimit = 4096
private let shimPrefix = """
#!/bin/sh
\(cliShimMarker)
# Managed by NTFSGo (io.github.tigatron.ntfsgo). Do not edit manually.
exec '
"""
private let shimSuffix = "' --cli \"$@\""

public func renderCLIShim(executablePath: String) -> String? {
    guard let body = shimBody(executablePath), body.utf8.count <= shimLimit else { return nil }
    return body.utf8.count == shimLimit ? body : body + "\n"
}

private func shimBody(_ executablePath: String) -> String? {
    let slash = UInt8(ascii: "/")
    let parts = executablePath.utf8.split(separator: slash, omittingEmptySubsequences: false)
    guard executablePath.utf8.count < PATH_MAX, executablePath.utf8.first == slash,
          executablePath.rangeOfCharacter(from: .controlCharacters.union(.newlines)) == nil,
          parts.count >= 5, !parts.dropFirst().contains(where: {
              $0.isEmpty || $0.elementsEqual(".".utf8) || $0.elementsEqual("..".utf8)
          }), parts[parts.count - 4].count > 4, parts[parts.count - 4].suffix(4).elementsEqual(".app".utf8),
          parts[parts.count - 3].elementsEqual("Contents".utf8),
          parts[parts.count - 2].elementsEqual("MacOS".utf8) else { return nil }
    let path = executablePath.replacingOccurrences(of: "'", with: "'\\''", options: .literal)
    return shimPrefix + path + shimSuffix
}

public struct CLIShimResult: Codable, Equatable, Sendable {
    public var errorCode: String = ""
    public var conflictType: String? = nil
    public var ok: Bool { errorCode.isEmpty }

    enum CodingKeys: String, CodingKey {
        case errorCode = "error_code", conflictType = "conflict_type"
    }
}

public struct CLIShimManager: Sendable {
    public let shimPath: String
    public let backupDir: String
    private var parent: String { (shimPath as NSString).deletingLastPathComponent }
    private var name: String { (shimPath as NSString).lastPathComponent }

    public init(shimPath: String = cliShimDefaultPath, backupDir: String = cliBackupDefaultDir) {
        self.shimPath = shimPath
        self.backupDir = backupDir
    }

    static func executable(in app: URL) -> String? {
        guard app.isFileURL, app.pathExtension == "app" else { return nil }
        let prefix = realPath(app.path) + "/Contents/MacOS/"
        var st = stat()
        for path in [app.path, app.path + "/Contents", app.path + "/Contents/MacOS"] {
            guard lstat(path, &st) == 0, st.st_mode & S_IFMT == S_IFDIR else { return nil }
        }
        let binaries = ["NTFSGo", "ntfsgo", "ntfsgo-gui"]
        for binary in binaries {
            let path = prefix + binary
            if lstat(path, &st) != 0 {
                if errno == ENOENT { continue }
                return nil
            }
            guard st.st_mode & S_IFMT == S_IFREG, st.st_mode & 0o111 != 0,
                  access(path, X_OK) == 0, let resolved = realpath(path, nil) else { return nil }
            defer { free(resolved) }
            let actual = String(cString: resolved)
            guard binaries.contains(where: { actual.utf8.elementsEqual((prefix + $0).utf8) }) else { return nil }
            return actual
        }
        return nil
    }

    // Decode just the quoted target, then require a byte-for-byte round trip through the renderer.
    // A valid template pointing at a moved app is still ours. A marker alone grants no ownership.
    private func managed(_ fd: Int32, _ st: stat) throws -> Bool {
        guard st.st_mode & S_IFMT == S_IFREG, st.st_size <= shimLimit else { return false }
        var bytes = try readRegularFile(fd, name, limit: shimLimit, expected: st)
        if bytes.last == UInt8(ascii: "\n") { bytes.removeLast() }
        guard bytes.starts(with: shimPrefix.utf8), bytes.suffix(shimSuffix.utf8.count).elementsEqual(shimSuffix.utf8),
              let quoted = String(bytes: bytes.dropFirst(shimPrefix.utf8.count).dropLast(shimSuffix.utf8.count),
                                  encoding: .utf8) else { return false }
        let target = quoted.replacingOccurrences(of: "'\\''", with: "'", options: .literal)
        guard let body = shimBody(target) else { return false }
        return bytes.elementsEqual(body.utf8)
    }

    public func install(appBundleURL: URL, forceBackup: Bool, verifiedExecutable: String? = nil) -> CLIShimResult {
        guard let path = Self.executable(in: appBundleURL),
              verifiedExecutable.map({ $0.utf8.elementsEqual(path.utf8) }) ?? true,
              let script = renderCLIShim(executablePath: path) else {
            return CLIShimResult(errorCode: "ERR_SHIM_TARGET")
        }
        do {
            let fd = try openDirectory(parent, create: true)
            defer { close(fd) }
            let old = try fileInfo(fd, name)
            if let old, try !managed(fd, old) {
                let kind = switch old.st_mode & S_IFMT {
                case S_IFREG: "foreign_file"
                case S_IFLNK: "symlink"
                default: "other"
                }
                guard forceBackup, kind != "other" else {
                    return CLIShimResult(errorCode: "ERR_SHIM_CONFLICT", conflictType: kind)
                }
                try backup(fd, old)
            }
            // rename replaces the directory entry itself, including a dangling link. No unlink gap.
            try atomicWrite(Data(script.utf8), in: fd, name: name, mode: 0o755, exclusive: old == nil)
            return CLIShimResult()
        } catch { return CLIShimResult(errorCode: "ERR_SHIM_IO") }
    }

    public func uninstall(restoreBackup: Bool) -> CLIShimResult {
        do {
            let fd: Int32
            do { fd = try openDirectory(parent, create: false) }
            catch POSIXError.ENOENT { return CLIShimResult() }
            defer { close(fd) }
            guard let st = try fileInfo(fd, name) else { return CLIShimResult() }
            guard try managed(fd, st) else { return CLIShimResult(errorCode: "ERR_SHIM_FOREIGN") }
            if restoreBackup, try restoreLatest(to: fd) { return CLIShimResult() }
            guard unlinkat(fd, name, 0) == 0 else { throw fileError() }
            return CLIShimResult()
        } catch { return CLIShimResult(errorCode: "ERR_SHIM_IO") }
    }

    @discardableResult public func removeManagedIfPresent() -> CLIShimResult {
        guard geteuid() == 0 || (shimPath != cliShimDefaultPath && backupDir != cliBackupDefaultDir) else {
            return CLIShimResult(errorCode: "ERR_SHIM_IO")
        }
        let result = uninstall(restoreBackup: false)
        guard result.ok else { return result }
        do {
            let fd: Int32
            do { fd = try openDirectory(backupDir, create: false, mode: 0o700) }
            catch POSIXError.ENOENT { return result }
            defer { close(fd) }
            let entries = try directoryEntries(fd)
            let owned = Set(try backups(in: fd))
            if entries.contains(where: { !owned.contains($0) }) {
                return CLIShimResult(errorCode: "ERR_SHIM_IO")
            }
            for file in entries {
                guard unlinkat(fd, file, 0) == 0 else { throw fileError() }
            }
            guard rmdir(backupDir) == 0 else { throw fileError() }
            return result
        } catch { return CLIShimResult(errorCode: "ERR_SHIM_IO") }
    }

    private struct Link: Codable { let target: String }

    private func backup(_ fd: Int32, _ st: stat) throws {
        let dir = try openDirectory(backupDir, create: true, mode: 0o700)
        defer { close(dir) }
        let base = "ntfsgo.\(UInt64(Date().timeIntervalSince1970 * 1_000_000_000))"
        if st.st_mode & S_IFMT == S_IFREG {
            try copyFile(from: fd, name, to: dir, base + ".bak", mode: st.st_mode, exclusive: true)
        } else {
            var bytes = [UInt8](repeating: 0, count: Int(PATH_MAX))
            let count = readlinkat(fd, name, &bytes, bytes.count)
            guard count > 0, count < bytes.count, let target = String(bytes: bytes.prefix(count), encoding: .utf8) else {
                throw POSIXError(.EINVAL)
            }
            try atomicWrite(JSONEncoder().encode(Link(target: target)), in: dir, name: base + ".symlink.json",
                            mode: 0o600, exclusive: true)
        }
    }

    private func backups(in dir: Int32) throws -> [String] {
        try directoryEntries(dir).filter {
            $0.wholeMatch(of: /ntfsgo\.[0-9]+\.(bak|symlink\.json)/) != nil
        }
    }

    private func restoreLatest(to fd: Int32) throws -> Bool {
        let dir: Int32
        do { dir = try openDirectory(backupDir, create: false, mode: 0o700) }
        catch POSIXError.ENOENT { return false }
        defer { close(dir) }
        guard let latest = try backups(in: dir).max(by: { $0.compare($1, options: .numeric) == .orderedAscending }) else { return false }
        guard let info = try fileInfo(dir, latest), info.st_mode & S_IFMT == S_IFREG,
              info.st_uid == geteuid() else { throw POSIXError(.EPERM) }
        if latest.hasSuffix(".bak") {
            try copyFile(from: dir, latest, to: fd, name, mode: info.st_mode, exclusive: false)
        } else {
            let link = try JSONDecoder().decode(Link.self, from: readRegularFile(dir, latest))
            let temp = ".ntfsgo-\(UUID().uuidString).tmp"
            guard !link.target.utf8.contains(0), symlinkat(link.target, fd, temp) == 0 else { throw fileError() }
            guard renameat(fd, temp, fd, name) == 0 else {
                let error = fileError()
                unlinkat(fd, temp, 0)
                throw error
            }
        }
        guard unlinkat(dir, latest, 0) == 0 else { throw fileError() }
        return true
    }

    private func copyFile(from src: Int32, _ file: String, to dst: Int32, _ target: String,
                          mode: mode_t, exclusive: Bool) throws {
        let input = openat(src, file, O_RDONLY | O_CLOEXEC | O_NONBLOCK | O_NOFOLLOW)
        guard input >= 0 else { throw fileError() }
        defer { close(input) }
        var st = stat()
        guard fstat(input, &st) == 0, st.st_mode & S_IFMT == S_IFREG else { throw POSIXError(.EINVAL) }
        // Do not propagate setuid/setgid or copy ownership from a foreign binary.
        try atomicFile(dst, target, mode: mode & 0o777, exclusive: exclusive) { output in
            guard fcopyfile(input, output, nil, copyfile_flags_t(COPYFILE_DATA)) == 0,
                  fsync(output) == 0 else { throw fileError() }
        }
    }
}
