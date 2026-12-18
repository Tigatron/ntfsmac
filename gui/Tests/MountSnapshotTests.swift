import Darwin
import HelperShared
import Testing
@testable import NtfsmacGUI

@MainActor
private final class MutableSnapshotProvider: MountSnapshotProviding {
    var value: MountSnapshot

    init(_ value: MountSnapshot) {
        self.value = value
    }

    func snapshot() async -> MountSnapshot { value }
}

@MainActor
private final class SuccessfulHelper: HelperMounting {
    private(set) var unmountCalls: [String] = []
    var unmountResult = CommandResult(output: "unmounted", exitCode: 0)

    func mount(
        device: String,
        driver: FsDriver,
        mountPoint: String?,
        readOnly: Bool,
        recoveryKey: String?
    ) async throws -> CommandResult {
        CommandResult(
            output: "/dev/\(device) was mounted as \(mountPoint ?? "/Volumes/\(device)")",
            exitCode: 0
        )
    }

    func unmount(target: String) async throws -> CommandResult {
        unmountCalls.append(target)
        return unmountResult
    }
}

@MainActor
private final class DelayedMountHelper: HelperMounting {
    func mount(
        device: String,
        driver: FsDriver,
        mountPoint: String?,
        readOnly: Bool,
        recoveryKey: String?
    ) async throws -> CommandResult {
        try await Task.sleep(for: .milliseconds(150))
        return CommandResult(output: "mount failed after delay", exitCode: 1)
    }

    func unmount(target: String) async throws -> CommandResult {
        CommandResult(output: "unused", exitCode: 0)
    }
}

private struct AlwaysReadWrite: MountReadOnlyChecking {
    func isAnyNfsMountReadOnly() async -> Bool { false }
}

private struct SnapshotCommandRunner: PrivilegedCommandRunning {
    let status: CommandResult
    let mount: CommandResult

    func run(_ executablePath: String, _ arguments: [String]) -> CommandResult {
        executablePath == "/test/anylinuxfs" ? status : mount
    }

    func runPipingStdin(
        _ input: String,
        to executablePath: String,
        _ arguments: [String]
    ) -> CommandResult {
        CommandResult(output: "unused", exitCode: 1)
    }
}

@Test func parsesAnyLinuxFSStatusWithoutRetainingMountedByIdentity() {
    let output = """
    /dev/disk6s1 on /Volumes/My Drive (ntfs-3g, mounted by local-user) VM[cpus: 2, ram: 1024 MiB]
    malformed diagnostic line
    disk7s2 on /Volumes/Linux (ext4, ro, mounted by another-user) VM[cpus: 2, ram: 1024 MiB]
    """

    let mounts = AnyLinuxFSStatusParser.parse(output)

    #expect(mounts.count == 2)
    #expect(mounts[0].deviceIdentifier == "disk6s1")
    #expect(mounts[0].mountPoint == "/Volumes/My Drive")
    #expect(mounts[0].fsDriver == "ntfs-3g")
    #expect(mounts.allSatisfy { !$0.mountPoint.contains("user") })
}

@Test func parsesHostNfsMountOptionsAndDeviceHostnameSuffix() {
    let output = """
    disk6s1.local:/mnt/My\\040Drive on /Volumes/My\\040Drive (nfs, nodev, nosuid, soft, mounted by local-user)
    disk7s2-1.local:/mnt/Linux on /Volumes/Linux (nfs, nodev, read-only, soft)
    server.example:/share on /Volumes/Other (nfs, soft)
    """

    let mounts = MountTableParser.parse(output)

    #expect(mounts.count == 3)
    #expect(mounts[0].deviceIdentifier == "disk6s1")
    #expect(mounts[0].mountPoint == "/Volumes/My Drive")
    #expect(mounts[0].isReadOnly == false)
    #expect(mounts[1].deviceIdentifier == "disk7s2")
    #expect(mounts[1].isReadOnly == true)
    #expect(mounts[2].deviceIdentifier == nil)
}

