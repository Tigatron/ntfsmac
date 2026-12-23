import Darwin
import Foundation
import XPCBridgeCore

// One request per process. Refuse arguments, including attempts to supply credentials.
var input = Data()
if CommandLine.arguments.count == 1 {
    do {
        while input.count <= Bridge.inputLimit,
              let bytes = try FileHandle.standardInput.read(upToCount: Bridge.inputLimit + 1 - input.count),
              !bytes.isEmpty {
            input.append(bytes)
        }
    } catch { input.removeAll() }
}
let result = Bridge.run(input)
FileHandle.standardOutput.write(result.json + Data([10]))
exit(result.ok ? 0 : 1)
