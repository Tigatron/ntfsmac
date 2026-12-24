//go:build darwin && arm64

package desktop

import (
	"fmt"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep Text for measurement, truncation, tooltips and accessibility,
// and paint the single line with the same CoreText face without emboldening.
func nativeLabel(text string, size float32, weight s.Weight, ink s.Color, tracking float32) ui.Element {
	return shapedLabel(text, size, weight, ink, tracking, "")
}

// A Latin-only line has a different baseline from a line using the
// system CJK fallback when centred inside a row with ideographic trim.
func isASCII(text string) bool {
	for _, r := range text {
		if r > 127 {
			return false
		}
	}
	return true
}

func monoLabel(text string, size float32, weight s.Weight, ink s.Color) ui.Element {
	return shapedLabel(text, size, weight, ink, 0, "monospace")
}

func shapedLabel(text string, size float32, weight s.Weight, ink s.Color, tracking float32, family string) ui.Element {
	style := s.Of(labelStyle(size, weight), s.Font(family), s.FontFeatures("tnum"), s.LetterSpacing(tracking))
	el := ui.Text(text).Style(style)
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return el.Style(s.TextColor(ink))
	}
	// Match -apple-system's fallback for regional Han glyphs. The root still
	// declares zh-CN for accessibility and line breaking.
	font := ui.Font{Family: family, Size: size, Weight: int(weight), Features: "tnum", Antialiased: true}
	// Keep Chinese enumeration commas at the local advance before Latin flags.
	if family == "" && strings.ContainsRune(text, '、') {
		font.Lang = "zh-CN"
	}
	glyphs := ui.Shape(text, font)
	// In mixed-direction text visual and logical offsets can diverge. Leave
	// placement, truncation and selection together in the native text engine.
	if slices.ContainsFunc(glyphs, func(g ui.Glyph) bool { return g.RTL }) {
		return el.Style(s.TextColor(ink))
	}
	if family == "monospace" && strings.Contains(text, "/") {
		// CoreText can add spacing between a separator and a CJK run.
		// Keep each path component at its own advance, without changing
		// the underlying selectable string or any bidirectional run.
		path := []rune(text)
		var extra float32
		for i, g := range glyphs {
			glyphs[i].X -= extra
			if g.Runes != 1 || g.Cluster+1 >= len(path) {
				continue
			}
			a, b := path[g.Cluster], path[g.Cluster+1]
			if a == '/' && b > 127 || b == '/' && a > 127 {
				if part := ui.Shape(string(a), font); len(part) == 1 {
					extra += max(0, g.Advance-part[0].Advance)
				}
			}
		}
	}
	// Preserve the outer eighth-em space of Chinese corner quotes. CoreText
	// tightens those pairs in a continuous run of ideographs.
	var quoteSpace float32
	if family == "" && strings.ContainsAny(text, "「」") {
		chars := []rune(text)
		for i, g := range glyphs {
			if chars[g.Cluster] == '「' && g.Cluster > 0 {
				quoteSpace += size / 8
			}
			glyphs[i].X += quoteSpace
			if chars[g.Cluster] == '」' && g.Cluster+1 < len(chars) {
				quoteSpace += size / 8
			}
		}
	}
	for i := range glyphs {
		glyphs[i].X += float32(glyphs[i].Cluster) * tracking
	}
	var ellipsis []ui.Glyph
	return el.Style(s.TextColor(s.Transparent)).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 {
			return
		}
		// The layout box snaps to physical pixels. Allow for that rounding
		// before deciding whether a measured single line needs an ellipsis.
		line := p.ShapeText(text, style, r.W+1)
		if len(line.Lines) != 1 || line.Truncated && line.Lines[0].RTL || quoteSpace > 0 && line.Width+quoteSpace > r.W {
			p.Text(line, r.X, r.Y, ink)
			return
		}
		baseline := r.Y + line.Lines[0].Baseline
		if !line.Truncated {
			p.Glyphs(glyphs, r.X, baseline, ink)
			return
		}
		// Honour the text engine's cluster boundary and keep the same
		// antialiasing on the prefix as on the unabridged label.
		n := 0
		for _, g := range line.Lines[0].Glyphs {
			if g.RTL {
				p.Text(line, r.X, r.Y, ink)
				return
			}
			if g.Runes == 0 {
				if ellipsis == nil {
					ellipsis = ui.Shape("…", font)
				}
				p.Glyphs(glyphs[:n], r.X, baseline, ink)
				p.Glyphs(ellipsis, r.X+g.X, baseline, ink)
				return
			}
			for n < len(glyphs) && glyphs[n].Cluster < g.Cluster+g.Runes {
				n++
			}
		}
		p.Text(line, r.X, r.Y, ink)
	})
}

