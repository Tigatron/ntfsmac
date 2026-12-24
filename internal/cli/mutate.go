package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

func credential(in io.Reader) (string, *Error) {
	if f, ok := in.(*os.File); ok {
		if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return "", failure("ERR_INVALID_ARGS")
		}
	}
	// Require exactly one bounded line, allowing a final LF or CRLF. Read one
	// byte beyond the longest valid input to detect truncation and extra lines.
	b, err := io.ReadAll(io.LimitReader(in, 256+2+1))
	defer clear(b)
	if err != nil {
		return "", failure("ERR_UNREADABLE")
	}
	if bytes.HasSuffix(b, []byte("\n")) {
		b = bytes.TrimSuffix(b[:len(b)-1], []byte("\r"))
	}
	if len(b) == 0 || len(b) > 256 || !utf8.Valid(b) || bytes.ContainsAny(b, "\x00\r\n") {
		return "", failure("ERR_INVALID_ARGS")
	}
	return string(b), nil
}

func (d Deps) stage(command, opID, phase string) error {
	return json.NewEncoder(d.Stdout).Encode(map[string]any{
		"schema": 1, "type": "stage", "command": command, "op_id": opID, "phase": phase,
	})
}

// Stream only transitions published for this request. A stale record for the
// same BSD name must never be interpreted as the current operation's result.
func (d Deps) progress(command, device, opID string, call func() error) error {
	if err := d.stage(command, opID, "authorization"); err != nil {
		return err
	}
	finished := make(chan error, 1)
	go func() { finished <- call() }()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case err := <-finished:
			return err
		case <-ticker.C:
			r, err := ops.ReadDevice(d.OpsDir, device)
			if err == nil && r.OpID == opID && r.Action == command && r.Phase != last && !r.Finished() {
				last = r.Phase
				_ = d.stage(command, opID, last)
			}
		}
	}
}

