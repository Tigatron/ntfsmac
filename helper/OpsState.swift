import Darwin
import Foundation
import os

public let opsStateDirectory = "/var/run/io.github.tigatron.ntfsgo/ops"

public enum OpsSource: String, Codable, Sendable { case gui, cli }
public enum OpsAction: String, Codable, Sendable { case mount, unmount }
public enum OpsPhase: String, Codable, Sendable {
    case probing, securing, unmounting, done, failed
    case bootingVM = "booting_vm"
    case mountingNFS = "mounting_nfs"
}

/// Public progress only. Never copy command output, mount paths, or a caller's error text here.
public struct OpsStateRecord: Codable, Equatable, Sendable {
    public let schema: Int
    public let opID: String
    public let device: String
    public let source: OpsSource
    public let action: OpsAction
    public let mode: String
    public var phase: OpsPhase
    public let pid: Int32?
    public var errorCode: String
    public let startedAt: String
    public var updatedAt: String

    enum CodingKeys: String, CodingKey {
        case schema, device, source, action, mode, phase, pid
        case opID = "op_id", errorCode = "error_code", startedAt = "started_at", updatedAt = "updated_at"
    }

    public init(schema: Int = 1, opID: String, device: String, source: OpsSource, action: OpsAction,
                mode: String, phase: OpsPhase, pid: Int32? = nil, errorCode: String = "",
                startedAt: String = Date().ISO8601Format(), updatedAt: String? = nil) {
        self.schema = schema
        self.opID = opID
        self.device = device
        self.source = source
        self.action = action
        self.mode = mode
        self.phase = phase
        self.pid = pid
        self.errorCode = errorCode
        self.startedAt = startedAt
        self.updatedAt = updatedAt ?? startedAt
    }

    public static func validID(_ id: String) -> Bool {
        id.utf8.count <= 64 && id.wholeMatch(of: /[A-Za-z0-9_-]{1,64}/) != nil
    }

    var valid: Bool {
        schema == 1 && Self.validID(opID) && validateDevice(device) && (pid ?? 0) >= 0
            && ["", "read-only", "read-write"].contains(mode)
            && ["", "ERR_MOUNT_FAILED", "ERR_UNMOUNT_FAILED", "ERR_TIMEOUT", "ERR_INTERRUPTED"].contains(errorCode)
            && [startedAt, updatedAt].allSatisfy { value in
                value.wholeMatch(of: /[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z/) != nil
                    && (try? Date(value, strategy: .iso8601)) != nil
            }
    }

    mutating func finish(_ result: CommandResult) {
        phase = result.exitCode == 0 ? .done : .failed
        if result.exitCode == RealCommandRunner.timeoutExitCode { errorCode = "ERR_TIMEOUT" }
        else if phase == .failed { errorCode = action == .mount ? "ERR_MOUNT_FAILED" : "ERR_UNMOUNT_FAILED" }
        updatedAt = Date().ISO8601Format()
    }
}

// Resolve progress only from an exact, unique live mount. The runtime still performs
// its own ownership check before unmounting the original, unmodified target.
func unmountDevice(_ target: String) -> String? {
    if validateDevice(target) { return target }
    var entries: UnsafeMutablePointer<statfs>?
    let count = getmntinfo(&entries, MNT_NOWAIT)
    guard count > 0, let entries else { return nil }
    func string<T>(_ field: T) -> String {
        withUnsafeBytes(of: field) { String(decoding: $0.prefix { $0 != 0 }, as: UTF8.self) }
    }
    let matches = UnsafeBufferPointer(start: entries, count: Int(count)).filter {
        string($0.f_mntonname).utf8.elementsEqual(target.utf8)
    }
    guard matches.count == 1, let row = matches.first, string(row.f_fstypename) == "nfs" else { return nil }
    let source = string(row.f_mntfromname).lowercased()
    guard let match = source.wholeMatch(of: /([^:]+):\/mnt\/([^\/]+)(?:\/.*)?/) else { return nil }
    let alias = match.2.wholeMatch(of: /ntfsgo-(disk[0-9]+(?:s[0-9]+)?)/).map { String($0.1) }
    if let host = match.1.wholeMatch(of: /(disk[0-9]+(?:s[0-9]+)?)(?:-[0-9]+)?\.local/) {
        return alias == nil || alias == String(host.1) ? String(host.1) : nil
    }
    var ip = in_addr()
    guard inet_pton(AF_INET, String(match.1), &ip) == 1, UInt32(bigEndian: ip.s_addr) >> 20 == 0xac1 else { return nil }
    return alias
}

public struct OpsStateStore: Sendable {
    private static let logger = Logger(subsystem: helperMachServiceName, category: "ops")
    public let directory: String
    private let warning: @Sendable (String) -> Void