type buttonOptions struct {
	kind                      buttonKind
	icon                      string
	small, iconOnly, disabled bool
	busy                      func() bool
}

func nativeButton(t *nativeTokens, label string, o buttonOptions, click func()) ui.Element {
	height, pad, gap, font := 34, 14, 7, float32(fontBody)
	if o.small {
		height, pad, gap, font = 30, 11, 5, fontControl
	}
	weight := s.Semibold
	if o.kind == ghost {
		weight = s.Medium
	}
	if o.iconOnly {
		pad = 0
	}
	b := ui.ButtonBase().Label(label).Tooltip(label).OnClick(click).
		Style(s.NoShrink(true), s.Height(height), s.PaddingX(pad), s.BorderWidth(1), s.Radius(rControl), s.Gap(gap), t.buttons[o.kind], t.motion(120, easeStrong))
	if o.iconOnly {
		b.Style(s.Width(height))
	}
	var content s.Attr
	if o.busy != nil {
		// Reserve the original label's width during I/O.
		b.Busy(o.busy).Disabled(func() bool { return o.disabled || o.busy() })
		content = s.When(o.busy, s.Opacity(0))
	} else {
		b.Disabled(o.disabled)
	}
	return b.Children(func() {
		if o.busy != nil {
			ui.Show(o.busy, func() {
				nativeLoader(t, &loaderMotion{}, "working", 16).Style(s.Position(s.Absolute), s.Top(s.Percent(50)), s.Left(s.Percent(50)), s.X(-8), s.Y(-8))
			})
		}
		if o.icon != "" {
			nativeIcon(o.icon, 15, s.Color{}).Style(content)
		}
		if o.iconOnly {
			return
		}
		switch o.kind {
		case primary:
			ui.Text(label).Style(labelStyle(font, weight), content)
		case danger:
			nativeLabel(label, font, weight, t.danger, 0).Style(content)
		case ghost:
			hover := ui.NewSignal(false)
			b.OnHover(hover.Set)
			ui.DynamicOn(hover.Get, func(over bool) {
				ink := t.ink2
				if over {
					ink = t.ink
				}
				nativeLabel(label, font, weight, ink, 0).Style(content)
			})
		default:
			nativeLabel(label, font, weight, t.keyInk, 0).Style(content)
		}
	})
}

func nativeDot(ink s.Color) {
	ui.Box().Style(s.Size(7), s.Radius(3.5), s.NoShrink(true), s.Background(ink))
}

func nativeBadge(label string, ink, bg s.Color) {
	ui.Row().Style(s.Height(20), s.PaddingX(6), s.NoShrink(true), s.Align(s.Center), s.Radius(rTag), s.Background(bg)).Children(func() {
		nativeLabel(label, 10.5, s.Semibold, ink, 0)
	})
}

func monoBadge(label string, ink, bg s.Color) {
	ui.Row().Style(s.Height(20), s.PaddingX(6), s.NoShrink(true), s.Align(s.Center), s.Radius(rTag), s.Background(bg)).Children(func() {
		monoLabel(label, 10.5, s.Semibold, ink)
	})
}

