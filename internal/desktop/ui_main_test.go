//go:build darwin && arm64

package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/preflight"
	"github.com/Tigatron/ntfsgo/internal/volume"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const unlockHint = "BitLocker 密码或恢复密钥"

func lockedDemo() *Desktop {
	d := newDesktop(true)
	d.sample.drives = append(d.sample.drives, volume.Drive{ID: "disk82s1", Name: "保险箱", Format: "BitLocker", Access: "locked", HasIdentity: true, Verified: true, Token: "demo-locked", Protected: true})
	return d
}

func mainTester(t *testing.T, d *Desktop, snap Snapshot) (*mainController, *ui.Tester) {
	t.Helper()
	if !d.pinned {
		t.Fatal("only pinned demo data can be used in workbench tests")
	}
	c := newMainController(t.Context(), d)
	c.apply(snap, false)
	tt := ui.NewTester(c.render, mainWidth, mainHeight)
	t.Cleanup(tt.Close)
	return c, tt
}

func waitMain(t *testing.T, tt *ui.Tester, busy func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for busy() {
		if time.Now().After(deadline) {
			t.Fatal("workbench operation timed out")
		}
		runtime.Gosched()
		tt.Frame()
	}
	tt.Frame()
}

func settleMain(t *testing.T, tt *ui.Tester, c *mainController) {
	t.Helper()
	waitMain(t, tt, func() bool {
		return c.pending.Peek() != "" || c.refreshing || c.names.scanning.Peek() != "" || c.names.text.Peek() != "" && c.names.paste.Peek() == nil
	})
}

func TestNativeMainThemes(t *testing.T) {
	for _, scene := range []string{"main-drives", "main-diagnose", "main-settings", "main-preflight", "dialog-cli-takeover", "dialog-bitlocker"} {
		for _, theme := range []string{"light", "dark"} {
			t.Run(scene+"-"+theme, func(t *testing.T) {
				d := newDesktop(true)
				snap := d.Refresh(t.Context())
				snap.Updated = 1798076460000
				if scene == "dialog-bitlocker" {
					snap.Drives = append(snap.Drives, DriveView{ID: "disk82s1", Name: "保险箱", Format: "BitLocker", Access: "locked", Actions: []string{"mountReadOnly"}})
				}
				c, tt := mainTester(t, d, snap)
				tt.SetScale(2)
				tt.SetDark(theme == "dark")
				switch scene {
				case "main-drives":
					trayText(t, tt, "磁盘详情", "项目归档", "可读写", "存储空间", "64.2%", "网络隔离与 PF 已启用", "/Volumes/项目归档")
				case "main-diagnose":
					tt.Key(ui.Cmd, ui.Key3)
					trayText(t, tt, "NTFSGo "+identity.Version, "复制脱敏摘要", "网络卷 .DS_Store 抑制", "未开启", "挂载会话安全状态")
				case "main-settings", "dialog-cli-takeover":
					tt.Key(ui.Cmd, ui.KeyComma)
					trayText(t, tt, "安装 CLI…", "桌面防干扰", "Agent 与 CLI 安全策略")
					if scene == "dialog-cli-takeover" {
						trayClick(t, tt, "安装 CLI…")
						settleMain(t, tt, c)
						// The action refreshes the snapshot. Freeze only its wall clock.
						c.apply(snap, false)
						trayText(t, tt, "外部文件", identity.CLIBackupDir+"/", "备份并接管 CLI")
					}
				case "main-preflight":
					tt.Key(ui.Cmd, ui.Key2)
					trayClick(t, tt, "示例")
					settleMain(t, tt, c)
					trayText(t, tt, "示例目录", "共 20 项", "原名同前缀 3", "需复核 11 · 通过 8", "255 B / 255 B", "262 B / 255 B")
				case "dialog-bitlocker":
					trayClick(t, tt, "保险箱")
					trayClick(t, tt, "只读挂载")
					trayText(t, tt, "解锁 BitLocker 卷", "确认只读挂载")
					if !tt.Focused(unlockHint) || c.sheet.key.Peek() != "" {
						t.Error("unlock field not ready")
					}
				}
				tt.MoveTo(ui.Point{X: 1, Y: 1})
				tt.Advance(350 * time.Millisecond)
				img := tt.Image()
				if img.Bounds() != image.Rect(0, 0, 1920, 1280) {
					t.Fatal(img.Bounds())
				}
				checkMainPixels(t, scene, theme == "dark", img)
				dumpNativePNG(t, scene+"-"+theme, img)
				if bad := tt.Untracked(); len(bad) > 0 {
					t.Errorf("untracked reads %v", bad)
				}
			})
		}
	}
}

// Sample flat areas in the frozen 2x captures, avoiding glyph and shadow edges.
func checkMainPixels(t *testing.T, scene string, dark bool, img *image.RGBA) {
	t.Helper()
	check := func(x, y int, day, night string) {
		t.Helper()
		if dark {
			day = night
		}
		v := s.Hex(day)
		if got := img.RGBAAt(x, y); got != (color.RGBA{v.R, v.G, v.B, 255}) {
			t.Errorf("pixel %d,%d = %v, want #%s", x, y, got, day)
		}
	}
	if strings.HasPrefix(scene, "main-") {
		check(2, 2, "f2f3f7", "13151a")
		check(486, 300, "ffffff", "1d2027")
	}
	switch scene {
	case "main-drives":
		check(600, 490, "12161f", "f1f4f9")
		check(1660, 490, "eceef4", "2d323e")
	case "main-preflight":
		check(600, 248, "f6f7fa", "242831")
		check(576, 535, "fdf0ee", "3d2424")
		check(1804, 530, "fcf4df", "3d3220")
	case "main-settings":
		check(1140, 535, "f6f7fa", "242831")
		check(1803, 584, "cdd6e2", "444d5b")
		check(1790, 890, "ffffff", "0f1713")
	case "main-diagnose":
		check(1746, 285, "117350", "6adab5")
		check(1250, 1018, "f6f7fa", "242831")
	case "dialog-bitlocker":
		check(515, 532, "ffffff", "1d2027")
		check(1000, 681, "f6f7fa", "242831")
		check(960, 847, "f6f7fa", "242831")
	case "dialog-cli-takeover":
		check(510, 419, "ffffff", "1d2027")
		check(1366, 731, "e8eefb", "2a3545")
		check(971, 900, "f6f7fa", "242831")
	}
}

func TestNativeMainRepeatedTarget(t *testing.T) {
	d := lockedDemo()
	snap := d.Refresh(t.Context())
	for i := range 12 {
		id := fmt.Sprintf("disk%d", 100+i)
		snap.Drives = append(snap.Drives, DriveView{ID: id, Name: id, Access: "off"})
	}
	c, tt := mainTester(t, d, snap)
	tt.Resize(740, 500)
	for range 2 {
		c.Navigate("drives", "disk111")
		tt.Frame()
		tt.Frame()
		row, ok := tt.AccessByRole(ui.RoleButton, "disk111")
		if !ok || !row.Selected || row.Bounds.H < 50 {
			t.Fatalf("target not fully visible %+v", row.Bounds)
		}
		tt.Scroll(row.Bounds.Center(), 0, -900)
		tt.Advance(time.Second)
		if top, ok := tt.AccessByRole(ui.RoleButton, "项目归档"); !ok || top.Bounds.H < 50 {
			t.Fatal("could not return to first row")
		}
	}
}

func TestNativeMainTitlebarAndSelection(t *testing.T) {
	d := newDesktop(true)
	snap := d.Refresh(t.Context())
	c, tt := mainTester(t, d, snap)
	for _, width := range []float32{mainWidth, mainMinWidth} {
		tt.Resize(width, mainMinHeight)
		tt.Frame()
		for range 2 {
			if !tt.DragRegionAt(ui.Point{X: 370, Y: 31}) {
				t.Fatal("title bar is not draggable")
			}
			for _, button := range []string{"折叠或展开侧边栏", "重新扫描", "模拟 CLI"} {
				b, ok := tt.AccessByRole(ui.RoleButton, button)
				if !ok || b.Bounds.X < 80 || b.Bounds.H == 0 || tt.DragRegionAt(b.Bounds.Center()) {
					t.Fatalf("title button %s overlaps window controls or drag region: %+v", button, b.Bounds)
				}
			}
			trayClick(t, tt, "折叠或展开侧边栏")
		}
	}
	for _, path := range []string{"/Volumes/资料「备份」/📷/e\u0301", "/Volumes/项目/نسخة/קובץ 01", "/Volumes/" + strings.Repeat("资料", 55)} {
		snap.Drives = slices.Clone(snap.Drives)
		snap.Drives[0].MountPoint = path
		c.apply(snap, false)
		tt.Frame()
		bounds, ok := tt.Find(path)
		if !ok || bounds.H == 0 {
			t.Fatal("missing path")
		}
		tt.ClickAt(ui.Point{X: bounds.X + 5, Y: bounds.Center().Y})
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Key(ui.Cmd, ui.KeyC)
		if tt.Clipboard() != path {
			t.Fatalf("selected path lost original text: %q", tt.Clipboard())
		}
	}
}

