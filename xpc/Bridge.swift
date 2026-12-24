import AppKit
import CoreGraphics
import Foundation
import HelperShared

struct Request: Decodable {
    struct Target: Decodable {
        let label, sizeText, uuid, format: String?
    }

    let action: String
    let device, expectedToken, expectedUuid, target, sessionId, installScriptPath: String?
    let targets: [String]?
    let driver, mountPoint, recoveryKey, source, opId: String?
    let callerPid: Int32?
    let write, readOnly, noBrowse, noAuthPrompt, confirmTarget: Bool?
    let forceBackup, restoreBackup, alsoStageRuntime: Bool?
    let targetSummary: Target?

    var origin: String { source ?? "cli" }
    var operation: PrivilegedOperation? {
        switch action {
        case "mount": .mount
        case "unmount", "unmount-all": .unmount
        case "teardown", "exit-helper": .teardown
        case "install-cli-shim", "uninstall-cli-shim": .cliShim
        case "stage-runtime", "bless-helper": .install
        case "remove-dependencies": .remove
        case "uninstall-helper": .uninstall
        default: nil
        }
    }

    var valid: Bool {
        guard OpsSource(rawValue: origin) != nil, opId.map(OpsStateRecord.validID) ?? true,
              (callerPid ?? 0) >= 0, device.map(validateDevice) ?? true else { return false }
        switch action {
        case "mount":
            guard device != nil, FsDriver(rawValue: driver ?? "ntfs-3g") != nil,
                  mountPoint.map(isValidMountPoint) ?? true else { return false }
            return recoveryKey.map(isValidRecoveryKey) ?? true
        case "unmount": return (target ?? device).map(isValidUnmountTarget) ?? false
        case "unmount-all":
            guard let targets else { return false }
            return (1...maxUnmountAllTargets).contains(targets.count) && targets.allSatisfy(isValidUnmountTarget)
        case "teardown": return sessionId.map(validateDevice) ?? true
        case "stage-runtime", "bless-helper":
            guard let app = Self.appURL else { return false }
            if action == "bless-helper", alsoStageRuntime != true { return true }
            guard let path = installScriptPath, isValidStageCLIPath(path),
                  path == app.appendingPathComponent("Contents/Resources/cli-src/install.sh").path,
                  let resolved = realpath(path, nil) else { return false }
            defer { free(resolved) }
            var info = stat()
            return String(cString: resolved) == path && lstat(path, &info) == 0 && info.st_mode & S_IFMT == S_IFREG
        default: break
        }
        return true
    }

    static var appURL: URL? {
        guard let exe = Bundle.main.executableURL,
              embeddedHelperURL(forClientExecutable: exe, helperLabel: helperMachServiceName) != nil,
              let resolved = realpath(exe.path, nil) else { return nil }
        defer { free(resolved) }
        let url = URL(fileURLWithPath: String(cString: resolved))
        guard embeddedHelperURL(forClientExecutable: url, helperLabel: helperMachServiceName) != nil else { return nil }
        return url.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    }
}

struct Response: Encodable, Sendable {
    struct Payload: Encodable, Sendable {
        var token: String?
        var valid, active, granted: Bool?
        var version: String?
        var security: SecuritySessionStatus?
        var exitCode: Int32?
        var conflictType: String?
    }
    struct Failure: Encodable, Sendable {
        let code, message: String
        let retryable: Bool
    }
    let ok: Bool
    let data: Payload?
    let error: Failure?

    static func success(_ data: Payload = Payload()) -> Response {
        Response(ok: true, data: data, error: nil)
    }

    static func failure(_ code: String, _ message: String, retryable: Bool = false, data: Payload? = nil) -> Response {
        Response(ok: false, data: data, error: Failure(code: code, message: message, retryable: retryable))
    }

    static let invalid = failure("ERR_INVALID_REQUEST", "Invalid bridge request.")
    static let mediaChanged = failure("ERR_MEDIA_CHANGED", "The media session or target properties changed.")
    static let authRequired = failure("ERR_AUTH_REQUIRED", "An unlocked console and administrator approval are required.", retryable: true)
    static let cancelled = failure("ERR_AUTH_CANCELLED", "Authorization cancelled.", retryable: true)
    static let unavailable = failure("ERR_HELPER_UNAVAILABLE", "The privileged helper is unavailable.", retryable: true)
}

@MainActor public enum Bridge {
    public static let inputLimit = 65536

    public static func run(_ input: Data) -> (ok: Bool, json: Data) {
        encode(handle(input, session: activeSession, confirm: confirmTarget))
    }

    static func encode(_ response: Response) -> (ok: Bool, json: Data) {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        // All response fields are concrete JSON scalars, dictionaries or closed enums.
        return (response.ok, try! encoder.encode(response))
    }

