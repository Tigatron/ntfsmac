import Foundation
import HelperShared

/// One ntfsmac-owned NFS mount observed from the host rather than inferred from a GUI action.
/// `isReadOnly == nil` means the anylinuxfs runtime reported the mount but the host mount table
/// could not be paired with it, so callers must present an explicit unverified state.
/// `isAmbiguous == true` specifically marks conflicting/duplicate devices or mount paths (e.g.
/// stacked mounts or NFC/NFD mismatches) so callers keep the row unverified without treating the
/// conflict as a disappeared share eligible for automated external-unmount cleanup.
public struct ObservedMount: Equatable, Sendable {
    public let deviceIdentifier: String
    public let mountPoint: String
    public let fsDriver: String?
    public let isReadOnly: Bool?
    public let isAmbiguous: Bool

    public init(
        deviceIdentifier: String,
        mountPoint: String,
        fsDriver: String? = nil,
        isReadOnly: Bool? = nil,
        isAmbiguous: Bool = false
    ) {
        self.deviceIdentifier = deviceIdentifier
        self.mountPoint = mountPoint
        self.fsDriver = fsDriver
        self.isReadOnly = isReadOnly
        self.isAmbiguous = isAmbiguous
    }
}

/// A snapshot is authoritative only when both sources agree: `anylinuxfs status` identifies the
/// owning device/session and `/sbin/mount -t nfs` confirms the live host mount plus its options.
public struct MountSnapshot: Equatable, Sendable {
    public let mounts: [ObservedMount]
    public let isAuthoritative: Bool
    public let warningCode: String?

    public init(
        mounts: [ObservedMount],
        isAuthoritative: Bool = true,
        warningCode: String? = nil
    ) {
        self.mounts = mounts
        self.isAuthoritative = isAuthoritative
        self.warningCode = warningCode
    }
}

@MainActor
public protocol MountSnapshotProviding {
    func snapshot() async -> MountSnapshot
}

/// Parser for the stable `anylinuxfs status` line shape:
/// `/dev/disk6s1 on /Volumes/Name (ntfs-3g, mounted by user) VM[cpus: ...]`.
/// The username is intentionally ignored and never reaches the GUI state.
public enum AnyLinuxFSStatusParser {
    private static let linePattern = try! NSRegularExpression(
        pattern: #"^(?:/dev/)?(disk[0-9]+(?:s[0-9]+)?) on (.+) \(([^()]*)\) VM\[cpus:"#
    )

    public static func parse(_ output: String) -> [ObservedMount] {
        output.split(separator: "\n", omittingEmptySubsequences: true).compactMap { rawLine in
            let line = String(rawLine)
            let range = NSRange(line.startIndex..., in: line)
            guard let match = linePattern.firstMatch(in: line, range: range),
                  let device = capture(match, 1, in: line),
                  let mountPoint = capture(match, 2, in: line),
                  let info = capture(match, 3, in: line),
                  validateDevice(device)
            else { return nil }

            let driver = info
                .split(separator: ",", omittingEmptySubsequences: true)
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .first
            return ObservedMount(
                deviceIdentifier: device,
                // anylinuxfs prints the literal path. Only mount(8) text can
                // require octal unescaping, and only at that input boundary.
                mountPoint: mountPoint,
                fsDriver: driver,
                isReadOnly: nil
            )
        }
    }

    private static func capture(
        _ match: NSTextCheckingResult,
        _ index: Int,
        in line: String
    ) -> String? {
        guard let range = Range(match.range(at: index), in: line) else { return nil }
        return String(line[range])
    }
}

public enum NFSMountSourceKind: Equatable, Sendable {
    case device(String)
    case vmnetFallback(exportDevice: String?)
    case thirdParty
}

public struct NFSMountTableEntry: Equatable, Sendable {
    public let source: String
    public let mountPoint: String
    public let isReadOnly: Bool
    public let deviceIdentifier: String?
    public let sourceKind: NFSMountSourceKind

    public init(
        source: String,
        mountPoint: String,
        isReadOnly: Bool,
        deviceIdentifier: String?,
        sourceKind: NFSMountSourceKind? = nil
    ) {
        self.source = source
        self.mountPoint = mountPoint
        self.isReadOnly = isReadOnly
        self.deviceIdentifier = deviceIdentifier
        self.sourceKind = sourceKind ?? MountTableParser.sourceKind(from: source)
    }
}

