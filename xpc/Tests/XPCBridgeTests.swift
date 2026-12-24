import Foundation
import Testing
@testable import XPCBridgeCore
import HelperShared

private final class LocalHelper: NSObject, NSXPCListenerDelegate {
    struct Authorized: AuthorizationVerifying {
        func verify(_ operation: PrivilegedOperation, externalForm: Data) -> Bool {
            (operation == .unmount && externalForm == Data([42])) ||
                (operation == .cliShim && [Data([43]), Data([44])].contains(externalForm))
        }
    }
    struct Runner: PrivilegedCommandRunning {
        let reconcile: CommandResult
        func run(_ path: String, _ arguments: [String]) -> CommandResult {
            if path.hasSuffix("/pf-teardown.sh") { return reconcile }
            return CommandResult(output: "private output", exitCode: 0)
        }
        func runPipingStdin(_ input: String, to path: String, _ arguments: [String]) -> CommandResult {
            CommandResult(output: "", exitCode: 1)
        }
    }
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let replay = AuthorizationReplayGuard()

    let reconcile: CommandResult

    init(reconcile: CommandResult = CommandResult(output: "", exitCode: 0)) {
        self.reconcile = reconcile
    }

    func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection) -> Bool {
        connection.exportedInterface = makeHelperXPCInterface()
        connection.exportedObject = HelperService(authorizer: Authorized(), replayGuard: replay, runner: Runner(reconcile: reconcile),
                                                  expectedCLITreeHash: "fixture", fdaCheck: { true },
                                                  opsStateStore: OpsStateStore(directory: root.path))
        connection.resume()
        return true
    }
}

