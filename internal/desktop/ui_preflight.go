//go:build darwin && arm64

package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/Tigatron/ntfsgo/internal/preflight"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Inputs and their reports belong to the window, not the lifetime of a tab.
// The two sources are independent: a slow directory scan cannot replace a
// paste, and an earlier paste cannot publish after a subsequent edit.
type preflightState struct {
	mode           *ui.Signal[int]
	text           *ui.Signal[string]
	dir            *ui.Signal[*preflight.DirReport]
	paste          *ui.Signal[*preflight.Analysis]
	includeSafe    *ui.Signal[bool]
	scanning       *ui.Signal[string]
	closeAfterPick bool
	cancel         func()
	version        uint64
}

func newPreflightState() preflightState {
	return preflightState{mode: ui.NewSignal(0), text: ui.NewSignal(""), dir: ui.NewSignal[*preflight.DirReport](nil), paste: ui.NewSignal[*preflight.Analysis](nil), includeSafe: ui.NewSignal(false), scanning: ui.NewSignal("")}
}

func (p *preflightState) stop() {
	p.version++
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

func (c *mainController) analyzeText() {
	p := &c.names
	p.stop()
	p.paste.Set(nil)
	text, version, window := p.text.Peek(), p.version, ui.Current()
	if text == "" {
		return
	}
	p.cancel = window.After(160*time.Millisecond, func() {
		p.cancel = nil
		go func() {
			report := c.d.PreflightLines(c.ctx, text)
			window.Post(func() { c.receiveAnalysis(version, &report) })
		}()
	})
}

func (c *mainController) receiveAnalysis(version uint64, report *preflight.Analysis) {
	if !c.disposed && c.ctx.Err() == nil && c.names.version == version {
		c.names.paste.Set(report)
	}
}

func (c *mainController) scanDirectory(sample bool) {
	p := &c.names
	if p.scanning.Peek() != "" || c.disposed {
		return
	}
	window := ui.Current()
	method, name := c.d.PreflightPickDir, "picker"
	if sample {
		method, name = c.d.PreflightSample, "sample"
	}
	p.scanning.Set(name)
	go func() {
		report, err := method(c.ctx)
		window.Post(func() {
			if c.disposed || c.ctx.Err() != nil {
				return
			}
			p.scanning.Set("")
			if p.closeAfterPick {
				p.closeAfterPick = false
				c.closeWindow()
				return
			}
			if err != nil {
				c.notify(err.Error(), true)
				return
			}
			if report.Format != "" {
				p.dir.Set(&report)
			} // Cancelling the picker keeps the previous result.
		})
	}()
}

func (c *mainController) preflight(t *nativeTokens, narrow bool) {
	p := &c.names
	ui.Column().Style(s.Grow(1), s.MinHeight(318), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.NoShrink(true), s.Justify(s.SpaceBetween)).Children(func() {
			nativeSegmented(t, "预检来源", []string{"扫描本机目录", "粘贴路径清单"}, p.mode).Style(s.Width(197))
			ui.DynamicOn(p.mode.Get, func(mode int) {
				cmd := `ntfsgo preflight --dir "$HOME/Desktop" --json`
				if mode == 1 {
					cmd = "ntfsgo preflight --stdin --json"
				}
				ui.Row().Style(s.Height(30), s.Gap(7), s.Align(s.Center), s.Background(t.fill), s.Radius(rControl), s.Padding(0, 6, 0, 10)).Children(func() {
					monoLabel(cmd, 12, s.Regular, t.ink2).Style(s.Y(.5)).TooltipTruncated()
					nativeButton(t, "复制预检命令", buttonOptions{kind: ghost, small: true, iconOnly: true, icon: "copy"}, func() { c.copy(cmd) })
				})
			})
		})
		ui.DynamicOn(p.mode.Get, func(mode int) {
			ui.Row().Style(s.NoShrink(true), s.Height(66), s.Gap(8), s.Align(s.Center), s.Padding(10, 14), s.Background(t.fill), s.Radius(rCard)).Children(func() {
				if mode == 1 {
					ui.TextAreaBase(p.text).Placeholder("每行一个相对路径，最多 500 条").OnChange(c.analyzeText).Label("粘贴路径清单").AutoFocus().Style(s.Size(s.Fill), s.Font("monospace"), s.FontSize(fontDetail), s.LineHeight(1.45), s.TextColor(t.ink), s.PlaceholderColor(t.ink3))
					return
				}
				ui.Row().Style(s.Size(34), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(rControl), s.Background(t.card), t.activeShadow).Children(func() { nativeIcon("folder", 20, t.ink) })
				ui.DynamicOn(p.dir.Get, func(report *preflight.DirReport) {
					title, pick := "本机目录", "选择目录…"
					if report != nil {
						pick = "重新选择…"
						if report.Example {
							title = "示例目录"
						}
					}
					ui.Column().Style(s.Width(0), s.Grow(1), s.MarginLeft(2)).Children(func() {
						ui.Row().Style(s.Height(18.75), s.Align(s.Center)).Children(func() { monoLabel(title, 12.5, s.Semibold, t.ink) })
						ui.Row().Style(s.Height(17.25), s.Align(s.Center)).Children(func() {
							nativeLabel("只读扫描，不跟随链接，不改名。", fontDetail, s.Regular, t.ink2, 0).Style(s.Grow(1)).TooltipTruncated()
						})
					})
					nativeButton(t, "示例", buttonOptions{kind: ghost, small: true, busy: func() bool { return p.scanning.Get() == "sample" }}, func() { c.scanDirectory(true) }).Tooltip("加载示例")
					nativeButton(t, pick, buttonOptions{kind: primary, small: true, busy: func() bool { return p.scanning.Get() == "picker" }}, func() { c.scanDirectory(false) }).Tooltip("选择本机目录")
				})
			})
			ui.Dynamic(func() {
				if mode == 1 {
					c.pasteResults(t, p.paste.Get(), narrow)
				} else {
					c.dirResults(t, p.dir.Get())
				}
			})
		})
		footnote(t, "Windows 单段上限 255 个 UTF-16 单元，NFSv3 上限 255 字节。请备份后再手动调整。")
	})
}

