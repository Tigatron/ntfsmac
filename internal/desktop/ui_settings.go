//go:build darwin && arm64

package desktop

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func textButton(t *nativeTokens, label, icon string, click func()) ui.Element {
	return ui.ButtonBase().Label(label).OnClick(click).Style(s.NoShrink(true), s.Align(s.Center), s.Height(24), s.Gap(4), s.Radius(4), s.TextColor(t.ink2), s.Hover(s.TextColor(t.ink))).Children(func() {
		if icon != "" {
			nativeIcon(icon, 15, s.Color{})
		}
		ui.Text(label).Style(labelStyle(12, s.Medium))
	})
}

func statusLabel(value string) string {
	switch value {
	case "available":
		return "可用"
	case "unavailable":
		return "不可用"
	case "granted":
		return "已授权"
	case "denied":
		return "未授权"
	case "enforced":
		return "已启用"
	case "notEnforced":
		return "未启用"
	case "notRequired":
		return "无需启用"
	}
	return "未知"
}

func settingRow(t *nativeTokens, title, detail string, control func()) {
	ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(12), s.PaddingY(10)).Children(func() {
		ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(2)).Children(func() {
			line := func(text string, height, size float32, weight s.Weight, ink s.Color) {
				ui.Row().Style(s.Height(height), s.Align(s.Center)).Children(func() {
					var tracking float32
					if weight == s.Medium && isASCII(text) {
						tracking = -.016
					}
					label := nativeLabel(text, size, weight, ink, tracking).Style(s.Grow(1)).TooltipTruncated()
					if isASCII(text) {
						label.Style(s.Y(.5))
					}
				})
			}
			line(title, 19.5, fontBody, s.Medium, t.ink)
			line(detail, 16.1, fontDetail, s.Regular, t.ink2)
		})
		if control != nil {
			control()
		}
	})
}

func divider(t *nativeTokens) {
	ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(t.lineStrong))
}

func section(t *nativeTokens, narrow bool, icon, title string, control, body func()) {
	pad := 16
	if narrow {
		pad = 12
	}
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		ui.Row().Style(s.MinHeight(18.75), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(8), s.PaddingRight(2), s.When(control == nil || icon == "folder" || icon == "shield", s.Y(2))).Children(func() {
			nativeSectionHeader(t, icon, title)
			if control != nil {
				control()
			}
		})
		nativeCard(t, body).Style(s.PaddingX(pad))
	})
}

func (c *mainController) system(t *nativeTokens, narrow bool) {
	state := c.pageSnapshot(false)
	status := func(value string) func() {
		return func() {
			ink := t.caution
			if value == "available" || value == "granted" || value == "enforced" {
				ink = t.ok
			}
			quietStatus(t, statusLabel(value), ink)
		}
	}
	ui.Dynamic(func() {
		snap := state.Get()
		h := snap.Diagnose
		ui.Column().Style(s.NoShrink(true), s.Gap(16)).Children(func() {
			section(t, narrow, "pulse", "NTFSGo "+snap.Version, func() {
				nativeButton(t, "复制脱敏摘要", buttonOptions{kind: secondary, small: true, icon: "copy", busy: c.working("report")}, func() {
					c.perform("report", func() func() {
						report := c.d.InspectReport(c.ctx)
						return func() { c.copy(report) }
					})
				})
			}, func() {
				settingRow(t, "同包 XPC 桥接", "ntfsgo-xpc", status(h.Bridge))
				divider(t)
				settingRow(t, "特权助手", identity.HelperLabel, status(h.Helper))
				divider(t)
				runtime := "尚未部署"
				if h.RuntimeExists {
					runtime = "已找到运行时目录"
				}
				settingRow(t, "共享运行时", runtime, func() {
					nativeButton(t, "安装或修复助手…", buttonOptions{kind: primary, small: true, busy: c.working("setup")}, func() { c.run("setup", func() (ActionResult, error) { return c.d.SetupHelper(c.ctx) }) })
				})
				divider(t)
				settingRow(t, "完全磁盘访问权限", statusLabel(h.FDA), func() {
					nativeButton(t, "打开系统设置", buttonOptions{kind: secondary, small: true, icon: "window", disabled: snap.Demo}, func() {
						c.run("fda", func() (ActionResult, error) { return ActionResult{}, c.d.OpenSystemSettingsFDA(c.ctx) })
					})
				})
				divider(t)
				cli := shimLabel(&snap)
				if path := snap.ShimStatus.ShadowedBy; path != "" {
					cli = "PATH 优先命中 " + path
				}
				settingRow(t, "命令行入口", cli, func() { textButton(t, "管理 CLI", "", func() { c.navigate("settings", "") }) })
				divider(t)
				settingRow(t, "网络卷 .DS_Store 抑制", "可在「设置」的「桌面防干扰」中更改。", func() {
					if snap.DSStoreNetworkDisabled {
						quietStatus(t, "已开启", t.ok)
					} else {
						quietStatus(t, "未开启", t.ink2)
					}
				})
			})
			section(t, narrow, "shield", "挂载会话安全状态", nil, func() {
				anyManaged := false
				for _, d := range snap.Drives {
					if !d.Managed {
						continue
					}
					if anyManaged {
						divider(t)
					}
					anyManaged = true
					sec := snap.Security[d.ID]
					if sec == nil {
						sec = &xpc.SecuritySessionStatus{}
					}
					line := "专用链路 " + statusLabel(sec.PrivateLink) + " · VPN 路由 " + statusLabel(sec.VPNRoute) + " · PF " + statusLabel(sec.PFPolicy)
					settingRow(t, d.ID, line, status(sec.Overall))
				}
				if !anyManaged {
					settingRow(t, "暂无受管卷", "挂载后显示独立助手核验的网络隔离状态。", nil)
				}
			})
			active := 0
			section(t, narrow, "terminal", "近期操作", nil, func() {
				if len(snap.Ops) == 0 {
					settingRow(t, "当前没有进行中的操作", "这里只显示近期进度，历史记录可在设置中查看。", nil)
				}
				for i, op := range snap.Ops {
					if i > 0 {
						divider(t)
					}
					if !op.Finished() {
						active++
					}
					settingRow(t, op.Device+" · "+strings.ToUpper(op.Source), strings.TrimSpace(op.Action+" "+op.Mode), func() {
						ink, bg := t.accent, t.accentSoft
						if op.Phase == "failed" {
							ink, bg = t.danger, t.dangerBG
						}
						nativeBadge(phaseLabel(op.Phase), ink, bg)
					})
				}
			})
			footnote(t, fmt.Sprintf("%d 项进行中 · 摘要不含卷名、UUID、路径或凭据。", active))
		})
	})
}

