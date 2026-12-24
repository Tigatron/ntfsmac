package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

type ActionResult struct {
	Message string `json:"message"`
}

type ShimActionResult struct {
	Message      string `json:"message"`
	Code         string `json:"code"`
	ConflictType string `json:"conflict_type"`
}

var actions = []string{"mount", "mountReadOnly", "remountReadWrite", "remountReadOnly", "unmount", "reveal", "copy"}

func allowed(v volume.Drive, action string) bool {
	if action == "copy" {
		return v.Allows("reveal")
	}
	return v.Allows(action)
}

var busy = errors.New("操作正在进行，请稍后再试。")

// Every privileged step gets a fresh ID and authorization. Only closed codes
// reach the renderer or audit log, even if a faulty bridge echoes input.
func (d *Desktop) mutate(action, device, mode string, call func(xpc.MutationOptions) (xpc.MutationResult, error)) (ShimActionResult, error) {
	start := time.Now()
	opts := xpc.MutationOptions{Source: "gui", OpID: rand.Text(), CallerPID: int32(os.Getpid())}
	result, err := call(opts)
	defer d.notifyChange()
	r := ShimActionResult{Code: "OK", Message: "操作完成"}
	if err != nil {
		r.Code = "ERR_BRIDGE_UNAVAILABLE"
		var remote *xpc.Error
		if errors.As(err, &remote) {
			r.Code = remote.Code
			if !config.ValidResultCode(r.Code) || r.Code == "OK" {
				r.Code = "ERR_OPERATION_FAILED"
			}
		}
		r.Message = "操作未完成 · " + r.Code
		if r.Code == "ERR_SHIM_CONFLICT" && (result.ConflictType == "foreign_file" || result.ConflictType == "symlink" || result.ConflictType == "other") {
			r.ConflictType = result.ConflictType
		}
	}
	entry := config.AuditEntry{Source: opts.Source, Action: action, Device: device, Mode: mode,
		OpID: opts.OpID, ResultCode: r.Code, DurationMS: time.Since(start).Milliseconds()}
	if config.AppendAudit(d.configDir, entry) != nil {
		r.Message += "，未能保存审计记录"
	}
	if err != nil {
		return r, errors.New(r.Message)
	}
	return r, nil
}

func (d *Desktop) Act(ctx context.Context, id, token, action, recoveryKey string) (ActionResult, error) {
	return d.act(ctx, id, token, action, recoveryKey, nil)
}