func prefixWarning(raw, preview int) string {
	switch {
	case raw > 0 && preview > 0:
		return "原文与修正预览均存在同前缀碰撞，请先在能显示完整原名的环境备份核对，勿直接依赖该预览改名或写入 NFS 挂载"
	case preview > 0:
		return "修正预览新引入了同前缀碰撞，请勿直接依赖该预览改名或写入 NFS 挂载"
	case raw > 0:
		return "原文存在同前缀高风险，请先在能显示完整原名的环境备份核对，勿在可疑挂载中直接操作；当前修正预览已消除同前缀碰撞"
	}
	return ""
}

func blankReport(t *nativeTokens, icon, message string) {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(9)).Children(func() {
		nativeIcon(icon, 26, t.ink2)
		ui.Text(message).Style(s.TextColor(t.ink2), s.TextAlign(s.Center))
	})
}

func prefixCount(t *nativeTokens, name string, n int) {
	ink, bg := t.ink2, t.fillStrong
	if n > 0 {
		ink, bg = t.danger, t.dangerBG
	}
	label := fmt.Sprintf("%s同前缀 %d", name, n)
	ui.Row().Label(label).Role(ui.RoleGroup).Description(func() string {
		if n > 0 {
			return "高风险"
		}
		return ""
	}()).Style(s.Height(20), s.PaddingX(6), s.Radius(rTag), s.Background(bg), s.Align(s.Center)).Children(func() { monoLabel(label, 10.5, s.Semibold, ink) })
}

