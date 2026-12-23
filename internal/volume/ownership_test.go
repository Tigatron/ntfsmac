package volume

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/ops"
)

func TestNFSOwnership(t *testing.T) {
	for source, owner := range map[string]string{
		"disk6s1.local:/mnt/backup":              "disk6s1",
		"DISK6S1-2.Local:/mnt/NTFSGO-Disk6s1":    "disk6s1",
		"disk6-1.local:/mnt/My Backup%20":        "disk6",
		"172.16.0.0:/mnt/ntfsgo-disk6":           "disk6",
		"172.31.255.255:/mnt/NTFSGO-DISK6S1":     "disk6s1",
		"172.20.0.42:/mnt/ntfsgo-disk6s1":        "disk6s1",
		"172.20.0.42:/Office":                    "",
		"172.20.0.42:/mnt/Office":                "",
		"172.20.0.42:/mnt/ntfsgo-disk6s1/Office": "",
		"172.15.0.1:/mnt/ntfsgo-disk6s1":         "",
		"172.32.0.1:/mnt/ntfsgo-disk6s1":         "",
		"172.16.01.1:/mnt/ntfsgo-disk6s1":        "",
		"172.16.0.256:/mnt/ntfsgo-disk6s1":       "",
		"nas.local:/mnt/ntfsgo-disk6s1":          "",
		"disk6s1.local:/mnt/ntfsgo-DISK6S2":      "",
		"disk6s1.local:/mnt/ntfsgo-disk6s1/..":   "",
		"disk6s1.local:/mnt/ntfsgo-invalid":      "",
		"disk6s1.local:/mnt/":                    "",
		"disk6s1.local:/mnt/.":                   "",
		"disk6s1.local:/mnt/..":                  "",
		"disk6s1.local:/Office":                  "",
		"disK6s1.local:/mnt/x":                   "",
	} {
		if got := NFSDevice(source); got != owner {
			t.Errorf("%q owner %q, want %q", source, got, owner)
		}
	}
	path := "/Volumes/中文 e\u0301 %20 👩‍💻\\040"
	m := Mount{Source: "disk6s1.local:/mnt/ntfsgo-disk6s1", Format: "nfs", Path: path}
	if row, managed, ambiguous := mounted("disk6s1", []Mount{m}); ambiguous || !managed || row.Path != path {
		t.Fatal(row, managed, ambiguous)
	}
	nas := Mount{Source: "172.20.0.42:/Office", Format: "nfs", Path: path}
	if _, managed, ambiguous := mounted("disk6s1", []Mount{m, nas}); managed || !ambiguous {
		t.Fatal("ambiguous path accepted")
	}
}

func TestConflictingMountsFailClosedByDeviceAndPath(t *testing.T) {
	const id = "disk91s1"
	const nfd = "/Volumes/Cafe\u0301"
	const nfc = "/Volumes/Café"
	managed := Mount{Source: id + ".local:/mnt/data", Format: "nfs", Path: nfd + "/A"}
	for _, path := range []string{managed.Path, nfc + "/A", nfd, nfc, nfd + "/A/外置", nfc + "/A/外置"} {
		for _, other := range []Mount{{Source: "nas.local:/share", Format: "nfs", Path: path},
			{Source: "/dev/disk92", Format: "apfs", Path: path}} {
			for _, rows := range [][]Mount{{managed, other}, {other, managed}} {
				if _, owned, conflict := mounted(id, rows); owned || !conflict {
					t.Errorf("accepted conflicting path %q", path)
				}
				for _, target := range []string{id, managed.Path} {
					if _, owned, err := ManagedMount(rows, target); owned || err != ErrChanged {
						t.Errorf("accepted %q with conflicting path %q", target, path)
					}
				}
			}
		}
	}
	rows := []Mount{managed, {Path: "/"}, {Path: nfc + "/AB"}, {Path: nfd + "/AB/外置"}}
	if m, owned, conflict := mounted(id, rows); !owned || conflict || m.Path != managed.Path {
		t.Fatal("sibling or system root blocked a valid mount", m)
	}
	if _, owned, err := ManagedMount(rows, nfc+"/A"); owned || err != ErrChanged {
		t.Fatal("a canonical-only target must not match or appear unmounted")
	}
}

func TestIPAliasIsNotSessionEvidence(t *testing.T) {
	m := Mount{Source: "172.20.0.42:/mnt/ntfsgo-disk91s1", Format: "nfs", Path: "/Volumes/Cafe\u0301"}
	if _, owned, conflict := mounted("disk91s1", []Mount{m}); owned || !conflict {
		t.Error("accepted raw IP without independent proof")
	}
	for _, target := range []string{"disk91s1", m.Path} {
		if _, owned, err := ManagedMount([]Mount{m}, target); owned || err != ErrChanged {
			t.Errorf("accepted unproven IP mount for %s", target)
		}
	}
}

