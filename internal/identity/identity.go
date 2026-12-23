// Package identity defines the product identifiers shared with the app and helper.
package identity

import "regexp"

const (
	ProductName        = "ntfsgo"
	AppDisplayName     = "NTFSGo"
	AppBundleName      = AppDisplayName + ".app"
	BundleID           = "io.github.tigatron." + ProductName
	HelperLabel        = BundleID + ".helper"
	RightPrefix        = BundleID + "."
	RuntimePrefix      = "/Library/Application Support/" + BundleID + "/runtime"
	StagingRoot        = "/private/var/db/" + BundleID
	SecurityStateDir   = "/var/run/" + BundleID + "/security"
	OpsStateDir        = "/var/run/" + BundleID + "/ops"
	PFAnchorPrefix     = "com.apple/" + ProductName + "-"
	ExportAliasPrefix  = ProductName + "-"
	CLIShimPath        = "/usr/local/bin/" + ProductName
	CLIShimMarker      = "# NTFSGO_MANAGED_SHIM"
	CLIBackupDir       = "/Library/Application Support/" + BundleID + "/cli-backups"
	UserProfileRelPath = "Library/Application Support/" + ProductName
	UserLogsRelPath    = "Library/Logs/" + ProductName
)

// Version may be set at build time with -ldflags -X.
var Version = "0.1.0-dev"

var device = regexp.MustCompile(`^disk[0-9]+(s[0-9]+)?$`)

// ValidateDevice accepts only bare whole-disk and partition identifiers.
func ValidateDevice(id string) bool { return device.MatchString(id) }
