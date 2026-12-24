// swift-tools-version:6.0
import Foundation
import PackageDescription

// `#filePath` gives this manifest's own absolute path regardless of the CWD `swift build` is
// invoked from (build/package-app.sh, CI, or Xcode) — resolving helper/Info.plist and
// helper/launchd.plist relative to that is the only path-independent way to feed them to the
// linker below.
let packageDir = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
let helperInfoPlistPath = packageDir.appendingPathComponent("helper/Info.plist").path
let helperLaunchdPlistPath = packageDir.appendingPathComponent("helper/launchd.plist").path

let package = Package(
    name: "ntfsgo",
    platforms: [.macOS(.v13)],
    products: [
        .library(name: "HelperShared", targets: ["HelperShared"]),
        .executable(name: "ntfsgo-helper", targets: ["ntfsgo-helper"]),
        .library(name: "XPCBridgeCore", targets: ["XPCBridgeCore"]),
        .executable(name: "ntfsgo-xpc", targets: ["ntfsgo-xpc"]),
    ],
    targets: [
        .target(
            name: "HelperShared",
            path: "helper",
            exclude: ["main.swift", "Info.plist", "launchd.plist", "Tests"],
            sources: ["HelperProtocol.swift", "GeneratedCLIManifest.swift", "SecurityStatus.swift", "OperationAuthorization.swift", "IdleExit.swift", "OpsState.swift", "CLIShim.swift", "SecureFiles.swift"]
        ),
        .executableTarget(
            name: "ntfsgo-helper",
            dependencies: ["HelperShared"],
            path: "helper",
            exclude: ["HelperProtocol.swift", "GeneratedCLIManifest.swift", "SecurityStatus.swift", "OperationAuthorization.swift", "IdleExit.swift", "OpsState.swift", "CLIShim.swift", "SecureFiles.swift", "Info.plist", "launchd.plist", "Tests"],
            sources: ["main.swift"],
            // SMJobBless reads a raw (non-.app-bundled) helper tool's identity straight out of
            // its Mach-O sections, not from a plist file sitting next to it on disk — these two
            // sectcreate flags are what make helper/Info.plist's SMAuthorizedClients and
            // helper/launchd.plist's Label/MachServices actually reachable once this binary is
            // copied into NTFSGo.app/Contents/Library/LaunchServices/ (build/package-app.sh).
            linkerSettings: [
                .unsafeFlags([
                    "-Xlinker", "-sectcreate",
                    "-Xlinker", "__TEXT",
                    "-Xlinker", "__info_plist",
                    "-Xlinker", helperInfoPlistPath,
                    "-Xlinker", "-sectcreate",
                    "-Xlinker", "__TEXT",
                    "-Xlinker", "__launchd_plist",
                    "-Xlinker", helperLaunchdPlistPath,
                ])
            ]
        ),
        .testTarget(
            name: "HelperTests",
            dependencies: ["HelperShared"],
            path: "helper/Tests"
        ),
        .target(
            name: "XPCBridgeCore", dependencies: ["HelperShared"],
            path: "xpc", exclude: ["App", "Tests", "Info.plist"]
        ),
        .executableTarget(
            name: "ntfsgo-xpc", dependencies: ["HelperShared", "XPCBridgeCore"], path: "xpc/App",
            // SMJobBless can inspect the individually signed secondary executable.
            linkerSettings: [.unsafeFlags([
                "-Xlinker", "-sectcreate", "-Xlinker", "__TEXT", "-Xlinker", "__info_plist",
                "-Xlinker", packageDir.appendingPathComponent("xpc/Info.plist").path,
            ])]
        ),
        .testTarget(
            name: "XPCBridgeTests", dependencies: ["XPCBridgeCore", "HelperShared"], path: "xpc/Tests"
        ),
    ]
)