// A window can request the revalidated path and decide whether to copy it
// on its UI thread. Other callers copy immediately as part of the action.
func (d *Desktop) act(ctx context.Context, id, token, action, recoveryKey string, copyPath *string) (ActionResult, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	d.ClearCachedScan()
	if !slices.Contains(actions, action) || !volume.ValidDevice(id) || token == "" {
		return ActionResult{}, volume.ErrChanged
	}
	sample := d.demoSnapshot()
	listing, err := d.scan(ctx, sample)
	if err != nil {
		return ActionResult{}, err
	}
	v, err := listing.Resolve(id, token)
	if err != nil || !allowed(v, action) {
		return ActionResult{}, volume.ErrChanged
	}
	needsKey := v.Format == "BitLocker" && action != "reveal" && action != "copy" && action != "unmount"
	if needsKey != (recoveryKey != "") || len(recoveryKey) > 256 || !utf8.ValidString(recoveryKey) || strings.ContainsAny(recoveryKey, "\x00\r\n") {
		return ActionResult{}, errors.New("请核对 BitLocker 密码或恢复密钥。")
	}
	if sample != nil {
		d.mu.Lock()
		result, err := d.sample.act(v, action)
		d.mu.Unlock()
		if err == nil && action != "copy" && action != "reveal" {
			d.notifyChange()
		}
		return result, err
	}
	switch action {
	case "copy":
		if copyPath != nil {
			*copyPath = v.MountPoint
			return ActionResult{}, nil
		}
		message, err := d.CopyText(ctx, v.MountPoint)
		return ActionResult{message}, err
	case "reveal":
		if d.open == nil || d.open(ctx, v.MountPoint) != nil {
			return ActionResult{}, errors.New("访达无法打开该卷。")
		}
		return ActionResult{"已在访达中打开"}, nil
	}
	cfg, err := d.settings(nil)
	if err != nil {
		return ActionResult{}, errors.New("无法读取设置，已取消操作。")
	}
	records, err := recent(d.opsDir)
	if err != nil || slices.ContainsFunc(records, func(r ops.Record) bool { return r.Device == id && !r.Finished() }) {
		return ActionResult{}, busy
	}
	readOnly := action == "mountReadOnly" || action == "remountReadOnly"
	if action == "unmount" || strings.HasPrefix(action, "remount") {
		result, err := d.mutate("unmount", id, "", func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
			return d.client.UnmountDrive(ctx, v.MountRequest(opts, cfg.DefaultFSDriver, true))
		})
		if err != nil || action == "unmount" {
			return ActionResult{result.Message}, err
		}
		// The first grant was consumed. Re-resolve the same attachment in its
		// new mount state before asking for a separate mount grant.
		next, err := d.scan(ctx, nil)
		if err != nil {
			return ActionResult{}, err
		}
		verb := "mount"
		if readOnly {
			verb = "mountReadOnly"
		}
		i := slices.IndexFunc(next.Drives, func(n volume.Drive) bool {
			return sameMedium(v, n) && n.Allows(verb)
		})
		if i < 0 {
			return ActionResult{}, volume.ErrChanged
		}
		v = next.Drives[i]
	}
	mode := "read-write"
	if readOnly {
		mode = "read-only"
	}
	result, err := d.mutate("mount", id, mode, func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
		request := v.MountRequest(opts, cfg.DefaultFSDriver, readOnly)
		request.RecoveryKey = recoveryKey
		return d.client.Mount(ctx, request)
	})
	if err != nil {
		return ActionResult{}, err
	}
	// A driver may fall back to read-only. Never report the requested mode
	// as the observed result, or report success for a replacement medium.
	final, err := d.scan(ctx, nil)
	if err != nil || !final.MountsAvailable {
		return ActionResult{}, volume.ErrUnavailable
	}
	for _, current := range final.Drives {
		if !sameMedium(v, current) || !current.Managed {
			continue
		}
		if current.Access == "ro" && !readOnly {
			return ActionResult{}, errors.New("卷仍为只读。请检查介质保护和 Windows 关机状态。")
		}
		if current.Access == "ro" && readOnly || current.Access == "rw" && !readOnly {
			if final.Incomplete == 0 {
				d.setRecentScan(final)
			}
			if cfg.AutoOpenFinder && d.open != nil {
				_ = d.open(ctx, current.MountPoint)
			}
			return ActionResult{result.Message}, nil
		}
	}
	return ActionResult{}, volume.ErrChanged
}

func sameMedium(a, b volume.Drive) bool {
	return a.ID == b.ID && a.Identity == b.Identity && a.SessionToken == b.SessionToken && a.Format == b.Format
}

// SetDSStoreNetworkDisabled changes a per-user Finder preference only on explicit request.
func (d *Desktop) SetDSStoreNetworkDisabled(ctx context.Context, disabled bool) (ActionResult, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	if d.isDemo() {
		d.mu.Lock()
		d.sample.dsStoreNetworkDisabled = disabled
		d.mu.Unlock()
		d.notifyChange()
		return ActionResult{"演示模式：已切换网络卷 .DS_Store 抑制状态。"}, nil
	}
	if d.configDir == "" {
		return ActionResult{}, errors.New("无法访问用户配置目录，已取消更改。")
	}
	start := time.Now()
	if err := d.defaults.SetDSStoreNetworkDisabled(ctx, disabled); err != nil {
		return ActionResult{}, errors.New("无法更新当前用户的网络卷 .DS_Store 偏好。")
	}
	message := "已更新当前用户的网络卷 .DS_Store 偏好，重启访达或重新登录后生效。"
	entry := config.AuditEntry{Source: "gui", Action: "set-ds-store-policy", OpID: rand.Text(),
		ResultCode: "OK", DurationMS: time.Since(start).Milliseconds()}
	if config.AppendAudit(d.configDir, entry) != nil {
		message += "未能保存审计记录。"
	}
	d.notifyChange()
	return ActionResult{message}, nil
}