    static func handle(_ input: Data, session: () -> Bool, confirm: (Request) -> Bool,
                       checkMedia: @escaping (String, String, Bool) -> Bool = { MediaSession.checked($0, expected: $1, write: $2) != nil },
                       token: @escaping (String) -> String? = MediaSession.token,
                       info: @escaping (String) -> [String: Any]? = MediaSession.info,
                       authorize: @MainActor (Request, PrivilegedOperation, (Data) -> Response) -> Response = authorizeAndCall,
                       send: @escaping @MainActor (Request, Data) -> Response = { helperCall($0, authorization: $1) }) -> Response {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        guard input.count <= inputLimit, let request = try? decoder.decode(Request.self, from: input) else { return .invalid }
        switch request.action {
        case "media-token":
            guard let device = request.device, validateDevice(device) else { return .invalid }
            guard let token = token(device) else {
                return .failure("ERR_MEDIA_UNAVAILABLE", "No live media session.", retryable: true)
            }
            return .success(.init(token: token))
        case "media-check":
            guard let device = request.device, validateDevice(device), let token = request.expectedToken,
                  UUID(uuidString: token) != nil, let write = request.write else { return .invalid }
            guard checkMedia(device, token, write) else { return .mediaChanged }
            return .success(.init(token: token, valid: true))
        case "session-check": return .success(.init(active: session()))
        case "security-status":
            guard let device = request.device, validateDevice(device) else { return .invalid }
            return helperCall(request)
        case "helper-version", "fda-check": return helperCall(request)
        default:
            guard let operation = request.operation else { return .invalid }
            guard request.noAuthPrompt != true, session() else { return .authRequired }
            guard request.valid else { return .invalid }
            func mediaMatches() -> Bool {
                guard request.action == "mount" || request.action == "unmount" else { return true }
                guard request.expectedToken != nil || request.expectedUuid != nil else { return true }
                guard let device = request.device,
                      request.action != "unmount" || (request.target ?? device) == device else { return false }
                let writing = request.action == "mount" && request.readOnly == false
                if let expected = request.expectedToken, !expected.isEmpty,
                   !checkMedia(device, expected, writing) { return false }
                guard let expected = request.expectedUuid else { return true }
                guard let uuid = UUID(uuidString: expected), let properties = info(device) else { return false }
                return ["VolumeUUID", "DiskUUID"].contains { key in
                    guard let value = properties[key] as? String else { return false }
                    return UUID(uuidString: value) == uuid
                }
            }
            guard mediaMatches() else { return .mediaChanged }
            if request.origin == "cli", request.confirmTarget ?? true {
                guard confirm(request) else { return .cancelled }
                guard session() else { return .authRequired }
            }
            return authorize(request, operation) { grant in
                // A BSD name or the medium's write protection can change while approval is pending.
                guard mediaMatches() else { return .mediaChanged }
                return send(request, grant)
            }
        }
    }

    static func activeSession() -> Bool {
        guard let session = CGSessionCopyCurrentDictionary() as? [String: Any] else { return false }
        return session[kCGSessionOnConsoleKey as String] as? Bool == true
            && session["CGSSessionScreenIsLocked"] as? Bool != true
    }

    static func confirmTarget(_ request: Request) -> Bool {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "核对 NTFSGo 命令行请求"
        let summary = request.targetSummary
        func display(_ text: String?) -> String {
            guard let text, !text.isEmpty else { return "—" }
            return String(text.unicodeScalars.filter { !CharacterSet.controlCharacters.union(.newlines).contains($0) }.prefix(120))
        }
        let target: String? = switch request.action {
        case "unmount": request.target ?? request.device
        case "unmount-all": request.targets?.map { display($0) }.joined(separator: "、")
        case "teardown": request.sessionId ?? request.device
        case "mount": request.device
        default: nil
        }
        var lines = ["来源  CLI", "操作  \(request.action)"]
        if let target { lines.append("设备或挂载点  \(target)") }
        if request.action == "mount" || summary != nil {
            lines += ["卷名  \(display(summary?.label))", "容量  \(display(summary?.sizeText))",
                      "UUID  \(display(summary?.uuid))", "格式  \(display(summary?.format))"]
        }
        if request.action == "mount" {
            lines.append((request.readOnly ?? true) ? "只读挂载" : "读写挂载，允许修改磁盘上的文件。")
        }
        alert.informativeText = lines.joined(separator: "\n")
        let cancel = alert.addButton(withTitle: "取消")
        let proceed = alert.addButton(withTitle: "继续触控 ID 授权")
        cancel.keyEquivalent = "\r"
        proceed.keyEquivalent = ""
        alert.window.defaultButtonCell = cancel.cell as? NSButtonCell
        alert.window.initialFirstResponder = cancel
        return alert.runModal() == .alertSecondButtonReturn
    }
}