@MainActor
@Test func tableOnlyNtfsmacMountIsInconsistentRatherThanAuthoritativeGreen() async {
    let runner = SnapshotCommandRunner(
        status: CommandResult(output: "", exitCode: 0),
        mount: CommandResult(
            output: "disk6s1.local:/mnt/Media on /Volumes/Media (nfs, soft)",
            exitCode: 0
        )
    )
    let provider = RealMountSnapshotProvider(
        runner: runner,
        anylinuxfsPath: "/test/anylinuxfs",
        mountPath: "/test/mount"
    )

    let snapshot = await provider.snapshot()

    #expect(snapshot.mounts.count == 1)
    #expect(snapshot.isAuthoritative == false)
    #expect(snapshot.warningCode == "MOUNT_STATE_INCONSISTENT")
}

@MainActor
@Test func authoritativeExternalUnmountClearsAStaleGuiRow() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ]))
    let appState = AppState()
    let helper = SuccessfulHelper()
    let controller = MountController(
        helper: helper,
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.mount(drive, mountPoint: "/Volumes/Media")
    #expect(appState.state == .mountedReadWrite)

    provider.value = MountSnapshot(mounts: [])
    await controller.reconcile(knownDrives: [drive])

    #expect(helper.unmountCalls == [drive.identifier])
    #expect(controller.mountedDrives.isEmpty)
    #expect(appState.state == .idle)
}

@MainActor
@Test func pollingCannotPublishIdleWhileAHelperMountIsStillRunning() async throws {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: []))
    let appState = AppState()
    let controller = MountController(
        helper: DelayedMountHelper(),
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )

    let mountTask = Task { await controller.mount(drive) }
    try await Task.sleep(for: .milliseconds(25))
    #expect(appState.state == .mounting)

    await controller.reconcile(knownDrives: [drive])
    #expect(appState.state == .mounting)

    await mountTask.value
    #expect(appState.state == .error)
    #expect(controller.errorMessage == "mount failed after delay")
}

@MainActor
@Test func finderUnmountRequiresRepeatedInconsistentProofBeforeSessionCleanup() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ]))
    let helper = SuccessfulHelper()
    let appState = AppState()
    let controller = MountController(
        helper: helper,
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.mount(drive, mountPoint: "/Volumes/Media")

    provider.value = MountSnapshot(
        mounts: [ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: nil
        )],
        isAuthoritative: false,
        warningCode: "MOUNT_STATE_INCONSISTENT"
    )

    await controller.reconcile(knownDrives: [drive])
    #expect(helper.unmountCalls.isEmpty)
    #expect(appState.state == .mountedUnknown)

    await controller.reconcile(knownDrives: [drive])
    #expect(helper.unmountCalls == [drive.identifier])
    #expect(appState.state == .mountedUnknown)

    provider.value = MountSnapshot(mounts: [])
    await controller.reconcile(knownDrives: [drive])
    #expect(controller.mountedDrives.isEmpty)
    #expect(appState.state == .idle)
}

@MainActor
@Test func failedExternalUnmountCleanupCannotFallBackToIdle() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ]))
    let helper = SuccessfulHelper()
    helper.unmountResult = CommandResult(output: "failed", exitCode: 1)
    let appState = AppState()
    let controller = MountController(
        helper: helper,
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.mount(drive, mountPoint: "/Volumes/Media")

    provider.value = MountSnapshot(mounts: [])
    await controller.reconcile(knownDrives: [drive])

    #expect(helper.unmountCalls == [drive.identifier])
    #expect(controller.mountedDrives.isEmpty)
    #expect(appState.state == .error)
    #expect(controller.errorMessage?.hasPrefix("EXTERNAL_UNMOUNT_CLEANUP_UNPROVEN") == true)
    #expect(controller.reconciliationWarning == controller.errorMessage)
}

@MainActor
@Test func cliCreatedMountAppearsWithoutAGuiMountAction() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ]))
    let appState = AppState()
    let controller = MountController(
        helper: SuccessfulHelper(),
        snapshotProvider: provider,
        appState: appState
    )

    await controller.reconcile(knownDrives: [drive])

    #expect(controller.mountedDrive == drive)
    #expect(controller.mountedMountPoint == "/Volumes/Media")
    #expect(appState.state == .mountedReadWrite)
}

@MainActor
@Test func unavailableSnapshotPreservesRowsButRemovesTheFalseGreenState() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/Media",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ]))
    let appState = AppState()
    let controller = MountController(
        helper: SuccessfulHelper(),
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.mount(drive, mountPoint: "/Volumes/Media")

    provider.value = MountSnapshot(
        mounts: [],
        isAuthoritative: false,
        warningCode: "MOUNT_STATE_SOURCE_UNAVAILABLE"
    )
    await controller.reconcile(knownDrives: [drive])

    #expect(controller.mountedDrive == drive)
    #expect(controller.mountedDrives.first?.isVerified == false)
    #expect(appState.state == .mountedUnknown)
    #expect(controller.reconciliationWarning?.hasPrefix("MOUNT_STATE_SOURCE_UNAVAILABLE") == true)
}

