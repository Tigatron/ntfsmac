// Package desktop provides the shared service and the two native windows.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/preflight"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

// DriveView limits the data passed to native controls. Raw UUIDs and attachment tokens stay
// in volume.Drive for Resolve and the privileged bridge.
type DriveView struct {
	ID           string      `json:"device"`
	Name         string      `json:"name"`
	Model        string      `json:"model"`
	Format       string      `json:"format"`
	Transport    string      `json:"transport"`
	Bytes        uint64      `json:"bytes"`
	Free         uint64      `json:"free"`
	HasFree      bool        `json:"has_free"`
	MountPoint   string      `json:"mount_point"`
	Access       string      `json:"access"`
	Managed      bool        `json:"managed"`
	Protected    bool        `json:"protected"`
	Verified     bool        `json:"verified"`
	HasIdentity  bool        `json:"has_identity"`
	IdentityKind string      `json:"identity_kind"`
	Session      bool        `json:"session"`
	ParentOnly   bool        `json:"parent_only"`
	Dirty        bool        `json:"dirty"`
	Fingerprint  string      `json:"token"`
	Actions      []string    `json:"actions"`
	ActiveOp     *ops.Record `json:"active_op,omitempty"`
}

type Snapshot struct {
	Drives     []DriveView                           `json:"drives"`
	Security   map[string]*xpc.SecuritySessionStatus `json:"security"`
	Config     config.Config                         `json:"config"`
	Audit      []config.AuditEntry                   `json:"audit"`
	ShimStatus shim.Status                           `json:"shim_status"`
	Diagnose   xpc.Health                            `json:"diagnose"`
	Ops        []ops.Record                          `json:"ops"`
	Updated    int64                                 `json:"updated"`
	Demo       bool                                  `json:"demo"`
	Pinned     bool                                  `json:"pinned"`
	Version    string                                `json:"version"`
	Fault      string                                `json:"fault"`

	DSStoreNetworkDisabled bool `json:"ds_store_network_disabled"`
}

type cachedScan struct {
	listing volume.Listing
	at      time.Time
}

type Desktop struct {
	actMu        sync.Mutex // serialize mutations and mode changes, never acquired by Refresh
	mu           sync.Mutex // demo, sample and recentScan, never held across I/O
	recentScan   *cachedScan
	reader       volume.Reader
	client       xpc.Client
	configDir    string
	opsDir       string
	shimOpts     shim.InspectOptions
	defaults     config.DefaultsRunner
	demo, pinned bool
	sample       demoState

	// Native capabilities are assigned at launch. A pinned demo has no
	// system reader, picker, clipboard or external-launch capability.
	open     func(context.Context, string) error
	copyText func(string)
	pickDir  func(context.Context) ([]string, error)
	showMain func(tab, device string)
	hideTray func()
	quit     func()
	changed  func()
}

func newDesktop(demo bool) *Desktop {
	d := &Desktop{demo: demo, pinned: demo, sample: examples()}
	if !demo {
		d.configDir, _ = config.DefaultDir()
		d.opsDir = identity.OpsStateDir
		d.reader = systemReader(&d.client)
	}
	return d
}

func (d *Desktop) isDemo() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.demo
}

// Take a consistent copy before doing any work. AttachOps mutates its slice.
func (d *Desktop) demoSnapshot() *demoState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.demo {
		return nil
	}
	s := d.sample
	s.drives = slices.Clone(s.drives)
	return &s
}

// Only Refresh may consume the verified post-mount listing. Every action
// still scans and resolves the submitted token against the live device.
func (d *Desktop) setRecentScan(listing volume.Listing) {
	listing.Drives = slices.Clone(listing.Drives)
	d.mu.Lock()
	d.recentScan = &cachedScan{listing: listing, at: time.Now()}
	d.mu.Unlock()
}

func (d *Desktop) takeRecentScan() (volume.Listing, bool) {
	d.mu.Lock()
	scan := d.recentScan
	d.recentScan = nil
	d.mu.Unlock()
	if scan == nil || time.Since(scan.at) > 2*time.Second {
		return volume.Listing{}, false
	}
	listing := scan.listing
	listing.Drives = slices.Clone(listing.Drives)
	return listing, true
}

func (d *Desktop) ClearCachedScan() {
	d.mu.Lock()
	d.recentScan = nil
	d.mu.Unlock()
}