@Suite @MainActor struct XPCBridgeTests {
    @Test func realXPCSelectorsAndReplayGuard() throws {
        let delegate = LocalHelper()
        let listener = NSXPCListener.anonymous()
        listener.delegate = delegate
        listener.resume()
        defer {
            listener.invalidate()
            try? FileManager.default.removeItem(at: delegate.root)
        }
        func call(_ json: String, _ grant: Data = Data()) throws -> Response {
            let decoder = JSONDecoder()
            decoder.keyDecodingStrategy = .convertFromSnakeCase
            let request = try decoder.decode(Request.self, from: Data(json.utf8))
            return Bridge.helperCall(request, authorization: grant, connection: NSXPCConnection(listenerEndpoint: listener.endpoint))
        }
        #expect(try call(#"{"action":"helper-version"}"#).data?.version == "fixture")
        #expect(try call(#"{"action":"fda-check"}"#).data?.granted == true)
        let fixture = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().appendingPathComponent("tests/xpc/err-shim-target.json")
        let expected = try JSONSerialization.jsonObject(with: Data(contentsOf: fixture)) as? NSDictionary
        for (action, grant) in [("install-cli-shim", Data([43])), ("uninstall-cli-shim", Data([44]))] {
            let response = try call(#"{"action":"\#(action)"}"#, grant)
            #expect(!response.ok && response.error?.code == "ERR_SHIM_TARGET")
            let wire = try JSONSerialization.jsonObject(with: Bridge.encode(response).json) as? NSDictionary
            #expect(wire == expected)
        }
        let batch = #"{"action":"unmount-all","targets":["disk91","disk92s1"],"op_id":"batch","caller_pid":101,"source":"cli"}"#
        let result = try call(batch, Data([42]))
        #expect(result.ok)
        #expect(!String(decoding: try JSONEncoder().encode(result), as: UTF8.self).contains("private output"))
        let data = try Data(contentsOf: delegate.root.appendingPathComponent("disk92s1.json"))
        let record = try JSONDecoder().decode(OpsStateRecord.self, from: data)
        #expect(record.source == .cli && record.opID == "batch" && record.phase == .done && record.pid == 101)
        #expect(try call(batch, Data([42])).error?.code == "ERR_AUTH_REQUIRED")
        #expect(try call(#"{"action":"mount","device":"disk99"}"#).error?.code == "ERR_AUTH_REQUIRED")
        #expect(try call(#"{"action":"exit-helper"}"#).error?.code == "ERR_AUTH_REQUIRED")
    }

    @Test func unmountAllNeverReportsUnprovenCleanupAsSuccess() throws {
        for result in [CommandResult(output: "security_reconcile=unknown", exitCode: 0),
                       CommandResult(output: "security_overall=notEnforced", exitCode: 0),
                       CommandResult(output: "timeout", exitCode: 124)] {
            let delegate = LocalHelper(reconcile: result)
            let listener = NSXPCListener.anonymous()
            listener.delegate = delegate
            listener.resume()
            defer {
                listener.invalidate()
                try? FileManager.default.removeItem(at: delegate.root)
            }
            let input = Data(#"{"action":"unmount-all","targets":["disk91","disk92"]}"#.utf8)
            let request = try JSONDecoder().decode(Request.self, from: input)
            let response = Bridge.helperCall(request, authorization: Data([42]),
                                             connection: NSXPCConnection(listenerEndpoint: listener.endpoint))
            #expect(!response.ok)
            #expect(response.data?.exitCode == (result.exitCode == 124 ? 124 : 1))
            #expect(response.error?.code == (result.exitCode == 124 ? "ERR_TIMEOUT" : "ERR_UNMOUNT_FAILED"))
        }
    }

    @Test func shimErrorsSurviveStructuredAndLegacyReplies() {
        for action in ["install-cli-shim", "uninstall-cli-shim"] {
            for code in ["ERR_SHIM_TARGET", "ERR_SHIM_CONFLICT", "ERR_SHIM_FOREIGN", "ERR_SHIM_IO"] {
                let data = Data(#"{"error_code":"\#(code)"}"#.utf8)
                for response in [Bridge.commandResponse(action, data: data, error: nil),
                                 Bridge.commandResponse(action, data: nil, error: code),
                                 Bridge.commandResponse(action, data: nil, error: "helper: \(code) private detail")] {
                    #expect(!response.ok && response.error?.code == code)
                }
            }
            #expect(Bridge.commandResponse(action, data: nil, error: "private").error?.code == "ERR_SHIM_IO")
        }
    }

    @Test func singleRequestAndSessionEnvelope() throws {
        let result = Bridge.run(Data(#"{"action":"session-check"}"#.utf8))
        #expect(result.ok)
        let json = try #require(JSONSerialization.jsonObject(with: result.json) as? [String: Any])
        #expect(json["ok"] as? Bool == true)
        #expect((json["data"] as? [String: Bool])?["active"] != nil)
        for payload in ["", "{}{}", "[]", #"{"action":"other"}"#, #"{"action":"media-token","device":"../../disk9"}"#,
                        #"{"action":"security-status","device":"disk1\n"}"#, #"{"action":"media-check","device":"disk1"}"#] {
            let bad = Bridge.run(Data(payload.utf8))
            #expect(!bad.ok)
            #expect(String(decoding: bad.json, as: UTF8.self).contains("ERR_INVALID_REQUEST"))
        }
    }

    @Test func everyMutationRequiresConsoleAndAllowsNoninteractiveRefusal() throws {
        for action in ["mount", "unmount", "unmount-all", "teardown", "install-cli-shim", "uninstall-cli-shim",
                       "stage-runtime", "remove-dependencies", "uninstall-helper", "bless-helper", "exit-helper"] {
            for blocked in [false, true] {
                let input = try JSONSerialization.data(withJSONObject: ["action": action, "no_auth_prompt": blocked])
                var checked = false
                let result = Bridge.handle(input, session: { checked = true; return false }, confirm: { _ in
                    Issue.record("Blocked request showed confirmation")
                    return false
                })
                #expect(checked == !blocked)
                #expect(result.error?.code == "ERR_AUTH_REQUIRED")
                #expect(result.error?.retryable == true)
            }
        }
    }

    @Test func confirmationPrecedesAuthorizationAndUsesExactTarget() {
        let bytes = Data(#"{"action":"mount","device":"disk42s1","source":"cli","op_id":"id-9","caller_pid":41,"read_only":false,"no_browse":true,"confirm_target":true,"target_summary":{"label":"中文","size_text":"1TB"}}"#.utf8)
        let result = Bridge.handle(bytes, session: { true }, confirm: { request in
            #expect(request.opId == "id-9" && request.callerPid == 41)
            #expect(request.targetSummary?.label == "中文" && request.targetSummary?.sizeText == "1TB")
            #expect(request.readOnly == false)
            #expect(request.noBrowse == true)
            return false
        })
        #expect(result.error?.code == "ERR_AUTH_CANCELLED")
        var checks = 0
        let locked = Bridge.handle(bytes, session: { checks += 1; return checks == 1 }, confirm: { _ in true })
        #expect(locked.error?.code == "ERR_AUTH_REQUIRED")
    }

    @Test func mountRechecksTheSameMediaAfterAuthorization() {
        let expected = "01234567-89AB-CDEF-0123-456789ABCDEF"
        for readOnly in [true, false] {
            for outcome in ["invalid", "replaced", "removed", "same"] {
                let input = Data(#"{"action":"mount","device":"disk91s1","read_only":\#(readOnly),"expected_token":"\#(expected)"}"#.utf8)
                var steps: [String] = []
                let result = Bridge.handle(input, session: { true }, confirm: { _ in
                    steps.append("confirm")
                    return true
                }, checkMedia: { device, token, write in
                    steps.append("check")
                    #expect(device == "disk91s1" && token == expected && write == !readOnly)
                    if outcome == "invalid" { return false }
                    let live = steps.contains("authorize") && outcome == "replaced" ? UUID().uuidString : expected
                    return live == token && !(steps.contains("authorize") && outcome == "removed")
                }, authorize: { _, operation, send in
                    steps.append("authorize")
                    #expect(operation == .mount)
                    return send(Data([42]))
                }, send: { _, grant in
                    steps.append("send")
                    #expect(grant == Data([42]))
                    return .success()
                })
                var want = ["check"]
                if outcome != "invalid" { want += ["confirm", "authorize", "check"] }
                if outcome == "same" { want.append("send") }
                #expect(steps == want)
                #expect(result.ok == (outcome == "same"))
                if !result.ok { #expect(result.error?.code == "ERR_MEDIA_CHANGED") }
            }
        }
    }

    @Test func desktopUnmountRechecksTheSelectedDeviceAfterAuthorization() {
        let input = Data(#"{"action":"unmount","source":"gui","device":"disk91s1","target":"disk91s1","expected_token":"session"}"#.utf8)
        var checks = 0
        let result = Bridge.handle(input, session: { true }, confirm: { _ in false }, checkMedia: { device, token, write in
            checks += 1
            #expect(device == "disk91s1" && token == "session" && !write)
            return checks == 1
        }, authorize: { _, operation, send in
            #expect(operation == .unmount)
            return send(Data())
        }, send: { _, _ in
            Issue.record("Replaced media reached the helper")
            return .success()
        })
        #expect(checks == 2 && result.error?.code == "ERR_MEDIA_CHANGED")
    }

    @Test func disablingConfirmationStillChecksMedia() {
        let input = Data(#"{"action":"mount","device":"disk91s1","expected_token":"session","confirm_target":false}"#.utf8)
        var checks = 0
        let result = Bridge.handle(input, session: { true }, confirm: { _ in false }, checkMedia: { _, _, write in
            checks += 1
            #expect(!write)
            return checks == 1
        }, authorize: { _, _, send in send(Data()) }, send: { _, _ in
            Issue.record("Replaced media reached the helper")
            return .success()
        })
        #expect(checks == 2 && result.error?.code == "ERR_MEDIA_CHANGED")
    }

    @Test func mountRechecksPhysicalAndWritableMediaWithUnchangedToken() {
        let input = Data(#"{"action":"mount","device":"disk91s1","expected_token":"session","read_only":false}"#.utf8)
        for change in ["WritableMedia", "VirtualOrPhysical"] {
            var child: [String: Any] = ["DeviceIdentifier": "disk91s1", "WholeDisk": false, "Internal": false,
                                        "PartitionMapPartition": true, "ParentWholeDisk": "disk91", "Content": "Windows_NTFS",
                                        "FilesystemType": "ntfs", "WritableMedia": true]
            let parent: [String: Any] = ["DeviceIdentifier": "disk91", "WholeDisk": true, "VirtualOrPhysical": "Physical",
                                         "Content": "FDisk_partition_scheme", "Internal": false, "WritableMedia": true]
            var checks = 0
            let result = Bridge.handle(input, session: { true }, confirm: { _ in true }, checkMedia: { device, token, write in
                checks += 1
                #expect(token == "session" && write)
                return MediaSession.accepts(device, child: child, parent: parent, write: write)
            }, token: { _ in "session" }, authorize: { _, _, send in
                if change == "WritableMedia" { child[change] = false } else { child[change] = "Virtual" }
                return send(Data())
            }, send: { _, _ in
                Issue.record("Unsafe media reached the helper")
                return .success()
            })
            #expect(checks == 2 && result.error?.code == "ERR_MEDIA_CHANGED")
        }
    }

    @Test func persistentUUIDMustMatchBeforeAndAfterAuthorization() throws {
        let expected = UUID().uuidString
        for key in ["VolumeUUID", "DiskUUID"] {
            for outcome in ["invalid", "changed", "missing", "same"] {
                var request = ["action": "mount", "device": "disk91s1", "expected_uuid": expected.lowercased()]
                if key == "DiskUUID" { request["expected_token"] = "session" }
                let input = try JSONSerialization.data(withJSONObject: request)
                var steps: [String] = []
                let result = Bridge.handle(input, session: { true }, confirm: { _ in
                    steps.append("confirm")
                    return true
                }, checkMedia: { _, _, _ in
                    steps.append("token")
                    return true
                }, info: { device in
                    #expect(device == "disk91s1")
                    steps.append("uuid")
                    let after = steps.contains("authorize")
                    if after && outcome == "missing" { return nil }
                    let mismatch = outcome == "invalid" || (after && outcome == "changed")
                    return ["DeviceIdentifier": device, key: mismatch ? UUID().uuidString : expected]
                }, authorize: { _, _, send in
                    steps.append("authorize")
                    return send(Data())
                }, send: { _, _ in
                    steps.append("send")
                    return .success()
                })
                let checks = key == "DiskUUID" ? ["token", "uuid"] : ["uuid"]
                var want = checks
                if outcome != "invalid" { want += ["confirm", "authorize"] + checks }
                if outcome == "same" { want.append("send") }
                #expect(steps == want)
                #expect(result.ok == (outcome == "same"))
                if !result.ok { #expect(result.error?.code == "ERR_MEDIA_CHANGED") }
            }
        }
    }

    @Test func mountWithoutSessionTokenSkipsMediaCheck() {
        let input = Data(#"{"action":"mount","device":"disk91","expected_token":"","confirm_target":false}"#.utf8)
        let result = Bridge.handle(input, session: { true }, confirm: { _ in false },
                                   checkMedia: { _, _, _ in false }, token: { _ in nil },
                                   authorize: { _, _, send in send(Data()) }, send: { _, _ in .success() })
        #expect(result.ok)
    }

    @Test func recoveryKeyIsOneBoundedUTF8Line() throws {
        for key in ["", "a\r\nb", "a\rb", "a\nb", "a\0b", String(repeating: "密", count: 86)] {
            let input = try JSONSerialization.data(withJSONObject: ["action": "mount", "device": "disk91", "recovery_key": key])
            let response = Bridge.handle(input, session: { true }, confirm: { _ in
                Issue.record("Invalid key reached confirmation")
                return false
            })
            #expect(response.error?.code == "ERR_INVALID_REQUEST")
        }
        let key = String(repeating: "密", count: 85) + "a"
        let input = try JSONSerialization.data(withJSONObject: ["action": "mount", "device": "disk91", "recovery_key": key])
        let response = Bridge.handle(input, session: { true }, confirm: { _ in false })
        #expect(response.error?.code == "ERR_AUTH_CANCELLED")
    }

    @Test func exitHelperAcknowledgementHasAnExplicitExitCode() {
        let response = Bridge.commandResponse("exit-helper", data: Data(), error: nil)
        #expect(response.ok && response.data?.exitCode == 0)
    }

    @Test func rejectsMalformedInputsBeforeShowingConfirmation() {
        for input in [#"{"action":"mount","device":"disk1\n"}"#,
                      #"{"action":"mount","device":"disk44","source":"shell"}"#,
                      #"{"action":"mount","device":"disk44","op_id":"/Volumes/private"}"#,
                      #"{"action":"mount","device":"disk44","recovery_key":"x\ny"}"#,
                      #"{"action":"unmount-all","targets":["disk41","../../disk92"]}"#,
                      #"{"action":"stage-runtime","install_script_path":"/tmp/foreign.sh"}"#] {
            let result = Bridge.handle(Data(input.utf8), session: { true }, confirm: { _ in
                Issue.record("Invalid target reached confirmation")
                return false
            })
            #expect(result.error?.code == "ERR_INVALID_REQUEST")
        }
    }

    @Test func responseNeverReflectsRuntimeErrorsOrCredentials() throws {
        let secret = "private-key /Volumes/私人卷"
        let encoded = try JSONEncoder().encode(CommandResult(output: secret, exitCode: 1))
        let result = Bridge.commandResponse("mount", data: encoded, error: nil)
        #expect(result.error?.code == "ERR_MOUNT_FAILED")
        for response in [result, Bridge.commandResponse("unmount", data: nil, error: secret)] {
            let text = String(decoding: try JSONEncoder().encode(response), as: UTF8.self)
            #expect(!text.contains("private-key") && !text.contains("私人卷"))
        }
        let conflict = Data(#"{"error_code":"ERR_SHIM_CONFLICT","conflict_type":"symlink"}"#.utf8)
        let shim = Bridge.commandResponse("install-cli-shim", data: conflict, error: "ERR_SHIM_CONFLICT")
        #expect(shim.error?.code == "ERR_SHIM_CONFLICT" && shim.data?.conflictType == "symlink")
    }

    @Test func mbrPolicyRejectsMismatchesAndUnsafeWrites() {
        var child: [String: Any] = ["DeviceIdentifier": "disk42s1", "WholeDisk": false, "PartitionMapPartition": true,
                                    "Internal": false, "ParentWholeDisk": "disk42", "Content": "Windows_NTFS",
                                    "FilesystemType": "ntfs", "WritableMedia": true]
        var parent: [String: Any] = ["DeviceIdentifier": "disk42", "WholeDisk": true, "VirtualOrPhysical": "Physical",
                                     "Content": "FDisk_partition_scheme", "Internal": false, "WritableMedia": true]
        func accepts(_ write: Bool) -> Bool { MediaSession.accepts("disk42s1", child: child, parent: parent, write: write) }
        #expect(accepts(false) && accepts(true))
        child["MediaReadOnly"] = true
        #expect(accepts(false) && !accepts(true))
        parent["VirtualOrPhysical"] = "Virtual"
        #expect(!accepts(false))
        parent["VirtualOrPhysical"] = "Physical"
        child["ParentWholeDisk"] = "disk43"
        #expect(!accepts(false))
    }
}
