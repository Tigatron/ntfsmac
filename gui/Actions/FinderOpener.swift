import AppKit
import HelperShared

/// Seam over `NSWorkspace` so tests don't drive a real Finder window (same retroactive-
/// conformance-in-a-new-file pattern as `HelperClient: HelperMounting`).
public protocol WorkspaceOpening {
    @discardableResult
    func openPathInFinder(_ path: String) -> Bool
}

extension NSWorkspace: WorkspaceOpening {
    public func openPathInFinder(_ path: String) -> Bool {
        NSLog("ntfsmac: opening a mounted volume in Finder")
        let url = URL(fileURLWithPath: path)
        
        // Tier 1: Native URL opening (cleanest, standard Cocoa way)
        if NSWorkspace.shared.open(url) {
            NSLog("ntfsmac: Tier 1 succeeded (NSWorkspace.shared.open)")
            return true
        }
        
        // Tier 2: selectFile (AppKit fallback, reveals directory content)
        if NSWorkspace.shared.selectFile(nil, inFileViewerRootedAtPath: path) {
            NSLog("ntfsmac: Tier 2 succeeded (NSWorkspace.shared.selectFile)")
            return true
        }
        
        // Tier 3: activateFileViewerSelecting (opens parent folder and highlights this drive)
        NSWorkspace.shared.activateFileViewerSelecting([url])
        NSLog("ntfsmac: Tier 3 executed (NSWorkspace.shared.activateFileViewerSelecting)")
        
        // Tier 4: Spawning /usr/bin/open directly via Process in background
        Task.detached(priority: .userInitiated) {
            let process = Process()
            process.executableURL = URL(fileURLWithPath: "/usr/bin/open")
            process.arguments = [path]
            do {
                try process.run()
                process.waitUntilExit()
                if process.terminationStatus == 0 {
                    NSLog("ntfsmac: Tier 4 succeeded (/usr/bin/open Process)")
                    return
                }
            } catch {
                NSLog("ntfsmac: Tier 4 failed, %@", String(describing: error))
            }
            
            // Tier 5: Spawning /bin/sh shell to open path (mimics terminal exactly)
            let shProcess = Process()
            shProcess.executableURL = URL(fileURLWithPath: "/bin/sh")
            shProcess.arguments = ["-c", "open \"$1\"", "sh", path]
            do {
                try shProcess.run()
                shProcess.waitUntilExit()
                if shProcess.terminationStatus == 0 {
                    NSLog("ntfsmac: Tier 5 succeeded (/bin/sh Process)")
                    return
                }
            } catch {
                NSLog("ntfsmac: Tier 5 failed, %@", String(describing: error))
            }
            
            NSLog("ntfsmac: All 5 open tiers failed")
        }
        
        return true
    }
}

/// `Open in Finder` (GUI-PLAN.md "Popover — mounted"): reveals the mount point by
/// spawning `/usr/bin/open` via `Process` — `NSWorkspace.open(URL)` silently fails on
/// NFS-mounted volumes (which ntfsmac's vmnet bridge mounts are classified as), so the
/// subprocess approach is deliberate, not an oversight.
@MainActor
public final class FinderOpener {
    private let workspace: any WorkspaceOpening
    private let runner: any PrivilegedCommandRunning
    private let anylinuxfsPath: String

    public init(
        workspace: any WorkspaceOpening = NSWorkspace.shared,
        runner: any PrivilegedCommandRunning = RealCommandRunner(),
        anylinuxfsPath: String = resolveAnylinuxfsPath()
    ) {
        self.workspace = workspace
        self.runner = runner
        self.anylinuxfsPath = anylinuxfsPath
    }

    /// GUI-PLAN.md "Popover — mounted" table: "Open in Finder | ... | Mounted". Read-only-dirty
    /// still counts as mounted (the volume is browsable even if writes are blocked).
    public func isEnabled(for state: MountState) -> Bool {
        state == .mountedReadWrite || state == .mountedReadOnly || state == .mountedReadOnlyDirty
    }

    /// `mountPoint`: the real, actually-requested path when the caller has one
    /// (`MountController.mountedMountPoint`, real as of the `Settings.defaultMountPoint` wiring)
    /// — falls back to the `/Volumes/<label>` heuristic guess below only when `nil` (the user
    /// never customized the default, so anylinuxfs picked its own path under `/Volumes/`).
    public func open(_ drive: Drive, state: MountState, mountPoint: String? = nil) {
        guard isEnabled(for: state) else { return }
        if let mountPoint, !mountPoint.isEmpty {
            workspace.openPathInFinder(mountPoint)
            return
        }

        let device = drive.identifier
        let fallback = Self.mountPoint(for: drive)
        if runner is RealCommandRunner {
            let anylinuxfs = anylinuxfsPath
            Task { @MainActor [weak self] in
                guard let self else { return }
                let lookup = await Task.detached(priority: .userInitiated) {
                    let result = RealCommandRunner().run(anylinuxfs, ["status"])
                    return Self.lookupStatusPath(result, for: device, fallback: fallback)
                }.value
                switch lookup {
                case .resolved(let path):
                    self.workspace.openPathInFinder(path)
                case .absent:
                    self.workspace.openPathInFinder(fallback)
                case .ambiguous:
                    return
                }
            }
        } else {
            let result = runner.run(anylinuxfsPath, ["status"])
            switch Self.lookupStatusPath(result, for: device, fallback: fallback) {
            case .resolved(let path):
                workspace.openPathInFinder(path)
            case .absent:
                workspace.openPathInFinder(fallback)
            case .ambiguous:
                return
            }
        }
    }