func TestNativeMainNavigation(t *testing.T) {
	d := lockedDemo()
	full := d.Refresh(t.Context())
	missing := full
	missing.Drives = full.Drives[:3]
	c, tt := mainTester(t, d, missing)
	tt.Resize(740, 500)
	var hides, quits int
	c.hide = func() { hides++ }
	d.quit = func() { quits++ }
	for _, p := range mainPages {
		trayClick(t, tt, p.label)
		if c.page.Peek() != p {
			t.Fatal(p.label)
		}
	}
	for _, p := range mainPages {
		tt.Key(ui.Cmd, p.key)
		if c.page.Peek() != p {
			t.Fatal(p.shortcut)
		}
	}
	trayClick(t, tt, "折叠或展开侧边栏")
	if _, ok := tt.Find("项目归档"); ok || !c.folded.Peek() {
		t.Fatal("sidebar did not collapse")
	}
	c.Navigate("drives", "disk82s1")
	checkMissing := func() {
		t.Helper()
		tt.Frame()
		trayText(t, tt, "未找到目标磁盘 disk82s1，请检查连接并重新扫描。")
		for _, name := range []string{"在访达中打开", "安全卸载", "只读挂载", "读写挂载…", "更多磁盘操作"} {
			if _, ok := tt.Find(name); ok {
				t.Errorf("offered %s for missing target", name)
			}
		}
		for _, v := range missing.Drives {
			if a, ok := tt.AccessByRole(ui.RoleButton, v.Name); !ok || a.Selected {
				t.Errorf("unexpected fallback to %s", v.ID)
			}
		}
	}
	checkMissing()
	c.apply(missing, false)
	checkMissing()
	c.apply(full, false)
	tt.Frame()
	tt.Frame()
	if a, ok := tt.AccessByRole(ui.RoleButton, "保险箱"); !ok || !a.Selected || c.folded.Peek() || a.Bounds.H == 0 {
		t.Fatal("tray target not revealed")
	}
	trayClick(t, tt, "只读挂载")
	trayText(t, tt, "解锁 BitLocker 卷", " · disk82s1")
	key := c.sheet.key
	tt.Type("demo-secret")
	c.apply(missing, false)
	checkMissing()
	if c.dialog.Peek() || key.Peek() != "" {
		t.Fatal("missing target retained unlock state")
	}
	trayClick(t, tt, "项目归档")
	c.apply(full, false)
	tt.Frame()
	if c.target != "" || c.selected.Peek() != "disk4s1" {
		t.Fatal("explicit choice was lost")
	}
	trayClick(t, tt, "更多磁盘操作")
	tt.Key(0, ui.KeyEscape)
	if tt.HasExactText("复制 CLI 卸载命令") || hides != 0 {
		t.Fatal("escape did not dismiss just the menu")
	}
	c.apply(Snapshot{Fault: "扫描暂时不可用"}, false)
	tt.Frame()
	tt.Frame()
	if a, ok := tt.AccessByRole(ui.RoleButton, "查看诊断"); !ok || a.Bounds.H != 24 {
		t.Fatalf("empty-state link clipped: %+v / %+v", a.Bounds, a.UnclippedBounds)
	}
	trayText(t, tt, "扫描暂时不可用", "接入 NTFS 或 ext4 外置磁盘", "重新扫描外置盘", "加载示例磁盘", "查看诊断")
	trayClick(t, tt, "查看诊断")
	trayText(t, tt, "暂无受管卷")
	tt.Key(ui.Cmd, ui.KeyR)
	settleMain(t, tt, c)
	trayText(t, tt, "项目归档")
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Key(ui.Cmd, ui.KeyQ)
	if hides != 1 || quits != 1 {
		t.Fatalf("hide %d quit %d", hides, quits)
	}
}

func TestNativeMainUnlock(t *testing.T) {
	for _, exit := range []string{"escape", "cancel", "outside", "hidden", "close", "target", "fingerprint", "revoke", "submit", "invalid"} {
		t.Run(exit, func(t *testing.T) {
			d := lockedDemo()
			snap := d.Refresh(t.Context())
			c, tt := mainTester(t, d, snap)
			trayClick(t, tt, "保险箱")
			if a, ok := tt.AccessByRole(ui.RoleButton, "读写挂载…"); !ok || !a.Disabled {
				t.Fatal("protected drive offered write")
			}
			trayClick(t, tt, "只读挂载")
			tt.Key(0, ui.KeyEnter)
			if !c.dialog.Peek() || c.pending.Peek() != "" || !tt.Focused(unlockHint) {
				t.Fatal("empty credential submitted or field not focused")
			}
			key := c.sheet.key
			secret := "fake-unlock"
			if exit == "invalid" {
				secret = strings.Repeat("中", 86)
			}
			tt.Type(secret)
			if key.Peek() != secret || tt.HasText(secret) {
				t.Fatal("input missing or unmasked")
			}
			if a, ok := tt.AccessByRole(ui.RoleTextField, unlockHint); !ok || strings.Contains(a.Value, secret) {
				t.Fatal("credential in accessibility output")
			}
			switch exit {
			case "escape":
				tt.Key(0, ui.KeyEscape)
			case "cancel":
				trayClick(t, tt, "取消")
			case "outside":
				tt.ClickAt(ui.Point{X: 15, Y: 101})
			case "hidden":
				tt.SetWindowHidden(true)
			case "close":
				tt.Key(ui.Cmd, ui.Key2)
				if !c.dialog.Peek() || c.page.Peek().id != "drives" {
					t.Fatal("modal allowed navigation")
				}
				tt.Key(ui.Cmd, ui.KeyW)
			case "target":
				c.Navigate("drives", "disk4s1")
			case "fingerprint":
				snap.Drives[3].Fingerprint = "replaced"
				c.apply(snap, false)
			case "revoke":
				snap.Drives[3].Actions = nil
				c.apply(snap, false)
			case "submit", "invalid":
				tt.Key(0, ui.KeyEnter)
			}
			tt.Frame()
			if c.dialog.Peek() || key.Peek() != "" || c.sheet.key != nil {
				t.Fatal("credential not cleared")
			}
			settleMain(t, tt, c)
			if v := d.Refresh(t.Context()).Drives[3]; v.Managed != (exit == "submit") || v.Managed && v.Access != "ro" {
				t.Fatal("unexpected mount state")
			}
			if c.toast.Peek().failed != (exit == "invalid") || tt.HasText(secret) {
				t.Fatal("wrong result or credential in notification")
			}
			if exit == "escape" || exit == "cancel" {
				trayClick(t, tt, "只读挂载")
				if c.sheet.key == key || c.sheet.key.Peek() != "" {
					t.Fatal("reused credential")
				}
			}
		})
	}
}

func TestNativeMainDriveActions(t *testing.T) {
	d := newDesktop(true)
	d.sample.drives[2].ID = "disk92s1"
	c, tt := mainTester(t, d, d.Refresh(t.Context()))
	click := func(label string) { t.Helper(); trayClick(t, tt, label); settleMain(t, tt, c) }
	for _, label := range []string{"复制路径", "在访达中打开"} {
		click(label)
		trayText(t, tt, "演示模式未打开访达或写入剪贴板。")
	}
	click("更多磁盘操作")
	click("切换为只读挂载…")
	trayText(t, tt, "只读挂载 disk4s1？", "确认只读挂载")
	click("取消")
	if c.snapshot.Peek().Drives[0].Access != "rw" {
		t.Fatal("remounted on cancel")
	}
	click("更多磁盘操作")
	click("切换为只读挂载…")
	click("确认只读挂载")
	if c.snapshot.Peek().Drives[0].Access != "ro" || !tt.HasText("当前为只读") {
		t.Fatal("read-only warning missing")
	}
	click("影像备份 02")
	trayText(t, tt, "只读 · 脏卷保护", "尝试读写重挂…")
	click("尝试读写重挂…")
	click("确认读写挂载")
	if v := c.snapshot.Peek().Drives[1]; v.Dirty || v.Access != "rw" {
		t.Fatal("confirmed remount failed")
	}
	click("安全卸载")
	trayText(t, tt, "尚未取得可用空间。", "只读挂载")
	click("只读挂载")
	if c.snapshot.Peek().Drives[1].Access != "ro" {
		t.Fatal("read-only mount failed")
	}
	click("Linux 工作盘")
	click("读写挂载…")
	trayText(t, tt, "读写挂载 disk92s1？")
	click("确认读写挂载")
	if c.snapshot.Peek().Drives[2].Access != "rw" {
		t.Fatal("confirmed mount failed")
	}
	snap := d.Refresh(t.Context())
	snap.Drives[2].Fingerprint = "old"
	c.apply(snap, false)
	tt.Frame()
	click("安全卸载")
	if !c.toast.Peek().failed || !c.snapshot.Peek().Drives[2].Managed {
		t.Fatal("stale device was unmounted")
	}
	tt.Advance(5300 * time.Millisecond)
	if c.toast.Peek().text != "" {
		t.Error("fault toast persisted")
	}
	snap.Drives[2].Actions = nil
	c.apply(snap, false)
	tt.Frame()
	for _, label := range []string{"复制路径", "在访达中打开", "安全卸载"} {
		if a, ok := tt.AccessByRole(ui.RoleButton, label); !ok || !a.Disabled {
			t.Error("action missing from allowlist enabled", label)
		}
	}
	c.act(snap.Drives[2], "unmount", "")
	if c.pending.Peek() != "" {
		t.Fatal("allowlist bypassed")
	}
}