func (c *mainController) saveSetting(key, value string, commit, rollback func()) {
	c.perform("settings", func() func() {
		msg := "设置已即时生效"
		stores := key == "ds_store_network_disabled"
		var cfg config.Config
		var err error
		if stores {
			var result ActionResult
			result, err = c.d.SetDSStoreNetworkDisabled(c.ctx, value == "true")
			msg = result.Message
		} else {
			cfg, err = c.d.UpdateConfig(c.ctx, key, value)
			if c.d.isDemo() {
				msg = "已更新示例设置"
			}
		}
		return func() {
			if err != nil {
				rollback()
				c.notify(err.Error(), true)
				return
			}
			// Both rebuilt and still-mounted controls need the saved value before the next scan.
			if stores {
				c.commitDSStore(value == "true")
			} else {
				c.commitConfig(cfg)
			}
			commit()
			c.notify(msg, false)
		}
	})
}

func (c *mainController) settings(t *nativeTokens, narrow bool) {
	state := c.pageSnapshot(true)
	busy := func() bool { return c.pending.Get() != "" }
	toggle := func(key, label, help string, committed bool) {
		on := ui.NewSignal(committed)
		nativeSwitchRow(t, label, help, on).Disabled(busy).OnChange(func() {
			next := on.Peek()
			c.saveSetting(key, strconv.FormatBool(next), func() { committed = next }, func() { on.Set(committed) })
		})
	}
	ui.Dynamic(func() {
		snap := state.Get()
		cfg, shim := snap.Config, snap.ShimStatus
		owned := shim.State == "managed" || shim.State == "stale"
		ui.Column().Style(s.NoShrink(true), s.Gap(16)).Children(func() {
			section(t, narrow, "terminal", "命令行工具（CLI）", func() {
				ink, bg := t.caution, t.cautionBG
				if shim.State == "managed" {
					ink, bg = t.ok, t.okBG
				}
				monoBadge(shimLabel(&snap), ink, bg)
			}, func() {
				target := shim.Target
				if target == "" {
					target = "安装后，终端和工作台使用同一份 NTFSGo。"
				}
				settingRow(t, identity.CLIShimPath, target, func() {
					group := ui.Row()
					if narrow && owned {
						group.Style(s.Direction(s.Vertical), s.Align(s.End))
					}
					group.Style(s.NoShrink(true), s.Gap(8)).Children(func() {
						label := "安装 CLI…"
						if owned {
							label = "修复 / 重装"
						}
						nativeButton(t, label, buttonOptions{kind: primary, small: true, busy: c.working("shim")}, func() { c.shim(true, false) })
						if owned {
							c.removeCLI(t)
						}
					})
				})
				if shim.ShadowedBy != "" {
					divider(t)
					settingRow(t, "PATH 中存在更早的同名命令", shim.ShadowedBy, nil)
				}
				divider(t)
				settingRow(t, "支持 --json、--jsonl 和 --dry-run", "适用于终端和本地 Agent。", func() { textButton(t, "复制调用示例", "copy", func() { c.copy("ntfsgo list --json") }) })
			})
			section(t, narrow, "folder", "桌面防干扰", nil, func() {
				toggle("auto_open_finder", "挂载后自动在访达中打开", "从工作台或菜单栏挂载成功后，打开该卷。", cfg.AutoOpenFinder)
				divider(t)
				toggle("ds_store_network_disabled", "禁止访达在网络卷写入 .DS_Store", "影响当前用户的所有网络卷。重启访达或重新登录后生效。", snap.DSStoreNetworkDisabled)
			})
			section(t, narrow, "shield", "Agent 与 CLI 安全策略", func() { nativeLabel("每次变更均需单独授权", fontDetail, s.Regular, t.ink3, 0) }, func() {
				toggle("allow_cli_mutations", "允许 CLI / Agent 发起挂载与卸载", "关闭后仍能执行只读查询和文件名预检。", cfg.AllowCLIMutations)
				divider(t)
				toggle("confirm_cli_mutations", "CLI 变更前显示目标核对框", "在系统授权前确认卷名、设备和访问模式。", cfg.ConfirmCLIMutations)
				divider(t)
				toggle("cli_default_read_only", "CLI 默认只读挂载", "显式使用 --read-write 时才请求写入权限。", cfg.CLIDefaultReadOnly)
				divider(t)
				toggle("preserve_private_relay", "保留 iCloud 专用代理", "挂载期间保持专用代理设置。", cfg.PreservePrivateRelay)
			})
			section(t, narrow, "settings", "共享环境与脱敏审计", func() {
				nativeSegmented(t, "环境与审计", []string{"运行环境与卸载", fmt.Sprintf("近期脱敏审计 (%d)", len(snap.Audit))}, c.panel).Style(s.Width(252))
			}, func() {
				ui.Column().Style(s.MinHeight(138)).Children(func() {
					ui.DynamicOn(c.panel.Get, func(which int) {
						if which != 0 {
							auditRows(t, snap.Audit)
							return
						}
						settingRow(t, "默认 NTFS 驱动", "下次挂载生效。ext 卷由系统自动选择对应驱动。", func() {
							committed := 0
							if cfg.DefaultFSDriver == "ntfs3" {
								committed = 1
							}
							driver := ui.NewSignal(committed)
							nativeSegmented(t, "默认 NTFS 驱动", []string{"ntfs-3g 推荐", "ntfs3"}, driver).Style(s.Width(196)).Disabled(busy).OnChange(func() {
								next := driver.Peek()
								value := []string{"ntfs-3g", "ntfs3"}[next]
								c.saveSetting("default_fs_driver", value, func() { committed = next }, func() { driver.Set(committed) })
							})
						})
						divider(t)
						settingRow(t, "共享运行时与助手", "需要保留 CLI 备份时，请先选择仅卸载 CLI 并恢复备份。", func() {
							nativeButton(t, "完全卸载…", buttonOptions{kind: danger, small: true, busy: c.working("uninstall")}, func() {
								c.showDialog(mainDialog{title: "移除运行时和助手？", description: "请先安全卸载所有受管卷。此操作将移除共享运行时、托管命令行入口、备份和助手。", accept: "确认移除"})
							})
						})
						monoLabel(identity.RuntimePrefix, 11, s.Regular, t.ink2).Selectable().TooltipTruncated().Style(s.MarginBottom(10))
					})
				})
			})
		})
	})
}

