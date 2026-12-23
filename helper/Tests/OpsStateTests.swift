import Foundation
import os
import Testing
@testable import HelperShared

@Suite struct OpsStateTests {
    private let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    private var dir: URL { root.appendingPathComponent("ops") }
    private var store: OpsStateStore { OpsStateStore(directory: dir.path) }
    private func read(_ device: String) throws -> OpsStateRecord {
        try JSONDecoder().decode(OpsStateRecord.self, from: Data(contentsOf: dir.appendingPathComponent(device + ".json")))
    }

    @Test func atomicModesSchemaAndCrashRecovery() throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let live = OpsStateRecord(opID: "Ab-_19", device: "disk99s2", source: .cli, action: .mount,
                                  mode: "read-only", phase: .probing, pid: 123, startedAt: "2026-01-01T00:00:00Z")
        let done = OpsStateRecord(opID: "x", device: "disk99", source: .gui, action: .unmount, mode: "", phase: .done)
        store.markStaleInFlight()
        let scratch = dir.appendingPathComponent(".ntfsgo-\(UUID().uuidString).tmp")
        try Data("partial".utf8).write(to: scratch)
        try store.write(live)
        try store.write(done)
        let file = dir.appendingPathComponent("disk99s2.json")
        var st = stat()
        #expect(lstat(dir.path, &st) == 0 && st.st_mode & 0o777 == 0o755)
        #expect(lstat(file.path, &st) == 0 && st.st_mode & 0o777 == 0o644 && st.st_uid == geteuid())
        let before = st.st_ino
        let bytes = try Data(contentsOf: file)
        let object = try #require(JSONSerialization.jsonObject(with: bytes) as? [String: Any])
        #expect(Set(object.keys) == ["schema", "op_id", "device", "source", "action", "mode", "phase", "pid", "error_code", "started_at", "updated_at"])
        #expect(try read("disk99s2") == live)
        store.markStaleInFlight()
        #expect(lstat(file.path, &st) == 0 && st.st_ino != before)
        let failed = try read("disk99s2")
        #expect(failed.phase == .failed && failed.errorCode == "ERR_INTERRUPTED")
        #expect(failed.startedAt == live.startedAt)
        #expect(try read("disk99") == done)
        store.remove(device: "../disk99")
        #expect(try read("disk99") == done)
        store.remove(device: "disk99")
        #expect(try FileManager.default.contentsOfDirectory(atPath: dir.path) == ["disk99s2.json"])
        try store.removeAll()
        #expect(try FileManager.default.contentsOfDirectory(atPath: dir.path).isEmpty)
    }

    @Test func enumerationStaysOnTheVerifiedDirectoryAfterRename() throws {
        let fm = FileManager.default
        defer { try? fm.removeItem(at: root) }
        try fm.createDirectory(at: dir, withIntermediateDirectories: true)
        try Data().write(to: dir.appendingPathComponent("disk91.json"))
        let fd = try openDirectory(dir.path, create: false)
        defer { close(fd) }
        let moved = root.appendingPathComponent("moved")
        try fm.moveItem(at: dir, to: moved)
        let outside = root.appendingPathComponent("outside")
        try fm.createDirectory(at: outside, withIntermediateDirectories: true)
        let keep = outside.appendingPathComponent("disk92.json")
        try Data("keep".utf8).write(to: keep)
        try fm.createSymbolicLink(at: dir, withDestinationURL: outside)
        #expect(try directoryEntries(fd) == ["disk91.json"])
        #expect(throws: (any Error).self) { try store.removeAll() }
        #expect(try Data(contentsOf: keep) == Data("keep".utf8))
        #expect(fm.fileExists(atPath: moved.appendingPathComponent("disk91.json").path))
    }

    @Test func rejectsUnsafeFieldsAndSymlinkTraversal() throws {
        let fm = FileManager.default
        defer { try? fm.removeItem(at: root) }
        func record(id: String = "abc", device: String = "disk44", mode: String = "", pid: Int32 = 0,
                    code: String = "", time: String = "2026-01-01T00:00:00Z") -> OpsStateRecord {
            OpsStateRecord(opID: id, device: device, source: .gui, action: .mount, mode: mode, phase: .failed,
                           pid: pid, errorCode: code, startedAt: time)
        }
        for item in [record(id: ""), record(id: "a\n"), record(id: String(repeating: "x", count: 65)),
                     record(device: "disk3\n"), record(device: "../disk3"), record(mode: "label"), record(pid: -1),
                     record(code: "ERR_PRIVATE_DATA"), record(code: "/Volumes/Secret"), record(time: "not-a-timestamp")] {
            #expect(throws: (any Error).self) { try store.write(item) }
        }
        let outside = root.appendingPathComponent("outside")
        try fm.createDirectory(at: outside, withIntermediateDirectories: true)
        try fm.createSymbolicLink(at: dir, withDestinationURL: outside)
        #expect(throws: (any Error).self) { try store.write(record()) }
        #expect(throws: (any Error).self) { try OpsStateStore(directory: dir.appendingPathComponent("ops").path).write(record()) }
        #expect(try fm.contentsOfDirectory(atPath: outside.path).isEmpty)
        try fm.removeItem(at: dir)
        try fm.createDirectory(at: dir, withIntermediateDirectories: true)
        let foreign = outside.appendingPathComponent("keep")
        try Data("keep".utf8).write(to: foreign)
        try fm.createSymbolicLink(at: dir.appendingPathComponent("disk44.json"), withDestinationURL: foreign)
        try store.write(record())
        #expect(try Data(contentsOf: foreign) == Data("keep".utf8))
        #expect(try read("disk44") == record())
    }

    @Test func writeFailuresWarnOnlyWithDeviceActionAndPhase() throws {
        defer { try? FileManager.default.removeItem(at: root) }
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        try Data("not a directory".utf8).write(to: dir)
        let warnings = OSAllocatedUnfairLock(initialState: [String]())
        let store = OpsStateStore(directory: dir.path) { message in warnings.withLock { $0.append(message) } }
        let runner = FakeRunner()
        let service = HelperService(authorizer: AllowAllAuthorizer(), replayGuard: AuthorizationReplayGuard(),
                                    runner: runner, opsStateStore: store)
        service.mountWithContext(device: "disk91", driver: "ntfs-3g", mountPoint: "/Volumes/私人卷", readOnly: true,
                                 recoveryKey: "private-key", source: "cli", opID: "secret-id", callerPID: 45,
                                 authorization: testAuth()) { _, error in #expect(error == nil) }
        runner.stubbedResult = CommandResult(output: "private failure", exitCode: 1)
        service.unmount(target: "disk91", authorization: testAuth()) { _, error in #expect(error == nil) }
        let messages = warnings.withLock { $0 }
        #expect(messages == ["Progress write failed device=disk91 action=mount phase=probing",
                             "Progress write failed device=disk91 action=mount phase=booting_vm",
                             "Progress write failed device=disk91 action=mount phase=done",
                             "Progress write failed device=disk91 action=unmount phase=unmounting",
                             "Progress write failed device=disk91 action=unmount phase=failed"])
    }

    @Test func servicePublishesInFlightAndTerminalWithoutPrivateOutput() throws {
        defer { try? FileManager.default.removeItem(at: root) }
        struct Runner: PrivilegedCommandRunning {
            let check: (String) -> Void
            func run(_ path: String, _ args: [String]) -> CommandResult {
                if args.count > 1 { check(args[1]) }
                return CommandResult(output: "stderr /Volumes/私人卷 private-key", exitCode: 0)
            }
            func runPipingStdin(_ input: String, to path: String, _ args: [String]) -> CommandResult {
                check(args[1])
                return CommandResult(output: "/Volumes/私人卷 " + input, exitCode: 1)
            }
        }
        let runner = Runner { device in
            let progress = try? read(device)
            #expect(progress?.phase == (device == "disk90" ? .bootingVM : .unmounting))
            #expect(progress?.source == .cli && progress?.pid == 42)
        }
        let service = HelperService(authorizer: AllowAllAuthorizer(), replayGuard: AuthorizationReplayGuard(),
                                    runner: runner, opsStateStore: store)
        service.mountWithContext(device: "disk90", driver: "ntfs-3g", mountPoint: "/Volumes/私人卷", readOnly: false,
                                 recoveryKey: "private-key", source: "cli", opID: "mount1", callerPID: 42,
                                 authorization: testAuth()) { _, error in #expect(error == nil) }
        let failure = try read("disk90")
        #expect(failure.phase == .failed && failure.errorCode == "ERR_MOUNT_FAILED" && failure.mode == "read-write")
        let payload = try String(contentsOf: dir.appendingPathComponent("disk90.json"), encoding: .utf8)
        #expect(!payload.contains("私人卷") && !payload.contains("private-key") && !payload.contains("Volumes"))
        service.unmountAllWithContext(targets: ["disk91", "disk92s1"], source: "cli", opID: "batch", callerPID: 42,
                                      authorization: testAuth()) { _, error in #expect(error == nil) }
        #expect(try read("disk91").phase == .done)
        #expect(try read("disk92s1").opID == "batch")
    }

    @Test func serviceRejectsBadContextAndSupportsLegacySignatures() throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let runner = FakeRunner()
        let service = HelperService(authorizer: AllowAllAuthorizer(), replayGuard: AuthorizationReplayGuard(),
                                    runner: runner, opsStateStore: store)
        for (source, id) in [("web", "abc"), ("gui", "/private/path")] {
            service.unmountWithContext(target: "disk98", source: source, opID: id, callerPID: 2,
                                       authorization: testAuth()) { _, error in #expect(error != nil) }
        }
        #expect(runner.calls.isEmpty)
        service.mount(device: "disk98", driver: "ntfs-3g", mountPoint: nil, readOnly: true, recoveryKey: nil,
                      authorization: testAuth()) { _, error in #expect(error == nil) }
        let mounted = try read("disk98")
        #expect(mounted.source == .gui && UUID(uuidString: mounted.opID) != nil && mounted.pid == nil)
        runner.stubbedResult = CommandResult(output: "private", exitCode: 124)
        service.unmount(target: "disk98", authorization: testAuth()) { _, error in #expect(error == nil) }
        #expect(try read("disk98").errorCode == "ERR_TIMEOUT")
    }

    @Test func jsonRelaySettingOverridesLegacyPreferenceIncludingFalse() throws {
        let fm = FileManager.default
        defer { try? fm.removeItem(at: root) }
        let prefs = root.appendingPathComponent("Library/Preferences/io.github.tigatron.ntfsgo.plist")
        let json = appProfileDirectory(home: root).appendingPathComponent("config.json")
        for file in [prefs, json] { try fm.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true) }
        try PropertyListEncoder().encode(["io.github.tigatron.ntfsgo.settings.preservePrivateRelay": true]).write(to: prefs)
        #expect(RealCommandRunner.preservePrivateRelay(home: root))
        try Data(#"{"preserve_private_relay":false}"#.utf8).write(to: json)
        #expect(!RealCommandRunner.preservePrivateRelay(home: root))
        try fm.removeItem(at: prefs)
        try Data(#"{"preserve_private_relay":true}"#.utf8).write(to: json)
        #expect(RealCommandRunner.preservePrivateRelay(home: root))
    }
}
