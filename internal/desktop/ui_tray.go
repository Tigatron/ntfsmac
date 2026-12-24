//go:build darwin && arm64

package desktop

import (
	"context"
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	trayWidth  = 376
	trayHeight = 432
)

type trayAction struct{ device, verb string }

// All controller state belongs to the UI thread. Workers only call Desktop
// with immutable arguments and return their results through Context.Post.
type trayController struct {
	ctx                context.Context
	d                  *Desktop
	snapshot           *ui.Signal[*Snapshot]
	toast              *ui.Signal[toastMessage]
	cancelToast        func()
	confirm            *ui.Signal[bool]
	pending            *ui.Signal[trayAction]
	refreshing, repeat bool
	motions            map[string]*loaderMotion
}

func newTrayController(ctx context.Context, d *Desktop) *trayController {
	return &trayController{ctx: ctx, d: d, snapshot: ui.NewSignal[*Snapshot](nil),
		toast: ui.NewSignal(toastMessage{}), pending: ui.NewSignal(trayAction{})}
}

func (c *trayController) View() *ui.Content { return ui.View(c.render) }

func (c *trayController) apply(snapshot Snapshot) {
	motions := make(map[string]*loaderMotion)
	for _, d := range snapshot.Drives {
		if op := d.ActiveOp; op != nil && !op.Finished() {
			m := c.motions[op.OpID]
			if m == nil {
				m = &loaderMotion{}
			}
			motions[op.OpID] = m
		}
	}
	c.motions = motions
	c.snapshot.Set(&snapshot)
}

// Coalesce watch bursts and menu clicks. Keep the trailing scan, including
// one requested by a mutation that completed during the current scan.
func (c *trayController) refresh() {
	if c.ctx.Err() != nil {
		return
	}
	if c.refreshing {
		c.repeat = true
		return
	}
	c.refreshing = true
	window := ui.Current()
	go func() {
		snapshot := c.d.Refresh(c.ctx)
		window.Post(func() {
			c.refreshing = false
			if c.ctx.Err() != nil {
				return
			}
			c.apply(snapshot)
			if c.repeat {
				c.repeat = false
				c.refresh()
			}
		})
	}()
}

func (c *trayController) notify(text string, failed bool) {
	if text == "" {
		return
	}
	if c.cancelToast != nil {
		c.cancelToast()
	}
	c.toast.Set(toastMessage{text, failed})
	window := ui.Current()
	window.Announce(text)
	duration := 2300 * time.Millisecond
	if failed {
		duration = 5200 * time.Millisecond
	}
	c.cancelToast = window.After(duration, func() { c.toast.Set(toastMessage{}) })
}

func (c *trayController) act(d DriveView, action string) {
	if c.pending.Peek().device != "" {
		c.notify(busy.Error(), true)
		return
	}
	if c.ctx.Err() != nil || !slices.Contains(d.Actions, action) {
		return
	}
	c.pending.Set(trayAction{d.ID, action})
	window := ui.Current()
	go func() {
		result, err := c.d.Act(c.ctx, d.ID, d.Fingerprint, action, "")
		window.Post(func() {
			if c.ctx.Err() != nil {
				return
			}
			c.pending.Set(trayAction{})
			if err != nil {
				c.notify(err.Error(), true)
			} else {
				c.notify(result.Message, false)
			}
			c.refresh()
		})
	}()
}

func (c *trayController) open(tab, device string) {
	if err := c.d.OpenMainWindow(c.ctx, tab, device); err != nil {
		c.notify(err.Error(), true)
	}
}

func (c *trayController) dismiss() {
	if c.confirm != nil {
		c.confirm.Set(false)
		c.confirm = nil
	}
}

func (c *trayController) ask(open *ui.Signal[bool]) {
	wasOpen := open.Peek()
	c.dismiss()
	if !wasOpen {
		c.confirm = open
		open.Set(true)
	}
}