func (d Deps) mutate(ctx context.Context, o options, cfg config.Config, opID string) (data any, text string, problem *Error) {
	start := time.Now()
	audit := config.AuditEntry{Source: "cli", Action: o.command, OpID: opID}
	if o.command == "shim" {
		audit.Action = o.args[0] + "-cli-shim"
	} else if volume.ValidDevice(o.target) {
		audit.Device = o.target
	}
	noOp := false
	if !o.dryRun {
		defer func() {
			if noOp {
				return
			}
			audit.DurationMS = time.Since(start).Milliseconds()
			audit.ResultCode = "OK"
			if problem != nil {
				audit.ResultCode = problem.Code
			}
			// Never turn a completed privileged operation into a retry on log failure.
			if err := config.AppendAudit(d.ConfigDir, audit); err != nil {
				if problem != nil {
					problem.Hint += " 未能保存审计记录。"
				} else if fields, ok := data.(map[string]any); ok {
					fields["audit_written"] = false
					text += " 未能保存审计记录。"
				}
			}
		}()
	}
	if o.jsonl && d.stage(o.command, opID, "preflight") != nil {
		return nil, "", failure("ERR_UNREADABLE")
	}
	if !cfg.AllowCLIMutations {
		return nil, "", failure("ERR_CLI_MUTATION_DISABLED")
	}
	opts := xpc.MutationOptions{Source: "cli", OpID: opID, CallerPID: int32(os.Getpid()),
		ConfirmTarget: &cfg.ConfirmCLIMutations, NoAuthPrompt: o.noAuth}
	if o.command == "shim" {
		return d.updateShim(ctx, o, opts)
	}
	if d.Reader == nil {
		return nil, "", failure("ERR_UNREADABLE")
	}
	plan := map[string]any{"confirm_target": cfg.ConfirmCLIMutations, "requires_auth": true}
	var mount xpc.MountRequest
	if o.command == "mount" {
		readOnly := o.readOnly || !o.readWrite && cfg.CLIDefaultReadOnly
		action := "mount"
		audit.Mode = "read-write"
		if readOnly {
			action = "mountReadOnly"
			audit.Mode = "read-only"
		}
		driver := cfg.DefaultFSDriver
		if o.driver != "" {
			driver = o.driver
		}
		listing, err := volume.Scan(ctx, d.Reader)
		if err != nil {
			return nil, "", failure("ERR_UNREADABLE")
		}
		var target volume.Drive
		for _, v := range listing.Drives {
			if v.ID == o.target && v.Verified {
				target = v
				break
			}
		}
		if target.ID == "" {
			return nil, "", failure("ERR_TARGET_NOT_FOUND")
		}
		if !readOnly && target.Protected {
			return nil, "", failure("ERR_MEDIA_READ_ONLY")
		}
		if o.uuid != "" && !strings.EqualFold(o.uuid, target.Identity.Value) {
			return nil, "", failure("ERR_MEDIA_CHANGED")
		}
		if !listing.MountsAvailable {
			return nil, "", failure("ERR_UNREADABLE")
		}
		driver = target.Driver(driver)
		plan["device"], plan["mode"], plan["driver"] = target.ID, audit.Mode, driver
		if target.Managed {
			if !o.idempotent {
				return nil, "", failure("ERR_ALREADY_MOUNTED")
			}
			modeMatches := readOnly && target.Access == "ro" || !readOnly && target.Access == "rw"
			if modeMatches && target.NoBrowse == o.noBrowse {
				noOp = true
				plan["already_mounted"], plan["requires_auth"] = true, false
				plan["no_browse"] = target.NoBrowse
				if o.dryRun {
					plan["dry_run"] = true
				}
				return plan, target.ID + " 已按请求模式挂载。", nil
			}
			e := failure("ERR_ALREADY_MOUNTED")
			e.Hint = "--idempotent 要求读写模式和 --no-browse 选项均与当前挂载一致。"
			switch {
			case o.noBrowse && !target.NoBrowse:
				e.Message = "当前卷已按可浏览模式挂载。请先卸载，再使用 --no-browse 重新挂载。"
			case !o.noBrowse && target.NoBrowse:
				e.Message = "当前卷已按隐藏模式挂载。请先卸载，重新挂载时省略 --no-browse。"
			default:
				e.Message = "当前卷的读写模式与请求不符。请先卸载，再按所需模式重新挂载。"
			}
			return nil, "", e
		}
		if o.dryRun {
			plan["no_browse"] = o.noBrowse
		}
		if !target.Allows(action) {
			return nil, "", failure("ERR_MEDIA_CHANGED")
		}
		if o.mountPoint != "" {
			plan["mount_point"] = o.mountPoint
		}
		mount = target.MountRequest(opts, driver, readOnly)
		mount.MountPoint = o.mountPoint
		mount.NoBrowse = o.noBrowse
	} else {
		mounts, err := d.Reader.Mounts()
		if err != nil {
			return nil, "", failure("ERR_UNREADABLE")
		}
		target := volume.ResolveUnmount(mounts, o.target)
		audit.Device = target.Device
		plan["device"] = target.Device
		switch target.State {
		case volume.Managed:
			// Only a confirmed managed mount can proceed to planning or authorization.
		case volume.Native:
			return map[string]any{"device": target.Device, "managed": false, "native_mounted": true,
				"mount_point": target.Mount.Path}, "", failure("ERR_NOT_MANAGED")
		case volume.Unmounted:
			if !o.idempotent {
				return nil, "", failure("ERR_TARGET_NOT_FOUND")
			}
			noOp = true
			plan["already_unmounted"], plan["requires_auth"] = true, false
			return plan, "目标已处于未挂载状态。", nil
		default:
			return nil, "", failure("ERR_MEDIA_CHANGED")
		}
	}
	if o.dryRun {
		plan["dry_run"] = true
		return plan, fmt.Sprintf("预演 %s %s %s，执行时需要授权。", o.command, audit.Device, audit.Mode), nil
	}
	if o.stdinKey {
		mount.RecoveryKey, problem = credential(d.Stdin)
		if problem != nil {
			return nil, "", problem
		}
	}
	if o.noAuth {
		return nil, "", failure("ERR_AUTH_REQUIRED")
	}
	call := func() error {
		if o.command == "mount" {
			_, err := d.XPC.Mount(ctx, mount)
			return err
		}
		_, err := d.XPC.Unmount(ctx, o.target, opts)
		return err
	}
	var err error
	if o.jsonl {
		err = d.progress(o.command, audit.Device, opID, call)
	} else {
		err = call()
	}
	if err != nil {
		return nil, "", bridgeError(err, "ERR_"+strings.ToUpper(o.command)+"_FAILED")
	}
	return plan, fmt.Sprintf("%s %s 完成。", o.command, audit.Device), nil
}

func (d Deps) updateShim(ctx context.Context, o options, opts xpc.MutationOptions) (any, string, *Error) {
	if o.noAuth {
		return nil, "", failure("ERR_AUTH_REQUIRED")
	}
	var result xpc.MutationResult
	var err error
	if o.args[0] == "install" {
		result, err = d.XPC.InstallCLIShim(ctx, o.forceBackup, opts)
	} else {
		result, err = d.XPC.UninstallCLIShim(ctx, o.restoreBackup, opts)
	}
	if err != nil {
		problem := bridgeError(err, "ERR_SHIM_IO")
		switch result.ConflictType {
		case "foreign_file", "modified_shim", "symlink", "other":
			return map[string]string{"conflict_type": result.ConflictType}, "", problem
		}
		return nil, "", problem
	}
	return map[string]any{"action": o.args[0]}, "shim " + o.args[0] + " 完成。", nil
}
