package volume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

type reader struct {
	list                []byte
	info                map[string][]byte
	mounts              []Mount
	mountErr, errorList error
	called              []string
	mu                  sync.Mutex
}

func (r *reader) List(context.Context) ([]byte, error) { return r.list, r.errorList }
func (r *reader) Info(_ context.Context, id string) ([]byte, error) {
	r.mu.Lock()
	r.called = append(r.called, id)
	r.mu.Unlock()
	if x, ok := r.info[id]; ok {
		return x, nil
	}
	return nil, errors.New("disconnected")
}
func (r *reader) Mounts() ([]Mount, error) { return r.mounts, r.mountErr }
func p(t testing.TB, v any) []byte {
	t.Helper()
	data, err := plist.Marshal(v, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func scan(t *testing.T, r *reader) Listing {
	t.Helper()
	s, err := Scan(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func physicalFlag(internal bool) *bool { return &internal }

const uuid = "ABCDABCD-2345-6789-ABCD-777799998888"
const second = "87654321-4321-8765-0987-333333331111"

func TestExternalAndWholeDisks(t *testing.T) {
	r := &reader{
		list: p(t, diskList{[]diskNode{
			{DeviceIdentifier: "disk4", Partitions: []diskNode{
				{DeviceIdentifier: "disk4s1", Content: "EFI"},
				{DeviceIdentifier: "disk4s2", Content: "Microsoft Basic Data", VolumeName: "旧标签", Size: 50000},
				{DeviceIdentifier: "disk4s3", Content: "Linux Filesystem"},
				{DeviceIdentifier: "disk4s4", Content: "Microsoft Basic Data"},
			}},
			{DeviceIdentifier: "disk5", Content: "BitLocker", Size: 555},
			{DeviceIdentifier: "disk6", Content: "Apple_APFS"},
		}}),
		info: map[string][]byte{
			"disk4s2": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s2", FilesystemType: "ntfs", ParentWholeDisk: "disk4", VolumeName: "工作 备份", VolumeUUID: uuid}),
			"disk4s3": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s3", FilesystemType: "ext4", VolumeName: "项目 ⚙️", DiskUUID: second}),
			"disk4s4": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s4", FilesystemType: "exfat", VolumeName: "本机支持"}),
			"disk5":   p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk5", Content: "BitLocker", DiskSize: 555, VolumeName: "密钥盘"}),
		},
		mounts: []Mount{{Source: "/dev/disk4s2", Format: "ntfs", Path: "/Volumes/工作 备份", ReadOnly: true, Bytes: 900, HasFree: true, Free: 100}},
	}
	s := scan(t, r)
	if len(s.Drives) != 3 || s.Physical != 3 || s.Incomplete != 0 {
		t.Fatalf("%+v", s)
	}
	mounted, linux, locked := s.Drives[0], s.Drives[1], s.Drives[2]
	if mounted.Access != "ro" || mounted.Bytes != 900 || mounted.Free != 100 || !mounted.HasFree || mounted.Managed ||
		!mounted.Allows("mount") || !mounted.Allows("mountReadOnly") || !mounted.Allows("reveal") || mounted.Allows("unmount") ||
		mounted.Name != "工作 备份" || mounted.ID != "disk4s2" {
		t.Fatalf("%+v", mounted)
	}
	if linux.Format != "ext4" || linux.Access != "off" || linux.Identity.Kind != "DiskUUID" || linux.Identity.Value != second ||
		!linux.Allows("mountReadOnly") || !linux.Allows("mount") {
		t.Fatalf("%+v", linux)
	}
	if locked.Access != "locked" || locked.HasIdentity || locked.Allows("mount") || locked.Allows("mountReadOnly") {
		t.Fatalf("%+v", locked)
	}
	if slices.Contains(r.called, "disk4s1") || slices.Contains(r.called, "disk6") {
		t.Fatalf("unexpected query: %v", r.called)
	}
	raw, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(raw), `"uuid":"`+uuid+`"`) || !strings.Contains(string(raw), `"uuid":"`+second+`"`) ||
		!strings.Contains(string(raw), `"identity_kind":"DiskUUID"`) || strings.Contains(string(raw), mounted.Token) {
		t.Fatalf("unexpected public identity fields: %s", raw)
	}
}

func TestUntrustedPartitionTypes(t *testing.T) {
	cases := []struct {
		fs, personality, content, want string
		verified                       bool
	}{
		{"", "", "Microsoft Basic Data", "Windows 分区", false},
		{"", "", "Linux Filesystem", "Linux 分区", false},
		{"unknown", "", "EBD0A0A2-B9E5-4433-87C0-68B6B72699C7", "Windows 分区", false},
		{"exfat", "", "Microsoft Basic Data", "", false},
		{"", "ExFAT", "Microsoft Basic Data", "", false},
		{"msdos", "MS-DOS FAT32", "Microsoft Basic Data", "", false},
		{"ntfs", "Windows NT File System (NTFS)", "Microsoft Basic Data", "NTFS", true},
		{"", "Windows NT File System (NTFS)", "Microsoft Basic Data", "NTFS", true},
		{"", "", "Windows_NTFS", "NTFS", true},
		{"APFS", "", "Apple_APFS", "", false},
		{"XFS", "", "Linux Filesystem", "", false},
		{"", "", "BitLocker", "BitLocker", true},
		{"ext2", "", "Linux Filesystem", "ext2", true},
		{"Ext3", "", "Linux Filesystem", "ext3", true},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			format, verified := classify(info{FilesystemType: c.fs, FileSystemPersonality: c.personality, Content: c.content}, "")
			if format != c.want || verified != c.verified {
				t.Fatalf("got %q/%v", format, verified)
			}
		})
	}
}

func TestDeviceValidation(t *testing.T) {
	for _, id := range []string{"disk0", "disk0s1", "disk41s99", "disk9"} {
		if !ValidDevice(id) {
			t.Error(id)
		}
	}
	for _, id := range []string{"", "disk", "disk4s", "disk2s3s1", "rdisk4s1", "/dev/disk1", "disk1;date", "disk1/..", "Disk1", "disk１", "disk1\n", "-x", "disk1 s2"} {
		if ValidDevice(id) {
			t.Errorf("accepted %q", id)
		}
	}
	for _, id := range []string{uuid, "00000000-0000-0000-0000-000000000000", "abcd", "", uuid + "x"} {
		if ValidUUID(id) != (id == uuid) {
			t.Error(id)
		}
	}
	for _, c := range []struct {
		input    info
		expected Identity
	}{
		{info{VolumeUUID: strings.ToLower(uuid), DiskUUID: second}, Identity{"VolumeUUID", uuid}},
		{info{VolumeUUID: "ABCD-1234", DiskUUID: second}, Identity{"DiskUUID", second}},
		{info{VolumeUUID: "?", DiskUUID: "?"}, Identity{}},
	} {
		if identityFor(c.input) != c.expected {
			t.Error(c)
		}
	}
}

func TestFilteredUnsafePlistEntries(t *testing.T) {
	r := &reader{
		list: p(t, diskList{[]diskNode{
			{DeviceIdentifier: "disk2s3"},
			{DeviceIdentifier: "disk4", Partitions: []diskNode{
				{DeviceIdentifier: "disk4s1", Content: "NTFS"},
				{DeviceIdentifier: "disk4s1", Content: "NTFS"},
				{DeviceIdentifier: "disk4s2", Content: "NTFS"},
				{DeviceIdentifier: "disk4s3", Content: "NTFS"},
				{DeviceIdentifier: "disk4s4", Content: "NTFS"},
				{DeviceIdentifier: "disk40s1", Content: "NTFS"},
				{DeviceIdentifier: "disk4s5", Content: "NTFS"},
				{DeviceIdentifier: "disk4;ls", Content: "NTFS"},
			}},
		}}),
		info: map[string][]byte{
			"disk4s1": p(t, info{Internal: physicalFlag(true), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s1"}),
			"disk4s2": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Virtual", DeviceIdentifier: "disk4s2"}),
			"disk4s3": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s3", ParentWholeDisk: "disk40"}),
			"disk4s4": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk2s3"}),
			"disk4s5": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s5", ParentWholeDisk: "disk4"}),
		},
	}
	s := scan(t, r)
	if len(s.Drives) != 1 || s.Drives[0].ID != "disk4s5" || s.Incomplete != 8 || s.Physical != 1 || len(r.called) != 5 {
		t.Fatalf("state=%+v probes=%v", s, r.called)
	}
}
func TestWinPathAndKernelNFS(t *testing.T) {
	c := candidate{diskNode{DeviceIdentifier: "disk4s1"}, "disk4"}
	v := info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk4s1", FilesystemType: "ntfs", VolumeName: "来自标签的名字", VolumeUUID: uuid}
	roots := []string{"/Volumes/家庭 资料 (旧)", "/Volumes/中日文 照片 #蓝%20盘", "/Volumes/照片📚", "/Volumes/实收\\040原样", "/Volumes/图文 e\u0301", "/Volumes/中文 (nfs, ro)", "/Users/test/Desktop/中文目录"}
	for _, path := range roots {
		t.Run(path, func(t *testing.T) {
			records := []Mount{
				{Source: "/dev/disk4s2", Format: "ntfs", Path: "/Volumes/本地只读", ReadOnly: true},
				{Source: "disk4s1-1.local:/mnt/anything", Format: "nfs", Path: path, Bytes: 100, Free: 0, HasFree: true},
				{Source: "disk4s11.local:/mnt/x", Format: "nfs", Path: "/Volumes/其它"},
				{Source: "other.disk4s1.local:/mnt/x", Format: "nfs", Path: "/Volumes/错误1"},
				{Source: "disk4s1.local:/mnt/x", Format: "smbfs", Path: "/Volumes/错误2"},
			}
			d, ok := probe(c, v, records, true)
			if !ok || d.MountPoint != path || !d.Managed || d.Access != "rw" || !d.Allows("unmount") || !d.Allows("reveal") || d.Allows("mount") || d.Allows("mountReadOnly") || !d.HasFree || d.Free != 0 {
				t.Fatalf("%+v", d)
			}
			records[1].ReadOnly = true
			ro, _ := probe(c, v, records, true)
			if ro.Access != "ro" || ro.Token == d.Token || ro.Allows("mount") || !ro.Allows("unmount") {
				t.Fatalf("state not reconciled: %+v", ro)
			}
		})
	}
}

func TestDriveMountOptions(t *testing.T) {
	const id, path = "disk91s1", "/Volumes/WorkDrive"
	c := candidate{diskNode{DeviceIdentifier: id}, "disk91"}
	v := info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: id, FilesystemType: "ntfs", VolumeUUID: uuid}
	for _, m := range []Mount{
		{Source: id + ".local:/mnt/data", Format: "nfs", Path: path},
		{Source: "/dev/" + id, Format: "ntfs", Path: path},
	} {
		managed := m.Format == "nfs"
		for _, access := range []string{"rw", "ro"} {
			t.Run(m.Format+"/"+access, func(t *testing.T) {
				m.ReadOnly = access == "ro"
				m.NoBrowse = false
				visible, ok := probe(c, v, []Mount{m}, true)
				if !ok || visible.NoBrowse || visible.Access != access || visible.Managed != managed {
					t.Fatal(visible)
				}
				m.NoBrowse = true
				hidden, ok := probe(c, v, []Mount{m}, true)
				if !ok || !hidden.NoBrowse || hidden.Access != access || hidden.Managed != managed || hidden.Allows("unmount") != managed {
					t.Fatal(hidden)
				}
				if hidden.Token == visible.Token {
					t.Fatal("changing only nobrowse left the snapshot token valid")
				}
			})
		}
	}
}

func TestBadMountStateIsNotActionable(t *testing.T) {
	c := candidate{diskNode{DeviceIdentifier: "disk7"}, "disk7"}
	v := info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk7", FilesystemType: "ntfs", VolumeName: "\u202e数据\n卷"}
	sample := Mount{Source: "disk7.local:/mnt/target", Format: "nfs", Path: "/Volumes/档案"}
	cases := []struct {
		records []Mount
		ready   bool
	}{
		{[]Mount{sample, sample}, true},
		{[]Mount{sample}, false},
	}
	for _, badPath := range []string{"/", "", "../relative", "/Volumes/../etc", "/Volumes/abc\n", "/Volumes/\u202e.txt", "/Volumes/目录/\x00", "/" + strings.Repeat("x", 1022)} {
		m := sample
		m.Path = badPath
		cases = append(cases, struct {
			records []Mount
			ready   bool
		}{[]Mount{m}, true})
	}
	for _, tc := range cases {
		d, ok := probe(c, v, tc.records, tc.ready)
		if !ok || d.Access != "unknown" || d.MountPoint != "" || strings.ContainsAny(d.Name, "\u202e\n") ||
			d.Allows("reveal") || d.Allows("mount") || d.Allows("unmount") {
			t.Fatalf("%+v %+v", tc, d)
		}
	}
	v.MountPoint = sample.Path
	d, _ := probe(c, v, nil, true)
	if d.Access != "unknown" {
		t.Fatalf("stale path %+v", d)
	}
}

func TestNoMediaAndFailures(t *testing.T) {
	empty := &reader{list: []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>AllDisksAndPartitions</key><array/></dict></plist>`)}
	if s := scan(t, empty); s.Physical != 0 || s.Drives == nil || len(s.Drives) != 0 {
		t.Fatal(s)
	}
	for _, r := range []*reader{{errorList: errors.New("private volume name")}, {list: p(t, map[string]string{"wrong": "format"})}, {list: []byte("<bad>")}} {
		if _, err := Scan(t.Context(), r); !errors.Is(err, ErrUnavailable) {
			t.Errorf("non-sanitized error %v", err)
		}
	}
	r := &reader{list: p(t, diskList{[]diskNode{{DeviceIdentifier: "disk1"}, {DeviceIdentifier: "disk2"}, {DeviceIdentifier: "disk3"}}}),
		info:     map[string][]byte{"disk1": p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk1", FilesystemType: "NTFS"}), "disk2": []byte("bad")},
		mountErr: errors.New("test")}
	s := scan(t, r)
	if s.MountsAvailable || len(s.Drives) != 1 || s.Incomplete != 2 || s.Drives[0].Access != "unknown" {
		t.Fatalf("%+v", s)
	}
}

func TestStaleTokenAndReadOnlyMedia(t *testing.T) {
	c := candidate{diskNode{DeviceIdentifier: "disk3"}, "disk3"}
	v := info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk3", FilesystemType: "ntfs", VolumeUUID: uuid}
	d, _ := probe(c, v, nil, true)
	s := Listing{Drives: []Drive{d}}
	if current, err := s.Resolve("disk3", d.Token); err != nil || !reflect.DeepEqual(current, d) {
		t.Fatal(err)
	}
	for _, v2 := range []info{
		{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk3", FilesystemType: "ntfs", VolumeUUID: second},
		{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk3", FilesystemType: "ntfs", VolumeUUID: uuid, VolumeName: "换盘了"},
		{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: "disk3", FilesystemType: "ntfs", VolumeUUID: uuid, MediaReadOnly: true},
	} {
		d2, _ := probe(c, v2, nil, true)
		if _, err := s.Resolve("disk3", d2.Token); !errors.Is(err, ErrChanged) {
			t.Fatal("accepted stale device")
		}
		if v2.MediaReadOnly && (d2.Allows("mount") || !d2.Allows("mountReadOnly")) {
			t.Fatal("ignored write protection")
		}
	}
	if _, err := s.Resolve("disk3s1", d.Token); !errors.Is(err, ErrChanged) {
		t.Fatal("accepted different ID")
	}
}

type slowReader struct {
	*reader
	pending, high atomic.Int32
}

func (r *slowReader) Info(ctx context.Context, id string) ([]byte, error) {
	n := r.pending.Add(1)
	defer r.pending.Add(-1)
	for high := r.high.Load(); n > high && !r.high.CompareAndSwap(high, n); high = r.high.Load() {
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Millisecond):
		return r.reader.Info(ctx, id)
	}
}
func TestArbitrationConcurrencyBound(t *testing.T) {
	var disks []diskNode
	replies := map[string][]byte{}
	for i := 0; i < 36; i++ {
		id := fmt.Sprintf("disk%d", i)
		disks = append(disks, diskNode{DeviceIdentifier: id, Content: "NTFS"})
		replies[id] = p(t, info{Internal: physicalFlag(false), VirtualOrPhysical: "Physical", DeviceIdentifier: id})
	}
	r := &slowReader{reader: &reader{list: p(t, diskList{disks}), info: replies}}
	s, err := Scan(t.Context(), r)
	if err != nil || len(s.Drives) != 36 || r.high.Load() > 4 || r.pending.Load() != 0 {
		t.Fatalf("drives=%d peak=%d err=%v", len(s.Drives), r.high.Load(), err)
	}
}