func (c *trayController) render() {
	hide := func() { c.dismiss(); c.d.HidePopover(c.ctx) }
	quit := func() { c.d.QuitApp(c.ctx) }
	ui.Shortcut(0, ui.KeyEscape, hide)
	ui.Shortcut(ui.Cmd, ui.KeyW, hide)
	ui.Shortcut(ui.Cmd, ui.KeyQ, quit)
	ui.Shortcut(ui.Cmd, ui.KeyR, c.refresh)
	for key, tab := range map[ui.Key]string{ui.Key1: "drives", ui.Key2: "preflight", ui.Key3: "system", ui.KeyComma: "settings"} {
		ui.Shortcut(ui.Cmd, key, func() { c.open(tab, "") })
	}
	nativeRoot(func(t *nativeTokens) {
		ui.Row().Style(s.Height(52), s.PaddingX(14), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			nativeLabel("NTFSGo", 14, s.Bold, t.ink, -.28).Style(s.MarginRight(8), s.Y(1))
			ui.DynamicOn(func() string {
				if snap := c.snapshot.Get(); snap != nil {
					if snap.Demo {
						return "演示"
					}
					return fmt.Sprintf("%d 个卷", len(snap.Drives))
				}
				return ""
			}, func(text string) {
				if text != "" {
					nativeBadge(text, t.accent, t.accentSoft)
				}
			})
			ui.Spacer()
			nativeButton(t, "打开工作台", buttonOptions{kind: secondary, small: true, icon: "window"}, func() { c.open("drives", "") })
			nativeButton(t, "设置", buttonOptions{kind: ghost, small: true, iconOnly: true, icon: "settings"}, func() { c.open("settings", "") }).Style(s.MarginLeft(5))
		})
		ui.Box().Style(s.NoShrink(true), s.Height(1), s.Background(t.lineStrong))
		ui.ScrollView().Scrollbars(false).Style(s.Grow(1), s.Height(0), s.Padding(8)).Children(func() {
			ui.Show(func() bool { return c.snapshot.Get() != nil }, func() { c.list(t) }, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() { nativeLoader(t, &loaderMotion{}, "probing", 30) })
			})
		})
		ui.Row().Style(s.Height(51), s.NoShrink(true), s.PaddingX(14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Background(t.fill),
			s.BorderWidth(1, 0, 0), s.BorderColor(t.lineStrong)).Children(func() {
			ui.DynamicOn(func() string { return traySummary(c.snapshot.Get()) }, func(summary string) { nativeLabel(summary, fontDetail, s.Regular, t.ink2, 0) })
			nativeButton(t, "刷新", buttonOptions{kind: ghost, small: true, iconOnly: true, icon: "refresh"}, c.refresh)
			nativeButton(t, "退出", buttonOptions{kind: ghost, small: true, icon: "power"}, quit)
		})
		nativeToast(t, c.toast, 12)
	})
}

func traySummary(snapshot *Snapshot) string {
	if snapshot == nil {
		return ""
	}
	label := map[string]string{"managed": "CLI 已托管", "stale": "CLI 待修复", "conflict": "CLI 入口冲突", "missing": "未安装 CLI"}[snapshot.ShimStatus.State]
	if label == "" {
		label = "CLI 状态未知"
	}
	if snapshot.Config.ConfirmCLIMutations {
		return label + " · 目标核对已开启"
	}
	return label + " · 目标核对已关闭"
}

func (c *trayController) list(t *nativeTokens) {
	ui.DynamicOn(func() string { return c.snapshot.Get().Fault }, func(fault string) {
		if fault != "" {
			ui.Text(fault).Style(s.Padding(12, 16), s.NoShrink(true), s.MarginBottom(2), s.Background(t.cautionBG), s.Radius(rControl), s.TextColor(t.caution), s.LineHeight(1.5))
		}
	})
	ui.For(func() []DriveView { return c.snapshot.Get().Drives }, func(d DriveView) string { return d.ID }, func(d DriveView) {
		ui.Show(func() bool { rows := c.snapshot.Get().Drives; return len(rows) > 0 && rows[0].ID != d.ID }, func() {
			ui.Box().Style(s.NoShrink(true), s.Height(1), s.MarginTop(1), s.MarginX(10), s.Background(t.lineStrong))
		})
		c.row(t, d)
	})
	ui.Show(func() bool { return len(c.snapshot.Get().Drives) == 0 }, func() {
		ui.Column().Style(s.Grow(1), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(14)).Children(func() {
			nativeHardware("off", 164, true)
			ui.Text("等待接入外置磁盘")
			nativeButton(t, "重新扫描", buttonOptions{kind: secondary, small: true, icon: "refresh"}, c.refresh)
		})
	})
}

