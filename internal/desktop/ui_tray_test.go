//go:build darwin && arm64

package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/ops"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type windowCommand struct{ Tab, Device string }

func TestTrayMountedBitLockerWorkspaceOnly(t *testing.T) {
	for _, access := range []string{"ro", "rw"} {
		t.Run(access, func(t *testing.T) {
			d := newDesktop(true)
			d.sample.drives = d.sample.drives[:1]
			v := &d.sample.drives[0]
			v.Format, v.Access, v.ID, v.Name = "BitLocker", access, "disk82s1", "保险箱"
			var targets []windowCommand
			d.showMain = func(tab, id string) { targets = append(targets, windowCommand{tab, id}) }
			snap := d.Refresh(t.Context())
			row := snap.Drives[0]
			row.Actions = []string{"reveal", "unmount", "mount", "mountReadOnly", "copy"}
			snap.Drives[0] = row
			c, tt := trayTester(t, d, snap)
			for _, label := range []string{"在访达中打开", "安全卸载", "只读挂载", "读写挂载…"} {
				if _, ok := tt.Find(label); ok {
					t.Fatalf("unexpected BitLocker tray action %s", label)
				}
			}
			if err := tt.RightClick(v.Name); err != nil || len(tt.Menu()) != 0 {
				t.Fatalf("menu %v, %v", tt.Menu(), err)
			}
			trayClick(t, tt, v.Name)
			if err := tt.Focus(v.Name); err != nil {
				t.Fatal(err)
			}
			tt.Key(0, ui.KeyEnter)
			// The right-hand action has the same caption as the header button.
			r, _ := tt.Find(v.Name)
			tt.ClickAt(ui.Point{X: r.X + r.W - 40, Y: r.Y + 30})
			if len(targets) != 3 {
				t.Fatalf("targets %v", targets)
			}
			for _, target := range targets {
				if target != (windowCommand{"drives", v.ID}) {
					t.Fatal(target)
				}
			}
			for _, action := range row.Actions {
				c.act(row, action)
				if c.pending.Peek().device != "" {
					t.Fatalf("dispatched %s", action)
				}
			}
			if !d.Refresh(t.Context()).Drives[0].Managed {
				t.Fatal("tray unmounted BitLocker")
			}
		})
	}
}

func trayTester(t *testing.T, d *Desktop, snap Snapshot) (*trayController, *ui.Tester) {
	t.Helper()
	if !d.pinned {
		t.Fatal("native tray tests require a pinned demo")
	}
	snap.Updated = 1798076460000
	c := newTrayController(t.Context(), d)
	c.apply(snap)
	tt := ui.NewTester(c.render, trayWidth, trayHeight)
	t.Cleanup(tt.Close)
	tt.SetScale(2)
	return c, tt
}

func trayText(t *testing.T, tt *ui.Tester, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if !tt.HasExactText(label) {
			t.Errorf("missing %q in %q", label, tt.Texts())
		}
	}
}

func trayClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func TestNativeTrayThemes(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			d := newDesktop(true)
			_, tt := trayTester(t, d, d.Refresh(t.Context()))
			tt.SetDark(theme == "dark")
			trayText(t, tt, "NTFSGo", "演示", "项目归档", "NTFS · 可读写", "影像备份 02", "NTFS · 只读 · 脏卷保护", "Linux 工作盘", "ext4 · 未挂载",
				"357.6 GB 可用 · 共 1 TB", "820.4 GB 可用 · 共 2 TB", "总容量 500 GB", "CLI 入口冲突 · 目标核对已开启")
			for _, name := range []string{"打开工作台", "设置", "刷新", "退出", "在访达中打开", "安全卸载", "只读挂载"} {
				if _, ok := tt.Find(name); !ok {
					t.Errorf("missing button %s", name)
				}
			}
			img := tt.Image()
			if img.Bounds() != image.Rect(0, 0, 752, 864) {
				t.Fatalf("unexpected @2x image size %v", img.Bounds())
			}
			if bad := tt.Untracked(); len(bad) > 0 {
				t.Errorf("untracked reads: %v", bad)
			}
			checkTrayPixels(t, img, theme == "dark")
			for i, name := range []string{"项目归档", "影像备份 02", "Linux 工作盘"} {
				if r, ok := tt.Find(name); !ok || r.X != 8 || r.W != 360 || r.H != 90 || r.Y != float32(61+92*i) {
					t.Errorf("row %q: %+v", name, r)
				}
			}
			dumpNativePNG(t, "tray-"+theme, img)
		})
	}
}

