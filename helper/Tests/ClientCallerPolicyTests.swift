import Darwin
import Foundation
import Security
import Testing
@testable import HelperShared

@Suite struct ClientCallerPolicyTests {
    private let appID = "io.github.tigatron.ntfsgo"
    private let bridgeID = "io.github.tigatron.ntfsgo.xpc"

    private func sign(_ url: URL, _ identifier: String) throws {
        let command = Process()
        command.executableURL = URL(fileURLWithPath: "/usr/bin/codesign")
        command.arguments = ["-s", "-", "--force", "--identifier", identifier,
                             "-r=designated => identifier \"\(identifier)\"", url.path]
        try command.run()
        command.waitUntilExit()
        try #require(command.terminationStatus == 0)
    }

    // Inspect a live, ad-hoc signed fixture via its kernel audit token, exactly like the listener.
    private func withToken(of executable: URL, body: (audit_token_t) throws -> Void) throws {
        let process = Process()
        process.executableURL = executable
        process.arguments = ["30"]
        try process.run()
        defer {
            if process.isRunning { process.terminate() }
            process.waitUntilExit()
        }
        var task = mach_port_name_t()
        let result = task_name_for_pid(mach_task_self_, process.processIdentifier, &task)
        try #require(result == KERN_SUCCESS)
        defer { mach_port_deallocate(mach_task_self_, task) }
        var token = audit_token_t()
        var size = mach_msg_type_number_t(MemoryLayout<audit_token_t>.size / MemoryLayout<natural_t>.size)
        let status = withUnsafeMutablePointer(to: &token) { pointer in
            pointer.withMemoryRebound(to: integer_t.self, capacity: Int(size)) {
                task_info(task, task_flavor_t(TASK_AUDIT_TOKEN), $0, &size)
            }
        }
        try #require(status == KERN_SUCCESS)
        try body(token)
    }

    @Test func signedNestedBridgeAndMainMustBelongToThisBundleAndHelper() throws {
        let fm = FileManager.default
        let root = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? fm.removeItem(at: root) }
        let app = root.appendingPathComponent("NTFSGo.app", isDirectory: true)
        let contents = app.appendingPathComponent("Contents")
        let main = contents.appendingPathComponent("MacOS/NTFSGo")
        let bridge = contents.appendingPathComponent("MacOS/ntfsgo-xpc")
        let helper = try #require(embeddedHelperURL(forClientExecutable: bridge, helperLabel: helperMachServiceName))
        for tool in [main, bridge, helper] {
            try fm.createDirectory(at: tool.deletingLastPathComponent(), withIntermediateDirectories: true)
            try fm.copyItem(at: URL(fileURLWithPath: "/bin/sleep"), to: tool)
        }
        let plist = ["CFBundleIdentifier": appID, "CFBundleExecutable": "NTFSGo", "CFBundlePackageType": "APPL",
                     "CFBundleVersion": "1", "CFBundleName": "NTFSGo"]
        try PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0)
            .write(to: contents.appendingPathComponent("Info.plist"))
        try sign(helper, helperMachServiceName)
        try sign(bridge, bridgeID)
        try sign(app, appID)
        let digest = try #require(sha256OfRegularFile(helper))
        func policy(_ ids: Set<String>, _ outer: String, _ hash: Data) -> ClientCallerPolicy {
            ClientCallerPolicy(allowedIdentifiers: ids, outerBundleIdentifier: outer,
                               helperLabel: helperMachServiceName, runningHelperDigest: hash)
        }
        let both: Set<String> = [appID, bridgeID]
        let trusted = policy(both, appID, digest)
        try withToken(of: main) { token in
            #expect(trusted.accepts(auditToken: token))
            #expect(!policy([bridgeID], appID, digest).accepts(auditToken: token))
        }
        try withToken(of: bridge) { token in
            let verified = try #require(trusted.verifiedAppBundleURL(auditToken: token))
            #expect(realPath(verified.path) == realPath(app.path))
            #expect(!policy([appID], appID, digest).accepts(auditToken: token))
            #expect(!policy(both, bridgeID, digest).accepts(auditToken: token))
            #expect(!policy(both, appID, Data(repeating: 0, count: 32)).accepts(auditToken: token))
            #expect(trusted.verifyAppBundle(verified))
            #expect(!policy(both, bridgeID, digest).verifyAppBundle(verified))
            #expect(!policy(both, appID, Data(repeating: 0, count: 32)).verifyAppBundle(verified))
            let shim = root.appendingPathComponent("bin/ntfsgo")
            let backups = root.appendingPathComponent("backups")
            let manager = CLIShimManager(shimPath: shim.path, backupDir: backups.path)
            let service = HelperService(authorizer: AllowAllAuthorizer(), replayGuard: AuthorizationReplayGuard(),
                                        runner: FakeRunner(), callerAppBundleURL: verified,
                                        verifyCallerBundle: trusted.verifyAppBundle, cliShimManager: manager)
            func install() throws -> CLIShimResult {
                var data: Data?
                service.installCLIShim(forceBackup: true, authorization: testAuth()) { bytes, _ in data = bytes }
                return try JSONDecoder().decode(CLIShimResult.self, from: try #require(data))
            }
            #expect(try install().ok)
            let original = Data("keep existing command".utf8)
            try original.write(to: shim)
            let tampered = contents.appendingPathComponent("tamper.txt")
            try Data("unsealed".utf8).write(to: tampered)
            #expect(!trusted.accepts(auditToken: token))
            #expect(!trusted.verifyAppBundle(verified))
            #expect(try install().errorCode == "ERR_SHIM_TARGET")
            #expect(try Data(contentsOf: shim) == original)
            try fm.removeItem(at: tampered)
            #expect(trusted.verifyAppBundle(verified))
            try fm.removeItem(at: main)
            try fm.copyItem(at: URL(fileURLWithPath: "/bin/echo"), to: main)
            #expect(!trusted.verifyAppBundle(verified))
            #expect(try install().errorCode == "ERR_SHIM_TARGET")
            #expect(try Data(contentsOf: shim) == original)
            #expect(!fm.fileExists(atPath: backups.path))

            // A newly sealed bundle with the same identifiers can pass signature validation.
            // The connection must still require the running helper's original digest.
            try fm.removeItem(at: helper)
            try fm.copyItem(at: URL(fileURLWithPath: "/bin/echo"), to: helper)
            try sign(helper, helperMachServiceName)
            try sign(app, appID)
            let replacementDigest = try #require(sha256OfRegularFile(helper))
            #expect(replacementDigest != digest)
            #expect(policy(both, appID, replacementDigest).verifyAppBundle(verified))
            #expect(!trusted.verifyAppBundle(verified))
            #expect(try install().errorCode == "ERR_SHIM_TARGET")
            #expect(try Data(contentsOf: shim) == original)
            #expect(!fm.fileExists(atPath: backups.path))
        }
    }
}
