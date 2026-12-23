//go:build darwin

package preflight

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func tempLocal(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		if _, err := AnalyzeDirectory("/"); err != ErrUnsafeRoot {
			t.Fatal(err)
		}
		t.Skip("directory scans require a non-root user")
	}
	// macOS often supplies a TMPDIR under the /var symlink. Only the fixture
	// resolves it. The walker itself must reject every symlink component.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return dir
}

func TestWalkerEmptyAndCombiningName(t *testing.T) {
	root := filepath.Join(tempLocal(t), "中文 (on) 100% %20", "待拷贝")
	must(t, os.MkdirAll(root, 0700))
	plan, err := AnalyzeDirectory(root)
	must(t, err)
	if len(plan.Rows) != 0 || plan.Summary != (Summary{}) {
		t.Fatal(plan)
	}
	child := filepath.Join(root, "\u0301本机副本")
	must(t, os.Mkdir(child, 0700))
	plan, err = AnalyzeDirectory(root)
	must(t, err)
	if len(plan.Rows) != 1 || plan.Rows[0].Kind != Directory || plan.Rows[0].Component != "\u0301本机副本" {
		t.Fatal(plan)
	}
	plan, err = AnalyzeDirectory(child)
	must(t, err)
	if plan.Summary.Scanned != 0 {
		t.Fatal(plan.Summary)
	}
}

func TestWalkerReadOnlyAPFS(t *testing.T) {
	base := tempLocal(t)
	root := filepath.Join(base, "待拷贝")
	dir := filepath.Join(root, "相册")
	must(t, os.MkdirAll(dir, 0700))
	const secret = "fictional-content-never-in-inventory"
	names := []string{"📷.jpg", "%20.txt", ".隐藏", "CON.txt", "秘密?", "行\n尾", "2026 年", strings.Repeat("中", 85), strings.Repeat("中", 86), strings.Repeat("中", 255)}
	for _, name := range names {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(secret), 0600))
	}
	must(t, os.WriteFile(filepath.Join(dir, "无权读取文件"), []byte(secret), 0000))
	must(t, unix.Mkfifo(filepath.Join(dir, "管道"), 0600))
	restricted := filepath.Join(dir, "不可列出")
	must(t, os.Mkdir(restricted, 0700))
	must(t, os.WriteFile(filepath.Join(restricted, "不应出现"), []byte(secret), 0600))
	must(t, os.Chmod(restricted, 0000))
	t.Cleanup(func() { must(t, os.Chmod(restricted, 0700)) })
	must(t, os.Symlink(base, filepath.Join(root, "外部链接")))
	must(t, os.Symlink(filepath.Join(base, "不存在"), filepath.Join(root, "坏链接")))
	plan, err := AnalyzeDirectory(root)
	must(t, err)
	s := plan.Summary
	if s.Scanned != 16 || s.Review != 4 || s.Directories != 2 || s.Long != 2 || s.OnLimit != 1 || s.SamePrefix != 3 || s.MaxBytes != 765 {
		t.Fatalf("unexpected inventory: %+v", s)
	}
	data, err := json.Marshal(plan.Report(true))
	must(t, err)
	for _, private := range []string{base, "不应出现", "不存在", secret} {
		if strings.Contains(string(data), private) {
			t.Fatalf("leaked %q", private)
		}
	}
	found := map[string]DirRow{}
	for _, row := range plan.Rows {
		found[row.Component] = row
	}
	for name, rule := range map[string]string{"外部链接": "linked", "坏链接": "linked", "管道": "special", "不可列出": "inaccessible", `行\u{000A}尾`: "control"} {
		if !slices.Contains(found[name].Findings, rule) {
			t.Errorf("%q: %+v", name, found[name])
		}
	}
	if r := found["无权读取文件"]; r.Kind != File || len(r.Findings) != 0 {
		t.Fatal(r)
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		must(t, err)
		if string(data) != secret {
			t.Fatalf("changed %q", name)
		}
		if len(name) >= 255 && !slices.Contains(found[name].Findings, "prefix") {
			t.Fatalf("missing prefix for %d bytes", len(name))
		}
	}
}

func TestWalkerMultipleDirentBatches(t *testing.T) {
	base := tempLocal(t)
	want := make(map[string]bool)
	for i := range 48 {
		name := strings.Repeat("字", 85) + string(rune('一'+i))
		must(t, os.WriteFile(filepath.Join(base, name), nil, 0600))
		want[name] = true
	}
	fd, root, err := openRoot(base)
	must(t, err)
	defer unix.Close(fd)
	inv := newInventory(fd, root)
	// More entries than fit in the buffer. Check for omissions and duplicates
	// when the Darwin implementation resumes at the next directory record.
	must(t, inv.list(0, make([]byte, 2048)))
	for _, e := range inv.entries {
		if !want[e.Path] || e.Problem != "" {
			t.Fatalf("unexpected entry: %+v", e)
		}
		delete(want, e.Path)
	}
	if len(want) != 0 {
		t.Fatalf("%d missing entries", len(want))
	}
}

func TestWalkerRootRejections(t *testing.T) {
	base := tempLocal(t)
	must(t, os.MkdirAll(filepath.Join(base, "real/child"), 0700))
	must(t, os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "alias")))
	must(t, os.WriteFile(filepath.Join(base, "file"), nil, 0600))
	for _, path := range []string{"", "../", "relative", "/", "///", "/private/tmp/..", base + "/real/./child", base + "/\x00", "/" + strings.Repeat("a/", 201), base + "/alias", base + "/alias/child", base + "/file"} {
		if _, err := AnalyzeDirectory(path); err != ErrInvalidRoot {
			t.Errorf("%q: got %v", path, err)
		}
	}
	if _, err := AnalyzeDirectory(base + "/missing"); err != ErrUnreadable {
		t.Fatalf("unreadable root: %v", err)
	}
}

