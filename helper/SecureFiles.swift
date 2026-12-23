import Darwin
import Foundation

// Pin every component before opening the next. Only macOS's two system aliases are
// expanded. In particular a link at the configured directory is never followed.
func openDirectory(_ path: String, create: Bool, mode: mode_t? = nil) throws -> Int32 {
    guard path.hasPrefix("/"), !path.utf8.contains(0) else { throw POSIXError(.EINVAL) }
    var parts = path.split(separator: "/").map(String.init)
    guard !parts.isEmpty, !parts.contains(".."), !parts.contains(".") else { throw POSIXError(.EINVAL) }
    if parts[0] == "var" || parts[0] == "tmp" { parts.insert("private", at: 0) }
    let flags = O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC
    var fd = open("/", flags)
    guard fd >= 0 else { throw fileError() }
    do {
        for (index, part) in parts.enumerated() {
            let last = index == parts.count - 1
            let permissions: mode_t = last ? (mode ?? 0o755) : 0o755
            var created = false
            if create {
                created = mkdirat(fd, part, permissions) == 0
                if !created && errno != EEXIST { throw fileError() }
            }
            let next = openat(fd, part, flags)
            guard next >= 0 else { throw fileError() }
            close(fd)
            fd = next
            var st = stat()
            guard fstat(fd, &st) == 0 else { throw fileError() }
            if geteuid() == 0 {
                // /private/var/run is root:daemon 0775 on macOS. Don't change shared parents.
                guard st.st_uid == 0, st.st_mode & 0o002 == 0,
                      st.st_mode & 0o020 == 0 || (index == 2 && parts.prefix(3) == ["private", "var", "run"])
                else { throw POSIXError(.EPERM) }
            }
            if created || (last && mode != nil) {
                // Reject a writable private directory before fchmod can hide its original mode.
                guard st.st_uid == geteuid(), permissions != 0o700 || st.st_mode & 0o022 == 0,
                      geteuid() != 0 || fchown(fd, 0, 0) == 0,
                      fchmod(fd, permissions) == 0 else { throw POSIXError(.EPERM) }
            }
        }
        return fd
    } catch {
        close(fd)
        throw error
    }
}

func fileError() -> POSIXError { POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }

