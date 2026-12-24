package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/volume"
)

const usage = `ntfsgo list [--json]
ntfsgo status [device] [--json]
ntfsgo mount <device> [--read-only | --read-write] [--no-browse] [--fs-driver ntfs-3g|ntfs3]
    [--uuid <id>] [--mount-point /Volumes/<name>] [--bitlocker-credential-stdin]
    [--idempotent] [--dry-run] [--no-auth-prompt] [--json | --jsonl]
ntfsgo unmount <device | /Volumes/name> [--idempotent] [--dry-run] [--no-auth-prompt] [--json | --jsonl]
ntfsgo preflight (--dir <absolute-path> | --stdin | --sample) [--include-safe] [--json]
ntfsgo diagnose [--json]
ntfsgo shim status [--json]
ntfsgo shim install [--force-backup] [--no-auth-prompt] [--json]
ntfsgo shim uninstall [--restore-backup] [--no-auth-prompt] [--json]
ntfsgo config get [key] [--json]
ntfsgo config set <key> <value> [--json]
ntfsgo version [--json]
ntfsgo help [--json]`

// ShouldRunCLI takes os.Args[1:]. Unknown launch arguments belong to the desktop.
func ShouldRunCLI(args []string) (bool, []string) {
	if len(args) != 0 {
		switch args[0] {
		case "--cli":
			return true, args[1:]
		case "list", "status", "mount", "unmount", "preflight", "diagnose", "shim", "config", "version", "help", "-h", "--help", "-v", "--version":
			return true, args
		}
	}
	return false, args
}

type options struct {
	command, target, source, path string
	driver, uuid, mountPoint      string
	args                          []string
	json, jsonl, includeSafe      bool
	readOnly, readWrite, stdinKey bool
	noBrowse                      bool
	idempotent, dryRun, noAuth    bool
	forceBackup, restoreBackup    bool
}

// Match the helper's custom path restrictions. Kernel paths never pass through
// this validator or through path cleaning before ownership comparison.
func validPath(path string) bool {
	return strings.HasPrefix(path, "/Volumes/") && filepath.Clean(path) == path && len(path) < 1023 &&
		utf8.ValidString(path) && !strings.Contains(path, "..") && !strings.ContainsAny(path, "\"'`$\\;&|<>(){}*?~") &&
		!strings.ContainsFunc(path, func(r rune) bool {
			return unicode.IsControl(r) || r != '\u200d' && unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
		})
}

// Parse only exact flag spellings. The output mode must survive invalid args.
func parse(args []string) (options, *Error) {
	o := options{json: slices.Contains(args, "--json"), jsonl: slices.Contains(args, "--jsonl")}
	invalid := failure("ERR_INVALID_ARGS")
	if len(args) > 0 && args[0] == "--cli" {
		_, args = ShouldRunCLI(args)
		if len(args) == 0 {
			o.command = "help"
			return o, nil
		}
	}
	if len(args) == 0 {
		return o, invalid
	}
	if known, _ := ShouldRunCLI(args); !known || args[0] == "--cli" {
		o.command = "unknown"
		return o, invalid
	}
	o.command = args[0]
	if o.command == "preflight" {
		invalid.Message = errArgs.Error()
	}
	switch o.command {
	case "-h", "--help":
		o.command = "help"
	case "-v", "--version":
		o.command = "version"
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		o.command = "help"
		return o, nil
	}
	mount := o.command == "mount"
	disk := mount || o.command == "unmount"
	if o.jsonl && (o.json || !disk) {
		return o, invalid
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			o.args = append(o.args, arg)
			continue
		}
		if seen[arg] {
			return o, invalid
		}
		seen[arg] = true
		switch {
		case arg == "--json" || arg == "--jsonl":
		case disk && arg == "--dry-run":
			o.dryRun = true
		case disk && arg == "--idempotent":
			o.idempotent = true
		case (disk || o.command == "shim") && arg == "--no-auth-prompt":
			o.noAuth = true
		case mount && arg == "--read-only":
			o.readOnly = true
		case mount && arg == "--read-write":
			o.readWrite = true
		case mount && arg == "--no-browse":
			o.noBrowse = true
		case mount && arg == "--bitlocker-credential-stdin":
			o.stdinKey = true
		case mount && (arg == "--uuid" || arg == "--mount-point" || arg == "--fs-driver"):
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return o, invalid
			}
			switch arg {
			case "--uuid":
				o.uuid = args[i]
			case "--mount-point":
				o.mountPoint = args[i]
				if !validPath(o.mountPoint) {
					return o, invalid
				}
			case "--fs-driver":
				o.driver = args[i]
				if o.driver != "ntfs-3g" && o.driver != "ntfs3" {
					return o, invalid
				}
			}
		case o.command == "shim" && arg == "--force-backup":
			o.forceBackup = true
		case o.command == "shim" && arg == "--restore-backup":
			o.restoreBackup = true
		case o.command == "preflight" && arg == "--include-safe":
			o.includeSafe = true
		case o.command == "preflight" && o.source == "" && (arg == "--stdin" || arg == "--dir" || arg == "--sample"):
			o.source = arg
			if arg == "--dir" {
				i++
				if i == len(args) || !filepath.IsAbs(args[i]) {
					return o, invalid
				}
				o.path = args[i]
			}
		default:
			return o, invalid
		}
	}
	switch o.command {
	case "mount", "unmount", "status":
		if len(o.args) == 0 {
			if disk {
				return o, failure("ERR_TARGET_REQUIRED")
			}
			return o, nil
		}
		o.target = o.args[0]
		if len(o.args) != 1 || o.readOnly && o.readWrite ||
			!volume.ValidDevice(o.target) && !(o.command == "unmount" && validPath(o.target)) {
			return o, invalid
		}
	case "shim":
		if len(o.args) != 1 {
			return o, invalid
		}
		switch o.args[0] {
		case "status":
			if o.forceBackup || o.restoreBackup || o.noAuth {
				return o, invalid
			}
		case "install":
			if o.restoreBackup {
				return o, invalid
			}
		case "uninstall":
			if o.forceBackup {
				return o, invalid
			}
		default:
			return o, invalid
		}
	case "config":
		if len(o.args) == 0 || !(o.args[0] == "get" && len(o.args) <= 2 || o.args[0] == "set" && len(o.args) == 3) {
			return o, invalid
		}
	default:
		if len(o.args) != 0 || o.command == "preflight" && o.source == "" {
			return o, invalid
		}
	}
	return o, nil
}
