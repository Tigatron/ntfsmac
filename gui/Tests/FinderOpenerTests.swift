import Foundation
import Testing
@testable import NtfsmacGUI
import HelperShared

// GUI-PLAN.md "Popover — mounted": Open in Finder reveals the mount point, enabled only when
// mounted. Acceptance: assert the workspace call target + disabled-when-idle.

private let sampleDrive = Drive(identifier: "disk4s2", fsType: "ntfs", label: "My Drive", size: "500.0 GB")

private final class FakeWorkspace: WorkspaceOpening {
    private(set) var openedPaths: [String] = []
    
    func openPathInFinder(_ path: String) -> Bool {
        openedPaths.append(path)
        return true
    }
}

private final class FakeRunner: PrivilegedCommandRunning {
    var output = ""
    var exitCode: Int32 = 0
    private(set) var calls: [(String, [String])] = []

    func run(_ executablePath: String, _ arguments: [String]) -> CommandResult {
        calls.append((executablePath, arguments))
        return CommandResult(output: output, exitCode: exitCode)
    }

    func runPipingStdin(_ input: String, to executablePath: String, _ arguments: [String]) -> CommandResult {
        CommandResult(output: "", exitCode: 0)
    }
}

@MainActor
@Test func opensMountPointDerivedFromDriveLabelWhenMountedReadWrite() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    opener.open(sampleDrive, state: .mountedReadWrite)

    #expect(fake.openedPaths == ["/Volumes/My Drive"])
}

@MainActor
@Test func opensMountPointWhenMountedReadOnlyDirty() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    opener.open(sampleDrive, state: .mountedReadOnlyDirty)

    #expect(fake.openedPaths.count == 1)
}

@MainActor
@Test func usesRealMountPointWhenProvidedInsteadOfGuessing() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    opener.open(sampleDrive, state: .mountedReadWrite, mountPoint: "/Volumes/CustomFolder")

    #expect(fake.openedPaths == ["/Volumes/CustomFolder"])
    #expect(runner.calls.isEmpty) // Shouldn't query status if mountPoint is provided
}

@MainActor
@Test func resolvesMountPointDynamicallyFromStatusWhenNull() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    runner.output = "/dev/disk4s2 on /Volumes/DynamicMedia (ntfs-3g, soft)\n/dev/disk5s1 on /Volumes/OtherDrive (exfat)\n"
    let opener = FinderOpener(workspace: fake, runner: runner)

    opener.open(sampleDrive, state: .mountedReadWrite)

    #expect(fake.openedPaths == ["/Volumes/DynamicMedia"])
    #expect(runner.calls.count == 1)
    #expect(runner.calls[0].1 == ["status"])
}

@MainActor
@Test func resolvesMountPointFallbackWhenStatusQueryFails() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    runner.exitCode = 1
    let opener = FinderOpener(workspace: fake, runner: runner)

    opener.open(sampleDrive, state: .mountedReadWrite)

    #expect(fake.openedPaths == ["/Volumes/My Drive"])
}

@MainActor
@Test func isEnabledForDeliberateReadOnlyMount() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    #expect(opener.isEnabled(for: .mountedReadOnly))
    opener.open(sampleDrive, state: .mountedReadOnly)

    #expect(fake.openedPaths.count == 1)
}

@MainActor
@Test func fallsBackToIdentifierWhenLabelIsEmpty() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)
    let unlabeled = Drive(identifier: "disk5s1", fsType: "exfat", label: "", size: "1.0 GB")

    opener.open(unlabeled, state: .mountedReadWrite)

    #expect(fake.openedPaths == ["/Volumes/disk5s1"])
}

@MainActor
@Test func disabledWhenIdle() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    #expect(!opener.isEnabled(for: .idle))
    opener.open(sampleDrive, state: .idle)

    #expect(fake.openedPaths.isEmpty)
}

@MainActor
@Test func disabledWhileMountingOrError() {
    let fake = FakeWorkspace()
    let runner = FakeRunner()
    let opener = FinderOpener(workspace: fake, runner: runner)

    #expect(!opener.isEnabled(for: .mounting))
    #expect(!opener.isEnabled(for: .error))
    opener.open(sampleDrive, state: .mounting)
    opener.open(sampleDrive, state: .error)

    #expect(fake.openedPaths.isEmpty)
}