func (c *mainController) dirResults(t *nativeTokens, r *preflight.DirReport) {
	if r == nil {
		blankReport(t, "file", "选择本机目录或载入示例，预检只读取目录元数据。")
		return
	}
	sum := r.Summary
	ui.Column().Style(s.Grow(1), s.Height(0), s.Gap(10)).Children(func() {
		ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.PaddingX(2), s.Gap(12), s.Wrap(true)).Children(func() {
			nativeLabel(fmt.Sprintf("共 %d 项", sum.Scanned), 12, s.Medium, t.ink, 0)
			prefixCount(t, "原名", sum.SamePrefix)
			nativeLabel(fmt.Sprintf("需复核 %d · 通过 %d", sum.Risk, sum.Regular), 12, s.Medium, t.ink, 0)
		})
		ui.DynamicOn(c.names.includeSafe.Get, func(all bool) {
			indices := make([]int, 0, len(r.Rows))
			for i, row := range r.Rows {
				if all || len(row.Findings) > 0 {
					indices = append(indices, i)
				}
			}
			c.issueTable(t, len(indices), func(i int) nameIssue { return directoryIssue(r.Rows[indices[i]]) })
		})
	})
}

func (c *mainController) pasteResults(t *nativeTokens, r *preflight.Analysis, narrow bool) {
	if r == nil || r.Limit != "" || len(r.Rows) == 0 {
		msg := "粘贴相对路径后自动检查，每行一条。"
		if r != nil && r.Limit != "" {
			msg = r.Limit
		}
		blankReport(t, "file", msg)
		return
	}
	warning := prefixWarning(r.NFSPrefixRows, r.NFSPreviewPrefixRows)
	preview := ""
	if r.Preview != nil {
		preview = *r.Preview
	}
	copyPreview := func() {
		nativeButton(t, "复制修正预览", buttonOptions{kind: secondary, small: true, icon: "copy", disabled: preview == ""}, func() { c.copy(preview) }).Tooltip("").Description(warning)
	}
	// Let the outer page scroll if the warning and expanded preview need
	// more space than the viewport. The issue table keeps its own scroll.
	ui.Column().Style(s.Grow(1), s.NoShrink(true), s.Gap(10)).Children(func() {
		gap := 12
		if narrow {
			gap = 6
		}
		ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.PaddingX(2), s.Gap(gap), s.Wrap(true)).Children(func() {
			nativeLabel(fmt.Sprintf("共 %d 项", len(r.Rows)), 12, s.Medium, t.ink, 0)
			prefixCount(t, "原名", r.NFSPrefixRows)
			prefixCount(t, "预览", r.NFSPreviewPrefixRows)
			nativeLabel(fmt.Sprintf("错误 %d · 警告 %d", r.Errors, r.Warnings), 12, s.Medium, t.ink, 0)
			if warning == "" {
				ui.Spacer()
				copyPreview()
			}
		})
		if warning != "" {
			ui.Row().Role(ui.RoleAlert).Label(warning).Style(s.NoShrink(true), s.Align(s.Center), s.Padding(8, 10), s.Gap(8), s.Background(t.dangerBG), s.Radius(rControl)).Children(func() {
				nativeIcon("warning", 15, t.danger)
				ui.Text(warning).Style(s.Width(0), s.Grow(1), s.FontSize(12), s.LineHeight(1.5), s.TextColor(t.danger))
				copyPreview()
			})
		}
		ui.DynamicOn(c.names.includeSafe.Get, func(all bool) {
			indices := make([]int, 0, len(r.Rows))
			for i, row := range r.Rows {
				if all || len(row.Issues) > 0 {
					indices = append(indices, i)
				}
			}
			c.issueTable(t, len(indices), func(i int) nameIssue { return pastedIssue(r.Rows[indices[i]]) })
		})
		if preview != "" {
			open := ui.NewSignal(false)
			textButton(t, fmt.Sprintf("修正预览 · %d 项建议更改", r.Changed), "file", func() { open.Set(!open.Peek()) }).Expanded(open).Description(warning)
			ui.Show(open.Get, func() {
				if warning != "" {
					ui.Text(warning).Style(s.NoShrink(true), s.FontSize(fontDetail), s.TextColor(t.danger), s.LineHeight(1.4))
				}
				box := ui.TextAreaBase(ui.NewSignal(preview)).ReadOnly(true).Label("修正预览").Style(s.NoShrink(true), s.Height(74), s.BorderWidth(1), s.BorderColor(t.lineStrong), s.Background(t.fill), s.Padding(8, 10), s.Radius(rControl), s.Font("monospace"), s.FontSize(12))
				box.ScrollIntoView(ui.ScrollIntoViewOptions{})
			})
		}
	})
}