/// Parses macOS's `/sbin/mount -t nfs` output. Matching from the right preserves mount points
/// containing spaces; octal escapes are decoded before pairing with `anylinuxfs status`.
public enum MountTableParser {
    private static let linePattern = try! NSRegularExpression(
        pattern: #"^(\S+) on (.+) \(nfs(?:,\s*([^()]*))?\)$"#
    )
    private static let ntfsmacHost = try! NSRegularExpression(
        pattern: #"^(disk[0-9]+(?:s[0-9]+)?)(?:-[0-9]+)?\.local:/"#,
        options: [.caseInsensitive]
    )
    private static let ntfsmacExportDevice = try! NSRegularExpression(
        pattern: #"^/mnt/ntfsmac-(disk[0-9]+(?:s[0-9]+)?)(?:/|$)"#,
        options: [.caseInsensitive]
    )

    public static func parse(_ output: String) -> [NFSMountTableEntry] {
        output.split(separator: "\n", omittingEmptySubsequences: true).compactMap { rawLine in
            let line = String(rawLine)
            let range = NSRange(line.startIndex..., in: line)
            guard let match = linePattern.firstMatch(in: line, range: range),
                  let source = capture(match, 1, in: line),
                  let mountPoint = capture(match, 2, in: line)
            else { return nil }

            let options = capture(match, 3, in: line)?
                .split(separator: ",", omittingEmptySubsequences: true)
                .map { $0.trimmingCharacters(in: .whitespaces) } ?? []
            let decodedSource = decodeEscapes(source)
            let kind = sourceKind(from: decodedSource)
            let device: String? = if case .device(let id) = kind { id } else { nil }
            return NFSMountTableEntry(
                source: decodedSource,
                mountPoint: decodeEscapes(mountPoint),
                isReadOnly: options.contains("read-only") || options.contains("ro"),
                deviceIdentifier: device,
                sourceKind: kind
            )
        }
    }

    static func decodeEscapes(_ value: String) -> String {
        if !value.contains("\\") { return value }
        return value
            .replacingOccurrences(of: "\\040", with: " ")
            .replacingOccurrences(of: "\\011", with: "\t")
            .replacingOccurrences(of: "\\134", with: "\\")
    }

    static func deviceIdentifier(from source: String) -> String? {
        let range = NSRange(source.startIndex..., in: source)
        guard let match = ntfsmacHost.firstMatch(in: source, range: range),
              let rawDevice = capture(match, 1, in: source)
        else { return nil }
        let normalized = rawDevice.lowercased()
        guard validateDevice(normalized) else { return nil }
        return normalized
    }

    /// Strict RFC 1918 `172.16.0.0/12` check matching `anylinuxfs`'s audited vmnet pool
    /// (used when mDNS `.local` registration falls back to a raw guest IP).
    static func isVmnetFallbackHost(_ host: String) -> Bool {
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return false }
        var octets: [UInt8] = []
        octets.reserveCapacity(4)
        for part in parts {
            guard !part.isEmpty, part.count <= 3,
                  part.allSatisfy({ $0.isASCII && $0.isNumber }),
                  !(part.count > 1 && part.first == "0"),
                  let value = UInt8(part)
            else { return false }
            octets.append(value)
        }
        return octets[0] == 172 && (16...31).contains(octets[1])
    }

    static func exportDeviceIdentifier(from exportPath: String) -> String? {
        let range = NSRange(exportPath.startIndex..., in: exportPath)
        guard let match = ntfsmacExportDevice.firstMatch(in: exportPath, range: range),
              let rawDevice = capture(match, 1, in: exportPath)
        else { return nil }
        let normalized = rawDevice.lowercased()
        guard validateDevice(normalized) else { return nil }
        return normalized
    }

    static func isValidMntExport(_ exportPath: String) -> Bool {
        guard exportPath.hasPrefix("/mnt/"),
              exportPath.count > 5,
              !exportPath.hasPrefix("/mnt//")
        else { return false }
        let rest = exportPath.dropFirst(5)
        let components = rest.split(separator: "/", omittingEmptySubsequences: false)
        guard let first = components.first, !first.isEmpty else { return false }
        return !components.contains(".") && !components.contains("..")
    }

    static func sourceKind(from source: String) -> NFSMountSourceKind {
        guard let firstColon = source.firstIndex(of: ":") else { return .thirdParty }
        let host = String(source[..<firstColon])
        let exportStart = source.index(after: firstColon)
        let exportPath = String(source[exportStart...])
        // Both `<device>[-N].local` and raw `172.16/12` vmnet fallback must carry an anylinuxfs
        // `/mnt/<name>` export rather than `/share`, empty `/mnt/`, traversal components, or a
        // corporate 172.16/12 NAS share such as `172.20.0.42:/Office`.
        guard !host.isEmpty, isValidMntExport(exportPath) else { return .thirdParty }

        let exportDev = exportDeviceIdentifier(from: exportPath)
        if let device = deviceIdentifier(from: source) {
            // A `.local` source whose explicit `ntfsmac-<dev>` export names a different BSD device
            // cannot establish ownership for either device.
            if let exportDev, exportDev != device {
                return .thirdParty
            }
            return .device(device)
        }
        if isVmnetFallbackHost(host) {
            return .vmnetFallback(exportDevice: exportDev)
        }
        return .thirdParty
    }

    private static func capture(
        _ match: NSTextCheckingResult,
        _ index: Int,
        in line: String
    ) -> String? {
        guard match.range(at: index).location != NSNotFound,
              let range = Range(match.range(at: index), in: line)
        else { return nil }
        return String(line[range])
    }
}