@MainActor
@Test func unicodeFinderOpensTheWholeMountPointIncludingParentheses() {
    let path = "/Volumes/照片 (春季)/歸檔 100% 📷%20"
    let workspace = FakeWorkspace()
    let runner = FakeRunner()
    runner.output = """
    /dev/disk4s20 on /Volumes/别处 (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
    /dev/disk4s2 on \(path) (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
    """
    let opener = FinderOpener(workspace: workspace, runner: runner)
    opener.open(sampleDrive, state: .mountedReadOnly)
    #expect(workspace.openedPaths == [path])
}

@Test func unicodeVolumeLabelFallbackCannotTraverseOutsideVolumes() {
    for label in [
        "", ".", "..", "-.", "-..", "/..", "../照片", "/用户/资料", "资料\\子目录", "照片:旧",
        "照片\n盘", "照片\u{0000}盘", "照片\u{001F}盘", "照片\u{007F}盘", "照片\u{0085}盘",
    ] {
        let drive = Drive(identifier: "disk8", fsType: "ntfs", label: label, size: "64 MB")
        #expect(FinderOpener.mountPoint(for: drive) == "/Volumes/disk8")
    }
    // Preserve ordinary Unicode, combining marks, and ZWJ emoji (U+200D is Unicode Cf, not Cc).
    for label in ["相片 100% 📷%20", "相片👩\u{200D}💻", "cafe\u{0301}", "繁體简體 備份"] {
        let drive = Drive(identifier: "disk8", fsType: "ntfs", label: label, size: "64 MB")
        #expect(FinderOpener.mountPoint(for: drive) == "/Volumes/\(label)")
    }
}

@MainActor
@Test func unicodeFinderRefusesToOpenOnConflictingStatusEntries() {
    for ambiguousOutput in [
        """
        /dev/disk4s2 on /Volumes/相片 (春季) (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        /dev/disk4s2 on /Volumes/别处 (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        """,
        """
        /dev/disk4s2 on /Volumes/相片 (春季) (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        /dev/disk4s2 on /Volumes/旧格式 (ntfs-3g, soft)
        """,
        // Two distinct devices claiming the exact same mount path.
        """
        /dev/disk4s2 on /Volumes/相片 (春季) (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        /dev/disk5s1 on /Volumes/相片 (春季) (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        """,
        // Two distinct devices claiming canonically equivalent NFC vs NFD paths.
        """
        /dev/disk4s2 on /Volumes/caf\u{00E9} (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]
        /dev/disk5s1 on /Volumes/cafe\u{0301} (ntfs-3g, soft)
        """,
    ] {
        let workspace = FakeWorkspace()
        let runner = FakeRunner()
        runner.output = ambiguousOutput
        let opener = FinderOpener(workspace: workspace, runner: runner)
        opener.open(sampleDrive, state: .mountedReadWrite)
        #expect(workspace.openedPaths.isEmpty)
    }

    // Absent status still falls back to the validated single-component heuristic.
    let workspace = FakeWorkspace()
    let runner = FakeRunner()
    runner.output = ""
    let opener = FinderOpener(workspace: workspace, runner: runner)
    opener.open(sampleDrive, state: .mountedReadWrite)
    #expect(workspace.openedPaths == [FinderOpener.mountPoint(for: sampleDrive)])

    // Target device absent from status while another device occupies the fallback path
    // (exact or NFC/NFD canonically equivalent) must fail closed instead of opening the wrong drive.
    let cafeDrive = Drive(identifier: "disk4s2", fsType: "ntfs", label: "caf\u{00E9}", size: "64 MB")
    for occupiedOutput in [
        "/dev/disk5s1 on /Volumes/caf\u{00E9} (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]",
        "/dev/disk5s1 on /Volumes/cafe\u{0301} (ntfs-3g, soft) VM[cpus: 1, ram: 512 MiB]",
    ] {
        let blockedWorkspace = FakeWorkspace()
        let blockedRunner = FakeRunner()
        blockedRunner.output = occupiedOutput
        let blockedOpener = FinderOpener(workspace: blockedWorkspace, runner: blockedRunner)
        blockedOpener.open(cafeDrive, state: .mountedReadWrite)
        #expect(blockedWorkspace.openedPaths.isEmpty)
    }
}
