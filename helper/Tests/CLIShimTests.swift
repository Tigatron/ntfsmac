import Foundation
import Testing
@testable import HelperShared

@Suite struct CLIShimTests {
    private let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    private var app: URL { root.appendingPathComponent("Terry's 备用.app") }
    private var shim: URL { root.appendingPathComponent("bin/ntfsgo") }
    private var backups: URL { root.appendingPathComponent("backups") }
    private var manager: CLIShimManager { CLIShimManager(shimPath: shim.path, backupDir: backups.path) }
    private let fm = FileManager.default

    @discardableResult private func makeExecutable(_ filename: String = "NTFSGo") throws -> URL {
        let file = app.appendingPathComponent("Contents/MacOS/" + filename)
        try fm.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try fm.createDirectory(at: shim.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data("#!/bin/sh\nprintf '%s\\n' \"$@\"\n".utf8).write(to: file)
        try #require(chmod(file.path, 0o755) == 0)
        return file
    }

    @Test func templateAndExecutableChoicePreserveLiteralArguments() throws {
        defer { try? fm.removeItem(at: root) }
        for path in ["relative.app/Contents/MacOS/NTFSGo", "/not.app/Contents/Resources/app", "/a.app/Contents/MacOS/../a",
                     "/a.app/Contents/MacOS/b\u{0}", "/a.app/Contents/MacOS/b\n", "/a.app/Contents/MacOS/" + String(repeating: "x", count: 4096)] {
            #expect(renderCLIShim(executablePath: path) == nil)
        }
        let fallback = try makeExecutable("ntfsgo-gui")
        #expect(manager.install(appBundleURL: app, forceBackup: false).ok)
        #expect(try String(contentsOf: shim, encoding: .utf8) == renderCLIShim(executablePath: realPath(fallback.path)))
        let main = try makeExecutable()
        #expect(manager.install(appBundleURL: app, forceBackup: false).ok)
        #expect(try String(contentsOf: shim, encoding: .utf8) == renderCLIShim(executablePath: realPath(main.path)))
        var st = stat()
        #expect(lstat(shim.path, &st) == 0 && st.st_mode & 0o777 == 0o755 && st.st_uid == geteuid())
        let process = Process(), pipe = Pipe()
        process.executableURL = shim
        process.arguments = ["a b", "'$(false)'", "中文"]
        process.standardOutput = pipe
        try process.run()
        process.waitUntilExit()
        #expect(process.terminationStatus == 0)
        #expect(String(decoding: pipe.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self) == "--cli\na b\n'$(false)'\n中文\n")
        #expect(manager.uninstall(restoreBackup: false).ok)
        #expect(manager.uninstall(restoreBackup: true).ok)
        #expect(!fm.fileExists(atPath: shim.path))
    }

    @Test func foreignFilesRequireBackupAndRestoreExactly() throws {
        defer { try? fm.removeItem(at: root) }
        try makeExecutable()
        let old = Data([0, 1, 255, 42])
        try old.write(to: shim)
        try #require(chmod(shim.path, 0o751) == 0)
        let conflict = manager.install(appBundleURL: app, forceBackup: false)
        #expect(conflict.errorCode == "ERR_SHIM_CONFLICT" && conflict.conflictType == "foreign_file")
        #expect(manager.uninstall(restoreBackup: true).errorCode == "ERR_SHIM_FOREIGN")
        #expect(try Data(contentsOf: shim) == old)
        #expect(manager.install(appBundleURL: app, forceBackup: true).ok)
        let names = try fm.contentsOfDirectory(atPath: backups.path)
        #expect(names.count == 1 && names[0].hasSuffix(".bak"))
        var st = stat()
        #expect(lstat(backups.path, &st) == 0 && st.st_mode & 0o777 == 0o700 && st.st_uid == geteuid())
        #expect(manager.uninstall(restoreBackup: true).ok)
        #expect(try Data(contentsOf: shim) == old)
        #expect(lstat(shim.path, &st) == 0 && st.st_mode & 0o777 == 0o751)
        #expect(manager.removeManagedIfPresent().errorCode == "ERR_SHIM_FOREIGN")
        #expect(try Data(contentsOf: shim) == old)
        #expect(try fm.contentsOfDirectory(atPath: backups.path).isEmpty)
    }

    @Test func removalPreservesAllBackupsWhenDirectoryContainsForeignFiles() throws {
        defer { try? fm.removeItem(at: root) }
        try fm.createDirectory(at: backups, withIntermediateDirectories: true)
        let backup = backups.appendingPathComponent("ntfsgo.12.bak")
        let foreign = backups.appendingPathComponent("keep.txt")
        let original = Data([0, 1, 255, 42])
        try original.write(to: backup)
        try Data("keep".utf8).write(to: foreign)

        #expect(manager.removeManagedIfPresent().errorCode == "ERR_SHIM_IO")
        #expect(try Data(contentsOf: backup) == original)
        #expect(try Data(contentsOf: foreign) == Data("keep".utf8))

        try fm.removeItem(at: foreign)
        #expect(manager.removeManagedIfPresent().ok)
        #expect(!fm.fileExists(atPath: backups.path))
    }

    @Test func shimLimitIncludesOptionalFinalNewline() throws {
        defer { try? fm.removeItem(at: root) }
        try makeExecutable()
        // Quoted apostrophes expand to four bytes while the decoded path stays below PATH_MAX.
        let component = String(repeating: "'", count: 248) + "/"
        let prefix = "/" + String(repeating: component, count: 3) + "a.app/Contents/MacOS/x"
        let initial = try #require(renderCLIShim(executablePath: prefix))
        let extra = 4096 - initial.utf8.count + 1
        let target = prefix + String(repeating: "'", count: extra / 4) + String(repeating: "x", count: extra % 4)
        let template = try #require(renderCLIShim(executablePath: target))
        #expect(template.utf8.count == 4096 && !template.hasSuffix("\n"))
        #expect(renderCLIShim(executablePath: target + "x") == nil)
        try Data(template.utf8).write(to: shim)
        #expect(manager.uninstall(restoreBackup: false).ok)
        let tooLarge = Data((template + "\n").utf8)
        try tooLarge.write(to: shim)
        #expect(manager.removeManagedIfPresent().errorCode == "ERR_SHIM_FOREIGN")
        #expect(try Data(contentsOf: shim) == tooLarge)
    }

    @Test func onlyExactTemplatesPermitReplacementOrRemoval() throws {
        defer { try? fm.removeItem(at: root) }
        let exe = try makeExecutable()
        let script = try #require(renderCLIShim(executablePath: exe.path))
        try Data(script.dropLast().utf8).write(to: shim)
        #expect(manager.install(appBundleURL: app, forceBackup: false).ok)
        #expect(manager.uninstall(restoreBackup: false).ok)
        let variants = [cliShimMarker + "\n", "echo foreign\n\(cliShimMarker)\n", script + "echo extra\n", script + "\n",
                        script.replacingOccurrences(of: "Managed by", with: "Modified by"),
                        script.replacingOccurrences(of: "exec '", with: "# extra\nexec '"),
                        script.replacingOccurrences(of: ".app/", with: ".other/"),
                        script.replacingOccurrences(of: "MacOS/", with: "MacOS/../"),
                        script.replacingOccurrences(of: "备用", with: "'"),
                        script.replacingOccurrences(of: "备用", with: String(repeating: "x", count: 4096))]
        var invalidUTF8 = Data(script.utf8)
        invalidUTF8[invalidUTF8.count - 15] = 0xff
        for bytes in variants.map({ Data($0.utf8) }) + [invalidUTF8] {
            try bytes.write(to: shim)
            let conflict = manager.install(appBundleURL: app, forceBackup: false)
            #expect(conflict.errorCode == "ERR_SHIM_CONFLICT" && conflict.conflictType == "foreign_file")
            #expect(try Data(contentsOf: shim) == bytes)
            #expect(manager.uninstall(restoreBackup: true).errorCode == "ERR_SHIM_FOREIGN")
            #expect(try Data(contentsOf: shim) == bytes)
            #expect(manager.removeManagedIfPresent().errorCode == "ERR_SHIM_FOREIGN")
            #expect(try Data(contentsOf: shim) == bytes)
            #expect(manager.install(appBundleURL: app, forceBackup: true).ok)
            let names = try fm.contentsOfDirectory(atPath: backups.path)
            try #require(names.count == 1)
            #expect(try Data(contentsOf: backups.appendingPathComponent(names[0])) == bytes)
            #expect(manager.uninstall(restoreBackup: true).ok)
            #expect(try Data(contentsOf: shim) == bytes)
        }
    }

    @Test func restoredFileIsPreservedButFailureToUnlinkBackupIsReported() throws {
        defer { try? fm.removeItem(at: root) }
        try makeExecutable()
        let original = Data("original".utf8)
        try original.write(to: shim)
        try #require(manager.install(appBundleURL: app, forceBackup: true).ok)
        let file = try #require(fm.contentsOfDirectory(at: backups, includingPropertiesForKeys: nil).first)
        try #require(chflags(file.path, UInt32(UF_IMMUTABLE)) == 0)
        defer { chflags(file.path, 0) }
        #expect(manager.uninstall(restoreBackup: true).errorCode == "ERR_SHIM_IO")
        #expect(try Data(contentsOf: shim) == original)
        #expect(try Data(contentsOf: file) == original)
    }

    @Test func danglingLinksAndMostRecentBackup() throws {
        defer { try? fm.removeItem(at: root) }
        try makeExecutable()
        try Data("old".utf8).write(to: shim)
        #expect(manager.install(appBundleURL: app, forceBackup: true).ok)
        #expect(manager.uninstall(restoreBackup: false).ok)
        let target = "../missing target '名'"
        try fm.createSymbolicLink(atPath: shim.path, withDestinationPath: target)
        #expect(manager.install(appBundleURL: app, forceBackup: false).conflictType == "symlink")
        #expect(manager.uninstall(restoreBackup: false).errorCode == "ERR_SHIM_FOREIGN")
        #expect(manager.install(appBundleURL: app, forceBackup: true).ok)
        #expect(try fm.contentsOfDirectory(atPath: backups.path).contains { $0.hasSuffix(".symlink.json") })
        #expect(manager.uninstall(restoreBackup: true).ok)
        #expect(try fm.destinationOfSymbolicLink(atPath: shim.path) == target)
    }

    @Test func refusesLinkEscapesAndSpecialFilesEvenWhenForced() throws {
        defer { try? fm.removeItem(at: root) }
        let exe = try makeExecutable()
        let outside = root.appendingPathComponent("outside")
        try fm.createDirectory(at: outside, withIntermediateDirectories: true)
        try fm.removeItem(at: exe)
        try fm.createSymbolicLink(atPath: exe.path, withDestinationPath: "/bin/echo")
        #expect(manager.install(appBundleURL: app, forceBackup: true).errorCode == "ERR_SHIM_TARGET")
        try fm.removeItem(at: exe)
        try makeExecutable()
        try fm.createDirectory(at: shim, withIntermediateDirectories: true)
        #expect(manager.install(appBundleURL: app, forceBackup: true).conflictType == "other")
        try fm.removeItem(at: shim)
        try Data("keep".utf8).write(to: shim)
        try fm.createSymbolicLink(at: backups, withDestinationURL: outside)
        #expect(!manager.install(appBundleURL: app, forceBackup: true).ok)
        #expect(try Data(contentsOf: shim) == Data("keep".utf8))
        try fm.removeItem(at: shim.deletingLastPathComponent())
        try fm.createSymbolicLink(at: shim.deletingLastPathComponent(), withDestinationURL: outside)
        #expect(!manager.install(appBundleURL: app, forceBackup: false).ok)
        manager.removeManagedIfPresent()
        #expect(try fm.contentsOfDirectory(atPath: outside.path).isEmpty)
    }

    @Test func changedExecutableAfterBindingCannotReplaceOrBackUpShim() throws {
        defer { try? fm.removeItem(at: root) }
        let exe = try makeExecutable()
        let digest = try #require(sha256OfRegularFile(exe))
        let bound = app
        let service = HelperService(authorizer: AllowAllAuthorizer(), replayGuard: AuthorizationReplayGuard(),
                                    runner: FakeRunner(), callerAppBundleURL: bound, verifyCallerBundle: {
            $0 == bound && sha256OfRegularFile(exe) == digest
        }, cliShimManager: manager)
        let original = Data("foreign command".utf8)
        try original.write(to: shim)
        try Data("replacement".utf8).write(to: exe)
        try #require(chmod(exe.path, 0o755) == 0)
        var data: Data?
        service.installCLIShim(forceBackup: true, authorization: testAuth()) { bytes, error in
            data = bytes
            #expect(error == "ERR_SHIM_TARGET")
        }
        let reply = try JSONDecoder().decode(CLIShimResult.self, from: try #require(data))
        #expect(!reply.ok && reply.errorCode == "ERR_SHIM_TARGET")
        #expect(try Data(contentsOf: shim) == original)
        #expect(!fm.fileExists(atPath: backups.path))
    }

    @Test func serviceRequiresVerifiedBundleOneUseShimRightAndCleansUp() throws {
        defer { try? fm.removeItem(at: root) }
        try makeExecutable()
        let auth = testAuth(), remove = testAuth(), uninstall = testAuth(), reinstall = testAuth()
        let grants = ScopedAuthorizer(grants: [auth: [.cliShim], uninstall: [.cliShim], reinstall: [.cliShim], remove: [.remove]])
        let runner = FakeRunner()
        runner.stubbedResult = CommandResult(output: "", exitCode: 0)
        let store = OpsStateStore(directory: root.appendingPathComponent("ops").path)
        let service = HelperService(authorizer: grants, replayGuard: AuthorizationReplayGuard(), runner: runner,
                                    callerAppBundleURL: app, verifyCallerBundle: { _ in true },
                                    opsStateStore: store, cliShimManager: manager)
        let unknown = HelperService(authorizer: grants, replayGuard: AuthorizationReplayGuard(), runner: runner,
                                    cliShimManager: manager)
        unknown.installCLIShim(forceBackup: false, authorization: auth) { _, error in #expect(error == "ERR_SHIM_TARGET") }
        service.installCLIShim(forceBackup: false, authorization: remove) { _, error in #expect(error != nil) }
        #expect(!fm.fileExists(atPath: shim.path))
        service.installCLIShim(forceBackup: false, authorization: auth) { _, error in #expect(error == nil) }
        service.uninstallCLIShim(restoreBackup: false, authorization: auth) { _, error in #expect(error != nil) }
        #expect(fm.fileExists(atPath: shim.path))
        service.uninstallCLIShim(restoreBackup: false, authorization: uninstall) { _, error in #expect(error == nil) }
        try Data("old".utf8).write(to: shim)
        service.installCLIShim(forceBackup: true, authorization: reinstall) { _, error in #expect(error == nil) }
        #expect(runner.calls.isEmpty)
        try store.write(OpsStateRecord(opID: "op1", device: "disk43", source: .cli, action: .mount, mode: "read-only", phase: .done))
        var removal: Data?
        service.removeDependencies(authorization: remove) { bytes, error in
            removal = bytes
            #expect(error == nil)
        }
        let result = try JSONDecoder().decode(CommandResult.self, from: try #require(removal))
        #expect(result.exitCode == 0)
        #expect(try fm.contentsOfDirectory(atPath: store.directory).isEmpty)
        #expect(!fm.fileExists(atPath: shim.path) && !fm.fileExists(atPath: backups.path))
    }
}
