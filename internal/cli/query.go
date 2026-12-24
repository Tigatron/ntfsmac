package cli

import (
	"context"
	"fmt"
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
	s := shim.Inspect(d.Shim)
	records, opsErr := ops.ReadDir(d.OpsDir)
	active, now := 0, time.Now()
	for _, r := range records {
		if !r.Finished() && r.Recent(now) {
			active++
		}
	}
	health := d.XPC.Diagnose(ctx)
	bridge, helper, fda, exists := health.Bridge, health.Helper, health.FDA, health.RuntimeExists
	version := macOSVersion()
	disabled := d.Defaults.DSStoreNetworkDisabled(ctx)
	data := map[string]any{
		"arch": runtime.GOARCH, "macos_version": version, "version": identity.Version,
		"runtime_exists": exists, "shim": s.State, "path_shadowed": s.ShadowedBy != "",
		"config": cfg, "active_ops": active, "ops_available": opsErr == nil,
		"bridge": bridge, "helper": helper, "fda": fda, "ds_store_network_disabled": disabled,
	}
	text := fmt.Sprintf("NTFSGo %s  macOS %s  %s\nruntime %t  shim %s  shadowed %t  active ops %d\nbridge %s  helper %s  FDA %s\nds_store_network_disabled=%t\n%s",
		identity.Version, version, runtime.GOARCH, exists, s.State, s.ShadowedBy != "", active, bridge, helper, fda, disabled, configText(cfg))
	return data, text, nil
}

func configText(c config.Config) string {
	return fmt.Sprintf("allow_cli_mutations=%t\nconfirm_cli_mutations=%t\ncli_default_read_only=%t\ndefault_fs_driver=%s\npreserve_private_relay=%t\nauto_open_finder=%t",
		c.AllowCLIMutations, c.ConfirmCLIMutations, c.CLIDefaultReadOnly, c.DefaultFSDriver, c.PreservePrivateRelay, c.AutoOpenFinder)
}

func (d Deps) settings(args []string, cfg config.Config) (any, string, *Error) {
	if len(args) == 1 {
		return cfg, configText(cfg), nil
	}
	key := args[1]
	var update *string
	if args[0] == "set" {
		update = &args[2]
	}
	value, err := cfg.Setting(key, update)
	if err != nil {
		return nil, "", failure("ERR_INVALID_ARGS")
	}
	if args[0] == "set" && config.Save(d.ConfigDir, cfg) != nil {
		return nil, "", failure("ERR_CONFIG_INVALID")
	}
	return map[string]any{key: value}, fmt.Sprintf("%s=%v", key, value), nil
}