var findingLabels = map[string]string{
	"prefix": "NFSv3 同前缀碰撞", "bytes": "字节超限", "units": "UTF-16 超限", "normalization": "Unicode 规范化",
	"fold": "同目录重名", "syntax": "Windows 非法字符", "tail": "末尾空格或句点", "control": "控制字符", "reserved": "保留设备名",
	"boundary": "恰达上限", "invalid": "无法解码", "changed": "目录已改变", "offline": "离线条目", "mount": "其他挂载点",
	"linked": "未跟随链接", "special": "特殊文件", "inaccessible": "无访问权限",
}

type nameIssue struct {
	title, name, detail, fix, risk string
	bytes                          int
	failed, unsafePreview, safe    bool
}

func directoryIssue(row preflight.DirRow) nameIssue {
	issue := nameIssue{name: row.Relative, title: "通过", bytes: -1, safe: len(row.Findings) == 0}
	if row.Counts != nil {
		issue.bytes = row.Counts.RawUTF8
	}
	var detail []string
	for _, rule := range row.Findings {
		label := findingLabels[rule]
		if label == "" {
			label = rule
		}
		detail = append(detail, label)
		if rule == "prefix" {
			issue.risk = "原名同前缀"
			if row.PeerCount > 0 {
				issue.risk += fmt.Sprintf(" · 同组另 %d 项", row.PeerCount)
			}
		}
	}
	if len(detail) > 0 {
		issue.title = detail[0]
		issue.detail = strings.Join(detail, " · ")
	}
	if row.Proposed != nil && *row.Proposed != row.Component {
		issue.fix = *row.Proposed
	}
	return issue
}

func pastedIssue(row preflight.PathRow) nameIssue {
	issue := nameIssue{title: fmt.Sprintf("第 %d 行", row.Line), name: row.Raw, failed: row.Severity == "error", safe: len(row.Issues) == 0}
	for part := range strings.SplitSeq(row.Raw, "/") {
		issue.bytes = max(issue.bytes, len(part))
	}
	var detail []string
	raw := false
	for _, f := range row.Issues {
		detail = append(detail, f.Text)
		switch f.Rule {
		case "nfs-prefix":
			raw = true
		case "nfs-preview-prefix":
			issue.unsafePreview = true
		}
	}
	switch {
	case raw && issue.unsafePreview:
		issue.risk = "原名与预览同前缀"
	case raw:
		issue.risk = "原名同前缀"
	case issue.unsafePreview:
		issue.risk = "预览同前缀"
	}
	issue.detail = strings.Join(detail, " ")
	if row.Suggestion != nil && *row.Suggestion != row.Raw {
		issue.fix = *row.Suggestion
	}
	return issue
}

