import Foundation
import HelperShared

/// Helper installation and runtime staging are separate. Check the fixed root-owned
/// runtime so a missing dispatcher or backend triggers the setup retry UI.
@MainActor
public final class CLIInstallChecker: ObservableObject {
    @Published public private(set) var isInstalled = false

    private let candidatePaths: [String]
    private let anylinuxfsPaths: [String]
    private let fileManager: FileManager

    /// Checks the app's own runtime tree (`installPrefix`), never a separately installed CLI —
    /// same candidate list `HelperService` resolves against, so the GUI's "CLI not installed" gate agrees with what the privileged helper
    /// can actually reach.
    ///
    /// `anylinuxfsPaths`: the dispatcher script (`ntfsgo`) alone is not sufficient — mount
    /// needs the `anylinuxfs` binary to actually do anything. Without this check the UI showed
    /// the Mount button even when `anylinuxfs` was missing (e.g. `stageCLI` partially failed or
    /// `removeDependencies` deleted the prefix), producing a cryptic "command not found" shell
    /// error instead of `CLIMissingView`'s Retry button.
    public init(
        candidatePaths: [String]? = nil,
        anylinuxfsPaths: [String]? = nil,
        fileManager: FileManager = .default
    ) {
        let defaultCandidates = ntfsmacCandidatePrefixes.map { "\($0)/bin/ntfsgo" }
        self.candidatePaths = candidatePaths ?? defaultCandidates
        self.anylinuxfsPaths = anylinuxfsPaths ?? ntfsmacCandidatePrefixes.map { "\($0)/bin/anylinuxfs" }
        self.fileManager = fileManager
    }

    public func check() {
        let hasDispatcher = candidatePaths.contains { fileManager.isExecutableFile(atPath: $0) }
        let hasAnylinuxfs = anylinuxfsPaths.contains { fileManager.isExecutableFile(atPath: $0) }
        isInstalled = hasDispatcher && hasAnylinuxfs
    }
}