func auditRows(t *nativeTokens, entries []config.AuditEntry) {
	if len(entries) == 0 {
		settingRow(t, "暂无操作记录", "完成挂载或助手操作后，这里会显示最近十条脱敏记录。", nil)
	}
	for i, a := range entries {
		if i > 0 {
			divider(t)
		}
		ui.Row().Style(s.Align(s.Center), s.NoShrink(true), s.Gap(8), s.PaddingY(9), s.Wrap(true)).Children(func() {
			monoLabel(a.Timestamp.Local().Format("15:04:05"), 12, s.Regular, t.ink)
			monoBadge(strings.ToUpper(a.Source), t.accent, t.accentSoft)
			action := a.Action
			if a.Mode != "" {
				action += " --" + a.Mode
			}
			monoLabel(action, 12, s.Regular, t.ink).TooltipTruncated()
			monoLabel(a.Device, 12, s.Regular, t.ink)
			ui.Spacer()
			ink, bg := t.danger, t.dangerBG
			if a.ResultCode == "OK" {
				ink, bg = t.ok, t.okBG
			}
			monoBadge(a.ResultCode, ink, bg)
			nativeLabel(fmt.Sprintf("· %d ms", a.DurationMS), 12, s.Regular, t.ink, 0)
		})
	}
}
