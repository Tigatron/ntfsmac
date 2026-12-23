package volume

import (
	"context"
	"slices"
	"testing"
)

func partitionFixture(t *testing.T) *reader {
	t.Helper()
	root := diskNode{DeviceIdentifier: "disk9", Content: "FDisk_partition_scheme"}
	r := &reader{info: map[string][]byte{}}
	r.info["disk9"] = p(t, info{DeviceIdentifier: "disk9", ParentWholeDisk: "disk9", Internal: physicalFlag(false), VirtualOrPhysical: "Physical", WholeDisk: physicalFlag(true), DiskUUID: uuid})
	for _, suffix := range []string{"1", "5", "3", "4"} {
		id := "disk9s" + suffix
		label := "测试 " + suffix
		root.Partitions = append(root.Partitions, diskNode{DeviceIdentifier: id, VolumeName: label, Content: "Windows_NTFS"})
		r.info[id] = p(t, map[string]any{"DeviceIdentifier": id, "ParentWholeDisk": "disk9", "Internal": false, "FilesystemType": "ntfs", "WholeDisk": false, "PartitionMapPartition": true, "WritableMedia": true, "WritableVolume": false})
		r.mounts = append(r.mounts, Mount{Source: "/dev/" + id, Path: "/Volumes/" + label, Format: "ntfs", ReadOnly: true})
	}
	r.list = p(t, diskList{[]diskNode{root}})
	return r
}

func TestParentPhysicalSlices(t *testing.T) {
	r := partitionFixture(t)
	s := scan(t, r)
	if s.Incomplete != 0 || len(s.Drives) != 4 || s.Physical != 1 {
		t.Fatal(s)
	}
	if len(r.called) != 5 || !slices.Contains(r.called, "disk9") {
		t.Fatal(r.called)
	}
	for _, d := range s.Drives {
		if d.HasIdentity || !d.ParentOnly || d.Protected || d.Access != "ro" || !d.Allows("reveal") || d.Allows("mount") || d.Allows("unmount") || d.MountPoint != "/Volumes/"+d.Name {
			t.Fatal(d)
		}
		d.HasIdentity = true
		d.Identity = Identity{"VolumeUUID", second}
		if d.Allows("mount") {
			t.Fatal("no handoff on inherited type")
		}
		d.Managed = true
		if d.Allows("unmount") {
			t.Fatal("no unmount")
		}
		d.Managed = false
		d.Access = "off"
		if d.Allows("mountReadOnly") {
			t.Fatal("no handoff on unmounted slice")
		}
	}
	delete(r.info, "disk9")
	if s = scan(t, r); len(s.Drives) != 0 || s.Incomplete != 4 {
		t.Fatal("cached after disconnect", s)
	}
}

func TestRejectUnconfirmedSlice(t *testing.T) {
	for _, item := range []struct {
		key   string
		value any
	}{
		{"ParentWholeDisk", "disk8"}, {"WholeDisk", true}, {"PartitionMapPartition", false}, {"Internal", true}, {"VirtualOrPhysical", "Virtual"}, {"DeviceIdentifier", "disk9s4"},
	} {
		t.Run(item.key, func(t *testing.T) {
			r := partitionFixture(t)
			data := map[string]any{"DeviceIdentifier": "disk9s5", "ParentWholeDisk": "disk9", "Internal": false, "FilesystemType": "ntfs", "WholeDisk": false, "PartitionMapPartition": true}
			data[item.key] = item.value
			r.info["disk9s5"] = p(t, data)
			s := scan(t, r)
			if len(s.Drives) != 3 || s.Incomplete != 1 {
				t.Fatal(s)
			}
			for _, d := range s.Drives {
				if d.ID == "disk9s5" {
					t.Fatal(d)
				}
			}
		})
	}
}
func TestRequireExternalPhysicalParent(t *testing.T) {
	for _, item := range []struct {
		key   string
		value any
	}{
		{"Internal", true}, {"Internal", nil}, {"WholeDisk", false}, {"WholeDisk", nil}, {"ParentWholeDisk", "disk1"}, {"VirtualOrPhysical", "Virtual"}, {"VirtualOrPhysical", nil}, {"PartitionMapPartition", true}, {"DeviceIdentifier", "disk90"},
	} {
		t.Run(item.key, func(t *testing.T) {
			r := partitionFixture(t)
			data := map[string]any{"DeviceIdentifier": "disk9", "ParentWholeDisk": "disk9", "Internal": false, "VirtualOrPhysical": "Physical", "WholeDisk": true}
			if item.value == nil {
				delete(data, item.key)
			} else {
				data[item.key] = item.value
			}
			r.info["disk9"] = p(t, data)
			s := scan(t, r)
			if len(s.Drives) != 0 || s.Incomplete != 4 {
				t.Fatal(s)
			}
		})
	}
}

type mediaFixture struct {
	*reader
	keys []string
}

func (r *mediaFixture) Connection(_ context.Context, _ string) string {
	v := r.keys[0]
	r.keys = r.keys[1:]
	return v
}
func TestConnectionReuse(t *testing.T) {
	r := partitionFixture(t)
	r.list = p(t, diskList{[]diskNode{{DeviceIdentifier: "disk9", Partitions: []diskNode{{DeviceIdentifier: "disk9s5", Content: "Windows_NTFS"}}}}})
	r.info["disk9s5"] = p(t, map[string]any{"DeviceIdentifier": "disk9s5", "Content": "Windows_NTFS", "ParentWholeDisk": "disk9", "Internal": false, "FilesystemType": "ntfs", "WholeDisk": false, "PartitionMapPartition": true, "WritableMedia": true, "WritableVolume": false})
	query := func(keys ...string) Listing {
		result, err := Scan(t.Context(), &mediaFixture{r, keys})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	a := query(uuid, uuid).Drives[0]
	if !a.HasIdentity || !a.Session || a.SessionToken != uuid || !a.ParentOnly || !a.Allows("mount") || a.Allows("unmount") {
		t.Fatal(a)
	}
	if got := query(uuid, second); got.Incomplete != 1 || len(got.Drives) != 0 {
		t.Fatal(got)
	}
	if _, err := query(second, second).Resolve(a.ID, a.Token); err == nil {
		t.Fatal("replug accepted")
	}
	if query("").Drives[0].Allows("mount") {
		t.Fatal("missing IOMedia")
	}
}
