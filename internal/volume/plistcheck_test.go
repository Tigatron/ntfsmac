package volume

import (
	"testing"

	"howett.net/plist"
)

func TestWritableMediaTriState(t *testing.T) {
	for _, value := range []any{true, false, nil} {
		infoMap := map[string]any{"Internal": false, "VirtualOrPhysical": "Physical", "DeviceIdentifier": "disk4s1", "FilesystemType": "ntfs"}
		if value != nil {
			infoMap["WritableMedia"] = value
		}
		data := p(t, infoMap)
		var x info
		if _, err := plist.Unmarshal(data, &x); err != nil {
			t.Fatal(err)
		}
		if (value == nil) != (x.WritableMedia == nil) || (value != nil && value != *x.WritableMedia) {
			t.Fatalf("incorrect flag %v", value)
		}
		d, ok := probe(candidate{diskNode{DeviceIdentifier: "disk4s1"}, "disk4"}, x, nil, true)
		if !ok || d.Protected != (value == false) {
			t.Fatalf("value %v %+v", value, d)
		}
	}
}

func TestRequireExplicitExternalPhysicalDisk(t *testing.T) {
	for _, internal := range []any{false, true, nil} {
		for _, kind := range []any{"Physical", "Virtual", nil, "physical"} {
			data := map[string]any{"DeviceIdentifier": "disk7", "FilesystemType": "ntfs", "VolumeUUID": uuid}
			if internal != nil {
				data["Internal"] = internal
			}
			if kind != nil {
				data["VirtualOrPhysical"] = kind
			}
			var x info
			if _, err := plist.Unmarshal(p(t, data), &x); err != nil {
				t.Fatal(err)
			}
			d, ok := probe(candidate{diskNode{DeviceIdentifier: "disk7"}, "disk7"}, x, nil, true)
			if (internal == false && kind == "Physical") != ok || (!ok && d.ID != "") {
				t.Errorf("internal=%v kind=%v accepted=%t", internal, kind, ok)
			}
		}
	}
}