    private enum StatusPathLookup: Sendable {
        case resolved(String)
        case absent
        case ambiguous
    }

    // Never use labels, paths or status output as NSLog format strings. Percent
    // text is legal in a path. Keep the full literal path through to Finder.
    // Parse all status entries first so conflicting/duplicate devices, two
    // distinct devices claiming the same path (exact or canonically equivalent),
    // or a fallback path already occupied by another device fail closed as `.ambiguous`.
    nonisolated private static func lookupStatusPath(
        _ result: CommandResult,
        for device: String,
        fallback: String
    ) -> StatusPathLookup {
        guard result.exitCode == 0 else { return .absent }
        struct Entry {
            let device: String
            let mountPoint: String
            let rawBytes: [UInt8]
            let canonical: String
        }
        var entries: [Entry] = []
        for rawLine in result.output.components(separatedBy: .newlines) {
            let row = rawLine.trimmingCharacters(in: .whitespaces)
            guard !row.isEmpty else { continue }
            let modern = AnyLinuxFSStatusParser.parse(row)
            if !modern.isEmpty {
                for mount in modern {
                    entries.append(Entry(
                        device: mount.deviceIdentifier,
                        mountPoint: mount.mountPoint,
                        rawBytes: Array(mount.mountPoint.utf8),
                        canonical: mount.mountPoint.precomposedStringWithCanonicalMapping
                    ))
                }
                continue
            }
            // Older status output omits the trailing VM details. A directory
            // itself may contain " (", so find the options from the right.
            if let legacy = parseLegacyStatusLine(row) {
                entries.append(Entry(
                    device: legacy.device,
                    mountPoint: legacy.mountPoint,
                    rawBytes: Array(legacy.mountPoint.utf8),
                    canonical: legacy.mountPoint.precomposedStringWithCanonicalMapping
                ))
            }
        }
        let deviceEntries = entries.filter { $0.device == device }
        if deviceEntries.isEmpty {
            let fallbackRaw = Array(fallback.utf8)
            let fallbackCanonical = fallback.precomposedStringWithCanonicalMapping
            let fallbackOccupied = entries.contains {
                $0.rawBytes == fallbackRaw || $0.canonical == fallbackCanonical
            }
            return fallbackOccupied ? .ambiguous : .absent
        }
        guard deviceEntries.count == 1 else { return .ambiguous }
        let target = deviceEntries[0]
        let samePathCount = entries.filter {
            $0.rawBytes == target.rawBytes || $0.canonical == target.canonical
        }.count
        return samePathCount == 1 ? .resolved(target.mountPoint) : .ambiguous
    }

    nonisolated private static func parseLegacyStatusLine(_ row: String) -> (device: String, mountPoint: String)? {
        guard row.hasSuffix(")"), let onRange = row.range(of: " on ") else { return nil }
        let rawDevice = String(row[..<onRange.lowerBound])
        let device = rawDevice.hasPrefix("/dev/") ? String(rawDevice.dropFirst(5)) : rawDevice
        guard validateDevice(device) else { return nil }
        let rest = String(row[onRange.upperBound...])
        guard rest.hasPrefix("/"), let options = rest.range(of: " (", options: .backwards) else {
            return nil
        }
        return (device: device, mountPoint: String(rest[..<options.lowerBound]))
    }

    /// Fallback heuristic for when no real mount point is available (see
    /// `open(_:state:mountPoint:)` above) — GUI-PLAN.md "Preferences" table's documented default
    /// mount point convention (`/Volumes/<label>`).
    nonisolated static func mountPoint(for drive: Drive) -> String {
        // Mirror the host's single-component check (`char::is_control`, Unicode General_Category
        // == Cc) so format scalars such as U+200D ZWJ inside emoji labels ("相片👩‍💻") stay
        // intact while control scalars and path separators fall back to the BSD identifier.
        let label = drive.label
        let stem = label.drop(while: { $0 == "-" })
        let reserved = stem.isEmpty || stem == "." || stem == ".."
        let hasForbiddenScalar = label.unicodeScalars.contains { scalar in
            scalar == "/" || scalar == "\\" || scalar == ":"
                || scalar.properties.generalCategory == .control
        }
        let name = (reserved || hasForbiddenScalar) ? drive.identifier : label
        return "/Volumes/\(name)"
    }
}