func TestNativeMainProgress(t *testing.T) {
	d := newDesktop(true)
	snap := d.Refresh(t.Context())
	c, tt := mainTester(t, d, snap)
	now := time.Now()
	stamp := func(age time.Duration) string { return now.Add(-age).UTC().Format(time.RFC3339Nano) }
	for _, job := range []struct {
		action string
		steps  [][3]string
	}{
		{"mount", [][3]string{{"probing", "探测设备", "thinking"}, {"booting_vm", "启动 microVM", "working"}, {"done", "完成", "done"}}},
		{"unmount", [][3]string{{"unmounting", "安全卸载", "working"}, {"failed", "失败", "error"}}},
	} {
		var curve *loaderMotion
		for _, step := range job.steps {
			rec := ops.Record{Source: "cli", Device: "disk82s1", OpID: job.action, Action: job.action, Phase: step[0], UpdatedAt: stamp(0)}
			snap.Ops = []ops.Record{rec}
			c.apply(snap, false)
			tt.Frame()
			tt.Advance(80 * time.Millisecond)
			m := c.motions[rec.OpID]
			if m == nil || curve != nil && curve != m || m.state != step[2] {
				t.Fatal("lost or incorrect animation", step[0])
			}
			curve = m
			trayText(t, tt, step[1])
			if tt.HasText(step[1]+" · ") || tt.HasText(step[1]+" %") {
				t.Fatal("invented progress")
			}
		}
		tt.Advance(5100 * time.Millisecond)
		if c.notice.Peek() != nil {
			t.Fatal("terminal notice survived its deadline")
		}
	}
	records := []ops.Record{{Source: "cli", OpID: "older", UpdatedAt: stamp(3 * time.Second), Phase: "probing"}, {Source: "cli", OpID: "latest", UpdatedAt: stamp(time.Second), Phase: "mounting_nfs", Device: "disk4s1", Mode: "read-only"}, {Source: "cli", Phase: "done", UpdatedAt: stamp(0)}, {Source: "gui", UpdatedAt: stamp(0)}}
	if op, left := cliNotice(records, now); op == nil || op.OpID != "latest" || left != 0 {
		t.Fatal("active CLI precedence")
	}
	if op, left := cliNotice(records[2:], now.Add(time.Second)); op == nil || left != 4*time.Second {
		t.Fatal("terminal deadline reset")
	}
	if op, _ := cliNotice(records[2:], now.Add(5*time.Second)); op != nil {
		t.Error("stale notice")
	}
	snap.Ops = records
	snap.Drives[0].ActiveOp = &records[1]
	c.apply(snap, false)
	tt.Frame()
	trayText(t, tt, "CLI 只读挂载 disk4s1", "CLI · 挂载 NFS…")
	if _, ok := tt.Find("安全卸载"); ok {
		t.Error("busy device has actions")
	}
	tt.Key(ui.Cmd, ui.Key2)
	if tt.HasText("CLI 只读挂载 disk4s1") {
		t.Error("CLI banner outside drives page")
	}
	tt.Key(ui.Cmd, ui.Key1)
	trayText(t, tt, "CLI 只读挂载 disk4s1")
}

func TestNativeMainPreflight(t *testing.T) {
	d := newDesktop(true)
	c, tt := mainTester(t, d, d.Refresh(t.Context()))
	tt.Key(ui.Cmd, ui.Key2)
	trayText(t, tt, `ntfsgo preflight --dir "$HOME/Desktop" --json`)
	trayClick(t, tt, "复制预检命令")
	trayText(t, tt, "演示模式未写入剪贴板。")
	trayClick(t, tt, "选择目录…")
	settleMain(t, tt, c)
	sample := c.names.dir.Peek()
	if sample == nil || !sample.Example || len(sample.Rows) != sample.Summary.Scanned {
		t.Fatal("incomplete directory inventory")
	}
	trayText(t, tt, "原名同前缀 · 同组另 2 项", "NFSv3 同前缀碰撞 · 字节超限", strings.Repeat("中", 7)+"甲.jpg")
	if tt.HasExactText("设计稿") {
		t.Error("safe row unfiltered")
	}
	scrollEnd := func() {
		t.Helper()
		r, ok := tt.Find("预检明细")
		if !ok {
			t.Fatal("missing table")
		}
		tt.Scroll(r.Center(), 0, 12000)
		tt.Advance(time.Second)
	}
	scrollEnd()
	trayClick(t, tt, "包含安全项")
	tt.Frame()
	if c.names.dir.Peek() != sample || !tt.HasExactText("设计稿") {
		t.Fatal("filter did not reuse all rows")
	}
	trayClick(t, tt, "粘贴路径清单")
	trayText(t, tt, "ntfsgo preflight --stdin --json")
	tt.Type("notes")
	tt.Advance(50 * time.Millisecond)
	oldVersion := c.names.version
	tt.Type(".txt")
	tt.Advance(65 * time.Millisecond)
	if c.names.paste.Peek() != nil {
		t.Fatal("paste analyzed before debounce")
	}
	tt.Advance(165 * time.Millisecond)
	settleMain(t, tt, c)
	old := preflight.AnalyzeLines("notes")
	c.receiveAnalysis(oldVersion, &old)
	if v := c.names.paste.Peek(); len(v.Rows) != 1 || v.Rows[0].Raw != "notes.txt" {
		t.Fatal("stale paste won")
	}
	tt.Key(ui.Cmd, ui.Key3)
	tt.Key(ui.Cmd, ui.Key2)
	trayText(t, tt, "notes.txt")
	trayClick(t, tt, "扫描本机目录")
	trayText(t, tt, "示例目录")
	var entries []preflight.InputEntry
	for i := range 61 {
		entries = append(entries, preflight.InputEntry{Path: fmt.Sprintf("bad?%02d", i)})
	}
	plan, err := preflight.AnalyzeEntries(entries)
	if err != nil {
		t.Fatal(err)
	}
	report := plan.Report(true)
	c.names.dir.Set(&report)
	tt.Frame()
	if tt.HasExactText("bad?60") {
		t.Fatal("more than one batch rendered")
	}
	scrollEnd()
	trayClick(t, tt, "继续显示 · 剩余 1 项")
	trayText(t, tt, "bad?60")
	if _, ok := tt.Find("继续显示 · 剩余 1 项"); ok {
		t.Error("paging control left behind")
	}
}

func TestNativeMainDefersCloseDuringPicker(t *testing.T) {
	d, _ := fixture(t, "off")
	release := make(chan struct{})
	d.pickDir = func(ctx context.Context) ([]string, error) {
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c := newMainController(t.Context(), d)
	c.apply(d.Refresh(t.Context()), false)
	destroyed := 0
	c.hide = func() { t.Error("hid the picker parent") }
	c.destroy = func() { destroyed++ }
	tt := ui.NewTester(c.render, mainWidth, mainHeight)
	defer tt.Close()
	tt.Key(ui.Cmd, ui.Key2)
	trayClick(t, tt, "选择目录…")
	tt.Key(ui.Cmd, ui.KeyW)
	if c.hidden || destroyed != 0 || c.names.scanning.Peek() != "picker" {
		t.Fatal("Cmd+W interrupted the picker")
	}
	close(release)
	settleMain(t, tt, c)
	if !c.hidden || destroyed != 1 || c.names.closeAfterPick {
		t.Fatalf("deferred close not applied exactly once: hidden=%t destroys=%d", c.hidden, destroyed)
	}
}

func TestNativeMainPreferences(t *testing.T) {
	d := newDesktop(true)
	c, tt := mainTester(t, d, d.Refresh(t.Context()))
	tt.Resize(740, 500)
	tt.Key(ui.Cmd, ui.KeyComma)
	const finder = "挂载后自动在访达中打开"
	const stores = "禁止访达在网络卷写入 .DS_Store"
	check := func(name string, want bool) ui.AccessInfo {
		t.Helper()
		a, ok := tt.AccessByRole(ui.RoleSwitch, name)
		if !ok || a.Checked != want {
			t.Fatal(name, a.Checked)
		}
		return a
	}
	flip := func(name string, before bool) {
		t.Helper()
		a := check(name, before)
		if a.Bounds.H != 22 {
			t.Fatalf("%s not visible %+v", name, a.Bounds)
		}
		tt.ClickAt(a.Bounds.Center())
		settleMain(t, tt, c)
		check(name, !before)
	}
	check(finder, false)
	check(stores, false)
	flip(finder, false)
	flip(stores, false)
	if snap := d.Refresh(t.Context()); !snap.Config.AutoOpenFinder || !snap.DSStoreNetworkDisabled {
		t.Fatal("desktop preferences not saved")
	}
	tt.Key(ui.Cmd, ui.Key3)
	trayText(t, tt, "网络卷 .DS_Store 抑制", "已开启")
	if _, ok := tt.AccessByRole(ui.RoleSwitch, stores); ok {
		t.Error("diagnosis exposes writable policy")
	}
	if a, ok := tt.AccessByRole(ui.RoleButton, "打开系统设置"); !ok || !a.Disabled {
		t.Error("demo can open FDA settings")
	}
	if _, err := d.SetDSStoreNetworkDisabled(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyR)
	settleMain(t, tt, c)
	trayText(t, tt, "未开启")
	trayClick(t, tt, "复制脱敏摘要")
	settleMain(t, tt, c)
	trayText(t, tt, "演示模式未写入剪贴板。")
	trayClick(t, tt, "管理 CLI")
	check(stores, false)
	check(finder, true)
	// Apply an external change while this settings page remains mounted.
	if _, err := d.UpdateConfig(t.Context(), "auto_open_finder", "false"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetDSStoreNetworkDisabled(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	trayClick(t, tt, "重新扫描")
	settleMain(t, tt, c)
	check(finder, false)
	check(stores, true)
	tt.Resize(960, 640)
	tt.Frame()
	tt.Scroll(ui.Point{X: 640, Y: 360}, 0, 1000)
	tt.Advance(time.Second)
	for _, name := range []string{"允许 CLI / Agent 发起挂载与卸载", "CLI 变更前显示目标核对框", "CLI 默认只读挂载", "保留 iCloud 专用代理"} {
		flip(name, name != "保留 iCloud 专用代理")
	}
	trayClick(t, tt, "ntfs3")
	settleMain(t, tt, c)
	cfg := d.Refresh(t.Context()).Config
	if cfg.AllowCLIMutations || cfg.ConfirmCLIMutations || cfg.CLIDefaultReadOnly || !cfg.PreservePrivateRelay || cfg.DefaultFSDriver != "ntfs3" {
		t.Fatalf("settings not persisted %+v", cfg)
	}
	trayClick(t, tt, "ntfs-3g 推荐")
	settleMain(t, tt, c)
	if d.Refresh(t.Context()).Config.DefaultFSDriver != "ntfs-3g" {
		t.Fatal("driver not restored")
	}
	snap := d.Refresh(t.Context())
	snap.Audit = []config.AuditEntry{{Source: "cli", Device: "disk83s1", Action: "mount", Mode: "read-only", ResultCode: "OK", OpID: "not-for-display", DurationMS: 72}, {Source: "gui", Action: "unmount", Device: "disk94s1", ResultCode: "ERR_MOUNT_FAILED"}}
	c.apply(snap, false)
	tt.Frame()
	tt.Scroll(ui.Point{X: 640, Y: 360}, 0, 1000)
	tt.Advance(time.Second)
	trayClick(t, tt, "近期脱敏审计 (2)")
	trayText(t, tt, "CLI", "mount --read-only", "disk83s1", "· 72 ms", "OK", "GUI", "ERR_MOUNT_FAILED")
	if tt.HasText("not-for-display") || tt.HasExactText("完全卸载…") {
		t.Error("wrong audit content")
	}
	trayClick(t, tt, "运行环境与卸载")
	trayText(t, tt, identity.RuntimePrefix)
}

func checkQuietMain(t *testing.T, c *mainController, tt *ui.Tester) {
	t.Helper()
	if m, said := c.toast.Peek(), tt.Announcements(); m != (toastMessage{}) || len(said) != 0 || c.dialog.Peek() || c.sheet.title != "" {
		t.Fatalf("unexpected feedback: toast=%+v announcements=%q dialog=%q", m, said, c.sheet.title)
	}
}

// Make config.Save fail while config.Load still supplies the real saved values.
func readOnlySettings(t *testing.T, dir string, cfg config.Config) {
	t.Helper()
	if err := config.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	denySettingWrites(t, dir)
}

func denySettingWrites(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Error(err)
		}
	})
}

