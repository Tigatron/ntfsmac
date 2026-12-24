//go:build darwin && arm64

package desktop

import (
	"slices"

	"github.com/Tigatron/ntfsgo/internal/identity"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mainDialog struct {
	title, description, accept string
	drive                      DriveView
	action, conflict           string
	key                        *ui.Signal[string]
}

func (c *mainController) showDialog(sheet mainDialog) {
	if c.hidden || c.disposed || c.dialog.Peek() {
		return
	}
	c.dismiss()
	c.sheet = sheet
	c.dialog.Set(true)
}

func (c *mainController) clearDialog() {
	if key := c.sheet.key; key != nil {
		key.Set("")
	}
	c.sheet = mainDialog{}
}

func (c *mainController) closeDialog() {
	c.clearDialog()
	c.dialog.Set(false)
}

func (c *mainController) confirmDialog() {
	if !c.dialog.Peek() {
		return
	}
	sheet := c.sheet
	if sheet.key != nil && sheet.key.Peek() == "" {
		return
	}
	var key string
	if sheet.key != nil {
		key = sheet.key.Peek()
	}
	c.closeDialog()
	switch {
	case sheet.key != nil:
		c.act(sheet.drive, sheet.action, key)
	case sheet.conflict != "":
		c.shim(true, true)
	default:
		c.run("uninstall", func() (ActionResult, error) { return c.d.UninstallAll(c.ctx) })
	}
}

func (c *mainController) mount(d DriveView, verb string) {
	if d.Format != "BitLocker" {
		c.act(d, verb, "")
		return
	}
	c.showDialog(mainDialog{title: "解锁 BitLocker 卷", description: driveTitle(d) + " · " + d.ID, accept: mountLabel(verb), drive: d, action: verb, key: ui.NewSignal("")})
}

func mountLabel(verb string) string {
	if verb == "mount" || verb == "remountReadWrite" {
		return "确认读写挂载"
	}
	return "确认只读挂载"
}

func (c *mainController) confirmMount(t *nativeTokens, anchor ui.Element, open *ui.Signal[bool], d DriveView, verb string) {
	accept := mountLabel(verb)
	risk := "请先关闭正在使用此卷的文件。"
	if d.Access == "ro" && accept == "确认读写挂载" {
		risk = "若 Windows 尚未完全关机，写入可能导致数据丢失。脏卷仍可能保持只读。"
	}
	if d.Managed {
		risk += "将先卸载，再单独授权挂载。"
	}
	nativeConfirm(t, anchor, open, accept[len("确认"):]+" "+d.ID+"？", risk, accept, func() { c.mount(d, verb) })
}

func (c *mainController) more(t *nativeTokens, d DriveView) {
	open := ui.NewSignal(false)
	anchor := nativeButton(t, "更多磁盘操作", buttonOptions{kind: tertiary, icon: "more", iconOnly: true}, func() { c.toggle(open) }).Expanded(open)
	read, write := ui.NewSignal(false), ui.NewSignal(false)
	c.confirmMount(t, anchor, read, d, "remountReadOnly")
	c.confirmMount(t, anchor, write, d, "remountReadWrite")
	ui.Popover(anchor, open, func(panel ui.Element) {
		panel.Style(s.Width(196), s.Padding(5), s.Gap(2), s.Radius(rCard), s.BorderWidth(0), s.Background(t.popBG), t.floatShadow)
		first := true
		item := func(title, icon string, click func()) {
			b := ui.ButtonBase().Label(title).OnClick(func() { c.dismiss(); click() }).Style(s.Height(30), s.PaddingX(9), s.Justify(s.Start), s.Gap(8), s.Radius(7), s.Hover(s.Background(t.hover)))
			if first {
				b.AutoFocus()
				first = false
			}
			b.Children(func() { nativeIcon(icon, 15, t.ink); nativeLabel(title, 12.5, s.Regular, t.ink, 0) })
		}
		if slices.Contains(d.Actions, "remountReadOnly") {
			item("切换为只读挂载…", "lock", func() { c.toggle(read) })
		}
		if slices.Contains(d.Actions, "remountReadWrite") {
			item("尝试读写重挂…", "drive", func() { c.toggle(write) })
		}
		if slices.Contains(d.Actions, "reveal") {
			item("在访达中打开", "folder", func() { c.act(d, "reveal", "") })
		}
		item("文件名预检", "file", func() { c.navigate("preflight", "") })
		if d.Managed {
			item("复制 CLI 卸载命令", "terminal", func() { c.copy("ntfsgo unmount " + d.ID + " --json") })
		}
	}, ui.Placement{Align: s.End, Offset: 8, EdgeMargin: 10})
}

func (c *mainController) shim(install, backup bool) {
	c.perform("shim", func() func() {
		call := c.d.UninstallCLIShim
		if install {
			call = c.d.InstallCLIShim
		}
		result, err := call(c.ctx, backup)
		return func() { c.shimResult(install, backup, result, err) }
	})
}

func (c *mainController) shimResult(install, backup bool, result ShimActionResult, err error) {
	switch {
	case err != nil:
		c.notify(err.Error(), true)
	case install && !backup && result.Code == "ERR_SHIM_CONFLICT":
		kind := map[string]string{"foreign_file": "外部文件", "symlink": "外部符号链接"}[result.ConflictType]
		if kind == "" {
			c.notify("此类型无法接管，请先核对命令行入口。", true)
			return
		}
		c.showDialog(mainDialog{title: "检测到已有命令行入口，确认备份并接管？", description: "助手会先归档原有入口，再安装指向当前应用的 ntfsgo 命令。", conflict: kind, accept: "备份并接管 CLI"})
	case result.Code != "OK":
		c.notify("接管未完成，请重新核对入口。", true)
	default:
		c.notify(result.Message, false)
	}
}

func (c *mainController) removeCLI(t *nativeTokens) {
	open, restore := ui.NewSignal(false), ui.NewSignal(false)
	anchor := nativeButton(t, "仅卸载 CLI", buttonOptions{kind: secondary, small: true}, func() { restore.Set(false); c.toggle(open) })
	nativeConfirm(t, anchor, open, "仅移除托管 CLI 入口？", "助手将核验 "+identity.CLIShimPath+" 的托管标记。应用和共享运行时会保留。", "确认卸载 CLI", func() { c.shim(false, restore.Peek()) }, func() { ui.Checkbox(restore, "恢复最近一次备份（如有）").Style(s.FontSize(12)) })
}

func (c *mainController) modal(t *nativeTokens) {
	ui.DialogBase(c.dialog, func(backdrop, panel ui.Element) {
		// A modal suspends shortcuts registered outside it, including Cmd+W.
		c.windowShortcuts()
		sheet := c.sheet
		backdrop.Style(s.Background(s.RGBA(10, 14, 24, .28)))
		panel.Label(sheet.title).Style(s.Width(468), s.Radius(rWindow), s.Overflow(s.Clip), s.Background(t.card), s.TextColor(t.ink), s.FontSize(13), t.floatShadow)
		icon := "warning"
		if sheet.key != nil {
			icon = "lock"
		}
		ui.Row().Style(s.Padding(18, 20, 14), s.Align(s.Start), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Size(36), s.NoShrink(true), s.Radius(10), s.Justify(s.Center), s.Align(s.Center), s.Background(t.cautionBG)).Children(func() { nativeIcon(icon, 20, t.caution) })
			ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Height(20), s.Align(s.Center)).Children(func() { nativeLabel(sheet.title, 15.5, s.Semibold, t.ink, -.2325) })
				if sheet.key == nil && sheet.conflict == "" {
					ui.Text(sheet.description).Style(s.FontSize(12), s.TextColor(t.ink2), s.LineHeight(1.5))
				} else {
					ui.Row().Style(s.Height(18), s.Align(s.Center)).Children(func() {
						if sheet.key != nil {
							nativeLabel(driveTitle(sheet.drive), 12, s.Regular, t.ink2, 0).TooltipTruncated()
							nativeLabel(" · "+sheet.drive.ID, 12, s.Regular, t.ink2, 0).Style(s.NoShrink(true))
						} else {
							nativeLabel(sheet.description, 12, s.Regular, t.ink2, 0)
						}
					})
				}
			})
		})
		ui.Column().Style(s.Padding(0, 20, 16), s.Gap(12)).Children(func() {
			switch {
			case sheet.key != nil:
				ui.Row().Style(s.Height(19.5), s.Align(s.Center)).Children(func() {
					nativeLabel("凭据仅用于本次挂载，不会保存在设置或操作记录中。", 13, s.Regular, t.ink, 0)
				})
				const hint = "BitLocker 密码或恢复密钥"
				input := ui.TextInput(sheet.key).Password(true).InputMethod(false).Placeholder(hint).OnSubmit(c.confirmDialog)
				input.Label(hint).AutoFocus().Style(s.Height(37.5), s.Padding(8, 10), s.Radius(rControl), s.Background(t.fill), s.PlaceholderColor(t.ink3), s.BorderColor(t.lineStrong), s.Focused(s.BorderColor(t.lineStrong)))
			case sheet.conflict != "":
				ui.Row().Style(s.Gap(14)).Children(func() { fact(t, "冲突路径", identity.CLIShimPath); fact(t, "检测类型", sheet.conflict) })
				ui.Row().Children(func() { fact(t, "备份位置", identity.CLIBackupDir+"/") })
				ui.Row().Style(s.Height(34.5), s.PaddingX(12), s.Gap(8), s.Align(s.Center), s.Radius(rControl), s.Background(t.accentSoft)).Children(func() {
					nativeIcon("info", 15, t.accent)
					nativeLabel("仅卸载 CLI 时，可选择恢复最近备份。", fontDetail, s.Regular, t.accent, 0)
				})
			default:
				nativeLabel("完成后可将 NTFSGo.app 移至废纸篓。", 13, s.Regular, t.ink, 0)
			}
		})
		ui.Row().Style(s.Height(59), s.PaddingX(20), s.Background(t.fill), s.BorderWidth(1, 0, 0), s.BorderColor(t.lineStrong), s.Align(s.Center), s.Gap(5)).Children(func() {
			nativeIcon("shield", 15, t.ink3)
			nativeLabel("需系统授权", fontDetail, s.Regular, t.ink3, 0)
			ui.Spacer()
			cancel := nativeButton(t, "取消", buttonOptions{kind: secondary}, c.closeDialog)
			if sheet.key == nil {
				cancel.AutoFocus()
			}
			nativeButton(t, sheet.accept, buttonOptions{kind: primary}, c.confirmDialog).Style(s.MarginLeft(3))
		})
	})
}