// fdopendir takes ownership. Open the pinned directory with an independent offset so
// repeated scans start at the first entry even after readdir reaches the end.
func directoryEntries(_ directory: Int32) throws -> [String] {
    let copy = openat(directory, ".", O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    guard copy >= 0 else { throw fileError() }
    guard let stream = fdopendir(copy) else {
        let error = fileError()
        close(copy)
        throw error
    }
    defer { closedir(stream) }
    var names: [String] = []
    while true {
        errno = 0
        guard let entry = readdir(stream) else {
            if errno != 0 { throw fileError() }
            return names
        }
        let length = Int(entry.pointee.d_namlen)
        let name = withUnsafeBytes(of: entry.pointee.d_name) {
            String(bytes: $0.prefix(length), encoding: .utf8)
        }
        guard let name else { throw POSIXError(.EILSEQ) }
        if name != "." && name != ".." { names.append(name) }
    }
}

func fileInfo(_ directory: Int32, _ name: String) throws -> stat? {
    var st = stat()
    if fstatat(directory, name, &st, AT_SYMLINK_NOFOLLOW) == 0 { return st }
    if errno == ENOENT { return nil }
    throw fileError()
}

func physicalSystemPath(_ path: String) -> String {
    path.hasPrefix("/var/") || path.hasPrefix("/tmp/") ? "/private" + path : path
}

// A user can rename a checked ancestor before a path-based rm starts. Pin the parent,
// require the same target inode and descend only through no-follow directory handles.
func removeUserStateDirectory(_ target: URL, home: URL) throws {
    let parent = target.deletingLastPathComponent()
    let library = home.appendingPathComponent("Library")
    guard home.isFileURL, home.path != "/", target.lastPathComponent == "ntfsgo",
          target == appProfileDirectory(home: home) || target == appLogDirectory(home: home) else {
        throw POSIXError(.EINVAL)
    }
    var expected = stat()
    for component in [home, library, parent, target] {
        guard lstat(component.path, &expected) == 0 else {
            if errno == ENOENT { return }
            throw fileError()
        }
        guard expected.st_mode & S_IFMT == S_IFDIR else { throw POSIXError(.ENOTDIR) }
    }
    let fd = open(physicalSystemPath(parent.path), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW_ANY)
    guard fd >= 0 else { throw fileError() }
    defer { close(fd) }
    var info = stat()
    guard fstat(fd, &info) == 0, info.st_dev == expected.st_dev else { throw POSIXError(.EXDEV) }
    try removeDirectoryTree(in: fd, name: target.lastPathComponent, expected: expected)
}

// Names come from directoryEntries. Unlink symlinks themselves and stay on the parent's device.
func removeEntry(in parent: Int32, name: String, device: dev_t) throws {
    guard let child = try fileInfo(parent, name) else { return }
    guard child.st_dev == device else { throw POSIXError(.EXDEV) }
    if child.st_mode & S_IFMT == S_IFDIR {
        try removeDirectoryTree(in: parent, name: name, expected: child)
    } else if unlinkat(parent, name, 0) != 0 && errno != ENOENT {
        throw fileError()
    }
}

private func removeDirectoryTree(in parent: Int32, name: String, expected: stat) throws {
    let fd = openat(parent, name, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    guard fd >= 0 else { throw fileError() }
    defer { close(fd) }
    var actual = stat()
    guard fstat(fd, &actual) == 0, actual.st_dev == expected.st_dev, actual.st_ino == expected.st_ino else {
        throw POSIXError(.ESTALE)
    }
    for entry in try directoryEntries(fd) {
        try removeEntry(in: fd, name: entry, device: actual.st_dev)
    }
    guard let current = try fileInfo(parent, name), current.st_dev == actual.st_dev,
          current.st_ino == actual.st_ino else { throw POSIXError(.ESTALE) }
    guard unlinkat(parent, name, AT_REMOVEDIR) == 0 else { throw fileError() }
}

func withRegularFile<T>(_ directory: Int32, _ name: String, limit: Int, expected: stat? = nil,
                        _ body: (FileHandle, Int) throws -> T) throws -> T {
    let path = physicalSystemPath(name)
    let noFollow = path.contains("/") ? O_NOFOLLOW_ANY : O_NOFOLLOW
    let fd = openat(directory, path, O_RDONLY | noFollow | O_NONBLOCK | O_CLOEXEC)
    guard fd >= 0 else { throw fileError() }
    defer { close(fd) }
    var st = stat()
    guard fstat(fd, &st) == 0, st.st_mode & S_IFMT == S_IFREG, st.st_size >= 0, st.st_size <= limit else {
        throw POSIXError(.EINVAL)
    }
    if let expected, st.st_dev != expected.st_dev || st.st_ino != expected.st_ino { throw POSIXError(.ESTALE) }
    return try body(FileHandle(fileDescriptor: fd, closeOnDealloc: false), Int(st.st_size))
}

func readRegularFile(_ directory: Int32, _ name: String, limit: Int = 65536, expected: stat? = nil) throws -> Data {
    try withRegularFile(directory, name, limit: limit, expected: expected) { file, size in
        guard size < Int.max else { throw POSIXError(.EFBIG) }
        let data = try file.read(upToCount: size + 1) ?? Data()
        guard data.count == size else { throw POSIXError(.EIO) }
        return data
    }
}

// Keep the old file visible until the new inode has its final ownership and mode.
func atomicFile(_ directory: Int32, _ name: String, mode: mode_t, exclusive: Bool = false,
                write: (Int32) throws -> Void) throws {
    let temp = ".ntfsgo-\(UUID().uuidString).tmp"
    let fd = openat(directory, temp, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0o600)
    guard fd >= 0 else { throw fileError() }
    defer { close(fd) }
    do {
        try write(fd)
        guard (geteuid() != 0 || fchown(fd, 0, 0) == 0), fchmod(fd, mode) == 0 else { throw fileError() }
        let result = exclusive ? renameatx_np(directory, temp, directory, name, UInt32(RENAME_EXCL))
                               : renameat(directory, temp, directory, name)
        guard result == 0 else { throw fileError() }
    } catch {
        unlinkat(directory, temp, 0)
        throw error
    }
}

func atomicWrite(_ data: Data, in directory: Int32, name: String, mode: mode_t, exclusive: Bool = false) throws {
    try atomicFile(directory, name, mode: mode, exclusive: exclusive) { fd in
        try FileHandle(fileDescriptor: fd, closeOnDealloc: false).write(contentsOf: data)
    }
}
