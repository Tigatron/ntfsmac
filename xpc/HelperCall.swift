import Foundation
import HelperShared
import Security
import ServiceManagement

// XPC may report interruption and invalidate the connection while a reply is in flight.
// Only the first result can finish this one-shot process.
private final class Reply: @unchecked Sendable {
    private let lock = NSLock()
    private let ready = DispatchSemaphore(value: 0)
    private var response: Response?

    func finish(_ result: Response) {
        lock.lock()
        defer { lock.unlock() }
        guard response == nil else { return }
        response = result
        ready.signal()
    }

    func wait(seconds: Int) -> Response {
        if ready.wait(timeout: .now() + .seconds(seconds)) == .timedOut {
            return .failure("ERR_TIMEOUT", "The helper did not reply in time.")
        }
        lock.lock()
        defer { lock.unlock() }
        return response ?? .unavailable
    }
}

extension Bridge {
    static func authorizeAndCall(_ request: Request, operation: PrivilegedOperation,
                                 send: (Data) -> Response) -> Response {
        var created: AuthorizationRef?
        guard AuthorizationCreate(nil, nil, [], &created) == errAuthorizationSuccess, let ref = created else {
            return .authRequired
        }
        defer { AuthorizationFree(ref, [.destroyRights]) }

        var setupApproval: ContinuousClock.Instant?
        if request.action == "bless-helper" {
            guard let app = Request.appURL else { return .invalid }
            if let error = acquire(kSMRightBlessPrivilegedHelper, on: ref) { return error }
            setupApproval = .now
            removexattr(app.path, "com.apple.quarantine", XATTR_NOFOLLOW)
            if let files = FileManager.default.enumerator(at: app, includingPropertiesForKeys: nil) {
                for case let file as URL in files { removexattr(file.path, "com.apple.quarantine", XATTR_NOFOLLOW) }
            }
            var error: Unmanaged<CFError>?
            guard SMJobBless(kSMDomainSystemLaunchd, helperMachServiceName as CFString, ref, &error) else {
                error?.release()
                return .failure("ERR_BLESS_FAILED", "Could not install the privileged helper.")
            }
            guard request.alsoStageRuntime == true else { return .success() }
        }

        // A newly installed helper writes the T12a rules at launch. Never fall back to
        // the authorization database's generic rule if the helper cannot prepare them.
        if !OperationRights.isConfigured(operation) {
            guard helperCall(request, versionOnly: true).ok else { return .unavailable }
            guard OperationRights.isConfigured(operation) else { return .authRequired }
        }
        guard activeSession() else { return .authRequired }
        if let setupApproval, setupApproval.duration(to: .now) >= .seconds(25) { return .authRequired }
        if let error = acquire(operation.rightName, on: ref, interactive: setupApproval == nil) { return error }
        guard activeSession() else { return .authRequired }
        var external = AuthorizationExternalForm()
        guard AuthorizationMakeExternalForm(ref, &external) == errAuthorizationSuccess else { return .authRequired }
        return send(withUnsafeBytes(of: &external) { Data($0) })
    }

    private static func acquire(_ name: String, on ref: AuthorizationRef, interactive: Bool = true) -> Response? {
        let status = name.withCString { pointer -> OSStatus in
            var item = AuthorizationItem(name: pointer, valueLength: 0, value: nil, flags: 0)
            return withUnsafeMutablePointer(to: &item) { items in
                var rights = AuthorizationRights(count: 1, items: items)
                // An immediate stage after SMJobBless must reuse the existing setup approval.
                if !interactive { return AuthorizationCopyRights(ref, &rights, nil, [.extendRights], nil) }
                let flags: AuthorizationFlags = [.interactionAllowed, .extendRights, .preAuthorize]
                let status = AuthorizationCopyRights(ref, &rights, nil, flags, nil)
                guard status == errAuthorizationSuccess else { return status }
                // A right marked CannotPreAuthorize can return success without a grant.
                // Materialize it on this same ref before sending its external form.
                return AuthorizationCopyRights(ref, &rights, nil, [.extendRights, .interactionAllowed], nil)
            }
        }
        if status == errAuthorizationSuccess { return nil }
        if !interactive { return .authRequired }
        return status == errAuthorizationCanceled ? .cancelled : .failure("ERR_AUTH_DENIED", "Administrator approval was denied.")
    }