func (d *Desktop) scan(ctx context.Context, sample *demoState) (volume.Listing, error) {
	if sample != nil {
		return volume.Listing{Drives: sample.drives, MountsAvailable: true, Physical: len(sample.drives)}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return volume.Scan(ctx, d.reader)
}

func (d *Desktop) settings(sample *demoState) (config.Config, error) {
	if sample != nil {
		return sample.config, nil
	}
	if d.configDir == "" {
		return config.Config{}, os.ErrInvalid
	}
	return config.Load(d.configDir)
}

func recent(dir string) ([]ops.Record, error) {
	records, err := ops.ReadDir(dir)
	now := time.Now()
	return slices.DeleteFunc(records, func(r ops.Record) bool { return !r.Recent(now) }), err
}

func (d *Desktop) Refresh(ctx context.Context) Snapshot {
	return d.refresh(ctx, false)
}

// RefreshFresh always reads the current devices, even if a concurrent mount
// publishes its verified listing while this request is starting.
func (d *Desktop) RefreshFresh(ctx context.Context) Snapshot {
	return d.refresh(ctx, true)
}

func (d *Desktop) refresh(ctx context.Context, fresh bool) Snapshot {
	if fresh {
		d.ClearCachedScan()
	}
	sample := d.demoSnapshot()
	s := Snapshot{Demo: sample != nil, Pinned: d.pinned, Version: identity.Version,
		Drives: []DriveView{}, Security: make(map[string]*xpc.SecuritySessionStatus)}
	var health chan xpc.Health
	var listing volume.Listing
	var cached bool
	var err error
	if !s.Demo {
		health = make(chan xpc.Health, 1)
		go func() { health <- d.client.Diagnose(ctx) }()
		if !fresh {
			listing, cached = d.takeRecentScan()
		}
	}
	if !cached {
		listing, err = d.scan(ctx, sample)
	}
	if err != nil {
		s.Fault = volume.ErrUnavailable.Error()
	} else if !listing.MountsAvailable || listing.Incomplete != 0 {
		s.Fault = "部分设备状态无法核实，请重新扫描。"
	}
	if s.Config, err = d.settings(sample); err != nil {
		s.Fault = "无法读取设置，请检查用户配置。"
	}
	if s.Demo {
		s.Diagnose, s.ShimStatus = sample.health, sample.shim
		s.Ops = sample.operations()
		s.DSStoreNetworkDisabled = sample.dsStoreNetworkDisabled
	} else {
		s.DSStoreNetworkDisabled = d.defaults.DSStoreNetworkDisabled(ctx)
		s.ShimStatus = shim.Inspect(d.shimOpts)
		if d.configDir != "" {
			if s.Audit, err = config.RecentAudit(d.configDir, 10); err != nil {
				s.Fault = "无法读取操作记录。"
			}
			slices.Reverse(s.Audit)
		}
		if s.Ops, err = recent(d.opsDir); err != nil {
			s.Fault = "无法读取挂载进度。"
		}
		s.Diagnose = <-health
	}
	volume.AttachOps(&listing, s.Ops)
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, v := range listing.Drives {
		row := DriveView{
			ID: v.ID, Name: v.Name, Model: v.Model, Format: v.Format, Transport: v.Transport,
			Bytes: v.Bytes, Free: v.Free, HasFree: v.HasFree, MountPoint: v.MountPoint, Access: v.Access,
			Managed: v.Managed, Protected: v.Protected, Verified: v.Verified, HasIdentity: v.HasIdentity,
			IdentityKind: v.IdentityKind, Session: v.Session, ParentOnly: v.ParentOnly, ActiveOp: v.ActiveOp,
			Fingerprint: v.Token, Actions: []string{}, Dirty: s.Demo && v.ID == sample.dirty,
		}
		if v.ActiveOp == nil || v.ActiveOp.Finished() {
			for _, a := range actions {
				if allowed(v, a) {
					row.Actions = append(row.Actions, a)
				}
			}
		}
		s.Drives = append(s.Drives, row)
		if v.Managed {
			if s.Demo {
				s.Security[v.ID] = &xpc.SecuritySessionStatus{Overall: "enforced", PrivateLink: "enforced", PFPolicy: "enforced", VPNRoute: "notRequired"}
			} else {
				s.Security[v.ID], _ = d.client.SecurityStatus(ctx, v.ID)
			}
		}
	}
	s.Updated = time.Now().UnixMilli()
	return s
}

func (s Snapshot) report() string {
	managed, active := 0, 0
	for _, v := range s.Drives {
		if v.Managed {
			managed++
		}
	}
	for _, r := range s.Ops {
		if !r.Finished() {
			active++
		}
	}
	return fmt.Sprintf("NTFSGo %s\ndemo=%t\nscan_ok=%t\ndrives=%d\nmanaged=%d\nactive_ops=%d\nbridge=%s\nhelper=%s\nruntime=%t\nfda=%s\nshim=%s\npath_shadowed=%t",
		s.Version, s.Demo, s.Fault == "", len(s.Drives), managed, active, s.Diagnose.Bridge, s.Diagnose.Helper,
		s.Diagnose.RuntimeExists, s.Diagnose.FDA, s.ShimStatus.State, s.ShimStatus.ShadowedBy != "")
}

func (d *Desktop) InspectReport(ctx context.Context) string { return d.Refresh(ctx).report() }

func (d *Desktop) UpdateConfig(_ context.Context, key, value string) (config.Config, error) {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	sample := d.demoSnapshot()
	cfg, err := d.settings(sample)
	if err != nil {
		return config.Config{}, errors.New("无法读取设置。")
	}
	if _, err = cfg.Setting(key, &value); err != nil {
		return config.Config{}, errors.New("不支持的设置或值。")
	}
	if sample != nil {
		d.mu.Lock()
		d.sample.config = cfg
		d.mu.Unlock()
	} else if config.Save(d.configDir, cfg) != nil {
		return config.Config{}, errors.New("无法保存设置。")
	}
	d.notifyChange()
	return cfg, nil
}

// Notify both windows even for in-memory changes and first-time setup,
// which cannot rely on events from an existing watched directory.
func (d *Desktop) notifyChange() {
	if d.changed != nil {
		d.changed()
	}
}

func (d *Desktop) PreflightLines(_ context.Context, text string) preflight.Analysis {
	return preflight.AnalyzeLines(text)
}

// Keep the full inventory in the native window. Changing the filter must
// never reopen a directory or change a peer ID in an existing report.
func (d *Desktop) PreflightSample(context.Context) (preflight.DirReport, error) {
	p, err := preflight.AnalyzeSample()
	return p.Report(true), err
}

func (d *Desktop) PreflightDir(ctx context.Context, path string) (preflight.DirReport, error) {
	if d.isDemo() {
		return d.PreflightSample(ctx)
	}
	if err := ctx.Err(); err != nil {
		return preflight.DirReport{}, err
	}
	p, err := preflight.AnalyzeDirectory(path)
	if err != nil {
		return preflight.DirReport{}, err
	}
	return p.Report(true), nil
}

func (d *Desktop) PreflightPickDir(ctx context.Context) (preflight.DirReport, error) {
	if err := ctx.Err(); err != nil {
		return preflight.DirReport{}, err
	}
	if d.isDemo() {
		return d.PreflightSample(ctx)
	}
	if d.pickDir == nil {
		return preflight.DirReport{}, preflight.ErrUnsupported
	}
	paths, err := d.pickDir(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return preflight.DirReport{}, ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return preflight.DirReport{}, err
	}
	if err != nil {
		return preflight.DirReport{}, preflight.ErrUnreadable
	}
	if len(paths) != 1 {
		return preflight.DirReport{}, nil
	}
	return d.PreflightDir(ctx, paths[0])
}

func (d *Desktop) CopyText(ctx context.Context, text string) (string, error) {
	if ctx.Err() != nil || len(text) == 0 || len(text) > 65536 || !utf8.ValidString(text) {
		return "", errors.New("请复制 1 至 65536 字节的文本。")
	}
	if d.isDemo() {
		return "演示模式未写入剪贴板。", nil
	}
	if d.copyText == nil {
		return "", errors.New("剪贴板不可用。")
	}
	d.copyText(text)
	return "已复制到剪贴板", nil
}

func (d *Desktop) OpenSystemSettingsFDA(ctx context.Context) error {
	if d.isDemo() {
		return errors.New("演示模式不会打开系统设置。")
	}
	if d.open == nil || d.open(ctx, "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles") != nil {
		return errors.New("请在系统设置中打开完全磁盘访问权限。")
	}
	return nil
}

func (d *Desktop) OpenMainWindow(_ context.Context, tab, device string) error {
	if device != "" && (tab != "drives" || !identity.ValidateDevice(device)) {
		return errors.New("无效的磁盘标识。")
	}
	switch tab {
	case "drives", "preflight", "system", "settings":
		if d.showMain != nil {
			d.showMain(tab, device)
		}
		return nil
	default:
		return errors.New("无效的工作台页面。")
	}
}

func (d *Desktop) HidePopover(context.Context) {
	if d.hideTray != nil {
		d.hideTray()
	}
}

func (d *Desktop) QuitApp(context.Context) {
	if d.quit != nil {
		d.quit()
	}
}