func (d *Desktop) InstallCLIShim(ctx context.Context, forceBackup bool) (ShimActionResult, error) {
	return d.shim(ctx, true, forceBackup)
}

func (d *Desktop) UninstallCLIShim(ctx context.Context, restoreBackup bool) (ShimActionResult, error) {
	return d.shim(ctx, false, restoreBackup)
}

func (d *Desktop) shim(ctx context.Context, install, backup bool) (ShimActionResult, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	if d.isDemo() {
		d.mu.Lock()
		r := d.sample.changeShim(install, backup)
		d.mu.Unlock()
		if r.Code == "OK" {
			d.notifyChange()
		}
		return r, nil
	}
	if d.configDir == "" {
		return ShimActionResult{}, os.ErrInvalid
	}
	action := "uninstall-cli-shim"
	if install {
		action = "install-cli-shim"
	}
	r, err := d.mutate(action, "", "", func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
		if install {
			return d.client.InstallCLIShim(ctx, backup, opts)
		}
		return d.client.UninstallCLIShim(ctx, backup, opts)
	})
	// Return the conflict kind so the workbench can request explicit consent.
	if r.Code == "ERR_SHIM_CONFLICT" {
		return r, nil
	}
	return r, err
}

func (d *Desktop) SetupHelper(ctx context.Context) (ActionResult, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	if d.isDemo() {
		health := examples().health
		d.mu.Lock()
		d.sample.health = health
		d.mu.Unlock()
		d.notifyChange()
		return ActionResult{"已模拟部署共享运行时"}, nil
	}
	bridge, err := xpc.ResolveBinary()
	if err != nil || d.configDir == "" {
		return ActionResult{}, errors.New("请从完整的 NTFSGo.app 运行安装。")
	}
	script := filepath.Join(filepath.Dir(bridge), "..", "Resources", "cli-src", "install.sh")
	st, err := os.Lstat(script)
	if err != nil || !st.Mode().IsRegular() {
		return ActionResult{}, errors.New("应用内安装脚本不可用。")
	}
	r, err := d.mutate("bless-helper", "", "", func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
		return d.client.BlessHelper(ctx, script, opts)
	})
	return ActionResult{r.Message}, err
}

func (d *Desktop) UninstallAll(ctx context.Context) (ActionResult, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	sample := d.demoSnapshot()
	listing, err := d.scan(ctx, sample)
	if err != nil || !listing.MountsAvailable || listing.Incomplete != 0 {
		return ActionResult{}, volume.ErrUnavailable
	}
	for _, v := range listing.Drives {
		if v.Managed || v.Access == "unknown" {
			return ActionResult{}, errors.New("请先安全卸载所有受管卷，并核对未知状态的设备。")
		}
	}
	if sample != nil {
		d.mu.Lock()
		if d.sample.syncing {
			d.mu.Unlock()
			return ActionResult{}, busy
		}
		d.sample.health = xpc.Health{Bridge: "available", Helper: "unavailable", FDA: "unavailable"}
		d.sample.shim = shim.Status{State: "missing"}
		d.mu.Unlock()
		d.notifyChange()
		return ActionResult{"已模拟移除助手和运行时"}, nil
	}
	// A disconnected disk can leave a live NFS export outside diskutil's list.
	mounts, err := d.reader.Mounts()
	if err != nil || d.configDir == "" {
		return ActionResult{}, volume.ErrUnavailable
	}
	for _, m := range mounts {
		if m.Format == "nfs" {
			if _, managed, err := volume.ManagedMount(mounts, m.Path); managed || err != nil {
				return ActionResult{}, busy
			}
		}
	}
	records, err := recent(d.opsDir)
	if err != nil || slices.ContainsFunc(records, func(r ops.Record) bool { return !r.Finished() }) {
		return ActionResult{}, busy
	}
	if _, err := d.mutate("remove-dependencies", "", "", func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
		return d.client.RemoveDependencies(ctx, opts)
	}); err != nil {
		return ActionResult{}, err
	}
	r, err := d.mutate("uninstall-helper", "", "", func(opts xpc.MutationOptions) (xpc.MutationResult, error) {
		return d.client.UninstallHelper(ctx, opts)
	})
	return ActionResult{r.Message}, err
}