func dumpNativePNG(t *testing.T, scene string, img *image.RGBA) {
	t.Helper()
	path := os.Getenv("NTFSGO_DUMP_NATIVE_PNG")
	if path == "" {
		return
	}
	if filepath.Clean(path) != "/tmp/ntfsgo-ui-native" {
		t.Fatal("export only to /tmp/ntfsgo-ui-native")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(path, scene+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// Advance only the test's virtual clock. Goroutines post back to the tester
// exactly as they do to the window in production.
func settleTray(t *testing.T, tt *ui.Tester, c *trayController) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.pending.Peek().device != "" || c.refreshing {
		if time.Now().After(deadline) {
			t.Fatal("pending tray work timed out")
		}
		runtime.Gosched()
		tt.Frame()
	}
}

func checkTrayPixels(t *testing.T, img *image.RGBA, dark bool) {
	t.Helper()
	// Interior colors and physical edges from the frozen @2x reference.
	// Do not compare antialiased glyphs across macOS font revisions.
	for _, p := range []struct {
		x, y        int
		light, dark string
	}{
		{2, 2, "f2f3f7", "13151a"}, {2, 858, "f6f7fa", "242831"},
		{8, 104, "d0d2d8", "373940"}, {37, 305, "d0d2d8", "373940"}, {715, 489, "d0d2d8", "373940"},
		{30, 305, "f2f3f7", "13151a"}, {120, 168, "117350", "6adab5"},
		{81, 198, "69f0c2", "69f0c2"}, {81, 382, "ffd073", "ffd073"}, {81, 566, "8295ad", "8295ad"},
		{200, 254, "f2f3f7", "13151a"}, {200, 255, "12161f", "f1f4f9"}, {200, 262, "12161f", "f1f4f9"},
		{200, 263, "f2f3f7", "13151a"}, {334, 256, "eceef4", "2d323e"},
		// The raised secondary button's highlight, face and lower rim.
		{583, 160, "ffffff", "444954"}, {552, 188, "f9fafb", "2c313c"}, {583, 216, "dbdcdf", "111317"},
	} {
		want := p.light
		if dark {
			want = p.dark
		}
		v := s.Hex(want)
		if got := img.RGBAAt(p.x, p.y); got != (color.RGBA{R: v.R, G: v.G, B: v.B, A: 255}) {
			t.Errorf("pixel %d,%d = %v, want #%s", p.x, p.y, got, want)
		}
	}
}

func TestNativeTrayNavigation(t *testing.T) {
	d := newDesktop(true)
	var target windowCommand
	hides, quits := 0, 0
	d.showMain = func(tab, id string) { target = windowCommand{tab, id} }
	d.hideTray = func() { hides++ }
	d.quit = func() { quits++ }
	c, tt := trayTester(t, d, d.Refresh(t.Context()))
	for _, tc := range []struct{ label, tab, id string }{
		{"打开工作台", "drives", ""}, {"设置", "settings", ""}, {"影像备份 02", "drives", "disk5s2"},
	} {
		trayClick(t, tt, tc.label)
		if target != (windowCommand{tc.tab, tc.id}) {
			t.Fatalf("%s opened %+v", tc.label, target)
		}
	}
	if err := tt.Focus("项目归档"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if target != (windowCommand{"drives", "disk4s1"}) {
		t.Fatalf("keyboard activation opened %+v", target)
	}
	tt.Key(ui.Cmd, ui.Key2)
	if target.Tab != "preflight" {
		t.Fatal(target)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Key(ui.Cmd, ui.KeyW)
	trayClick(t, tt, "退出")
	tt.Key(ui.Cmd, ui.KeyQ)
	if hides != 2 || quits != 2 {
		t.Fatalf("hide %d, quit %d", hides, quits)
	}
	if _, err := d.UpdateConfig(t.Context(), "confirm_cli_mutations", "false"); err != nil {
		t.Fatal(err)
	}
	trayClick(t, tt, "刷新")
	settleTray(t, tt, c)
	trayText(t, tt, "CLI 入口冲突 · 目标核对已关闭")
	if _, err := d.UpdateConfig(t.Context(), "confirm_cli_mutations", "true"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyR)
	settleTray(t, tt, c)
	trayText(t, tt, "CLI 入口冲突 · 目标核对已开启")
	for state, label := range map[string]string{"managed": "CLI 已托管", "missing": "未安装 CLI", "stale": "CLI 待修复"} {
		snap := *c.snapshot.Peek()
		snap.ShimStatus.State = state
		c.apply(snap)
		tt.Frame()
		trayText(t, tt, label+" · 目标核对已开启")
	}
}

func TestNativeTrayActions(t *testing.T) {
	d := newDesktop(true)
	d.showMain = func(tab, id string) { t.Errorf("button also clicked row %q/%q", tab, id) }
	c, tt := trayTester(t, d, d.Refresh(t.Context()))
	trayClick(t, tt, "在访达中打开")
	settleTray(t, tt, c)
	trayText(t, tt, "演示模式未打开访达或写入剪贴板。")
	tt.Advance(2400 * time.Millisecond)
	if c.toast.Peek().text != "" {
		t.Fatal("success toast did not expire")
	}
	trayClick(t, tt, "安全卸载")
	trayText(t, tt, "安全卸载 disk4s1？", "取消", "确认卸载")
	trayClick(t, tt, "取消")
	if !d.Refresh(t.Context()).Drives[0].Managed {
		t.Fatal("cancel unmounted the volume")
	}
	trayClick(t, tt, "安全卸载")
	trayClick(t, tt, "确认卸载")
	settleTray(t, tt, c)
	if v := c.snapshot.Peek().Drives[0]; v.Managed || v.Access != "off" || v.HasFree {
		t.Fatalf("unmount did not update demo drive %s", v.ID)
	}
	trayText(t, tt, "示例磁盘状态已更新", "NTFS · 未挂载", "总容量 1 TB")
	trayClick(t, tt, "只读挂载")
	settleTray(t, tt, c)
	if v := c.snapshot.Peek().Drives[0]; !v.Managed || v.Access != "ro" {
		t.Fatalf("mount did not update demo drive %s", v.ID)
	}
	trayText(t, tt, "NTFS · 只读")
}

func TestNativeTrayHiddenCompletion(t *testing.T) {
	d := newDesktop(true)
	c, tt := trayTester(t, d, d.Refresh(t.Context()))
	before := c.snapshot.Peek()
	func() {
		d.actMu.Lock()
		defer d.actMu.Unlock()
		trayClick(t, tt, "安全卸载")
		trayClick(t, tt, "确认卸载")
		tt.SetWindowHidden(true)
	}()
	settleTray(t, tt, c)
	if c.snapshot.Peek() != before || c.toast.Peek().text != "" {
		t.Fatal("hidden tray refreshed or showed feedback")
	}
	tt.SetWindowHidden(false)
	tt.Key(ui.Cmd, ui.KeyR)
	settleTray(t, tt, c)
	if c.snapshot.Peek().Drives[0].Managed {
		t.Fatal("reopened tray missed the completed unmount")
	}
}

func TestNativeTrayProtectsTarget(t *testing.T) {
	d := newDesktop(true)
	snap := d.Refresh(t.Context())
	snap.Drives = snap.Drives[:1]
	snap.Drives[0].Fingerprint = "expired-snapshot"
	c, tt := trayTester(t, d, snap)
	trayClick(t, tt, "安全卸载")
	trayClick(t, tt, "确认卸载")
	settleTray(t, tt, c)
	m := c.toast.Peek()
	if !m.failed || !tt.HasText(m.text) || !c.snapshot.Peek().Drives[0].Managed {
		t.Fatal("stale action must fail and refresh")
	}
	tt.Advance(5300 * time.Millisecond)
	if c.toast.Peek().text != "" {
		t.Fatal("error toast did not expire")
	}
}

func TestNativeTrayMountChoices(t *testing.T) {
	d := newDesktop(true)
	var target windowCommand
	d.showMain = func(tab, id string) { target = windowCommand{tab, id} }
	// Only the in-memory fixture has this synthetic identifier.
	d.sample.drives[2].ID = "disk93s2"
	snap := d.Refresh(t.Context())
	c, tt := trayTester(t, d, snap)
	if err := tt.RightClick("Linux 工作盘"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("读写挂载…"); err != nil {
		t.Fatal(err)
	}
	trayText(t, tt, "读写挂载 disk93s2？", "确认读写挂载")
	trayClick(t, tt, "确认读写挂载")
	settleTray(t, tt, c)
	if v := c.snapshot.Peek().Drives[2]; !v.Managed || v.Access != "rw" {
		t.Fatal("confirmed write mount failed")
	}
	c.apply(Snapshot{Drives: []DriveView{
		// Even a stale list of actions cannot expose a write menu on these rows.
		{ID: "disk82s1", Format: "BitLocker", Access: "locked", Name: "保险箱", Actions: []string{"mountReadOnly", "mount"}},
		{ID: "disk83s1", Format: "NTFS", Name: "系统卷", Access: "ro", Protected: true, Actions: []string{"reveal", "mount"}},
		{ID: "disk84s1", Format: "NTFS", Access: "unknown"},
	}})
	tt.Frame()
	trayText(t, tt, "3 个卷", "BitLocker · 待解锁", "NTFS · 系统只读", "disk84s1", "NTFS · 状态未核实", "总容量 未知")
	for _, name := range []string{"安全卸载", "只读挂载"} {
		if a, ok := tt.AccessByRole(ui.RoleButton, name); !ok || !a.Disabled {
			t.Errorf("expected %s disabled, got %+v", name, a)
		}
	}
	for _, name := range []string{"保险箱", "系统卷", "disk84s1"} {
		if err := tt.RightClick(name); err != nil {
			t.Fatal(err)
		}
		if len(tt.Menu()) != 0 {
			t.Fatalf("unexpected write menu for %s: %v", name, tt.Menu())
		}
	}
	trayClick(t, tt, "前往解锁")
	if target != (windowCommand{"drives", "disk82s1"}) || c.pending.Peek().device != "" {
		t.Fatal("BitLocker must open the matching workbench drive")
	}
}

func TestNativeTrayEmptyFaultAndScroll(t *testing.T) {
	d := newDesktop(true)
	c, tt := trayTester(t, d, Snapshot{Fault: "部分设备状态无法核实，请重新扫描。"})
	trayText(t, tt, "等待接入外置磁盘", "重新扫描", "部分设备状态无法核实，请重新扫描。")
	_ = tt.Image()
	trayClick(t, tt, "重新扫描")
	settleTray(t, tt, c)
	trayText(t, tt, "项目归档")
	snap := Snapshot{Fault: "无法读取设置，请检查用户配置。"}
	for i := range 8 {
		snap.Drives = append(snap.Drives, DriveView{ID: fmt.Sprintf("disk9%ds1", i), Name: strings.Repeat("长名称", 12) + fmt.Sprint(i), Access: "off", Format: "NTFS", Protected: true, Actions: []string{"mountReadOnly"}})
	}
	c.apply(snap)
	tt.Frame()
	trayText(t, tt, snap.Fault, "8 个卷")
	last := snap.Drives[7].Name
	before, _ := tt.Find(last)
	tt.Scroll(ui.Point{X: 120, Y: 230}, 0, 800)
	tt.Advance(time.Second)
	after, _ := tt.Find(last)
	if before.Y <= trayHeight || after.Y >= 381 || after.Y < 53 {
		t.Fatalf("last row before/after scroll %+v / %+v", before, after)
	}
	if r, _ := tt.Find("退出"); r.Y != 392 {
		t.Errorf("footer moved %+v", r)
	}
	_ = tt.Image()
}

func TestNativeTrayConfirmDismissal(t *testing.T) {
	d := newDesktop(true)
	hides := 0
	d.hideTray = func() { hides++ }
	c, tt := trayTester(t, d, d.Refresh(t.Context()))
	trayClick(t, tt, "安全卸载")
	tt.Advance(200 * time.Millisecond)
	if a, ok := tt.AccessByRole(ui.RoleButton, "取消"); !ok || !a.Focused {
		t.Fatal("confirmation should initially focus Cancel")
	}
	tt.Key(0, ui.KeyEscape)
	if hides != 0 || tt.HasExactText("确认卸载") {
		t.Fatal("Escape should close only the active confirmation")
	}
	trayClick(t, tt, "安全卸载")
	tt.ClickAt(ui.Point{X: 7, Y: 4})
	if tt.HasExactText("确认卸载") {
		t.Fatal("click outside should dismiss")
	}
	trayClick(t, tt, "安全卸载")
	c.apply(Snapshot{})
	tt.Frame()
	if tt.HasExactText("确认卸载") || c.pending.Peek().device != "" {
		t.Fatal("orphaned target remained actionable")
	}
}

func TestNativeTrayPending(t *testing.T) {
	d := newDesktop(true)
	var tab string
	d.showMain = func(page, device string) { tab = page }
	c, tt := trayTester(t, d, d.Refresh(t.Context()))
	// Simulate another client holding the mutation lock. No worker is
	// allowed to update a signal until its result reaches the UI thread.
	before, _ := tt.Find("在访达中打开")
	func() {
		d.actMu.Lock()
		defer d.actMu.Unlock()
		trayClick(t, tt, "在访达中打开")
		tt.Advance(150 * time.Millisecond)
		a, ok := tt.AccessByRole(ui.RoleButton, "在访达中打开")
		after, _ := tt.Find("在访达中打开")
		if !ok || !a.Busy || !a.Disabled || before != after {
			t.Fatalf("pending state %v/%v, layout %+v -> %+v", a.Busy, a.Disabled, before, after)
		}
		trayClick(t, tt, "只读挂载")
		trayText(t, tt, busy.Error())
		trayClick(t, tt, "设置")
		if tab != "settings" {
			t.Fatal("pending mutation blocked navigation")
		}
	}()
	settleTray(t, tt, c)
	trayText(t, tt, "演示模式未打开访达或写入剪贴板。", "ext4 · 未挂载")
}

func TestNativeTrayWatch(t *testing.T) {
	d := newDesktop(true)
	c := newTrayController(t.Context(), d)
	var window *ui.Context
	tt := ui.NewTester(func() { window = ui.Current(); c.render() }, trayWidth, trayHeight)
	defer tt.Close()
	if tt.HasExactText("等待接入外置磁盘") {
		t.Fatal("first scan should have a loading state")
	}
	// Deliver several window updates at once while the first scan waits.
	func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for range 3 {
			window.Post(c.refresh)
		}
		tt.Frame()
		if !c.refreshing || !c.repeat {
			t.Fatal("refresh burst lost its trailing scan")
		}
	}()
	settleTray(t, tt, c)
	trayText(t, tt, "项目归档", "ext4 · 未挂载")
	updates := make(chan struct{}, 1)
	d.changed = func() { updates <- struct{}{} }
	posted := make(chan struct{}, 1)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer close(done)
		d.watch(ctx, updates, func(bool) {
			window.Post(c.refresh)
			select {
			case posted <- struct{}{}:
			default:
			}
		})
	}()
	defer func() { cancel(); <-done }()
	for _, active := range []bool{true, false} {
		if _, err := d.DemoSync(ctx, active); err != nil {
			t.Fatal(err)
		}
		select {
		case <-posted:
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not signal the tray")
		}
		tt.Frame()
		settleTray(t, tt, c)
		if tt.HasExactText("CLI") != active || tt.HasExactText("只读挂载") == active {
			t.Fatalf("unexpected synced state: %v", tt.Texts())
		}
	}
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Errorf("untracked reads: %v", bad)
	}
}

func TestNativeTrayProgress(t *testing.T) {
	d := newDesktop(true)
	snap := d.Refresh(t.Context())
	withOp := func(phase, source string) Snapshot {
		v := snap.Drives[0]
		v.ActiveOp = &ops.Record{OpID: "test", Device: v.ID, Source: source, Phase: phase}
		return Snapshot{Drives: []DriveView{v}}
	}
	c, tt := trayTester(t, d, withOp("probing", "cli"))
	trayText(t, tt, "CLI", "NTFS · 探测设备")
	if _, ok := tt.Find("安全卸载"); ok {
		t.Fatal("live drive offered unmount")
	}
	motion := c.motions["test"]
	first := tt.Image()
	tt.Advance(120 * time.Millisecond)
	if bytes.Equal(first.Pix, tt.Image().Pix) || motion.last != tt.Now() {
		t.Fatal("loader did not animate with tester clock")
	}
	c.apply(withOp("booting_vm", "gui"))
	tt.Frame()
	trayText(t, tt, "工作台", "NTFS · 启动 microVM")
	if c.motions["test"] != motion || motion.morph >= 1 {
		t.Fatal("phase did not keep the job's curve")
	}
	c.apply(withOp("securing", "cli"))
	tt.SetReduceMotion(true)
	tt.Frame()
	trayText(t, tt, "CLI", "NTFS · 核验网络隔离")
	fixed := tt.Image()
	tt.Advance(time.Second)
	if !bytes.Equal(fixed.Pix, tt.Image().Pix) {
		t.Fatal("reduce motion did not freeze the loader")
	}
	c.apply(withOp("done", "cli"))
	tt.Frame()
	trayText(t, tt, "安全卸载", "NTFS · 可读写")
}

func TestNativeControls(t *testing.T) {
	var tokens *nativeTokens
	on, choice := ui.NewSignal(false), ui.NewSignal(0)
	clicks := 0
	tt := ui.NewTester(func() {
		nativeRoot(func(p *nativeTokens) {
			tokens = p
			nativeSectionHeader(p, "settings", "常规")
			nativeCard(p, func() {
				nativeSwitchRow(p, "目标核对", "在操作前核对卷标。", on)
				nativeSegmented(p, "模式", []string{"只读", "读写挂载"}, choice)
			})
			ui.Row().Children(func() {
				for kind, name := range []string{"主操作", "次操作", "辅助", "更多", "移除"} {
					nativeButton(p, name, buttonOptions{kind: buttonKind(kind), icon: "drive", disabled: kind == int(danger)}, func() { clicks++ })
				}
			})
			nativeCapacityBar(p, DriveView{Access: "ro", Bytes: 1_000_000_000_000, Free: 357_600_000_000, HasFree: true}, false)
			nativeCapacityBar(p, DriveView{Bytes: 1, Free: 2, HasFree: true}, false)
		})
	}, 520, 320)
	defer tt.Close()
	trayText(t, tt, "常规", "已用", "642.4 GB", "可用", "357.6 GB", "64.2%", "尚未取得可用空间。")
	for _, total := range []string{"已用 642.4 GB", "可用 357.6 GB"} {
		if _, ok := tt.AccessByRole(ui.RoleGroup, total); !ok {
			t.Errorf("missing capacity group %q", total)
		}
	}
	switchNode, ok := tt.AccessByRole(ui.RoleSwitch, "目标核对")
	if !ok || switchNode.Bounds.W != 38 || switchNode.Bounds.H != 22 {
		t.Fatalf("switch bounds %+v", switchNode.Bounds)
	}
	// Sample clear of the label to tell the sliding thumb from its track.
	thumb := func(label string) bool {
		r, ok := tt.Find(label)
		if !ok || r.H != 26 {
			t.Fatalf("segment %s bounds %+v", label, r)
		}
		return tt.Image().RGBAAt(int(r.X+10), int(r.Center().Y)) == (color.RGBA{255, 255, 255, 255})
	}
	if !thumb("只读") || thumb("读写挂载") {
		t.Fatal("initial thumb is misplaced")
	}
	tt.ClickAt(switchNode.Bounds.Center())
	trayClick(t, tt, "读写挂载")
	tt.Advance(300 * time.Millisecond)
	if thumb("只读") || !thumb("读写挂载") {
		t.Fatal("thumb did not follow the selection")
	}
	if !on.Peek() || choice.Peek() != 1 {
		t.Fatal("choice controls did not update")
	}
	primaryBox, _ := tt.Find("主操作")
	if primaryBox.H != 34 {
		t.Fatal(primaryBox)
	}
	rest := tt.Image()
	tt.MoveTo(primaryBox.Center())
	tt.Advance(160 * time.Millisecond)
	hover := tt.Image()
	tt.Press(primaryBox.Center(), 0)
	tt.Advance(160 * time.Millisecond)
	down := tt.Image()
	tt.Release(primaryBox.Center())
	if bytes.Equal(hover.Pix, rest.Pix) || bytes.Equal(hover.Pix, down.Pix) {
		t.Fatal("button did not react to pointer")
	}
	disabled, _ := tt.Find("移除")
	tt.ClickAt(disabled.Center())
	if clicks != 1 {
		t.Fatalf("accepted %d clicks", clicks)
	}
	tt.SetVibrancy(true)
	if tokens.ground.A == 255 {
		t.Fatal("vibrant root is opaque")
	}
	tt.SetDark(true)
	if !tokens.dark || tokens.ink3 != s.Hex("a2adbf") {
		t.Fatal("did not follow dark appearance")
	}
	tt.SetPreferences(ui.Preferences{HighContrast: true, ReduceTransparency: true, ReduceMotion: true})
	tt.Frame()
	if !tokens.still || tokens.ink3 != tokens.ink2 || tokens.line != tokens.lineStrong || tokens.ground.A != 255 {
		t.Fatal("did not follow accessibility preferences")
	}
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Errorf("untracked reads: %v", bad)
	}
}

func TestNativeDriveArtwork(t *testing.T) {
	states := []string{"ok", "warn", "err", "idle"}
	colors := []string{"69f0c2", "ffd073", "b3382a", "8295ad"}
	tt := ui.NewTester(func() {
		nativeRoot(func(p *nativeTokens) {
			for _, size := range []float32{28, 36, 64} {
				ui.Row().Children(func() {
					for _, state := range states {
						nativeDriveIcon(state, size).Label(fmt.Sprint(state, size))
					}
				})
			}
			nativeHardware("sync", 172, false)
		})
	}, 360, 280)
	defer tt.Close()
	tt.SetScale(2)
	img := tt.Image()
	for _, size := range []float32{28, 36, 64} {
		for i, state := range states {
			r, ok := tt.Find(fmt.Sprint(state, size))
			if !ok || r.H != size {
				t.Fatalf("%s size %v: %+v", state, size, r)
			}
			// The lamp is (30,25) in the centered 40x36 viewBox.
			x, y := r.X+.75*r.W, r.Center().Y+7*r.W/40
			v := s.Hex(colors[i])
			if got := img.RGBAAt(int(2*x), int(2*y)); got != (color.RGBA{R: v.R, G: v.G, B: v.B, A: 255}) {
				t.Fatalf("%s size %v LED %v", state, size, got)
			}
		}
	}
}