// Match Intl.NumberFormat('zh-CN', {maximumFractionDigits: 2}) and use
// decimal drive capacities. Avoid unsigned underflow on an inconsistent scan.
func nativeSize(n uint64) string {
	if n == 0 {
		return "0 B"
	}
	divisor, unit := uint64(10_000_000), " GB"
	if n >= 1_000_000_000_000 {
		divisor, unit = 10_000_000_000, " TB"
	}
	hundredths := n / divisor
	if n%divisor >= divisor/2 {
		hundredths++
	}
	whole := fmt.Sprint(hundredths / 100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	frac := strings.TrimRight(fmt.Sprintf(".%02d", hundredths%100), "0")
	return whole + strings.TrimSuffix(frac, ".") + unit
}

func nativeCapacityBar(t *nativeTokens, d DriveView, mini bool) {
	total := "未知"
	if d.Bytes > 0 {
		total = nativeSize(d.Bytes)
	}
	known := d.HasFree && d.Bytes > 0 && d.Free <= d.Bytes
	used := d.Bytes - min(d.Free, d.Bytes)
	var pct float32
	if known {
		pct = float32(math.Round(1000*float64(used)/float64(d.Bytes)) / 10)
	}
	meter := func(height float32, ink s.Color) {
		track := ui.Box().Style(s.Height(height), s.Radius(height/2), s.Background(t.fillStrong))
		if mini {
			track.Style(s.Grow(1), s.Width(0))
		}
		track.Children(func() {
			if pct > 0 {
				ui.Box().Style(s.Width(s.Percent(pct)), s.Height(height), s.Radius(height/2), s.Background(ink))
			}
		})
	}
	if mini {
		ui.Row().Style(s.Height(16), s.PaddingLeft(40), s.Align(s.Center), s.Gap(10)).Children(func() {
			text := "总容量 " + total
			if known {
				meter(4, t.ink)
				text = nativeSize(d.Free) + " 可用 · 共 " + total
			}
			nativeLabel(text, fontCaption, s.Regular, t.ink2, 0)
		})
		return
	}
	if !known {
		nativeCard(t, func() {
			ui.Row().Style(s.Height(62), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					nativeLabel("卷总容量", 13, s.Bold, t.ink, 0)
					nativeLabel("尚未取得可用空间。", 12, s.Regular, t.ink2, 0)
				})
				ui.Spacer()
				nativeLabel(total, 13, s.Bold, t.ink, 0)
			})
		})
		return
	}
	ui.Column().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Height(19.5), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			nativeLabel("存储空间", fontBody, s.Semibold, t.ink, -.195)
			nativeLabel("共 "+total, 12, s.Regular, t.ink2, 0)
		})
		ink := t.ink
		if d.Access == "ro" {
			ink = t.caution
		}
		meter(7, ink)
		ui.Row().Style(s.Height(18), s.Align(s.Center), s.Gap(18), s.Y(.5)).Children(func() {
			for _, part := range []struct{ title, size string }{{"已用", nativeSize(used)}, {"可用", nativeSize(d.Free)}} {
				ui.Row().Role(ui.RoleGroup).Label(part.title+" "+part.size).Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					nativeLabel(part.title, 12, s.Regular, t.ink2, 0)
					nativeLabel(part.size, 12, s.Semibold, t.ink, 0)
				})
			}
			ui.Spacer()
			nativeLabel(fmt.Sprintf("%.1f%%", pct), 12, s.Regular, t.ink2, 0)
		})
	})
}

type toastMessage struct {
	text   string
	failed bool
}

func nativeToast(t *nativeTokens, message *ui.Signal[toastMessage], top float32) {
	ui.Dynamic(func() {
		m := message.Get()
		if m.text == "" {
			return
		}
		icon, fg, bg := "check", t.ok, t.okBG
		if m.failed {
			icon, fg, bg = "warning", t.danger, t.dangerBG
		}
		ui.Overlay(func() {
			ui.Column().IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(top), s.Left(12), s.Right(12), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Height(40), s.MaxWidth(s.Fill), s.Padding(6, 14, 6, 8), s.Align(s.Center), s.Gap(8), s.Radius(16),
					s.BorderWidth(1), s.BorderColor(t.toastRim), t.toastFace, t.motion(360, easeStrong),
					s.Enter(s.Opacity(0), s.Y(-8), s.Scale(.96))).Children(func() {
					ui.Box().Style(s.Size(24), s.NoShrink(true), s.Radius(rControl), s.Background(bg), s.Justify(s.Center)).Children(func() { nativeIcon(icon, 15, fg) })
					nativeLabel(m.text, fontBody, s.Medium, t.ink, 0)
				})
			})
		})
	})
}

