package desktop

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

type demoState struct {
	drives  []volume.Drive
	dirty   string
	config  config.Config
	health  xpc.Health
	shim    shim.Status
	syncing bool
	started time.Time

	dsStoreNetworkDisabled bool
}

func examples() demoState {
	s := demoState{config: config.Default(), dirty: "disk5s2", shim: shim.Status{State: "conflict"},
		health: xpc.Health{Bridge: "available", Helper: "available", RuntimeExists: true, FDA: "granted"},
		drives: []volume.Drive{
			{ID: "disk4s1", Name: "项目归档", Model: "SanDisk Extreme Pro", Transport: "USB-C", Format: "NTFS",
				Bytes: 1_000_000_000_000, Free: 357_600_000_000, HasFree: true, Access: "rw", Managed: true},
			{ID: "disk5s2", Name: "影像备份 02", Model: "Samsung T7 Shield", Transport: "USB-C", Format: "NTFS",
				Bytes: 2_000_000_000_000, Free: 820_400_000_000, HasFree: true, Access: "ro", Managed: true},
			{ID: "disk6s1", Name: "Linux 工作盘", Model: "WD_BLACK P40", Transport: "Thunderbolt", Format: "ext4",
				Bytes: 500_000_000_000, Access: "off"},
		}}
	for i := range s.drives {
		v := &s.drives[i]
		v.Token, v.Verified, v.HasIdentity = rand.Text(), true, true
		if v.Managed {
			v.MountPoint = "/Volumes/" + v.Name
		}
	}
	return s
}

func (d *Desktop) SetDemo(ctx context.Context, enabled bool) Snapshot {
	// Never switch a real action to simulated state halfway through a remount.
	d.actMu.Lock()
	d.ClearCachedScan()
	changed := !d.pinned && enabled != d.isDemo()
	if changed {
		sample := examples()
		d.mu.Lock()
		d.demo, d.sample = enabled, sample
		d.mu.Unlock()
	}
	d.actMu.Unlock()
	if changed {
		d.notifyChange()
	}
	return d.Refresh(ctx)
}

func (d *Desktop) DemoSync(ctx context.Context, enabled bool) (Snapshot, error) {
	d.mu.Lock()
	if !d.demo {
		d.mu.Unlock()
		return Snapshot{}, volume.ErrChanged
	}
	d.sample.syncing, d.sample.started = enabled, time.Now()
	d.mu.Unlock()
	d.notifyChange()
	return d.Refresh(ctx), nil
}

func (s *demoState) operations() []ops.Record {
	if !s.syncing {
		return nil
	}
	phase := "probing"
	if time.Since(s.started) >= 3*time.Second {
		phase = "booting_vm"
	}
	return []ops.Record{{OpID: "sample", Schema: 1, Device: s.drives[2].ID, Source: "cli", Action: "mount", Mode: "read-write",
		Phase: phase, StartedAt: s.started.UTC().Format(time.RFC3339Nano), UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
}

func (s *demoState) act(v volume.Drive, action string) (ActionResult, error) {
	if s.syncing && v.ID == s.drives[2].ID {
		return ActionResult{}, busy
	}
	switch action {
	case "reveal", "copy":
		return ActionResult{"演示模式未打开访达或写入剪贴板。"}, nil
	case "unmount":
		v.MountPoint, v.Access, v.Managed, v.HasFree = "", "off", false, false
	default:
		v.MountPoint, v.Access, v.Managed = "/Volumes/"+v.Name, "rw", true
		if action == "mountReadOnly" || action == "remountReadOnly" {
			v.Access = "ro"
		}
		if v.Free == 0 {
			v.Free = v.Bytes / 2
		}
		v.HasFree = true
	}
	if s.dirty == v.ID {
		s.dirty = ""
	}
	for i := range s.drives {
		if s.drives[i].ID == v.ID {
			v.Token = rand.Text()
			s.drives[i] = v
		}
	}
	return ActionResult{"示例磁盘状态已更新"}, nil
}

func (s *demoState) changeShim(install, backup bool) ShimActionResult {
	if s.shim.State == "conflict" && (!install || !backup) {
		return ShimActionResult{Code: "ERR_SHIM_CONFLICT", ConflictType: "foreign_file"}
	}
	s.shim.State = "missing"
	if install {
		s.shim.State = "managed"
	} else if backup {
		s.shim.State = "conflict"
	}
	return ShimActionResult{Code: "OK", Message: "已模拟更新 CLI"}
}
