package identity

import "testing"

func TestProductIdentity(t *testing.T) {
	for _, pair := range [][2]string{
		{ProductName, "ntfsgo"}, {AppDisplayName, "NTFSGo"}, {AppBundleName, "NTFSGo.app"},
		{BundleID, "io.github.tigatron.ntfsgo"}, {HelperLabel, "io.github.tigatron.ntfsgo.helper"},
		{RightPrefix, "io.github.tigatron.ntfsgo."},
		{RuntimePrefix, "/Library/Application Support/io.github.tigatron.ntfsgo/runtime"},
		{StagingRoot, "/private/var/db/io.github.tigatron.ntfsgo"},
		{SecurityStateDir, "/var/run/io.github.tigatron.ntfsgo/security"},
		{OpsStateDir, "/var/run/io.github.tigatron.ntfsgo/ops"},
		{PFAnchorPrefix, "com.apple/ntfsgo-"}, {ExportAliasPrefix, "ntfsgo-"},
		{CLIShimPath, "/usr/local/bin/ntfsgo"}, {CLIShimMarker, "# NTFSGO_MANAGED_SHIM"},
		{CLIBackupDir, "/Library/Application Support/io.github.tigatron.ntfsgo/cli-backups"},
		{UserProfileRelPath, "Library/Application Support/ntfsgo"}, {UserLogsRelPath, "Library/Logs/ntfsgo"},
		{Version, "0.1.0-dev"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("got %q, want %q", pair[0], pair[1])
		}
	}
}

func TestValidateDevice(t *testing.T) {
	for _, id := range []string{"disk0", "disk00", "disk10", "disk1s2", "disk123s045"} {
		if !ValidateDevice(id) {
			t.Errorf("rejected %q", id)
		}
	}
	for _, id := range []string{"", "disk", "disk1s", "disks1", "disk1s2s3", "disk1S2", "Disk0", "rdisk1", "/dev/disk1", "disk-1", "disk１", "disk1s١", " disk1", "disk1 ", "disk1\n", "disk1\r\n", "disk\t1", "disk1\x00", "disk1;ls", "disk1\xff"} {
		if ValidateDevice(id) {
			t.Errorf("accepted %q", id)
		}
	}
}