public enum NativeMountTableError: Error, Equatable, Sendable {
    case getmntinfoFailed(Int32)
}

/// In-memory kernel mount table inspection using Darwin's `getmntinfo`.
/// Avoids spawning `/sbin/mount -t nfs` subprocesses for production reconciliation.
public enum NativeMountTableReader {
    public static func readNFSResult() -> Result<[NFSMountTableEntry], NativeMountTableError> {
        var statfsPtr: UnsafeMutablePointer<statfs>?
        let count = getmntinfo(&statfsPtr, MNT_NOWAIT)
        guard count > 0, let buffer = statfsPtr else {
            return .failure(.getmntinfoFailed(errno))
        }
        var entries: [NFSMountTableEntry] = []
        for i in 0..<Int(count) {
            let item = buffer[i]
            let fstype = withUnsafeBytes(of: item.f_fstypename) { raw in
                raw.bindMemory(to: CChar.self).baseAddress.map { String(cString: $0) } ?? ""
            }
            guard fstype == "nfs" else { continue }
            let mntfromname = withUnsafeBytes(of: item.f_mntfromname) { raw in
                raw.bindMemory(to: CChar.self).baseAddress.map { String(cString: $0) } ?? ""
            }
            let mntonname = withUnsafeBytes(of: item.f_mntonname) { raw in
                raw.bindMemory(to: CChar.self).baseAddress.map { String(cString: $0) } ?? ""
            }
            let isReadOnly = (item.f_flags & UInt32(MNT_RDONLY)) != 0
            // getmntinfo returns raw names, including any literal backslashes.
            let kind = MountTableParser.sourceKind(from: mntfromname)
            let device: String? = if case .device(let id) = kind { id } else { nil }
            entries.append(NFSMountTableEntry(
                source: mntfromname,
                mountPoint: mntonname,
                isReadOnly: isReadOnly,
                deviceIdentifier: device,
                sourceKind: kind
            ))
        }
        return .success(entries)
    }

    public static func readNFS() -> [NFSMountTableEntry] {
        (try? readNFSResult().get()) ?? []
    }
}

/// Reads two independent, unprivileged sources. A status-only entry is retained as unverified;
/// a `.local` mount-table entry can also recover a CLI-created mount if status output is briefly
/// unavailable. Only a complete, mutually paired read is allowed to clear cached GUI rows.
@MainActor
public struct RealMountSnapshotProvider: MountSnapshotProviding {
    private let runner: (any PrivilegedCommandRunning)?
    private let anylinuxfsPath: String
    private let mountPath: String
    private let nativeReader: (@Sendable () -> Result<[NFSMountTableEntry], NativeMountTableError>)?

    public init(
        runner: (any PrivilegedCommandRunning)? = nil,
        anylinuxfsPath: String = resolveAnylinuxfsPath(),
        mountPath: String = "/sbin/mount"
    ) {
        self.runner = runner
        self.anylinuxfsPath = anylinuxfsPath
        self.mountPath = mountPath
        self.nativeReader = nil
    }

    /// Seam for exercising production `getmntinfo` error handling alongside a deterministic
    /// status runner without spawning subprocesses or mutating host mounts.
    public init(
        statusRunner: any PrivilegedCommandRunning,
        anylinuxfsPath: String = resolveAnylinuxfsPath(),
        nativeReader: @escaping @Sendable () -> Result<[NFSMountTableEntry], NativeMountTableError>
    ) {
        self.runner = statusRunner
        self.anylinuxfsPath = anylinuxfsPath
        self.mountPath = "/sbin/mount"
        self.nativeReader = nativeReader
    }

