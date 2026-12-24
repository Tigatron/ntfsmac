//go:build darwin && arm64

package desktop

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func driveTitle(v DriveView) string {
	if v.Name != "" {
		return v.Name
	}
	return v.ID
}

func cautionStrip(t *nativeTokens, text string) ui.Element {
	return ui.Row().Role(ui.RoleAlert).Style(s.Align(s.Center), s.Gap(9), s.NoShrink(true), s.Padding(12, 16), s.Background(t.cautionBG), s.Radius(rCard)).Children(func() {
		nativeIcon("warning", 15, t.caution)
		ui.Text(text).Style(s.FontSize(12), s.TextColor(t.caution), s.LineHeight(1.5))
	})
}

func footnote(t *nativeTokens, text string) {
	ui.Row().Style(s.MinHeight(17.25), s.NoShrink(true), s.Align(s.Center), s.Gap(7)).Children(func() {
		nativeIcon("info", 15, t.ink3)
		nativeLabel(text, fontDetail, s.Regular, t.ink2, 0).Style(s.Grow(1), s.Y(-.5)).TooltipTruncated()
	})
}

func fact(t *nativeTokens, label, value string) {
	if value == "" {
		value = "未知"
	}
	ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(3), s.Align(s.Start)).Children(func() {
		ui.Row().Style(s.Height(16.5), s.Align(s.Center)).Children(func() { nativeLabel(label, 11, s.Medium, t.ink3, 0) })
		ui.Row().Style(s.Height(18.75), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			label := nativeLabel(value, 12.5, s.Medium, t.ink, -.016).Style(s.Grow(1)).TooltipTruncated().Selectable()
			if isASCII(value) {
				label.Style(s.Y(.5))
			}
		})
	})
}

func (c *mainController) demo(on bool) {
	c.run("demo", func() (ActionResult, error) { c.d.SetDemo(c.ctx, on); return ActionResult{}, nil })
}

func (c *mainController) empty(t *nativeTokens, snap Snapshot, narrow bool) {
	width, lift := float32(214), 58
	if narrow {
		width, lift = 164, 18
	}
	ui.Column().Style(s.Grow(1), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.PaddingBottom(lift)).Children(func() {
		nativeHardware("off", width, true)
		nativeLabel("接入 NTFS 或 ext4 外置磁盘", 20, s.Semibold, t.ink, -.3).Style(s.MarginTop(14))
		ui.Text("接入后会自动识别分区、显示可用空间，并同步终端发起的挂载操作。").Style(s.MaxWidth(340), s.LineHeight(1.55), s.TextColor(t.ink2), s.TextAlign(s.Center), s.MarginTop(6))
		ui.Row().Style(s.Gap(10), s.MarginTop(20)).Children(func() {
			nativeButton(t, "重新扫描外置盘", buttonOptions{kind: primary, icon: "refresh"}, c.rescan)
			nativeButton(t, "加载示例磁盘", buttonOptions{kind: secondary, icon: "drive", busy: c.working("demo")}, func() { c.demo(true) })
		})
	})
	ui.Row().Style(s.PaddingTop(14), s.BorderWidth(1, 0, 0), s.BorderColor(t.line), s.NoShrink(true), s.Gap(12), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		runtime, helper := "未部署运行时", "助手不可用"
		if snap.Diagnose.RuntimeExists {
			runtime = "运行时就绪"
		}
		if snap.Diagnose.Helper == "available" {
			helper = "助手可用"
		}
		nativeLabel(runtime+" · "+helper+" · "+shimLabel(&snap), 12, s.Regular, t.ink2, 0).TooltipTruncated()
		textButton(t, "查看诊断", "", func() { c.navigate("system", "") })
	})
}

