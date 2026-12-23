package cli

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

type driveStatus struct {
	volume.Drive
	Security *xpc.SecuritySessionStatus `json:"security"`
}

func driveText(v volume.Drive) string {
	line := fmt.Sprintf("%s  %s  %s  %d B", v.ID, v.Format, v.Access, v.Bytes)
	if v.Managed {
		line += "  managed"
	}
	if v.ActiveOp != nil {
		line += "  " + v.ActiveOp.Phase
	}
	return line
}

func (d Deps) volumes(ctx context.Context, o options) (any, string, *Error) {
	listing, err := volume.Scan(ctx, d.Reader)
	if err != nil {
		return nil, "", failure("ERR_UNREADABLE")
	}
	records, _ := ops.ReadDir(d.OpsDir)
	listing.Drives = slices.DeleteFunc(listing.Drives, func(v volume.Drive) bool { return !v.Verified })
	if o.command == "status" {
		// Disk Arbitration may briefly lose a slice during a handoff. Preserve
		// live progress, without presenting an operation as a verified disk.
		now := time.Now()
		for _, r := range records {
			if !r.Finished() && r.Recent(now) && !slices.ContainsFunc(listing.Drives, func(v volume.Drive) bool { return v.ID == r.Device }) {
				listing.Drives = append(listing.Drives, volume.Drive{ID: r.Device, Access: "unknown"})
			}
		}
	}
	volume.AttachOps(&listing, records)
	var lines []string
	statuses := []driveStatus{}
	for _, v := range listing.Drives {
		if o.command == "list" {
			lines = append(lines, driveText(v))
			continue
		}
		if o.target != "" && v.ID != o.target || o.target == "" && !v.Managed && v.ActiveOp == nil {
			continue
		}
		s := driveStatus{Drive: v}
		line := driveText(v)
		if v.Managed {
			s.Security, _ = d.XPC.SecurityStatus(ctx, v.ID)
			if s.Security == nil {
				line += "  security unavailable"
			} else {
				line += "  security " + s.Security.Overall
			}
		}
		lines = append(lines, line)
		statuses = append(statuses, s)
	}
	if len(lines) == 0 {
		lines = append(lines, "没有匹配的卷。")
	}
	text := strings.Join(lines, "\n")
	if o.command == "list" {
		return listing, text, nil
	}
	if o.target != "" {
		if len(statuses) == 0 {
			return nil, "", failure("ERR_TARGET_NOT_FOUND")
		}
		return statuses[0], text, nil
	}
	return map[string]any{"drives": statuses}, text, nil
}

func (d Deps) diagnose(ctx context.Context, cfg config.Config) (any, string, *Error) {
	st, err := os.Lstat(identity.RuntimePrefix)
	exists := err == nil && st.IsDir()
	s := shim.Inspect(d.Shim)
	records, opsErr := ops.ReadDir(d.OpsDir)
	active, now := 0, time.Now()
	for _, r := range records {
		if !r.Finished() && r.Recent(now) {
			active++
		}
	}
	// Share a short deadline and report each probe independently. A locked
	// session still proves that the bridge can answer a read-only request.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	bridge, helper, fda := "unavailable", "unavailable", "unavailable"
	if _, err := d.XPC.SessionCheck(ctx); err == nil {
		bridge = "available"
		if _, err := d.XPC.HelperVersion(ctx); err == nil {
			helper = "available"
		}
		if granted, err := d.XPC.CheckFDA(ctx); err == nil {
			fda = "denied"
			if granted {
				fda = "granted"
			}
		}
	}
	version := macOSVersion()
	data := map[string]any{
		"arch": runtime.GOARCH, "macos_version": version, "version": identity.Version,
		"runtime_exists": exists, "shim": s.State, "path_shadowed": s.ShadowedBy != "",
		"config": cfg, "active_ops": active, "ops_available": opsErr == nil,
		"bridge": bridge, "helper": helper, "fda": fda,
	}
	text := fmt.Sprintf("NTFSGo %s  macOS %s  %s\nruntime %t  shim %s  shadowed %t  active ops %d\nbridge %s  helper %s  FDA %s\n%s",
		identity.Version, version, runtime.GOARCH, exists, s.State, s.ShadowedBy != "", active, bridge, helper, fda, configText(cfg))
	return data, text, nil
}

func configText(c config.Config) string {
	return fmt.Sprintf("allow_cli_mutations=%t\nconfirm_cli_mutations=%t\ncli_default_read_only=%t\ndefault_fs_driver=%s\npreserve_private_relay=%t",
		c.AllowCLIMutations, c.ConfirmCLIMutations, c.CLIDefaultReadOnly, c.DefaultFSDriver, c.PreservePrivateRelay)
}

func (d Deps) settings(args []string, cfg config.Config) (any, string, *Error) {
	if len(args) == 1 {
		return cfg, configText(cfg), nil
	}
	key := args[1]
	flags := map[string]*bool{
		"allow_cli_mutations": &cfg.AllowCLIMutations, "confirm_cli_mutations": &cfg.ConfirmCLIMutations,
		"cli_default_read_only": &cfg.CLIDefaultReadOnly, "preserve_private_relay": &cfg.PreservePrivateRelay,
	}
	var value any
	if flag := flags[key]; flag != nil {
		if args[0] == "set" {
			if args[2] != "true" && args[2] != "false" {
				return nil, "", failure("ERR_INVALID_ARGS")
			}
			*flag = args[2] == "true"
		}
		value = *flag
	} else if key == "default_fs_driver" {
		if args[0] == "set" {
			if args[2] != "ntfs-3g" && args[2] != "ntfs3" {
				return nil, "", failure("ERR_INVALID_ARGS")
			}
			cfg.DefaultFSDriver = args[2]
		}
		value = cfg.DefaultFSDriver
	} else {
		return nil, "", failure("ERR_INVALID_ARGS")
	}
	if args[0] == "set" && config.Save(d.ConfigDir, cfg) != nil {
		return nil, "", failure("ERR_CONFIG_INVALID")
	}
	return map[string]any{key: value}, fmt.Sprintf("%s=%v", key, value), nil
}