func driveStatus(t *nativeTokens, d DriveView) (string, s.Color) {
	if op := d.ActiveOp; op != nil && !op.Finished() {
		stage := map[string]string{"probing": "探测设备", "booting_vm": "启动 microVM", "mounting_nfs": "挂载 NFS", "securing": "核验网络隔离", "unmounting": "安全卸载"}[op.Phase]
		if stage == "" {
			stage = "正在处理…"
		}
		return stage, t.accent
	}
	if d.Dirty {
		return "只读 · 脏卷保护", t.caution
	}
	switch d.Access {
	case "rw":
		return "可读写", t.ok
	case "ro":
		if d.Managed {
			return "只读", t.caution
		}
		return "系统只读", t.caution
	case "off":
		return "未挂载", t.ink2
	case "locked":
		return "待解锁", t.caution
	default:
		return "状态未核实", t.ink2
	}
}

func (c *trayController) row(t *nativeTokens, d DriveView) {
	title := d.Name
	if title == "" {
		title = d.ID
	}
	status, ink := driveStatus(t, d)
	op := d.ActiveOp
	live := op != nil && !op.Finished()
	row := ui.Column().Style(s.MinHeight(90), s.NoShrink(true), s.Padding(10), s.Gap(8), s.Radius(rControl), s.Justify(s.Center), t.motion(140, easeOut), s.Hover(s.Background(t.fill))).
		Focusable().Role(ui.RoleGroup).Label(title).Description(d.Format + " · " + status + "，在工作台中查看").OnClick(func() { c.open("drives", d.ID) })
	if live {
		row.Style(s.Background(t.accentSoft))
	}
	row.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
			if live {
				nativeLoader(t, c.motions[op.OpID], op.Phase, 30)
			} else {
				nativeDriveIcon(d.Access, 28)
			}
			// The 39 pt copy block and 16 pt meter keep the disk and button
			// rims on pixel boundaries at 2x, as WebKit snaps the SVG slot.
			ui.Column().Style(s.Grow(1), s.Width(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Height(19), s.Gap(6)).Children(func() {
					nativeDot(ink)
					nativeLabel(title, fontBody, s.Bold, t.ink, 0).TooltipTruncated()
				})
				ui.Row().Style(s.Align(s.Center), s.Height(18)).Children(func() {
					nativeLabel(d.Format+" · "+status, fontDetail, s.Regular, t.ink2, 0)
				})
			})
			if live {
				source := "工作台"
				if op.Source == "cli" {
					source = "CLI"
				}
				nativeBadge(source, t.accent, t.accentSoft)
			} else {
				c.actions(t, d, row)
			}
		})
		nativeCapacityBar(t, d, true)
	})
}

func (c *trayController) actions(t *nativeTokens, d DriveView, row ui.Element) {
	can := func(action string) bool { return slices.Contains(d.Actions, action) }
	working := func(verb string) func() bool {
		return func() bool { return c.pending.Get() == (trayAction{d.ID, verb}) }
	}
	if can("reveal") {
		ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			nativeButton(t, "在访达中打开", buttonOptions{kind: secondary, small: true, iconOnly: true, icon: "folder", busy: working("reveal")}, func() { c.act(d, "reveal") })
			open := ui.NewSignal(false)
			eject := nativeButton(t, "安全卸载", buttonOptions{kind: secondary, small: true, icon: "eject", disabled: !d.Managed || !can("unmount"), busy: working("unmount")}, func() { c.ask(open) })
			nativeConfirm(t, eject, open, "安全卸载 "+d.ID+"？", "请先关闭正在使用此卷的文件。", "确认卸载", func() { c.act(d, "unmount") })
		})
	} else if d.Format == "BitLocker" {
		nativeButton(t, "前往解锁", buttonOptions{kind: secondary, small: true, icon: "lock"}, func() { c.open("drives", d.ID) })
	} else {
		nativeButton(t, "只读挂载", buttonOptions{kind: secondary, small: true, icon: "lock", disabled: !can("mountReadOnly"), busy: func() bool {
			op := c.pending.Get()
			return op.device == d.ID && (op.verb == "mountReadOnly" || op.verb == "mount")
		}}, func() { c.act(d, "mountReadOnly") })
	}
	// Keep the tray's one-click mount read-only. Offer write access only
	// through an explicit choice and the same warning as the workbench.
	if !d.Protected && d.Format != "BitLocker" && can("mount") {
		open := ui.NewSignal(false)
		row.ContextMenu(func(m *ui.Menu) {
			m.Item("读写挂载…").OnClick(func() { c.ask(open) })
		})
		risk := "请先关闭正在使用此卷的文件。"
		if d.Access == "ro" {
			risk = "若 Windows 尚未完全关机，写入可能导致数据丢失。脏卷仍可能保持只读。"
		}
		nativeConfirm(t, row, open, "读写挂载 "+d.ID+"？", risk, "确认读写挂载", func() { c.act(d, "mount") })
	}
}