func TestNativeMainSettingRollback(t *testing.T) {
	testSettingRollback(t, 0)
}

func TestNativeMainConsecutiveSettingRollback(t *testing.T) {
	t.Run("success-failure", func(t *testing.T) { testSettingRollback(t, 1) })
	t.Run("success-success-failure", func(t *testing.T) { testSettingRollback(t, 2) })
}

func TestNativeMainSettingTrayReopen(t *testing.T) {
	t.Run("success-failure", func(t *testing.T) { testSettingRollback(t, 1, "tray-before", "tray-after") })
	t.Run("success-success-success-failure", func(t *testing.T) { testSettingRollback(t, 3, "tray-after") })
}

// Exercise the tray button and let the drives page replace the settings tree
// before using the workbench shortcuts to recreate it and request a rescan.
func reopenSettingsViaTray(t *testing.T, c *mainController, tt *ui.Tester) {
	t.Helper()
	tray := newTrayController(t.Context(), c.d)
	popover := ui.NewTester(tray.render, trayWidth, trayHeight)
	defer popover.Close()
	trayClick(t, popover, "打开工作台")
	tt.SetWindowHidden(false)
	tt.Frame()
	if c.hidden || c.page.Peek().id != "drives" || !tt.HasExactText("磁盘详情") {
		t.Fatal("tray did not open the drives page")
	}
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Key(ui.Cmd, ui.KeyR)
	if c.page.Peek().id != "settings" || !c.refreshing || !c.repeat {
		t.Fatal("expected rebuilt settings with a rescan queued")
	}
}

type settingControl struct {
	key, label string
	checked    bool
}

// Verify the current selection and return the target for the next change.
func (tc settingControl) check(t *testing.T, tt *ui.Tester, want bool) ui.AccessInfo {
	t.Helper()
	role := ui.RoleSwitch
	if tc.key == "default_fs_driver" {
		role = ui.RoleRadio
	}
	a, ok := tt.AccessByRole(role, tc.label)
	if !ok || a.Checked != want {
		t.Fatalf("%s checked=%t, want %t", tc.key, a.Checked, want)
	}
	if role == ui.RoleRadio {
		other, ok := tt.AccessByRole(role, "ntfs-3g 推荐")
		if !ok || other.Checked == want {
			t.Fatalf("ntfs-3g checked=%t, want %t", other.Checked, !want)
		}
		if want {
			return other
		}
	}
	return a
}

func (tc settingControl) expected(t *testing.T, cfg config.Config, checked bool) (config.Config, bool) {
	t.Helper()
	switch tc.key {
	case "ds_store_network_disabled":
		return cfg, checked
	case "default_fs_driver":
		cfg.DefaultFSDriver = "ntfs-3g"
		if checked {
			cfg.DefaultFSDriver = "ntfs3"
		}
	default:
		value := fmt.Sprint(checked)
		if _, err := cfg.Setting(tc.key, &value); err != nil {
			t.Fatal(err)
		}
	}
	return cfg, false
}

// Hold the service mutation until the UI has changed visibility.
func (tc settingControl) startSave(t *testing.T, c *mainController, tt *ui.Tester, window string, before bool) {
	t.Helper()
	c.d.actMu.Lock()
	defer c.d.actMu.Unlock()
	tt.ClickAt(tc.check(t, tt, before).Bounds.Center())
	if c.pending.Peek() != "settings" {
		t.Fatal("save did not start")
	}
	tc.check(t, tt, !before)
	if window == "close" || window == "close-reopen" || window == "tray-before" || window == "tray-after" {
		closed := false
		c.hide = func() { closed = true }
		tt.Key(ui.Cmd, ui.KeyW)
		if !closed || !c.hidden {
			t.Fatal("Cmd+W did not conceal the window immediately")
		}
	}
	if window != "visible" {
		tt.SetWindowHidden(true)
	}
	if window == "tray-before" {
		reopenSettingsViaTray(t, c, tt)
		tc.check(t, tt, before)
	}
	if window == "hide-show" || window == "close-reopen" {
		tt.SetWindowHidden(false)
		tt.Key(ui.Cmd, ui.KeyR)
	}
}