func nativeConfirm(t *nativeTokens, anchor ui.Element, open *ui.Signal[bool], title, message, accept string, fn func(), options ...func()) {
	ui.Popover(anchor, open, func(panel ui.Element) {
		panel.Style(s.Width(288), s.Padding(14), s.Gap(10), s.Radius(14), s.BorderWidth(0), s.Background(t.popBG), t.floatShadow, t.motion(180, easeStrong), s.Enter(s.Opacity(0), s.Y(-4), s.Scale(.97)))
		ui.Row().Style(s.Align(s.Start), s.Gap(8)).Children(func() {
			ui.Box().Style(s.Size(26), s.NoShrink(true), s.Justify(s.Center), s.Radius(7), s.Background(t.dangerBG)).Children(func() { nativeIcon("warning", 15, t.danger) })
			ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text(title).Style(labelStyle(fontBody, s.Bold))
				ui.Text(message).Style(s.FontSize(fontDetail), s.LineHeight(1.5), s.TextColor(t.ink2))
			})
		})
		for _, option := range options {
			option()
		}
		ui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			nativeButton(t, "取消", buttonOptions{kind: ghost, small: true}, func() { open.Set(false) }).AutoFocus()
			nativeButton(t, accept, buttonOptions{kind: danger, small: true}, func() { open.Set(false); fn() })
		})
	}, ui.Placement{Align: s.End, Offset: 8, EdgeMargin: 10})
}

// Settings primitives leave state and persistence to the owning view.
func nativeSectionHeader(t *nativeTokens, icon, title string) {
	ui.Row().Style(s.Align(s.Center), s.PaddingX(2), s.Gap(6)).Children(func() {
		if icon != "" {
			nativeIcon(icon, 15, t.ink2)
		}
		nativeLabel(title, 12.5, s.Semibold, t.ink2, -.1875)
	})
}

func nativeCard(t *nativeTokens, content func()) ui.Element {
	return ui.Column().Style(s.Background(t.fill), s.Radius(rCard), s.PaddingX(16), s.NoShrink(true)).Children(content)
}

func nativeSwitchRow(t *nativeTokens, name, detail string, on *ui.Signal[bool]) ui.Element {
	var control ui.Element
	settingRow(t, name, detail, func() { control = nativeSwitch(t, name, on) })
	return control
}

func nativeSwitch(t *nativeTokens, name string, on *ui.Signal[bool]) ui.Element {
	active, knob := t.ink, s.Hex("fff")
	if t.dark {
		active, knob = t.ok, s.Hex("0f1713")
	}
	return ui.SwitchBase(on).Label(name).Style(s.NoShrink(true), s.Size(38, 22), s.Padding(2), s.Radius(11), s.Background(t.switchOff), t.wellShadow, t.motion(180, easeOut), s.Checked(s.Background(active))).Children(func() {
		ui.Box().Style(s.Size(18), s.Radius(9), t.motion(240, easeOvershoot), s.Shadow(shadow(1, 3, 0, s.RGBA(0, 0, 0, .24))),
			s.X(func() float32 {
				if on.Get() {
					return 16
				}
				return 0
			}), s.Background(func() s.Color {
				if on.Get() {
					return knob
				}
				return s.Hex("fff")
			}))
	})
}

func nativeSegmented(t *nativeTokens, name string, items []string, selected *ui.Signal[int]) ui.Element {
	parts := ui.SegmentedBase(selected)
	return parts.Group.Label(name).Style(s.NoShrink(true), s.Padding(3), s.Radius(10), s.Background(t.fillStrong), t.wellShadow).Children(func() {
		// One sliding thumb behind the equal-width radio buttons. Preserve the
		// group's native keyboard navigation and focus during a transition.
		ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(3), s.Right(3), s.Top(3), s.Bottom(3)).Children(func() {
			ui.Box().Style(s.Width(s.Percent(100/float32(len(items)))), s.Height(s.Fill), s.Radius(7), s.Background(t.card),
				s.Shadow(shadow(1, 2, 0, s.RGBA(15, 23, 42, .1)), shadow(0, 0, .5, s.RGBA(15, 23, 42, .06))), t.motion(260, easeInOut),
				s.Dynamic(func() s.Attr { return s.TranslatePercent(float32(selected.Get())*100, 0) }))
		})
		for _, label := range items {
			parts.Segment().Label(label).Style(s.Height(26), s.Grow(1), s.Width(0), s.PaddingX(5), t.motion(160, easeOut), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.TextColor(t.ink2),
				s.Checked(s.TextColor(t.ink))).Children(func() {
				ui.Text(label).Style(labelStyle(fontControl, s.Medium))
			})
		}
	})
}