    static func helperCall(_ request: Request, authorization: Data = Data(), versionOnly: Bool = false,
                           connection: NSXPCConnection = NSXPCConnection(machServiceName: helperMachServiceName,
                                                                        options: .privileged)) -> Response {
        let reply = Reply()
        connection.remoteObjectInterface = makeHelperXPCInterface()
        connection.interruptionHandler = { reply.finish(.unavailable) }
        connection.invalidationHandler = { reply.finish(.unavailable) }
        connection.resume()
        defer { connection.invalidate() }
        guard let proxy = connection.remoteObjectProxyWithErrorHandler({ _ in reply.finish(.unavailable) }) as? HelperXPCProtocol
        else { return .unavailable }
        let action = versionOnly ? "helper-version" : request.action
        let opID = request.opId ?? UUID().uuidString
        let pid = request.callerPid ?? getppid()
        let complete: @Sendable (Data?, String?) -> Void = { data, error in
            reply.finish(commandResponse(action, data: data, error: error))
        }
        switch action {
        case "helper-version": proxy.version { @Sendable version in
            guard let version else { reply.finish(.unavailable); return }
            reply.finish(.success(.init(version: version)))
        }
        case "fda-check": proxy.checkFDA { @Sendable granted in reply.finish(.success(.init(granted: granted))) }
        case "security-status": proxy.securityStatus(device: request.device!, reply: complete)
        case "mount":
            proxy.mountWithOptions(device: request.device!, driver: request.driver ?? "ntfs-3g", mountPoint: request.mountPoint,
                                   readOnly: request.readOnly ?? true, noBrowse: request.noBrowse ?? false,
                                   recoveryKey: request.recoveryKey, source: request.origin,
                                   opID: opID, callerPID: pid, authorization: authorization, reply: complete)
        case "unmount":
            proxy.unmountWithContext(target: (request.target ?? request.device)!, source: request.origin, opID: opID,
                                     callerPID: pid, authorization: authorization, reply: complete)
        case "unmount-all":
            proxy.unmountAllWithContext(targets: request.targets!, source: request.origin, opID: opID, callerPID: pid,
                                        authorization: authorization, reply: complete)
        case "teardown": proxy.teardown(sessionID: request.sessionId ?? request.device, authorization: authorization, reply: complete)
        case "install-cli-shim": proxy.installCLIShim(forceBackup: request.forceBackup ?? false, authorization: authorization, reply: complete)
        case "uninstall-cli-shim": proxy.uninstallCLIShim(restoreBackup: request.restoreBackup ?? false, authorization: authorization, reply: complete)
        case "stage-runtime", "bless-helper":
            proxy.stageCLI(installScriptPath: request.installScriptPath!, authorization: authorization, reply: complete)
        case "remove-dependencies": proxy.removeDependencies(authorization: authorization, reply: complete)
        case "uninstall-helper": proxy.uninstallHelper(authorization: authorization, reply: complete)
        case "exit-helper": proxy.exitHelper(authorization: authorization, reply: complete)
        default: return .invalid
        }
        return reply.wait(seconds: versionOnly || request.operation == nil ? 15 : 300)
    }

    // The runtime can print credentials, local paths or labels. Only structured fields
    // and stable error codes cross the bridge.
    nonisolated static func commandResponse(_ action: String, data: Data?, error: String?) -> Response {
        if error?.contains("not authorized") == true { return .authRequired }
        if action == "install-cli-shim" || action == "uninstall-cli-shim" {
            let result = data.flatMap { try? JSONDecoder().decode(CLIShimResult.self, from: $0) }
            if result?.ok == true && error == nil { return .success() }
            // Older helpers sometimes return only the XPC error string. Never forward free text.
            let known = ["ERR_SHIM_TARGET", "ERR_SHIM_CONFLICT", "ERR_SHIM_FOREIGN", "ERR_SHIM_IO"]
            let legacy = error?.split(whereSeparator: { !$0.isLetter && !$0.isNumber && $0 != "_" })
                .map(String.init).first(where: known.contains)
            let code = [result?.errorCode, legacy].compactMap { $0 }.first(where: known.contains) ?? "ERR_SHIM_IO"
            let kinds = ["foreign_file", "modified_shim", "symlink", "other"]
            let conflict = kinds.first { $0 == result?.conflictType }
            return .failure(code, "Could not update the command-line tool.", data: .init(conflictType: conflict))
        }
        guard error == nil, let data else { return .failure("ERR_HELPER_REJECTED", "The helper rejected the operation.") }
        if action == "exit-helper", data.isEmpty { return .success(.init(exitCode: 0)) }
        guard let result = try? JSONDecoder().decode(CommandResult.self, from: data) else { return .unavailable }
        if action == "security-status", result.exitCode == 0 {
            return .success(.init(security: SecurityStatusParser.parse(result.output) ?? .unknown))
        }
        guard result.exitCode != 0 else { return .success(.init(exitCode: 0)) }
        let code = switch (result.exitCode, action) {
        case (RealCommandRunner.timeoutExitCode, _): "ERR_TIMEOUT"
        case (_, "mount"): "ERR_MOUNT_FAILED"
        case (_, "unmount"), (_, "unmount-all"): "ERR_UNMOUNT_FAILED"
        default: "ERR_OPERATION_FAILED"
        }
        return .failure(code, "The operation failed.", data: .init(exitCode: result.exitCode))
    }
}