func TestIPFallbackRequiresUniqueActiveSessionAtRawPath(t *testing.T) {
	const id = "disk91s1"
	const path = "/Volumes/中文 e\u0301 %20 👩‍💻\\040"
	line := func(device, point string) string {
		return "/dev/" + device + " on " + point + " (ntfs-3g, mounted by user) VM[cpus: 2, ram: 512 MiB]\n"
	}
	good := line(id, path)
	for _, tc := range []struct {
		status string
		want   MountState
	}{
		{good, Managed}, {"", Ambiguous}, {"malformed\n", Ambiguous},
		{line("disk92s1", path), Ambiguous}, {line(id, path+"x"), Ambiguous},
		{line(id, strings.ReplaceAll(path, "e\u0301", "é")), Ambiguous},
		{good + good, Ambiguous}, {good + line(id, "/Volumes/other"), Ambiguous},
		{good + line("disk92s1", strings.ReplaceAll(path, "e\u0301", "é")), Ambiguous},
	} {
		rows := []Mount{{Source: "172.20.0.42:/mnt/ntfsgo-" + id, Format: "nfs", Path: path},
			{Source: "172.16.0.2:/mnt/public", Format: "nfs", Path: "/Volumes/公共"}}
		calls := 0
		confirmFallbacks(rows, func() ([]byte, error) { calls++; return []byte(tc.status), nil })
		for _, target := range []string{id, path} {
			if got := ResolveUnmount(rows, target); got.State != tc.want || got.Device != id || got.Mount.Path != path || calls != 1 {
				t.Fatalf("%q: target %+v, status calls %d", tc.status, got, calls)
			}
		}
		confirmFallbacks(rows, func() ([]byte, error) { return []byte(good), ErrUnavailable })
		if ResolveUnmount(rows, id).State != Ambiguous {
			t.Fatal("stale or failed status confirmed a mount")
		}
	}
}

func TestFallbackWithoutExportAliasNeedsExactStatusPair(t *testing.T) {
	const path = "/Volumes/中文资料"
	rows := []Mount{{Source: "172.16.0.2:/mnt/data", Format: "nfs", Path: path}}
	if got := ResolveUnmount(rows, path); got.State != Ambiguous {
		t.Fatal(got)
	}
	confirmFallbacks(rows, func() ([]byte, error) {
		return []byte("disk91 on " + path + " (ntfs-3g, mounted by user) VM[cpus: 1, ram: 512 MiB]\n"), nil
	})
	for _, target := range []string{"disk91", path} {
		if got := ResolveUnmount(rows, target); got.State != Managed || got.Device != "disk91" || got.Mount.Path != path {
			t.Fatal(got)
		}
	}
	local := []Mount{{Source: "disk91.local:/mnt/data", Format: "nfs", Path: path}}
	confirmFallbacks(local, func() ([]byte, error) {
		t.Fatal("a .local mount triggered an unnecessary runtime query")
		return nil, nil
	})
}

func TestDuplicateDeviceMountsAreAmbiguousInEitherOrder(t *testing.T) {
	const id = "disk91s1"
	native := Mount{Source: "/dev/" + id, Format: "ntfs", Path: "/Volumes/native"}
	managed := Mount{Source: id + ".local:/mnt/data", Format: "nfs", Path: "/Volumes/managed"}
	for _, rows := range [][]Mount{{native, managed}, {managed, native}, {native, native}, {managed, managed}} {
		for _, target := range []string{id, rows[0].Path, rows[1].Path} {
			if ResolveUnmount(rows, target).State != Ambiguous {
				t.Fatal(rows, target)
			}
		}
	}
}

func TestBluesMBRWithAndWithoutBridge(t *testing.T) {
	const label = "Blues的备用盘"
	const path = "/Volumes/" + label
	r := &reader{
		list: p(t, diskList{[]diskNode{{DeviceIdentifier: "disk6", Content: "FDisk_partition_scheme", Partitions: []diskNode{
			{DeviceIdentifier: "disk6s1", Content: "Windows_NTFS", VolumeName: label, MountPoint: path, Size: 1000202043392},
		}}}}),
		info: map[string][]byte{
			"disk6": p(t, map[string]any{"DeviceIdentifier": "disk6", "Content": "FDisk_partition_scheme", "Internal": false,
				"WholeDisk": true, "VirtualOrPhysical": "Physical", "WritableMedia": true}),
			// diskutil omits VolumeUUID, DiskUUID and VirtualOrPhysical on this slice.
			"disk6s1": p(t, map[string]any{"DeviceIdentifier": "disk6s1", "ParentWholeDisk": "disk6", "Content": "Windows_NTFS",
				"Internal": false, "WholeDisk": false, "PartitionMapPartition": true, "FilesystemType": "ntfs", "VolumeName": label,
				"TotalSize": 1000202039296, "MountPoint": path, "WritableMedia": true, "WritableVolume": false}),
		},
		mounts: []Mount{{Source: "/dev/disk6s1", Format: "ntfs", Path: path, ReadOnly: true}},
	}
	for _, key := range []string{"", uuid} {
		s, err := Scan(t.Context(), &mediaFixture{r, []string{key, key}})
		if err != nil || s.Incomplete != 0 || len(s.Drives) != 1 {
			t.Fatal(s, err)
		}
		d := s.Drives[0]
		if d.ID != "disk6s1" || d.Name != label || d.Format != "NTFS" || d.MountPoint != path || d.Bytes != 1000202039296 ||
			!d.ParentOnly || d.Managed || d.Access != "ro" || d.Protected || d.IdentityValue != key || (d.IdentityKind == "MediaSession") != (key != "") {
			t.Fatal(d)
		}
	}
}