func (c *mainController) drives(t *nativeTokens, narrow, short bool) {
	state := c.pageSnapshot(false)
	ui.Dynamic(func() {
		snap, id := state.Get(), c.selected.Get()
		d := driveByID(&snap, id)
		if d == nil {
			if c.target != "" {
				cautionStrip(t, "未找到目标磁盘 "+c.target+"，请检查连接并重新扫描。")
			} else {
				c.empty(t, snap, narrow)
			}
			return
		}
		gap := 20
		if short {
			gap = 12
		}
		ui.Column().Style(s.NoShrink(true), s.Grow(1), s.Gap(gap), s.PaddingBottom(func() float32 {
			if c.notice.Get() != nil {
				return 86
			}
			return 0
		})).Children(func() {
			if d.Managed && d.Access == "ro" && d.Format == "NTFS" {
				warning := "当前为只读。如果此前请求了读写，请先在 Windows 中完全关机并检查卷状态。"
				if d.Dirty {
					warning = "示例卷存在 Windows 脏标记，已只读保护。请先在 Windows 中完全关机。"
				}
				cautionStrip(t, warning)
			}
			sec := snap.Security[id]
			c.hero(t, *d, sec != nil && sec.Overall == "enforced", narrow, short)
			nativeCapacityBar(t, *d, false)
			policy := "未知"
			if !d.Managed {
				policy = "未托管"
			} else if sec != nil {
				policy = statusLabel(sec.PFPolicy)
			}
			c.facts(t, *d, policy, short)
			ui.Spacer()
			text := "挂载需要系统授权。请核对设备和访问模式。"
			switch {
			case d.Managed:
				text = "关闭主窗口后，仍可从菜单栏打开或安全卸载受管卷。"
				if d.Format == "BitLocker" {
					text = "请在工作台中打开或安全卸载 BitLocker 卷。"
				}
			case d.Protected:
				text = "介质已写保护，仅允许只读访问。"
			case d.Access == "ro":
				text = "选择挂载模式后，由 NTFSGo 接管此卷。只有受管卷才能在这里安全卸载。"
			case len(d.Actions) == 0:
				text = "无法核实目标或挂载状态，请检查连接后重新扫描。"
			}
			footnote(t, text)
		})
	})
}

func (c *mainController) hero(t *nativeTokens, d DriveView, protected, narrow, short bool) {
	width, gap, font, space, buttonGap := float32(172), 24, float32(23), 12, 16
	if narrow || short {
		width = 120
	}
	if narrow {
		gap, font, space, buttonGap = 12, 20, 7, 9
	}
	status, ink := driveStatus(t, d)
	bg := t.fillStrong
	switch ink {
	case t.ok:
		bg = t.okBG
	case t.caution:
		bg = t.cautionBG
	case t.accent:
		bg = t.accentSoft
	}
	ui.Row().Style(s.Align(s.Center), s.Gap(gap), s.NoShrink(true)).Children(func() {
		if op := d.ActiveOp; op != nil && !op.Finished() {
			ui.Row().Style(s.Width(width), s.Height(width*155/227), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() { nativeLoader(t, c.motions[op.OpID], op.Phase, 64) })
		} else {
			nativeHardware(d.Access, width, false)
		}
		ui.Column().Style(s.Width(0), s.Grow(1)).Children(func() {
			ui.Row().Style(s.Height(font*1.25), s.Gap(12), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				nativeLabel(driveTitle(d), font, s.Semibold, t.ink, .015*font).TooltipTruncated().Selectable().Style(s.Grow(1), s.X(.5), s.Y(-.5))
				ui.Row().Style(s.Height(24), s.PaddingX(9), s.NoShrink(true), s.Gap(6), s.Align(s.Center), s.Background(bg), s.Radius(12), s.Y(5)).Children(func() { nativeDot(ink); nativeLabel(status, 12, s.Semibold, ink, 0) })
			})
			ui.Row().Style(s.MarginTop(9), s.MinHeight(18), s.Y(2.5), s.Align(s.Center), s.GapX(space), s.GapY(4), s.Wrap(true)).Children(func() {
				transport := d.Transport
				if transport == "" {
					transport = "未知接口"
				}
				for _, text := range []string{d.Format, "·", transport} {
					nativeLabel(text, 12, s.Regular, t.ink2, 0)
				}
				label, icon, ink, weight := "尚未托管", "info", t.ink2, s.Regular
				switch {
				case d.Managed && protected:
					label, icon, ink, weight = "网络隔离与 PF 已启用", "shield", t.ok, s.Medium
				case d.Managed:
					label = "网络隔离尚未核实"
				case d.Access == "ro":
					label = "macOS 原生只读"
				}
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() { nativeIcon(icon, 13, ink); nativeLabel(label, 12, weight, ink, 0) })
			})
			ui.Row().Style(s.MarginTop(buttonGap), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() { c.driveActions(t, d) })
		})
	})
}