func testSettingRollback(t *testing.T, successes int, windows ...string) {
	if len(windows) == 0 {
		windows = []string{"visible", "hidden", "close", "hide-show", "close-reopen"}
	}
	cfg := config.Default()
	cfg.AllowCLIMutations = false // A failed opt-in must leave the saved restriction visible.
	for _, tc := range []settingControl{
		{"allow_cli_mutations", "允许 CLI / Agent 发起挂载与卸载", cfg.AllowCLIMutations},
		{"confirm_cli_mutations", "CLI 变更前显示目标核对框", cfg.ConfirmCLIMutations},
		{"cli_default_read_only", "CLI 默认只读挂载", cfg.CLIDefaultReadOnly},
		{"preserve_private_relay", "保留 iCloud 专用代理", cfg.PreservePrivateRelay},
		{"auto_open_finder", "挂载后自动在访达中打开", cfg.AutoOpenFinder},
		{"ds_store_network_disabled", "禁止访达在网络卷写入 .DS_Store", false},
		{"default_fs_driver", "ntfs3", cfg.DefaultFSDriver == "ntfs3"},
	} {
		for _, window := range windows {
			t.Run(tc.key+"/"+window, func(t *testing.T) {
				d, r := fixture(t, "off")
				// Keep diagnostics stable without spawning a bridge on every rescan.
				d.client.BridgePath = filepath.Join(d.configDir, "missing-bridge")
				if err := config.Save(d.configDir, cfg); err != nil {
					t.Fatal(err)
				}
				writes, disabled := 0, false
				d.defaults = func(_ context.Context, args ...string) ([]byte, error) {
					if args[0] == "read" {
						return fmt.Append(nil, disabled), nil
					}
					writes++
					if writes > successes {
						return nil, os.ErrPermission
					}
					disabled = args[4] == "true"
					return nil, nil
				}
				c := newMainController(t.Context(), d)
				c.apply(d.Refresh(t.Context()), false)
				var win *ui.Context
				tt := ui.NewTester(func() { win = ui.Current(); c.render() }, mainWidth, 1000)
				defer tt.Close()
				d.showMain = func(tab, device string) {
					win.Post(func() { c.Navigate(tab, device); c.refresh() })
				}
				tt.Key(ui.Cmd, ui.KeyComma)
				save := func(before bool, window string) {
					t.Helper()
					tc.startSave(t, c, tt, window, before)
					// Wait for the UI callback alone, leaving the scan in flight.
					waitMain(t, tt, func() bool { return c.pending.Peek() != "" })
					hidden := window == "hidden" || window == "close" || window == "tray-after"
					if c.hidden != hidden {
						t.Fatalf("hidden=%t, want %t", c.hidden, hidden)
					}
				}

				// Keep the first scan in flight across all saves and any page rebuilds.
				successWindow := window
				if window == "tray-before" || window == "tray-after" {
					successWindow = "visible"
				}
				gate := &blockedReader{r, make(chan struct{}), make(chan struct{})}
				release := sync.OnceFunc(func() { close(gate.release) })
				if successes > 0 {
					d.reader = gate
					defer settleMain(t, tt, c)
					defer release()
				}
				committed := tc.checked
				wantConfig, wantStores := cfg, false
				for i := range successes {
					save(committed, successWindow)
					committed = !committed
					tc.check(t, tt, committed)
					if c.hidden {
						checkQuietMain(t, c, tt)
						tt.SetWindowHidden(false)
					} else if m, said := c.toast.Peek(), tt.Announcements(); m.failed || m.text == "" || !slices.Equal(said, []string{m.text}) {
						t.Fatalf("expected a single save confirmation, got %+v and %q", m, said)
					}
					if i == 0 {
						select {
						case <-gate.entered:
						case <-time.After(5 * time.Second):
							t.Fatal("refresh did not start")
						}
					}
					wantConfig, wantStores = tc.expected(t, cfg, committed)
					if snap := c.snapshot.Peek(); snap.Config != wantConfig || snap.DSStoreNetworkDisabled != wantStores || c.commitGen != uint64(i+1) {
						t.Fatalf("save %d missing from snapshot: %+v, defaults=%t, generation=%d", i+1, snap.Config, snap.DSStoreNetworkDisabled, c.commitGen)
					}
					if saved, err := config.Load(d.configDir); err != nil || saved != wantConfig || disabled != wantStores {
						t.Fatalf("save %d not persisted: %+v, defaults=%t, %v", i+1, saved, disabled, err)
					}
				}
				denySettingWrites(t, d.configDir)
				beforeFailure := c.snapshot.Peek()
				save(committed, window)
				if c.commitGen != uint64(successes) {
					t.Fatalf("failed save advanced generation to %d, want %d", c.commitGen, successes)
				}
				if successes > 0 && (!c.refreshing || c.snapshot.Peek() != beforeFailure) {
					t.Fatal("failed save replaced the committed snapshot while the scan was blocked")
				}
				tc.check(t, tt, committed)
				hidden := c.hidden
				if hidden {
					checkQuietMain(t, c, tt)
					if window == "tray-after" {
						reopenSettingsViaTray(t, c, tt)
						tc.check(t, tt, committed)
					}
				} else {
					want := "无法保存设置。"
					if tc.key == "ds_store_network_disabled" {
						want = "无法更新当前用户的网络卷 .DS_Store 偏好。"
					}
					m, said := c.toast.Peek(), tt.Announcements()
					if !m.failed || m.text != want || !tt.HasExactText(want) || !slices.Equal(said, []string{want}) {
						t.Fatalf("expected a single visible save error, got %+v and %q", m, said)
					}
				}
				if window == "visible" && successes > 0 {
					// A local tab switch also rebuilds settings without a rescan.
					tt.Key(ui.Cmd, ui.Key1)
					tt.Key(ui.Cmd, ui.KeyComma)
					tc.check(t, tt, committed)
				}
				release()
				if c.hidden {
					settleMain(t, tt, c)
					tt.SetWindowHidden(false)
					tc.check(t, tt, committed)
				}
				tt.Key(ui.Cmd, ui.KeyR)
				settleMain(t, tt, c)
				tc.check(t, tt, committed)
				snap := c.snapshot.Peek()
				if saved, err := config.Load(d.configDir); err != nil || saved != wantConfig || snap.Config != saved || snap.DSStoreNetworkDisabled != wantStores || c.hidden {
					t.Fatalf("reopened settings differ from saved state: %+v, defaults=%t, %v", snap.Config, snap.DSStoreNetworkDisabled, err)
				}
				if tc.key == "ds_store_network_disabled" && writes != successes+1 {
					t.Fatalf("defaults writes=%d, want %d", writes, successes+1)
				}
				if hidden {
					checkQuietMain(t, c, tt)
				}
			})
		}
	}
}

func TestNativeMainSettingCommitDuringRefresh(t *testing.T) {
	d, r := fixture(t, "off")
	c := newMainController(t.Context(), d)
	c.apply(d.Refresh(t.Context()), false)
	tt := ui.NewTester(c.render, mainWidth, 1000)
	defer tt.Close()
	defer settleMain(t, tt, c)
	tt.Key(ui.Cmd, ui.KeyComma)

	// Refresh reads config before defaults. Hold the first scan after it has
	// sampled both, then hold the trailing scan before it samples either.
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	holdFirst := sync.OnceFunc(func() { close(entered); <-resume })
	var disabled bool
	d.defaults = func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "write" {
			disabled = args[4] == "true"
			return nil, nil
		}
		value := disabled
		holdFirst()
		return fmt.Append(nil, value), nil
	}
	r.medium = disk("rw")
	if err := os.Mkdir(d.opsDir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	op := ops.Record{Schema: 1, Device: device, Source: "cli", Action: "unmount", OpID: "in-progress", Phase: "unmounting", StartedAt: now, UpdatedAt: now}
	data, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.opsDir, device+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyR)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("scan did not sample the old settings")
	}
	trailing := &blockedReader{r, make(chan struct{}), make(chan struct{})}
	d.reader = trailing
	finish := sync.OnceFunc(func() { close(trailing.release) })
	defer finish()

	// UpdateConfig must publish the whole saved config, including an unrelated
	// change made by a different writer since the initial snapshot.
	cfg := config.Default()
	cfg.AutoOpenFinder = true
	if err := config.Save(d.configDir, cfg); err != nil {
		t.Fatal(err)
	}
	cli := settingControl{"allow_cli_mutations", "允许 CLI / Agent 发起挂载与卸载", true}
	stores := settingControl{"ds_store_network_disabled", "禁止访达在网络卷写入 .DS_Store", false}
	for _, tc := range []settingControl{cli, stores} {
		tc.startSave(t, c, tt, "visible", tc.checked)
		waitMain(t, tt, func() bool { return c.pending.Peek() != "" })
	}
	cfg.AllowCLIMutations = false
	checkCommitted := func() {
		t.Helper()
		snap := c.snapshot.Peek()
		if snap.Config != cfg || !snap.DSStoreNetworkDisabled {
			t.Fatalf("lost committed settings: %+v, defaults=%t", snap.Config, snap.DSStoreNetworkDisabled)
		}
		cli.check(t, tt, false)
		stores.check(t, tt, true)
	}
	checkCommitted()
	if !c.refreshing || !c.repeat || c.commitGen != 2 {
		t.Fatal("saves did not queue a trailing refresh")
	}
	release()
	waitMain(t, tt, func() bool { return c.repeat })
	if !c.refreshing {
		t.Fatal("missing trailing refresh")
	}
	checkCommitted()
	snap := c.snapshot.Peek()
	if v := driveByID(snap, device); v == nil || v.Access != "rw" || snap.Security[device] == nil || snap.Security[device].Overall != "enforced" {
		t.Fatal("discarded the earlier scan's drive or security update")
	}
	if len(snap.Ops) != 1 || snap.Ops[0] != op || c.notice.Peek() == nil || c.notice.Peek().OpID != op.OpID {
		t.Fatal("discarded the earlier scan's CLI progress")
	}

	// Only the queued refresh can pick up these external changes.
	cfg.DefaultFSDriver = "ntfs3"
	if err := config.Save(d.configDir, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetDSStoreNetworkDisabled(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	finish()
	settleMain(t, tt, c)
	snap = c.snapshot.Peek()
	if snap.Config != cfg || snap.DSStoreNetworkDisabled || len(snap.Audit) != 2 || snap.Audit[0].Action != "set-ds-store-policy" {
		t.Fatalf("trailing refresh missed external changes: %+v, defaults=%t, audit=%+v", snap.Config, snap.DSStoreNetworkDisabled, snap.Audit)
	}
	cli.check(t, tt, false)
	stores.check(t, tt, false)
	driver := settingControl{"default_fs_driver", "ntfs3", false}
	driver.check(t, tt, true)
}

func TestNativeMainSettingRefreshDuringSave(t *testing.T) {
	for _, tc := range []struct {
		role  ui.AccessRole
		label string
	}{
		{ui.RoleSwitch, "允许 CLI / Agent 发起挂载与卸载"},
		{ui.RoleRadio, "ntfs3"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			d, _ := fixture(t, "off")
			c := newMainController(t.Context(), d)
			c.apply(d.Refresh(t.Context()), false)
			tt := ui.NewTester(c.render, mainWidth, 1000)
			defer tt.Close()
			tt.Key(ui.Cmd, ui.KeyComma)
			before, ok := tt.AccessByRole(tc.role, tc.label)
			if !ok {
				t.Fatal("missing setting")
			}
			func() {
				d.actMu.Lock()
				defer d.actMu.Unlock()
				tt.ClickAt(before.Bounds.Center())
				tt.SetWindowHidden(true)
				// Another writer changes the settings. Reopen and rebuild the page
				// from that snapshot before the original control's save fails.
				cfg := config.Default()
				cfg.AllowCLIMutations, cfg.DefaultFSDriver = false, "ntfs3"
				readOnlySettings(t, d.configDir, cfg)
				tt.SetWindowHidden(false)
				tt.Key(ui.Cmd, ui.KeyR)
				waitMain(t, tt, func() bool { return c.refreshing })
				if c.pending.Peek() != "settings" || c.snapshot.Peek().Config != cfg {
					t.Fatal("new snapshot did not arrive during the save")
				}
			}()
			waitMain(t, tt, func() bool { return c.pending.Peek() != "" })
			if !c.toast.Peek().failed {
				t.Fatal("missing save failure after reopening")
			}
			settleMain(t, tt, c)
			if a, ok := tt.AccessByRole(tc.role, tc.label); !ok || a.Checked == before.Checked {
				t.Fatal("old rollback replaced the newer setting")
			}
		})
	}
}

func TestNativeMainHiddenCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, label string
		page        ui.Key
	}{
		{"report", "复制脱敏摘要", ui.Key3},
		{"shim", "安装 CLI…", ui.KeyComma},
		{"copy", "复制路径", ui.Key1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := fixture(t, "native")
			var copied []string
			d.copyText = func(text string) { copied = append(copied, text) }
			c := newMainController(t.Context(), d)
			c.apply(d.Refresh(t.Context()), false)
			tt := ui.NewTester(c.render, mainWidth, mainHeight)
			defer tt.Close()
			tt.Key(ui.Cmd, tc.page)
			func() {
				// All three workers read demo state before accessing the fixture.
				d.mu.Lock()
				defer d.mu.Unlock()
				trayClick(t, tt, tc.label)
				if c.pending.Peek() != tc.name {
					t.Fatal("operation did not start")
				}
				tt.SetWindowHidden(true)
			}()
			settleMain(t, tt, c)
			checkQuietMain(t, c, tt)
			tt.SetWindowHidden(false)
			checkQuietMain(t, c, tt)
			if len(copied) != 0 {
				t.Fatal("hidden action wrote to the clipboard")
			}
			// The same operation must still reach the clipboard or dialog when visible.
			trayClick(t, tt, tc.label)
			settleMain(t, tt, c)
			switch tc.name {
			case "report":
				if !slices.Equal(copied, []string{c.snapshot.Peek().report()}) {
					t.Fatal("missing visible report")
				}
			case "shim":
				if !c.dialog.Peek() || c.sheet.conflict != "外部符号链接" {
					t.Fatal("missing visible conflict")
				}
			case "copy":
				if !slices.Equal(copied, []string{mountPath}) {
					t.Fatal("missing visible mount path")
				}
			}
		})
	}
}

func TestNativeMainCLI(t *testing.T) {
	d := newDesktop(true)
	d.sample.drives = nil
	d.sample.shim.ShadowedBy = "/example/bin/ntfsgo"
	c, tt := mainTester(t, d, d.Refresh(t.Context()))
	tt.Key(ui.Cmd, ui.KeyComma)
	trayText(t, tt, "PATH 中存在更早的同名命令", "/example/bin/ntfsgo")
	click := func(label string) { t.Helper(); trayClick(t, tt, label); settleMain(t, tt, c) }
	click("复制调用示例")
	trayText(t, tt, "演示模式未写入剪贴板。")
	click("安装 CLI…")
	tt.Key(0, ui.KeyEscape)
	if c.dialog.Peek() || d.Refresh(t.Context()).ShimStatus.State != "conflict" {
		t.Fatal("took over without consent")
	}
	click("安装 CLI…")
	click("备份并接管 CLI")
	trayText(t, tt, "CLI 已托管", "修复 / 重装", "仅卸载 CLI")
	click("修复 / 重装")
	click("仅卸载 CLI")
	click("恢复最近一次备份（如有）")
	click("确认卸载 CLI")
	if d.Refresh(t.Context()).ShimStatus.State != "conflict" {
		t.Fatal("backup not restored")
	}
	click("安装 CLI…")
	click("备份并接管 CLI")
	click("仅卸载 CLI")
	click("确认卸载 CLI")
	if d.Refresh(t.Context()).ShimStatus.State != "missing" {
		t.Fatal("restored without request")
	}
	tt.Scroll(ui.Point{X: 610, Y: 380}, 0, 1000)
	tt.Advance(time.Second)
	click("完全卸载…")
	trayText(t, tt, "移除运行时和助手？", "确认移除")
	if tt.HasText("恢复最近一次备份（如有）") {
		t.Fatal("full removal offered restore")
	}
	click("取消")
	if !d.Refresh(t.Context()).Diagnose.RuntimeExists {
		t.Fatal("removed on cancel")
	}
	click("完全卸载…")
	click("确认移除")
	trayText(t, tt, "已模拟移除助手和运行时")
	if d.Refresh(t.Context()).Diagnose.RuntimeExists {
		t.Fatal("full removal failed")
	}
	tt.Key(ui.Cmd, ui.Key3)
	trayText(t, tt, "尚未部署")
	click("安装或修复助手…")
	if !d.Refresh(t.Context()).Diagnose.RuntimeExists {
		t.Fatal("repair failed")
	}
}

func TestNativeMainDismissals(t *testing.T) {
	for _, label := range []string{"安装 CLI…", "完全卸载…"} {
		for _, exit := range []string{"cancel", "escape", "outside", "hidden", "close", "target"} {
			t.Run(label+"/"+exit, func(t *testing.T) {
				d := newDesktop(true)
				d.sample.drives = nil
				c, tt := mainTester(t, d, d.Refresh(t.Context()))
				tt.Resize(740, 500)
				tt.Key(ui.Cmd, ui.KeyComma)
				if label == "完全卸载…" {
					tt.Scroll(ui.Point{X: 510, Y: 310}, 0, 1000)
					tt.Advance(time.Second)
				}
				trayClick(t, tt, label)
				settleMain(t, tt, c)
				if !c.dialog.Peek() || !tt.Focused("取消") {
					t.Fatal("cancel is not the initial action")
				}
				switch exit {
				case "cancel":
					trayClick(t, tt, "取消")
				case "escape":
					tt.Key(0, ui.KeyEscape)
				case "outside":
					tt.ClickAt(ui.Point{X: 10, Y: 110})
				case "hidden":
					tt.SetWindowHidden(true)
				case "close":
					tt.Key(ui.Cmd, ui.KeyW)
				case "target":
					c.Navigate("drives", "disk82s1")
				}
				settleMain(t, tt, c)
				if c.dialog.Peek() || c.sheet.title != "" {
					t.Fatal("dialog retained after dismissal")
				}
				if snap := d.Refresh(t.Context()); !snap.Diagnose.RuntimeExists || snap.ShimStatus.State != "conflict" {
					t.Fatal("dismissal applied a change")
				}
			})
		}
	}
}

func TestNativeMainConflictKinds(t *testing.T) {
	d := newDesktop(true)
	c := newMainController(t.Context(), d)
	c.apply(d.Refresh(t.Context()), false)
	var win *ui.Context
	tt := ui.NewTester(func() { win = ui.Current(); c.render() }, 740, 500)
	defer tt.Close()
	for _, tc := range []struct {
		kind, code             string
		install, backup, allow bool
	}{
		{"symlink", "ERR_SHIM_CONFLICT", true, false, true},
		{"foreign_file", "ERR_SHIM_CONFLICT", true, false, true},
		{"other", "ERR_SHIM_CONFLICT", true, false, false},
		{"directory", "ERR_SHIM_CONFLICT", true, false, false},
		{"symlink", "ERR_SHIM_CONFLICT", true, true, false},
		{"symlink", "ERR_SHIM_CONFLICT", false, false, false},
		{"symlink", "ERR_OPERATION_FAILED", true, false, false},
	} {
		win.Post(func() {
			c.shimResult(tc.install, tc.backup, ShimActionResult{Code: tc.code, ConflictType: tc.kind}, nil)
		})
		tt.Frame()
		tt.Frame()
		if c.dialog.Peek() != tc.allow || tt.HasExactText("备份并接管 CLI") != tc.allow {
			t.Fatalf("unexpected takeover for %+v", tc)
		}
		if tc.allow {
			if tc.kind == "symlink" {
				trayText(t, tt, "外部符号链接")
			}
			trayClick(t, tt, "取消")
		} else if !c.toast.Peek().failed {
			t.Fatal("conflict silently ignored")
		}
	}
}