func TestMountActionsRequireVerifiedIdentity(t *testing.T) {
	c := candidate{diskNode{DeviceIdentifier: "disk6s1"}, "disk6"}
	x := info{DeviceIdentifier: "disk6s1", Internal: physicalFlag(false), VirtualOrPhysical: "Physical", FilesystemType: "ntfs"}
	for _, tc := range []struct {
		parentOnly bool
		persistent string
		token      string
		want       bool
	}{
		{false, "", "", false}, {false, uuid, "", true}, {true, uuid, "", false},
		{true, "", second, true}, {true, uuid, second, true},
	} {
		x.parentOnly, x.DiskUUID, x.session = tc.parentOnly, tc.persistent, tc.token
		d, ok := probe(c, x, nil, true)
		if !ok || d.Allows("mount") != tc.want || d.Allows("mountReadOnly") != tc.want {
			t.Errorf("unexpected admission for %+v: %+v", tc, d)
		}
	}
}

func TestStableIdentityAndLiveTokenAreIndependent(t *testing.T) {
	c := candidate{diskNode{DeviceIdentifier: "disk6s1"}, "disk6"}
	x := info{DeviceIdentifier: "disk6s1", Internal: physicalFlag(false), VirtualOrPhysical: "Physical",
		FilesystemType: "ntfs", VolumeUUID: uuid, session: second}
	d, ok := probe(c, x, nil, true)
	if !ok || d.IdentityKind != "VolumeUUID" || d.IdentityValue != uuid || d.SessionToken != second {
		t.Fatal(d)
	}
	x.session = uuid
	replaced, _ := probe(c, x, nil, true)
	if replaced.Token == d.Token {
		t.Fatal("attachment changed without invalidating the snapshot")
	}
}

func TestAttachOpsKeepsNewestInstant(t *testing.T) {
	now := time.Now().UTC()
	listing := Listing{Drives: []Drive{{ID: "disk6s1"}}}
	older := ops.Record{Device: "disk6s1", Phase: "probing", UpdatedAt: now.Add(-time.Minute).In(time.FixedZone("east", 8*3600)).Format(time.RFC3339Nano)}
	newer := ops.Record{Device: "disk6s1", Phase: "done", UpdatedAt: now.Add(-time.Second).Format(time.RFC3339Nano)}
	for _, rows := range [][]ops.Record{{older, newer}, {newer, older}} {
		AttachOps(&listing, append(rows, ops.Record{Device: "disk6s1", UpdatedAt: "invalid"}))
		if got := listing.Drives[0].ActiveOp; got == nil || *got != newer {
			t.Fatalf("latest operation lost: %+v", got)
		}
	}
}

func TestAttachOps(t *testing.T) {
	now := time.Now().UTC()
	listing := Listing{Drives: []Drive{{ID: "disk6s1", Access: "ro"}, {ID: "disk7"}, {ID: "disk8"}}}
	record := func(id, phase string, age time.Duration) ops.Record {
		return ops.Record{Device: id, Phase: phase, UpdatedAt: now.Add(-age).Format(time.RFC3339Nano)}
	}
	AttachOps(&listing, []ops.Record{record("disk6s1", "booting_vm", time.Minute), record("disk7", "done", time.Second),
		record("disk8", "failed", time.Minute), record("disk9", "probing", time.Second)})
	if d := listing.Drives; d[0].Access != "ro" || d[0].ActiveOp.Phase != "booting_vm" || d[1].ActiveOp.Phase != "done" || d[2].ActiveOp != nil {
		t.Fatal(listing)
	}
	AttachOps(&listing, []ops.Record{record("disk6s1", "probing", time.Hour), record("disk7", "failed", -time.Hour), {Device: "disk8"}})
	if data, err := json.Marshal(listing); err != nil || strings.Contains(string(data), "active_op") {
		t.Fatal(string(data), err)
	}
}