func (c *mainController) facts(t *nativeTokens, d DriveView, policy string, short bool) {
	pad, x, gap := 14, 16, 12
	if short {
		pad, x, gap = 10, 12, 10
	}
	nativeCard(t, func() {
		ui.Row().Style(s.Gap(14)).Children(func() {
			fact(t, "设备节点", d.ID)
			fact(t, "物理介质", d.Model)
			fact(t, "PF 隔离策略", policy)
		})
		if d.MountPoint != "" {
			ui.Row().Style(s.PaddingTop(10), s.BorderWidth(1, 0, 0), s.BorderColor(t.line), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Width(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Height(16.5), s.Align(s.Center)).Children(func() { nativeLabel("挂载位置", 11, s.Medium, t.ink3, 0) })
					ui.Row().Style(s.Height(18), s.Align(s.Center)).Children(func() {
						monoLabel(d.MountPoint, 12, s.Regular, t.ink).Style(s.Grow(1), s.Y(-.5)).TooltipTruncated().Selectable()
					})
				})
				nativeButton(t, "复制路径", buttonOptions{kind: secondary, icon: "copy", small: true, disabled: !slices.Contains(d.Actions, "copy"), busy: c.working("copy")}, func() { c.act(d, "copy", "") })
			})
		}
	}).Style(s.Padding(float32(pad), float32(x)), s.Gap(gap))
}

func (c *mainController) act(d DriveView, verb, key string) {
	if !slices.Contains(d.Actions, verb) {
		return
	}
	c.perform(verb, func() func() {
		defer func() { key = "" }()
		var path string
		result, err := c.d.act(c.ctx, d.ID, d.Fingerprint, verb, key, &path)
		if path != "" {
			return func() { c.copy(path) }
		}
		return func() { c.notifyResult(result.Message, err) }
	})
}

func (c *mainController) driveActions(t *nativeTokens, d DriveView) {
	if op := d.ActiveOp; op != nil && !op.Finished() {
		nativeLoader(t, c.motions[op.OpID], op.Phase, 28)
		nativeLabel(opSource(op.Source)+" · "+phaseLabel(op.Phase)+"…", 13, s.Regular, t.ink, 0)
		return
	}
	can := func(verb string) bool { return slices.Contains(d.Actions, verb) }
	reveal := func(iconOnly bool) {
		kind := primary
		if iconOnly {
			kind = tertiary
		}
		nativeButton(t, "在访达中打开", buttonOptions{kind: kind, icon: "folder", iconOnly: iconOnly, disabled: !can("reveal"), busy: c.working("reveal")}, func() { c.act(d, "reveal", "") })
	}
	mount := func(label, icon, verb string, kind buttonKind) ui.Element {
		open := ui.NewSignal(false)
		button := nativeButton(t, label, buttonOptions{kind: kind, icon: icon, disabled: !can(verb), busy: c.working(verb)}, func() {
			if verb == "mountReadOnly" && !d.Managed {
				c.mount(d, verb)
			} else {
				c.toggle(open)
			}
		})
		c.confirmMount(t, button, open, d, verb)
		return button
	}
	switch {
	case d.Managed:
		reveal(false)
		nativeButton(t, "安全卸载", buttonOptions{kind: secondary, icon: "eject", disabled: !can("unmount"), busy: c.working("unmount")}, func() { c.act(d, "unmount", "") })
		c.more(t, d)
		if d.Dirty && can("remountReadWrite") {
			mount("尝试读写重挂…", "", "remountReadWrite", secondary).Style(s.BorderColor(t.cautionLine), s.TextColor(t.caution))
		}
	case d.Access == "rw" || d.Access == "ro" && d.Format != "NTFS":
		reveal(false)
		c.more(t, d)
	default:
		mount("只读挂载", "lock", "mountReadOnly", primary)
		mount("读写挂载…", "drive", "mount", secondary)
		if can("reveal") {
			reveal(true)
		} else {
			c.more(t, d)
		}
	}
}