func TestWalkerDepth(t *testing.T) {
	base := tempLocal(t)
	deep := base + strings.Repeat("/a", 96)
	must(t, os.MkdirAll(deep, 0700))
	must(t, os.WriteFile(deep+"/leaf", nil, 0600))
	plan, err := AnalyzeDirectory(base)
	must(t, err)
	if plan.Summary.Directories != 96 || plan.Summary.Scanned != 97 {
		t.Fatal(plan.Summary)
	}
	must(t, os.Mkdir(deep+"/too-deep", 0700))
	if plan, err := AnalyzeDirectory(base); err != ErrLimitExceeded || len(plan.Rows) != 0 {
		t.Fatalf("accepted excessive depth: %v", err)
	}
}

func TestWalkerRejectsChangedSnapshot(t *testing.T) {
	for _, change := range []string{"root", "descendant", "replacement", "symlink"} {
		t.Run(change, func(t *testing.T) {
			base := tempLocal(t)
			root := base + "/root"
			must(t, os.MkdirAll(root+"/child/nested", 0700))
			fd, initial, err := openRoot(root)
			must(t, err)
			defer unix.Close(fd)
			inv := newInventory(fd, initial)
			must(t, inv.collect())
			switch change {
			case "root":
				must(t, os.WriteFile(root+"/new", nil, 0600))
			case "descendant":
				must(t, os.WriteFile(root+"/child/nested/new", nil, 0600))
			case "replacement":
				must(t, os.Rename(root, base+"/renamed"))
				must(t, os.Mkdir(root, 0700))
			case "symlink":
				must(t, os.Rename(root+"/child", base+"/renamed"))
				must(t, os.Symlink(base+"/renamed", root+"/child"))
			}
			if err := inv.verify(root); err != ErrChanged {
				t.Fatalf("stale result accepted: %v", err)
			}
		})
	}
}

func TestWalkerClassification(t *testing.T) {
	root := stamp{identity: identity{7, 11}, mode: unix.S_IFDIR}
	inv := newInventory(-1, root)
	for _, tc := range []struct {
		info stamp
		ino  uint64
		want string
	}{
		{root, 11, "changed"},
		{stamp{identity: identity{7, 12}, mode: unix.S_IFREG}, 13, "changed"},
		{stamp{identity: identity{8, 12}, mode: unix.S_IFDIR}, 12, "mount"},
		{stamp{identity: identity{7, 13}, flags: 0x40000000, mode: unix.S_IFDIR}, 13, "offline"},
		{stamp{identity: identity{7, 14}, flags: 0x40000000, mode: unix.S_IFREG}, 14, "offline"},
		{stamp{identity: identity{7, 15}, mode: unix.S_IFLNK}, 0, "linked"},
		{stamp{identity: identity{7, 16}, mode: unix.S_IFIFO}, 16, "special"},
	} {
		if got := inv.classify(tc.info, tc.ino); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	if len(inv.visited) != 1 || requireLocal(-1) != ErrExternalVolume {
		t.Fatal("unverified volume or directory accepted")
	}
}

func TestRawDarwinDirents(t *testing.T) {
	var d unix.Dirent
	const off = int(unsafe.Offsetof(d.Name))
	record := func(name string) []byte {
		buf := make([]byte, off+len(name)+3)
		binary.NativeEndian.PutUint64(buf[unsafe.Offsetof(d.Ino):], 1234)
		binary.NativeEndian.PutUint16(buf[unsafe.Offsetof(d.Reclen):], uint16(len(buf)))
		binary.NativeEndian.PutUint16(buf[unsafe.Offsetof(d.Namlen):], uint16(len(name)))
		copy(buf[off:], name)
		buf[len(buf)-1] = 'x'
		return buf
	}
	bad := "\xf0\x80\xae"
	inv := newInventory(-1, stamp{})
	visit := func(name string, ino uint64) error {
		if name != bad || ino != 1234 {
			t.Fatalf("raw name %x inode %d", name, ino)
		}
		return inv.add(-1, 0, name, ino)
	}
	must(t, parseDirents(slices.Concat(record("."), record(".."), record(bad)), visit))
	plan, err := AnalyzeEntries(inv.entries)
	must(t, err)
	r := plan.Rows[0]
	if len(plan.Rows) != 1 || r.Kind != Unknown || r.Component != "⟨HEX F080AE⟩" || r.RawComponentBase64 != base64.StdEncoding.EncodeToString([]byte(bad)) || !slices.Equal(r.Findings, []string{"invalid"}) {
		t.Fatal(r)
	}
	for _, malformed := range [][]byte{record(""), record("a/b"), record("a\x00b"), record("foo")[:off+1], {0}, record(bad)} {
		if err := parseDirents(malformed, visit); err != ErrChanged {
			t.Errorf("malformed or duplicate dirent %x: %v", malformed, err)
		}
	}
}

func TestWalkerBudgets(t *testing.T) {
	inv := newInventory(-1, stamp{})
	inv.budget = 1
	if err := inv.add(-1, 0, "ab", 0); err != ErrLimitExceeded {
		t.Fatal(err)
	}
	inv.entries = make([]InputEntry, 100000)
	if err := inv.add(-1, 0, "a", 0); err != ErrLimitExceeded {
		t.Fatal(err)
	}
}