func (c *mainController) issueTable(t *nativeTokens, count int, row func(int) nameIssue) {
	// Build a bounded batch. A directory may contain up to 100,000 entries.
	const batch = 60
	shown := ui.NewSignal(min(count, batch))
	ui.ScrollView().Label("预检明细").Scrollbars(false).Style(s.Grow(1), s.Height(0), s.MinHeight(86), s.Padding(2, 16), s.Background(t.fill), s.Radius(rCard)).Children(func() {
		if count == 0 {
			blankReport(t, "check", "本次检查未发现风险项。")
		}
		ui.DynamicOn(shown.Get, func(n int) {
			for i := range n {
				if i > 0 {
					divider(t)
				}
				renderIssue(t, row(i))
			}
			if n < count {
				nativeButton(t, fmt.Sprintf("继续显示 · 剩余 %d 项", count-n), buttonOptions{kind: ghost}, func() { shown.Set(min(count, n+batch)) })
			}
		})
		if count > 0 {
			divider(t)
		}
		nativeSwitchRow(t, "包含安全项", "显示本次检查中没有发现问题的条目。", c.names.includeSafe)
	})
}

func renderIssue(t *nativeTokens, r nameIssue) {
	ink, bg := t.caution, t.cautionBG
	if r.risk != "" || r.failed {
		ink, bg = t.danger, t.dangerBG
	} else if r.safe {
		ink, bg = t.ok, t.okBG
	}
	ui.Column().Style(s.NoShrink(true), s.MinHeight(86), s.PaddingY(8), s.Gap(4), s.Justify(s.Center)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
			monoBadge(r.title, ink, bg)
			if r.risk != "" {
				ui.Row().Style(s.Background(t.dangerBG), s.PaddingX(4), s.Height(18.5), s.Align(s.Center), s.Radius(4)).Children(func() { nativeLabel(r.risk, 11, s.Regular, t.danger, 0) })
			}
			ui.Spacer()
			if r.bytes >= 0 {
				monoLabel(fmt.Sprintf("%d B / 255 B", r.bytes), fontDetail, s.Semibold, ink).Style(s.Y(.5))
			}
		})
		nameLine(t, r.name, r.risk != "")
		if r.detail != "" {
			if strings.ContainsAny(r.detail, "\r\n") || len([]rune(r.detail)) > 32 {
				ui.Text(r.detail).Style(s.FontSize(fontDetail), s.LineHeight(1.5), s.TextColor(t.ink2))
			} else {
				ui.Row().Style(s.Height(17.25), s.Align(s.Center)).Children(func() { nativeLabel(r.detail, fontDetail, s.Regular, t.ink2, 0).Style(s.Grow(1), s.Y(-.5)) })
			}
		}
		if r.fix != "" {
			prefix, ink := "建议 · ", t.ok
			if r.unsafePreview {
				prefix, ink = "高危预览 · ", t.danger
			}
			ui.Row().Style(s.MinHeight(16.5), s.Align(s.Center)).Children(func() {
				fix := monoLabel(prefix+r.fix, 11, s.Regular, ink).Selectable().TooltipTruncated()
				if r.unsafePreview {
					fix.Style(s.Padding(1, 4), s.Background(t.dangerBG), s.Radius(4))
				}
			})
		}
	})
}

func nameLine(t *nativeTokens, name string, collision bool) {
	head, tail := name, ""
	chars := []rune(name)
	if len(chars) > 40 {
		head, tail = string(chars[:len(chars)-12]), string(chars[len(chars)-12:])
	}
	ui.Row().Tooltip(name).Style(s.Gap(4), s.Align(s.Center), s.MinHeight(17.25)).Children(func() {
		part := func(value string, last bool) {
			ink, bg, weight := t.ink, s.Transparent, s.Regular
			if collision {
				ink, bg = t.danger, t.dangerBG
				if last {
					ink, bg, weight = t.caution, t.cautionBG, s.Semibold
				}
			}
			box := ui.Row().Style(s.NoShrink(last), s.Align(s.Center))
			if collision {
				box.Style(s.Height(19.25), s.Radius(4), s.Background(bg), s.PaddingX(5))
			}
			box.Children(func() { monoLabel(value, fontDetail, weight, ink).Selectable() })
		}
		part(head, false)
		if tail != "" {
			part(tail, true)
		}
	})
}
