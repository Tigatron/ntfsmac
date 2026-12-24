//go:build darwin && arm64

package volume

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Tigatron/ntfsgo/internal/xpc"
	"golang.org/x/sys/unix"
)

func TestScanNoBrowseNFS(t *testing.T) {
	// The mount(8) line comes from getfsstat, including MNT_DONTBROWSE.
	// 172.27.1.2:/mnt/ntfsgo-disk6s1 on /Volumes/WorkDrive (nfs, nodev, nosuid, nobrowse, mounted by user)
	const id, path = "disk6s1", "/Volumes/WorkDrive"
	r := &reader{
		list: p(t, diskList{[]diskNode{{DeviceIdentifier: "disk6", Partitions: []diskNode{
			{DeviceIdentifier: id, Content: "Windows_NTFS"},
		}}}}),
		info: map[string][]byte{id: p(t, info{DeviceIdentifier: id, ParentWholeDisk: "disk6", Internal: physicalFlag(false),
			VirtualOrPhysical: "Physical", FilesystemType: "ntfs", VolumeUUID: uuid})},
	}
	var row unix.Statfs_t
	copy(row.Mntfromname[:], "172.27.1.2:/mnt/ntfsgo-"+id)
	copy(row.Mntonname[:], path)
	copy(row.Fstypename[:], "nfs")
	for _, tc := range []struct {
		name, access string
		flags        uint32
		noBrowse     bool
	}{
		{"rw/browsable", "rw", 0, false},
		{"rw/nobrowse", "rw", unix.MNT_DONTBROWSE, true},
		{"ro/browsable", "ro", unix.MNT_RDONLY, false},
		{"ro/nobrowse", "ro", unix.MNT_RDONLY | unix.MNT_DONTBROWSE, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row.Flags = unix.MNT_NODEV | unix.MNT_NOSUID | tc.flags
			m := mountFromStatfs(row)
			if m.ReadOnly != (tc.access == "ro") || m.NoBrowse != tc.noBrowse {
				t.Fatalf("flags %#x: %+v", row.Flags, m)
			}
			r.mounts = []Mount{m}
			confirmFallbacks(r.mounts, func() ([]byte, error) {
				return []byte("/dev/" + id + " on " + path + " (ntfs-3g, mounted by user) VM[cpus: 2, ram: 512 MiB]\n"), nil
			})
			drives := scan(t, r).Drives
			if len(drives) != 1 || !drives[0].Managed || drives[0].Access != tc.access || drives[0].NoBrowse != tc.noBrowse ||
				drives[0].MountPoint != path || !drives[0].Allows("unmount") {
				t.Fatal(drives)
			}
			for _, target := range []string{id, path} {
				if got := ResolveUnmount(r.mounts, target); got.State != Managed || got.Device != id || got.Mount != r.mounts[0] {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestStandaloneRegistryToken(t *testing.T) {
	const id = "disk91s1"
	slice := map[string]any{"BSD Name": id, "IOObjectClass": "IOMedia", "IORegistryEntryID": uint64(0x66778899aabbccdd), "Whole": false, "Content": "Windows_NTFS"}
	scheme := map[string]any{"IOObjectClass": "IOFDiskPartitionScheme", "IORegistryEntryChildren": []any{slice}}
	whole := map[string]any{"BSD Name": "disk91", "IOObjectClass": "IOMedia", "IORegistryEntryID": uint64(0x1234567890abcdef),
		"Whole": true, "Content": "FDisk_partition_scheme", "IORegistryEntryChildren": []any{scheme}}
	data := func() []byte { return p(t, []any{whole}) }
	if got := registryToken(data(), id); got != "12345678-90AB-CDEF-6677-8899AABBCCDD" {
		t.Fatalf("IOMedia IDs packed incorrectly: %q", got)
	}
	for _, target := range []string{"disk91", "disk92s1", "disk91s2", "invalid"} {
		if registryToken(data(), target) != "" {
			t.Fatalf("unrelated entry matched %q", target)
		}
	}
	for _, tc := range []struct {
		node map[string]any
		key  string
		bad  any
	}{
		{whole, "Whole", false}, {whole, "BSD Name", "disk9"}, {whole, "Content", "GUID_partition_scheme"},
		{scheme, "IOObjectClass", "Other"}, {scheme, "IORegistryEntryChildren", []any{slice, slice}},
		{slice, "Whole", true}, {slice, "Content", "Other"}, {slice, "IOObjectClass", "Other"},
		{slice, "IORegistryEntryID", 0}, {slice, "IORegistryEntryID", whole["IORegistryEntryID"]},
	} {
		old := tc.node[tc.key]
		tc.node[tc.key] = tc.bad
		if registryToken(data(), id) != "" {
			t.Errorf("accepted invalid %s", tc.key)
		}
		tc.node[tc.key] = old
	}
}

func TestDarwinConnection(t *testing.T) {
	ctx := t.Context()
	for _, d := range []Darwin{{}, {XPC: &xpc.Client{BridgePath: filepath.Join(t.TempDir(), "missing")}}} {
		if token := d.Connection(ctx, "disk91s1"); token != "" {
			t.Fatal("missing bridge provided an identity")
		}
	}
	path := filepath.Join(t.TempDir(), "fixture")
	script := `#!/bin/sh
set -eu
input=$(/bin/cat)
case "$input" in
  *'"action":"media-token"'*'"device":"disk91s1"'*) printf '%s' '{"ok":true,"data":{"token":"` + uuid + `"}}' ;;
  *) printf '%s' '{"ok":true,"data":{"token":"invalid"}}' ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d := Darwin{XPC: &xpc.Client{BridgePath: path}}
	if d.Connection(ctx, "disk91s1") != uuid || d.Connection(ctx, "disk91s2") != "" || d.Connection(ctx, "../disk91") != "" {
		t.Fatal("unexpected token result")
	}
	if _, err := d.Info(ctx, "/dev/disk91"); err != ErrChanged {
		t.Fatal(err)
	}
}