    public func snapshot() async -> MountSnapshot {
        let statusResult: CommandResult
        let tableMounts: [NFSMountTableEntry]
        let sourcesSucceeded: Bool
        if let nativeReader {
            if let runner {
                statusResult = runner.run(anylinuxfsPath, ["status"])
            } else {
                statusResult = await Self.runOffMain(anylinuxfsPath, ["status"])
            }
            switch nativeReader() {
            case .success(let entries):
                tableMounts = entries
                sourcesSucceeded = statusResult.exitCode == 0
            case .failure:
                tableMounts = []
                sourcesSucceeded = false
            }
        } else if let runner {
            // Explicit runners are a deterministic test seam and execute on the caller's actor.
            statusResult = runner.run(anylinuxfsPath, ["status"])
            let mountResult = runner.run(mountPath, ["-t", "nfs"])
            tableMounts = mountResult.exitCode == 0
                ? MountTableParser.parse(mountResult.output)
                : []
            sourcesSucceeded = statusResult.exitCode == 0 && mountResult.exitCode == 0
        } else {
            // Production polling: reads mounts in-memory directly from Darwin kernel with 0 subprocesses.
            statusResult = await Self.runOffMain(anylinuxfsPath, ["status"])
            switch NativeMountTableReader.readNFSResult() {
            case .success(let entries):
                tableMounts = entries
                sourcesSucceeded = statusResult.exitCode == 0
            case .failure:
                tableMounts = []
                sourcesSucceeded = false
            }
        }
        let statusMounts = statusResult.exitCode == 0
            ? AnyLinuxFSStatusParser.parse(statusResult.output)
            : []

        // Pre-index both raw UTF-8 bytes (for exact positive pairing) and Unicode NFC canonical
        // form (used ONLY negatively as a conflict detector so NFC/NFD differences on raw-IP or
        // third-party entries classify as MOUNT_STATE_AMBIGUOUS rather than triggering automated
        // external-unmount cleanup).
        struct IndexedStatus {
            let mount: ObservedMount
            let rawBytes: [UInt8]
            let canonical: String
        }
        struct IndexedTable {
            let entry: NFSMountTableEntry
            let rawBytes: [UInt8]
            let canonical: String
        }

        let indexedStatus = statusMounts.map {
            IndexedStatus(
                mount: $0,
                rawBytes: Array($0.mountPoint.utf8),
                canonical: $0.mountPoint.precomposedStringWithCanonicalMapping
            )
        }
        let indexedTable = tableMounts.map {
            IndexedTable(
                entry: $0,
                rawBytes: Array($0.mountPoint.utf8),
                canonical: $0.mountPoint.precomposedStringWithCanonicalMapping
            )
        }

        var statusCountByDevice: [String: Int] = [:]
        var statusCountByRawPath: [[UInt8]: Int] = [:]
        var statusCountByCanonical: [String: Int] = [:]
        for item in indexedStatus {
            statusCountByDevice[item.mount.deviceIdentifier, default: 0] += 1
            statusCountByRawPath[item.rawBytes, default: 0] += 1
            statusCountByCanonical[item.canonical, default: 0] += 1
        }

        var tableByDevice: [String: [IndexedTable]] = [:]
        var tableByRawPath: [[UInt8]: [IndexedTable]] = [:]
        var tableByCanonical: [String: [IndexedTable]] = [:]
        for item in indexedTable {
            switch item.entry.sourceKind {
            case .device(let dev):
                tableByDevice[dev, default: []].append(item)
            case .vmnetFallback(let exportDevice):
                if let exportDevice {
                    tableByDevice[exportDevice, default: []].append(item)
                }
            case .thirdParty:
                break
            }
            tableByRawPath[item.rawBytes, default: []].append(item)
            tableByCanonical[item.canonical, default: []].append(item)
        }

        var observedByDevice: [String: ObservedMount] = [:]
        var anyAmbiguity = false

        for item in indexedStatus {
            let device = item.mount.deviceIdentifier
            guard observedByDevice[device] == nil else { continue }

            let deviceTableEntries = tableByDevice[device] ?? []
            let exactTableEntries = tableByRawPath[item.rawBytes] ?? []
            let canonicalTableEntries = tableByCanonical[item.canonical] ?? []

            let hasDuplicateStatusDevice = (statusCountByDevice[device] ?? 0) > 1
            let hasSharedStatusPath = (statusCountByRawPath[item.rawBytes] ?? 0) > 1
                || (statusCountByCanonical[item.canonical] ?? 0) > 1
            let hasDuplicateTableDevice = deviceTableEntries.count > 1
            let hasDeviceAtOtherPath = deviceTableEntries.contains { $0.rawBytes != item.rawBytes }
            let hasStackedTablePath = exactTableEntries.count > 1
            let hasIncompatibleAtExactPath = exactTableEntries.contains { candidate in
                switch candidate.entry.sourceKind {
                case .device(let other): return other != device
                case .vmnetFallback(let exportDevice):
                    return exportDevice != nil && exportDevice != device
                case .thirdParty: return true
                }
            }
            let hasCanonicalPathMismatch = canonicalTableEntries.contains { $0.rawBytes != item.rawBytes }

            let ambiguous = hasDuplicateStatusDevice
                || hasSharedStatusPath
                || hasDuplicateTableDevice
                || hasDeviceAtOtherPath
                || hasStackedTablePath
                || hasIncompatibleAtExactPath
                || hasCanonicalPathMismatch

            if ambiguous {
                anyAmbiguity = true
                observedByDevice[device] = ObservedMount(
                    deviceIdentifier: device,
                    mountPoint: item.mount.mountPoint,
                    fsDriver: item.mount.fsDriver,
                    isReadOnly: nil,
                    isAmbiguous: true
                )
            } else {
                let tableMount = exactTableEntries.count == 1 ? exactTableEntries[0].entry : nil
                observedByDevice[device] = ObservedMount(
                    deviceIdentifier: device,
                    mountPoint: item.mount.mountPoint,
                    fsDriver: item.mount.fsDriver,
                    isReadOnly: tableMount?.isReadOnly,
                    isAmbiguous: false
                )
            }
        }

        // If anylinuxfs status is transiently unavailable, its stable `<device>.local` hostname
        // still lets the host mount table identify an ntfsmac-owned session without exporting
        // the hostname, address, volume label, or path to diagnostics.
        for item in indexedTable {
            guard case .device(let device) = item.entry.sourceKind,
                  observedByDevice[device] == nil
            else { continue }
            let ambiguous = (tableByDevice[device]?.count ?? 0) > 1
                || (tableByRawPath[item.rawBytes]?.count ?? 0) > 1
                || (tableByCanonical[item.canonical]?.count ?? 0) > 1
                || (statusCountByCanonical[item.canonical] ?? 0) > 0
            if ambiguous {
                anyAmbiguity = true
            }
            observedByDevice[device] = ObservedMount(
                deviceIdentifier: device,
                mountPoint: item.entry.mountPoint,
                isReadOnly: ambiguous ? nil : item.entry.isReadOnly,
                isAmbiguous: ambiguous
            )
        }

        let observed = observedByDevice.values.sorted { $0.deviceIdentifier < $1.deviceIdentifier }
        let everyStatusMountWasPaired = !anyAmbiguity && indexedStatus.allSatisfy { item in
            observedByDevice[item.mount.deviceIdentifier]?.isReadOnly != nil
        }
        let everyNtfsmacTableMountWasPaired = !anyAmbiguity && indexedTable
            .filter { $0.entry.sourceKind != .thirdParty }
            .allSatisfy { item in
                guard (statusCountByRawPath[item.rawBytes] ?? 0) == 1 else { return false }
                switch item.entry.sourceKind {
                case .device(let dev):
                    return observedByDevice[dev].map { Array($0.mountPoint.utf8) == item.rawBytes && !$0.isAmbiguous } ?? false
                case .vmnetFallback(let exportDevice):
                    if let exportDevice {
                        return observedByDevice[exportDevice].map { Array($0.mountPoint.utf8) == item.rawBytes && !$0.isAmbiguous } ?? false
                    }
                    return true
                case .thirdParty:
                    return true
                }
            }
        let sourcesAgree = !anyAmbiguity && everyStatusMountWasPaired && everyNtfsmacTableMountWasPaired
        let authoritative = sourcesSucceeded && sourcesAgree
        let warningCode: String?
        if !sourcesSucceeded {
            warningCode = "MOUNT_STATE_SOURCE_UNAVAILABLE"
        } else if anyAmbiguity {
            warningCode = "MOUNT_STATE_AMBIGUOUS"
        } else if !sourcesAgree {
            warningCode = "MOUNT_STATE_INCONSISTENT"
        } else {
            warningCode = nil
        }
        return MountSnapshot(
            mounts: observed,
            isAuthoritative: authoritative,
            warningCode: warningCode
        )
    }

    private nonisolated static func runOffMain(
        _ executablePath: String,
        _ arguments: [String]
    ) async -> CommandResult {
        await Task.detached(priority: .userInitiated) {
            RealCommandRunner().run(executablePath, arguments)
        }.value
    }
}