func TestNativeMainDestroyAndRestore(t *testing.T) {
	d := newDesktop(true)
	snap, err := d.DemoSync(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newMainController(t.Context(), d)
	c.apply(snap, false)
	c.selected.Set(snap.Drives[1].ID)
	c.folded.Set(true)
	c.panel.Set(1)
	c.page.Set(mainPages[3])
	c.names.text.Set("private.txt")
	cfg := snap.Config
	cfg.AutoOpenFinder = true
	c.commitConfig(cfg)
	c.commitDSStore(true)
	want := c.snapshot.Peek()
	var saved mainState
	c.hide = func() { t.Error("idle close hid the window") }
	c.destroy = func() {
		if !c.hidden || c.dialog.Peek() || c.popup != nil || c.destroyOnIdle {
			t.Error("destroy called before concealment")
		}
		saved = c.saveState()
	}
	tt := ui.NewTester(c.render, mainWidth, mainHeight)
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Close()
	if !c.disposed || saved.snapshot != want || saved.commitGen != 2 || saved.page != mainPages[3] ||
		saved.selected != snap.Drives[1].ID || !saved.folded || saved.panel != 1 {
		t.Fatalf("idle close did not capture the workbench: %+v", saved)
	}

	next := newMainController(t.Context(), d)
	next.restoreState(saved)
	if next.saveState() != saved || next.hidden || next.disposed || next.body == c.body || next.side == c.side ||
		next.page == c.page || next.snapshot == c.snapshot || next.names.text == c.names.text || next.names.text.Peek() != "" {
		t.Fatal("rebuilt window lost state or retained a UI object")
	}
	if motion := next.motions[snap.Ops[0].OpID]; motion == nil || motion == c.motions[snap.Ops[0].OpID] {
		t.Fatal("live progress needs a fresh animation on the first frame")
	}
	rebuilt := ui.NewTester(next.render, mainWidth, mainHeight)
	defer rebuilt.Close()
	rebuilt.Key(ui.Cmd, ui.Key1)
	rebuilt.Frame()
	next.apply(snap, true)
	if got := next.snapshot.Peek(); got.Config != cfg || !got.DSStoreNetworkDisabled || next.commitGen != 2 {
		t.Fatal("a stale refresh overwrote restored settings")
	}
}

func TestNativeMainDestroyAfterSave(t *testing.T) {
	for _, key := range []string{"auto_open_finder", "ds_store_network_disabled"} {
		for _, path := range []string{"commit", "rollback", "reopen"} {
			t.Run(key+"/"+path, func(t *testing.T) {
				d, r := fixture(t, "off")
				fail := path == "rollback"
				if fail && key == "auto_open_finder" {
					readOnlySettings(t, d.configDir, config.Default())
				}
				disabled := false
				d.defaults = func(_ context.Context, args ...string) ([]byte, error) {
					if args[0] == "read" {
						return fmt.Append(nil, disabled), nil
					}
					if fail {
						return nil, os.ErrPermission
					}
					disabled = args[4] == "true"
					return nil, nil
				}
				c := newMainController(t.Context(), d)
				c.apply(d.Refresh(t.Context()), false)
				before := r.scans.Load()
				var window *ui.Context
				tt := ui.NewTester(func() { window = ui.Current(); c.render() }, mainWidth, mainHeight)
				defer tt.Close()
				var events []string
				var saved mainState
				c.hide = func() { events = append(events, "hide") }
				c.destroy = func() {
					if c.pending.Peek() != "" || c.destroyOnIdle || !c.hidden {
						t.Error("destroyed with unfinished work or a visible window")
					}
					events = append(events, "destroy")
					saved = c.saveState()
				}
				finish := func(event string) func() {
					return func() {
						if c.pending.Peek() != "" {
							t.Error("pending not cleared before finish")
						}
						events = append(events, event)
					}
				}
				func() {
					d.actMu.Lock()
					defer d.actMu.Unlock()
					window.Post(func() { c.saveSetting(key, "true", finish("commit"), finish("rollback")) })
					tt.Frame()
					tt.Key(ui.Cmd, ui.KeyW)
					tt.SetWindowHidden(true)
					if !c.hidden || !c.destroyOnIdle || c.pending.Peek() != "settings" || !slices.Equal(events, []string{"hide"}) {
						t.Fatalf("pending close did not defer destruction: %v", events)
					}
					if path == "reopen" {
						tt.SetWindowHidden(false)
						if c.destroyOnIdle || c.hidden {
							t.Fatal("reopen failed to cancel deferred destruction")
						}
					}
				}()
				settleMain(t, tt, c)
				if path == "reopen" {
					if !slices.Equal(events, []string{"hide", "commit"}) || c.commitGen != 1 || r.scans.Load() != before+1 {
						t.Fatalf("reopened save events=%v scans=%d", events, r.scans.Load())
					}
					return
				}
				checkQuietMain(t, c, tt)
				if !slices.Equal(events, []string{"hide", path, "destroy"}) || r.scans.Load() != before || c.refreshing {
					t.Fatalf("unexpected hidden save events=%v scans=%d", events, r.scans.Load())
				}
				wantGen := uint64(1)
				if fail {
					wantGen = 0
				}
				if saved.commitGen != wantGen || saved.snapshot.Config.AutoOpenFinder != (!fail && key == "auto_open_finder") ||
					saved.snapshot.DSStoreNetworkDisabled != (!fail && key == "ds_store_network_disabled") {
					t.Fatalf("incorrect settings at destruction: %+v", saved)
				}
			})
		}
	}
}

func TestNativeManualRescanClearsVerifiedScan(t *testing.T) {
	d, _ := fixture(t, "off")
	main, tray := newMainController(t.Context(), d), newTrayController(t.Context(), d)
	for _, win := range []*nativeWindow{&main.nativeWindow, &tray.nativeWindow} {
		d.setRecentScan(volume.Listing{MountsAvailable: true})
		called := false
		win.refreshBoth = func(fresh bool) {
			called = true
			if !fresh {
				t.Fatal("manual refresh did not request a live scan")
			}
			s := d.RefreshFresh(t.Context())
			if _, ok := d.takeRecentScan(); ok || len(s.Drives) != 1 || s.Drives[0].ID != device {
				t.Error("manual refresh reused or retained the previous mount result")
			}
		}
		win.rescan()
		if !called {
			t.Fatal("manual refresh skipped visible windows")
		}
	}
}

func TestNativeMainDisposal(t *testing.T) {
	d := lockedDemo()
	c := newMainController(t.Context(), d)
	c.apply(d.Refresh(t.Context()), false)
	tt := ui.NewTester(c.render, 740, 500)
	tt.Key(ui.Cmd, ui.Key2)
	trayClick(t, tt, "粘贴路径清单")
	tt.Type("old.txt")
	if c.names.cancel == nil {
		t.Fatal("debounce missing")
	}
	tt.Key(ui.Cmd, ui.Key1)
	trayClick(t, tt, "保险箱")
	trayClick(t, tt, "只读挂载")
	tt.Type("example-secret")
	key := c.sheet.key
	before := c.snapshot.Peek()
	tt.Close()
	if !c.disposed || c.names.cancel != nil || key.Peek() != "" || c.sheet.key != nil || c.dialog.Peek() {
		t.Fatal("window retained a timer or credential")
	}
	c.apply(Snapshot{}, false)
	c.refresh()
	c.Navigate("settings", "")
	c.receiveAnalysis(c.names.version, &preflight.Analysis{})
	if c.refreshing || c.names.paste.Peek() != nil || c.snapshot.Peek() != before || c.page.Peek().id != "drives" {
		t.Fatal("late work ran after shutdown")
	}
}

func TestNativeMainAndTray(t *testing.T) {
	d := lockedDemo()
	d.sample.drives[2].ID = "disk92s1"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := newMainController(ctx, d)
	tray := newTrayController(ctx, d)
	var mainWindow, trayWindow *ui.Context
	tt := ui.NewTester(func() { mainWindow = ui.Current(); c.render() }, 740, 500)
	defer tt.Close()
	ttTray := ui.NewTester(func() { trayWindow = ui.Current(); tray.render() }, trayWidth, trayHeight)
	defer ttTray.Close()
	refreshBoth := func(fresh bool) {
		mainWindow.Post(func() { c.scheduleRefresh(fresh) })
		trayWindow.Post(func() { tray.scheduleRefresh(fresh) })
	}
	c.refreshBoth, tray.refreshBoth = refreshBoth, refreshBoth
	refresh := func() { refreshBoth(false) }
	settle := func() { tt.Frame(); ttTray.Frame(); settleMain(t, tt, c); settleTray(t, ttTray, tray) }
	settle()
	func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for range 5 {
			refresh()
		}
		tt.Frame()
		ttTray.Frame()
		if !c.refreshing || !c.repeat || !tray.refreshing || !tray.repeat {
			t.Fatal("missing trailing refresh")
		}
	}()
	settle()
	trayText(t, tt, "项目归档")
	// Before starting the watcher, only the manual request can refresh the peer.
	for i, window := range []*ui.Tester{tt, ttTray} {
		if _, err := d.SetDSStoreNetworkDisabled(ctx, i == 0); err != nil {
			t.Fatal(err)
		}
		window.Key(ui.Cmd, ui.KeyR)
		settle()
		if c.snapshot.Peek().DSStoreNetworkDisabled != (i == 0) || tray.snapshot.Peek().DSStoreNetworkDisabled != (i == 0) {
			t.Fatal("manual refresh left the other window stale")
		}
	}
	var commands []windowCommand
	d.showMain = func(tab, device string) {
		commands = append(commands, windowCommand{tab, device})
		mainWindow.Post(func() { c.Navigate(tab, device) })
	}
	for _, name := range []string{"打开工作台", "设置", "前往解锁"} {
		trayClick(t, ttTray, name)
		tt.Frame()
	}
	if c.selected.Peek() != "disk82s1" {
		t.Fatal("tray unlock opened wrong disk")
	}
	for _, key := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.KeyComma} {
		ttTray.Key(ui.Cmd, key)
		tt.Frame()
	}
	want := []windowCommand{{"drives", ""}, {"settings", ""}, {"drives", "disk82s1"}, {"drives", ""}, {"preflight", ""}, {"system", ""}, {"settings", ""}}
	if !slices.Equal(commands, want) {
		t.Fatalf("navigation %+v", commands)
	}
	updates, posted, done := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	d.changed = func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}
	go func() {
		defer close(done)
		d.watch(ctx, updates, func(bool) {
			refresh()
			select {
			case posted <- struct{}{}:
			default:
			}
		})
	}()
	defer func() { cancel(); <-done }()
	watch := func() {
		t.Helper()
		select {
		case <-posted:
			settle()
		case <-time.After(5 * time.Second):
			t.Fatal("watch timeout")
		}
	}
	tt.Scroll(ui.Point{X: 510, Y: 310}, 0, 210)
	tt.Advance(time.Second)
	confirm, ok := tt.AccessByRole(ui.RoleSwitch, "CLI 变更前显示目标核对框")
	if !ok || confirm.Bounds.H != 22 || !confirm.Checked {
		t.Fatalf("confirmation switch not visible: %+v", confirm.Bounds)
	}
	tt.ClickAt(confirm.Bounds.Center())
	watch()
	trayText(t, ttTray, "CLI 入口冲突 · 目标核对已关闭")
	tt.Key(ui.Cmd, ui.Key1)
	trayClick(t, tt, "项目归档")
	trayClick(t, ttTray, "安全卸载")
	trayClick(t, ttTray, "确认卸载")
	watch()
	if c.snapshot.Peek().Drives[0].Managed || tray.snapshot.Peek().Drives[0].Managed {
		t.Fatal("tray mutation not mirrored")
	}
	trayClick(t, tt, "只读挂载")
	watch()
	if tray.snapshot.Peek().Drives[0].Access != "ro" {
		t.Fatal("workbench mutation not mirrored")
	}
	trayClick(t, tt, "模拟 CLI")
	watch()
	trayText(t, tt, "CLI 读写挂载 disk92s1")
	trayText(t, ttTray, "CLI")
	trayClick(t, tt, "停止模拟")
	watch()
	if ttTray.HasExactText("CLI") || tt.HasText("CLI 读写挂载 disk92s1") {
		t.Error("progress remained after stop")
	}
	cancel()
	refresh()
	settle()
	if c.refreshing || tray.refreshing {
		t.Error("scan after cancellation")
	}
}

