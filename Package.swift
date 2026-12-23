// swift-tools-version:6.0
import Foundation
import PackageDescription

// The transitional SwiftUI client and the one-shot bridge share the helper contract.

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
        .library(name: "NtfsmacGUI", targets: ["NtfsmacGUI"]),
        .executable(name: "ntfsgo-gui", targets: ["ntfsgo-gui"]),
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
        .target(
            name: "NtfsmacGUI",
            dependencies: ["HelperShared"],
            path: "gui",
            exclude: ["App", "Resources", "Info.plist", "Tests"],
            sources: [
                "Helper/HelperClient.swift", "Helper/OperationAuthorizer.swift", "Status/StatusIcon.swift", "State/AppState.swift",
                "State/SingleInstanceGuard.swift", "State/PopoverNavigation.swift",
                "Drives/DriveScanner.swift", "Drives/DiskEventMonitor.swift", "Views/DriveRow.swift", "Actions/MountSnapshot.swift",
                "Actions/MountController.swift",
                "Drives/ThroughputMonitor.swift", "Views/SpeedBar.swift",
                "Actions/RemountController.swift", "Views/DirtyBanner.swift",
                "Actions/FinderOpener.swift", "Views/SecurityIndicators.swift",
                "Actions/PreferencesOpener.swift", "Actions/CLIAutoStager.swift",
                "Actions/DiagnoseRunner.swift", "Actions/DeveloperDiagnoseExport.swift", "Views/DiagnosePanel.swift",
                "FirstRun/HelperInstaller.swift", "Views/FirstRunView.swift",
                "FirstRun/HelperUninstaller.swift", "FirstRun/CLIInstallChecker.swift", "Views/CLIMissingView.swift",
                "Preferences/ProductVersion.swift", "Preferences/Settings.swift", "Preferences/PreferencesView.swift",
                "Style/Colors.swift", "Style/GlassTheme.swift", "Style/Icons.swift", "Style/PillButtons.swift",
                "Style/TooltipCopy.swift",
                "Views/PopoverContentView.swift",
                "Shell/MenuBarPanel.swift",
                "Update/ReleaseUpdateInfo.swift",
                "Update/ReleaseCheckService.swift",
                "Update/UpdateDownloadService.swift",
                "Update/UpdateSignatureVerifier.swift",
                "Update/UpdateExtractionService.swift",
                "Update/AppRelaunchService.swift",
                "Update/AppUpdateController.swift",
            ]
        ),
        .executableTarget(
            name: "ntfsgo-gui",
            dependencies: ["NtfsmacGUI"],
            path: "gui",
            exclude: [
                "Helper", "Status", "State", "Drives", "Views", "Actions", "FirstRun", "Preferences",
                "Style", "Shell", "Resources", "Info.plist", "Tests", "Update",
            ],
            sources: ["App/NtfsmacApp.swift", "App/DemoScaffold.swift"]
        ),
        .testTarget(
            name: "NtfsmacGUITests",
            dependencies: ["NtfsmacGUI", "HelperShared"],
            path: "gui/Tests"
        ),
    ]
)