@MainActor
@Test func unavailableSnapshotDoesNotWarnWhenThereIsNoMountClaimToVerify() async {
    let provider = MutableSnapshotProvider(MountSnapshot(
        mounts: [],
        isAuthoritative: false,
        warningCode: "MOUNT_STATE_SOURCE_UNAVAILABLE"
    ))
    let appState = AppState()
    let controller = MountController(
        helper: SuccessfulHelper(),
        snapshotProvider: provider,
        appState: appState
    )

    await controller.reconcile(knownDrives: [])

    #expect(controller.mountedDrives.isEmpty)
    #expect(controller.reconciliationWarning == nil)
    #expect(appState.state == .idle)
}

@MainActor
@Test func oneDisappearingMountDoesNotEraseTheSurvivingMount() async {
    let first = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let second = Drive(identifier: "disk7s2", fsType: "ext4", label: "Linux", size: "32 GB")
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [
        ObservedMount(deviceIdentifier: first.identifier, mountPoint: "/Volumes/Media", fsDriver: "ntfs-3g", isReadOnly: false),
        ObservedMount(deviceIdentifier: second.identifier, mountPoint: "/Volumes/Linux", fsDriver: "ext4", isReadOnly: false),
    ]))
    let appState = AppState()
    let controller = MountController(
        helper: SuccessfulHelper(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.reconcile(knownDrives: [first, second])

    provider.value = MountSnapshot(mounts: [
        ObservedMount(deviceIdentifier: second.identifier, mountPoint: "/Volumes/Linux", fsDriver: "ext4", isReadOnly: false),
    ])
    await controller.reconcile(knownDrives: [first, second])

    #expect(controller.mountedDriveIDs == Set([second.identifier]))
    #expect(appState.state == .mountedReadWrite)
}

@MainActor
@Test func successfulUnmountResponseCannotHideAStillObservedMount() async {
    let drive = Drive(identifier: "disk6s1", fsType: "ntfs", label: "Media", size: "120 GB")
    let observed = ObservedMount(
        deviceIdentifier: drive.identifier,
        mountPoint: "/Volumes/Media",
        fsDriver: "ntfs-3g",
        isReadOnly: false
    )
    let provider = MutableSnapshotProvider(MountSnapshot(mounts: [observed]))
    let helper = SuccessfulHelper()
    let appState = AppState()
    let controller = MountController(
        helper: helper,
        readOnlyChecker: AlwaysReadWrite(),
        snapshotProvider: provider,
        appState: appState
    )
    await controller.mount(drive, mountPoint: "/Volumes/Media")

    await controller.unmount(driveID: drive.identifier)

    #expect(helper.unmountCalls == [drive.identifier])
    #expect(controller.mountedDrive == drive)
    #expect(appState.state == .mountedUnknown)
    #expect(controller.reconciliationWarning?.hasPrefix("UNMOUNT_NOT_OBSERVED") == true)
}

@MainActor
@Test func nativeMountTableReaderReadsWithoutThrowing() {
    let entries = NativeMountTableReader.readNFS()
    #expect(entries.allSatisfy { $0.deviceIdentifier == nil || validateDevice($0.deviceIdentifier!) })
}


@MainActor
@Test func unicodeSnapshotPairsLocalPathWithASCIINFSExport() async {
    let path = "/Volumes/相片 (舊)/家人 資料%20📷"
    let runner = SnapshotCommandRunner(
        status: CommandResult(
            output: "/dev/disk8 on \(path) (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
            exitCode: 0
        ),
        mount: CommandResult(
            output: #"disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片\040(舊)/家人\040資料%20📷 (nfs, read-only, soft)"#,
            exitCode: 0
        )
    )
    let provider = RealMountSnapshotProvider(
        runner: runner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    )
    let snapshot = await provider.snapshot()
    #expect(snapshot.isAuthoritative)
    #expect(snapshot.mounts.count == 1)
    #expect(snapshot.mounts.first?.deviceIdentifier == "disk8")
    #expect(snapshot.mounts.first?.mountPoint == path)
    #expect(snapshot.mounts.first?.isReadOnly == true)
}

@Test func unicodeStatusPreservesLiteralEscapes() {
    let path = #"/Volumes/旧盘\040备份%20"#
    let status = "/dev/disk8 on \(path) (ntfs3, mounted by test) VM[cpus: 2, ram: 512 MiB]"
    #expect(AnyLinuxFSStatusParser.parse(status).first?.mountPoint == path)
}

@Test func mountTableParserRejectsNonNFSLineWithEmbeddedNFSOptionsText() {
    let output = "disk8.local:/mnt/ntfsmac-disk8 on /Volumes/备份 (nfs, fake) (apfs, local)"
    #expect(MountTableParser.parse(output).isEmpty)
}

@MainActor
@Test func unicodeSnapshotRejectsNFCvsNFDMismatchAndStackedMountPoints() async {
    let nfcPath = "/Volumes/caf\u{00E9}"
    let nfdPath = "/Volumes/cafe\u{0301}"
    #expect(nfcPath == nfdPath)
    #expect(!nfcPath.utf8.elementsEqual(nfdPath.utf8))

    let normRunner = SnapshotCommandRunner(
        status: CommandResult(
            output: "/dev/disk8 on \(nfcPath) (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
            exitCode: 0
        ),
        mount: CommandResult(
            output: "disk8.local:/mnt/ntfsmac-disk8 on \(nfdPath) (nfs, read-only, soft)",
            exitCode: 0
        )
    )
    let normProvider = RealMountSnapshotProvider(
        runner: normRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    )
    let normSnapshot = await normProvider.snapshot()
    #expect(!normSnapshot.isAuthoritative)
    #expect(normSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS")
    #expect(normSnapshot.mounts.first?.isReadOnly == nil)
    #expect(normSnapshot.mounts.first?.isAmbiguous == true)

    let stackedRunner = SnapshotCommandRunner(
        status: CommandResult(
            output: "/dev/disk8 on /Volumes/相片 备份 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
            exitCode: 0
        ),
        mount: CommandResult(
            output: """
            disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片 备份 (nfs, soft)
            nas.invalid:/share on /Volumes/相片 备份 (nfs, read-only, soft)
            """,
            exitCode: 0
        )
    )
    let stackedProvider = RealMountSnapshotProvider(
        runner: stackedRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    )
    let stackedSnapshot = await stackedProvider.snapshot()
    #expect(!stackedSnapshot.isAuthoritative)
    #expect(stackedSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS")
    #expect(stackedSnapshot.mounts.first?.isReadOnly == nil)
    #expect(stackedSnapshot.mounts.first?.isAmbiguous == true)
}

@MainActor
@Test func unicodeSnapshotEnforcesGlobalOneToOneDeviceAndPathUniqueness() async {
    // Two distinct devices claiming the same mount point must not be authoritative.
    let sharedPathRunner = SnapshotCommandRunner(
        status: CommandResult(
            output: """
            /dev/disk8 on /Volumes/相片 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
            /dev/disk9 on /Volumes/相片 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
            """,
            exitCode: 0
        ),
        mount: CommandResult(
            output: """
            disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片 (nfs, soft)
            disk9.local:/mnt/ntfsmac-disk9 on /Volumes/相片 (nfs, soft)
            """,
            exitCode: 0
        )
    )
    let sharedSnapshot = await RealMountSnapshotProvider(
        runner: sharedPathRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    ).snapshot()
    #expect(!sharedSnapshot.isAuthoritative)
    #expect(sharedSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS")
    #expect(sharedSnapshot.mounts.count == 2)
    #expect(sharedSnapshot.mounts.allSatisfy { $0.isAmbiguous && $0.isReadOnly == nil })

    // One device reported twice (distinct or duplicate status lines) collapses to one
    // ambiguous row so downstream Dictionary(uniqueKeysWithValues:) callers stay safe.
    for statusOutput in [
        """
        /dev/disk8 on /Volumes/相片一 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
        /dev/disk8 on /Volumes/相片二 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
        """,
        """
        /dev/disk8 on /Volumes/相片一 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
        /dev/disk8 on /Volumes/相片一 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]
        """,
    ] {
        let dupRunner = SnapshotCommandRunner(
            status: CommandResult(output: statusOutput, exitCode: 0),
            mount: CommandResult(
                output: """
                disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片一 (nfs, soft)
                disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片二 (nfs, soft)
                """,
                exitCode: 0
            )
        )
        let dupSnapshot = await RealMountSnapshotProvider(
            runner: dupRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
        ).snapshot()
        #expect(!dupSnapshot.isAuthoritative)
        #expect(dupSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS")
        #expect(dupSnapshot.mounts.count == 1)
        #expect(dupSnapshot.mounts[0].deviceIdentifier == "disk8")
        #expect(dupSnapshot.mounts[0].isAmbiguous)
        #expect(dupSnapshot.mounts[0].isReadOnly == nil)
    }
}

@MainActor
@Test func repeatedReconcileOnPathConflictNeverTriggersExternalUnmount() async {
    let drive = Drive(identifier: "disk8", fsType: "ntfs", label: "相片 备份", size: "120 GB")
    let healthy = MountSnapshot(mounts: [
        ObservedMount(
            deviceIdentifier: drive.identifier,
            mountPoint: "/Volumes/相片 备份",
            fsDriver: "ntfs-3g",
            isReadOnly: false
        ),
    ])

    for conflictRunner in [
        // Stacked NAS at the same Unicode path
        SnapshotCommandRunner(
            status: CommandResult(
                output: "/dev/disk8 on /Volumes/相片 备份 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
                exitCode: 0
            ),
            mount: CommandResult(
                output: """
                disk8.local:/mnt/ntfsmac-disk8 on /Volumes/相片 备份 (nfs, soft)
                nas.invalid:/share on /Volumes/相片 备份 (nfs, read-only, soft)
                """,
                exitCode: 0
            )
        ),
        // NFC vs NFD mismatch for the same device
        SnapshotCommandRunner(
            status: CommandResult(
                output: "/dev/disk8 on /Volumes/caf\u{00E9} (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
                exitCode: 0
            ),
            mount: CommandResult(
                output: "disk8.local:/mnt/ntfsmac-disk8 on /Volumes/cafe\u{0301} (nfs, soft)",
                exitCode: 0
            )
        ),
        // Raw vmnet IP fallback with NFC vs NFD mismatch (M1 regression guard)
        SnapshotCommandRunner(
            status: CommandResult(
                output: "/dev/disk8 on /Volumes/caf\u{00E9} (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
                exitCode: 0
            ),
            mount: CommandResult(
                output: "172.27.1.2:/mnt/ntfsmac-disk8 on /Volumes/cafe\u{0301} (nfs, soft)",
                exitCode: 0
            )
        ),
        // Third-party NAS alone at the same path must never look authoritative or trigger unmount
        SnapshotCommandRunner(
            status: CommandResult(
                output: "/dev/disk8 on /Volumes/相片 备份 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
                exitCode: 0
            ),
            mount: CommandResult(
                output: "nas.example:/project on /Volumes/相片 备份 (nfs, read-only, soft)",
                exitCode: 0
            )
        ),
    ] {
        let provider = MutableSnapshotProvider(healthy)
        let helper = SuccessfulHelper()
        let appState = AppState()
        let controller = MountController(
            helper: helper,
            readOnlyChecker: AlwaysReadWrite(),
            snapshotProvider: provider,
            appState: appState
        )
        await controller.mount(drive, mountPoint: "/Volumes/相片 备份")
        #expect(appState.state == .mountedReadWrite)

        let conflictSnapshot = await RealMountSnapshotProvider(
            runner: conflictRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
        ).snapshot()
        provider.value = conflictSnapshot

        for _ in 0..<3 {
            await controller.reconcile(knownDrives: [drive])
            #expect(helper.unmountCalls.isEmpty)
            #expect(appState.state == .mountedUnknown)
            #expect(controller.mountedDrives.first?.isVerified == false)
            #expect(controller.reconciliationWarning?.hasPrefix("MOUNT_STATE_AMBIGUOUS") == true)
        }
    }
}

@MainActor
@Test func vmnetFallbackPairsOnExactBytesWhileThirdPartyNASIsRejectedAndUnrelatedNASIgnored() async {
    let path = "/Volumes/相片 备份"
    // Exact raw UTF-8 match with audited vmnet IP fallback pairs authoritatively.
    let vmnetRunner = SnapshotCommandRunner(
        status: CommandResult(
            output: "/dev/disk8 on \(path) (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
            exitCode: 0
        ),
        mount: CommandResult(
            output: """
            172.27.1.2:/mnt/ntfsmac-disk8 on \(path) (nfs, soft)
            nas.example:/share on /Volumes/Office Share (nfs, read-only, soft)
            """,
            exitCode: 0
        )
    )
    let vmnetSnapshot = await RealMountSnapshotProvider(
        runner: vmnetRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    ).snapshot()
    #expect(vmnetSnapshot.isAuthoritative)
    #expect(vmnetSnapshot.warningCode == nil)
    #expect(vmnetSnapshot.mounts.count == 1)
    #expect(vmnetSnapshot.mounts[0].isReadOnly == false)

    // A third-party NAS sharing the same path without an ntfsmac mount must fail closed.
    let nasRunner = SnapshotCommandRunner(
        status: CommandResult(
            output: "/dev/disk8 on \(path) (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
            exitCode: 0
        ),
        mount: CommandResult(
            output: "nas.example:/project on \(path) (nfs, read-only, soft)",
            exitCode: 0
        )
    )
    let nasSnapshot = await RealMountSnapshotProvider(
        runner: nasRunner, anylinuxfsPath: "/test/anylinuxfs", mountPath: "/test/mount"
    ).snapshot()
    #expect(!nasSnapshot.isAuthoritative)
    #expect(nasSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS")
    #expect(nasSnapshot.mounts.count == 1)
    #expect(nasSnapshot.mounts[0].isReadOnly == nil)
    #expect(nasSnapshot.mounts[0].isAmbiguous == true)
}

@MainActor
@Test func nativeMountTableFailureIsReportedUnavailableEvenWhenStatusIsEmpty() async {
    for statusOutput in [
        "",
        "/dev/disk8 on /Volumes/相片 备份 (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]",
    ] {
        let statusRunner = SnapshotCommandRunner(
            status: CommandResult(output: statusOutput, exitCode: 0),
            mount: CommandResult(output: "", exitCode: 0)
        )
        let provider = RealMountSnapshotProvider(
            statusRunner: statusRunner,
            anylinuxfsPath: "/test/anylinuxfs",
            nativeReader: { .failure(.getmntinfoFailed(EIO)) }
        )
        let snapshot = await provider.snapshot()
        #expect(!snapshot.isAuthoritative)
        #expect(snapshot.warningCode == "MOUNT_STATE_SOURCE_UNAVAILABLE")
    }

    // Genuine empty NFS mount table + empty status remains authoritative idle.
    let idleProvider = RealMountSnapshotProvider(
        statusRunner: SnapshotCommandRunner(
            status: CommandResult(output: "", exitCode: 0),
            mount: CommandResult(output: "", exitCode: 0)
        ),
        anylinuxfsPath: "/test/anylinuxfs",
        nativeReader: { .success([]) }
    )
    let idleSnapshot = await idleProvider.snapshot()
    #expect(idleSnapshot.isAuthoritative)
    #expect(idleSnapshot.warningCode == nil)
    #expect(idleSnapshot.mounts.isEmpty)
}

@MainActor
@Test func vmnetFallbackRejectsNonMntExportsWrongExportDeviceAndMalformedLocalSources() async {
    let path = "/Volumes/相片 备份"
    let statusOutput = "/dev/disk8 on \(path) (ntfs-3g, mounted by test) VM[cpus: 1, ram: 512 MiB]"

    // Corporate 172.16/12 non-/mnt export, wrong ntfsmac-<other> alias, and malformed `.local`
    // sources must NEVER pair authoritatively with disk8.
    for badSource in [
        "172.20.0.42:/Office",
        "172.23.0.2:/mnt/",
        "172.23.0.2:/mnt/..",
        "172.23.0.2:/mnt/ntfsmac-disk9",
        "172.23.0.2:/mnt/NTFSMAC-DISK9",
        "172.23.0.2:/mnt/NtFsMaC-Disk9",
        "172.23.0.2:/mnt/ntfsmac-disk9S2",
        "172.27.01.2:/mnt/Test",
        "172.27.300.1:/mnt/Test",
        "disk8.local:/share",
        "disk8.local:/mnt/",
        "disk8.local:/mnt/..",
        "disk8.local:/mnt/ntfsmac-disk9",
        "disk8.local:/mnt/NTFSMAC-disk9",
        "disk8.local:/mnt/NTFSMAC-DISK9",
        "disk8.local:/mnt/NtFsMaC-Disk9",
        "disk8.local:/mnt/ntfsmac-disk9S2",
        "DISK8.local:/mnt/NtFsMaC-Disk9",
        "disk9.local:share",
        "disk9.local:2000:/mnt/Test",
    ] {
        let isRawWrongAlias = badSource.hasPrefix("172.23.0.2:/mnt/ntfsmac-")
            || badSource.hasPrefix("172.23.0.2:/mnt/NTFSMAC-")
            || badSource.hasPrefix("172.23.0.2:/mnt/NtFsMaC-")
        if isRawWrongAlias {
            if case .vmnetFallback(let exportDev) = MountTableParser.sourceKind(from: badSource) {
                #expect(exportDev != nil && exportDev != "disk8", "expected mismatched export device for \(badSource)")
            } else {
                Issue.record("expected vmnetFallback with mismatched exportDevice for \(badSource)")
            }
        } else {
            #expect(
                MountTableParser.sourceKind(from: badSource) == .thirdParty,
                "expected thirdParty classification for \(badSource)"
            )
        }
        // Verify both native mount reader path and text-parsed mount(8) path reject badSource.
        let nativeProvider = RealMountSnapshotProvider(
            statusRunner: SnapshotCommandRunner(
                status: CommandResult(output: statusOutput, exitCode: 0),
                mount: CommandResult(output: "", exitCode: 0)
            ),
            anylinuxfsPath: "/test/anylinuxfs",
            nativeReader: {
                .success([
                    NFSMountTableEntry(
                        source: badSource,
                        mountPoint: path,
                        isReadOnly: false,
                        deviceIdentifier: MountTableParser.deviceIdentifier(from: badSource)
                    ),
                ])
            }
        )
        let nativeSnapshot = await nativeProvider.snapshot()
        #expect(!nativeSnapshot.isAuthoritative, "expected native rejection for \(badSource)")
        #expect(nativeSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS", "expected native ambiguity for \(badSource)")
        #expect(nativeSnapshot.mounts.count == 1)
        #expect(nativeSnapshot.mounts[0].isAmbiguous == true)
        #expect(nativeSnapshot.mounts[0].isReadOnly == nil)

        let textProvider = RealMountSnapshotProvider(
            runner: SnapshotCommandRunner(
                status: CommandResult(output: statusOutput, exitCode: 0),
                mount: CommandResult(output: "\(badSource) on \(path) (nfs, nodev, nosuid)", exitCode: 0)
            ),
            anylinuxfsPath: "/test/anylinuxfs"
        )
        let textSnapshot = await textProvider.snapshot()
        #expect(!textSnapshot.isAuthoritative, "expected text-parse rejection for \(badSource)")
        #expect(textSnapshot.warningCode == "MOUNT_STATE_AMBIGUOUS", "expected text-parse ambiguity for \(badSource)")
        #expect(textSnapshot.mounts.count == 1)
        #expect(textSnapshot.mounts[0].isAmbiguous == true)
        #expect(textSnapshot.mounts[0].isReadOnly == nil)
    }

    // An unrelated corporate 172.16/12 NAS mounted at another path (/Volumes/Office) is classified
    // as third-party and does not degrade a valid ntfsmac mount.
    let coexistProvider = RealMountSnapshotProvider(
        statusRunner: SnapshotCommandRunner(
            status: CommandResult(output: statusOutput, exitCode: 0),
            mount: CommandResult(output: "", exitCode: 0)
        ),
        anylinuxfsPath: "/test/anylinuxfs",
        nativeReader: {
            .success([
                NFSMountTableEntry(
                    source: "disk8.local:/mnt/ntfsmac-disk8",
                    mountPoint: path,
                    isReadOnly: false,
                    deviceIdentifier: "disk8"
                ),
                NFSMountTableEntry(
                    source: "172.20.0.42:/Office",
                    mountPoint: "/Volumes/Office",
                    isReadOnly: true,
                    deviceIdentifier: nil
                ),
            ])
        }
    )
    let coexistSnapshot = await coexistProvider.snapshot()
    #expect(coexistSnapshot.isAuthoritative)
    #expect(coexistSnapshot.warningCode == nil)
    #expect(coexistSnapshot.mounts.count == 1)
    #expect(coexistSnapshot.mounts[0].deviceIdentifier == "disk8")
}