    public init(directory: String = opsStateDirectory) {
        self.init(directory: directory) { message in Self.logger.warning("\(message, privacy: .public)") }
    }

    init(directory: String, warning: @escaping @Sendable (String) -> Void) {
        self.directory = directory
        self.warning = warning
    }

    public func write(_ record: OpsStateRecord) throws {
        guard record.valid else { throw POSIXError(.EINVAL) }
        let fd = try openDirectory(directory, create: true, mode: 0o755)
        defer { close(fd) }
        try write(record, in: fd)
    }

    private func write(_ record: OpsStateRecord, in fd: Int32) throws {
        try atomicWrite(JSONEncoder().encode(record), in: fd, name: record.device + ".json", mode: 0o644)
    }

    // Progress is best effort. Never log the underlying error, paths or caller-controlled text.
    func publish(_ record: OpsStateRecord, in fd: Int32? = nil) {
        do {
            if let fd {
                guard record.valid else { throw POSIXError(.EINVAL) }
                try write(record, in: fd)
            } else {
                try write(record)
            }
        } catch {
            let device = validateDevice(record.device) ? record.device : "invalid"
            warning("Progress write failed device=\(device) action=\(record.action.rawValue) phase=\(record.phase.rawValue)")
        }
    }

    public func remove(device: String) {
        guard validateDevice(device), let fd = try? openDirectory(directory, create: false) else { return }
        defer { close(fd) }
        unlinkat(fd, device + ".json", 0)
    }

    public func markStaleInFlight() {
        do {
            try forEachDevice(create: true) { fd, name, device in
                guard let bytes = try? readRegularFile(fd, name),
                      var record = try? JSONDecoder().decode(OpsStateRecord.self, from: bytes),
                      record.valid, record.device == device, record.phase != .done, record.phase != .failed else { return }
                record.phase = .failed
                record.errorCode = "ERR_INTERRUPTED"
                record.updatedAt = Date().ISO8601Format()
                publish(record, in: fd)
            }
        } catch {
            Self.logger.warning("Progress recovery incomplete")
        }
    }

    public func removeAll() throws {
        try forEachDevice(create: false) { fd, name, _ in
            if unlinkat(fd, name, 0) != 0 && errno != ENOENT { throw fileError() }
        }
    }

    private func forEachDevice(create: Bool, _ body: (Int32, String, String) throws -> Void) throws {
        let fd: Int32
        do { fd = try openDirectory(directory, create: create, mode: 0o755) }
        catch POSIXError.ENOENT where !create { return }
        defer { close(fd) }
        var failure: Error?
        for name in try directoryEntries(fd) {
            do {
                if name.hasSuffix(".json") {
                    let device = String(name.dropLast(5))
                    if validateDevice(device) { try body(fd, name, device) }
                } else if name.hasPrefix(".ntfsgo-"), name.hasSuffix(".tmp"),
                          UUID(uuidString: String(name.dropFirst(8).dropLast(4))) != nil {
                    if unlinkat(fd, name, 0) != 0 && errno != ENOENT { throw fileError() }
                }
            } catch { failure = error }
        }
        if let failure { throw failure }
    }
}