func TestNativeMainOpsDirectory(t *testing.T) {
	// The fixture supplies a synthetic reader, private bridge, defaults stub
	// and temporary config and ops directories. No demo operation is injected.
	d, _ := fixture(t, "off")
	if err := os.Mkdir(d.opsDir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	main, tray := newMainController(ctx, d), newTrayController(ctx, d)
	initial := d.Refresh(ctx)
	main.apply(initial, false)
	tray.apply(initial)
	var mw, tw *ui.Context
	workbench := ui.NewTester(func() { mw = ui.Current(); main.render() }, mainWidth, mainHeight)
	defer workbench.Close()
	popover := ui.NewTester(func() { tw = ui.Current(); tray.render() }, trayWidth, trayHeight)
	defer popover.Close()
	settleMain(t, workbench, main)
	settleTray(t, popover, tray)
	if main.notice.Peek() != nil || popover.HasExactText("CLI") {
		t.Fatal("unexpected initial activity")
	}
	// Suppress hints to exercise the polling fallback even when file events
	// are coalesced. Only the watcher can initiate the next two refreshes.
	posted := make(chan bool, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.watch(ctx, nil, func(active bool) {
			mw.Post(main.refresh)
			tw.Post(tray.refresh)
			select {
			case posted <- active:
			case <-ctx.Done():
			}
		})
	}()
	defer func() { cancel(); <-done }()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	record := ops.Record{Schema: 1, OpID: "external", Device: device, Action: "mount", Source: "cli", Mode: "read-only", StartedAt: now}
	for _, phase := range []string{"booting_vm", "done"} {
		record.Phase, record.UpdatedAt = phase, time.Now().UTC().Format(time.RFC3339Nano)
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d.opsDir, device+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		select {
		case active := <-posted:
			if active == record.Finished() {
				t.Fatalf("unexpected activity for %s", phase)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("watch did not detect %s", phase)
		}
		workbench.Frame()
		popover.Frame()
		settleMain(t, workbench, main)
		settleTray(t, popover, tray)
		trayText(t, workbench, "CLI 只读挂载 "+device, phaseLabel(phase))
		if popover.HasExactText("CLI") == record.Finished() || popover.HasExactText("只读挂载") != record.Finished() {
			t.Fatalf("tray did not reflect %s", phase)
		}
	}
}

func TestNativeMainRiskColors(t *testing.T) {
	d := newDesktop(true)
	c, tt := mainTester(t, d, d.Refresh(t.Context()))
	tt.SetScale(2)
	tt.Key(ui.Cmd, ui.Key2)
	trayClick(t, tt, "粘贴路径清单")
	h := strings.Repeat("中", 85)
	tt.Type("?" + h + "甲\n_" + h + "乙")
	tt.Advance(170 * time.Millisecond)
	settleMain(t, tt, c)
	row := pastedIssue(c.names.paste.Peek().Rows[0])
	if !row.unsafePreview || row.fix == "" {
		t.Fatal("expected an unsafe suggestion")
	}
	for _, palette := range []nativeTokens{lightTokens(), darkTokens()} {
		tt.SetDark(palette.dark)
		tt.Frame()
		img := tt.Image()
		for _, label := range []string{prefixWarning(0, 2), "高危预览 · " + row.fix, "预览同前缀 2", "原名同前缀 0"} {
			bounds, ok := tt.Find(label)
			if !ok || bounds.H <= 0 {
				t.Fatalf("missing risk label %q", label)
			}
			box := image.Rect(int(2*bounds.X), int(2*bounds.Y), int(2*(bounds.X+bounds.W)), int(2*(bounds.Y+bounds.H))).Intersect(img.Bounds())
			var risk, green int
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					p := img.RGBAAt(x, y)
					switch p {
					case color.RGBA{palette.danger.R, palette.danger.G, palette.danger.B, 255}:
						risk++
					case color.RGBA{palette.ok.R, palette.ok.G, palette.ok.B, 255}:
						green++
					}
				}
			}
			if green != 0 || (risk > 0) != (label != "原名同前缀 0") {
				t.Errorf("%q %v: danger pixels %d, green %d", label, bounds, risk, green)
			}
		}
	}
}

func TestNativeMainPrefixWarnings(t *testing.T) {
	h, x := strings.Repeat("中", 85), strings.Repeat("x", 255)
	for _, tc := range []struct {
		name, input  string
		raw, preview int
		warning      string
	}{
		{"original", x + "\n" + x + "甲", 2, 0, "原文存在同前缀高风险，请先在能显示完整原名的环境备份核对，勿在可疑挂载中直接操作；当前修正预览已消除同前缀碰撞"},
		{"preview", "?" + h + "甲\n_" + h + "乙", 0, 2, "修正预览新引入了同前缀碰撞，请勿直接依赖该预览改名或写入 NFS 挂载"},
		{"both", h + "甲\n" + h + "乙", 2, 2, "原文与修正预览均存在同前缀碰撞，请先在能显示完整原名的环境备份核对，勿直接依赖该预览改名或写入 NFS 挂载"},
		{"safe", "notes.txt", 0, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDesktop(true)
			c, tt := mainTester(t, d, d.Refresh(t.Context()))
			tt.Resize(740, 500)
			tt.Key(ui.Cmd, ui.Key2)
			trayClick(t, tt, "粘贴路径清单")
			tt.Type(tc.input)
			tt.Advance(170 * time.Millisecond)
			settleMain(t, tt, c)
			r := c.names.paste.Peek()
			if r == nil || r.NFSPrefixRows != tc.raw || r.NFSPreviewPrefixRows != tc.preview || r.Preview == nil {
				t.Fatalf("incorrect analysis for %s", tc.name)
			}
			for name, n := range map[string]int{"原名": tc.raw, "预览": tc.preview} {
				label := fmt.Sprintf("%s同前缀 %d", name, n)
				trayText(t, tt, label)
				a, ok := tt.AccessByRole(ui.RoleGroup, label)
				if !ok || (a.Description == "高风险") != (n > 0) {
					t.Errorf("wrong risk for %s", label)
				}
			}
			btn, ok := tt.AccessByRole(ui.RoleButton, "复制修正预览")
			if !ok || btn.Disabled || btn.Description != tc.warning {
				t.Errorf("copy warning: %q", btn.Description)
			}
			alert, exists := tt.AccessByRole(ui.RoleAlert, tc.warning)
			if exists != (tc.warning != "") {
				t.Fatal("incorrect warning presence")
			}
			if exists {
				if alert.Bounds != alert.UnclippedBounds || alert.Bounds.H == 0 || !alert.Bounds.Contains(btn.Bounds.Center()) {
					t.Errorf("warning clipped or detached from copy button: %+v, %+v", alert.Bounds, btn.Bounds)
				}
				if tt.HasText("本次检查未发现风险项") {
					t.Error("misleading all-clear")
				}
				if tc.name == "preview" {
					trayText(t, tt, "预览同前缀")
					if !tt.HasText("高危预览 · ") {
						t.Error("missing high-risk suggestion")
					}
				}
			} else {
				trayText(t, tt, "本次检查未发现风险项。")
			}
			if table, ok := tt.Find("预检明细"); !ok || table.H <= 0 || table.Y+table.H > 500 {
				t.Errorf("issue list %+v", table)
			}
			// Substitute only the clipboard. No system capability is installed.
			var copied string
			d.copyText = func(text string) { copied = text }
			d.demo = false
			trayClick(t, tt, "复制修正预览")
			d.demo = true
			trayClick(t, tt, fmt.Sprintf("修正预览 · %d 项建议更改", r.Changed))
			box, ok := tt.AccessByRole(ui.RoleTextField, "修正预览")
			if !ok || box.Value != *r.Preview || copied != box.Value {
				t.Error("displayed or copied preview differs from Go")
			}
			if box.Bounds.H < 73 || box.Bounds.Y+box.Bounds.H > 500 {
				t.Errorf("expanded preview clipped: %+v / %+v", box.Bounds, box.UnclippedBounds)
			}
			if tc.warning != "" && strings.Count(strings.Join(tt.Texts(), "\n"), tc.warning) < 2 {
				t.Error("missing warning in expanded preview")
			}
		})
	}
}
