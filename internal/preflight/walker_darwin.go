//go:build darwin

package preflight

import (
	"encoding/binary"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

const directoryFlags = unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK

type identity struct {
	dev int32
	ino uint64
}

// Exclude atime, which may change as a consequence of listing the directory.
type stamp struct {
	identity
	flags uint32
	mode  uint16
	size  int64
	ctime unix.Timespec
	mtime unix.Timespec
}

func snapshot(st unix.Stat_t) stamp {
	return stamp{identity{st.Dev, st.Ino}, st.Flags, st.Mode, st.Size, st.Ctim, st.Mtim}
}

func (s stamp) offline() bool { return s.flags&unix.SF_DATALESS != 0 }

func (s stamp) kind() Kind {
	switch s.mode & unix.S_IFMT {
	case unix.S_IFREG:
		return File
	case unix.S_IFDIR:
		return Directory
	case unix.S_IFLNK:
		return Link
	default:
		return Special
	}
}

func stampAt(fd int, name string) (stamp, error) {
	var st unix.Stat_t
	err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return snapshot(st), err
}

func readStamp(fd int) (stamp, error) {
	var st unix.Stat_t
	err := unix.Fstat(fd, &st)
	return snapshot(st), err
}

func requireLocal(fd int) error {
	var fs unix.Statfs_t
	if unix.Fstatfs(fd, &fs) != nil || fs.Flags&unix.MNT_LOCAL == 0 {
		return ErrExternalVolume
	}
	return nil
}

// The caller owns the returned descriptor. Recheck the named object before
// opening (including SF_DATALESS) and verify the descriptor after opening.
func openChecked(parent int, name string, expected *stamp) (int, stamp, error) {
	before, err := stampAt(parent, name)
	if err != nil {
		if expected != nil && (err == unix.ENOENT || err == unix.ENOTDIR) {
			return -1, stamp{}, ErrChanged
		}
		return -1, stamp{}, ErrUnreadable
	}
	if expected != nil && before != *expected {
		return -1, stamp{}, ErrChanged
	}
	if before.kind() != Directory || before.offline() {
		return -1, stamp{}, ErrInvalidRoot
	}
	fd, err := unix.Openat(parent, name, directoryFlags, 0)
	if err != nil {
		if err == unix.ENOENT || err == unix.ENOTDIR || err == unix.ELOOP {
			return -1, stamp{}, ErrChanged
		}
		return -1, stamp{}, ErrUnreadable
	}
	if err := requireLocal(fd); err != nil {
		unix.Close(fd)
		return -1, stamp{}, err
	}
	after, err := readStamp(fd)
	if err != nil || after.identity != before.identity || after.offline() || expected != nil && after != *expected {
		unix.Close(fd)
		return -1, stamp{}, ErrChanged
	}
	return fd, after, nil
}

func openRoot(path string) (int, stamp, error) {
	if !strings.HasPrefix(path, "/") || strings.IndexByte(path, 0) >= 0 {
		return -1, stamp{}, ErrInvalidRoot
	}
	var parts []string
	for part := range strings.SplitSeq(path, "/") {
		if part == "" {
			continue
		}
		if part == "." || part == ".." || len(parts) == 200 {
			return -1, stamp{}, ErrInvalidRoot
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return -1, stamp{}, ErrInvalidRoot
	}
	fd, err := unix.Open("/", directoryFlags, 0)
	if err != nil {
		return -1, stamp{}, ErrUnreadable
	}
	if err := requireLocal(fd); err != nil {
		unix.Close(fd)
		return -1, stamp{}, err
	}
	var root stamp
	for _, part := range parts {
		next, info, err := openChecked(fd, part, nil)
		unix.Close(fd)
		if err != nil {
			return -1, stamp{}, err
		}
		fd, root = next, info
	}
	return fd, root, nil
}

// ReadDirent returns variable-sized records. Use the Darwin ABI offsets and
// d_namlen, without casting a short final record to a full-sized Dirent or
// decoding its bytes through a Unicode replacement character.
func parseDirents(buf []byte, visit func(string, uint64) error) error {
	var d unix.Dirent
	const nameOffset = int(unsafe.Offsetof(d.Name))
	for len(buf) > 0 {
		if len(buf) < nameOffset {
			return ErrChanged
		}
		size := int(binary.NativeEndian.Uint16(buf[unsafe.Offsetof(d.Reclen):]))
		n := int(binary.NativeEndian.Uint16(buf[unsafe.Offsetof(d.Namlen):]))
		if size > len(buf) || n == 0 || n >= len(d.Name) || nameOffset+n >= size || buf[nameOffset+n] != 0 {
			return ErrChanged
		}
		ino := binary.NativeEndian.Uint64(buf[unsafe.Offsetof(d.Ino):])
		name := string(buf[nameOffset : nameOffset+n])
		buf = buf[size:]
		if name == "." || name == ".." {
			continue
		}
		if strings.IndexAny(name, "/\x00") >= 0 {
			return ErrChanged
		}
		if err := visit(name, ino); err != nil {
			return err
		}
	}
	return nil
}

type folder struct {
	name, path string
	parent     int
	depth      int
	row        int
	expected   stamp
}

type inventory struct {
	root    int
	folders []folder
	visited map[identity]bool
	entries []InputEntry
	seen    map[string]bool
	budget  int
}

func newInventory(fd int, root stamp) *inventory {
	return &inventory{
		root: fd, folders: []folder{{parent: -1, row: -1, expected: root}},
		visited: map[identity]bool{root.identity: true}, seen: make(map[string]bool), budget: MaxPathBytes,
	}
}

// Reopen from the pinned root instead of resolving a concatenated path.
// At most two additional directory descriptors are needed for any depth.
func (inv *inventory) reopen(index int) (int, error) {
	var chain []int
	for i := index; i > 0; i = inv.folders[i].parent {
		chain = append(chain, i)
	}
	fd, _, err := openChecked(inv.root, ".", &inv.folders[0].expected)
	if err != nil {
		return -1, err
	}
	for _, i := range slices.Backward(chain) {
		node := inv.folders[i]
		next, _, err := openChecked(fd, node.name, &node.expected)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func (inv *inventory) classify(info stamp, ino uint64) string {
	switch {
	case ino != 0 && ino != info.ino:
		return "changed"
	case info.dev != inv.folders[0].expected.dev:
		return "mount"
	case info.offline():
		return "offline"
	}
	switch info.kind() {
	case Link:
		return "linked"
	case Special:
		return "special"
	case Directory:
		if inv.visited[info.identity] {
			return "changed"
		}
		inv.visited[info.identity] = true
	}
	return ""
}

func (inv *inventory) add(fd, parent int, name string, ino uint64) error {
	folderInfo := inv.folders[parent]
	path := name
	if folderInfo.path != "" {
		path = folderInfo.path + "/" + name
	}
	if len(inv.entries) >= MaxEntries || len(path) > inv.budget {
		return ErrLimitExceeded
	}
	if inv.seen[path] {
		return ErrChanged
	}
	inv.seen[path] = true
	inv.budget -= len(path)
	entry := InputEntry{Path: path, Kind: Unknown}
	if !utf8.ValidString(name) {
		entry.Problem = "invalid"
	} else if info, err := stampAt(fd, name); err != nil {
		entry.Problem = "inaccessible"
	} else {
		entry.Kind, entry.Problem = info.kind(), inv.classify(info, ino)
		if entry.Kind == Directory && entry.Problem == "" {
			if folderInfo.depth >= MaxDepth {
				return ErrLimitExceeded
			}
			inv.folders = append(inv.folders, folder{
				name: name, path: path, parent: parent, depth: folderInfo.depth + 1, row: len(inv.entries), expected: info,
			})
		}
	}
	inv.entries = append(inv.entries, entry)
	return nil
}

func (inv *inventory) list(index int, buf []byte) error {
	fd, err := inv.reopen(index)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	for {
		n, err := unix.ReadDirent(fd, buf)
		if err == unix.EINTR && n == 0 {
			continue
		}
		if err != nil {
			return ErrUnreadable
		}
		if n == 0 {
			break
		}
		if err := parseDirents(buf[:n], func(name string, ino uint64) error {
			return inv.add(fd, index, name, ino)
		}); err != nil {
			return err
		}
	}
	if after, err := readStamp(fd); err != nil || after != inv.folders[index].expected {
		return ErrChanged
	}
	return nil
}

func (inv *inventory) collect() error {
	// Darwin's ReadDirent replays earlier entries on subsequent calls. Reuse
	// a large buffer across directories to keep restarts infrequent.
	buf := make([]byte, 1<<20)
	for i := 0; i < len(inv.folders); i++ {
		err := inv.list(i, buf)
		if err == ErrUnreadable && i > 0 {
			inv.entries[inv.folders[i].row].Problem = "inaccessible"
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (inv *inventory) verify(path string) error {
	for i, dir := range inv.folders {
		fd, err := inv.reopen(i)
		if err == ErrUnreadable && i > 0 && inv.entries[dir.row].Problem == "inaccessible" {
			continue
		}
		if err != nil {
			return ErrChanged
		}
		unix.Close(fd)
	}
	fd, final, err := openRoot(path)
	if err != nil {
		return ErrChanged
	}
	defer unix.Close(fd)
	if final != inv.folders[0].expected {
		return ErrChanged
	}
	return nil
}

// AnalyzeDirectory lists metadata only. It never opens files, links, special
// nodes, or directories marked dataless, and discards unstable inventories.
func AnalyzeDirectory(path string) (Plan, error) {
	if os.Geteuid() == 0 {
		return Plan{}, ErrUnsafeRoot
	}
	fd, root, err := openRoot(path)
	if err != nil {
		return Plan{}, err
	}
	defer unix.Close(fd)
	inv := newInventory(fd, root)
	if err := inv.collect(); err != nil {
		return Plan{}, err
	}
	entries := slices.Clone(inv.entries)
	slices.SortFunc(entries, func(a, b InputEntry) int { return strings.Compare(a.Path, b.Path) })
	plan, err := AnalyzeEntries(entries)
	if err != nil {
		return Plan{}, err
	}
	if err := inv.verify(path); err != nil {
		return Plan{}, err
	}
	return plan, nil
}
